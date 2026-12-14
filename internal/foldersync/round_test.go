package foldersync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// storeRemote is the NAS side as the agent sees it, without HTTP between.
type storeRemote struct{ s *Store }

func changedAsErr(err error) error {
	var e *rpc.Error
	if errors.As(err, &e) && e.Code == CodeChanged {
		return ErrChanged
	}
	return err
}

func (r storeRemote) List(context.Context) (map[string]Entry, error) { return r.s.List("pc", "s1") }
func (r storeRemote) Hash(_ context.Context, paths []string) (map[string]string, error) {
	return r.s.Hash("pc", "s1", paths)
}
func (r storeRemote) Get(_ context.Context, p string) (Entry, io.ReadCloser, error) {
	e, body, err := r.s.Open("pc", "s1", p)
	return e, body, changedAsErr(err)
}
func (r storeRemote) Put(ctx context.Context, p string, e Entry, sha string, expect *Entry, body io.Reader) (Entry, error) {
	out, err := r.s.Put(ctx, PutArgs{Machine: "pc", Sync: "s1", Path: p, Size: e.Size, MTime: e.MTime, SHA256: sha, Expect: expect}, body)
	return out, changedAsErr(err)
}
func (r storeRemote) Mkdir(_ context.Context, p string) (Entry, error) {
	e, err := r.s.Mkdir("pc", "s1", p)
	return e, changedAsErr(err)
}
func (r storeRemote) Delete(_ context.Context, p string, expect Entry) error {
	return changedAsErr(r.s.Delete("pc", "s1", p, expect))
}

// pair is a folder on the machine and one on the NAS, synced.
type pair struct {
	t      *testing.T
	local  string
	nas    string
	round  *Round
	clock  time.Time
	result Result
}

func newPair(t *testing.T) *pair {
	s, nas := testStore(t)
	local := t.TempDir()
	return &pair{t: t, local: local, nas: nas, clock: time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC),
		round: &Round{Local: local, Remote: storeRemote{s}, Host: "pc", Now: func() time.Time { return time.Date(2026, 12, 14, 17, 30, 0, 0, time.UTC) }}}
}

// write puts a file on one side with a time of its own, as an edit does.
func (p *pair) write(dir, name, data string) {
	p.t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(name))
	os.MkdirAll(filepath.Dir(full), 0o755)
	if err := os.WriteFile(full, []byte(data), 0o644); err != nil {
		p.t.Fatal(err)
	}
	p.clock = p.clock.Add(time.Minute)
	os.Chtimes(full, p.clock, p.clock)
}

func quiet(r Result) bool {
	return r.Uploaded+r.Downloaded+r.DeletedHere+r.DeletedThere+r.Conflicts+r.Skipped+r.Deletes == 0 && len(r.Errors) == 0
}

func (p *pair) run() error {
	p.t.Helper()
	res, err := p.round.Run(context.Background())
	p.result = res
	return err
}

// tree is a side's files with their content, byonas's own names left out.
func tree(dir string) string {
	var out []string
	filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		rel, _ := filepath.Rel(dir, path)
		if rel == "." {
			return nil
		}
		if rel == TrashDir {
			return filepath.SkipDir
		}
		if d.IsDir() {
			out = append(out, rel+"/")
		} else {
			b, _ := os.ReadFile(path)
			out = append(out, rel+"="+string(b))
		}
		return nil
	})
	sort.Strings(out)
	return strings.Join(out, " ")
}

func (p *pair) same(want string) {
	p.t.Helper()
	l, n := tree(p.local), tree(p.nas)
	if l != want || n != want {
		p.t.Errorf("machine: %s\nNAS:     %s\nwant:    %s", l, n, want)
	}
}

