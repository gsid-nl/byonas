package wireguard

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	priv = "yAnz5TF+lXXJte14tji3zlMNq+hd2rYUIgJBgB3fBmk="
	peer = "xTIBA5rboUvnH4htodjb6e697QjLERt1NAB4mZqp8Dg="
)

var provider = `[Interface]
# Device: quick-fox
privatekey = ` + priv + `
Address = 10.64.1.2/32
Address = fc00:bbbb::2/128
DNS = 10.64.0.1

[Peer]
PublicKey = ` + peer + `
AllowedIPs = 0.0.0.0/0,::0/0
Endpoint = 185.65.134.82:51820 # nl-ams
`

func TestParseConf(t *testing.T) {
	c, err := parseConf(provider)
	if err != nil || c.why != "" {
		t.Fatal(err, c.why)
	}
	if strings.Join(c.Address, " ") != "10.64.1.2/32 fc00:bbbb::2/128" || c.PrivateKey != priv || c.Peers[0].Endpoint != "185.65.134.82:51820" || !c.Peers[0].full() {
		t.Errorf("%+v", c)
	}
	if err := c.check(); err != nil {
		t.Error(err)
	}
	again, err := parseConf(c.format())
	if err != nil || again.format() != c.format() {
		t.Errorf("round trip:\n%s\n%s", c.format(), again.format())
	}
	if c, _ := parseConf(provider + "PostUp = iptables -F\n"); !strings.Contains(c.why, "PostUp") {
		t.Errorf("hook: %q", c.why)
	}
	if c, _ := parseConf(provider + "[Peer]\nPublicKey = " + peer + "\n"); !strings.Contains(c.why, "2 peers") {
		t.Errorf("two peers: %q", c.why)
	}
	if _, err := parseConf("PrivateKey = x\n[Interface]\n"); err == nil {
		t.Error("a key outside a section")
	}
}

func TestCheck(t *testing.T) {
	c, _ := parseConf(provider)
	for _, bad := range []func(*conf){
		func(c *conf) { c.Peers[0].Endpoint = "185.65.134.82" },
		func(c *conf) { c.Peers[0].PublicKey = "short" },
		func(c *conf) { c.Address = []string{"10.64.1.2/33"} },
		func(c *conf) { c.DNS = []string{"bad dns"} },
	} {
		cc := c
		cc.Peers = []peerConf{c.Peers[0]}
		bad(&cc)
		if cc.check() == nil {
			t.Errorf("accepted %+v", cc)
		}
	}
	c.Peers[0].Endpoint = "[2001:db8::1]:51820"
	if err := c.check(); err != nil {
		t.Error(err)
	}
}

func TestPublicKey(t *testing.T) {
	// RFC 7748, 6.1: Alice's keys.
	k := func(h string) string { b, _ := hex.DecodeString(h); return base64.StdEncoding.EncodeToString(b) }
	got, err := publicKey(k("77076d0a7318a57d3c16c17251b26645df4c2f87ebc0992ab177fba51db92c2a"))
	if err != nil || got != k("8520f0098930a754748b7ddcb43ef75a0dbf3a0d26381af4eba4a98eaa9b4e6a") {
		t.Errorf("%s %v", got, err)
	}
}

type fake struct {
	calls  []string
	active bool
}

func (f *fake) run(_ context.Context, name string, args ...string) ([]byte, error) {
	call := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, call)
	switch {
	case strings.HasPrefix(call, "systemctl is-active"):
		if f.active {
			return []byte("active\n"), nil
		}
		return []byte("inactive\n"), nil
	case strings.HasPrefix(call, "systemctl show"):
		return []byte("Id=wg-quick@vpn.service\nActiveState=active\nUnitFileState=enabled\n"), nil
	case call == "wg show all dump":
		return []byte("vpn\tSECRET\tpub\t0\toff\nvpn\t" + peer + "\t(none)\t185.65.134.82:51820\t0.0.0.0/0\t1700000000\t100\t200\toff\n"), nil
	}
	return nil, nil
}

func testManager(t *testing.T) (*Manager, *fake) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "wg-quick"), nil, 0o755)
	os.WriteFile(filepath.Join(dir, "resolvconf"), nil, 0o755)
	f := &fake{}
	return &Manager{Dir: filepath.Join(dir, "wireguard"), StateDir: filepath.Join(dir, "state"), NetDir: filepath.Join(dir, "net"),
		WgQuick: filepath.Join(dir, "wg-quick"), Resolvconf: []string{filepath.Join(dir, "resolvconf")},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Window: 45 * time.Second, run: f.run,
		now: func() time.Time { return time.Unix(1000, 0) }}, f
}

