package wireguard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gsid-nl/byonas/internal/network"
	"github.com/gsid-nl/byonas/internal/rpc"
)

// serverName is the interface phones and laptops come in on, with its file
// in /etc/wireguard. The tunnels of Manager leave that name alone.
const serverName = "byonas-vpn"

// chain holds the server's rules in iptables' filter and nat tables.
const chain = "BYONAS-VPN"

// DefaultPort is WireGuard's usual port.
const DefaultPort = 51820

// Server is the NAS as the end that phones and laptops connect to from
// outside. File is where it is set up; the wg-quick file is made from it.
//
// A device's private key is made here, shown once and not kept: a device
// that lost it gets a new one. A machine with byonas-agent makes its own
// key and sends only the public one, see agent.go.
type Server struct {
	M        *Manager
	File     string // /etc/byonas/vpn-server.json
	Iptables string // its path: installed when it exists

	read  func(ctx context.Context) (network.Status, error)
	pick  func() netip.Prefix // a network for the VPN
	taken func(port int) bool // is a UDP port in use?
	look  func(ctx context.Context, host string) ([]netip.Addr, error)
}

// NewServer returns the Server of this machine, next to its tunnels.
func NewServer(m *Manager) *Server {
	return &Server{M: m, File: "/etc/byonas/vpn-server.json", Iptables: "/usr/sbin/iptables",
		read: network.NewReader().Read, pick: pickNetwork, taken: portTaken,
		look: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}}
}

// inside looks the public name up from here, and returns an address inside
// the house when it points to one: a name of the DNS server at home, which
// may not exist outside.
func (s *Server) inside(ctx context.Context, name string) string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	addrs, _ := s.look(ctx, name)
	for _, a := range addrs {
		if a = a.Unmap(); a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() {
			return a.String()
		}
	}
	return ""
}

func portTaken(port int) bool {
	c, err := net.ListenPacket("udp", ":"+strconv.Itoa(port))
	if err != nil {
		return true
	}
	c.Close()
	return false
}

// serverConf is File.
type serverConf struct {
	Endpoint   string   `json:"endpoint"` // the public name or address
	Port       int      `json:"port"`
	Network    string   `json:"network"` // of the VPN, such as 10.91.7.0/24; the NAS is .1
	Reach      string   `json:"reach"`   // nas or lan
	LAN        []string `json:"lan"`     // what devices reach with lan
	DNS        []string `json:"dns"`
	PrivateKey string   `json:"private_key"`
	Devices    []device `json:"devices"`
}

type device struct {
	Name         string `json:"name"`
	Address      string `json:"address"`
	PublicKey    string `json:"public_key"`
	PresharedKey string `json:"preshared_key"`
	Added        int64  `json:"added"`
	// Agent is the machine on the Backups page whose agent keeps this
	// device; PublicKey is "" until that agent sent it.
	Agent string `json:"agent,omitempty"`
}

// ServerStatus is what vpnserver.status returns: no keys.
type ServerStatus struct {
	Installed bool `json:"installed"`
	// SetUp: there is a File; before that the rest is a proposal.
	SetUp    bool     `json:"set_up"`
	Active   bool     `json:"active"`
	Failed   bool     `json:"failed,omitempty"`
	Endpoint string   `json:"endpoint"`
	Port     int      `json:"port"`
	Address  string   `json:"address,omitempty"` // the NAS in the VPN
	Reach    string   `json:"reach"`
	LAN      []string `json:"lan"`
	DNS      []string `json:"dns"`
	// Inside: what Endpoint points to when asked at home, when that is an
	// address inside the house. Looked up until a device has connected.
	Inside string `json:"inside,omitempty"`
	// Local is the NAS's address at home: where the router sends Port.
	Local   string         `json:"local,omitempty"`
	Devices []ServerDevice `json:"devices"`
}

// ServerDevice is a phone or laptop.
type ServerDevice struct {
	Name      string `json:"name"`
	Address   string `json:"address"`
	Added     int64  `json:"added"`
	Handshake int64  `json:"handshake,omitempty"`
	RX        int64  `json:"rx"`
	TX        int64  `json:"tx"`
	// Agent is the machine whose agent keeps this device; Waiting: that
	// agent did not send its key yet.
	Agent   string `json:"agent,omitempty"`
	Waiting bool   `json:"waiting,omitempty"`
}

