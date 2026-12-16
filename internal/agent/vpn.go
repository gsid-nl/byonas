package agent

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/gsid-nl/byonas/internal/agentproto"
)

// The VPN home. byonas says how to connect (agentproto.VPN), once the
// person allows this machine on the VPN page; the key is made here. The
// agent turns the VPN on when the NAS does not answer directly, and off when
// it does again, so nobody has to think of it. The person at the machine can
// switch it off, in the tray icon or with byonas-agent vpn off.
//
// A VPN that is on but does not work is worse than none: with a DNS server
// at home, the whole internet seems gone. So before the system's network
// settings change, the agent tries the NAS's WireGuard server itself
// (handshake), and it takes the VPN down again when the NAS stops answering.

// tunnelName is the tunnel on the machine: the interface, and what the
// system calls the connection. Not byonas-vpn, as a NAS with the agent on it
// has that itself.
const tunnelName = "byonas-home"

const (
	// vpnAtHome is how often the agent looks whether the NAS still
	// answers directly, vpnAway how often with the VPN on. A change of
	// network, looked for every vpnNetwork, makes it look at once.
	vpnAtHome  = time.Minute
	vpnAway    = 15 * time.Second
	vpnNetwork = 5 * time.Second
	// vpnGrace: on the network where the NAS answered before, it must be
	// silent this long: most likely it restarts.
	vpnGrace = 3 * time.Minute
	// vpnHold is how long the VPN stays off after it was on and the NAS
	// did not answer through it.
	vpnHold = 10 * time.Minute
)

// VPNConfig is what the agent keeps of the VPN, in agent.json.
type VPNConfig struct {
	PrivateKey string `json:"private_key"`
	// Off: the person at the machine switched it off.
	Off bool           `json:"off,omitempty"`
	Net agentproto.VPN `json:"net"`
}

func newVPNConfig() (*VPNConfig, error) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &VPNConfig{PrivateKey: base64.StdEncoding.EncodeToString(k.Bytes())}, nil
}

func (c *VPNConfig) publicKey() string {
	b, err := decodeKey(c.PrivateKey)
	if err != nil {
		return ""
	}
	k, err := ecdh.X25519().NewPrivateKey(b)
	if err != nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(k.PublicKey().Bytes())
}

func decodeKey(s string) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != 32 {
		return nil, errors.New("not a WireGuard key")
	}
	return b, nil
}

var endpointHost = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)

// checkVPN refuses what is not a VPN: it goes in files of the system.
func checkVPN(v agentproto.VPN) error {
	addrs := append([]string{v.Address, v.NAS, v.Home}, v.DNS...)
	for _, a := range addrs {
		if ip, err := netip.ParseAddr(a); err != nil || ip.Zone() != "" {
			return fmt.Errorf("%q is not an address", a)
		}
	}
	for _, n := range v.AllowedIPs {
		if p, err := netip.ParsePrefix(n); err != nil || p.Bits() == 0 {
			return fmt.Errorf("%q is not a network", n)
		}
	}
	for _, k := range []string{v.PublicKey, v.PresharedKey} {
		if _, err := decodeKey(k); err != nil {
			return err
		}
	}
	host, port, err := net.SplitHostPort(v.Endpoint)
	if err != nil || !endpointHost.MatchString(host) {
		return fmt.Errorf("%q is not the address of a VPN server", v.Endpoint)
	}
	if _, err := net.LookupPort("udp", port); err != nil {
		return fmt.Errorf("%q is not the address of a VPN server", v.Endpoint)
	}
	return nil
}

// dns4 are the IPv4 DNS servers of v: the tunnel has no IPv6.
func dns4(v agentproto.VPN) []string {
	return slices.DeleteFunc(slices.Clone(v.DNS), func(a string) bool {
		ip, err := netip.ParseAddr(a)
		return err != nil || !ip.Unmap().Is4()
	})
}

// tunnel is the VPN in the system's network settings.
type tunnel interface {
	// Able is nil when this machine can.
	Able(ctx context.Context) error
	// Prepare gets what Up needs, at home.
	Prepare(ctx context.Context) error
	Up(ctx context.Context, c VPNConfig) error
	// Down takes the tunnel away; without one it does nothing.
	Down(ctx context.Context) error
}

