package wireguard

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gsid-nl/byonas/internal/network"
)

func testServer(t *testing.T) (*Server, *fake) {
	m, f := testManager(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "iptables"), nil, 0o755)
	picks := 0
	return &Server{M: m, File: filepath.Join(dir, "byonas", "vpn-server.json"), Iptables: filepath.Join(dir, "iptables"),
		read: func(context.Context) (network.Status, error) {
			return network.Status{
				Interfaces: []network.Interface{
					{Name: "docker0", Addresses: []network.Address{{Family: "inet", Address: "10.70.0.1", Prefix: 16, Scope: "global"}}},
					{Name: "enp1s0", Addresses: []network.Address{{Family: "inet", Address: "192.168.1.35", Prefix: 24, Scope: "global"}}}},
				Gateways: []network.Gateway{{Family: "inet", Address: "192.168.1.1", Interface: "enp1s0"}},
			}, nil
		},
		// The first one is Docker's.
		pick: func() netip.Prefix {
			picks++
			return []netip.Prefix{netip.MustParsePrefix("10.70.3.0/24"), netip.MustParsePrefix("10.91.7.0/24")}[min(picks, 2)-1]
		},
		taken: func(port int) bool { return port == 53 },
		look: func(_ context.Context, host string) ([]netip.Addr, error) {
			return map[string][]netip.Addr{"home.example.com": {netip.MustParseAddr("198.51.100.7")}, "nas.home.example.com": {netip.MustParseAddr("192.168.1.35")}}[host], nil
		}}, f
}

