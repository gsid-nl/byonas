// Package certs gets byonas-web a certificate browsers trust, from Let's
// Encrypt, so passkeys work. A NAS is rarely reachable from the internet, so
// it proves the name with a DNS-01 challenge: a TXT record set through the
// API of the DNS provider. byonasd renews the certificate by itself, 30 days
// before it expires and every day after that until it works; byonas-web
// picks up the new files without a restart.
//
// The API credentials stay in a file only root reads; the page gets whether
// a password is set, never the password.
package certs

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/acme"

	"github.com/gsid-nl/byonas/internal/rpc"
)

const (
	production = "https://acme-v02.api.letsencrypt.org/directory"
	staging    = "https://acme-staging-v02.api.letsencrypt.org/directory"
	// renewBefore: a certificate this close to its end is renewed.
	renewBefore = 30 * 24 * time.Hour
	// retryAfter: after a failed attempt, the next one waits this long.
	retryAfter = 23 * time.Hour
)

// Config is what the page sets.
type Config struct {
	Host     string  `json:"host"`
	Email    string  `json:"email,omitempty"`
	Provider string  `json:"provider"` // cloudns
	Staging  bool    `json:"staging,omitempty"`
	ClouDNS  ClouDNS `json:"cloudns"`
}

// stored is the config file: Config with the ACME account key.
type stored struct {
	Config
	AccountKey string `json:"account_key,omitempty"` // PEM
	// Last is the last attempt without its log, so a restart of byonasd
	// does not try again at once (Let's Encrypt limits failed attempts).
	Last *Attempt `json:"last,omitempty"`
	// Apps are certificates for apps' own names, such as Nextcloud's.
	Apps []AppCert `json:"apps,omitempty"`
}

// AppCert is a certificate for an app's own name: the same account and DNS
// provider as the NAS's own, its files in the app's folder (fullchain.pem,
// and privkey.pem for root only), where the app's proxy reads them.
type AppCert struct {
	Host string   `json:"host"`
	Dir  string   `json:"dir"`
	Last *Attempt `json:"last,omitempty"`
}

// Status is what certs.status returns.
type Status struct {
	Host        string    `json:"host"`
	Email       string    `json:"email,omitempty"`
	Provider    string    `json:"provider"`
	Staging     bool      `json:"staging"`
	AuthID      string    `json:"auth_id,omitempty"`
	SubAuthID   string    `json:"sub_auth_id,omitempty"`
	HasPassword bool      `json:"has_password"`
	Cert        *CertInfo `json:"cert,omitempty"`
	Last        *Attempt  `json:"last,omitempty"`
	Running     bool      `json:"running"`
	// Next: when byonasd tries next (Unix seconds), 0 when it has nothing
	// to do.
	Next int64 `json:"next,omitempty"`
	// Resolves: the addresses Host has on this network; Here: one of them
	// is this machine's.
	Resolves []string `json:"resolves"`
	Here     bool     `json:"here"`
	Dir      string   `json:"dir"`
}

// CertInfo describes the certificate in Dir.
type CertInfo struct {
	Names      []string `json:"names"`
	Issuer     string   `json:"issuer"`
	SelfSigned bool     `json:"self_signed,omitempty"`
	NotBefore  int64    `json:"not_before"`
	NotAfter   int64    `json:"not_after"`
}

// Attempt is the last request for a certificate.
type Attempt struct {
	At      int64    `json:"at"`
	OK      bool     `json:"ok"`
	Message string   `json:"message"`
	Log     []string `json:"log"`
}

// Manager gets and renews the certificate.
type Manager struct {
	File  string // /etc/byonas/acme.json: config, credentials, account key
	Dir   string // /etc/byonas/acme: fullchain.pem and privkey.pem
	Group string // may read the private key: byonas-web's
	Log   *slog.Logger

	// Saved is called with an app certificate's folder after a new
	// certificate was written there, so the app can load it.
	Saved func(dir string)

	mu      sync.Mutex
	running bool
	last    *Attempt
	appLast map[string]*Attempt // by folder, while byonasd runs
	// looked: the last lookup of the host, kept a minute; the overview
	// asks every few seconds.
	looked struct {
		host  string
		at    time.Time
		addrs []string
		here  bool
	}
	now func() time.Time
	// newDNS and directory are replaceable for tests.
	newDNS    func(Config) (dns, error)
	directory func(Config) string
}

// NewManager returns the Manager of this machine's certificate.
func NewManager(log *slog.Logger) *Manager {
	return &Manager{File: "/etc/byonas/acme.json", Dir: "/etc/byonas/acme", Group: "byonas", Log: log, now: time.Now, appLast: map[string]*Attempt{},
		newDNS: func(c Config) (dns, error) {
			if c.Provider != "cloudns" {
				return nil, fmt.Errorf("unknown DNS provider %q", c.Provider)
			}
			return newClouDNS(c.ClouDNS), nil
		},
		directory: func(c Config) string {
			if c.Staging {
				return staging
			}
			return production
		}}
}

