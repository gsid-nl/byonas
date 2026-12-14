package backup

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// debianDefault is /etc/default/restic-rest-server as the package ships it.
const debianDefault = `# TCP or UNIX listen address.
#LISTEN = unix:/run/restic-rest-server
LISTEN = :8000

# Directory to store backups.
# Note: the server will not start unless this variable is defined.
#BACKUP_DIR = /srv/backups/

# Extra arguments to pass to the server.
ARGS = "\
  --htpasswd-file /etc/restic-rest-server/users.htpasswd \
"
`

func TestReadConfigDebianDefault(t *testing.T) {
	f := filepath.Join(t.TempDir(), "default")
	os.WriteFile(f, []byte(debianDefault), 0o644)
	c, err := readConfig(f)
	if err != nil {
		t.Fatal(err)
	}
	if c.Dir != "" || c.Byonas || c.Port() != 8000 {
		t.Errorf("got %+v, port %d; want no dir, not byonas, port 8000", c, c.Port())
	}
}

func TestConfigTextReadsBack(t *testing.T) {
	f := filepath.Join(t.TempDir(), "default")
	text := configText("/tank/backups", Htpasswd, TLSDir, 8000)
	os.WriteFile(f, []byte(text), 0o644)
	c, err := readConfig(f)
	if err != nil {
		t.Fatal(err)
	}
	if c.Dir != "/tank/backups" || !c.Byonas || c.Port() != 8000 {
		t.Errorf("got %+v", c)
	}
	for _, opt := range []string{"--append-only", "--private-repos", "--tls-key " + TLSDir + "/key.pem"} {
		if !strings.Contains(text, opt) {
			t.Errorf("config lacks %s", opt)
		}
	}
}

func TestSetUserKeepsOtherLines(t *testing.T) {
	in := []byte("# made by hand\nalice:$2y$10$abc\nlaptop:$2y$10$old\n")
	out, err := setUser(in, "laptop", "s3cret-pass")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 3 || lines[0] != "# made by hand" || lines[1] != "alice:$2y$10$abc" {
		t.Fatalf("got %q", out)
	}
	hash, ok := strings.CutPrefix(lines[2], "laptop:$2y$")
	if !ok {
		t.Fatalf("new line %q", lines[2])
	}
	if bcrypt.CompareHashAndPassword([]byte("$2a$"+hash), []byte("s3cret-pass")) != nil {
		t.Error("hash does not match the password")
	}

	out, err = setUser(out, "laptop", "")
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "# made by hand\nalice:$2y$10$abc\n" {
		t.Errorf("after removing: %q", out)
	}
}

func TestReadUsers(t *testing.T) {
	f := filepath.Join(t.TempDir(), "users.htpasswd")
	os.WriteFile(f, []byte("# comment\n\nalice:x\nlaptop:y\n"), 0o640)
	users, err := readUsers(f)
	if err != nil || strings.Join(users, ",") != "alice,laptop" {
		t.Errorf("got %v, %v", users, err)
	}
}

func TestParseSnapshots(t *testing.T) {
	out := []byte(`[
	 {"time":"2026-12-12T02:00:00Z","hostname":"laptop","paths":["/home/guido"],"id":"aaa"},
	 {"time":"2026-12-13T02:00:00Z","hostname":"laptop","paths":["/home/guido"],"id":"bbb",
	  "summary":{"backup_start":"2026-12-13T02:00:00Z","backup_end":"2026-12-13T02:04:00Z",
	   "files_new":3,"files_changed":10,"data_added":1048576,"total_files_processed":5000,"total_bytes_processed":7340032}}
	]`)
	n, last, err := parseSnapshots(out)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 || last.ID != "bbb" || last.Summary == nil || last.Summary.FilesChanged != 10 || last.Duration != 240 {
		t.Errorf("got %d, %+v %+v", n, last, last.Summary)
	}
	if n, last, err := parseSnapshots([]byte("[]")); n != 0 || last != nil || err != nil {
		t.Errorf("empty: %d %v %v", n, last, err)
	}
}