func TestImportListSet(t *testing.T) {
	m, f := testManager(t)
	ctx := context.Background()
	if err := m.Import(ctx, ImportArgs{Name: "vpn", Conf: provider + "PostUp = id\n"}); err == nil || !strings.Contains(err.Error(), "PostUp") {
		t.Errorf("hook imported: %v", err)
	}
	if err := m.Import(ctx, ImportArgs{Name: "vpn", Conf: provider}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(m.file("vpn")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file: %v %v", fi, err)
	}
	st, err := m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	js, _ := json.Marshal(st)
	if strings.Contains(string(js), priv) || strings.Contains(string(js), "SECRET") {
		t.Errorf("a private key in %s", js)
	}
	tu := st.Tunnels[0]
	if !tu.Active || !tu.Boot || tu.Handshake != 1700000000 || tu.RX != 100 || !tu.Peer.Full || tu.PublicKey == "" {
		t.Errorf("%+v", tu)
	}

	// Changing the tunnel while it is up: restart, with an undo timer
	// that puts the old file back.
	f.active = true
	psk := ""
	a := SetArgs{Name: "vpn", Address: []string{"10.64.1.3/32"}, Peer: PeerArgs{PublicKey: peer, Endpoint: "vpn.example.com:51820", AllowedIPs: []string{"10.0.0.0/8"}, Keepalive: 25, PresharedKey: &psk}}
	if err := m.Set(ctx, a); err != nil {
		t.Fatal(err)
	}
	calls := strings.Join(f.calls, "\n")
	if !strings.Contains(calls, "--on-active=45 ") || !strings.Contains(calls, "install -m 0600 "+filepath.Join(m.StateDir, "vpn.conf")) || !strings.Contains(calls, "systemctl restart wg-quick@vpn.service") {
		t.Errorf("calls:\n%s", calls)
	}
	b, _ := os.ReadFile(m.file("vpn"))
	if !strings.Contains(string(b), "PrivateKey = "+priv+"\nAddress = 10.64.1.3/32\n") || strings.Contains(string(b), "DNS") {
		t.Errorf("file:\n%s", b)
	}
	if old, _ := os.ReadFile(filepath.Join(m.StateDir, "vpn.conf")); string(old) != provider {
		t.Errorf("saved:\n%s", old)
	}
	if err := m.Turn(ctx, "vpn", false); err == nil {
		t.Error("a second change while the first waits")
	}
	if err := m.Keep(ctx, "vpn"); err != nil || m.pending["vpn"] != nil {
		t.Errorf("keep: %v", err)
	}
	if last := f.calls[len(f.calls)-1]; !strings.HasPrefix(last, "systemctl stop byonas-wg-undo-") || !strings.HasSuffix(last, ".timer") {
		t.Errorf("timer not stopped: %s", f.calls[len(f.calls)-1])
	}
}

func TestTurnLate(t *testing.T) {
	m, f := testManager(t)
	ctx := context.Background()
	if err := m.Import(ctx, ImportArgs{Name: "vpn", Conf: provider}); err != nil {
		t.Fatal(err)
	}
	if err := m.Turn(ctx, "vpn", true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(f.calls, "\n"), "/bin/sh -c systemctl stop wg-quick@vpn.service\nsystemctl start wg-quick@vpn.service") {
		t.Errorf("calls:\n%s", strings.Join(f.calls, "\n"))
	}
	m.now = func() time.Time { return time.Unix(1044, 0) }
	if err := m.Keep(ctx, "vpn"); err == nil || !strings.Contains(err.Error(), "undid") {
		t.Errorf("late keep: %v", err)
	}
}

func TestNewTunnelGetsKey(t *testing.T) {
	m, _ := testManager(t)
	a := SetArgs{Name: "wg0", Address: []string{"10.8.0.2/32"}, DNS: []string{"10.8.0.1"}, Peer: PeerArgs{PublicKey: peer, Endpoint: "home.example.nl:51820", AllowedIPs: []string{"192.168.1.0/24"}}}
	if err := m.Set(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	c, _ := parseConf(func() string { b, _ := os.ReadFile(m.file("wg0")); return string(b) }())
	if _, err := publicKey(c.PrivateKey); err != nil || c.Peers[0].full() {
		t.Errorf("%+v %v", c, err)
	}
	m.Resolvconf = nil
	a.Name = "wg1"
	if err := m.Set(context.Background(), a); err == nil || !strings.Contains(err.Error(), "resolvconf") {
		t.Errorf("DNS without resolvconf: %v", err)
	}
}