func (m *Manager) read() (stored, error) {
	var s stored
	b, err := os.ReadFile(m.File)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(b, &s)
}

func (m *Manager) write(s stored) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.File), 0o755); err != nil {
		return err
	}
	return writeFile(m.File, append(b, '\n'), 0o600, -1)
}

// cert reads the certificate in Dir.
func (m *Manager) cert() *CertInfo { return readCert(m.Dir) }

// readCert reads the certificate in dir, nil when there is none.
func readCert(dir string) *CertInfo {
	b, err := os.ReadFile(filepath.Join(dir, "fullchain.pem"))
	if err != nil {
		return nil
	}
	blk, _ := pem.Decode(b)
	if blk == nil {
		return nil
	}
	c, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		return nil
	}
	issuer := c.Issuer.CommonName
	if len(c.Issuer.Organization) > 0 {
		issuer = c.Issuer.Organization[0] + " " + issuer
	}
	return &CertInfo{Names: c.DNSNames, Issuer: issuer, NotBefore: c.NotBefore.Unix(), NotAfter: c.NotAfter.Unix(),
		SelfSigned: bytes.Equal(c.RawIssuer, c.RawSubject)}
}

// due says when the next attempt is, given the config and the certificate.
func (m *Manager) due(s stored, c *CertInfo) time.Time {
	if s.Host == "" || !s.ready() {
		return time.Time{}
	}
	at := m.now()
	if c != nil && slices.Contains(c.Names, s.Host) {
		at = time.Unix(c.NotAfter, 0).Add(-renewBefore)
	}
	if m.last != nil && !m.last.OK {
		if retry := time.Unix(m.last.At, 0).Add(retryAfter); retry.After(at) {
			at = retry
		}
	}
	return at
}

func (s stored) ready() bool {
	return s.Provider == "cloudns" && (s.ClouDNS.AuthID != "" || s.ClouDNS.SubAuthID != "") && s.ClouDNS.Password != ""
}

// Status returns the configuration, without the password, and the state of
// the certificate.
func (m *Manager) Status(ctx context.Context) (Status, error) {
	m.mu.Lock()
	s, err := m.read()
	if err != nil {
		m.mu.Unlock()
		return Status{}, err
	}
	c := m.cert()
	st := Status{Host: s.Host, Email: s.Email, Provider: s.Provider, Staging: s.Staging, AuthID: s.ClouDNS.AuthID,
		SubAuthID: s.ClouDNS.SubAuthID, HasPassword: s.ClouDNS.Password != "", Cert: c, Last: m.last, Running: m.running,
		Resolves: []string{}, Dir: m.Dir}
	if at := m.due(s, c); !at.IsZero() {
		st.Next = at.Unix()
	}
	m.mu.Unlock()
	if st.Provider == "" {
		st.Provider = "cloudns"
	}
	if s.Host != "" {
		m.mu.Lock()
		l := m.looked
		m.mu.Unlock()
		if l.host != s.Host || time.Since(l.at) > time.Minute {
			l.host, l.at = s.Host, time.Now()
			l.addrs, l.here = resolves(ctx, s.Host)
			m.mu.Lock()
			m.looked = l
			m.mu.Unlock()
		}
		st.Resolves, st.Here = l.addrs, l.here
	}
	return st, nil
}

// resolves looks host up as the machines on this network do, and says
// whether it leads here.
func resolves(ctx context.Context, host string) ([]string, bool) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupHost(ctx, host)
	if err != nil {
		return []string{}, false
	}
	mine := map[string]bool{}
	if ifaddrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range ifaddrs {
			if ipn, ok := a.(*net.IPNet); ok {
				mine[ipn.IP.String()] = true
			}
		}
	}
	here := false
	for _, a := range addrs {
		if mine[a] {
			here = true
		}
	}
	return addrs, here
}

// SetArgs are the arguments of certs.set. An empty password keeps the
// one set.
type SetArgs = Config

var hostName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// CheckHost says why Let's Encrypt cannot certify host, nil when it can.
func CheckHost(host string) error {
	if !hostName.MatchString(host) || len(host) > 253 {
		return rpc.BadRequest("%q is not a host name, such as nas.example.com", host)
	}
	for _, tld := range []string{".local", ".lan", ".home.arpa", ".internal", ".localdomain", ".test", ".invalid"} {
		if strings.HasSuffix(host, tld) {
			return rpc.BadRequest("Let's Encrypt only certifies names in a public domain, not %s: use a name under a domain you own, such as nas.home.example.com", tld)
		}
	}
	return nil
}

