package certs

import (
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
	"testing"
	"time"
)

func TestAppCert(t *testing.T) {
	m := testManager(t)
	dir := filepath.Join(t.TempDir(), "certs")
	if err := SelfSigned("cloud.example.com", dir); err != nil {
		t.Fatal(err)
	}
	c := readCert(dir)
	if c == nil || !c.SelfSigned || !slices.Equal(c.Names, []string{"cloud.example.com"}) {
		t.Fatalf("self-signed: %+v", c)
	}
	if fi, err := os.Stat(filepath.Join(dir, "privkey.pem")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("key mode %v %v", fi.Mode().Perm(), err)
	}
	// A second call keeps what is there.
	before, _ := os.ReadFile(filepath.Join(dir, "fullchain.pem"))
	SelfSigned("other.example.com", dir)
	if after, _ := os.ReadFile(filepath.Join(dir, "fullchain.pem")); string(after) != string(before) {
		t.Error("SelfSigned replaced a certificate")
	}

	if m.AddApp("cloud.lan", dir) == nil || m.AddApp("cloud.example.com", "certs") == nil {
		t.Error("accepted a .lan name or a relative folder")
	}
	// Without a DNS provider: kept, nothing asked.
	if err := m.AddApp("cloud.example.com", dir); err != nil {
		t.Fatal(err)
	}
	st, ok := m.App(dir)
	if !ok || st.Provider || st.Running || st.Next != 0 || st.Cert == nil || !st.Cert.SelfSigned {
		t.Errorf("no provider: %+v %v", st, ok)
	}

	s, _ := m.read()
	s.Config = Config{Host: "nas.example.com", Provider: "cloudns", ClouDNS: ClouDNS{AuthID: "1", Password: "x"}}
	a := s.Apps[0]
	// Self-signed: due now. After a failure: a day later.
	if at := m.appDue(s, a); !at.Equal(m.now()) {
		t.Errorf("due %v, want now", at)
	}
	a.Last = &Attempt{At: m.now().Unix()}
	if at := m.appDue(s, a); at.Sub(m.now()) != retryAfter {
		t.Errorf("after a failure: due %v", at)
	}
	// A real one: 30 days before its end.
	end := m.now().Add(60 * 24 * time.Hour)
	if err := saveApp(dir, certPEM(t, "cloud.example.com", end), []byte("key")); err != nil {
		t.Fatal(err)
	}
	a.Last = &Attempt{At: m.now().Unix(), OK: true}
	if at := m.appDue(s, a); !at.Equal(time.Unix(end.Unix(), 0).Add(-renewBefore)) {
		t.Errorf("renewal due %v", at)
	}

	if err := m.RemoveApp(dir); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.App(dir); ok {
		t.Error("still kept after RemoveApp")
	}
}

// certPEM is a certificate for host that ends at end, issued by a test CA.
func certPEM(t *testing.T, host string, end time.Time) []byte {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test CA"}, NotBefore: end.Add(-90 * 24 * time.Hour),
		NotAfter: end, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host},
		NotBefore: end.Add(-90 * 24 * time.Hour), NotAfter: end}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}
