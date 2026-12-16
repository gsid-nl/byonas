package agent

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"

	"github.com/gsid-nl/byonas/internal/agentproto"
)

func testVPN(t *testing.T) agentproto.VPN {
	t.Helper()
	server, err := newVPNConfig()
	if err != nil {
		t.Fatal(err)
	}
	psk, _ := newVPNConfig()
	return agentproto.VPN{Allowed: true, Address: "10.91.7.3", DNS: []string{"192.168.1.35", "2001:db8::53"}, Endpoint: "home.example.com:51820",
		PublicKey: server.publicKey(), PresharedKey: psk.PrivateKey, AllowedIPs: []string{"10.91.7.1/32", "192.168.1.0/24"}, NAS: "10.91.7.1", Home: "192.168.1.35"}
}

type fakeTunnel struct {
	calls []string
	upErr error
}

func (f *fakeTunnel) Able(context.Context) error    { return nil }
func (f *fakeTunnel) Prepare(context.Context) error { f.calls = append(f.calls, "prepare"); return nil }
func (f *fakeTunnel) Up(context.Context, VPNConfig) error {
	f.calls = append(f.calls, "up")
	return f.upErr
}
func (f *fakeTunnel) Down(context.Context) error { f.calls = append(f.calls, "down"); return nil }

func (f *fakeTunnel) took() string {
	s := strings.Join(f.calls, " ")
	f.calls = nil
	return s
}

// TestVPNStep walks a laptop from home to a hotel and back.
func TestVPNStep(t *testing.T) {
	tun := &fakeTunnel{}
	home, server, alive := true, true, true
	network := "wlan0 192.168.1.50"
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	a := &Agent{Dirs: Dirs{Config: t.TempDir()}, Log: slog.New(slog.DiscardHandler), now: func() time.Time { return now }, wake: make(chan struct{}, 1)}
	a.cfg = &Config{URL: "https://nas.home:8443", way: &atomic.Pointer[string]{}, VPN: &VPNConfig{PrivateKey: "x", Net: testVPN(t)}}
	a.vpnNow.able = true
	a.vpn = &vpn{tun: tun, network: func() string { return network }, wake: make(chan struct{}, 1),
		direct: func(_ context.Context, _ *Config, tries int) bool { return tries > 0 && home },
		handshake: func(context.Context, VPNConfig) error {
			tun.calls = append(tun.calls, "handshake")
			if !server {
				return errors.New("no answer")
			}
			return nil
		},
		alive: func(_ context.Context, addr string) bool {
			if addr != "10.91.7.1:8443" {
				t.Errorf("looks for the NAS at %s", addr)
			}
			return alive
		}}
	step := func(what, want string, wait time.Duration, on, atHome bool) {
		t.Helper()
		got := a.vpnStep(context.Background())
		calls := tun.took()
		if calls != want || got != wait || (a.vpnNow.on != nil) != on || (a.cfg.way.Load() != nil) != on || a.vpnNow.home != atHome {
			t.Errorf("%s: did %q, again in %s, on %v, home %v; want %q, %s, %v, %v", what, calls, got, a.vpnNow.on != nil, a.vpnNow.home, want, wait, on, atHome)
		}
		now = now.Add(time.Second)
	}
	step("at home, the first time", "prepare", vpnAtHome, false, true)
	step("at home", "", vpnAtHome, false, true)
	home = false
	step("the NAS restarts", "", 15*time.Second, false, true)
	now = now.Add(vpnGrace)
	server = false
	step("the NAS stays away", "handshake", 5*time.Second, false, false)
	step("and longer", "handshake", 10*time.Second, false, false)

	network = "wlan0 10.0.0.7"
	step("a hotel, before its login page", "handshake", 5*time.Second, false, false)
	server = true
	start := now.Add(-time.Hour)
	a.running, a.stop = &start, func() {}
	step("after it", "handshake up", vpnAway, true, false)
	if a.stopped != LeftHome {
		t.Errorf("the backup that ran goes on: %q", a.stopped)
	}
	if !a.backupWaits() {
		t.Error("a backup would start over the VPN")
	}
	a.cfg.Settings.OverVPN = true
	if a.backupWaits() {
		t.Error("a backup waits that may go over the VPN")
	}
	step("there", "", vpnAway, true, false)
	alive = false
	step("a tunnel under the road", "", 3*time.Second, true, false)
	step("too long", "down", 5*time.Second, false, false)
	step("the server answers, the NAS does not", "handshake up down", vpnHold, false, false)
	if a.vpnNow.err == "" {
		t.Error("no word of why")
	}
	if got := a.vpnStep(context.Background()); got <= 0 || got > vpnHold || tun.took() != "" {
		t.Errorf("tries again in %s", got)
	}
	alive = true
	now = now.Add(vpnHold)
	step("the NAS is back", "handshake up", vpnAway, true, false)
	if a.vpnNow.err != "" {
		t.Errorf("still says %q", a.vpnNow.err)
	}

	// The person's switch, and the NAS's.
	if err := a.SwitchVPN(true); err != nil {
		t.Fatal(err)
	}
	step("switched off", "down", time.Hour, false, false)
	if c, err := Load(a.Dirs); err != nil || !c.VPN.Off {
		t.Errorf("the switch is not kept: %+v %v", c, err)
	}
	a.SwitchVPN(false)
	step("and on", "handshake up", vpnAway, true, false)
	changed := a.cfg.VPN.Net
	changed.Endpoint = "new.example.com:51820"
	a.takeVPN(&changed)
	step("another address", "down handshake up", vpnAway, true, false)
	network, home = "wlan0 192.168.1.50", true
	step("home again", "down", vpnAtHome, false, true)
	key := a.cfg.VPN.PrivateKey
	a.takeVPN(nil)
	a.takeVPN(&agentproto.VPN{})
	if a.cfg.VPN.Net.Allowed || a.cfg.VPN.PrivateKey == key {
		t.Error("removed on the NAS, and kept here")
	}
	if err := a.SwitchVPN(false); !errors.Is(err, ErrNoVPN) {
		t.Errorf("a switch without a VPN: %v", err)
	}
	step("removed", "", time.Hour, false, false)
}

