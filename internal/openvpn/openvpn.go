// Package openvpn sets up OpenVPN connections as a client, the Debian way:
// a file per connection in /etc/openvpn/client and the unit
// openvpn-client@ to bring it up, now and at boot. A username and password
// go in a file of their own next to it, readable by root only; the page
// never gets the password back.
//
// A connection file is imported as the VPN provider gives it, certificates
// inline. byonas refuses the options that run programs or write files on
// the NAS (up, down, plugin, log, ...), apart from Debian's script that
// hands the DNS servers on: OpenVPN runs as root. Turning a connection on
// or off can cut the page off, so it waits for the page to answer and is
// undone by a timer if it does not, as for WireGuard.
package openvpn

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
)

// Status is what openvpn.list returns.
type Status struct {
	Installed bool     `json:"installed"`
	Clients   []Client `json:"clients"`
}

// Client is a connection as the page shows it.
type Client struct {
	Name    string   `json:"name"`
	File    string   `json:"file"`
	Remotes []string `json:"remotes"` // host port/proto
	// Full: the file sends all traffic through the tunnel
	// (redirect-gateway); the server may still push it otherwise.
	Full bool `json:"full"`
	// Auth: it logs in with a username and password; User is the name.
	Auth bool   `json:"auth"`
	User string `json:"user,omitempty"`
	Why  string `json:"why,omitempty"` // why byonas does not start it
	// Active: connected; Connecting: started, not there yet, Problem
	// the last error since; Failed: the last start failed; Boot: it starts
	// at boot.
	Active     bool   `json:"active"`
	Connecting bool   `json:"connecting"`
	Problem    string `json:"problem,omitempty"`
	Failed     bool   `json:"failed"`
	Boot       bool   `json:"boot"`
	// Interface and Addresses of the tunnel while it is up.
	Interface string   `json:"interface,omitempty"`
	Addresses []string `json:"addresses"`
	Pending   *Pending `json:"pending,omitempty"`
}

// Pending is a change waiting for the page.
type Pending struct {
	Action   string `json:"action"` // start or stop
	Deadline int64  `json:"deadline"`
	unit     string
}

// Manager reads and changes the connections.
type Manager struct {
	Dir     string // /etc/openvpn/client
	OpenVPN string // /usr/sbin/openvpn: installed when it exists
	Log     *slog.Logger
	// Window: how long a change waits for the page before it is undone.
	Window time.Duration

	mu      sync.Mutex
	pending map[string]*Pending
	run     func(ctx context.Context, name string, args ...string) ([]byte, error)
	now     func() time.Time
}

