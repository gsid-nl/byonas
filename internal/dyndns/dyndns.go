// Package dyndns keeps a name on the address the house has on the internet,
// for a provider that changes that address now and then. byonasd asks every
// five minutes which address it comes from, and changes the name's A record
// when that is another one.
//
// It asks the DNS provider itself, with the API credentials byonas has for
// the certificate. The provider gets to know the address anyway, as it is
// what the record says, so no other service on the internet hears of the
// NAS, and the router does not have to take part.
package dyndns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gsid-nl/byonas/internal/certs"
	"github.com/gsid-nl/byonas/internal/network"
	"github.com/gsid-nl/byonas/internal/rpc"
)

const (
	// every is how often byonasd looks at the address.
	every = 5 * time.Minute
	// verifyAfter: the record itself is read again after this long, in case
	// somebody changed it at the provider.
	verifyAfter = 24 * time.Hour
)

// conf is the file: the name, and what the provider last had.
type conf struct {
	Host    string `json:"host"`
	Address string `json:"address,omitempty"`
	Changed int64  `json:"changed,omitempty"`
}

// Status is what dyndns.status returns.
type Status struct {
	// Provider is the DNS provider byonas has the API credentials of, empty
	// when it has none.
	Provider string `json:"provider,omitempty"`
	// Host is the name that follows the address, empty when this is off.
	Host    string `json:"host,omitempty"`
	Address string `json:"address,omitempty"`
	Changed int64  `json:"changed,omitempty"`
	// Checked is when the address was last looked at and the name was right.
	Checked int64 `json:"checked,omitempty"`
	// Error is why it does not work now, Since since when.
	Error string `json:"error,omitempty"`
	Since int64  `json:"since,omitempty"`
	// IPv6 is where the name leads over IPv6, which byonas does not keep.
	IPv6 []string `json:"ipv6,omitempty"`
}

// SetArgs are the arguments of dyndns.set. An empty Host turns it off and
// leaves the record as it is.
type SetArgs struct {
	Host string `json:"host"`
	// Replace: the name may lead somewhere else now.
	Replace bool `json:"replace,omitempty"`
}

// SetResult is what dyndns.set returns.
type SetResult struct {
	// Elsewhere: the name leads to this address now, which is not the
	// house's, and nothing was changed. Ask, and set again with Replace.
	Elsewhere string `json:"elsewhere,omitempty"`
	Address   string `json:"address,omitempty"`
}

// Manager keeps the name.
type Manager struct {
	File string // /etc/byonas/dyndns.json
	Log  *slog.Logger

	names  func() (certs.Names, error)
	client func(context.Context) (*http.Client, error)
	now    func() time.Time

	mu       sync.Mutex // the file, and what is below
	checked  time.Time
	verified time.Time
	err      string
	since    time.Time
	ipv6     []string

	work sync.Mutex // one look or change at a time
}

// NewManager returns the Manager, with the DNS provider of the certificate.
func NewManager(log *slog.Logger, c *certs.Manager) *Manager {
	return &Manager{File: "/etc/byonas/dyndns.json", Log: log, names: c.Names, client: homeClient, now: time.Now}
}

func (m *Manager) read() (conf, error) {
	var c conf
	b, err := os.ReadFile(m.File)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(b, &c)
}

func (m *Manager) write(c conf) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.File), 0o755); err != nil {
		return err
	}
	tmp := m.File + ".new"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.File)
}

// Status returns the name and how it goes.
func (m *Manager) Status() (Status, error) {
	var out Status
	if n, err := m.names(); err == nil && n != nil {
		out.Provider = n.Provider()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.read()
	if err != nil || c.Host == "" {
		return out, err
	}
	out.Host, out.Address, out.Changed, out.Error, out.IPv6 = c.Host, c.Address, c.Changed, m.err, m.ipv6
	if !m.checked.IsZero() {
		out.Checked = m.checked.Unix()
	}
	if m.err != "" {
		out.Since = m.since.Unix()
	}
	return out, nil
}

// address is the house's address on the internet, as the provider sees it.
func (m *Manager) address(ctx context.Context, n certs.Names) (netip.Addr, error) {
	c, err := m.client(ctx)
	if err != nil {
		return netip.Addr{}, err
	}
	defer c.CloseIdleConnections()
	a, err := n.Address(ctx, c)
	if err != nil {
		return a, err
	}
	if !a.Is4() || !a.IsGlobalUnicast() || a.IsPrivate() || shared.Contains(a) {
		return a, fmt.Errorf("%s is not an address on the internet", a)
	}
	return a, nil
}

// shared are the addresses of providers that put several houses behind one
// (CGNAT).
var shared = netip.MustParsePrefix("100.64.0.0/10")

var errNoProvider = errors.New("byonas has no login for the API of a DNS provider: fill it in under System, HTTPS")

// Set makes the name follow the house's address, from now on.
func (m *Manager) Set(ctx context.Context, a SetArgs) (SetResult, error) {
	m.work.Lock()
	defer m.work.Unlock()
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(a.Host), "."))
	if host == "" {
		return SetResult{}, m.keep(conf{}, nil)
	}
	if !certs.IsHostName(host) {
		return SetResult{}, rpc.BadRequest("%q is not a name on the internet, such as home.example.com", a.Host)
	}
	n, err := m.names()
	if err != nil {
		return SetResult{}, err
	}
	if n == nil {
		return SetResult{}, rpc.BadRequest("%v", errNoProvider)
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second) // the page waits for it
	defer cancel()
	addr, err := m.address(ctx, n)
	if err != nil {
		return SetResult{}, rpc.BadRequest("finding your address on the internet: %v", err)
	}
	r, err := n.Look(ctx, host)
	if err != nil {
		return SetResult{}, rpc.BadRequest("%v", err)
	}
	out := SetResult{Address: addr.String()}
	c := conf{Host: host, Address: addr.String()}
	if was, err := m.read(); err == nil && was.Host == host && was.Address == c.Address {
		c.Changed = was.Changed
	}
	if r.ID == "" || r.Addr != addr {
		if r.ID != "" && !a.Replace {
			out.Elsewhere = r.Addr.String()
			return out, nil
		}
		if err := n.Point(ctx, r, addr); err != nil {
			return SetResult{}, rpc.BadRequest("%v", err)
		}
		c.Changed = m.now().Unix()
	}
	m.Log.Info("dynamic DNS is on", "host", host, "address", addr)
	return out, m.keep(c, r.IPv6)
}

