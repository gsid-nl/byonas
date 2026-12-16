// Package netconf changes how interfaces get their addresses, in the files
// of the network stack the machine already uses: systemd-networkd, netplan
// or ifupdown.
// Every change goes in with a rollback armed: unless it is confirmed within
// two minutes, from the browser that can still (or newly) reach the NAS,
// the old files come back.
package netconf

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/statedir"
)

// Family is how an interface gets its IPv4 or IPv6 addresses.
type Family struct {
	// Mode: dhcp, static or off; for IPv6 also auto (router
	// advertisements, with DHCPv6 when the router asks for it).
	Mode      string   `json:"mode"`
	Addresses []string `json:"addresses"` // with prefix length: 192.168.1.10/24
	Gateway   string   `json:"gateway,omitempty"`
}

// Config is how one interface is set up.
type Config struct {
	Interface string `json:"interface"`
	MAC       string `json:"mac,omitempty"`
	// Stack is what sets the interface up: networkd, netplan, ifupdown,
	// networkmanager, or "" when nothing does.
	Stack string `json:"stack"`
	File  string `json:"file,omitempty"`
	// Editable: byonas can change it, in File or in a file of its own
	// (NewFile); Why says why not.
	Editable bool   `json:"editable"`
	Why      string `json:"why,omitempty"`
	// Kept are the settings of its file byonas does not handle and keeps
	// as they are when it writes the file: "[DHCPv4] UseDNS=no".
	Kept    []string `json:"kept,omitempty"`
	NewFile string   `json:"new_file,omitempty"`
	// Writer is the stack byonas writes the change for: networkd or
	// ifupdown.
	Writer string `json:"writer,omitempty"`
	id     string // of its netplan entry
	netdev string // of a networkd bond: its .netdev file
	// Kind is bond for a bond, empty for an ethernet port; Bond is its
	// mode and ports. Master is the bond a port is part of.
	Kind   string   `json:"kind,omitempty"`
	Bond   *Bond    `json:"bond,omitempty"`
	Master string   `json:"master,omitempty"`
	IPv4   Family   `json:"ipv4"`
	IPv6   Family   `json:"ipv6"`
	DNS    []string `json:"dns"`
	MTU    int      `json:"mtu,omitempty"` // 0: the default
	// Connection is the name of NetworkManager's connection, for a port
	// it sets up.
	Connection string `json:"connection,omitempty"`
	uuid       string // of that connection
	// Also are the setups of other programs that set the same port up as
	// well, NetworkManager next to networkd: two DHCP clients, two
	// default routes.
	Also []Config `json:"also,omitempty"`
	// Routes are the port's default routes and what set each.
	Routes []Route `json:"routes"`
}

// Status is what netconf.list returns.
type Status struct {
	Configs []Config `json:"configs"`
	Pending *Pending `json:"pending,omitempty"`
}

// Manager reads and changes the network configuration.
type Manager struct {
	NetworkDir string // /etc/systemd/network
	// NetdevDirs are where networkd reads .netdev files, a file in an
	// earlier one hiding one of the same name in a later one; just
	// NetworkDir when nil.
	NetdevDirs []string
	StateDir   string // /var/lib/byonasd/network
	Interfaces string // /etc/network/interfaces, of ifupdown
	Ifup       string // /usr/sbin/ifup: there when ifupdown is installed
	// NetplanDirs: /lib, /etc and /run/netplan, each shadowing the one
	// before; byonas changes files in the second.
	NetplanDirs []string
	NMConfDir   string // /etc/NetworkManager/conf.d
	Log         *slog.Logger
	// Delay is how long after a change the network is reloaded, so that
	// the answer reaches the browser first; Window how long a change
	// waits for confirmation.
	Delay, Window time.Duration

	mu  sync.Mutex
	run func(ctx context.Context, name string, args ...string) ([]byte, error)
	now func() time.Time
}

// NewManager returns the Manager of this machine.
func NewManager(log *slog.Logger) *Manager {
	return &Manager{NetworkDir: "/etc/systemd/network",
		NetdevDirs: []string{"/etc/systemd/network", "/run/systemd/network", "/usr/local/lib/systemd/network", "/usr/lib/systemd/network"},
		StateDir:   filepath.Join(statedir.Dir, "network"), Interfaces: "/etc/network/interfaces", Ifup: "/usr/sbin/ifup",
		NetplanDirs: []string{"/lib/netplan", "/etc/netplan", "/run/netplan"}, NMConfDir: "/etc/NetworkManager/conf.d", Log: log,
		Delay: 2 * time.Second, Window: 2 * time.Minute, run: run, now: time.Now}
}

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if err != nil && errOut.Len() > 0 {
		err = fmt.Errorf("%s: %s", name, strings.TrimSpace(errOut.String()))
	}
	return out.Bytes(), err
}