// ServerArgs are the arguments of vpnserver.set.
type ServerArgs struct {
	Endpoint string   `json:"endpoint"`
	Port     int      `json:"port"`
	Reach    string   `json:"reach"`
	LAN      []string `json:"lan"`
	DNS      []string `json:"dns"`
}

// DeviceArgs are the arguments of vpnserver.device. Renew gives a device
// that is there new keys; its old ones stop working.
type DeviceArgs struct {
	Name  string `json:"name"`
	Renew bool   `json:"renew"`
}

// DeviceFile is a device's WireGuard file, with its private key: this is
// the only time it is shown.
type DeviceFile struct {
	Name string `json:"name"`
	Conf string `json:"conf"`
}

func (s *Server) installed() bool { return s.M.installed() && exists(s.Iptables) }

// load reads File; nil when the server was never set up.
func (s *Server) load() (*serverConf, error) {
	b, err := os.ReadFile(s.File)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c serverConf
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", s.File, err)
	}
	return &c, nil
}

func (s *Server) save(c *serverConf) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.File), 0o755); err != nil {
		return err
	}
	if err := writeFile(s.File, append(b, '\n')); err != nil {
		return err
	}
	if err := os.MkdirAll(s.M.Dir, 0o700); err != nil {
		return err
	}
	return writeFile(s.M.file(serverName), []byte(c.format()))
}

// nas is the NAS's address in the VPN: the first.
func (c *serverConf) nas() netip.Addr {
	p, err := netip.ParsePrefix(c.Network)
	if err != nil {
		return netip.Addr{}
	}
	return p.Masked().Addr().Next()
}

// format writes the wg-quick file. Its commands run as root: everything in
// them is fixed, or a network that check parsed.
//
// The rules are in a chain of their own, so taking them away does not depend
// on what was in the file when they were made. Docker drops what it does not
// know in FORWARD, hence the accepts; and what a device may not reach is
// dropped here, whatever it puts in its own file. Ports that Docker publishes
// on the NAS (DNAT) go on to Docker's own rules.
func (c *serverConf) format() string {
	var b strings.Builder
	p := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	p("# Written by byonas from its VPN page, which rewrites this file: change it there.")
	p("[Interface]")
	p("PrivateKey = %s", c.PrivateKey)
	p("Address = %s/%s", c.nas(), c.Network[strings.IndexByte(c.Network, '/')+1:])
	p("ListenPort = %d", c.Port)
	// wg-quick would take it from the home network, where it may be larger
	// than what goes over the internet (jumbo frames).
	p("MTU = 1420")
	if c.Reach == "lan" {
		p("PostUp = sysctl -q -w net.ipv4.ip_forward=1")
	}
	p("PostUp = iptables -N %[1]s 2>/dev/null || iptables -F %[1]s", chain)
	p("PostUp = iptables -A %s -o %%i -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT", chain)
	if c.Reach == "lan" {
		for _, n := range c.LAN {
			p("PostUp = iptables -A %s -i %%i -d %s -j ACCEPT", chain, n)
		}
	}
	p("PostUp = iptables -A %s -i %%i -m conntrack ! --ctstate DNAT -j DROP", chain)
	p("PostUp = iptables -C FORWARD -j %[1]s 2>/dev/null || iptables -I FORWARD -j %[1]s", chain)
	if c.Reach == "lan" {
		// To the rest of the house the NAS is the one asking, so nothing
		// there needs to know the way to the VPN.
		p("PostUp = iptables -t nat -N %[1]s 2>/dev/null || iptables -t nat -F %[1]s", chain)
		for _, n := range c.LAN {
			p("PostUp = iptables -t nat -A %s -s %s -d %s -j MASQUERADE", chain, c.Network, n)
		}
		p("PostUp = iptables -t nat -C POSTROUTING -j %[1]s 2>/dev/null || iptables -t nat -A POSTROUTING -j %[1]s", chain)
	}
	for _, t := range [][2]string{{"filter", "FORWARD"}, {"nat", "POSTROUTING"}} {
		p("PostDown = iptables -t %s -D %s -j %s 2>/dev/null || true", t[0], t[1], chain)
		p("PostDown = iptables -t %s -F %s 2>/dev/null || true", t[0], chain)
		p("PostDown = iptables -t %s -X %s 2>/dev/null || true", t[0], chain)
	}
	for _, d := range c.Devices {
		if d.PublicKey == "" {
			continue
		}
		p("\n# %s\n[Peer]", d.Name)
		p("PublicKey = %s", d.PublicKey)
		p("PresharedKey = %s", d.PresharedKey)
		p("AllowedIPs = %s/32", d.Address)
	}
	return b.String()
}

