package agent

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/gsid-nl/byonas/internal/agentproto"
)

func TestDue(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	s := agentproto.Settings{EveryHours: 24}
	failed := func(ago time.Duration) *agentproto.Run { return &agentproto.Run{End: now.Add(-ago)} }
	for _, c := range []struct {
		name     string
		lastGood time.Time
		last     *agentproto.Run
		want     bool
	}{
		{"never", time.Time{}, nil, true},
		{"recent", now.Add(-2 * time.Hour), &agentproto.Run{OK: true}, false},
		{"a day old", now.Add(-25 * time.Hour), &agentproto.Run{OK: true}, true},
		{"failed just now", now.Add(-25 * time.Hour), failed(10 * time.Minute), false},
		{"failed an hour ago", now.Add(-25 * time.Hour), failed(61 * time.Minute), true},
		{"stopped two hours ago, never backed up", time.Time{}, &agentproto.Run{End: now.Add(-2 * time.Hour), Stopped: true}, false},
		{"stopped a day ago", time.Time{}, &agentproto.Run{End: now.Add(-25 * time.Hour), Stopped: true}, true},
	} {
		if got := due(now, s, c.lastGood, c.last); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}

func TestBackupArgs(t *testing.T) {
	args := backupArgs(agentproto.Settings{Paths: []string{"/home", "-odd"}, Excludes: []string{"node_modules"}, LimitUploadKiB: 2048})
	i := slices.Index(args, "--")
	if i < 0 || !slices.Equal(args[i+1:], []string{"/home", "-odd"}) {
		t.Fatalf("paths not after --: %v", args)
	}
	for _, want := range [][]string{{"--exclude", "node_modules"}, {"--limit-upload", "2048"}, {"--exclude-if-present", ".nobackup"}} {
		j := slices.Index(args, want[0])
		if j < 0 || j > i || args[j+1] != want[1] {
			t.Errorf("missing %v in %v", want, args)
		}
	}
}

func TestSummary(t *testing.T) {
	out := []byte(`{"message_type":"status","percent_done":0.5}
{"message_type":"error","error":{"message":"permission denied"},"during":"archival","item":"/home/x/secret"}
{"message_type":"summary","files_new":4,"files_changed":2,"data_added":1234,"snapshot_id":"abcdef"}
`)
	run, errs := summary(out)
	if run.FilesNew != 4 || run.FilesChanged != 2 || run.DataAdded != 1234 || run.Snapshot != "abcdef" || errs != 1 {
		t.Errorf("got %+v, %d errors", run, errs)
	}
}

// selfSignedDER is a self-signed certificate for key.
func selfSignedDER(t *testing.T, key *ecdsa.PrivateKey, serial int64) []byte {
	t.Helper()
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "nas"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

// A renewed certificate with the same key passes on the key pin; one with
// another key does not.
func TestPinned(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	cert, renewed, foreign := selfSignedDER(t, key, 1), selfSignedDER(t, key, 2), selfSignedDER(t, other, 3)
	leaf, _ := x509.ParseCertificate(cert)
	fp, keyPin := hexSum(cert), hexSum(leaf.RawSubjectPublicKeyInfo)
	for _, c := range []struct {
		name   string
		keyPin string
		der    []byte
		ok     bool
	}{
		{"the paired one", "", cert, true},
		{"renewed, no key pin yet", "", renewed, false},
		{"renewed, key pinned", keyPin, renewed, true},
		{"another key", keyPin, foreign, false},
	} {
		if err := pinned(fp, c.keyPin, "nas.example.org")([][]byte{c.der}, nil); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// An agent without a key pin finds it in the backup server's certificate,
// which is byonas-web's, and so survives a renewal it heard nothing of.
func TestKeyOf(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	cert, renewed := selfSignedDER(t, key, 1), selfSignedDER(t, key, 2)
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert}))
	c := &Config{URL: "https://byonas-dev:8091", Fingerprint: hexSum(cert), Repository: agentproto.Repository{Certificate: certPEM}}
	tr := client(c).Transport.(*http.Transport)
	if err := tr.TLSClientConfig.VerifyPeerCertificate([][]byte{renewed}, nil); err != nil {
		t.Errorf("renewed refused: %v", err)
	}
	if keyOf(certPEM, hexSum(renewed)) != "" {
		t.Error("a key pin from a certificate that is not the pinned one")
	}
}

func TestApplyTLS(t *testing.T) {
	c := &Config{Fingerprint: "aa", Repository: agentproto.Repository{Host: "192.168.1.35", Certificate: "old pem"}}
	if c.applyTLS(nil) != "" || c.applyTLS(&agentproto.TLS{Fingerprint: "aa"}) != "" {
		t.Fatal("changed for nothing")
	}
	if c.applyTLS(&agentproto.TLS{Fingerprint: "bb", KeyPin: "kk", Repo: &agentproto.RepoTLS{Certificate: "new pem"}}) == "" ||
		c.Fingerprint != "bb" || c.KeyPin != "kk" || c.Repository.Certificate != "new pem" || c.Repository.Host != "192.168.1.35" {
		t.Fatalf("renewal: %+v", c)
	}
	// Let's Encrypt for the backup server, but its name unknown: keep.
	if c.applyTLS(&agentproto.TLS{Fingerprint: "bb", KeyPin: "kk", Repo: &agentproto.RepoTLS{}}) != "" {
		t.Fatalf("dropped the certificate without a name to go to: %+v", c)
	}
	if c.applyTLS(&agentproto.TLS{Fingerprint: "bb", KeyPin: "kk", Repo: &agentproto.RepoTLS{Host: "nas.example.org"}}) == "" ||
		c.Repository.Certificate != "" || c.Repository.Host != "nas.example.org" {
		t.Fatalf("Let's Encrypt: %+v", c)
	}
}

func TestOutputProgress(t *testing.T) {
	var got []agentproto.Progress
	o := &output{progress: func(p agentproto.Progress) { got = append(got, p) }}
	o.line([]byte(`{"message_type":"status","percent_done":0.25,"files_done":10,"total_files":40,"bytes_done":1000,"total_bytes":4000,"seconds_elapsed":30,"seconds_remaining":90,"current_files":["/home/a/big.iso"]}`))
	if len(got) != 1 || got[0].Percent != 25 || got[0].TotalFiles != 40 || got[0].SecondsRemaining != 90 || got[0].CurrentFiles[0] != "/home/a/big.iso" {
		t.Errorf("got %+v", got)
	}
}

func TestLastLine(t *testing.T) {
	if got := lastLine(`{"message_type":"exit_error","code":1,"message":"Fatal: unable to save snapshot: context canceled"}`, nil); got != "Fatal: unable to save snapshot: context canceled" {
		t.Errorf("json: %q", got)
	}
	if got := lastLine("repository opened\n\x1b[2Ksignal interrupt received, cleaning up\n", nil); got != "signal interrupt received, cleaning up" {
		t.Errorf("lastLine = %q", got)
	}
}