func TestState(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	at := func(h int) *Snapshot { return &Snapshot{Time: now.Add(-time.Duration(h) * time.Hour)} }
	created := now.Add(-100 * time.Hour)
	for _, c := range []struct {
		last    *Snapshot
		created time.Time
		want    string
	}{
		{at(10), created, StateOK},
		{at(30), created, StateLate},
		{at(80), created, StateOverdue},
		{nil, now.Add(-time.Hour), StateLate},
		{nil, created, StateOverdue},
	} {
		if got := state(now, c.last, c.created); got != c.want {
			t.Errorf("last %v, created %v: got %s, want %s", c.last, c.created, got, c.want)
		}
	}
}

func TestCheckDir(t *testing.T) {
	for _, bad := range []string{"relative", "/", "/home/guido/backups", "/etc/backups", "/tmp/backups", "/tank/my backups", "/tank/../etc", "/does/not/exist"} {
		if checkDir(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestCheckName(t *testing.T) {
	for _, ok := range []string{"laptop", "guido-pc", "nas2"} {
		if CheckName(ok) != nil {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"", "Laptop", "-pc", "a:b", "a/b", strings.Repeat("a", 33)} {
		if CheckName(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// TestTLSInfoSelfSigned: byonas's self-signed certificate is no CA, and
// still counts as self-signed, so the page hands it out for --cacert.
func TestTLSInfoSelfSigned(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "nas"},
		NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{TLSDir: t.TempDir()}
	os.WriteFile(filepath.Join(m.TLSDir, "cert.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
	kind, fp, cert := m.tlsInfo()
	if kind != "self-signed" || len(fp) != 64 || !strings.Contains(cert, "BEGIN CERTIFICATE") {
		t.Errorf("got %q, %q, %d bytes", kind, fp, len(cert))
	}
}

// A new repository already has a config and a key: only data packs count as
// sent, so a machine that never backed up is not a first backup that broke off.
func TestDirSizeSent(t *testing.T) {
	repo := t.TempDir()
	files := map[string]int{"config": 155, "keys/abc": 450, "data/ab/ab12": 4096, "index/cd": 300}
	for name, n := range files {
		p := filepath.Join(repo, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, n), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := dirSize(repo); got != 155+450+4096+300 {
		t.Errorf("size %d", got)
	}
	if got := dirSize(filepath.Join(repo, "data")); got != 4096 {
		t.Errorf("sent %d", got)
	}
	if got := dirSize(filepath.Join(t.TempDir(), "data")); got != 0 {
		t.Errorf("sent of a new repository %d", got)
	}
}

// TestReadOnce: looks that come while a repository is read wait for that
// read instead of starting their own; one that stops waiting gets nothing,
// and the read still fills the cache.
func TestReadOnce(t *testing.T) {
	m := &Manager{cache: map[string]cached{}}
	release := make(chan struct{})
	var reads atomic.Int32
	read := func(context.Context) Machine {
		reads.Add(1)
		<-release
		return Machine{Name: "laptop", Snapshots: 3}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if c := m.readOnce(ctx, "laptop", "s1", read); c.stamp != "" {
		t.Fatalf("a caller that stopped waiting got %+v", c)
	}
	var wg sync.WaitGroup
	got := make([]cached, 3)
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i] = m.readOnce(context.Background(), "laptop", "s1", read)
		}()
	}
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	for _, c := range got {
		if c.stamp != "s1" || c.machine.Snapshots != 3 {
			t.Errorf("got %+v", c)
		}
	}
	if n := reads.Load(); n != 1 {
		t.Errorf("%d reads, want 1", n)
	}
	m.cacheMu.Lock()
	defer m.cacheMu.Unlock()
	if m.cache["laptop"].stamp != "s1" || len(m.reading) != 0 {
		t.Errorf("cache %+v, reading %v", m.cache, m.reading)
	}
}

// TestReloadUsers: a SIGHUP to the running server's main process, nothing
// when it does not run.
func TestReloadUsers(t *testing.T) {
	var calls []string
	active := "active"
	m := &Manager{systemctl: func(_ context.Context, args ...string) (string, error) {
		calls = append(calls, strings.Join(args, " "))
		if args[0] == "is-active" {
			return active, nil
		}
		return "", nil
	}}
	if err := m.reloadUsers(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []string{"is-active " + Unit, "kill --kill-whom=main --signal=SIGHUP " + Unit}
	if !slices.Equal(calls, want) {
		t.Errorf("calls = %q", calls)
	}
	calls, active = nil, "inactive"
	if err := m.reloadUsers(context.Background()); err != nil || len(calls) != 1 {
		t.Errorf("inactive: %v %q", err, calls)
	}
}