// link is what networkctl says about an interface.
type link struct {
	Name        string    `json:"Name"`
	Type        string    `json:"Type"`
	Kind        string    `json:"Kind"`
	NetworkFile string    `json:"NetworkFile"`
	Setup       string    `json:"AdministrativeState"`
	RawMAC      []int     `json:"HardwareAddress"`
	Routes      []nwRoute `json:"Routes"`
	noNetworkd  bool      // networkd does not run
	nm          string    // its state in NetworkManager, "" without it
}

func (l link) mac() string {
	if len(l.RawMAC) != 6 {
		return ""
	}
	p := make([]string, 6)
	for i, b := range l.RawMAC {
		p[i] = fmt.Sprintf("%02x", b)
	}
	return strings.Join(p, ":")
}

// links asks networkctl for the physical interfaces and which .network
// file, if any, sets each up.
func (m *Manager) links(ctx context.Context) ([]link, error) {
	var doc struct {
		Interfaces []link `json:"Interfaces"`
	}
	out, err := m.run(ctx, "networkctl", "status", "--json=short", "--no-pager")
	if err != nil {
		// networkd does not run: ip names the interfaces, none has a
		// .network file that counts.
		if out, err = m.run(ctx, "ip", "-j", "link", "show"); err != nil {
			return nil, fmt.Errorf("ip link: %v", err)
		}
		var ip []struct {
			Name     string `json:"ifname"`
			LinkType string `json:"link_type"`
			Address  string `json:"address"`
			Info     *struct {
				Kind string `json:"info_kind"`
			} `json:"linkinfo"`
		}
		if err := json.Unmarshal(out, &ip); err != nil {
			return nil, fmt.Errorf("ip link: %v", err)
		}
		for _, l := range ip {
			k := ""
			if l.Info != nil {
				k = l.Info.Kind
			}
			var mac []int
			for p := range strings.SplitSeq(l.Address, ":") {
				var b int
				fmt.Sscanf(p, "%x", &b)
				mac = append(mac, b)
			}
			doc.Interfaces = append(doc.Interfaces, link{Name: l.Name, Type: l.LinkType, Kind: k, Setup: "unmanaged", RawMAC: mac, noNetworkd: true})
		}
	} else if err := json.Unmarshal(out, &doc); err != nil {
		return nil, fmt.Errorf("networkctl: %v", err)
	}
	var list []link
	for _, l := range doc.Interfaces {
		// Ethernet ports and bonds only: no loopback, bridges, veths or
		// tunnels.
		bond := l.Kind == "bond" && (l.Type == "ether" || l.Type == "bond")
		if !bond && (l.Type != "ether" || l.Kind != "") || dockerName.MatchString(l.Name) {
			continue
		}
		list = append(list, l)
	}
	return list, nil
}

var dockerName = regexp.MustCompile(`^(veth|docker|br-)`)

// config reads how one link is set up, whether a second program sets it
// up too, and what set its default routes.
func (m *Manager) config(l link) Config {
	c := m.configBase(l)
	if nmSets(l.nm) && c.Stack != "networkmanager" && c.Stack != "" {
		c.Also = []Config{m.nmConfig(l.Name, c.MAC)}
		c.Editable, c.Why = false, "NetworkManager sets it up too: leave it to one of the two first"
	}
	c.Routes = m.routes(l, c)
	return c
}

