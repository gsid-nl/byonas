package backup

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// Browsing and downloading run on the NAS with byonas's own key to each
// repository, so they work while the machine itself is off. They only
// read: restic runs with --no-lock and changes nothing in the repository.

// MaxEntries is the most entries of one folder byonas lists.
const MaxEntries = 5000

// SnapshotsArgs are the arguments of backup.snapshots.
type SnapshotsArgs struct {
	Name string `json:"name"`
}

// ListArgs are the arguments of backup.ls: the folder Path in a snapshot.
type ListArgs struct {
	Name     string `json:"name"`
	Snapshot string `json:"snapshot"`
	Path     string `json:"path"`
}

// DumpArgs are the arguments of backup.dump: a file as it is, or a folder
// (or a file) as a zip file.
type DumpArgs struct {
	Name     string `json:"name"`
	Snapshot string `json:"snapshot"`
	Path     string `json:"path"`
	Zip      bool   `json:"zip"`
}

// Listing is one folder of a snapshot.
type Listing struct {
	Path    string  `json:"path"`
	Entries []Entry `json:"entries"`
	// More: the folder has more than MaxEntries entries; the first are here.
	More bool `json:"more,omitempty"`
}

// Entry is a file, folder or link in a snapshot.
type Entry struct {
	Name string `json:"name"`
	// Type is restic's: dir, file, symlink, dev, chardev, fifo, socket.
	Type  string    `json:"type"`
	Path  string    `json:"path"`
	Size  int64     `json:"size"`
	Mtime time.Time `json:"mtime"`
}

// Download is what backup.dump says about the bytes that follow.
type Download struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
}

var snapshotID = regexp.MustCompile(`^[0-9a-f]{8,64}$`)

// CheckSnapshotPath refuses a snapshot id or a path in a snapshot that is
// not one: restic gets them as arguments, so neither may look like an
// option or hold more than one path.
func CheckSnapshotPath(snapshot, p string) error {
	if !snapshotID.MatchString(snapshot) {
		return rpc.BadRequest("not a snapshot: %q", snapshot)
	}
	if !strings.HasPrefix(p, "/") || path.Clean(p) != p || len(p) > 4096 || strings.ContainsAny(p, "\x00\n\r") {
		return rpc.BadRequest("not a path in a snapshot: %q", p)
	}
	return nil
}

// repo is the repository of machine name and byonas's key to it.
func (m *Manager) repo(name string) (string, string, error) {
	if err := CheckName(name); err != nil {
		return "", "", rpc.BadRequest("%v", err)
	}
	cfg, err := readConfig(m.DefaultFile)
	if err != nil {
		return "", "", err
	}
	if cfg.Dir == "" {
		return "", "", rpc.BadRequest("backups are not set up")
	}
	dir := filepath.Join(cfg.Dir, name)
	if !exists(filepath.Join(dir, "config")) {
		return "", "", rpc.BadRequest("there is no repository for %s", name)
	}
	key, err := os.ReadFile(filepath.Join(m.KeyDir, name+".key"))
	if err != nil {
		return "", "", rpc.BadRequest("byonas has no key to the repository of %s", name)
	}
	return dir, strings.TrimSpace(string(key)), nil
}

// Snapshots lists the backups of a machine, the newest first.
func (m *Manager) Snapshots(ctx context.Context, a SnapshotsArgs) ([]Snapshot, error) {
	dir, key, err := m.repo(a.Name)
	if err != nil {
		return nil, err
	}
	r, err := m.runner()
	if err != nil {
		return nil, err
	}
	out, err := r.run(ctx, dir, key, "", "snapshots", "--json", "--no-lock")
	if err != nil {
		return nil, &rpc.Error{Code: rpc.CodeFailed, Message: err.Error()}
	}
	var list []resticSnapshot
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, fmt.Errorf("restic snapshots: %w", err)
	}
	snaps := make([]Snapshot, 0, len(list))
	for i := range list {
		snaps = append(snaps, *list[i].snapshot())
	}
	slices.SortFunc(snaps, func(a, b Snapshot) int { return b.Time.Compare(a.Time) })
	return snaps, nil
}

// List is one folder of a snapshot. A snapshot never changes, so a folder
// once read is kept: opening the key alone takes restic a second.
func (m *Manager) List(ctx context.Context, a ListArgs) (Listing, error) {
	if err := CheckSnapshotPath(a.Snapshot, a.Path); err != nil {
		return Listing{}, err
	}
	dir, key, err := m.repo(a.Name)
	if err != nil {
		return Listing{}, err
	}
	ck := a.Name + "\x00" + a.Snapshot + "\x00" + a.Path
	m.cacheMu.Lock()
	l, ok := m.listings[ck]
	m.cacheMu.Unlock()
	if ok {
		return l, nil
	}
	r, err := m.runner()
	if err != nil {
		return Listing{}, err
	}
	out, closer, err := r.start(ctx, dir, key, "ls", "--json", "--no-lock", a.Snapshot, a.Path)
	if err != nil {
		return Listing{}, err
	}
	defer closer.Close()
	l, err = parseListing(out, a.Path)
	if err != nil {
		return Listing{}, err
	}
	m.cacheMu.Lock()
	if len(m.listings) >= 500 {
		clear(m.listings)
	}
	m.listings[ck] = l
	m.cacheMu.Unlock()
	return l, nil
}

