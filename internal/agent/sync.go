package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/gsid-nl/byonas/internal/agentproto"
	"github.com/gsid-nl/byonas/internal/foldersync"
)

// Folder sync on the machine: one loop per synced folder. A round runs
// when the folder changes here (inotify) or on the NAS (byonas wakes the
// held check-in), and else every syncFull; every syncEvery when either
// side cannot be watched. The archive of a folder, what both sides had
// after the last round, stays in the state folder, so a restart knows
// what was deleted.

const (
	syncEvery = time.Minute
	syncFull  = time.Hour
	// syncIdle is how long a download or upload may stand still.
	syncIdle = 2 * time.Minute
	// syncCall is the longest a list, hash, mkdir or delete may take.
	syncCall = 10 * time.Minute
	// cleanEvery: the trash of a synced folder is emptied of what is
	// older than foldersync.TrashDays this often.
	cleanEvery = 6 * time.Hour
)

// syncRunner keeps one folder in sync.
type syncRunner struct {
	a      *Agent
	id     string
	local  string
	cancel context.CancelFunc
	done   chan struct{}
	wake   chan struct{}
	// With a.mu held: allow is the newest allow byonas handed out; used
	// the one a round took, or the one there was when the loop began.
	allow, used *time.Time
	// changed is the NAS's count of changes, watched whether it counts.
	changed uint64
	watched bool
	state   agentproto.SyncState
}

// reconcileSyncs starts a loop for every synced folder byonas names and
// stops the loops of the folders it no longer names or paused. The archive
// of a folder that is no longer synced goes.
func (a *Agent) reconcileSyncs(ctx context.Context, list []agentproto.Sync) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.syncs == nil {
		a.syncs = map[string]*syncRunner{}
	}
	keep := map[string]bool{}
	for _, s := range list {
		if s.Paused {
			continue
		}
		keep[s.ID] = true
		if r := a.syncs[s.ID]; r != nil {
			if !sameTime(r.allow, s.Allow) || r.changed != s.Changed {
				r.allow, r.changed = s.Allow, s.Changed
				r.nudge()
			}
			r.watched = s.Watched
			continue
		}
		r := &syncRunner{a: a, id: s.ID, local: s.Local, done: make(chan struct{}), wake: make(chan struct{}, 1),
			allow: s.Allow, used: s.Allow, changed: s.Changed, watched: s.Watched, state: agentproto.SyncState{ID: s.ID}}
		var rctx context.Context
		rctx, r.cancel = context.WithCancel(ctx)
		a.syncs[s.ID] = r
		a.Log.Info("folder sync starts", "sync", s.ID, "folder", s.Local)
		go r.loop(rctx)
	}
	for id, r := range a.syncs {
		if keep[id] {
			continue
		}
		delete(a.syncs, id)
		r.cancel()
		paused := slices.ContainsFunc(list, func(s agentproto.Sync) bool { return s.ID == id })
		a.Log.Info("folder sync stops", "sync", id, "folder", r.local, "paused", paused)
		if !paused {
			go func() {
				<-r.done
				os.Remove(a.archiveFile(id))
			}()
		}
	}
}

func sameTime(a, b *time.Time) bool {
	return (a == nil) == (b == nil) && (a == nil || a.Equal(*b))
}

func (r *syncRunner) nudge() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// syncStates is how the synced folders go, with a.mu held.
func (a *Agent) syncStates() []agentproto.SyncState {
	var out []agentproto.SyncState
	for _, r := range a.syncs {
		s := r.state
		s.Problems = slices.Clone(s.Problems)
		out = append(out, s)
	}
	slices.SortFunc(out, func(x, y agentproto.SyncState) int {
		switch {
		case x.ID < y.ID:
			return -1
		case x.ID > y.ID:
			return 1
		}
		return 0
	})
	return out
}

func (a *Agent) archiveFile(id string) string {
	return filepath.Join(a.Dirs.State, "sync-"+id+".json")
}

