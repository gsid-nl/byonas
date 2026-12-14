package foldersync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// testStore has one synced folder, "s1" of machine "pc", in a temporary
// folder (Add refuses /tmp, so the list is written directly).
func testStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	folder := filepath.Join(dir, "sync")
	os.Mkdir(folder, 0o755)
	s := &Store{File: filepath.Join(dir, "foldersync.json"), Log: slog.New(slog.DiscardHandler),
		now: func() time.Time { return time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC) }}
	b, _ := json.Marshal([]Sync{{ID: "s1", Machine: "pc", Local: "/home/a/Drive", Folder: folder}})
	os.WriteFile(s.File, b, 0o600)
	return s, folder
}

func sum(b string) string {
	h := sha256.Sum256([]byte(b))
	return hex.EncodeToString(h[:])
}

func put(s *Store, p, data string, expect *Entry) (Entry, error) {
	return s.Put(context.Background(), PutArgs{Machine: "pc", Sync: "s1", Path: p, Size: int64(len(data)), MTime: 1_700_000_000_123_456_789,
		SHA256: sum(data), Expect: expect}, strings.NewReader(data))
}

func code(err error) string {
	var e *rpc.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// TestStoreRound: a folder, a file put in it, listed, hashed, read back,
// replaced only when the agent expects what is there, deleted into the
// trash.
func TestStoreRound(t *testing.T) {
	s, folder := testStore(t)
	if _, err := s.Mkdir("pc", "s1", "docs"); err != nil {
		t.Fatal(err)
	}
	e, err := put(s, "docs/a.txt", "hello", nil)
	if err != nil {
		t.Fatal(err)
	}
	if e.Size != 5 || e.MTime != 1_700_000_000_123_456_789 {
		t.Errorf("put = %+v", e)
	}
	if _, err := put(s, "docs/a.txt", "again", nil); code(err) != CodeChanged {
		t.Errorf("put over a file the agent did not expect: %v", err)
	}
	if _, err := put(s, "docs/a.txt", "newer", &e); err != nil {
		t.Errorf("put over the expected file: %v", err)
	}
	if _, err := put(s, "gone/b.txt", "x", nil); code(err) != CodeChanged {
		t.Errorf("put into a missing folder: %v", err)
	}
	if _, err := s.Put(context.Background(), PutArgs{Machine: "pc", Sync: "s1", Path: "c.txt", Size: 3, SHA256: sum("abc")}, strings.NewReader("abd")); code(err) != rpc.CodeBadRequest {
		t.Errorf("a damaged upload: %v", err)
	}

	list, err := s.List("pc", "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list["docs"].Kind != Dir || list["docs/a.txt"].Size != 5 {
		t.Errorf("list = %+v", list)
	}
	h, _ := s.Hash("pc", "s1", []string{"docs/a.txt"})
	if h["docs/a.txt"] != sum("newer") {
		t.Errorf("hash = %v", h)
	}
	_, rc, err := s.Open("pc", "s1", "docs/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "newer" {
		t.Errorf("read back %q", b)
	}

	cur := list["docs/a.txt"]
	if err := s.Delete("pc", "s1", "docs/a.txt", Entry{Kind: File, Size: 99}); code(err) != CodeChanged {
		t.Errorf("delete of a changed file: %v", err)
	}
	if err := s.Delete("pc", "s1", "docs/a.txt", cur); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(folder, TrashDir, "2026-12-14", "docs", "a.txt")); err != nil || string(b) != "newer" {
		t.Errorf("trash has %q, %v", b, err)
	}
	if list, _ := s.List("pc", "s1"); len(list) != 1 {
		t.Errorf("the trash is listed: %v", list)
	}
}

// TestStoreRefuses: paths out of the folder, byonas's own names, another
// machine's sync.
func TestStoreRefuses(t *testing.T) {
	s, _ := testStore(t)
	for _, p := range []string{"../x", "/etc/passwd", "a/../../x", ".", "", TrashDir + "/x", "a/" + tmpPrefix + "1"} {
		if _, err := put(s, p, "x", nil); code(err) != rpc.CodeBadRequest {
			t.Errorf("put %q: %v", p, err)
		}
	}
	if _, err := s.List("laptop", "s1"); code(err) != rpc.CodeBadRequest {
		t.Errorf("another machine's sync: %v", err)
	}
	// A link that points out of the folder is not followed.
	_, folder := testStore(t)
	os.Symlink("/etc", filepath.Join(folder, "out"))
	s2 := s
	s2.File = filepath.Join(filepath.Dir(folder), "foldersync.json")
	if _, _, err := s2.Open("pc", "s1", "out/passwd"); err == nil {
		t.Error("a link out of the folder was followed")
	}
	if list, _ := s2.List("pc", "s1"); len(list) != 0 {
		t.Errorf("a link was listed: %v", list)
	}
}

func TestCheckFolder(t *testing.T) {
	for _, dir := range []string{"relative", "/mnt", "/etc/x", "/var/lib/x", "/mnt/storage/../etc", "/tmp/x"} {
		if err := checkFolder(dir); err == nil {
			t.Errorf("checkFolder(%q) allowed", dir)
		}
	}
}

func TestCleanTrash(t *testing.T) {
	s, folder := testStore(t)
	for _, d := range []string{"2026-11-01", "2026-11-20", "notes"} {
		os.MkdirAll(filepath.Join(folder, TrashDir, d, "x"), 0o755)
	}
	s.CleanTrash()
	left, _ := os.ReadDir(filepath.Join(folder, TrashDir))
	var names []string
	for _, d := range left {
		names = append(names, d.Name())
	}
	if strings.Join(names, " ") != "2026-11-20 notes" {
		t.Errorf("trash after cleaning: %v", names)
	}
}

// TestAddMakesFolder: a NAS folder that is not there yet is made when its
// parent is; one deeper down is refused.
func TestAddMakesFolder(t *testing.T) {
	s, folder := testStore(t)
	old := systemDirs
	systemDirs = nil // the test runs in /tmp
	defer func() { systemDirs = old }()
	parent := filepath.Dir(folder)
	x, err := s.Add(Sync{Machine: "pc", Local: "/home/a/Music", Folder: filepath.Join(parent, "music")})
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(x.Folder); err != nil || !st.IsDir() {
		t.Errorf("not made: %v", err)
	}
	if _, err := s.Add(Sync{Machine: "pc", Local: "/home/a/Films", Folder: filepath.Join(parent, "a", "films")}); code(err) != rpc.CodeBadRequest {
		t.Errorf("a folder in a missing folder: %v", err)
	}
}
