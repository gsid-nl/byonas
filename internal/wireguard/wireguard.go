// Package wireguard sets up WireGuard tunnels as a client, the wg-quick
// way: a file per tunnel in /etc/wireguard and the unit wg-quick@ to bring
// it up, now and at boot. That works the same under systemd-networkd,
// netplan and ifupdown, and wg-quick handles what a tunnel for all traffic
// needs (routing the endpoint outside it, DNS through resolvconf).
//
// The private key never leaves the machine: the page gets the public key.
// Turning a tunnel on or off, or changing one that is on, can cut the page
// off, so each waits for the page to answer, and is undone by a timer if
// it does not.
package wireguard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/statedir"
)

// Status is what wireguard.list returns.
type Status struct {
	// Installed: wireguard-tools is; Resolvconf: a tunnel may set DNS
	// servers, as wg-quick hands them on through resolvconf.
	Installed  bool     `json:"installed"`
	Resolvconf bool     `json:"resolvconf"`
	Tunnels    []Tunnel `json:"tunnels"`
}

// Tunnel is a WireGuard interface as the page shows it.
type Tunnel struct {
	Name      string   `json:"name"`
	File      string   `json:"file,omitempty"`
	Address   []string `json:"address"`
	DNS       []string `json:"dns"`
	MTU       int      `json:"mtu,omitempty"`
	PublicKey string   `json:"public_key,omitempty"` // this machine's
	Peer      *Peer    `json:"peer,omitempty"`
	Peers     int      `json:"peers"`
	// Editable: byonas writes the file back as it is; Why tells why not.
	Editable bool   `json:"editable"`
	Why      string `json:"why,omitempty"`
	// Active: the tunnel is up; Boot: it comes up at boot; Failed: the
	// last start failed.
	Active bool `json:"active"`
	Boot   bool `json:"boot"`
	Failed bool `json:"failed,omitempty"`
	// From the kernel: the last handshake (Unix seconds), bytes through it.
	Handshake int64 `json:"handshake,omitempty"`
	RX        int64 `json:"rx"`
	TX        int64 `json:"tx"`
	// Pending: a change that is undone unless the page answers.
	Pending *Pending `json:"pending,omitempty"`
}

// Peer is the other end of a tunnel; its preshared key stays here too.
type Peer struct {
	PublicKey  string   `json:"public_key"`
	Endpoint   string   `json:"endpoint"`
	AllowedIPs []string `json:"allowed_ips"`
	Keepalive  int      `json:"keepalive,omitempty"`
	Preshared  bool     `json:"preshared"`
	// Full: it takes all traffic, not some networks.
	Full bool `json:"full"`
}

// Pending is a change waiting for the page.
type Pending struct {
	Action   string `json:"action"` // start, stop or change
	Deadline int64  `json:"deadline"`
	unit     string
}

// Manager reads and changes the tunnels.
type Manager struct {
	Dir        string   // /etc/wireguard
	StateDir   string   // where a changed file's old version waits
	NetDir     string   // /sys/class/net
	WgQuick    string   // its path: installed when it exists
	Resolvconf []string // where resolvconf may be
	Log        *slog.Logger
	// Window: how long a change waits for the page before it is undone.
	Window time.Duration

	mu      sync.Mutex
	pending map[string]*Pending
	run     func(ctx context.Context, name string, args ...string) ([]byte, error)
	now     func() time.Time
}

// NewManager returns the Manager of this machine's tunnels.
func NewManager(log *slog.Logger) *Manager {
	return &Manager{Dir: "/etc/wireguard", StateDir: filepath.Join(statedir.Dir, "wireguard"), NetDir: "/sys/class/net",
		WgQuick: "/usr/bin/wg-quick", Resolvconf: []string{"/usr/sbin/resolvconf", "/sbin/resolvconf"},
		Log: log, Window: 45 * time.Second, run: run, now: time.Now}
}

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin", "SYSTEMD_PAGER=", "SYSTEMD_COLORS=0"}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if err != nil && errOut.Len() > 0 {
		err = errors.New(strings.TrimSpace(errOut.String()))
	}
	return out.Bytes(), err
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func (m *Manager) installed() bool { return exists(m.WgQuick) }

