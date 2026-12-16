package statedir

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMove(t *testing.T) {
	base := t.TempDir()
	from, to, outside := filepath.Join(base, "web"), filepath.Join(base, "daemon"), filepath.Join(base, "outside")
	write := func(file, text string) {
		t.Helper()
		os.MkdirAll(filepath.Dir(file), 0o755)
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(outside, "secret")
	write(filepath.Join(from, "foldersync.json"), "folders")
	write(filepath.Join(from, "sessions.json"), "byonas-web's own")
	write(filepath.Join(from, "offsite.json"), "old")
	write(filepath.Join(to, "offsite.json"), "new")
	write(filepath.Join(from, "network/pending/restore.sh"), "")
	write(filepath.Join(from, "wireguard/wg0.conf"), "")
	os.Symlink(outside, filepath.Join(from, "apt.log"))
	os.Link(outside, filepath.Join(from, "alerts.json"))
	old := time.Now().Add(-time.Hour)
	os.Chtimes(filepath.Join(from, "wireguard"), old, old)

	move(slog.New(slog.NewTextHandler(io.Discard, nil)), from, to, uint32(os.Getuid()))

	for file, want := range map[string]string{
		"daemon/foldersync.json": "folders",
		"daemon/offsite.json":    "new",
		"daemon/apt.log":         "", // a link
		"daemon/alerts.json":     "", // a second name of another file
		"web/foldersync.json":    "",
		"web/offsite.json":       "",
		"web/wireguard/wg0.conf": "",
		"web/sessions.json":      "byonas-web's own",
		"outside":                "secret",
	} {
		if b, _ := os.ReadFile(filepath.Join(base, file)); string(b) != want {
			t.Errorf("%s: %q", file, b)
		}
	}
	// A network change from just before the update can still be taken back.
	if _, err := os.Stat(filepath.Join(from, "network/pending/restore.sh")); err != nil {
		t.Error(err)
	}
	if fi, _ := os.Stat(to); fi.Mode().Perm()&0o022 != 0 {
		t.Errorf("state folder %v", fi.Mode())
	}

	// Another owner's file counts for nothing.
	write(filepath.Join(from, "apt.log"), "not ours")
	move(slog.New(slog.NewTextHandler(io.Discard, nil)), from, to, uint32(os.Getuid())+1)
	if _, err := os.Lstat(filepath.Join(to, "apt.log")); err == nil {
		t.Error("took over another owner's file")
	}
}