// keep writes c, after a look or change that went well.
func (m *Manager) keep(c conf, ipv6 []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.write(c); err != nil {
		return err
	}
	m.checked, m.verified, m.err, m.ipv6 = m.now(), m.now(), "", ipv6
	return nil
}

// Run keeps the name right until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		m.look(ctx)
		t.Reset(every)
	}
}

// look changes the record when the house has another address, and reads it
// once a day to see that it is still right.
func (m *Manager) look(ctx context.Context) {
	m.work.Lock()
	defer m.work.Unlock()
	m.mu.Lock()
	c, err := m.read()
	m.mu.Unlock()
	if err == nil && c.Host == "" {
		return
	}
	if err == nil {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		err = m.follow(ctx, c)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil {
		if m.err != "" {
			m.Log.Info("the name follows the address again", "host", c.Host)
		}
		m.checked, m.err = m.now(), ""
		return
	}
	if m.err == "" {
		m.since = m.now()
	}
	why := strings.TrimSuffix(err.Error(), ".")
	if m.err != why {
		m.Log.Warn("dynamic DNS", "host", c.Host, "err", why)
	}
	m.err = why
}

func (m *Manager) follow(ctx context.Context, c conf) error {
	n, err := m.names()
	if err != nil {
		return err
	}
	if n == nil {
		return errNoProvider
	}
	addr, err := m.address(ctx, n)
	if err != nil {
		return err
	}
	if addr.String() == c.Address && m.now().Sub(m.verified) < verifyAfter {
		return nil
	}
	r, err := n.Look(ctx, c.Host)
	if err != nil {
		return err
	}
	if r.ID == "" || r.Addr != addr {
		if err := n.Point(ctx, r, addr); err != nil {
			return err
		}
		m.Log.Info("the house has another address: the name follows", "host", c.Host, "address", addr, "was", r.Addr)
		c.Changed = m.now().Unix()
	}
	c.Address = addr.String()
	return m.keep(c, r.IPv6)
}

// homeClient goes out through the home network, also when a VPN on the NAS
// takes all its other traffic: that one's address is not the house's. And
// over IPv4, as that is the address the record is for.
func homeClient(ctx context.Context) (*http.Client, error) {
	st, err := network.NewReader().Read(ctx)
	if err != nil {
		return nil, err
	}
	dev := ""
	for _, g := range st.Gateways {
		for _, i := range st.Interfaces {
			if dev == "" && g.Family == "inet" && i.Name == g.Interface && i.MAC != "" {
				dev = i.Name // a tunnel has no MAC address
			}
		}
	}
	if dev == "" {
		return nil, errors.New("the NAS has no way to the internet (no default gateway)")
	}
	d := &net.Dialer{Timeout: 15 * time.Second, Control: func(_, _ string, c syscall.RawConn) error {
		var serr error
		if err := c.Control(func(fd uintptr) { serr = syscall.BindToDevice(int(fd), dev) }); err != nil {
			return err
		}
		return serr
	}}
	return &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) { return d.DialContext(ctx, "tcp4", addr) },
	}}, nil
}

// HandleStatus is dyndns.status.
func (m *Manager) HandleStatus(_ context.Context, raw json.RawMessage) (any, error) {
	if err := rpc.DecodeArgs(raw, &struct{}{}); err != nil {
		return nil, err
	}
	return m.Status()
}

// HandleSet is dyndns.set.
func (m *Manager) HandleSet(ctx context.Context, raw json.RawMessage) (any, error) {
	var a SetArgs
	if err := rpc.DecodeArgs(raw, &a); err != nil {
		return nil, err
	}
	return m.Set(ctx, a)
}