// deviceFile is what goes on the phone or laptop. Only traffic for the NAS,
// and with lan the home network, goes through the tunnel. local is the
// NAS's address at home, so that what is known there works outside too.
func (c *serverConf) deviceFile(d device, private, local string) (string, error) {
	pub, err := publicKey(c.PrivateKey)
	if err != nil {
		return "", fmt.Errorf("the server's private key %v", err)
	}
	return conf{PrivateKey: private, Address: []string{d.Address + "/32"}, DNS: c.DNS,
		Peers: []peerConf{{PublicKey: pub, PresharedKey: d.PresharedKey, AllowedIPs: c.routes(local),
			Endpoint: net.JoinHostPort(c.Endpoint, strconv.Itoa(c.Port))}}}.lines(), nil
}

// routes are the networks a device sends through the tunnel.
func (c *serverConf) routes(local string) []string {
	r := []string{c.nas().String() + "/32"}
	if c.Reach == "lan" {
		return append(r, c.LAN...)
	}
	if local != "" {
		r = append(r, local+"/32")
	}
	return r
}

// check refuses what would not work, and puts the networks in their usual
// form. local is the NAS's address at home.
func (c *serverConf) check(local string) error {
	if _, _, err := net.SplitHostPort(c.Endpoint); err == nil {
		return rpc.BadRequest("give the public name or address without a port: the port has its own field")
	}
	if addr, err := netip.ParseAddr(c.Endpoint); err != nil || addr.Zone() != "" {
		if len(c.Endpoint) > 253 || !domain.MatchString(c.Endpoint) {
			return rpc.BadRequest("%q is not a name or address, such as home.example.com", c.Endpoint)
		}
	}
	if c.Port < 1 || c.Port > 65535 {
		return rpc.BadRequest("the port is 1 to 65535; WireGuard's usual one is %d", DefaultPort)
	}
	vpn, err := netip.ParsePrefix(c.Network)
	if err != nil || !vpn.Addr().Is4() || vpn.Bits() != 24 {
		return fmt.Errorf("%s: the VPN's network %q is not an IPv4 /24", serverName, c.Network)
	}
	switch c.Reach {
	case "nas":
		c.LAN = nil
	case "lan":
		if len(c.LAN) == 0 || len(c.LAN) > 16 {
			return rpc.BadRequest("name 1 to 16 networks at home that devices may reach")
		}
		for i, n := range c.LAN {
			p, err := netip.ParsePrefix(n)
			if err != nil || !p.Addr().Is4() || p.Bits() < 8 {
				return rpc.BadRequest("%q is not a network at home, such as 192.168.1.0/24", n)
			}
			if p.Overlaps(vpn) {
				return rpc.BadRequest("%s overlaps the VPN's own network, %s", n, c.Network)
			}
			c.LAN[i] = p.Masked().String()
		}
	default:
		return rpc.BadRequest("devices reach nas or lan")
	}
	if len(c.DNS) > 4 {
		return rpc.BadRequest("name at most 4 DNS servers")
	}
	for _, d := range c.DNS {
		a, err := netip.ParseAddr(d)
		if err != nil || a.Zone() != "" {
			return rpc.BadRequest("%q is not the address of a DNS server", d)
		}
		if a.IsPrivate() && !slices.ContainsFunc(c.routes(local), func(n string) bool {
			p, err := netip.ParsePrefix(n)
			return err == nil && p.Contains(a)
		}) {
			return rpc.BadRequest("devices cannot reach DNS server %s: it is not the NAS, nor in a network they may reach", d)
		}
	}
	return nil
}

