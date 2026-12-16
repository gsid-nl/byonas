package backup

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestReadCert: the self-signed certificate lies in byonas-web's own folder,
// so root takes it only from there, and only when it is a certificate.
func TestReadCert(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kder, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pair := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kder})...)

	for _, c := range []struct {
		name string
		make func(tls, outside string) error
		ok   bool
	}{
		{"its own", func(tls, _ string) error {
			os.Mkdir(tls, 0o700)
			os.WriteFile(filepath.Join(tls, "selfsigned.key"), pair, 0o600)
			return os.WriteFile(filepath.Join(tls, "selfsigned.crt"), pair, 0o600)
		}, true},
		{"links to a file outside", func(tls, outside string) error {
			os.Mkdir(tls, 0o700)
			os.Symlink(filepath.Join(outside, "selfsigned.key"), filepath.Join(tls, "selfsigned.key"))
			return os.Symlink(filepath.Join(outside, "selfsigned.crt"), filepath.Join(tls, "selfsigned.crt"))
		}, false},
		{"the folder is a link", func(tls, outside string) error { return os.Symlink(outside, tls) }, false},
		{"not a certificate", func(tls, _ string) error {
			os.Mkdir(tls, 0o700)
			os.WriteFile(filepath.Join(tls, "selfsigned.key"), []byte("root:x"), 0o600)
			return os.WriteFile(filepath.Join(tls, "selfsigned.crt"), []byte("root:x"), 0o600)
		}, false},
	} {
		base := t.TempDir()
		outside := filepath.Join(base, "outside")
		os.Mkdir(outside, 0o700)
		os.WriteFile(filepath.Join(outside, "selfsigned.key"), pair, 0o600)
		os.WriteFile(filepath.Join(outside, "selfsigned.crt"), pair, 0o600)
		web := filepath.Join(base, "byonas")
		os.Mkdir(web, 0o700)
		m := &Manager{ACMEDir: filepath.Join(base, "acme"), SelfDir: filepath.Join(web, "tls")}
		if err := c.make(m.SelfDir, outside); err != nil {
			t.Fatal(err)
		}
		if cert, _, err := m.readCert(); (err == nil) != c.ok || c.ok && len(cert) == 0 {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