func (r *syncRunner) loop(ctx context.Context) {
	defer close(r.done)
	a := r.a
	log := a.Log.With("sync", r.id, "folder", r.local)
	archive, err := loadArchive(a.archiveFile(r.id))
	if err != nil {
		// Without its archive a round would take every delete for a new
		// file: it waits for the person instead.
		log.Error("cannot read the archive of the folder sync", "err", err)
		a.mu.Lock()
		r.state.Error = "Cannot read what was synced before: " + err.Error()
		a.mu.Unlock()
		<-ctx.Done()
		return
	}
	a.mu.Lock()
	remote := newHTTPRemote(a.cfg, r.id)
	a.mu.Unlock()
	var cleaned time.Time
	t := time.NewTimer(0)
	defer t.Stop()
	events := make(chan struct{}, 1)
	settle := foldersync.NewSettler(func() {
		select {
		case events <- struct{}{}:
		default:
		}
	})
	defer settle.Stop()
	var watching <-chan error
	var watchErr string
	watch := func() {
		done, err := foldersync.Watch(ctx, r.local, settle.Changed)
		watching = done
		a.mu.Lock()
		r.state.Watching = err == nil
		a.mu.Unlock()
		switch {
		case err == nil:
			watchErr = ""
		case errors.Is(err, foldersync.ErrNoWatch):
		case err.Error() != watchErr:
			watchErr = err.Error()
			log.Warn("cannot watch the folder: a round every minute", "err", err)
		}
	}
	watch()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-r.wake:
		case <-events:
		case err := <-watching:
			watching = nil
			a.mu.Lock()
			r.state.Watching = false
			a.mu.Unlock()
			if err != nil {
				log.Warn("watching the folder stopped", "err", err)
			}
		}
		if watching == nil {
			watch()
		}
		if a.now().Sub(cleaned) >= cleanEvery {
			if err := foldersync.CleanTrash(r.local, a.now()); err != nil && !errors.Is(err, os.ErrNotExist) {
				log.Warn("cannot empty the old trash of the folder", "err", err)
			}
			cleaned = a.now()
		}
		r.round(ctx, log, remote, archive)
		a.mu.Lock()
		every := syncEvery
		if r.state.Watching && r.watched {
			every = syncFull
		}
		a.mu.Unlock()
		t.Reset(every)
	}
}

// round runs one round and saves the archive.
func (r *syncRunner) round(ctx context.Context, log *slog.Logger, remote foldersync.Remote, archive map[string]foldersync.Pair) {
	a := r.a
	a.mu.Lock()
	start := a.now()
	r.state.Running = &start
	allow := r.allow != nil && !sameTime(r.allow, r.used) && r.state.Deletes > 0
	taken := r.allow
	a.mu.Unlock()

	rd := foldersync.Round{Local: r.local, Remote: remote, Archive: archive, Host: hostname(), AllowDeletes: allow, Log: log, Now: a.now}
	before := len(archive)
	res, err := rd.Run(ctx)
	if ctx.Err() != nil && err != nil {
		err = nil // stopped or paused, not failed
	}
	done := res.Uploaded + res.Downloaded + res.DeletedHere + res.DeletedThere + res.Conflicts
	if done > 0 || len(archive) != before || before == 0 {
		if serr := saveArchive(a.archiveFile(r.id), archive); serr != nil {
			log.Error("cannot save the archive of the folder sync", "err", serr)
			if err == nil {
				err = serr
			}
		}
	}

	a.mu.Lock()
	end := a.now()
	s := &r.state
	old := *s
	s.Running, s.Last = nil, &end
	s.Uploaded += res.Uploaded
	s.Downloaded += res.Downloaded
	s.DeletedHere += res.DeletedHere
	s.DeletedThere += res.DeletedThere
	s.Conflicts += res.Conflicts
	if done > 0 {
		s.Changed = &end
	}
	s.Skipped, s.Problems = res.Skipped, res.Errors
	s.Error, s.Deletes, s.Stopped = "", 0, nil
	switch {
	case errors.Is(err, foldersync.ErrTooManyDeletes):
		s.Deletes, s.Stopped = res.Deletes, &end
		s.Error = fmt.Sprintf("This round would delete %d files and folders: it waits until you allow it on the Backups page.", res.Deletes)
	case err != nil:
		s.Error = err.Error()
	}
	if allow {
		r.used = taken
	}
	tell := done > 0 || s.Error != old.Error || s.Deletes != old.Deletes || s.Skipped != old.Skipped || old.Last == nil
	a.mu.Unlock()

	switch {
	case errors.Is(err, foldersync.ErrTooManyDeletes):
		log.Warn("folder sync waits: too many deletes", "deletes", res.Deletes)
	case err != nil:
		log.Warn("folder sync round failed", "err", err)
	case done > 0:
		log.Info("folder sync round", "uploaded", res.Uploaded, "downloaded", res.Downloaded,
			"deleted_here", res.DeletedHere, "deleted_there", res.DeletedThere, "conflicts", res.Conflicts, "skipped", res.Skipped)
	}
	if tell {
		a.wakeUp() // byonas hears of it with the next check-in, at once
	}
}

func loadArchive(file string) (map[string]foldersync.Pair, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]foldersync.Pair{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]foldersync.Pair{}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func saveArchive(file string, archive map[string]foldersync.Pair) error {
	data, err := json.Marshal(archive)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	tmp := file + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, file)
}

// httpRemote is a synced folder on the NAS, through byonas-web.
type httpRemote struct {
	c     *http.Client
	base  string
	token string
	id    string
}

func newHTTPRemote(cfg *Config, id string) *httpRemote {
	c := client(cfg.Fingerprint)
	c.Timeout = 0 // a file may take long: syncIdle and syncCall instead
	return &httpRemote{c: c, base: cfg.URL, token: cfg.Token, id: id}
}