// configBase reads how one link is set up: by ifupdown, NetworkManager or
// networkd, in that order, as networkd leaves alone what the others do.
func (m *Manager) configBase(l link) Config {
	c := Config{Interface: l.Name, MAC: l.mac(), IPv4: Family{Mode: "off", Addresses: []string{}}, IPv6: Family{Mode: "off", Addresses: []string{}}, DNS: []string{}}
	file := l.NetworkFile
	if files, ok := m.ifupdownFiles(l.Name); ok {
		return ifupdownConfig(l.Name, c.MAC, files)
	}
	if nmSets(l.nm) && !networkdSets(l) {
		return m.nmConfig(l.Name, c.MAC)
	}
	switch {
	case l.Kind == "bond":
		return m.networkdBond(l, c)
	case l.noNetworkd && m.ifupdownInstalled():
		c.Why = "nothing sets this interface up"
		c.Editable, c.NewFile, c.Writer = true, m.Interfaces, "ifupdown"
		return c
	case l.noNetworkd:
		c.Why = "nothing sets this interface up, and neither systemd-networkd nor ifupdown is there to do it"
		return c
	case strings.HasPrefix(file, "/run/systemd/network/10-netplan-") && strings.HasSuffix(file, ".network"):
		// netplan generate names the file after the entry.
		id := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(file), "10-netplan-"), ".network")
		return m.netplanConfig(l.Name, c.MAC, id)
	case strings.HasPrefix(file, "/run/systemd/network/") && strings.Contains(filepath.Base(file), "netplan"):
		c.Stack, c.File, c.Why = "netplan", file, "netplan writes this interface's networkd file under a name byonas does not know"
		return c
	case file == "" || l.Setup == "unmanaged":
		own := filepath.Join(m.NetworkDir, "10-byonas-"+l.Name+".network")
		if _, err := os.Stat(own); err == nil {
			// Written by byonas, not loaded (yet).
			file = own
			break
		}
		c.Why = "nothing sets this interface up"
		c.Editable, c.NewFile, c.Writer = true, own, "networkd"
		return c
	case !strings.HasPrefix(file, m.NetworkDir+"/"):
		// A default of systemd or a package: a file of byonas's own, in
		// /etc, goes before it.
		c.Stack, c.File = "networkd", file
		c.Editable, c.NewFile, c.Writer = true, filepath.Join(m.NetworkDir, "10-byonas-"+l.Name+".network"), "networkd"
		return c
	}
	c.Stack, c.File = "networkd", file
	b, err := os.ReadFile(file)
	if err != nil {
		c.Why = err.Error()
		return c
	}
	got, why := fromNetworkd(string(b), l.Name, c.MAC)
	got.Interface, got.MAC, got.Stack, got.File = c.Interface, c.MAC, c.Stack, c.File
	got.Editable, got.Why = why == "", why
	if got.Editable {
		got.Writer = "networkd"
	}
	return got
}

// List returns how each ethernet port is set up, and the change waiting
// for confirmation, if any.
func (m *Manager) List(ctx context.Context) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	links, err := m.links(ctx)
	if err != nil {
		return Status{}, err
	}
	st := Status{Configs: m.configs(links)}
	st.Pending = m.pending()
	return st, nil
}

// configs reads the setup of each link, and ties bonds and their ports
// together: a bond lists its ports, and a port names its bond and is
// changed through it.
func (m *Manager) configs(links []link) []Config {
	list := make([]Config, 0, len(links))
	nm := m.nmStates()
	for _, l := range links {
		l.nm = nm[l.Name]
		list = append(list, m.config(l))
	}
	// netplan names a bond's ports by their entries, which need not be
	// the names of the interfaces.
	byID := map[string]string{}
	for _, c := range list {
		if c.id != "" {
			byID[c.id] = c.Interface
		}
	}
	for i := range list {
		b := &list[i]
		if b.Kind != "bond" {
			continue
		}
		if b.Bond == nil {
			b.Bond = &Bond{}
		}
		if b.Stack == "netplan" {
			for k, id := range b.Bond.Ports {
				if n, ok := byID[id]; ok {
					b.Bond.Ports[k] = n
				}
			}
		}
		if b.Editable && !slices.Contains(bondModes, b.Bond.Mode) {
			b.Editable, b.Writer = false, ""
			b.Why = "it is in mode " + b.Bond.Mode + ", which byonas does not write"
		}
		for _, p := range list {
			if p.Master == b.Interface && !slices.Contains(b.Bond.Ports, p.Interface) {
				b.Bond.Ports = append(b.Bond.Ports, p.Interface)
			}
		}
		if b.Bond.Ports == nil {
			b.Bond.Ports = []string{}
		}
		for j := range list {
			if slices.Contains(b.Bond.Ports, list[j].Interface) {
				list[j].Master = b.Interface
			}
		}
	}
	for i := range list {
		if list[i].Master != "" {
			list[i].Editable, list[i].NewFile = false, ""
			list[i].Why = "it is a port of " + list[i].Master + ": change the bond"
		}
	}
	return list
}

