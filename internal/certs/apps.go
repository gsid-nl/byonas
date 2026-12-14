package certs

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// appDue says when the next attempt for an app's certificate is: zero when
// there is no DNS provider to prove the name with.
func (m *Manager) appDue(s stored, a AppCert) time.Time {
	if !s.ready() {
		return time.Time{}
	}
	at := m.now()
	if c := readCert(a.Dir); c != nil && !c.SelfSigned && slices.Contains(c.Names, a.Host) {
		at = time.Unix(c.NotAfter, 0).Add(-renewBefore)
	}
	last := a.Last
	if live := m.appLast[a.Dir]; live != nil {
		last = live
	}
	if last != nil && !last.OK {
		if retry := time.Unix(last.At, 0).Add(retryAfter); retry.After(at) {
			at = retry
		}
	}
	return at
}

// AddApp keeps a certificate for host in dir from now on, and asks for
// one at once when the DNS provider is set up. Until then dir keeps what
// it has: SelfSigned puts a certificate there to start with.
func (m *Manager) AddApp(host, dir string) error {
	if err := CheckHost(host); err != nil {
		return err
	}
	if !filepath.IsAbs(dir) {
		return errors.New("an app's certificate folder must be an absolute path")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.read()
	if err != nil {
		return err
	}
	s.Apps = slices.DeleteFunc(s.Apps, func(a AppCert) bool { return a.Dir == dir })
	s.Apps = append(s.Apps, AppCert{Host: host, Dir: dir})
	delete(m.appLast, dir)
	if err := m.write(s); err != nil {
		return err
	}
	m.Log.Info("app certificate added", "host", host, "dir", dir)
	if s.ready() && !m.running {
		m.start(s, host, dir)
	}
	return nil
}

// RemoveApp stops keeping the certificate in dir; its files stay.
func (m *Manager) RemoveApp(dir string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.read()
	if err != nil {
		return err
	}
	n := len(s.Apps)
	s.Apps = slices.DeleteFunc(s.Apps, func(a AppCert) bool { return a.Dir == dir })
	delete(m.appLast, dir)
	if len(s.Apps) == n {
		return nil
	}
	return m.write(s)
}

// AppStatus is the state of an app's certificate.
type AppStatus struct {
	Host string    `json:"host"`
	Cert *CertInfo `json:"cert,omitempty"`
	Last *Attempt  `json:"last,omitempty"`
	// Provider: a DNS provider is set up, so Let's Encrypt can be asked.
	Provider bool  `json:"provider"`
	Running  bool  `json:"running"`
	Next     int64 `json:"next,omitempty"`
}

// App returns the state of the certificate in dir; ok is false when
// byonas does not keep one there.
func (m *Manager) App(dir string) (st AppStatus, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.read()
	if err != nil {
		return st, false
	}
	i := slices.IndexFunc(s.Apps, func(a AppCert) bool { return a.Dir == dir })
	if i < 0 {
		return st, false
	}
	a := s.Apps[i]
	st = AppStatus{Host: a.Host, Cert: readCert(dir), Last: a.Last, Provider: s.ready()}
	if live := m.appLast[dir]; live != nil {
		st.Last = live
		st.Running = live.Message == "" && !live.OK // the message comes at the end
	}
	if at := m.appDue(s, a); !at.IsZero() {
		st.Next = at.Unix()
	}
	return st, true
}

// SelfSigned puts a self-signed certificate for host in dir, unless dir
// has a certificate already: something to start with until Let's Encrypt
// gives one, or for good without a DNS provider.
func SelfSigned(host, dir string) error {
	if _, err := os.Stat(filepath.Join(dir, "fullchain.pem")); err == nil {
		return nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: host, Organization: []string{"byonas"}},
		DNSNames:              []string{host},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	return saveApp(dir, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
}

// saveApp writes an app's certificate: the key for root only, first, so
// the pair never has a new chain with an old key for long.
func saveApp(dir string, chain, key []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(dir, "privkey.pem"), key, 0o600, -1); err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, "fullchain.pem"), chain, 0o644, -1)
}
