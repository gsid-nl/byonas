package foldersync

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/statedir"
)

// The NAS side: byonasd keeps the list of synced folders and does every
// file operation in them for byonas-web, which serves the agents. A path
// never leaves its synced folder (os.Root); new files and folders belong
// to whoever owns the synced folder.

// Sync is a folder on a machine kept the same as a folder on the NAS.
type Sync struct {
	ID      string `json:"id"`
	Machine string `json:"machine"`
	Local   string `json:"local"`  // the folder on the machine
	Folder  string `json:"folder"` // the folder on the NAS
	Paused  bool   `json:"paused,omitempty"`
	// Allow is when the person said yes to a large delete (see
	// TooManyDeletes): a round that stopped for one before then goes on.
	Allow *time.Time `json:"allow,omitempty"`
	// Watched: byonasd sees changes in Folder as they happen; Changed
	// counts them since byonasd started. Not stored.
	Watched bool   `json:"watched,omitempty"`
	Changed uint64 `json:"changed,omitempty"`
}

// Names byonas uses in a synced folder on the NAS.
const (
	TrashDir  = ".byonas-trash"
	tmpPrefix = ".byonas-tmp-"
	// TrashDays is how long a deleted file stays in the trash.
	TrashDays = 30
)

// CodeChanged: the file on the NAS is no longer what the agent planned
// with; the next round sees it as it is now.
const CodeChanged = "changed"

// Store is the NAS side.
type Store struct {
	File string // the list of synced folders, JSON
	Log  *slog.Logger
	now  func() time.Time
	mu   sync.Mutex

	wOnce sync.Once
	ws    *watches
}

// NewStore returns the store of this machine.
func NewStore(log *slog.Logger) *Store {
	return &Store{File: filepath.Join(statedir.Dir, "foldersync.json"), Log: log, now: time.Now}
}

func (s *Store) read() ([]Sync, error) {
	b, err := os.ReadFile(s.File)
	if errors.Is(err, fs.ErrNotExist) {
		return []Sync{}, nil
	}
	if err != nil {
		return nil, err
	}
	var list []Sync
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("%s: %w", s.File, err)
	}
	return list, nil
}

func (s *Store) write(list []Sync) error {
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.File + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.File)
}

// Syncs returns the synced folders of a machine, or all for "".
func (s *Store) Syncs(machine string) ([]Sync, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.read()
	if err != nil {
		return nil, err
	}
	out := []Sync{}
	for _, x := range list {
		if machine == "" || x.Machine == machine {
			x.Watched, x.Changed = s.watched(x.ID)
			out = append(out, x)
		}
	}
	return out, nil
}

// systemDirs are never synced, nor anything in them.
var systemDirs = []string{"/etc", "/root", "/boot", "/usr", "/bin", "/sbin", "/lib", "/lib64", "/var", "/proc", "/sys", "/dev", "/run", "/tmp", "/opt", "/srv/byonas"}

// checkFolder says why a folder on the NAS cannot be synced.
func checkFolder(dir string) error {
	if err := checkName(dir); err != nil {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return rpc.BadRequest("%s: %v", dir, errors.Unwrap(err))
	}
	if !st.IsDir() {
		return rpc.BadRequest("%s is not a folder", dir)
	}
	return nil
}

// checkName says why a path on the NAS cannot be a synced folder.
func checkName(dir string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return rpc.BadRequest("%q is not a full, clean path", dir)
	}
	if strings.Count(dir, "/") < 2 {
		return rpc.BadRequest("%s is too high up: pick a folder inside a pool or disk", dir)
	}
	for _, d := range systemDirs {
		if dir == d || strings.HasPrefix(dir, d+"/") {
			return rpc.BadRequest("%s is a system folder", dir)
		}
	}
	return nil
}

