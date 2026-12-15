package webapp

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
	"testing"
	"time"
)

// An agent that reaches byonas by address gets the pins of the self-signed
// certificate and the backup server's certificate; one that comes by the
// name Let's Encrypt covers gets no pins.
func TestAgentTLS(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "nas"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	file := filepath.Join(t.TempDir(), "cert.pem")
	os.WriteFile(file, certPEM, 0o644)
	a := &app{certFingerprint: func(string) string { return "fp" }, certKeyPin: func(string) string { return "kp" },
		passkeyHost: func(h string) bool { return h == "nas.example.org" }, repoTLS: repoTLSCache{file: file}}

	got := a.agentTLS(context.Background(), "192.168.1.35")
	if got == nil || got.Fingerprint != "fp" || got.KeyPin != "kp" || got.Repo == nil || got.Repo.Certificate != string(certPEM) {
		t.Fatalf("by address: %+v", got)
	}
	if got := a.agentTLS(context.Background(), "nas.example.org"); got == nil || got.Fingerprint != "" || got.KeyPin != "" {
		t.Fatalf("by the Let's Encrypt name: %+v", got)
	}
	a.repoTLS = repoTLSCache{file: filepath.Join(t.TempDir(), "none.pem")}
	if got := a.agentTLS(context.Background(), "192.168.1.35"); got == nil || got.Repo != nil {
		t.Fatalf("no server certificate: %+v", got)
	}
}
