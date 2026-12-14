package agent

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gsid-nl/byonas/internal/agentproto"
)

func TestRestoreArgs(t *testing.T) {
	for _, c := range []struct {
		path, want string
	}{
		{"/home/dev/Documents", "restore --json --target /t --include /Documents 88f10603:/home/dev"},
		{"/home", "restore --json --target /t --include /home 88f10603"},
		{"/", "restore --json --target /t 88f10603"},
		{"/home/dev/a*b[1].txt", `restore --json --target /t --include /a\*b\[1].txt 88f10603:/home/dev`},
	} {
		got := strings.Join(restoreArgs(agentproto.Restore{Snapshot: "88f10603", Path: c.path, Target: "/t"}), " ")
		if got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.path, got, c.want)
		}
	}
}

func TestCheckRestore(t *testing.T) {
	dir := t.TempDir()
	ok := agentproto.Restore{ID: "1", Snapshot: "88f10603", Path: "/home/dev", Target: filepath.Join(dir, "restored")}
	if err := checkRestore(ok); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*agentproto.Restore){
		"existing target": func(r *agentproto.Restore) { r.Target = dir },
		"root":            func(r *agentproto.Restore) { r.Target = "/" },
		"relative":        func(r *agentproto.Restore) { r.Target = "restored" },
		"unclean":         func(r *agentproto.Restore) { r.Target = dir + "/../x" },
		"snapshot":        func(r *agentproto.Restore) { r.Snapshot = "latest" },
		"path":            func(r *agentproto.Restore) { r.Path = "home/dev" },
		"no id":           func(r *agentproto.Restore) { r.ID = "" },
	} {
		r := ok
		change(&r)
		if checkRestore(r) == nil {
			t.Errorf("%s: accepted %+v", name, r)
		}
	}
}

// A fake restic restore: a status line, the summary, and the arguments it
// got in a file next to it.
const fakeRestore = `#!/bin/sh
echo "$@" > "$(dirname "$0")/args"
echo '{"message_type":"status","seconds_elapsed":1,"percent_done":0.5,"total_files":4,"files_restored":2,"total_bytes":100,"bytes_restored":50}'
echo '{"message_type":"summary","total_files":4,"files_restored":9,"total_bytes":100,"bytes_restored":100}'
`

func TestRestoreRun(t *testing.T) {
	dir := t.TempDir()
	restic := filepath.Join(dir, "restic")
	if err := os.WriteFile(restic, []byte(fakeRestore), 0o755); err != nil {
		t.Fatal(err)
	}
	a := &Agent{Dirs: Dirs{Config: dir, Cache: dir}, Restic: restic, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		cfg: &Config{}, now: time.Now, wake: make(chan struct{}, 1)}
	target := filepath.Join(dir, "restored")
	a.Restore(context.Background(), agentproto.Restore{ID: "r1", Snapshot: "88f10603", Path: "/home/dev/Documents", Target: target})
	run := a.restore
	if run == nil || !run.OK || run.End == nil || run.Files != 4 || run.Bytes != 100 || run.Progress != nil {
		t.Fatalf("run %+v", run)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	if !strings.Contains(string(args), "--target "+target+" --include /Documents 88f10603:/home/dev") {
		t.Errorf("restic got %s", args)
	}

	// Into a folder that is there: refused before restic runs.
	a.Restore(context.Background(), agentproto.Restore{ID: "r2", Snapshot: "88f10603", Path: "/home/dev/Documents", Target: dir})
	if a.restore.OK || !strings.Contains(a.restore.Error, "already exists") {
		t.Errorf("restore into an existing folder: %+v", a.restore)
	}
}