func TestServer(t *testing.T) {
	s, f := testServer(t)
	ctx := context.Background()
	st, err := s.Status(ctx)
	if err != nil || !st.Installed || st.SetUp || st.Local != "192.168.1.35" || len(st.LAN) != 1 || st.LAN[0] != "192.168.1.0/24" || st.Port != 51820 {
		t.Fatalf("the proposal: %+v %v", st, err)
	}
	if _, err := s.Device(ctx, DeviceArgs{Name: "Phone"}); err == nil {
		t.Error("a device before the server is set up")
	}

	if err := s.Set(ctx, ServerArgs{Endpoint: "home.example.com", Port: 51820, Reach: "lan", LAN: []string{"192.168.1.35/24"}, DNS: []string{"192.168.1.35"}}); err != nil {
		t.Fatal(err)
	}
	conf := func() string { b, _ := os.ReadFile(s.M.file(serverName)); return string(b) }
	for _, want := range []string{"Address = 10.91.7.1/24\n", "ListenPort = 51820\nMTU = 1420\n", "ip_forward=1\n", "-i %i -d 192.168.1.0/24 -j ACCEPT\n",
		"-s 10.91.7.0/24 -d 192.168.1.0/24 -j MASQUERADE\n", "! --ctstate DNAT -j DROP\n"} {
		if !strings.Contains(conf(), want) {
			t.Errorf("no %q in\n%s", want, conf())
		}
	}
	if calls := strings.Join(f.calls, "\n"); !strings.Contains(calls, "systemctl enable wg-quick@byonas-vpn.service\nsystemctl start wg-quick@byonas-vpn.service") {
		t.Errorf("calls:\n%s", calls)
	}

	// A device: its file fits the server's, and is the only place its
	// private key is.
	f.active, f.calls = true, nil
	d, err := s.Device(ctx, DeviceArgs{Name: "Phone of Anna"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := parseConf(d.Conf)
	if err != nil || c.why != "" {
		t.Fatalf("%v %s\n%s", err, c.why, d.Conf)
	}
	sc, _ := s.load()
	serverKey, _ := publicKey(sc.PrivateKey)
	deviceKey, _ := publicKey(c.PrivateKey)
	if p := c.Peers[0]; p.PublicKey != serverKey || p.Endpoint != "home.example.com:51820" || strings.Join(p.AllowedIPs, " ") != "10.91.7.1/32 192.168.1.0/24" ||
		c.Address[0] != "10.91.7.2/32" || c.DNS[0] != "192.168.1.35" {
		t.Errorf("device file:\n%s", d.Conf)
	}
	if !strings.Contains(conf(), "# Phone of Anna\n[Peer]\nPublicKey = "+deviceKey+"\nPresharedKey = "+c.Peers[0].PresharedKey+"\nAllowedIPs = 10.91.7.2/32\n") {
		t.Errorf("server file:\n%s", conf())
	}
	if calls := strings.Join(f.calls, "\n"); !strings.Contains(calls, "wg syncconf byonas-vpn ") || strings.Contains(calls, "restart") {
		t.Errorf("calls:\n%s", calls)
	}
	for name, want := range map[string]string{"home.example.com": "", "nas.home.example.com": "192.168.1.35", "nowhere.example.com": ""} {
		if got := s.inside(ctx, name); got != want {
			t.Errorf("%s points inside to %q, want %q", name, got, want)
		}
	}
	kept, _ := os.ReadFile(s.File)
	st, _ = s.Status(ctx)
	js, _ := json.Marshal(st)
	if strings.Contains(string(kept)+conf(), c.PrivateKey) || strings.Contains(string(js), sc.PrivateKey) || strings.Contains(string(js), c.Peers[0].PresharedKey) {
		t.Error("a key where it should not be")
	}
	for _, file := range []string{s.File, s.M.file(serverName)} {
		if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", file, fi.Mode(), err)
		}
	}

	// Names are one per device, in any case; new keys keep the address.
	if _, err := s.Device(ctx, DeviceArgs{Name: "phone of anna"}); err == nil {
		t.Error("the same name twice")
	}
	if _, err := s.Device(ctx, DeviceArgs{Name: "x\nPostUp = id"}); err == nil {
		t.Error("a name with a line break")
	}
	if d, err = s.Device(ctx, DeviceArgs{Name: "Phone of Anna", Renew: true}); err != nil || !strings.Contains(d.Conf, "10.91.7.2/32") || strings.Contains(conf(), deviceKey) {
		t.Errorf("renew: %v\n%s", err, conf())
	}
	if d, err = s.Device(ctx, DeviceArgs{Name: "Laptop"}); err != nil || !strings.Contains(d.Conf, "10.91.7.3/32") {
		t.Errorf("second device: %v", err)
	}
	if err := s.Remove(ctx, "Phone of Anna"); err != nil || strings.Contains(conf(), "Anna") || !strings.Contains(conf(), "Laptop") {
		t.Errorf("remove: %v\n%s", err, conf())
	}

	// Only the NAS: no forwarding, and the NAS at both its addresses.
	if err := s.Set(ctx, ServerArgs{Endpoint: "2001:db8::1", Port: 443, Reach: "nas", LAN: []string{"192.168.1.0/24"}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(conf(), "ip_forward") || strings.Contains(conf(), "MASQUERADE") || !strings.Contains(conf(), "! --ctstate DNAT -j DROP\n") {
		t.Errorf("reach nas:\n%s", conf())
	}
	if d, _ = s.Device(ctx, DeviceArgs{Name: "Laptop", Renew: true}); !strings.Contains(d.Conf, "AllowedIPs = 10.91.7.1/32, 192.168.1.35/32\n") || !strings.Contains(d.Conf, "Endpoint = [2001:db8::1]:443\n") {
		t.Errorf("reach nas, device:\n%s", d.Conf)
	}

	// The tunnels of the NAS as a client know nothing of it.
	if l, err := s.M.List(ctx); err != nil || len(l.Tunnels) != 1 || l.Tunnels[0].Name != "vpn" {
		t.Errorf("%+v %v", l.Tunnels, err)
	}
	if err := s.M.Delete(ctx, serverName); err == nil {
		t.Error("the server deleted as a tunnel")
	}
}

func TestServerRefuses(t *testing.T) {
	s, f := testServer(t)
	good := func() ServerArgs {
		return ServerArgs{Endpoint: "home.example.com", Port: 51820, Reach: "lan", LAN: []string{"192.168.1.0/24"}}
	}
	for name, change := range map[string]func(*ServerArgs){
		"a port in the name":         func(a *ServerArgs) { a.Endpoint = "home.example.com:51820" },
		"a command in the name":      func(a *ServerArgs) { a.Endpoint = "a;id" },
		"no name":                    func(a *ServerArgs) { a.Endpoint = "" },
		"port 0":                     func(a *ServerArgs) { a.Port = 0 },
		"a port in use":              func(a *ServerArgs) { a.Port = 53 },
		"no network":                 func(a *ServerArgs) { a.LAN = nil },
		"a command for a network":    func(a *ServerArgs) { a.LAN = []string{"192.168.1.0/24; id"} },
		"everything as the network":  func(a *ServerArgs) { a.LAN = []string{"0.0.0.0/0"} },
		"the VPN's own network":      func(a *ServerArgs) { a.LAN = []string{"10.0.0.0/8"} },
		"an unknown reach":           func(a *ServerArgs) { a.Reach = "all" },
		"a DNS server out of reach":  func(a *ServerArgs) { a.DNS = []string{"192.168.9.1"} },
		"DNS at home, only the NAS":  func(a *ServerArgs) { a.Reach, a.DNS = "nas", []string{"192.168.1.1"} },
		"a name for the DNS server":  func(a *ServerArgs) { a.DNS = []string{"dns.example.com"} },
		"a line break in the server": func(a *ServerArgs) { a.Endpoint = "home.example.com\nPostUp = id" },
	} {
		a := good()
		change(&a)
		if err := s.Set(context.Background(), a); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if exists(s.File) || exists(s.M.file(serverName)) {
		t.Errorf("a refused setting was written; calls %v", f.calls)
	}
}
