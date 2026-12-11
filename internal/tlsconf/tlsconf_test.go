package tlsconf

import (
	"crypto/tls"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestSelfSignedReused(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	a, err := selfSigned(quiet, dir, now)
	if err != nil {
		t.Fatal(err)
	}
	b, err := selfSigned(quiet, dir, now.Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if a.Leaf.SerialNumber.Cmp(b.Leaf.SerialNumber) != 0 {
		t.Fatal("a valid certificate was replaced")
	}
	// Close to expiry: a new one.
	c, err := selfSigned(quiet, dir, a.Leaf.NotAfter.Add(-10*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if a.Leaf.SerialNumber.Cmp(c.Leaf.SerialNumber) == 0 {
		t.Fatal("an expiring certificate was kept")
	}
	if fi, err := os.Stat(filepath.Join(dir, "selfsigned.key")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v, mode %v", err, fi.Mode())
	}
}

func writePair(t *testing.T, dir string, at time.Time) {
	t.Helper()
	certPEM, keyPEM, err := generate(at)
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{"c.pem": certPEM, "k.pem": keyPEM} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		// Distinct mtimes even on a coarse filesystem clock.
		os.Chtimes(p, at, at)
	}
}

func TestFilesReload(t *testing.T) {
	dir := t.TempDir()
	start := time.Now()
	writePair(t, dir, start.Add(-time.Hour))

	now := start
	r := &reloader{log: quiet, certFile: filepath.Join(dir, "c.pem"), keyFile: filepath.Join(dir, "k.pem"), now: func() time.Time { return now }}
	if err := r.load(); err != nil {
		t.Fatal(err)
	}
	first, _ := r.get(nil)

	writePair(t, dir, start)
	if got, _ := r.get(nil); got != first {
		t.Fatal("reloaded before the recheck interval")
	}
	now = now.Add(recheck)
	if got, _ := r.get(nil); got == first {
		t.Fatal("renewed files not picked up")
	}
}

func TestFilesBroken(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "c.pem"), []byte("nope"), 0o600)
	os.WriteFile(filepath.Join(dir, "k.pem"), []byte("nope"), 0o600)
	if _, err := Files(quiet, filepath.Join(dir, "c.pem"), filepath.Join(dir, "k.pem")); err == nil {
		t.Fatal("broken files accepted")
	}
}

func TestCovers(t *testing.T) {
	dir := t.TempDir()
	writePair(t, dir, time.Now())
	cfg, err := Files(quiet, filepath.Join(dir, "c.pem"), filepath.Join(dir, "k.pem"))
	if err != nil {
		t.Fatal(err)
	}
	host, _ := os.Hostname()
	if !Covers(cfg, host) || !Covers(cfg, "localhost") {
		t.Fatal("names in the certificate not covered")
	}
	if Covers(cfg, "nas.example.org") || Covers(cfg, "127.0.0.1") {
		t.Fatal("covered a name or address it should not")
	}
}

func TestManaged(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	dir, self := t.TempDir(), t.TempDir()
	cfg, covers, err := Managed(log, dir, self)
	if err != nil {
		t.Fatal(err)
	}
	if c, err := cfg.GetCertificate(&tls.ClientHelloInfo{ServerName: "localhost"}); err != nil || c == nil || covers("localhost") {
		t.Fatalf("before byonasd has one: %v %v", c, err)
	}
	cfg, covers, _ = Managed(log, dir, self) // a fresh reloader: files are looked at on first use
	certPEM, keyPEM, err := generate(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "fullchain.pem"), certPEM, 0o644)
	os.WriteFile(filepath.Join(dir, "privkey.pem"), keyPEM, 0o600)
	if !covers("localhost") || covers("127.0.0.1") {
		t.Error("the managed certificate is not used")
	}
}