// NewManager returns the Manager of this machine's connections.
func NewManager(log *slog.Logger) *Manager {
	return &Manager{Dir: "/etc/openvpn/client", OpenVPN: "/usr/sbin/openvpn", Log: log, Window: 45 * time.Second, run: run, now: time.Now}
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

func unit(name string) string { return "openvpn-client@" + name + ".service" }

var validName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,31}$`)

func checkName(name string) error {
	if !validName.MatchString(name) {
		return rpc.BadRequest("a connection's name is 1 to 32 letters, digits, _ . or -, starting with a letter or digit, such as office")
	}
	return nil
}

func (m *Manager) file(name string) string { return filepath.Join(m.Dir, name+".conf") }
func (m *Manager) auth(name string) string { return filepath.Join(m.Dir, name+".auth") }

// conf is what byonas reads from a connection file.
type conf struct {
	remotes []string
	full    bool
	auth    bool
	why     string
}

// Options that run a program or write a file, which byonas does not take
// from a file: OpenVPN runs them as root.
var refused = map[string]bool{
	"up": true, "down": true, "route-up": true, "route-pre-down": true, "ipchange": true, "tls-verify": true,
	"auth-user-pass-verify": true, "client-connect": true, "client-disconnect": true, "learn-address": true,
	"plugin": true, "management": true, "daemon": true, "log": true, "log-append": true, "cd": true, "chroot": true,
	"writepid": true, "status": true, "config": true, "askpass": true, "tmp-dir": true, "iproute": true,
	"auth-gen-token-secret": true, "ifconfig-pool-persist": true, "replay-persist": true, "tls-export-cert": true,
}

// Options that name a file: fine inline (<ca>...</ca>), refused as a path.
var fileOptions = map[string]bool{
	"ca": true, "cert": true, "key": true, "tls-auth": true, "tls-crypt": true, "tls-crypt-v2": true, "pkcs12": true,
	"crl-verify": true, "secret": true, "extra-certs": true, "dh": true, "http-proxy-user-pass": true,
}

// dnsScripts are Debian's scripts that hand the DNS servers a server
// pushes on to resolvconf or systemd-resolved: up and down may run those.
var dnsScripts = []string{"/etc/openvpn/update-resolv-conf", "/etc/openvpn/update-systemd-resolved"}

// parse reads a connection file, and says what in it byonas refuses.
func parse(text string) (conf, error) {
	var c conf
	inline := map[string]bool{}
	block := ""
	client := false
	type opt struct{ name, arg string }
	var opts []opt
	for raw := range strings.SplitSeq(text, "\n") {
		l := strings.TrimSpace(raw)
		if block != "" {
			if strings.EqualFold(l, "</"+block+">") {
				block = ""
			}
			continue
		}
		if l == "" || l[0] == '#' || l[0] == ';' {
			continue
		}
		if strings.HasPrefix(l, "<") && strings.HasSuffix(l, ">") && !strings.HasPrefix(l, "</") {
			block = strings.ToLower(strings.Trim(l, "<>"))
			inline[block] = true
			continue
		}
		f := strings.Fields(l)
		name := strings.ToLower(strings.TrimPrefix(f[0], "--"))
		opts = append(opts, opt{name, strings.Join(f[1:], " ")})
	}
	if block != "" {
		return c, fmt.Errorf("<%s> is not closed", block)
	}
	for _, o := range opts {
		switch {
		case o.name == "client" || o.name == "pull":
			client = true
		case o.name == "remote":
			f := strings.Fields(o.arg)
			if len(f) == 0 {
				return c, errors.New("remote without a server")
			}
			r := f[0]
			if len(f) > 1 {
				r += " " + f[1]
			}
			if len(f) > 2 {
				r += "/" + f[2]
			}
			c.remotes = append(c.remotes, r)
		case o.name == "redirect-gateway":
			c.full = true
		case o.name == "auth-user-pass":
			c.auth = true
		case o.name == "up" || o.name == "down":
			if !slices.Contains(dnsScripts, o.arg) {
				return c, fmt.Errorf("%s runs %q, a program on the NAS, as root: byonas only allows Debian's DNS scripts there", o.name, o.arg)
			}
		case o.name == "http-proxy" || o.name == "socks-proxy":
			// The third word can be a file with a login, which OpenVPN
			// reads as root and sends to the proxy.
			if f := strings.Fields(o.arg); len(f) > 2 && !slices.Contains([]string{"auto", "auto-nct", "stdin"}, f[2]) {
				return c, fmt.Errorf("%s reads the login file %s on the NAS: use <http-proxy-user-pass> inline instead", o.name, f[2])
			}
		case o.name == "script-security":
			if n, _ := strconv.Atoi(o.arg); n > 2 {
				return c, errors.New("script-security above 2 lets the server have programs run on the NAS")
			}
		case refused[o.name]:
			return c, fmt.Errorf("%s runs a program or writes a file on the NAS, as root", o.name)
		case fileOptions[o.name]:
			if !inline[o.name] && o.arg != "[inline]" && !strings.HasPrefix(o.arg, "[inline]") {
				return c, fmt.Errorf("%s refers to %s, a file of its own: use the file with the certificates inline (<%s>...</%s>), as VPN providers give it", o.name, o.arg, o.name, o.name)
			}
		}
	}
	if !client {
		return c, errors.New("it has no client option: this is not a client's file")
	}
	if len(c.remotes) == 0 {
		return c, errors.New("it names no server (remote)")
	}
	return c, nil
}

var authLine = regexp.MustCompile(`(?m)^[ \t]*-{0,2}auth-user-pass\b.*$`)

// withAuth points auth-user-pass at the connection's own file.
func (m *Manager) withAuth(name, text string) string {
	return authLine.ReplaceAllString(text, "auth-user-pass "+m.auth(name))
}

// units returns ActiveState and UnitFileState of the connections' units.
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
		if n, ok := strings.CutPrefix(kv["Id"], "openvpn-client@"); ok {
			states[strings.TrimSuffix(n, ".service")] = [2]string{kv["ActiveState"], kv["UnitFileState"]}
		}
	}
	return states
}

var (
	tunOpened = regexp.MustCompile(`TUN/TAP device (\S+) opened`)
	// A start or restart of the connection: OpenVPN's banner, or the
	// signal it restarts on after a lost connection or an error.
	restarted = regexp.MustCompile(`^OpenVPN \d|process restarting|SIGTERM|SIGHUP`)
	problem   = regexp.MustCompile(`(?i)error|failed|refused|timeout|unreachable`)
)

// session reads a running connection's log since its last (re)start:
// whether OpenVPN finished connecting, the last error before that, and the
// tunnel's interface. systemd calls the unit active from the start on, also
// while every attempt fails.
func (m *Manager) session(ctx context.Context, name string) (connected bool, why, dev string) {
	out, err := m.run(ctx, "journalctl", "--unit="+unit(name), "--lines=300", "--output=cat", "--no-pager")
	if err != nil {
		return false, "", ""
	}
	for l := range strings.SplitSeq(string(out), "\n") {
		l = strings.TrimSpace(l)
		switch {
		case restarted.MatchString(l):
			connected, dev = false, ""
		case strings.Contains(l, "Initialization Sequence Completed"):
			connected, why = true, ""
		case tunOpened.MatchString(l):
			dev = tunOpened.FindStringSubmatch(l)[1]
		case !connected && problem.MatchString(l):
			why = l
		}
	}
	return connected, why, dev
}

// addresses returns an interface's addresses, link-local ones left out.
func (m *Manager) addresses(ctx context.Context, dev string) []string {
	addrs := []string{}
	out, err := m.run(ctx, "ip", "-j", "addr", "show", "dev", dev)
	if err != nil {
		return addrs
	}
	var ip []struct {
		Addr []struct {
			Local  string `json:"local"`
			Prefix int    `json:"prefixlen"`
			Scope  string `json:"scope"`
		} `json:"addr_info"`
	}
	if json.Unmarshal(out, &ip) == nil {
		for _, i := range ip {
			for _, a := range i.Addr {
				if a.Scope != "link" {
					addrs = append(addrs, fmt.Sprintf("%s/%d", a.Local, a.Prefix))
				}
			}
		}
	}
	return addrs
}

// List returns the connections in Dir.
func (m *Manager) List(ctx context.Context) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := Status{Installed: exists(m.OpenVPN), Clients: []Client{}}
	files, err := filepath.Glob(filepath.Join(m.Dir, "*.conf"))
	if err != nil {
		return Status{}, err
	}
	var names []string
	for _, f := range files {
		if n := strings.TrimSuffix(filepath.Base(f), ".conf"); checkName(n) == nil {
			names = append(names, n)
		}
	}
	states := map[string][2]string{}
	if st.Installed {
		states = m.units(ctx, names)
	}
	m.expire()
	for _, n := range names {
		c := Client{Name: n, File: m.file(n), Remotes: []string{}, Addresses: []string{}, Pending: m.pending[n]}
		b, err := os.ReadFile(c.File)
		if err != nil {
			return Status{}, err
		}
		if cf, err := parse(string(b)); err != nil {
			c.Why = err.Error()
		} else {
			c.Remotes, c.Full, c.Auth = cf.remotes, cf.full, cf.auth
		}
		if c.Auth {
			if a, err := os.ReadFile(m.auth(n)); err == nil {
				c.User, _, _ = strings.Cut(string(a), "\n")
			}
		}
		s := states[n]
		c.Connecting, c.Failed, c.Boot = s[0] == "activating", s[0] == "failed", s[1] == "enabled"
		if s[0] == "active" || s[0] == "activating" {
			connected, why, dev := m.session(ctx, n)
			c.Active, c.Connecting, c.Problem = connected, !connected, why
			if connected && dev != "" {
				c.Interface, c.Addresses = dev, m.addresses(ctx, dev)
			}
		}
		st.Clients = append(st.Clients, c)
	}
	return st, nil
}

// expire forgets changes whose timer has run: they were undone.
func (m *Manager) expire() {
	for name, p := range m.pending {
		if m.now().Unix() > p.Deadline+10 {
			delete(m.pending, name)
		}
	}
}

// guard starts a timer that runs undo after Window, unless keep stops it.
func (m *Manager) guard(ctx context.Context, name, action, undo string) error {
	if m.pending == nil {
		m.pending = map[string]*Pending{}
	}
	at := m.now()
	u := "byonas-ovpn-undo-" + strconv.FormatInt(at.UnixNano(), 36)
	secs := strconv.Itoa(int(m.Window / time.Second))
	out, err := m.run(ctx, "systemd-run", "--unit="+u, "--collect", "--on-active="+secs, "--timer-property=AccuracySec=1s",
		"--description=byonas: undo the change of OpenVPN connection "+name, "/bin/sh", "-c", undo)
	if err != nil {
		return fmt.Errorf("setting the undo timer: %v %s", err, strings.TrimSpace(string(out)))
	}
	m.pending[name] = &Pending{Action: action, Deadline: at.Add(m.Window).Unix(), unit: u}
	return nil
}

func (m *Manager) unguard(ctx context.Context, name string) error {
	p := m.pending[name]
	if p == nil {
		return nil
	}
	delete(m.pending, name)
	_, err := m.run(ctx, "systemctl", "stop", p.unit+".timer")
	return err
}

// ready checks that a connection exists and nothing of it waits.
func (m *Manager) ready(name string) (conf, error) {
	if !exists(m.OpenVPN) {
		return conf{}, rpc.Unavailable("OpenVPN is not installed: apt install openvpn")
	}
	if err := checkName(name); err != nil {
		return conf{}, err
	}
	if p := m.pending[name]; p != nil && m.now().Unix() <= p.Deadline {
		return conf{}, rpc.BadRequest("the last change of %s waits for this page to answer", name)
	}
	b, err := os.ReadFile(m.file(name))
	if errors.Is(err, os.ErrNotExist) {
		return conf{}, rpc.BadRequest("there is no connection %s in %s", name, m.Dir)
	}
	if err != nil {
		return conf{}, err
	}
	c, err := parse(string(b))
	if err != nil {
		c.why = err.Error()
	}
	return c, nil
}

func (m *Manager) state(ctx context.Context, name string) string {
	out, _ := m.run(ctx, "systemctl", "is-active", unit(name))
	return strings.TrimSpace(string(out))
}

// Turn starts or stops a connection, waiting for the page. Starting does
// not wait for the server: the page follows Connecting.
func (m *Manager) Turn(ctx context.Context, name string, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.ready(name)
	if err != nil {
		return err
	}
	st := m.state(ctx, name)
	if (st == "active" || st == "activating") == on {
		return nil
	}
	if on && c.why != "" {
		return rpc.BadRequest("byonas does not start %s: %s", name, c.why)
	}
	if on && c.auth && !exists(m.auth(name)) {
		return rpc.BadRequest("%s logs in with a username and password: fill them in first", name)
	}
	verb, undo, action := "start", "stop", "start"
	if !on {
		verb, undo, action = "stop", "start", "stop"
	}
	if err := m.guard(ctx, name, action, "systemctl "+undo+" --no-block "+unit(name)); err != nil {
		return err
	}
	m.run(ctx, "systemctl", "reset-failed", unit(name))
	if out, err := m.run(ctx, "systemctl", verb, "--no-block", unit(name)); err != nil {
		m.unguard(ctx, name)
		return &rpc.Error{Code: rpc.CodeFailed, Message: fmt.Sprintf("systemctl %s: %v %s", verb, err, strings.TrimSpace(string(out)))}
	}
	m.Log.Info("openvpn "+action, "name", name)
	return nil
}

// Keep stops the undo timer of a connection's change: the page answered.
func (m *Manager) Keep(ctx context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.pending[name]
	if p == nil {
		return nil
	}
	if m.now().Unix() > p.Deadline-3 {
		delete(m.pending, name)
		return &rpc.Error{Code: rpc.CodeFailed, Message: "byonas undid the change of " + name +
			": this page got no answer from the NAS for " + m.Window.String() + " after it, as if the connection cut it off"}
	}
	return m.unguard(ctx, name)
}

// Boot has a connection start at boot, or not.
func (m *Manager) Boot(ctx context.Context, name string, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.ready(name)
	if err != nil {
		return err
	}
	verb := "enable"
	if !on {
		verb = "disable"
	} else if c.why != "" {
		return rpc.BadRequest("byonas does not start %s: %s", name, c.why)
	}
	if out, err := m.run(ctx, "systemctl", verb, unit(name)); err != nil {
		return &rpc.Error{Code: rpc.CodeFailed, Message: fmt.Sprintf("systemctl %s: %v %s", verb, err, strings.TrimSpace(string(out)))}
	}
	return nil
}

// Delete removes a connection that is off, with its login and its start
// at boot.
func (m *Manager) Delete(ctx context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.ready(name); err != nil {
		return err
	}
	if st := m.state(ctx, name); st == "active" || st == "activating" {
		return rpc.BadRequest("turn %s off first", name)
	}
	m.run(ctx, "systemctl", "disable", unit(name))
	m.run(ctx, "systemctl", "reset-failed", unit(name))
	if err := os.Remove(m.auth(name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Remove(m.file(name)); err != nil {
		return err
	}
	m.Log.Info("openvpn connection removed", "name", name)
	return nil
}

// ImportArgs are the arguments of openvpn.import.
type ImportArgs struct {
	Name     string `json:"name"`
	Conf     string `json:"conf"`
	User     string `json:"user"`
	Password string `json:"password"`
}

// LoginArgs are the arguments of openvpn.login; an empty Password keeps
// the one there is.
type LoginArgs struct {
	Name     string `json:"name"`
	User     string `json:"user"`
	Password string `json:"password"`
}

// NameArgs name a connection.
type NameArgs struct {
	Name string `json:"name"`
}

// OnArgs turn something of a connection on or off.
type OnArgs struct {
	Name string `json:"name"`
	On   bool   `json:"on"`
}

// Logs is what openvpn.logs returns.
type Logs struct {
	Output string `json:"output"`
}

func checkLogin(user, password string) error {
	if user == "" || strings.ContainsAny(user, "\n\r") || strings.ContainsAny(password, "\n\r") {
		return rpc.BadRequest("a username is needed, and neither it nor the password may have a line break")
	}
	return nil
}

// Import makes a connection from the provider's file.
func (m *Manager) Import(ctx context.Context, a ImportArgs) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !exists(m.OpenVPN) {
		return rpc.Unavailable("OpenVPN is not installed: apt install openvpn")
	}
	if err := checkName(a.Name); err != nil {
		return err
	}
	if exists(m.file(a.Name)) {
		return rpc.BadRequest("there is a connection %s already: choose another name", a.Name)
	}
	if len(a.Conf) > 256<<10 {
		return rpc.BadRequest("the file is larger than 256 KB: that is not a connection file")
	}
	c, err := parse(a.Conf)
	if err != nil {
		return rpc.BadRequest("byonas does not import this file: %v", err)
	}
	text := a.Conf
	if c.auth {
		if err := checkLogin(a.User, a.Password); err != nil {
			return err
		}
		text = m.withAuth(a.Name, text)
	}
	if err := os.MkdirAll(m.Dir, 0o755); err != nil {
		return err
	}
	if c.auth {
		if err := writeFile(m.auth(a.Name), []byte(a.User+"\n"+a.Password+"\n")); err != nil {
			return err
		}
	}
	if err := writeFile(m.file(a.Name), []byte(text)); err != nil {
		return err
	}
	m.Log.Info("openvpn connection imported", "name", a.Name, "remotes", c.remotes)
	return nil
}

// Login changes the username and password of a connection; one that is
// on starts again with them.
func (m *Manager) Login(ctx context.Context, a LoginArgs) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.ready(a.Name)
	if err != nil {
		return err
	}
	if !c.auth {
		return rpc.BadRequest("%s does not log in with a username and password", a.Name)
	}
	if a.Password == "" {
		old, err := os.ReadFile(m.auth(a.Name))
		if err != nil {
			return rpc.BadRequest("there is no password yet: fill it in")
		}
		_, a.Password, _ = strings.Cut(strings.TrimRight(string(old), "\n"), "\n")
	}
	if err := checkLogin(a.User, a.Password); err != nil {
		return err
	}
	if err := writeFile(m.auth(a.Name), []byte(a.User+"\n"+a.Password+"\n")); err != nil {
		return err
	}
	if m.state(ctx, a.Name) == "active" {
		m.run(ctx, "systemctl", "restart", "--no-block", unit(a.Name))
	}
	return nil
}

// Logs returns the last lines OpenVPN logged for a connection.
func (m *Manager) Logs(ctx context.Context, name string) (Logs, error) {
	if err := checkName(name); err != nil {
		return Logs{}, err
	}
	out, err := m.run(ctx, "journalctl", "--unit="+unit(name), "--lines=80", "--output=short-iso", "--no-pager")
	if err != nil {
		return Logs{}, &rpc.Error{Code: rpc.CodeFailed, Message: err.Error()}
	}
	return Logs{Output: string(out)}, nil
}

// writeFile replaces file atomically, readable by root only: it holds a
// key or a password.
func writeFile(file string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(file), ".byonas-ovpn-*")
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

// HandleList is openvpn.list.
func (m *Manager) HandleList(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := decode[struct{}](raw); err != nil {
		return nil, err
	}
	return m.List(ctx)
}

// HandleImport is openvpn.import.
func (m *Manager) HandleImport(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[ImportArgs](raw)
	if err != nil {
		return nil, err
	}
	return done, m.Import(ctx, a)
}

// HandleLogin is openvpn.login.
func (m *Manager) HandleLogin(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[LoginArgs](raw)
	if err != nil {
		return nil, err
	}
	return done, m.Login(ctx, a)
}

// HandleTurn is openvpn.turn.
func (m *Manager) HandleTurn(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[OnArgs](raw)
	if err != nil {
		return nil, err
	}
	return done, m.Turn(ctx, a.Name, a.On)
}

// HandleKeep is openvpn.keep.
func (m *Manager) HandleKeep(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[NameArgs](raw)
	if err != nil {
		return nil, err
	}
	return done, m.Keep(ctx, a.Name)
}

// HandleBoot is openvpn.boot.
func (m *Manager) HandleBoot(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[OnArgs](raw)
	if err != nil {
		return nil, err
	}
	return done, m.Boot(ctx, a.Name, a.On)
}

// HandleDelete is openvpn.delete.
func (m *Manager) HandleDelete(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[NameArgs](raw)
	if err != nil {
		return nil, err
	}
	return done, m.Delete(ctx, a.Name)
}

// HandleLogs is openvpn.logs.
func (m *Manager) HandleLogs(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[NameArgs](raw)
	if err != nil {
		return nil, err
	}
	return m.Logs(ctx, a.Name)
}