// home finds the NAS's address and network at home: those of the interface
// with the default route.
func home(st network.Status) (netip.Prefix, bool) {
	for _, g := range st.Gateways {
		if g.Family != "inet" {
			continue
		}
		for _, i := range st.Interfaces {
			if i.Name != g.Interface {
				continue
			}
			for _, a := range i.Addresses {
				if addr, err := netip.ParseAddr(a.Address); err == nil && addr.Is4() && a.Scope == "global" {
					return netip.PrefixFrom(addr, a.Prefix), true
				}
			}
		}
	}
	return netip.Prefix{}, false
}

// pickNetwork picks a /24 in 10.64.0.0 to 10.191.255.0. Random, as many a
// café and hotel has 10.0.0.0/24 or 10.8.0.0/24 itself.
func pickNetwork() netip.Prefix {
	return netip.PrefixFrom(netip.AddrFrom4([4]byte{10, byte(64 + rand.IntN(128)), byte(rand.IntN(256)), 0}), 24)
}

func (s *Server) newNetwork(st network.Status) (string, error) {
	var used []netip.Prefix
	for _, i := range st.Interfaces {
		for _, a := range i.Addresses {
			if addr, err := netip.ParseAddr(a.Address); err == nil {
				used = append(used, netip.PrefixFrom(addr, a.Prefix))
			}
		}
	}
	for range 100 {
		if p := s.pick(); !slices.ContainsFunc(used, p.Overlaps) {
			return p.String(), nil
		}
	}
	return "", errors.New("found no free network for the VPN")
}

// Status returns the server and its devices.
func (s *Server) Status(ctx context.Context) (ServerStatus, error) {
	s.M.mu.Lock()
	defer s.M.mu.Unlock()
	out := ServerStatus{Installed: s.installed(), Port: DefaultPort, Reach: "lan", LAN: []string{}, DNS: []string{}, Devices: []ServerDevice{}}
	if st, err := s.read(ctx); err == nil {
		if p, ok := home(st); ok {
			out.Local = p.Addr().String()
			out.LAN = []string{p.Masked().String()}
		}
	} else {
		s.M.Log.Warn("reading the network", "err", err)
	}
	c, err := s.load()
	if err != nil || c == nil {
		return out, err
	}
	out.SetUp, out.Endpoint, out.Port, out.Address, out.Reach = true, c.Endpoint, c.Port, c.nas().String(), c.Reach
	if len(c.LAN) > 0 {
		out.LAN = c.LAN
	}
	out.DNS = append(out.DNS, c.DNS...)
	var k *live
	if out.Installed {
		out.Failed = s.M.units(ctx, []string{serverName})[serverName][0] == "failed"
		k = s.M.dump(ctx)[serverName]
		out.Active = k != nil
	}
	for _, d := range c.Devices {
		v := ServerDevice{Name: d.Name, Address: d.Address, Added: d.Added, Agent: d.Agent, Waiting: d.PublicKey == ""}
		if k != nil && d.PublicKey != "" {
			n := k.peers[d.PublicKey]
			v.Handshake, v.RX, v.TX = n[0], n[1], n[2]
		}
		out.Devices = append(out.Devices, v)
	}
	if !slices.ContainsFunc(out.Devices, func(d ServerDevice) bool { return d.Handshake > 0 }) {
		out.Inside = s.inside(ctx, c.Endpoint)
	}
	return out, nil
}