// Set stores the configuration.
func (m *Manager) Set(a SetArgs) error {
	a.Host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(a.Host), "."))
	if err := CheckHost(a.Host); err != nil {
		return err
	}
	if a.Email != "" && (!strings.Contains(a.Email, "@") || strings.ContainsAny(a.Email, " \n<>")) {
		return rpc.BadRequest("%q is not a mail address", a.Email)
	}
	if a.Provider != "cloudns" {
		return rpc.BadRequest("the DNS provider is cloudns, the only one byonas knows so far")
	}
	if a.ClouDNS.AuthID != "" && a.ClouDNS.SubAuthID != "" {
		return rpc.BadRequest("give an auth-id or a sub-auth-id, not both")
	}
	for _, id := range []string{a.ClouDNS.AuthID, a.ClouDNS.SubAuthID} {
		if id != "" && !digits.MatchString(id) {
			return rpc.BadRequest("a ClouDNS auth-id is a number")
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running {
		return rpc.BadRequest("a certificate is being requested: wait for it")
	}
	s, err := m.read()
	if err != nil {
		return err
	}
	if a.ClouDNS.Password == "" {
		a.ClouDNS.Password = s.ClouDNS.Password
	}
	if a.ClouDNS.AuthID == "" && a.ClouDNS.SubAuthID == "" {
		return rpc.BadRequest("give the ClouDNS auth-id or sub-auth-id")
	}
	if a.ClouDNS.Password == "" {
		return rpc.BadRequest("give the ClouDNS API password")
	}
	if a.Host != s.Host || a.Staging != s.Staging {
		m.last = nil // a new name or CA: try at once
	}
	s.Config = a
	if err := m.write(s); err != nil {
		return err
	}
	m.Log.Info("certificate settings saved", "host", a.Host, "staging", a.Staging)
	return nil
}

var digits = regexp.MustCompile(`^[0-9]{1,12}$`)

// Renew requests a certificate now, in the background.
func (m *Manager) Renew() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.read()
	if err != nil {
		return err
	}
	if s.Host == "" || !s.ready() {
		return rpc.BadRequest("save a host name and the DNS provider's API credentials first")
	}
	if m.running {
		return nil
	}
	m.start(s, s.Host, "")
	return nil
}

// start runs an attempt in the background, for the NAS's own name (dir "")
// or an app's; m.mu is held.
func (m *Manager) start(s stored, host, dir string) {
	m.running = true
	a := &Attempt{At: m.now().Unix(), Log: []string{}}
	if dir == "" {
		m.last = a
	} else {
		m.appLast[dir] = a
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		logf := func(format string, args ...any) {
			line := time.Now().Format("15:04:05 ") + fmt.Sprintf(format, args...)
			m.mu.Lock()
			a.Log = append(a.Log, line)
			m.mu.Unlock()
		}
		save, where := m.save, m.Dir
		if dir != "" {
			save, where = func(chain, key []byte) error { return saveApp(dir, chain, key) }, dir
		}
		err := m.issue(ctx, s, host, save, logf)
		m.mu.Lock()
		defer m.mu.Unlock()
		m.running = false
		if err != nil {
			a.Message = err.Error()
			m.Log.Warn("certificate request failed", "host", host, "err", err)
		} else {
			a.OK, a.Message = true, "certificate for "+host+" saved in "+where
			m.Log.Info("certificate saved", "host", host, "dir", where)
		}
		if cur, err := m.read(); err == nil {
			last := &Attempt{At: a.At, OK: a.OK, Message: a.Message}
			if dir == "" {
				cur.Last = last
			}
			for i := range cur.Apps {
				if cur.Apps[i].Dir == dir {
					cur.Apps[i].Last = last
				}
			}
			m.write(cur)
		}
		if err == nil && dir != "" && m.Saved != nil {
			go m.Saved(dir)
		}
	}()
}

