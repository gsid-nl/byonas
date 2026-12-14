package foldersync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"sync"
	"time"
)

// On the NAS byonasd watches every synced folder that is not paused. A
// change bumps the sync's Changed and goes to byonas-web over
// foldersync.watch, which wakes the machine's agent.

// Change is a synced folder that changed on the NAS.
type Change struct {
	Machine string `json:"machine"`
	ID      string `json:"id"`
	Changed uint64 `json:"changed"`
}

// rewatchEvery: a watch that could not start is tried again this often.
const rewatchEvery = 5 * time.Minute

// heartbeat keeps foldersync.watch talking, so a byonas-web that went
// away is noticed.
const heartbeat = 30 * time.Second

type nasWatch struct {
	folder string
	cancel context.CancelFunc
	settle *Settler
	ok     bool // runs
}

type watches struct {
	mu      sync.Mutex
	running map[string]*nasWatch // by sync ID
	changed map[string]uint64
	subs    map[chan Change]bool
	poke    chan struct{}
}

func (s *Store) w() *watches {
	s.wOnce.Do(func() {
		s.ws = &watches{running: map[string]*nasWatch{}, changed: map[string]uint64{},
			subs: map[chan Change]bool{}, poke: make(chan struct{}, 1)}
	})
	return s.ws
}

// rewatch has Run look at the watches again: a sync came, went or paused.
func (s *Store) rewatch() {
	select {
	case s.w().poke <- struct{}{}:
	default:
	}
}

// watchAll starts a watch for every synced folder that runs, and stops
// the ones of folders no longer synced.
func (s *Store) watchAll(ctx context.Context) {
	list, err := s.Syncs("")
	if err != nil {
		return
	}
	ws := s.w()
	ws.mu.Lock()
	defer ws.mu.Unlock()
	want := map[string]Sync{}
	for _, x := range list {
		if !x.Paused {
			want[x.ID] = x
		}
	}
	for id, nw := range ws.running {
		if x, ok := want[id]; !ok || x.Folder != nw.folder || !nw.ok {
			nw.cancel()
			nw.settle.Stop()
			delete(ws.running, id)
		}
	}
	for id, x := range want {
		if ws.running[id] != nil {
			continue
		}
		wctx, cancel := context.WithCancel(ctx)
		nw := &nasWatch{folder: x.Folder, cancel: cancel}
		nw.settle = NewSettler(func() { s.bump(x.Machine, id) })
		done, err := Watch(wctx, x.Folder, nw.settle.Changed)
		if err != nil {
			cancel()
			if !errors.Is(err, ErrNoWatch) {
				s.Log.Warn("cannot watch a synced folder: the agent checks it every minute", "folder", x.Folder, "err", err)
			}
			continue
		}
		nw.ok = true
		ws.running[id] = nw
		go func() {
			if err := <-done; err != nil {
				s.Log.Warn("watching a synced folder stopped", "folder", x.Folder, "err", err)
				ws.mu.Lock()
				nw.ok = false
				ws.mu.Unlock()
			}
		}()
	}
}

// watched says whether byonasd watches a sync, with Changed its count of
// changes since byonasd started.
func (s *Store) watched(id string) (bool, uint64) {
	ws := s.w()
	ws.mu.Lock()
	defer ws.mu.Unlock()
	nw := ws.running[id]
	return nw != nil && nw.ok, ws.changed[id]
}

func (s *Store) bump(machine, id string) {
	ws := s.w()
	ws.mu.Lock()
	defer ws.mu.Unlock()
	ws.changed[id]++
	c := Change{Machine: machine, ID: id, Changed: ws.changed[id]}
	for ch := range ws.subs {
		select {
		case ch <- c:
		default: // a slow reader gets Changed with the next check-in
		}
	}
}

// HandleWatch is foldersync.watch: a line of JSON per Change, until the
// reader goes; an empty line every heartbeat.
func (s *Store) HandleWatch(ctx context.Context, raw json.RawMessage) (any, io.ReadCloser, error) {
	ws := s.w()
	ch := make(chan Change, 64)
	ws.mu.Lock()
	ws.subs[ch] = true
	ws.mu.Unlock()
	return struct{}{}, &watchStream{ws: ws, ch: ch, done: make(chan struct{})}, nil
}

type watchStream struct {
	ws   *watches
	ch   chan Change
	done chan struct{}
	once sync.Once
	buf  bytes.Buffer
}

func (w *watchStream) Read(p []byte) (int, error) {
	if w.buf.Len() == 0 {
		t := time.NewTimer(heartbeat)
		defer t.Stop()
		select {
		case c := <-w.ch:
			json.NewEncoder(&w.buf).Encode(c)
		case <-t.C:
			w.buf.WriteByte('\n')
		case <-w.done:
			return 0, io.EOF
		}
	}
	return w.buf.Read(p)
}

func (w *watchStream) Close() error {
	w.once.Do(func() {
		w.ws.mu.Lock()
		delete(w.ws.subs, w.ch)
		w.ws.mu.Unlock()
		close(w.done)
	})
	return nil
}

// runWatches keeps the watches in step with the syncs until ctx ends.
func (s *Store) runWatches(ctx context.Context) {
	t := time.NewTicker(rewatchEvery)
	defer t.Stop()
	for {
		s.watchAll(ctx)
		select {
		case <-ctx.Done():
			ws := s.w()
			ws.mu.Lock()
			for _, nw := range slices.Collect(maps.Values(ws.running)) {
				nw.settle.Stop()
			}
			ws.mu.Unlock()
			return
		case <-t.C:
		case <-s.w().poke:
		}
	}
}