// parseListing reads restic ls --json for folder p: a line for the
// snapshot, then one per node of p and on the way to it; only p's own
// entries count. Folders first, then by name.
func parseListing(r *bufio.Reader, p string) (Listing, error) {
	l := Listing{Path: p, Entries: []Entry{}}
	found := p == "/"
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			var n struct {
				Name  string    `json:"name"`
				Type  string    `json:"type"`
				Path  string    `json:"path"`
				Size  int64     `json:"size"`
				Mtime time.Time `json:"mtime"`
			}
			if json.Unmarshal(line, &n) == nil && n.Name != "" && n.Path != "" {
				switch {
				case n.Path == p:
					found = true
					if n.Type != "dir" {
						return l, rpc.BadRequest("%s is not a folder in this backup", p)
					}
				case path.Dir(n.Path) == p && len(l.Entries) < MaxEntries:
					l.Entries = append(l.Entries, Entry(n))
				case path.Dir(n.Path) == p:
					l.More = true
				}
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return l, err
		}
	}
	if !found {
		return l, rpc.BadRequest("%s is not in this backup", p)
	}
	slices.SortFunc(l.Entries, func(a, b Entry) int {
		if (a.Type == "dir") != (b.Type == "dir") {
			if a.Type == "dir" {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return l, nil
}

// Dump starts the download of a file, or of a folder as a zip file. It
// answers once restic has sent the first bytes, so a path that is not in
// the snapshot is an error and not an empty download.
func (m *Manager) Dump(ctx context.Context, a DumpArgs) (Download, io.ReadCloser, error) {
	if err := CheckSnapshotPath(a.Snapshot, a.Path); err != nil {
		return Download{}, nil, err
	}
	dir, key, err := m.repo(a.Name)
	if err != nil {
		return Download{}, nil, err
	}
	r, err := m.runner()
	if err != nil {
		return Download{}, nil, err
	}
	args := []string{"dump", "--no-lock"}
	d := Download{Filename: path.Base(a.Path), ContentType: "application/octet-stream"}
	if a.Path == "/" {
		d.Filename = a.Name + "-" + a.Snapshot[:8]
	}
	if a.Zip {
		args = append(args, "--archive", "zip")
		d.Filename += ".zip"
		d.ContentType = "application/zip"
	}
	out, closer, err := r.start(ctx, dir, key, append(args, dumpSource(a.Snapshot, a.Path)...)...)
	if err != nil {
		return Download{}, nil, err
	}
	if _, err := out.Peek(1); err != nil && !errors.Is(err, io.EOF) {
		closer.Close()
		return Download{}, nil, err
	}
	return d, readCloser{out, closer}, nil
}

// dumpSource is what restic dumps for path: the folder that holds it, and
// its name in there, so a zip file holds Documents/... and not the whole
// path home/dev/Documents/....
func dumpSource(snapshot, p string) []string {
	if p == "/" {
		return []string{snapshot, "/"}
	}
	dir, base := path.Split(p)
	if dir != "/" {
		snapshot += ":" + strings.TrimSuffix(dir, "/")
	}
	return []string{snapshot, "/" + base}
}

type readCloser struct {
	io.Reader
	io.Closer
}

// HandleSnapshots is backup.snapshots.
func (m *Manager) HandleSnapshots(ctx context.Context, raw json.RawMessage) (any, error) {
	var a SnapshotsArgs
	if err := rpc.DecodeArgs(raw, &a); err != nil {
		return nil, err
	}
	return m.Snapshots(ctx, a)
}

// HandleList is backup.ls.
func (m *Manager) HandleList(ctx context.Context, raw json.RawMessage) (any, error) {
	var a ListArgs
	if err := rpc.DecodeArgs(raw, &a); err != nil {
		return nil, err
	}
	return m.List(ctx, a)
}

// HandleDump is backup.dump, a stream action.
func (m *Manager) HandleDump(ctx context.Context, raw json.RawMessage) (any, io.ReadCloser, error) {
	var a DumpArgs
	if err := rpc.DecodeArgs(raw, &a); err != nil {
		return nil, nil, err
	}
	d, body, err := m.Dump(ctx, a)
	if err != nil {
		return nil, nil, err
	}
	return d, body, nil
}