// Run renews the certificate when it is due, until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		m.mu.Lock()
		if s, err := m.read(); err == nil && !m.running {
			if m.last == nil {
				m.last = s.Last
			}
			if at := m.due(s, m.cert()); !at.IsZero() && !m.now().Before(at) {
				m.Log.Info("certificate due", "host", s.Host)
				m.start(s, s.Host, "")
			}
			// One attempt at a time: the next app waits for the next hour.
			for _, a := range s.Apps {
				if m.running {
					break
				}
				if at := m.appDue(s, a); !at.IsZero() && !m.now().Before(at) {
					m.Log.Info("certificate due", "host", a.Host, "dir", a.Dir)
					m.start(s, a.Host, a.Dir)
				}
			}
		}
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// issue gets a certificate for host and hands it to save.
func (m *Manager) issue(ctx context.Context, s stored, host string, save func(chain, key []byte) error, logf func(string, ...any)) error {
	provider, err := m.newDNS(s.Config)
	if err != nil {
		return err
	}
	key, err := m.accountKey(s)
	if err != nil {
		return err
	}
	client := &acme.Client{Key: key, DirectoryURL: m.directory(s.Config), UserAgent: "byonas"}
	acct := &acme.Account{}
	if s.Email != "" {
		acct.Contact = []string{"mailto:" + s.Email}
	}
	if _, err := client.Register(ctx, acct, acme.AcceptTOS); err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		return fmt.Errorf("registering with Let's Encrypt: %v", err)
	}
	logf("asking %s for %s", client.DirectoryURL, host)
	order, err := client.AuthorizeOrder(ctx, acme.DomainIDs(host))
	if err != nil {
		return fmt.Errorf("ordering: %v", err)
	}
	for _, u := range order.AuthzURLs {
		z, err := client.GetAuthorization(ctx, u)
		if err != nil {
			return err
		}
		if z.Status == acme.StatusValid {
			logf("%s is proven already", z.Identifier.Value)
			continue
		}
		var chal *acme.Challenge
		for _, c := range z.Challenges {
			if c.Type == "dns-01" {
				chal = c
			}
		}
		if chal == nil {
			return fmt.Errorf("Let's Encrypt offers no DNS-01 challenge for %s", z.Identifier.Value)
		}
		value, err := client.DNS01ChallengeRecord(chal.Token)
		if err != nil {
			return err
		}
		remove, err := provider.present(ctx, "_acme-challenge."+z.Identifier.Value, value, logf)
		if err != nil {
			return err
		}
		defer remove()
		if _, err := client.Accept(ctx, chal); err != nil {
			return fmt.Errorf("accepting the challenge: %v", err)
		}
		if _, err := client.WaitAuthorization(ctx, z.URI); err != nil {
			return fmt.Errorf("Let's Encrypt did not accept the TXT record: %v", err)
		}
		logf("Let's Encrypt saw the TXT record")
	}
	if order, err = client.WaitOrder(ctx, order.URI); err != nil {
		return fmt.Errorf("waiting for the order: %v", err)
	}
	certKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{DNSNames: []string{host}}, certKey)
	if err != nil {
		return err
	}
	der, _, err := client.CreateOrderCert(ctx, order.FinalizeURL, csr, true)
	if err != nil {
		return fmt.Errorf("getting the certificate: %v", err)
	}
	var chain []byte
	for _, d := range der {
		chain = append(chain, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: d})...)
	}
	keyDER, err := x509.MarshalECPrivateKey(certKey)
	if err != nil {
		return err
	}
	if err := save(chain, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})); err != nil {
		return err
	}
	logf("certificate saved, valid for 90 days")
	return nil
}

// accountKey returns the ACME account key, made and stored on first use.
func (m *Manager) accountKey(s stored) (crypto.Signer, error) {
	if blk, _ := pem.Decode([]byte(s.AccountKey)); blk != nil {
		return x509.ParseECPrivateKey(blk.Bytes)
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, err := m.read()
	if err != nil {
		return nil, err
	}
	cur.AccountKey = string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}))
	return k, m.write(cur)
}

// save writes the key, readable by Group, then the chain: byonas-web reads
// the two again when they change, and retries a pair that does not match
// yet.
func (m *Manager) save(chain, key []byte) error {
	gid := -1
	if g, err := user.LookupGroup(m.Group); err == nil {
		gid, _ = strconv.Atoi(g.Gid)
	}
	if err := os.MkdirAll(m.Dir, 0o750); err != nil {
		return err
	}
	if gid >= 0 {
		os.Chown(m.Dir, 0, gid)
	}
	if err := writeFile(filepath.Join(m.Dir, "privkey.pem"), key, 0o640, gid); err != nil {
		return err
	}
	return writeFile(filepath.Join(m.Dir, "fullchain.pem"), chain, 0o644, gid)
}

func writeFile(file string, data []byte, mode os.FileMode, gid int) error {
	tmp, err := os.CreateTemp(filepath.Dir(file), ".byonas-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if gid >= 0 {
		if err := tmp.Chown(0, gid); err != nil {
			tmp.Close()
			return err
		}
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

func decode[T any](raw json.RawMessage) (T, error) {
	var v T
	err := rpc.DecodeArgs(raw, &v)
	return v, err
}

// HandleStatus is certs.status.
func (m *Manager) HandleStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := decode[struct{}](raw); err != nil {
		return nil, err
	}
	return m.Status(ctx)
}

// HandleSet is certs.set.
func (m *Manager) HandleSet(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[SetArgs](raw)
	if err != nil {
		return nil, err
	}
	return struct{}{}, m.Set(a)
}

// HandleRenew is certs.renew.
func (m *Manager) HandleRenew(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := decode[struct{}](raw); err != nil {
		return nil, err
	}
	return struct{}{}, m.Renew()
}