var ifName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,15}$`)

// check refuses a Config that byonas will not write.
func check(c Config) error {
	if !ifName.MatchString(c.Interface) {
		return rpc.BadRequest("%q is not an interface name", c.Interface)
	}
	fams := []struct {
		f     Family
		name  string
		modes []string
		is4   bool
	}{{c.IPv4, "IPv4", []string{"dhcp", "static", "off"}, true}, {c.IPv6, "IPv6", []string{"auto", "static", "off"}, false}}
	for _, x := range fams {
		if !slices.Contains(x.modes, x.f.Mode) {
			return rpc.BadRequest("%s is %s", x.name, strings.Join(x.modes, ", "))
		}
		if x.f.Mode != "static" {
			if len(x.f.Addresses) > 0 || x.f.Gateway != "" {
				return rpc.BadRequest("fixed %s addresses and a gateway go with static", x.name)
			}
			continue
		}
		if len(x.f.Addresses) == 0 || len(x.f.Addresses) > 8 {
			return rpc.BadRequest("give 1 to 8 %s addresses", x.name)
		}
		var nets []netip.Prefix
		for _, a := range x.f.Addresses {
			p, err := netip.ParsePrefix(a)
			if err != nil || p.Addr().Is4() != x.is4 || p.Addr().Is4In6() {
				return rpc.BadRequest("%q is not an %s address with a prefix length, such as %s", a, x.name, map[bool]string{true: "192.168.1.10/24", false: "2001:db8::10/64"}[x.is4])
			}
			if p.Bits() == p.Addr().BitLen() && x.is4 {
				return rpc.BadRequest("%s/%d leaves no network: give the prefix length of the network, such as /24", p.Addr(), p.Bits())
			}
			nets = append(nets, p)
		}
		if x.f.Gateway != "" {
			g, err := netip.ParseAddr(x.f.Gateway)
			if err != nil || g.Is4() != x.is4 {
				return rpc.BadRequest("%q is not an %s gateway address", x.f.Gateway, x.name)
			}
			if !g.IsLinkLocalUnicast() && !slices.ContainsFunc(nets, func(p netip.Prefix) bool { return p.Masked().Contains(g) }) {
				return rpc.BadRequest("the gateway %s is not in the network of any of the addresses", g)
			}
		}
	}
	if c.IPv4.Mode == "off" && c.IPv6.Mode == "off" {
		return rpc.BadRequest("with IPv4 and IPv6 both off the interface has no address at all")
	}
	if len(c.DNS) > 6 {
		return rpc.BadRequest("name at most 6 DNS servers")
	}
	for _, d := range c.DNS {
		if _, err := netip.ParseAddr(d); err != nil {
			return rpc.BadRequest("%q is not the address of a DNS server", d)
		}
	}
	if c.MTU != 0 && (c.MTU < 1280 || c.MTU > 9216) {
		return rpc.BadRequest("the MTU is between 1280 and 9216, or empty for the default")
	}
	return nil
}

// SetArgs are the arguments of netconf.set.
type SetArgs struct {
	Interface string   `json:"interface"`
	IPv4      Family   `json:"ipv4"`
	IPv6      Family   `json:"ipv6"`
	DNS       []string `json:"dns"`
	MTU       int      `json:"mtu"`
}

// SetResult is what netconf.set returns: the token that confirms the
// change, and until when it can.
type SetResult struct {
	Token    string `json:"token"`
	Deadline int64  `json:"deadline"` // unix seconds
}

// TokenArgs are the arguments of netconf.confirm.
type TokenArgs struct {
	Token string `json:"token"`
}

func decode[T any](raw json.RawMessage) (T, error) {
	var v T
	err := rpc.DecodeArgs(raw, &v)
	return v, err
}

// HandleList is netconf.list.
func (m *Manager) HandleList(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := decode[struct{}](raw); err != nil {
		return nil, err
	}
	return m.List(ctx)
}

// HandleSet is netconf.set: it writes the interface's new setup, and has
// networkd load it a moment later, with the rollback armed.
func (m *Manager) HandleSet(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[SetArgs](raw)
	if err != nil {
		return nil, err
	}
	c := Config{Interface: a.Interface, IPv4: a.IPv4, IPv6: a.IPv6, DNS: a.DNS, MTU: a.MTU}
	for _, f := range []*Family{&c.IPv4, &c.IPv6} {
		if f.Addresses == nil {
			f.Addresses = []string{}
		}
	}
	if c.DNS == nil {
		c.DNS = []string{}
	}
	if err := check(c); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.pending(); p != nil {
		return nil, rpc.BadRequest("the change of %s still waits for confirmation", p.Interface)
	}
	links, err := m.links(ctx)
	if err != nil {
		return nil, err
	}
	all := m.configs(links)
	i := slices.IndexFunc(all, func(x Config) bool { return x.Interface == c.Interface })
	if i < 0 {
		return nil, rpc.BadRequest("there is no ethernet port or bond %s", c.Interface)
	}
	cur := all[i]
	if cur.Kind == "bond" {
		return nil, rpc.BadRequest("%s is a bond: change it with netconf.bond", c.Interface)
	}
	if !cur.Editable {
		return nil, rpc.BadRequest("byonas leaves %s alone: %s", c.Interface, cur.Why)
	}
	var p plan
	switch cur.Writer {
	case "ifupdown":
		p, err = m.ifupdownPlan(cur, c)
	case "netplan":
		p, err = m.netplanPlan(ctx, cur, c, cur.id)
	default:
		p, err = m.networkdPlan(cur, c)
	}
	if err != nil {
		return nil, err
	}
	res, err := m.change(ctx, p)
	if err != nil {
		return nil, err
	}
	m.Log.Info("network change waits for confirmation", "interface", c.Interface, "file", p.files[0].path, "ipv4", c.IPv4.Mode, "ipv6", c.IPv6.Mode)
	return res, nil
}

// networkdPlan writes c in the interface's .network file, or in one of
// byonas's own.
func (m *Manager) networkdPlan(cur, c Config) (plan, error) {
	file, match, header, kept := cur.NewFile, []keyValue(nil), []string(nil), []unitSection(nil)
	if file == "" {
		file = cur.File
		b, err := os.ReadFile(file)
		if err != nil {
			return plan{}, err
		}
		match, header, kept = matchOf(string(b)), parseUnit(string(b)).header, keptOf(string(b))
	} else {
		header = []string{"# Written by byonas for " + c.Interface + "."}
	}
	text := toNetworkd(c, match, header, kept)
	var cleanup []string
	if _, err := os.Stat(file); cur.Stack == "" && err != nil {
		// Nothing set the interface up before: its addresses go too.
		cleanup = []string{"ip address flush dev " + c.Interface + " scope global"}
	}
	return oneFile(c.Interface, file, []byte(text), 0,
		"networkctl reload && networkctl reconfigure "+c.Interface,
		append([]string{"networkctl reload", "networkctl reconfigure " + c.Interface}, cleanup...)), nil
}

// ifupdownPlan writes c as the interface's stanzas. ifdown takes the
// interface down by the file as it was, ifup brings it up by the new one;
// the rollback does the same the other way round.
func (m *Manager) ifupdownPlan(cur, c Config) (plan, error) {
	if err := checkIfupdown(c); err != nil {
		return plan{}, rpc.BadRequest("%s", err)
	}
	if len(c.DNS) > 0 && !slices.Equal(c.DNS, cur.DNS) && !m.dnsHook() {
		return plan{}, rpc.BadRequest("ifupdown hands DNS servers on only through resolvconf or systemd-resolved, and neither is installed: install resolvconf, or leave the DNS servers as they are")
	}
	f, err := m.ifupdownTarget(c.Interface)
	if err != nil {
		return plan{}, err
	}
	// --force and the flush: also when an earlier ifup failed halfway, and
	// ifupdown's state does not know the interface is up.
	i := c.Interface
	return oneFile(i, f.path, []byte(toIfupdown(f, c, "allow-hotplug", nil)), 0,
		"ifdown --force -i {old} "+i+" 2>/dev/null; ip address flush dev "+i+" scope global; ifup "+i,
		[]string{"ifdown --force -i {new} " + i + " 2>/dev/null", "ip address flush dev " + i + " scope global", "ifup " + i + " 2>/dev/null"}), nil
}

// HandleConfirm is netconf.confirm: the change stays.
func (m *Manager) HandleConfirm(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[TokenArgs](raw)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.confirm(ctx, a.Token); err != nil {
		return nil, err
	}
	m.Log.Info("network change confirmed")
	return struct{}{}, nil
}

// HandleUndo is netconf.undo: the old setup comes back now.
func (m *Manager) HandleUndo(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := decode[struct{}](raw); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pending() == nil {
		return nil, rpc.BadRequest("no network change waits for confirmation")
	}
	if err := m.undo(ctx); err != nil {
		return nil, err
	}
	m.Log.Info("network change undone")
	return struct{}{}, nil
}

var errNoPending = errors.New("no network change waits for confirmation")