// vpn is the loop's side of the VPN. The functions are its looks at the
// world; a test has its own.
type vpn struct {
	tun       tunnel
	direct    func(ctx context.Context, c *Config, tries int) bool
	handshake func(ctx context.Context, c VPNConfig) error
	alive     func(ctx context.Context, addr string) bool
	network   func() string
	wake      chan struct{}

	up       bool
	upNet    agentproto.VPN // what the tunnel was made from
	prepared bool
	missed   int    // looks in a row that the NAS was silent in the VPN
	tries    int    // looks in a row without a way home
	lastNet  string // the network at the look before
	homeNet  string // where the NAS last answered directly, and when
	homeSeen time.Time
	hold     time.Time // not before
}

func newVPN(d Dirs) *vpn {
	return &vpn{tun: systemTunnel(d), direct: directly, handshake: handshake, alive: alive, network: networkNow, wake: make(chan struct{}, 1)}
}

// vpnSay is how the VPN goes, for byonas and the tray; a.mu guards it.
type vpnSay struct {
	able bool
	on   *time.Time
	home bool
	err  string
}

// vpnState is what byonas hears of the VPN, nil when this machine cannot;
// a.mu is held.
func (a *Agent) vpnState() *agentproto.VPNState {
	c := a.cfg.VPN
	if !a.vpnNow.able || c == nil {
		return nil
	}
	return &agentproto.VPNState{PublicKey: c.publicKey(), Off: c.Off, On: a.vpnNow.on, Home: a.vpnNow.home, Error: a.vpnNow.err}
}

// takeVPN keeps what byonas says about the VPN; a.mu is held.
func (a *Agent) takeVPN(v *agentproto.VPN) {
	if v == nil || a.cfg.VPN == nil || reflect.DeepEqual(a.cfg.VPN.Net, *v) {
		return
	}
	if v.Allowed {
		if err := checkVPN(*v); err != nil {
			a.Log.Error("byonas sent a VPN that cannot be", "err", err)
			return
		}
		a.cfg.VPN.Net = *v
		a.Log.Info("this machine has a way home from outside", "endpoint", v.Endpoint)
	} else {
		// byonas forgot the key: the next time gets another.
		c, err := newVPNConfig()
		if err != nil {
			a.Log.Error("cannot make a key for the VPN", "err", err)
			return
		}
		a.cfg.VPN = c
		a.Log.Info("this machine may not use the VPN any more")
	}
	if err := a.cfg.Save(a.Dirs); err != nil {
		a.Log.Warn("cannot save the VPN", "err", err)
	}
	a.vpnWake()
}

// ErrNoVPN: byonas did not allow this machine the VPN.
var ErrNoVPN = errors.New("this machine has no VPN: allow it on the VPN page of byonas")

// SwitchVPN is the person's switch: off, or on by itself when away.
func (a *Agent) SwitchVPN(off bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.cfg.VPN
	if c == nil || !c.Net.Allowed {
		return ErrNoVPN
	}
	if c.Off == off {
		return nil
	}
	c.Off = off
	if err := a.cfg.Save(a.Dirs); err != nil {
		c.Off = !off
		return err
	}
	a.Log.Info("the VPN was switched at this machine", "off", off)
	a.vpnWake()
	return nil
}

func (a *Agent) vpnWake() {
	select {
	case a.vpn.wake <- struct{}{}:
	default:
	}
}

