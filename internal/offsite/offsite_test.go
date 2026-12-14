package offsite

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/zfs"
)

func TestRepository(t *testing.T) {
	for want, tg := range map[string]Target{
		"sftp://u1@u1.your-storagebox.de:23/byonas": {Kind: SFTP, Host: "u1.your-storagebox.de", Port: 23, User: "u1", Path: "byonas"},
		"sftp://backup@nas2:22//srv/restic/byonas":  {Kind: SFTP, Host: "nas2", Port: 22, User: "backup", Path: "/srv/restic/byonas"},
		"sftp://backup@[2001:db8::2]:2222/copy":     {Kind: SFTP, Host: "2001:db8::2", Port: 2222, User: "backup", Path: "copy"},
		"rclone:gdrive:byonas/nas":                  {Kind: Account, Account: "gdrive", Path: "byonas/nas"},
	} {
		if got := tg.Repository(); got != want {
			t.Errorf("%+v: %s, want %s", tg, got, want)
		}
	}
}

func TestTargetCheck(t *testing.T) {
	accounts := []string{"gdrive"}
	ok := Target{Kind: SFTP, Host: "u1.your-storagebox.de", User: "u1", Path: "byonas"}
	if err := ok.check(accounts); err != nil || ok.Port != 22 {
		t.Fatalf("good sftp target: %v, port %d", err, ok.Port)
	}
	acc := Target{Kind: Account, Account: "gdrive", Path: "byonas", Host: "x", Port: 22}
	if err := acc.check(accounts); err != nil || acc.Host != "" || acc.Port != 0 {
		t.Fatalf("good account target: %v %+v", err, acc)
	}
	for name, tg := range map[string]Target{
		"no kind":         {Host: "h", User: "u", Path: "p"},
		"host option":     {Kind: SFTP, Host: "-oProxyCommand=x", User: "u", Path: "p"},
		"host space":      {Kind: SFTP, Host: "a b", User: "u", Path: "p"},
		"user option":     {Kind: SFTP, Host: "h", User: "-x", Path: "p"},
		"port":            {Kind: SFTP, Host: "h", Port: 70000, User: "u", Path: "p"},
		"path up":         {Kind: SFTP, Host: "h", User: "u", Path: "a/../b"},
		"path space":      {Kind: SFTP, Host: "h", User: "u", Path: "a b"},
		"path empty":      {Kind: SFTP, Host: "h", User: "u"},
		"unknown account": {Kind: Account, Account: "dropbox", Path: "p"},
		"absolute folder": {Kind: Account, Account: "gdrive", Path: "/p"},
	} {
		if err := tg.check(accounts); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestTopPaths(t *testing.T) {
	chosen := []Dataset{{Mountpoint: "/tank/media"}, {Mountpoint: "/tank/media-old"}, {Mountpoint: "/tank/media/films"}, {Mountpoint: "/tank/photos"}}
	got := topPaths(chosen)
	want := []string{"/tank/media", "/tank/media-old", "/tank/photos"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestOutput(t *testing.T) {
	run := &Run{}
	o := output{run: run}
	o.read(strings.NewReader(`{"message_type":"status","percent_done":0.5,"total_files":4}
{"message_type":"error","error":{"message":"permission denied"},"during":"archival","item":"/tank/a"}
not json
{"message_type":"summary","files_new":3,"files_changed":1,"data_added":2048,"total_files_processed":4,"total_bytes_processed":4096,"snapshot_id":"abc123"}
`))
	if run.FilesNew != 3 || run.FilesChanged != 1 || run.DataAdded != 2048 || run.Files != 4 || run.Bytes != 4096 ||
		run.Snapshot != "abc123" || run.Unreadable != 1 {
		t.Fatalf("run %+v", run)
	}
}

func TestState(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	created := now.Add(-time.Hour)
	if s := state(now, nil, created); s != StateLate {
		t.Errorf("new, no copy yet: %s", s)
	}
	if s := state(now, nil, now.Add(-4*24*time.Hour)); s != StateOverdue {
		t.Errorf("no copy in 4 days: %s", s)
	}
	if s := state(now, &Run{End: now.Add(-2 * time.Hour)}, created); s != StateOK {
		t.Errorf("copy 2 hours ago: %s", s)
	}
	if s := state(now, &Run{End: now.Add(-30 * time.Hour)}, created); s != StateLate {
		t.Errorf("copy 30 hours ago: %s", s)
	}
}

func TestResticError(t *testing.T) {
	stderr := "subprocess ssh: u1@host: Permission denied (publickey).\nFatal: unable to open repository at sftp://u1@host:23/byonas: unable to start the sftp session, error: EOF\n"
	got := resticError(stderr)
	if !strings.HasPrefix(got, "u1@host: Permission denied (publickey).: unable to open repository") {
		t.Fatalf("got %q", got)
	}
	if got := resticError("something odd\n"); got != "something odd" {
		t.Fatalf("got %q", got)
	}
}

func TestNextElapse(t *testing.T) {
	v := "ActiveState=active\nTimersCalendar={ OnCalendar=*-*-* 02:30:00 ; next_elapse=@1765762200 }"
	if n := nextElapse(v); n != 1765762200 {
		t.Fatalf("got %d", n)
	}
}

// testManager is a Manager on a temporary folder, with a fake restic that
// answers restic cat config with the exit code in the file catcode.
func testManager(t *testing.T) (*Manager, string, *[]string) {
	dir := t.TempDir()
	restic := filepath.Join(dir, "restic")
	os.WriteFile(restic, []byte("#!/bin/sh\n"+
		"for a in \"$@\"; do case $a in cat) exit $(cat "+dir+"/catcode);; init) touch "+dir+"/inited; exit 0;; esac; done\nexit 1\n"), 0o755)
	var calls []string
	m := &Manager{
		Log:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		ConfigFile:   filepath.Join(dir, "offsite.json"),
		Dir:          filepath.Join(dir, "offsite"),
		StateFile:    filepath.Join(dir, "state.json"),
		ProgressFile: filepath.Join(dir, "progress.json"),
		CacheDir:     filepath.Join(dir, "cache"),
		DropIn:       filepath.Join(dir, "timer.d", "byonas.conf"),
		Restic:       restic,
		Rclone:       "/usr/bin/rclone",
		RcloneConfig: filepath.Join(dir, "rclone.conf"),
		Systemctl: func(_ context.Context, args ...string) (string, error) {
			calls = append(calls, strings.Join(args, " "))
			return "", nil
		},
		ListDatasets: func(context.Context) ([]zfs.Dataset, error) {
			return []zfs.Dataset{{Name: "tank", Type: "filesystem", Mountpoint: "/tank", Mounted: true},
				{Name: "tank/photos", Type: "filesystem", Mountpoint: "/tank/photos", Mounted: true},
				{Name: "tank/vm", Type: "volume"}}, nil
		},
		Now: func() time.Time { return time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC) },
	}
	os.WriteFile(m.RcloneConfig, []byte("[gdrive]\ntype = drive\n"), 0o600)
	return m, dir, &calls
}

func TestSetup(t *testing.T) {
	args := SetupArgs{Target: Target{Kind: Account, Account: "gdrive", Path: "byonas"}, Datasets: []string{"tank/photos"}, At: "02:30"}

	t.Run("new repository", func(t *testing.T) {
		m, dir, calls := testManager(t)
		os.WriteFile(filepath.Join(dir, "catcode"), []byte("10"), 0o644)
		if err := m.Setup(context.Background(), args); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(dir, "inited")); err != nil {
			t.Error("restic init did not run")
		}
		info, err := os.Stat(m.password())
		if err != nil || info.Mode().Perm() != 0o600 || info.Size() < 40 {
			t.Errorf("password file: %v %v", info, err)
		}
		if b, _ := os.ReadFile(m.DropIn); !strings.Contains(string(b), "OnCalendar=*-*-* 02:30\n") {
			t.Errorf("drop-in: %s", b)
		}
		if !slices.Contains(*calls, "enable "+Unit+".timer") || !slices.Contains(*calls, "start --no-block "+Unit+".service") {
			t.Errorf("timer not enabled: %v", *calls)
		}
		cfg, _ := m.config()
		if cfg == nil || cfg.Repository() != "rclone:gdrive:byonas" || !cfg.Created.Equal(m.Now()) {
			t.Errorf("config %+v", cfg)
		}
		var e *rpc.Error
		if err := m.Setup(context.Background(), args); !errors.As(err, &e) {
			t.Errorf("second setup: %v", err)
		}
		r, err := m.Recovery()
		pw, _ := os.ReadFile(m.password())
		if err != nil || !strings.Contains(r.Text, "rclone:gdrive:byonas") || !strings.Contains(r.Text, strings.TrimSpace(string(pw))) {
			t.Errorf("recovery: %v %q", err, r.Text)
		}
	})

	t.Run("another password", func(t *testing.T) {
		m, dir, _ := testManager(t)
		os.WriteFile(filepath.Join(dir, "catcode"), []byte("12"), 0o644)
		err := m.Setup(context.Background(), args)
		var e *rpc.Error
		if !errors.As(err, &e) || !strings.Contains(err.Error(), "another password") {
			t.Fatalf("got %v", err)
		}
		if exists(m.password()) || exists(m.ConfigFile) {
			t.Error("password or config left behind")
		}
	})

	t.Run("existing repository, password given", func(t *testing.T) {
		m, dir, _ := testManager(t)
		os.WriteFile(filepath.Join(dir, "catcode"), []byte("0"), 0o644)
		a := args
		a.Password = "the old one"
		if err := m.Setup(context.Background(), a); err != nil {
			t.Fatal(err)
		}
		if exists(filepath.Join(dir, "inited")) {
			t.Error("restic init ran on an existing repository")
		}
		if b, _ := os.ReadFile(m.password()); string(b) != "the old one\n" {
			t.Errorf("password %q", b)
		}
	})

	t.Run("bad datasets", func(t *testing.T) {
		m, _, _ := testManager(t)
		for _, ds := range [][]string{nil, {"tank/vm"}, {"tank", "tank"}, {"other"}} {
			a := args
			a.Datasets = ds
			if err := m.Setup(context.Background(), a); err == nil {
				t.Errorf("%v accepted", ds)
			}
		}
	})
}