func TestRoundFirstThenEdits(t *testing.T) {
	p := newPair(t)
	p.write(p.local, "a.txt", "A")
	p.write(p.local, "docs/b.txt", "B")
	p.write(p.nas, "c.txt", "C")
	if err := p.run(); err != nil {
		t.Fatal(err)
	}
	p.same("a.txt=A c.txt=C docs/ docs/b.txt=B")
	if p.result.Uploaded != 3 || p.result.Downloaded != 1 {
		t.Errorf("first round: %+v", p.result)
	}
	if err := p.run(); err != nil || !quiet(p.result) {
		t.Errorf("second round did %+v, %v", p.result, err)
	}

	p.write(p.local, "a.txt", "A2")
	p.write(p.nas, "c.txt", "C2")
	os.Remove(filepath.Join(p.local, "docs", "b.txt"))
	p.write(p.nas, "new/d.txt", "D")
	if err := p.run(); err != nil {
		t.Fatal(err)
	}
	p.same("a.txt=A2 c.txt=C2 docs/ new/ new/d.txt=D")
	if b, err := os.ReadFile(filepath.Join(p.nas, TrashDir, "2026-12-14", "docs", "b.txt")); err != nil || string(b) != "B" {
		t.Errorf("the NAS's copy of b.txt is not in its trash: %q %v", b, err)
	}

	os.RemoveAll(filepath.Join(p.nas, "new"))
	if err := p.run(); err != nil {
		t.Fatal(err)
	}
	p.same("a.txt=A2 c.txt=C2 docs/")
	if b, err := os.ReadFile(filepath.Join(p.local, TrashDir, "2026-12-14", "new", "d.txt")); err != nil || string(b) != "D" {
		t.Errorf("the machine's new/ is not in its trash: %q %v", b, err)
	}
	if err := p.run(); err != nil || !quiet(p.result) {
		t.Errorf("a quiet round did %+v, %v", p.result, err)
	}
}

func TestRoundConflict(t *testing.T) {
	p := newPair(t)
	p.write(p.local, "r.txt", "one")
	p.write(p.local, "s.txt", "same")
	if err := p.run(); err != nil {
		t.Fatal(err)
	}
	p.write(p.local, "r.txt", "mine")
	p.write(p.nas, "r.txt", "theirs")
	p.write(p.local, "s.txt", "both")
	p.write(p.nas, "s.txt", "both") // the same edit on both sides
	if err := p.run(); err != nil {
		t.Fatal(err)
	}
	if p.result.Conflicts != 1 {
		t.Errorf("conflicts = %+v", p.result)
	}
	if err := p.run(); err != nil { // the machine's version goes up now
		t.Fatal(err)
	}
	p.same("r (conflict pc 2026-12-14 1730).txt=mine r.txt=theirs s.txt=both")
}

func TestRoundChangeBeatsDelete(t *testing.T) {
	p := newPair(t)
	p.write(p.local, "x.txt", "1")
	p.run()
	os.Remove(filepath.Join(p.local, "x.txt"))
	p.write(p.nas, "x.txt", "2")
	if err := p.run(); err != nil {
		t.Fatal(err)
	}
	p.same("x.txt=2")
}

// TestRoundTooManyDeletes: an emptied folder on the machine deletes
// nothing on the NAS until byonas says so.
func TestRoundTooManyDeletes(t *testing.T) {
	p := newPair(t)
	for i := range 60 {
		p.write(p.local, fmt.Sprintf("f%02d", i), "x")
	}
	p.run()
	entries, _ := os.ReadDir(p.local)
	for _, e := range entries {
		os.Remove(filepath.Join(p.local, e.Name()))
	}
	if err := p.run(); !errors.Is(err, ErrTooManyDeletes) || p.result.Deletes != 60 {
		t.Fatalf("emptied folder: %v %+v", err, p.result)
	}
	if n := len(strings.Fields(tree(p.nas))); n != 60 {
		t.Errorf("the NAS kept %d of 60", n)
	}
	p.round.AllowDeletes = true
	if err := p.run(); err != nil || p.result.DeletedThere != 60 {
		t.Errorf("allowed: %v %+v", err, p.result)
	}
}

func TestRoundMissingFolder(t *testing.T) {
	p := newPair(t)
	p.write(p.nas, "a.txt", "A")
	p.round.Local = filepath.Join(p.local, "unmounted")
	if err := p.run(); err == nil {
		t.Error("a round ran on a folder that is not there")
	}
}