func (m *Manager) resolvconf() bool { return slices.ContainsFunc(m.Resolvconf, exists) }

func unit(name string) string { return "wg-quick@" + name + ".service" }

// names are those wg-quick takes, less = and +.
var validName = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,15}$`)

func checkName(name string) error {
	if !validName.MatchString(name) || name == "." || name == ".." {
		return rpc.BadRequest("a tunnel's name is 1 to 15 letters, digits, _ . or -, such as wg0")
	}
	if name == serverName {
		return rpc.BadRequest("%s is the NAS's own VPN server: choose another name", name)
	}
	return nil
}

func (m *Manager) file(name string) string { return filepath.Join(m.Dir, name+".conf") }

// read returns the tunnels' files by name: parsed, or why not.
func (m *Manager) read() (map[string]conf, []string, error) {
	files, err := filepath.Glob(filepath.Join(m.Dir, "*.conf"))
	if err != nil {
		return nil, nil, err
	}
	confs := map[string]conf{}
	var names []string
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".conf")
		if checkName(name) != nil {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, nil, err
		}
		c, err := parseConf(string(b))
		if err != nil {
			c = conf{why: "wg-quick may not read it: " + err.Error()}
		}
		confs[name] = c
		names = append(names, name)
	}
	return confs, names, nil
}

// units returns ActiveState and UnitFileState of the tunnels' units.
func (m *Manager) units(ctx context.Context, names []string) map[string][2]string {
	states := map[string][2]string{}
	if len(names) == 0 {
		return states
	}
	args := []string{"show", "--property=Id,ActiveState,UnitFileState"}
	for _, n := range names {
		args = append(args, unit(n))
	}
	out, err := m.run(ctx, "systemctl", args...)
	if err != nil {
		m.Log.Warn("systemctl show", "err", err)
		return states
	}
	for block := range strings.SplitSeq(string(out), "\n\n") {
		kv := map[string]string{}
		for l := range strings.SplitSeq(block, "\n") {
			if k, v, ok := strings.Cut(l, "="); ok {
				kv[k] = v
			}
		}
		if n, ok := strings.CutPrefix(kv["Id"], "wg-quick@"); ok {
			states[strings.TrimSuffix(n, ".service")] = [2]string{kv["ActiveState"], kv["UnitFileState"]}
		}
	}
	return states
}

// live is what the kernel knows of an interface.
type live struct {
	publicKey string
	peers     map[string][3]int64 // by public key: handshake, rx, tx
	order     []string
}

// dump reads wg show all dump. Its interface lines carry the private key,
// which is skipped.
func (m *Manager) dump(ctx context.Context) map[string]*live {
	all := map[string]*live{}
	out, err := m.run(ctx, "wg", "show", "all", "dump")
	if err != nil {
		m.Log.Warn("wg show", "err", err)
		return all
	}
	for l := range strings.SplitSeq(string(out), "\n") {
		f := strings.Split(l, "\t")
		switch len(f) {
		case 5: // interface, private key, public key, port, fwmark
			all[f[0]] = &live{publicKey: f[2], peers: map[string][3]int64{}}
		case 9: // interface, public key, psk, endpoint, allowed, handshake, rx, tx, keepalive
			if i := all[f[0]]; i != nil {
				hs, _ := strconv.ParseInt(f[5], 10, 64)
				rx, _ := strconv.ParseInt(f[6], 10, 64)
				tx, _ := strconv.ParseInt(f[7], 10, 64)
				i.peers[f[1]] = [3]int64{hs, rx, tx}
				i.order = append(i.order, f[1])
			}
		}
	}
	return all
}

// List returns the tunnels: those in Dir, then WireGuard interfaces set
// up some other way, which byonas only shows.
func (m *Manager) List(ctx context.Context) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.list(ctx)
}

func (m *Manager) list(ctx context.Context) (Status, error) {
	st := Status{Installed: m.installed(), Resolvconf: m.resolvconf(), Tunnels: []Tunnel{}}
	confs, names, err := m.read()
	if err != nil {
		return Status{}, err
	}
	var states map[string][2]string
	kernel := map[string]*live{}
	if st.Installed {
		states = m.units(ctx, names)
		kernel = m.dump(ctx)
	}
	m.expire()
	for _, name := range names {
		c := confs[name]
		t := Tunnel{Name: name, File: m.file(name), Address: c.Address, DNS: c.DNS, MTU: c.MTU, Peers: len(c.Peers),
			Editable: c.why == "", Why: c.why, Pending: m.pending[name]}
		t.PublicKey, _ = publicKey(c.PrivateKey)
		if len(c.Peers) > 0 {
			p := c.Peers[0]
			t.Peer = &Peer{PublicKey: p.PublicKey, Endpoint: p.Endpoint, AllowedIPs: p.AllowedIPs, Keepalive: p.Keepalive,
				Preshared: p.PresharedKey != "", Full: p.full()}
		}
		s := states[name]
		t.Active, t.Boot, t.Failed = s[0] == "active", s[1] == "enabled", s[0] == "failed"
		if k := kernel[name]; k != nil {
			t.Active = true
			if t.Peer != nil {
				v := k.peers[t.Peer.PublicKey]
				t.Handshake, t.RX, t.TX = v[0], v[1], v[2]
			}
		}
		st.Tunnels = append(st.Tunnels, t.clean())
	}
	var others []string
	for name := range kernel {
		if _, ok := confs[name]; !ok && name != serverName {
			others = append(others, name)
		}
	}
	slices.Sort(others)
	for _, name := range others {
		k := kernel[name]
		t := Tunnel{Name: name, PublicKey: k.publicKey, Peers: len(k.order), Active: true,
			Why: "it is set up outside " + m.Dir + ", by systemd-networkd or netplan perhaps: byonas only shows it"}
		if len(k.order) > 0 {
			v := k.peers[k.order[0]]
			t.Handshake, t.RX, t.TX = v[0], v[1], v[2]
		}
		st.Tunnels = append(st.Tunnels, t.clean())
	}
	return st, nil
}

func (t Tunnel) clean() Tunnel {
	if t.Address == nil {
		t.Address = []string{}
	}
	if t.DNS == nil {
		t.DNS = []string{}
	}
	if t.Peer != nil && t.Peer.AllowedIPs == nil {
		t.Peer.AllowedIPs = []string{}
	}
	return t
}

// expire forgets changes whose timer has run: they were undone.
func (m *Manager) expire() {
	for name, p := range m.pending {
		if m.now().Unix() > p.Deadline+10 {
			delete(m.pending, name)
		}
	}
}

// guard starts a timer that runs undo (shell) after Window, unless keep
// stops it first.
func (m *Manager) guard(ctx context.Context, name, action, undo string) error {
	if m.pending == nil {
		m.pending = map[string]*Pending{}
	}
	at := m.now()
	u := "byonas-wg-undo-" + strconv.FormatInt(at.UnixNano(), 36)
	secs := strconv.Itoa(int(m.Window / time.Second))
	out, err := m.run(ctx, "systemd-run", "--unit="+u, "--collect", "--on-active="+secs, "--timer-property=AccuracySec=1s",
		"--description=byonas: undo the change of WireGuard tunnel "+name, "/bin/sh", "-c", undo)
	if err != nil {
		return fmt.Errorf("setting the undo timer: %v %s", err, strings.TrimSpace(string(out)))
	}
	m.pending[name] = &Pending{Action: action, Deadline: at.Add(m.Window).Unix(), unit: u}
	return nil
}

// unguard stops the timer: the change stays.
func (m *Manager) unguard(ctx context.Context, name string) error {
	p := m.pending[name]
	if p == nil {
		return nil
	}
	delete(m.pending, name)
	_, err := m.run(ctx, "systemctl", "stop", p.unit+".timer")
	return err
}

// systemctl runs a start, stop or restart of a tunnel's unit; when it
// fails, the unit's last log lines say why.
func (m *Manager) systemctl(ctx context.Context, verb, name string) error {
	since := m.now().Add(-time.Second)
	if _, err := m.run(ctx, "systemctl", verb, unit(name)); err != nil {
		out, _ := m.run(ctx, "journalctl", "--unit="+unit(name), "--since=@"+strconv.FormatInt(since.Unix(), 10), "--lines=8",
			"--output=cat", "--no-pager")
		if s := strings.TrimSpace(string(out)); s != "" {
			return &rpc.Error{Code: rpc.CodeFailed, Message: "wg-quick failed:\n" + s}
		}
		return &rpc.Error{Code: rpc.CodeFailed, Message: err.Error()}
	}
	return nil
}

func (m *Manager) ready(name string) (conf, error) {
	if !m.installed() {
		return conf{}, rpc.Unavailable("WireGuard is not installed: apt install wireguard-tools")
	}
	if err := checkName(name); err != nil {
		return conf{}, err
	}
	if p := m.pending[name]; p != nil && m.now().Unix() <= p.Deadline {
		return conf{}, rpc.BadRequest("the last change of %s waits for this page to answer", name)
	}
	b, err := os.ReadFile(m.file(name))
	if errors.Is(err, os.ErrNotExist) {
		return conf{}, rpc.BadRequest("there is no tunnel %s in %s", name, m.Dir)
	}
	if err != nil {
		return conf{}, err
	}
	c, err := parseConf(string(b))
	if err != nil {
		c.why = err.Error()
	}
	return c, nil
}

func (m *Manager) isActive(ctx context.Context, name string) bool {
	out, _ := m.run(ctx, "systemctl", "is-active", unit(name))
	return strings.TrimSpace(string(out)) == "active"
}

// Turn brings a tunnel up or down, waiting for the page.
func (m *Manager) Turn(ctx context.Context, name string, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.ready(name); err != nil {
		return err
	}
	if m.isActive(ctx, name) == on {
		return nil
	}
	verb, undo, action := "start", "stop", "start"
	if !on {
		verb, undo, action = "stop", "start", "stop"
	}
	if err := m.guard(ctx, name, action, "systemctl "+undo+" "+unit(name)); err != nil {
		return err
	}
	if err := m.systemctl(ctx, verb, name); err != nil {
		m.unguard(ctx, name)
		return err
	}
	m.Log.Info("tunnel "+action, "name", name)
	return nil
}

// Keep stops the undo timer of a tunnel's change: the page answered.
func (m *Manager) Keep(ctx context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.pending[name]
	if p == nil {
		return nil
	}
	// Too close to the timer: let it run, and say so.
	if m.now().Unix() > p.Deadline-3 {
		delete(m.pending, name)
		return &rpc.Error{Code: rpc.CodeFailed, Message: "byonas undid the change of " + name +
			": this page got no answer from the NAS for " + m.Window.String() + " after it, as if the tunnel cut the connection"}
	}
	return m.unguard(ctx, name)
}

// Boot has a tunnel come up at boot, or not.
func (m *Manager) Boot(ctx context.Context, name string, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.ready(name); err != nil {
		return err
	}
	verb := "enable"
	if !on {
		verb = "disable"
	}
	if out, err := m.run(ctx, "systemctl", verb, unit(name)); err != nil {
		return &rpc.Error{Code: rpc.CodeFailed, Message: fmt.Sprintf("systemctl %s: %v %s", verb, err, strings.TrimSpace(string(out)))}
	}
	return nil
}

// Delete removes a tunnel that is down, and its start at boot.
func (m *Manager) Delete(ctx context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.ready(name); err != nil {
		return err
	}
	if m.isActive(ctx, name) {
		return rpc.BadRequest("turn %s off first", name)
	}
	m.run(ctx, "systemctl", "disable", unit(name))
	m.run(ctx, "systemctl", "reset-failed", unit(name))
	if err := os.Remove(m.file(name)); err != nil {
		return err
	}
	m.Log.Info("tunnel removed", "name", name)
	return nil
}

// SetArgs are the arguments of wireguard.set: a tunnel as the form has it.
type SetArgs struct {
	Name    string   `json:"name"`
	Address []string `json:"address"`
	DNS     []string `json:"dns"`
	MTU     int      `json:"mtu"`
	// PrivateKey: empty keeps the tunnel's, or makes one for a new tunnel.
	PrivateKey string   `json:"private_key,omitempty"`
	Peer       PeerArgs `json:"peer"`
}

// PeerArgs is the peer of SetArgs.
type PeerArgs struct {
	PublicKey  string   `json:"public_key"`
	Endpoint   string   `json:"endpoint"`
	AllowedIPs []string `json:"allowed_ips"`
	Keepalive  int      `json:"keepalive"`
	// PresharedKey: absent keeps it, empty removes it.
	PresharedKey *string `json:"preshared_key,omitempty"`
}

// ImportArgs are the arguments of wireguard.import: a wg-quick file.
type ImportArgs struct {
	Name string `json:"name"`
	Conf string `json:"conf"`
}

// NameArgs name a tunnel.
type NameArgs struct {
	Name string `json:"name"`
}

// OnArgs turn something of a tunnel on or off.
type OnArgs struct {
	Name string `json:"name"`
	On   bool   `json:"on"`
}

// Set makes a tunnel, or changes one; a tunnel that is up is restarted,
// waiting for the page.
func (m *Manager) Set(ctx context.Context, a SetArgs) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.installed() {
		return rpc.Unavailable("WireGuard is not installed: apt install wireguard-tools")
	}
	if err := checkName(a.Name); err != nil {
		return err
	}
	old, err := os.ReadFile(m.file(a.Name))
	isNew := errors.Is(err, os.ErrNotExist)
	if err != nil && !isNew {
		return err
	}
	c := conf{Address: a.Address, DNS: a.DNS, MTU: a.MTU, PrivateKey: a.PrivateKey,
		Peers: []peerConf{{PublicKey: a.Peer.PublicKey, Endpoint: a.Peer.Endpoint, AllowedIPs: a.Peer.AllowedIPs, Keepalive: a.Peer.Keepalive}}}
	if a.Peer.PresharedKey != nil {
		c.Peers[0].PresharedKey = *a.Peer.PresharedKey
	}
	if isNew {
		if err := m.free(a.Name); err != nil {
			return err
		}
		if c.PrivateKey == "" {
			c.PrivateKey = newKey()
		}
	} else {
		was, err := m.ready(a.Name)
		if err != nil {
			return err
		}
		if was.why != "" {
			return rpc.BadRequest("byonas leaves %s alone: %s", m.file(a.Name), was.why)
		}
		c.ListenPort = was.ListenPort
		if c.PrivateKey == "" {
			c.PrivateKey = was.PrivateKey
		}
		if a.Peer.PresharedKey == nil {
			c.Peers[0].PresharedKey = was.Peers[0].PresharedKey
		}
	}
	return m.write(ctx, a.Name, c, c.format(), old, isNew)
}

// Import makes a tunnel from a wg-quick file.
func (m *Manager) Import(ctx context.Context, a ImportArgs) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.installed() {
		return rpc.Unavailable("WireGuard is not installed: apt install wireguard-tools")
	}
	if err := checkName(a.Name); err != nil {
		return err
	}
	if exists(m.file(a.Name)) {
		return rpc.BadRequest("there is a tunnel %s already: choose another name", a.Name)
	}
	if err := m.free(a.Name); err != nil {
		return err
	}
	c, err := parseConf(a.Conf)
	if err != nil {
		return rpc.BadRequest("this is not a WireGuard file: %v", err)
	}
	if c.why != "" {
		return rpc.BadRequest("byonas does not import this file: %s", c.why)
	}
	// As it came, comments and all: byonas understood every line.
	return m.write(ctx, a.Name, c, a.Conf, nil, true)
}

// free refuses a new tunnel's name when an interface has it.
func (m *Manager) free(name string) error {
	if exists(filepath.Join(m.NetDir, name)) {
		return rpc.BadRequest("there is an interface %s already: choose another name", name)
	}
	return nil
}

func (m *Manager) write(ctx context.Context, name string, c conf, text string, old []byte, isNew bool) error {
	if err := c.check(); err != nil {
		return rpc.BadRequest("%v", err)
	}
	if len(c.DNS) > 0 && !m.resolvconf() {
		return rpc.BadRequest("wg-quick hands DNS servers on through resolvconf, which is not installed: install systemd-resolved or openresolv, or leave the DNS servers empty")
	}
	if err := os.MkdirAll(m.Dir, 0o700); err != nil {
		return err
	}
	if isNew {
		if err := writeFile(m.file(name), []byte(text)); err != nil {
			return err
		}
		m.Log.Info("tunnel made", "name", name)
		return nil
	}
	if !m.isActive(ctx, name) {
		if err := writeFile(m.file(name), []byte(text)); err != nil {
			return err
		}
		m.Log.Info("tunnel changed", "name", name)
		return nil
	}
	// Up: restart it on the new file; the old one comes back unless the
	// page answers.
	if err := os.MkdirAll(m.StateDir, 0o700); err != nil {
		return err
	}
	saved := filepath.Join(m.StateDir, name+".conf")
	if err := writeFile(saved, old); err != nil {
		return err
	}
	undo := "install -m 0600 " + saved + " " + m.file(name) + " && systemctl restart " + unit(name)
	if err := m.guard(ctx, name, "change", undo); err != nil {
		return err
	}
	if err := writeFile(m.file(name), []byte(text)); err != nil {
		m.unguard(ctx, name)
		return err
	}
	if err := m.systemctl(ctx, "restart", name); err != nil {
		writeFile(m.file(name), old)
		m.systemctl(ctx, "restart", name)
		m.unguard(ctx, name)
		return err
	}
	m.Log.Info("tunnel changed", "name", name)
	return nil
}

// writeFile replaces file atomically, readable by root only: it holds a
// private key.
func writeFile(file string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(file), ".byonas-wg-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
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

var done = struct{}{}

// HandleList is wireguard.list.
func (m *Manager) HandleList(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := decode[struct{}](raw); err != nil {
		return nil, err
	}
	return m.List(ctx)
}

// HandleSet is wireguard.set.
func (m *Manager) HandleSet(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[SetArgs](raw)
	if err != nil {
		return nil, err
	}
	return done, m.Set(ctx, a)
}

// HandleImport is wireguard.import.
func (m *Manager) HandleImport(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[ImportArgs](raw)
	if err != nil {
		return nil, err
	}
	return done, m.Import(ctx, a)
}

// HandleTurn is wireguard.turn: up or down.
func (m *Manager) HandleTurn(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[OnArgs](raw)
	if err != nil {
		return nil, err
	}
	return done, m.Turn(ctx, a.Name, a.On)
}

// HandleBoot is wireguard.boot.
func (m *Manager) HandleBoot(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[OnArgs](raw)
	if err != nil {
		return nil, err
	}
	return done, m.Boot(ctx, a.Name, a.On)
}

// HandleKeep is wireguard.keep.
func (m *Manager) HandleKeep(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[NameArgs](raw)
	if err != nil {
		return nil, err
	}
	return done, m.Keep(ctx, a.Name)
}

// HandleDelete is wireguard.delete.
func (m *Manager) HandleDelete(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[NameArgs](raw)
	if err != nil {
		return nil, err
	}
	return done, m.Delete(ctx, a.Name)
}