// vpnLoop keeps the VPN as it should be until ctx ends, then takes it down.
func (a *Agent) vpnLoop(ctx context.Context) {
	v := a.vpn
	for {
		err := v.tun.Able(ctx)
		if err == nil {
			break
		}
		// NetworkManager may start later, or come with a desktop.
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
	a.mu.Lock()
	if a.cfg.VPN == nil {
		c, err := newVPNConfig()
		if err == nil {
			a.cfg.VPN = c
			err = a.cfg.Save(a.Dirs)
		}
		if err != nil {
			a.mu.Unlock()
			a.Log.Error("cannot make a key for the VPN", "err", err)
			return
		}
	}
	a.vpnNow.able = true
	a.mu.Unlock()
	a.wakeUp()

	// One that an agent before this one left.
	v.up = true
	a.vpnDown(ctx, "the agent starts")
	defer func() {
		dctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		a.vpnDown(dctx, "the agent stops")
	}()
	tick := time.NewTicker(vpnNetwork)
	defer tick.Stop()
	for {
		wait := a.vpnStep(ctx)
		next := time.NewTimer(wait)
	waiting:
		for {
			select {
			case <-ctx.Done():
				next.Stop()
				return
			case <-v.wake:
				break waiting
			case <-next.C:
				break waiting
			case <-tick.C:
				if v.network() != v.lastNet {
					break waiting
				}
			}
		}
		next.Stop()
	}
}

// vpnStep looks once where the machine is and sets the VPN to fit. It
// returns when to look again; a change of network or of the settings comes
// sooner.
func (a *Agent) vpnStep(ctx context.Context) time.Duration {
	v := a.vpn
	a.mu.Lock()
	cfg := *a.cfg
	c := *cfg.VPN
	cfg.VPN = &c // a check-in may change the agent's own meanwhile
	now := a.now()
	a.mu.Unlock()

	if !c.Net.Allowed || c.Off {
		a.vpnDown(ctx, "switched off")
		a.vpnTell(func(s *vpnSay) { s.home, s.err = false, "" })
		v.lastNet = v.network()
		return time.Hour
	}
	if v.up && !reflect.DeepEqual(v.upNet, c.Net) {
		a.vpnDown(ctx, "byonas changed it")
	}
	if here := v.network(); here != v.lastNet {
		v.lastNet, v.tries, v.hold = here, 0, time.Time{}
	}

	// One try when the VPN is on: going on with it is not wrong. None when
	// the NAS is silent in the VPN: that comes first.
	tries := 2
	if v.up {
		tries = 1 - min(v.missed, 1)
	}
	if v.direct(ctx, &cfg, tries) {
		v.homeNet, v.homeSeen, v.tries, v.hold = v.lastNet, now, 0, time.Time{}
		a.vpnDown(ctx, "the NAS answers directly")
		a.mu.Lock()
		back := !a.vpnNow.home
		a.vpnNow.home = true
		a.mu.Unlock()
		if back {
			// There may be news, such as that the VPN is not for this
			// machine any more.
			a.wakeUp()
		}
		if !v.prepared {
			err := v.tun.Prepare(ctx)
			v.prepared = err == nil
			a.vpnTell(func(s *vpnSay) { s.err = text(err) })
			if err != nil {
				a.Log.Error("cannot get the VPN ready", "err", err)
				return vpnHold
			}
		}
		a.vpnTell(func(s *vpnSay) { s.err = "" })
		return vpnAtHome
	}
	if !v.up && v.lastNet == v.homeNet && now.Sub(v.homeSeen) < vpnGrace {
		return 15 * time.Second
	}
	a.vpnTell(func(s *vpnSay) { s.home = false })

	if v.up {
		if v.alive(ctx, nasAddr(&cfg)) {
			v.missed = 0
			return vpnAway
		}
		if v.missed++; v.missed < 2 {
			return 3 * time.Second
		}
		a.vpnDown(ctx, "the NAS does not answer through it")
		return 5 * time.Second
	}
	if now.Before(v.hold) {
		return v.hold.Sub(now)
	}
	// Soon again after a change of network: it may still be coming up, or
	// wait for a login page.
	again := min(5*time.Second<<min(v.tries, 4), vpnAtHome)
	v.tries++
	if err := v.handshake(ctx, c); err != nil {
		a.Log.Debug("no way home now", "err", err)
		return again
	}
	if err := v.tun.Up(ctx, c); err != nil {
		v.up = true // whatever there is of it
		a.vpnDown(ctx, "it did not come up")
		if ctx.Err() == nil {
			a.Log.Error("cannot turn the VPN on", "err", err)
			a.vpnTell(func(s *vpnSay) { s.err = err.Error() })
		}
		return vpnHold / 2
	}
	v.up, v.upNet, v.missed = true, c.Net, 0
	for try := 0; !v.alive(ctx, nasAddr(&cfg)); try++ {
		if try == 2 || ctx.Err() != nil {
			a.vpnDown(ctx, "the NAS does not answer through it")
			a.vpnTell(func(s *vpnSay) { s.err = "the VPN connects, but the NAS does not answer through it" })
			v.hold = now.Add(vpnHold)
			return vpnHold
		}
	}
	a.mu.Lock()
	a.cfg.way.Store(&c.Net.NAS)
	a.vpnNow.on, a.vpnNow.err = &now, ""
	leave := a.running != nil && !a.asked && a.backupWaits()
	a.mu.Unlock()
	a.Log.Info("the VPN is on: this machine is away from home")
	if leave {
		a.stopBackup(LeftHome)
	}
	a.tellStatus()
	a.wakeUp()
	return vpnAway
}

// vpnDown takes the tunnel down, when it is up.
func (a *Agent) vpnDown(ctx context.Context, why string) {
	v := a.vpn
	if !v.up {
		return
	}
	if err := v.tun.Down(ctx); err != nil {
		a.Log.Error("cannot turn the VPN off", "err", err)
		a.vpnTell(func(s *vpnSay) { s.err = err.Error() })
		return
	}
	v.up, v.missed = false, 0
	a.mu.Lock()
	was := a.vpnNow.on != nil
	a.vpnNow.on = nil
	a.cfg.way.Store(nil)
	a.mu.Unlock()
	if was {
		a.Log.Info("the VPN is off", "why", why)
		a.tellStatus()
		a.wakeUp()
	}
}

// vpnTell changes what the tray and byonas hear of the VPN.
func (a *Agent) vpnTell(f func(*vpnSay)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f(&a.vpnNow)
}

func text(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// hostPort is byonas-web in URL, as a client dials it.
func hostPort(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return net.JoinHostPort(u.Hostname(), port)
}

// nasAddr is byonas-web in the VPN.
func nasAddr(c *Config) string {
	u, err := url.Parse(c.URL)
	if err != nil {
		return ""
	}
	_, port, _ := net.SplitHostPort(hostPort(u))
	return net.JoinHostPort(c.VPN.Net.NAS, port)
}

// alive: something answers at addr, if only to say no. The tunnel itself
// makes sure that it is the NAS.
func alive(ctx context.Context, addr string) bool {
	conn, err := (&net.Dialer{Timeout: 4 * time.Second}).DialContext(ctx, "tcp", addr)
	if err == nil {
		conn.Close()
	}
	return err == nil || errors.Is(err, syscall.ECONNREFUSED)
}

// networkNow is the networks the machine is in, without the tunnel: when
// it changes, the machine may have moved.
func networkNow() string {
	var out []string
	for _, l := range links() {
		out = append(out, l.name+" "+l.addr.String())
	}
	slices.Sort(out)
	return strings.Join(out, "\n")
}

// link is an IPv4 address of a network interface.
type link struct {
	name string
	addr netip.Addr
}

func links() []link {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []link
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 || i.Name == tunnelName {
			continue
		}
		addrs, err := i.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			n, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip, _ := netip.AddrFromSlice(n.IP)
			if ip = ip.Unmap(); ip.Is4() && !ip.IsLinkLocalUnicast() {
				out = append(out, link{i.Name, ip})
			}
		}
	}
	return out
}