// Set sets the server up and turns it on, or changes it. Devices that are
// there keep their keys; a new name, port or reach is not in their files.
func (s *Server) Set(ctx context.Context, a ServerArgs) error {
	s.M.mu.Lock()
	defer s.M.mu.Unlock()
	if !s.installed() {
		return rpc.Unavailable("the VPN needs wireguard-tools and iptables: install them first")
	}
	st, err := s.read(ctx)
	if err != nil {
		return err
	}
	was, err := s.load()
	if err != nil {
		return err
	}
	var c serverConf
	if was != nil {
		c = *was
	} else {
		c.PrivateKey = newKey()
		if c.Network, err = s.newNetwork(st); err != nil {
			return err
		}
	}
	c.Endpoint, c.Port, c.Reach, c.LAN, c.DNS = strings.TrimSpace(a.Endpoint), a.Port, a.Reach, slices.Clone(a.LAN), a.DNS
	if err := c.check(localAddr(st)); err != nil {
		return err
	}
	active := was != nil && s.M.isActive(ctx, serverName)
	if !(active && was.Port == c.Port) && s.taken(c.Port) {
		return rpc.BadRequest("another program on this NAS uses UDP port %d: choose another", c.Port)
	}
	if was == nil {
		if err := s.M.free(serverName); err != nil {
			return err
		}
		if err := s.save(&c); err != nil {
			return err
		}
		s.M.Log.Info("VPN server set up", "port", c.Port, "reach", c.Reach)
		return s.turn(ctx, true)
	}
	if !active {
		return s.save(&c)
	}
	if err := s.save(&c); err != nil {
		return err
	}
	if err := s.M.systemctl(ctx, "restart", serverName); err != nil {
		// Back to what worked.
		if e := s.save(was); e != nil {
			s.M.Log.Error("putting the VPN server's settings back", "err", e)
		}
		s.M.systemctl(ctx, "restart", serverName)
		return err
	}
	s.M.Log.Info("VPN server changed", "port", c.Port, "reach", c.Reach)
	return nil
}

func localAddr(st network.Status) string {
	if p, ok := home(st); ok {
		return p.Addr().String()
	}
	return ""
}

// Turn turns the server on or off, now and at boot.
func (s *Server) Turn(ctx context.Context, on bool) error {
	s.M.mu.Lock()
	defer s.M.mu.Unlock()
	if _, err := s.ready(); err != nil {
		return err
	}
	return s.turn(ctx, on)
}

func (s *Server) turn(ctx context.Context, on bool) error {
	boot, now := "enable", "start"
	if !on {
		boot, now = "disable", "stop"
	}
	if out, err := s.M.run(ctx, "systemctl", boot, unit(serverName)); err != nil {
		return &rpc.Error{Code: rpc.CodeFailed, Message: fmt.Sprintf("systemctl %s: %v %s", boot, err, strings.TrimSpace(string(out)))}
	}
	if err := s.M.systemctl(ctx, now, serverName); err != nil {
		return err
	}
	s.M.Log.Info("VPN server "+now, "unit", unit(serverName))
	return nil
}

func (s *Server) ready() (*serverConf, error) {
	if !s.installed() {
		return nil, rpc.Unavailable("the VPN needs wireguard-tools and iptables: install them first")
	}
	c, err := s.load()
	if err == nil && c == nil {
		err = rpc.BadRequest("set up the VPN first")
	}
	return c, err
}

// A device's name goes in the files as a comment and on the page.
var deviceName = regexp.MustCompile(`^[\pL\pN][\pL\pN ._'()-]{0,39}$`)

