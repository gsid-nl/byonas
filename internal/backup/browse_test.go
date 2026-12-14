package backup

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// What restic 0.18 ls --json prints for /home/dev: the snapshot, the
// folders on the way, the folder, its entries.
const lsOutput = `{"time":"2026-12-14T07:29:20Z","tree":"ab","paths":["/home/dev/Documents"],"hostname":"byonas-dev","id":"88f1","struct_type":"snapshot","message_type":"snapshot"}
{"name":"home","type":"dir","path":"/home","size":0,"mtime":"2026-12-11T08:00:00Z","struct_type":"node","message_type":"node"}
{"name":"dev","type":"dir","path":"/home/dev","mtime":"2026-12-14T07:24:00Z","struct_type":"node","message_type":"node"}
{"name":"notes.txt","type":"file","path":"/home/dev/notes.txt","size":12,"mtime":"2026-12-13T10:00:00Z","struct_type":"node","message_type":"node"}
{"name":"Photos","type":"dir","path":"/home/dev/Photos","mtime":"2026-12-14T07:24:00Z","struct_type":"node","message_type":"node"}
{"name":"documents","type":"dir","path":"/home/dev/documents","mtime":"2026-12-14T07:24:00Z","struct_type":"node","message_type":"node"}
{"name":"2026","type":"dir","path":"/home/dev/Photos/2026","mtime":"2026-12-14T07:24:00Z","struct_type":"node","message_type":"node"}
`

func TestParseListing(t *testing.T) {
	l, err := parseListing(bufio.NewReader(strings.NewReader(lsOutput)), "/home/dev")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range l.Entries {
		names = append(names, e.Type+":"+e.Name)
	}
	if got := strings.Join(names, " "); got != "dir:documents dir:Photos file:notes.txt" {
		t.Errorf("entries %s", got)
	}
	if l.Entries[2].Size != 12 || l.Entries[2].Path != "/home/dev/notes.txt" {
		t.Errorf("file %+v", l.Entries[2])
	}
	if _, err := parseListing(bufio.NewReader(strings.NewReader(lsOutput)), "/home/dev/notes.txt"); err == nil {
		t.Error("a file listed as a folder")
	}
	if _, err := parseListing(bufio.NewReader(strings.NewReader(lsOutput)), "/srv"); err == nil {
		t.Error("a folder that is not in the backup listed as empty")
	}
}

func TestCheckSnapshotPath(t *testing.T) {
	for _, c := range []struct {
		snap, path string
		ok         bool
	}{
		{"88f10603", "/home/dev", true},
		{"88f106030521b35e2039920b1c819af114cefdd0403300f961bc94e3b82c494e", "/", true},
		{"latest", "/home", false},
		{"88f1", "/home", false},
		{"88f10603", "home", false},
		{"88f10603", "/home/../etc", false},
		{"88f10603", "/home/", false},
		{"88f10603", "--help", false},
		{"88f10603", "/a\nb", false},
	} {
		if err := CheckSnapshotPath(c.snap, c.path); (err == nil) != c.ok {
			t.Errorf("%s %q: %v", c.snap, c.path, err)
		}
	}
}

// A fake restic: dump of /missing fails at once, like restic does for a
// path that is not in the snapshot; any other dump prints the file.
const fakeRestic = `#!/bin/sh
for a in "$@"; do last="$a"; src="$prev"; prev="$a"; done
case "$last" in
/missing) echo "path /missing not found in snapshot" >&2; exit 1 ;;
*) printf 'hello from %s %s' "$src" "$last" ;;
esac
`