func TestCheckVPN(t *testing.T) {
	if err := checkVPN(testVPN(t)); err != nil {
		t.Error(err)
	}
	for _, f := range []func(*agentproto.VPN){
		func(v *agentproto.VPN) { v.Address = "10.0.0.2\nprivate-key=x" },
		func(v *agentproto.VPN) { v.DNS = []string{"dns.example.com"} },
		func(v *agentproto.VPN) { v.AllowedIPs = []string{"0.0.0.0/0"} },
		func(v *agentproto.VPN) { v.PublicKey = "AAAA" },
		func(v *agentproto.VPN) { v.Endpoint = "home.example.com" },
		func(v *agentproto.VPN) { v.Endpoint = "a\nb:51820" },
		func(v *agentproto.VPN) { v.Home = "" },
	} {
		v := testVPN(t)
		f(&v)
		if checkVPN(v) == nil {
			t.Errorf("took %+v", v)
		}
	}
}

// TestHandshake asks a real WireGuard server, in this program.
func TestHandshake(t *testing.T) {
	server, _ := newVPNConfig()
	me, _ := newVPNConfig()
	me.Net = testVPN(t)
	me.Net.PublicKey = server.publicKey()
	hexKey := func(k string) string { b, _ := decodeKey(k); return hex.EncodeToString(b) }
	l, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.LocalAddr().(*net.UDPAddr).Port
	l.Close()
	dev := device.NewDevice(newNoTun(), conn.NewStdNetBind(), &device.Logger{Verbosef: device.DiscardLogf, Errorf: device.DiscardLogf})
	defer dev.Close()
	if err := dev.IpcSet(fmt.Sprintf("private_key=%s\nlisten_port=%d\npublic_key=%s\npreshared_key=%s\n", hexKey(server.PrivateKey), port,
		hexKey(me.publicKey()), hexKey(me.Net.PresharedKey))); err != nil {
		t.Fatal(err)
	}
	if err := dev.Up(); err != nil {
		t.Fatal(err)
	}
	me.Net.Endpoint = fmt.Sprintf("127.0.0.1:%d", port)
	if err := handshake(context.Background(), *me); err != nil {
		t.Error(err)
	}
	stranger, _ := newVPNConfig()
	stranger.Net = me.Net
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if err := handshake(ctx, *stranger); err == nil {
		t.Error("the server let a stranger in")
	}
}