// remoteErr says what a failed call means for the round.
func remoteErr(err error) error {
	var he *HTTPError
	switch {
	case err == nil, errors.Is(err, context.Canceled):
		return err
	case errors.As(err, &he):
		if he.Code == foldersync.CodeChanged {
			return fmt.Errorf("%w: %s", foldersync.ErrChanged, he.Message)
		}
		if he.Status >= 500 {
			return fmt.Errorf("%w: %s", foldersync.ErrOffline, he.Message)
		}
		return err
	default:
		return fmt.Errorf("%w: %v", foldersync.ErrOffline, err)
	}
}

func (h *httpRemote) call(ctx context.Context, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, syncCall)
	defer cancel()
	return remoteErr(postLimit(ctx, h.c, h.base+path, h.token, in, out, 1<<30))
}

func (h *httpRemote) List(ctx context.Context) (map[string]foldersync.Entry, error) {
	out := map[string]foldersync.Entry{}
	err := h.call(ctx, agentproto.SyncListPath, foldersync.FolderArgs{Sync: h.id}, &out)
	return out, err
}

func (h *httpRemote) Hash(ctx context.Context, paths []string) (map[string]string, error) {
	out := map[string]string{}
	err := h.call(ctx, agentproto.SyncHashPath, foldersync.HashArgs{Sync: h.id, Paths: paths}, &out)
	return out, err
}

func (h *httpRemote) Mkdir(ctx context.Context, p string) (foldersync.Entry, error) {
	var out foldersync.Entry
	err := h.call(ctx, agentproto.SyncMkdirPath, foldersync.PathArgs{Sync: h.id, Path: p}, &out)
	return out, err
}

func (h *httpRemote) Delete(ctx context.Context, p string, expect foldersync.Entry) error {
	return h.call(ctx, agentproto.SyncDeletePath, foldersync.DeleteArgs{Sync: h.id, Path: p, Expect: expect}, nil)
}

// idleReader cancels its request when no byte moved for syncIdle.
type idleReader struct {
	r io.Reader
	t *time.Timer
}

func (i idleReader) Read(p []byte) (int, error) {
	n, err := i.r.Read(p)
	i.t.Reset(syncIdle)
	return n, err
}

// downloadBody is a download's body; closing it ends the request.
type downloadBody struct {
	idleReader
	body   io.Closer
	cancel context.CancelFunc
}

func (d downloadBody) Close() error {
	d.t.Stop()
	err := d.body.Close()
	d.cancel()
	return err
}

func (h *httpRemote) fileURL(p string, q url.Values) string {
	q.Set("sync", h.id)
	q.Set("path", p)
	return h.base + agentproto.SyncFilePath + "?" + q.Encode()
}

func (h *httpRemote) Get(ctx context.Context, p string) (foldersync.Entry, io.ReadCloser, error) {
	var e foldersync.Entry
	ctx, cancel := context.WithCancel(ctx)
	t := time.AfterFunc(syncIdle, cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.fileURL(p, url.Values{}), nil)
	if err != nil {
		t.Stop()
		cancel()
		return e, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	resp, err := h.c.Do(req)
	if err != nil {
		t.Stop()
		cancel()
		return e, nil, remoteErr(err)
	}
	fail := func(err error) (foldersync.Entry, io.ReadCloser, error) {
		t.Stop()
		resp.Body.Close()
		cancel()
		return e, nil, err
	}
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return fail(remoteErr(httpError(resp, data)))
	}
	if err := json.Unmarshal([]byte(resp.Header.Get(agentproto.EntryHeader)), &e); err != nil {
		return fail(fmt.Errorf("the NAS sent no valid %s", agentproto.EntryHeader))
	}
	t.Reset(syncIdle)
	return e, downloadBody{idleReader{resp.Body, t}, resp.Body, cancel}, nil
}

func (h *httpRemote) Put(ctx context.Context, p string, e foldersync.Entry, sha string, expect *foldersync.Entry, body io.Reader) (foldersync.Entry, error) {
	var out foldersync.Entry
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	t := time.AfterFunc(syncIdle, cancel)
	defer t.Stop()
	q := url.Values{}
	q.Set("size", strconv.FormatInt(e.Size, 10))
	q.Set("mtime", strconv.FormatInt(e.MTime, 10))
	q.Set("sha256", sha)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, h.fileURL(p, q), idleReader{body, t})
	if err != nil {
		return out, err
	}
	req.ContentLength = e.Size
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Authorization", "Bearer "+h.token)
	if expect != nil {
		meta, _ := json.Marshal(expect)
		req.Header.Set(agentproto.ExpectHeader, string(meta))
	}
	resp, err := h.c.Do(req)
	if err != nil {
		return out, remoteErr(err)
	}
	defer resp.Body.Close()
	// The NAS checks and syncs the file to disk before it answers.
	t.Reset(syncCall)
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return out, remoteErr(err)
	}
	if resp.StatusCode != http.StatusOK {
		return out, remoteErr(httpError(resp, data))
	}
	return out, json.Unmarshal(data, &out)
}