// within says whether one folder is the other or lies inside it.
func within(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// Add adds a synced folder; its ID is new.
func (s *Store) Add(x Sync) (Sync, error) {
	if x.Machine == "" || !filepath.IsAbs(x.Local) && !isWindowsAbs(x.Local) {
		return Sync{}, rpc.BadRequest("name the machine and the full path of its folder")
	}
	// A folder that is not there yet is made, in a folder that is.
	create := false
	if _, err := os.Lstat(x.Folder); errors.Is(err, fs.ErrNotExist) {
		if err := checkName(x.Folder); err != nil {
			return Sync{}, err
		}
		if st, err := os.Lstat(filepath.Dir(x.Folder)); err != nil || !st.IsDir() {
			return Sync{}, rpc.BadRequest("%s is not a folder on the NAS", filepath.Dir(x.Folder))
		}
		create = true
	} else if err := checkFolder(x.Folder); err != nil {
		return Sync{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.read()
	if err != nil {
		return Sync{}, err
	}
	for _, o := range list {
		if within(o.Folder, x.Folder) {
			return Sync{}, rpc.BadRequest("%s overlaps %s, which %s already syncs", x.Folder, o.Folder, o.Machine)
		}
		if o.Machine == x.Machine && within(o.Local, x.Local) {
			return Sync{}, rpc.BadRequest("%s on %s overlaps %s, which is synced already", x.Local, x.Machine, o.Local)
		}
	}
	if create {
		r, err := os.OpenRoot(filepath.Dir(x.Folder))
		if err != nil {
			return Sync{}, err
		}
		err = r.Mkdir(filepath.Base(x.Folder), 0o755)
		if err == nil {
			owner(r, filepath.Base(x.Folder))
		}
		r.Close()
		if err != nil {
			return Sync{}, fmt.Errorf("making %s: %w", x.Folder, err)
		}
	}
	var id [6]byte
	rand.Read(id[:])
	x.ID = hex.EncodeToString(id[:])
	if err := s.write(append(list, x)); err != nil {
		return Sync{}, err
	}
	s.rewatch()
	s.Log.Info("folder sync added", "id", x.ID, "machine", x.Machine, "local", x.Local, "folder", x.Folder)
	return x, nil
}

func isWindowsAbs(p string) bool {
	return len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

// Remove stops syncing a folder; its files stay on both sides.
func (s *Store) Remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.read()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(list, func(x Sync) bool { return x.ID == id })
	if i < 0 {
		return rpc.BadRequest("there is no folder sync %s", id)
	}
	list = slices.Delete(list, i, i+1)
	defer s.rewatch()
	return s.write(list)
}

// SetPaused pauses or resumes a sync.
func (s *Store) SetPaused(id string, paused bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.read()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(list, func(x Sync) bool { return x.ID == id })
	if i < 0 {
		return rpc.BadRequest("there is no folder sync %s", id)
	}
	list[i].Paused = paused
	defer s.rewatch()
	return s.write(list)
}

// SetAllow lets the next round of a sync delete what it stopped for.
func (s *Store) SetAllow(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.read()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(list, func(x Sync) bool { return x.ID == id })
	if i < 0 {
		return rpc.BadRequest("there is no folder sync %s", id)
	}
	now := s.now()
	list[i].Allow = &now
	return s.write(list)
}

// root opens the synced folder of a machine's sync.
func (s *Store) root(machine, id string) (*os.Root, Sync, error) {
	list, err := s.Syncs(machine)
	if err != nil {
		return nil, Sync{}, err
	}
	i := slices.IndexFunc(list, func(x Sync) bool { return x.ID == id })
	if i < 0 {
		return nil, Sync{}, rpc.BadRequest("%s has no folder sync %s", machine, id)
	}
	r, err := os.OpenRoot(list[i].Folder)
	if err != nil {
		return nil, Sync{}, rpc.Unavailable("the synced folder %s: %v", list[i].Folder, errors.Unwrap(err))
	}
	return r, list[i], nil
}

// checkPath says why a path is not one an agent may use: it must be
// relative, clean, and not byonas's own.
func checkPath(p string) error {
	if !fs.ValidPath(p) || p == "." {
		return rpc.BadRequest("not a path in the synced folder: %q", p)
	}
	first, _, _ := strings.Cut(p, "/")
	if first == TrashDir || strings.HasPrefix(path.Base(p), tmpPrefix) {
		return rpc.BadRequest("%s is byonas's own", p)
	}
	return nil
}

// entryOf is a file or folder as the agent compares it.
func entryOf(fi fs.FileInfo) (Entry, bool) {
	switch {
	case fi.Mode().IsRegular():
		return Entry{Kind: File, Size: fi.Size(), MTime: fi.ModTime().UnixNano()}, true
	case fi.IsDir():
		return Entry{Kind: Dir}, true
	}
	return Entry{}, false // links, devices, sockets: not synced
}

// MaxEntries is the most files and folders a synced folder may hold.
const MaxEntries = 500_000

// List returns every file and folder in a synced folder. Temporary files
// a broken upload left are removed after a day.
func (s *Store) List(machine, id string) (map[string]Entry, error) {
	r, _, err := s.root(machine, id)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return walk(r, s.now().Add(-24*time.Hour))
}

// walk lists a synced folder: its files and folders, not byonas's own
// names, links or devices. Temporary files older than stale are removed:
// an upload or download that broke off left them.
func walk(r *os.Root, stale time.Time) (map[string]Entry, error) {
	out := map[string]Entry{}
	err := fs.WalkDir(r.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		if p == TrashDir {
			return fs.SkipDir
		}
		if strings.HasPrefix(d.Name(), tmpPrefix) {
			if fi, err := d.Info(); err == nil && fi.ModTime().Before(stale) {
				r.Remove(p)
			}
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil // gone meanwhile
		}
		if e, ok := entryOf(fi); ok {
			out[p] = e
		}
		if len(out) > MaxEntries {
			return fmt.Errorf("more than %d files and folders: too many to sync", MaxEntries)
		}
		return nil
	})
	return out, err
}

// current is what the NAS has at p, nil for nothing.
func current(r *os.Root, p string) (*Entry, error) {
	fi, err := r.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	e, ok := entryOf(fi)
	if !ok {
		return nil, rpc.BadRequest("%s is neither a file nor a folder", p)
	}
	return &e, nil
}

// matches says whether what is there is what the agent expects.
func matches(cur, expect *Entry) bool {
	if cur == nil || expect == nil {
		return cur == nil && expect == nil
	}
	if cur.Kind != expect.Kind {
		return false
	}
	return cur.Kind == Dir || (cur.Size == expect.Size && cur.MTime == expect.MTime)
}

func changedErr(p string) error {
	return &rpc.Error{Code: CodeChanged, Message: p + " changed on the NAS meanwhile"}
}

// Hash returns the sha256 of files in a synced folder.
func (s *Store) Hash(machine, id string, paths []string) (map[string]string, error) {
	if len(paths) > 1000 {
		return nil, rpc.BadRequest("at most 1000 files at a time")
	}
	r, _, err := s.root(machine, id)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	out := map[string]string{}
	for _, p := range paths {
		if err := checkPath(p); err != nil {
			return nil, err
		}
		f, err := r.Open(p)
		if err != nil {
			continue // gone: the next round sees that
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		f.Close()
		if err == nil {
			out[p] = hex.EncodeToString(h.Sum(nil))
		}
	}
	return out, nil
}

// Open opens a file in a synced folder, for the agent to download.
func (s *Store) Open(machine, id, p string) (Entry, io.ReadCloser, error) {
	if err := checkPath(p); err != nil {
		return Entry{}, nil, err
	}
	r, _, err := s.root(machine, id)
	if err != nil {
		return Entry{}, nil, err
	}
	defer r.Close()
	f, err := r.Open(p)
	if errors.Is(err, fs.ErrNotExist) {
		return Entry{}, nil, changedErr(p)
	}
	if err != nil {
		return Entry{}, nil, err
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		f.Close()
		return Entry{}, nil, rpc.BadRequest("%s is not a file", p)
	}
	e, _ := entryOf(fi)
	return e, f, nil
}

// PutArgs are the arguments of an upload.
type PutArgs struct {
	Machine string `json:"machine"`
	Sync    string `json:"sync"`
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	MTime   int64  `json:"mtime"`
	SHA256  string `json:"sha256"`
	// Expect is what the NAS had when the agent planned; nil: nothing.
	Expect *Entry `json:"expect"`
}

// Put writes a file the agent sends: to a temporary name next to it, then,
// when size and sha256 are right and the NAS still has what the agent
// expects, in its place.
func (s *Store) Put(ctx context.Context, a PutArgs, body io.Reader) (Entry, error) {
	if err := checkPath(a.Path); err != nil {
		return Entry{}, err
	}
	if a.Size < 0 || len(a.SHA256) != 64 {
		return Entry{}, rpc.BadRequest("an upload needs its size and sha256")
	}
	r, _, err := s.root(a.Machine, a.Sync)
	if err != nil {
		return Entry{}, err
	}
	defer r.Close()
	if cur, err := current(r, a.Path); err != nil {
		return Entry{}, err
	} else if !matches(cur, a.Expect) {
		return Entry{}, changedErr(a.Path)
	}
	var rnd [8]byte
	rand.Read(rnd[:])
	tmp := path.Join(path.Dir(a.Path), tmpPrefix+hex.EncodeToString(rnd[:]))
	f, err := r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o664)
	if errors.Is(err, fs.ErrNotExist) {
		return Entry{}, changedErr(path.Dir(a.Path)) // its folder is gone
	}
	if err != nil {
		return Entry{}, err
	}
	done := false
	defer func() {
		if !done {
			f.Close()
			r.Remove(tmp)
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(body, a.Size+1))
	if err != nil {
		return Entry{}, fmt.Errorf("receiving %s: %w", a.Path, err)
	}
	if n != a.Size || hex.EncodeToString(h.Sum(nil)) != a.SHA256 {
		return Entry{}, rpc.BadRequest("%s arrived as %d bytes with another sha256 than sent", a.Path, n)
	}
	if err := f.Sync(); err != nil {
		return Entry{}, err
	}
	if err := f.Close(); err != nil {
		return Entry{}, err
	}
	owner(r, tmp)
	t := time.Unix(0, a.MTime)
	if err := r.Chtimes(tmp, t, t); err != nil {
		return Entry{}, err
	}
	if cur, err := current(r, a.Path); err != nil {
		return Entry{}, err
	} else if !matches(cur, a.Expect) {
		return Entry{}, changedErr(a.Path)
	}
	if err := r.Rename(tmp, a.Path); err != nil {
		return Entry{}, err
	}
	done = true
	cur, err := current(r, a.Path)
	if err != nil || cur == nil {
		return Entry{}, fmt.Errorf("%s after writing: %v", a.Path, err)
	}
	return *cur, nil
}

// Mkdir makes a folder in a synced folder; one that is there is fine.
func (s *Store) Mkdir(machine, id, p string) (Entry, error) {
	if err := checkPath(p); err != nil {
		return Entry{}, err
	}
	r, _, err := s.root(machine, id)
	if err != nil {
		return Entry{}, err
	}
	defer r.Close()
	err = r.Mkdir(p, 0o775)
	switch {
	case err == nil:
		owner(r, p)
	case errors.Is(err, fs.ErrExist):
		if cur, _ := current(r, p); cur == nil || cur.Kind != Dir {
			return Entry{}, changedErr(p)
		}
	case errors.Is(err, fs.ErrNotExist):
		return Entry{}, changedErr(path.Dir(p))
	default:
		return Entry{}, err
	}
	return Entry{Kind: Dir}, nil
}

// Delete moves a file or folder to the trash of the synced folder, when it
// is still what the agent expects.
func (s *Store) Delete(machine, id, p string, expect Entry) error {
	if err := checkPath(p); err != nil {
		return err
	}
	r, _, err := s.root(machine, id)
	if err != nil {
		return err
	}
	defer r.Close()
	cur, err := current(r, p)
	if err != nil {
		return err
	}
	if cur == nil {
		return nil // gone already
	}
	if !matches(cur, &expect) {
		return changedErr(p)
	}
	now := s.now()
	dest := path.Join(TrashDir, now.Format("2006-01-02"), p)
	if _, err := r.Lstat(dest); err == nil {
		dest += " (deleted " + now.Format("150405.000") + ")"
	}
	if err := r.MkdirAll(path.Dir(dest), 0o775); err != nil {
		return err
	}
	return r.Rename(p, dest)
}

// CleanTrash empties what has been in the trashes longer than TrashDays.
func (s *Store) CleanTrash() {
	list, err := s.Syncs("")
	if err != nil {
		return
	}
	for _, x := range list {
		if err := CleanTrash(x.Folder, s.now()); err != nil {
			s.Log.Warn("folder sync trash", "folder", x.Folder, "err", err)
		}
	}
}

// CleanTrash empties the days in a synced folder's trash that are older
// than TrashDays; on the NAS and on the machine alike.
func CleanTrash(dir string, now time.Time) error {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer r.Close()
	cut := now.AddDate(0, 0, -TrashDays).Format("2006-01-02")
	days, _ := fs.ReadDir(r.FS(), TrashDir)
	var errs []error
	for _, d := range days {
		if _, err := time.Parse("2006-01-02", d.Name()); err == nil && d.Name() < cut {
			errs = append(errs, r.RemoveAll(path.Join(TrashDir, d.Name())))
		}
	}
	return errors.Join(errs...)
}
