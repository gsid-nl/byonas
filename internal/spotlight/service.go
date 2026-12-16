// Package spotlight is the search index behind Finder's search field on an SMB
// share. A Mac asks Samba, Samba asks an Elasticsearch server, and this is
// the small part of one that Samba needs: a list of the names, sizes and dates
// of the files in the shares that have the search on, kept current with news
// from the kernel. It does not look inside files.
package spotlight

import (
	"context"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	"github.com/gsid-nl/byonas/internal/smb"
	"github.com/gsid-nl/byonas/internal/statedir"
)

// Service keeps the index of the shares that have Spotlight search on, and
// answers Samba's searches in it. Without such a share it does nothing.
type Service struct {
	Log     *slog.Logger
	File    string                   // the index
	Address string                   // where Samba asks
	Shares  func() ([]string, error) // the folders of those shares

	kick chan struct{}
	mu   sync.Mutex
	st   smb.Search
}

// NewService returns the Service of this machine.
func NewService(log *slog.Logger, shares func() ([]string, error)) *Service {
	return &Service{
		Log: log, File: filepath.Join(statedir.Dir, "search.db"), Address: net.JoinHostPort(smb.SearchAddress, smb.SearchPort), Shares: shares,
		kick: make(chan struct{}, 1),
	}
}

// Changed tells the Service that the shares changed.
func (s *Service) Changed() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// Status says how the index is.
func (s *Service) Status() smb.Search {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st
}

func (s *Service) set(f func(*smb.Search)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.st)
}

// look is how often the shares and the mounts are looked at: someone may
// change smb.conf by hand, or mount a dataset.
const look = time.Minute

// settle is how long news waits for more news, so that a file that is written
// in steps is read once.
const settle = 2 * time.Second

// again is how often file systems that send no news are walked.
const again = 6 * time.Hour

// Run works until ctx is done.
func (s *Service) Run(ctx context.Context) {
	for ctx.Err() == nil {
		err := s.serve(ctx)
		if damaged(err) {
			s.Log.Warn("search index damaged: made again", "err", err)
			if err = removeIndex(s.File); err == nil {
				continue
			}
		}
		if err != nil && ctx.Err() == nil {
			s.Log.Error("search index", "err", err)
		}
		s.set(func(st *smb.Search) {
			*st = smb.Search{}
			if err != nil {
				st.Error = err.Error()
			}
		})
		select {
		case <-ctx.Done():
		case <-s.kick:
		case <-time.After(look):
		}
	}
}

// top is the folder of a share: path as smb.conf has it, which Samba's
// requests and answers use, and real without links, which the index uses. ino
// and dev tell that another disk was mounted there.
type top struct {
	path, real string
	ino, dev   uint64
}

func (s *Service) tops() ([]top, error) {
	paths, err := s.Shares()
	if err != nil {
		return nil, err
	}
	var list []top
	for _, p := range paths {
		t := top{path: p, real: p}
		if real, err := filepath.EvalSymlinks(p); err == nil {
			t.real = real
		}
		var st unix.Stat_t
		if err := unix.Stat(t.real, &st); err == nil {
			t.ino, t.dev = st.Ino, st.Dev
		}
		if t.real != "/" {
			list = append(list, t)
		}
	}
	return list, nil
}

// roots are the folders to walk: those of the shares, without one that is
// inside another.
func roots(tops []top) []string {
	var all, outer []string
	for _, t := range tops {
		all = append(all, t.real)
	}
	slices.Sort(all)
	for _, p := range all {
		if !insideAny(p, outer) {
			outer = append(outer, p)
		}
	}
	return outer
}

// searchIn searches in scope, a folder in one of the shares.
func searchIn(ctx context.Context, x *index, tops []top, scope, query string) ([]string, error) {
	var in *top
	for i, t := range tops {
		if inside(scope, t.path) && (in == nil || len(t.path) > len(in.path)) {
			in = &tops[i]
		}
	}
	if in == nil {
		return nil, nil
	}
	paths, err := x.search(ctx, in.real+scope[len(in.path):], query, MaxResults)
	if in.real != in.path {
		for i, p := range paths {
			paths[i] = in.path + p[len(in.real):]
		}
	}
	return paths, err
}