// Device adds a device, or gives one new keys, and returns its file.
func (s *Server) Device(ctx context.Context, a DeviceArgs) (DeviceFile, error) {
	s.M.mu.Lock()
	defer s.M.mu.Unlock()
	c, err := s.ready()
	if err != nil {
		return DeviceFile{}, err
	}
	name := strings.TrimSpace(a.Name)
	if !deviceName.MatchString(name) {
		return DeviceFile{}, rpc.BadRequest("a device's name is 1 to 40 letters, digits, spaces or . _ ' ( ) -, such as Phone of Anna")
	}
	i := c.find(name)
	switch {
	case a.Renew && i < 0:
		return DeviceFile{}, rpc.BadRequest("there is no device %s", name)
	case a.Renew && c.Devices[i].Agent != "":
		return DeviceFile{}, rpc.BadRequest("the byonas agent on %s keeps its own key", c.Devices[i].Agent)
	case !a.Renew && i >= 0:
		return DeviceFile{}, rpc.BadRequest("there is a device %s already: choose another name, or give that one a new code", c.Devices[i].Name)
	case i < 0:
		addr, err := c.freeAddress()
		if err != nil {
			return DeviceFile{}, err
		}
		c.Devices = append(c.Devices, device{Name: name, Address: addr, Added: s.M.now().Unix()})
		i = len(c.Devices) - 1
	}
	private := newKey()
	d := &c.Devices[i]
	if d.PublicKey, err = publicKey(private); err != nil {
		return DeviceFile{}, err
	}
	d.PresharedKey = newKey()
	st, err := s.read(ctx)
	if err != nil {
		return DeviceFile{}, err
	}
	text, err := c.deviceFile(*d, private, localAddr(st))
	if err != nil {
		return DeviceFile{}, err
	}
	if err := s.apply(ctx, c); err != nil {
		return DeviceFile{}, err
	}
	s.M.Log.Info("VPN device", "name", d.Name, "new keys", a.Renew)
	return DeviceFile{Name: d.Name, Conf: text}, nil
}

// Remove takes a device's access away, at once.
func (s *Server) Remove(ctx context.Context, name string) error {
	s.M.mu.Lock()
	defer s.M.mu.Unlock()
	c, err := s.ready()
	if err != nil {
		return err
	}
	i := c.find(name)
	if i < 0 {
		return rpc.BadRequest("there is no device %s", name)
	}
	c.Devices = slices.Delete(c.Devices, i, i+1)
	if err := s.apply(ctx, c); err != nil {
		return err
	}
	s.M.Log.Info("VPN device removed", "name", name)
	return nil
}

func (c *serverConf) find(name string) int {
	return slices.IndexFunc(c.Devices, func(d device) bool { return strings.EqualFold(d.Name, name) })
}

func (c *serverConf) freeAddress() (string, error) {
	a := c.nas()
	for range 253 {
		a = a.Next()
		if !slices.ContainsFunc(c.Devices, func(d device) bool { return d.Address == a.String() }) {
			return a.String(), nil
		}
	}
	return "", rpc.BadRequest("the VPN is full: remove a device first")
}

// apply saves c and, when the server is up, hands WireGuard its devices
// without a restart: the others stay connected.
func (s *Server) apply(ctx context.Context, c *serverConf) error {
	if err := s.save(c); err != nil {
		return err
	}
	if !s.M.isActive(ctx, serverName) {
		return nil
	}
	bare, err := s.M.run(ctx, "wg-quick", "strip", serverName)
	if err != nil {
		return fmt.Errorf("wg-quick strip: %w", err)
	}
	tmp, err := os.CreateTemp("", "byonas-vpn-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(bare)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if _, err := s.M.run(ctx, "wg", "syncconf", serverName, tmp.Name()); err != nil {
		return fmt.Errorf("wg syncconf: %w", err)
	}
	return nil
}

// HandleStatus is vpnserver.status.
func (s *Server) HandleStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := decode[struct{}](raw); err != nil {
		return nil, err
	}
	return s.Status(ctx)
}

// HandleSet is vpnserver.set.
func (s *Server) HandleSet(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[ServerArgs](raw)
	if err != nil {
		return nil, err
	}
	return done, s.Set(ctx, a)
}

// TurnArgs are the arguments of vpnserver.turn.
type TurnArgs struct {
	On bool `json:"on"`
}

// HandleTurn is vpnserver.turn.
func (s *Server) HandleTurn(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[TurnArgs](raw)
	if err != nil {
		return nil, err
	}
	return done, s.Turn(ctx, a.On)
}

// HandleDevice is vpnserver.device.
func (s *Server) HandleDevice(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[DeviceArgs](raw)
	if err != nil {
		return nil, err
	}
	return s.Device(ctx, a)
}

// HandleRemove is vpnserver.remove.
func (s *Server) HandleRemove(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[NameArgs](raw)
	if err != nil {
		return nil, err
	}
	return done, s.Remove(ctx, a.Name)
}