func TestDump(t *testing.T) {
	dir := t.TempDir()
	restic := filepath.Join(dir, "restic")
	if err := os.WriteFile(restic, []byte(fakeRestic), 0o755); err != nil {
		t.Fatal(err)
	}
	repos := filepath.Join(dir, "backups")
	os.MkdirAll(filepath.Join(repos, "devbox"), 0o755)
	os.WriteFile(filepath.Join(repos, "devbox", "config"), []byte("x"), 0o600)
	keys := filepath.Join(dir, "keys")
	os.MkdirAll(keys, 0o700)
	os.WriteFile(filepath.Join(keys, "devbox.key"), []byte("secret\n"), 0o600)
	def := filepath.Join(dir, "default")
	os.WriteFile(def, []byte("BACKUP_DIR="+repos+"\n"), 0o644)

	m := NewManager(slog.New(slog.NewTextHandler(io.Discard, nil)))
	m.DefaultFile, m.KeyDir, m.Restic = def, keys, restic
	m.runner = func() (*runner, error) { return &runner{restic: restic}, nil }

	d, body, err := m.Dump(context.Background(), DumpArgs{Name: "devbox", Snapshot: "88f10603", Path: "/home/dev/notes.txt"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(body)
	body.Close()
	if err != nil || string(got) != "hello from 88f10603:/home/dev /notes.txt" || d.Filename != "notes.txt" {
		t.Errorf("dump %q %v %+v", got, err, d)
	}

	d, body, err = m.Dump(context.Background(), DumpArgs{Name: "devbox", Snapshot: "88f10603", Path: "/home/dev", Zip: true})
	if err != nil || d.Filename != "dev.zip" || d.ContentType != "application/zip" {
		t.Errorf("zip %+v %v", d, err)
	} else {
		body.Close()
	}

	_, _, err = m.Dump(context.Background(), DumpArgs{Name: "devbox", Snapshot: "88f10603", Path: "/missing"})
	var rerr *rpc.Error
	if !errors.As(err, &rerr) || !strings.Contains(rerr.Message, "not found") {
		t.Errorf("a missing path: %v", err)
	}
	if _, _, err := m.Dump(context.Background(), DumpArgs{Name: "other", Snapshot: "88f10603", Path: "/"}); err == nil {
		t.Error("a machine without a repository")
	}
}

func TestDumpSource(t *testing.T) {
	for p, want := range map[string]string{
		"/home/dev/Documents": "88f10603:/home/dev /Documents",
		"/home":               "88f10603 /home",
		"/":                   "88f10603 /",
	} {
		if got := strings.Join(dumpSource("88f10603", p), " "); got != want {
			t.Errorf("%s: %s, want %s", p, got, want)
		}
	}
}

// A restic that logs what it is asked, and finds the repository busy
// locked for forget.
const lockedRestic = `#!/bin/sh
echo "$*" >> "$(dirname "$0")/calls"
case "$*" in
*/busy*forget*) echo "unable to create lock in backend: repository is already locked by PID 1 on pc by root" >&2; exit 1 ;;
esac
`

func TestRetentionUnlocks(t *testing.T) {
	dir := t.TempDir()
	restic := filepath.Join(dir, "restic")
	os.WriteFile(restic, []byte(lockedRestic), 0o755)
	repos, keys := filepath.Join(dir, "backups"), filepath.Join(dir, "keys")
	os.MkdirAll(keys, 0o700)
	for _, name := range []string{"busy", "pc"} {
		os.MkdirAll(filepath.Join(repos, name, "snapshots"), 0o755)
		os.WriteFile(filepath.Join(repos, name, "config"), []byte("x"), 0o600)
		os.WriteFile(filepath.Join(repos, name, "snapshots", "a1"), []byte("x"), 0o600)
		os.WriteFile(filepath.Join(keys, name+".key"), []byte("secret\n"), 0o600)
	}
	def := filepath.Join(dir, "default")
	os.WriteFile(def, []byte("BACKUP_DIR="+repos+"\n"), 0o644)
	m := NewManager(slog.New(slog.NewTextHandler(io.Discard, nil)))
	m.DefaultFile, m.KeyDir, m.Restic = def, keys, restic
	m.runner = func() (*runner, error) { return &runner{restic: restic}, nil }

	if err := m.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "calls"))
	calls := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(calls) != 4 || !strings.HasSuffix(calls[0], "/busy --no-cache --quiet unlock") || !strings.Contains(calls[1], "/busy --no-cache --quiet forget --prune") ||
		!strings.HasSuffix(calls[2], "/pc --no-cache --quiet unlock") || !strings.Contains(calls[3], "/pc --no-cache --quiet forget --prune") {
		t.Errorf("calls:\n%s", b)
	}
}