// directly says whether byonas answers without the VPN: at the NAS's
// address at home, or where its name leads to inside the house. Others may
// have those addresses too, in a hotel for one, so it must have the NAS's
// certificate. Each network interface is tried by itself, as with the VPN
// on the way home could go through that.
func directly(ctx context.Context, c *Config, tries int) bool {
	if tries == 0 {
		return false
	}
	u, err := url.Parse(c.URL)
	if err != nil {
		return false
	}
	host, port, _ := net.SplitHostPort(hostPort(u))
	targets := []string{net.JoinHostPort(c.VPN.Net.Home, port)}
	if ip, err := netip.ParseAddr(host); err == nil {
		targets = append(targets, net.JoinHostPort(ip.String(), port))
	} else {
		lctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		ips, _ := net.DefaultResolver.LookupNetIP(lctx, "ip4", host)
		cancel()
		for _, ip := range ips {
			if ip = ip.Unmap(); ip.IsPrivate() {
				targets = append(targets, net.JoinHostPort(ip.String(), port))
			}
		}
	}
	slices.Sort(targets)
	targets = slices.Compact(targets)
	conf := tlsConfig(c)
	conf.ServerName = host
	for range tries {
		if directTry(ctx, links(), targets, conf) {
			return true
		}
		if ctx.Err() != nil {
			return false
		}
	}
	return false
}

func directTry(ctx context.Context, ls []link, targets []string, conf *tls.Config) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	answers := make(chan bool, len(ls)*len(targets))
	for _, l := range ls {
		for _, t := range targets {
			go func() {
				conn, err := linkDialer(l).DialContext(ctx, "tcp4", t)
				if err != nil {
					answers <- false
					return
				}
				defer conn.Close()
				answers <- tls.Client(conn, conf.Clone()).HandshakeContext(ctx) == nil
			}()
		}
	}
	for range cap(answers) {
		if <-answers {
			return true
		}
	}
	return false
}