// serve answers searches and keeps the index current, until ctx is done or no
// share has the search on.
func (s *Service) serve(ctx context.Context) error {
	tops, err := s.tops()
	if err != nil {
		return err
	}
	if len(tops) == 0 {
		return removeIndex(s.File)
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	x, err := openIndex(s.File)
	if err != nil {
		return err
	}
	defer x.close()
	w, err := x.writer(ctx)
	if err != nil {
		return err
	}
	defer w.close()
	ln, err := net.Listen("tcp", s.Address)
	if err != nil {
		return err
	}
	k := &keeper{Service: s, walker: &walker{writer: w, log: s.Log}, broken: make(chan error, 1)}
	k.shares.Store(&tops)
	srv := &server{
		search: func(ctx context.Context, scope, query string) ([]string, error) {
			return searchIn(ctx, x, *k.shares.Load(), scope, query)
		},
		fail: k.failed,
	}
	h := srv.http(fromSamba)
	go h.Serve(ln)
	defer h.Close()
	if k.news, err = newWatcher(s.Log); err != nil {
		return err
	}
	defer k.news.close()
	s.Log.Info("search index", "shares", roots(tops), "address", s.Address)
	return k.keep()
}

// keeper keeps the index current while serve runs.
type keeper struct {
	*Service
	*walker
	news   *watcher
	shares atomic.Pointer[[]top]
	broken chan error // an index that a search found damaged

	mounts []mount
	quiet  []string // mount points that send no news
	walked time.Time
}

func (k *keeper) failed(err error) {
	k.Log.Warn("search", "err", err)
	if damaged(err) {
		select {
		case k.broken <- err:
		default:
		}
	}
}

func (k *keeper) keep() error {
	tick := time.NewTicker(look)
	defer tick.Stop()
	for lost := true; ; {
		tops, err := k.tops()
		if err != nil || len(tops) == 0 {
			return err // without shares Run removes the index
		}
		mounts, err := mountsOf(roots(tops))
		if err != nil {
			return err
		}
		same := slices.Equal(tops, *k.shares.Load()) && slices.Equal(mounts, k.mounts)
		if lost || !same || len(k.quiet) > 0 && time.Since(k.walked) > again {
			k.shares.Store(&tops)
			if err := k.walkAll(roots(tops), mounts); err != nil {
				return err
			}
			lost = false
		}
		select {
		case <-k.ctx.Done():
			return nil
		case err := <-k.broken:
			return err
		case <-k.kick:
		case <-tick.C:
		case <-k.news.ready:
			select {
			case <-k.ctx.Done():
				return nil
			case <-time.After(settle):
			}
			if lost, err = k.hear(roots(tops)); err != nil {
				return err
			}
		}
	}
}

// walkAll brings the whole index in line with the shares.
func (k *keeper) walkAll(roots []string, mounts []mount) error {
	k.set(func(st *smb.Search) { *st = smb.Search{On: true, Indexing: true, Files: k.files, Updated: st.Updated} })
	// The kernel sends news from before the walk starts, so that nothing
	// falls between them.
	if !slices.Equal(mounts, k.mounts) {
		k.skip = map[string]bool{}
		var near []mount
		for _, m := range mounts {
			if m.elsewhere() && insideAny(m.point, roots) && !slices.Contains(roots, m.point) {
				k.skip[m.point] = true
			} else {
				near = append(near, m)
			}
		}
		k.quiet, k.mounts = k.news.watch(near), mounts
	}
	before, err := k.known()
	if err != nil {
		return err
	}
	for _, old := range before {
		if !insideAny(old, roots) || k.skip[old] {
			if err := k.removeTree(old); err != nil {
				return err
			}
		}
	}
	k.seen = func() { k.set(func(st *smb.Search) { st.Files = k.files }) }
	for _, r := range roots {
		// A folder that is gone, or empty while the index has files in it, is
		// most likely on a disk that is not mounted now. What the index has
		// of it stays for when it is back: Samba leaves out files that are
		// not there.
		if names, err := os.ReadDir(r); len(names) == 0 && slices.ContainsFunc(before, func(p string) bool { return inside(p, r) }) {
			k.Log.Warn("search index: nothing in the folder of a share", "folder", r, "err", err)
			continue
		}
		if err := k.walk(r); err != nil {
			return err
		}
	}
	if err := k.save(true); err != nil {
		return err
	}
	k.walked = time.Now()
	k.set(func(st *smb.Search) {
		st.Indexing, st.Files, st.Updated, st.Quiet = false, k.files, &k.walked, k.quiet
	})
	return nil
}

// hear reads the news of changes into the index. lost: there was too much of
// it, and only a walk helps.
func (k *keeper) hear(roots []string) (lost bool, err error) {
	list, lost := k.news.take(roots)
	if lost || len(list) == 0 {
		return lost, nil
	}
	for _, c := range list {
		if err := k.apply(c.dir, c.name); err != nil {
			return false, err
		}
	}
	if err := k.save(true); err != nil {
		return false, err
	}
	now := time.Now()
	k.set(func(st *smb.Search) { st.Files, st.Updated = k.files, &now })
	return false, nil
}
