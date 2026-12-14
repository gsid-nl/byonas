package foldersync

import (
	"errors"
	"sync"
	"time"
)

// Watching a synced folder: Watch (watch_linux.go) calls back when
// something in it changes, so a round can start at once instead of at the
// next full round. Its own temporary files and the trash do not count.

// ErrNoWatch: this system cannot watch a folder.
var ErrNoWatch = errors.New("watching folders is not supported here")

// ErrTooManyFolders: the folder has more folders than the system lets a
// program watch (fs.inotify.max_user_watches).
var ErrTooManyFolders = errors.New("too many folders to watch: raise fs.inotify.max_user_watches")

// Settle times callbacks: after a change, Settle waits until nothing
// changed for Quiet, but no longer than Most after the first change.
const (
	Quiet = 2 * time.Second
	Most  = 10 * time.Second
)

// Settler calls fn once changes settle (Quiet, Most).
type Settler struct {
	fn    func()
	now   func() time.Time
	mu    sync.Mutex
	first time.Time
	t     *time.Timer
}

// NewSettler returns a Settler that calls fn.
func NewSettler(fn func()) *Settler {
	s := &Settler{now: time.Now}
	s.fn = func() {
		s.mu.Lock()
		s.first = time.Time{}
		s.mu.Unlock()
		fn()
	}
	return s
}

// Changed says something changed.
func (s *Settler) Changed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.first.IsZero() {
		s.first = now
	}
	wait := max(min(Quiet, Most-now.Sub(s.first)), 0)
	if s.t == nil {
		s.t = time.AfterFunc(wait, s.fn)
	} else {
		s.t.Reset(wait)
	}
}

// Stop drops a change that waits.
func (s *Settler) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.t != nil {
		s.t.Stop()
	}
}
