package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/gsid-nl/byonas/internal/agentproto"
)

// The service writes how it goes to status.json, which every user on the
// machine may read: byonas-agent status and the tray icon read it, without
// root. It holds no passwords, no names of files that are being backed up
// and no names of files a sync had problems with.

const (
	// statusEvery is how often the service looks whether its status
	// changed; it writes the file when it did, and at least every
	// statusBeat, so a reader sees that it still runs.
	statusEvery = 2 * time.Second
	statusBeat  = time.Minute
	// StaleAfter: a status.json older than this is from a service that
	// does not run any more.
	StaleAfter = 3 * time.Minute
)

// Status is what status.json holds.
type Status struct {
	Version string    `json:"version"`
	Name    string    `json:"name"`
	URL     string    `json:"url"`
	Started time.Time `json:"started"`
	Written time.Time `json:"written"`
	// Reached is when a check-in last got through; Unreachable is since
	// when the check-ins fail, with Error. Unknown: byonas does not know
	// this machine any more.
	Reached     *time.Time `json:"reached,omitempty"`
	Unreachable *time.Time `json:"unreachable,omitempty"`
	Error       string     `json:"error,omitempty"`
	Unknown     bool       `json:"unknown,omitempty"`
	// The backup: what, how often, the one that runs and the last ones.
	Paths      []string             `json:"paths"`
	EveryHours int                  `json:"every_hours"`
	Running    *time.Time           `json:"running,omitempty"`
	Progress   *agentproto.Progress `json:"progress,omitempty"`
	Last       *agentproto.Run      `json:"last,omitempty"`
	LastGood   *time.Time           `json:"last_good,omitempty"`
	// Next is when the next backup starts, when byonas can be reached then.
	Next *time.Time `json:"next,omitempty"`
	// Restore is the restore that runs, or the last one.
	Restore *agentproto.RestoreRun `json:"restore,omitempty"`
	Syncs   []SyncStatus           `json:"syncs,omitempty"`
	// Stale is set by ReadStatus, never written: the service wrote the
	// file longer than StaleAfter ago, so it does not run.
	Stale bool `json:"stale,omitempty"`
}

// SyncStatus is how a synced folder goes, with the folder on the machine.
// Problems stays empty: Troubles says how many there were.
type SyncStatus struct {
	agentproto.SyncState
	Local    string `json:"local"`
	Troubles int    `json:"troubles,omitempty"`
}

// StatusFile is where the service keeps status.json.
func StatusFile(d Dirs) string { return filepath.Join(d.Status, "status.json") }

// Status is how the agent goes now.
func (a *Agent) Status() Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := Status{Version: Version, Name: a.cfg.Name, URL: a.cfg.URL, Started: a.started,
		Reached: a.reached, Unreachable: a.unreachable, Error: a.reachErr, Unknown: a.unknown,
		Paths: a.cfg.Settings.Paths, EveryHours: a.cfg.Settings.EveryHours, Running: a.running, Last: a.cfg.Last}
	if a.progress != nil {
		p := *a.progress
		p.CurrentFiles = nil
		s.Progress = &p
	}
	if !a.cfg.LastGood.IsZero() {
		t := a.cfg.LastGood
		s.LastGood = &t
	}
	if len(s.Paths) > 0 && a.running == nil {
		if t := nextBackup(a.cfg.Settings, a.cfg.LastGood, a.cfg.Last); !t.IsZero() {
			s.Next = &t
		}
	}
	if a.restore != nil {
		r := *a.restore
		s.Restore = &r
	}
	for _, st := range a.syncStates() {
		ss := SyncStatus{SyncState: st, Troubles: len(st.Problems)}
		ss.Problems = nil
		if r := a.syncs[st.ID]; r != nil {
			ss.Local = r.local
		}
		s.Syncs = append(s.Syncs, ss)
	}
	return s
}

// reach keeps how the last check-in went, with a.mu held.
func (a *Agent) reach(err error, unknown bool) {
	now := a.now()
	a.unknown = unknown
	if err == nil {
		a.reached, a.unreachable, a.reachErr = &now, nil, ""
		return
	}
	if a.unreachable == nil {
		a.unreachable = &now
	}
	a.reachErr = err.Error()
}

// statusLoop writes status.json until ctx ends.
func (a *Agent) statusLoop(ctx context.Context) {
	if a.Dirs.Status == "" {
		return
	}
	var last []byte
	var written time.Time
	failed := false
	t := time.NewTicker(statusEvery)
	defer t.Stop()
	for {
		s := a.Status()
		b, _ := json.Marshal(s)
		if now := a.now(); !bytes.Equal(b, last) || now.Sub(written) >= statusBeat {
			s.Written = now
			if err := writeStatus(a.Dirs.Status, s); err != nil {
				// A reader that has the file open makes the rename fail
				// on Windows: the next tick tries again.
				if !failed {
					a.Log.Warn("cannot write the status for the tray", "err", err)
				}
				failed = true
			} else {
				last, written, failed = b, now, false
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func writeStatus(dir string, s Status) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := openDir(dir); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	file := filepath.Join(dir, "status.json")
	tmp := file + ".new"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

// ErrNoStatus: there is no status.json, so the service does not run.
var ErrNoStatus = errors.New("the byonas agent does not run")

// ReadStatus reads status.json.
func ReadStatus(d Dirs) (*Status, error) {
	b, err := os.ReadFile(StatusFile(d))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoStatus
	}
	if err != nil {
		return nil, err
	}
	var s Status
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	s.Stale = time.Since(s.Written) > StaleAfter
	slices.SortFunc(s.Syncs, func(x, y SyncStatus) int {
		switch {
		case x.Local < y.Local:
			return -1
		case x.Local > y.Local:
			return 1
		}
		return 0
	})
	return &s, nil
}