// TestDirect: only byonas with its own certificate is home.
func TestDirect(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sends from 127.0.0.1")
	}
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	lo := []link{{"lo", netip.MustParseAddr("127.0.0.1")}}
	ctx := context.Background()
	if !directTry(ctx, lo, []string{u.Host}, tlsConfig(&Config{URL: srv.URL, Fingerprint: hexSum(srv.Certificate().Raw)})) {
		t.Error("the NAS is not home")
	}
	if directTry(ctx, lo, []string{u.Host}, tlsConfig(&Config{URL: srv.URL, Fingerprint: strings.Repeat("ab", 32)})) {
		t.Error("another machine with its address is home")
	}
	if directTry(ctx, nil, []string{u.Host}, tlsConfig(&Config{URL: srv.URL})) {
		t.Error("home without a network")
	}

	// With the VPN on, the NAS is at its address there, by the same name.
	_, port, _ := net.SplitHostPort(u.Host)
	c := &Config{URL: "https://nas.invalid:" + port, Fingerprint: hexSum(srv.Certificate().Raw), way: &atomic.Pointer[string]{}}
	ip := "127.0.0.1"
	c.way.Store(&ip)
	resp, err := client(c).Get(c.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}

func TestControl(t *testing.T) {
	dir := t.TempDir()
	a := &Agent{Dirs: Dirs{Config: dir, Status: dir}, Log: slog.New(slog.DiscardHandler), statusNow: make(chan struct{}, 1), vpn: &vpn{wake: make(chan struct{}, 1)},
		cfg: &Config{VPN: &VPNConfig{PrivateKey: "x", Net: testVPN(t)}}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := Ask(ctx, a.Dirs, Control{VPN: "off"}); err == nil {
		t.Error("an answer without a service")
	}
	ln, err := a.listenControl()
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	go a.controlLoop(ctx)
	for range 100 {
		if err = Ask(ctx, a.Dirs, Control{VPN: "off"}); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	a.mu.Lock()
	off := a.cfg.VPN.Off
	a.mu.Unlock()
	if err != nil || !off {
		t.Fatalf("not switched off: %v", err)
	}
	if err := Ask(ctx, a.Dirs, Control{VPN: "perhaps"}); err == nil {
		t.Error("took a request it does not know")
	}
}

func TestLeftHome(t *testing.T) {
	good := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	set := agentproto.Settings{EveryHours: 24}
	last := &agentproto.Run{End: good.Add(25 * time.Hour), Stopped: true, Error: LeftHome}
	if got := nextBackup(set, good, last); !got.Equal(good.Add(24 * time.Hour)) {
		t.Errorf("a backup that stopped when the machine left goes on at %s", got)
	}
	now := good.Add(26 * time.Hour)
	on := now.Add(-time.Minute)
	s := Status{Name: "laptop", URL: "https://nas.home", Written: now, Last: last, EveryHours: 24, Next: &now, Reached: &now, VPN: &VPNStatus{On: &on, Waits: true}}
	var lines []string
	for _, l := range append(s.Lines(now), s.About(now)...) {
		lines = append(lines, l.Text)
	}
	all := strings.Join(lines, "\n")
	for _, want := range []string{"when this machine left home", "VPN: on since", "Next backup: when this machine is home"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in\n%s", want, all)
		}
	}
	if level, head := s.Headline(now); level != LevelOK {
		t.Errorf("%v %s", level, head)
	}
}

func TestNetworkNow(t *testing.T) {
	if l := links(); slices.ContainsFunc(l, func(l link) bool { return l.addr.IsLoopback() || l.name == tunnelName }) {
		t.Errorf("%v", l)
	}
	if networkNow() != networkNow() {
		t.Error("changes by itself")
	}
}
