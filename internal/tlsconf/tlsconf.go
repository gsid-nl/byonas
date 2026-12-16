// Package tlsconf gives byonas-web its certificate: the files the owner
// configured (reloaded when a renewal replaces them), or else a self-signed
// one that byonas makes and keeps.
//
// A self-signed certificate is enough for a password login after accepting
// the browser's warning once. Passkeys need a certificate the browser trusts,
// for a name it can reach: that is what the configured files are for.
package tlsconf

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/gsid-nl/byonas/internal/atomicfile"
)

// recheck is how often the configured files are looked at for a renewal.
const recheck = 30 * time.Second

func base() *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12}
}

// Files serves the certificate in certFile and keyFile. They are read now, so
// a broken configuration fails at start, and read again whenever they change.
func Files(log *slog.Logger, certFile, keyFile string) (*tls.Config, error) {
	r := &reloader{log: log, certFile: certFile, keyFile: keyFile, now: time.Now}
	if err := r.load(); err != nil {
		return nil, err
	}
	cfg := base()
	cfg.GetCertificate = r.get
	return cfg, nil
}

type reloader struct {
	log               *slog.Logger
	certFile, keyFile string
	now               func() time.Time

	mu      sync.Mutex
	cert    *tls.Certificate
	stamp   string // mtimes and sizes of both files when cert was read
	checked time.Time
}

func (r *reloader) fileStamp() (string, error) {
	var s string
	for _, f := range []string{r.certFile, r.keyFile} {
		fi, err := os.Stat(f)
		if err != nil {
			return "", err
		}
		s += fmt.Sprintf("%d/%d;", fi.ModTime().UnixNano(), fi.Size())
	}
	return s, nil
}

func (r *reloader) load() error {
	stamp, err := r.fileStamp()
	if err != nil {
		return err
	}
	cert, err := tls.LoadX509KeyPair(r.certFile, r.keyFile)
	if err != nil {
		return err
	}
	r.cert, r.stamp, r.checked = &cert, stamp, r.now()
	return nil
}

func (r *reloader) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.now().Sub(r.checked) >= recheck {
		r.checked = r.now()
		if stamp, err := r.fileStamp(); err == nil && stamp != r.stamp {
			// A renewal may write the two files one after the other: a
			// pair that does not match yet is tried again next time.
			if err := r.load(); err != nil {
				r.log.Warn("certificate changed but cannot be loaded, keeping the old one", "err", err)
			} else {
				r.log.Info("certificate reloaded", "file", r.certFile)
			}
		}
	}
	return r.cert, nil
}

// SelfSigned serves a self-signed certificate kept in dir, made on first use
// and made again when it is within 30 days of expiring. The new one keeps
// the key: the backup agents pin it, so they go on trusting the NAS.
func SelfSigned(log *slog.Logger, dir string) (*tls.Config, error) {
	cert, err := selfSigned(log, dir, time.Now())
	if err != nil {
		return nil, err
	}
	cfg := base()
	cfg.Certificates = []tls.Certificate{cert}
	return cfg, nil
}

func selfSigned(log *slog.Logger, dir string, now time.Time) (tls.Certificate, error) {
	certFile, keyFile := filepath.Join(dir, "selfsigned.crt"), filepath.Join(dir, "selfsigned.key")
	if cert, err := tls.LoadX509KeyPair(certFile, keyFile); err == nil {
		if cert.Leaf != nil && now.Add(30*24*time.Hour).Before(cert.Leaf.NotAfter) {
			return cert, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		log.Warn("self-signed certificate unreadable, making a new one", "err", err)
	}

	key := readKey(keyFile)
	certPEM, keyPEM, err := generateWith(now, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return tls.Certificate{}, err
	}
	if err := atomicfile.Write(keyFile, keyPEM, 0o600); err != nil {
		return tls.Certificate{}, err
	}
	if err := atomicfile.Write(certFile, certPEM, 0o644); err != nil {
		return tls.Certificate{}, err
	}
	log.Info("made a self-signed certificate", "file", certFile, "same_key", key != nil)
	return tls.X509KeyPair(certPEM, keyPEM)
}

// readKey is the ECDSA key in file, nil when there is none.
func readKey(file string) *ecdsa.PrivateKey {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return nil
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil
	}
	key, _ := k.(*ecdsa.PrivateKey)
	return key
}

// generate makes a two-year ECDSA certificate for this machine's names and
// addresses, with a new key.
func generate(now time.Time) (certPEM, keyPEM []byte, err error) { return generateWith(now, nil) }

// generateWith is generate with key, or a new key when it is nil.
func generateWith(now time.Time, key *ecdsa.PrivateKey) (certPEM, keyPEM []byte, err error) {
	if key == nil {
		if key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
			return nil, nil, err
		}
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, nil, err
	}
	host, _ := os.Hostname()
	if host == "" {
		host = "byonas"
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: host, Organization: []string{"byonas self-signed"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(2 * 365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{host, host + ".local", "localhost"},
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && !ipn.IP.IsLinkLocalUnicast() {
				tmpl.IPAddresses = append(tmpl.IPAddresses, ipn.IP)
			}
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), nil
}

// Covers reports whether cfg's certificate is valid for host, a DNS name.
// byonas-web offers passkeys only there: a browser makes passkeys only for a
// name whose certificate it trusts. A self-signed certificate is never trusted
// without extra steps, so callers ask this only for configured files.
func Covers(cfg *tls.Config, host string) bool {
	if cfg == nil || cfg.GetCertificate == nil || net.ParseIP(host) != nil {
		return false
	}
	cert, err := cfg.GetCertificate(&tls.ClientHelloInfo{ServerName: host})
	if err != nil || cert == nil || cert.Leaf == nil {
		return false
	}
	return cert.Leaf.VerifyHostname(host) == nil
}

// Managed serves the certificate byonasd gets from Let's Encrypt, in dir,
// once it is there, for the name it is for; the self-signed one in selfDir
// until then, and always to whoever comes by another name or an address.
// So a backup agent that pinned the self-signed certificate keeps reaching
// byonas after Let's Encrypt came. covers says whether the managed
// certificate is valid for a host: only then does byonas-web offer
// passkeys.
func Managed(log *slog.Logger, dir, selfDir string) (cfg *tls.Config, covers func(host string) bool, err error) {
	self, err := SelfSigned(log, selfDir)
	if err != nil {
		return nil, nil, err
	}
	r := &reloader{log: log, certFile: filepath.Join(dir, "fullchain.pem"), keyFile: filepath.Join(dir, "privkey.pem"), now: time.Now}
	managed := func(h *tls.ClientHelloInfo) *tls.Certificate {
		c, _ := r.get(h)
		return c
	}
	cfg = base()
	cfg.GetCertificate = func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
		if c := managed(h); c != nil && h.ServerName != "" && (c.Leaf == nil || c.Leaf.VerifyHostname(h.ServerName) == nil) {
			return c, nil
		}
		return &self.Certificates[0], nil
	}
	covers = func(host string) bool {
		c := managed(&tls.ClientHelloInfo{ServerName: host})
		return net.ParseIP(host) == nil && c != nil && c.Leaf != nil && c.Leaf.VerifyHostname(host) == nil
	}
	return cfg, covers, nil
}
