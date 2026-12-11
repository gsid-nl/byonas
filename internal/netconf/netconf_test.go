package netconf

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const mac = "74:56:3c:52:e5:15"

func TestNetworkdReading(t *testing.T) {
	// The shape of a NAS that gets a fixed address from its router.
	nas := "# The NAS port.\n[Match]\nMACAddress=74:56:3C:52:E5:15\n\n[Link]\nMTUBytes=9000\n\n[Network]\nDHCP=yes\n"
	c, why := fromNetworkd(nas, "enp1s0", mac)
	if why != "" || c.IPv4.Mode != "dhcp" || c.IPv6.Mode != "auto" || c.MTU != 9000 {
		t.Errorf("nas: %+v, why %q", c, why)
	}
	static := "[Match]\nName=enp1s0\n\n[Network]\nAddress=192.168.1.10/24\nGateway=192.168.1.1\nDNS=192.168.1.1 1.1.1.1\nAddress=2001:db8::10/64\nIPv6AcceptRA=no\n\n[Route]\nGateway=2001:db8::1\n"
	c, why = fromNetworkd(static, "enp1s0", mac)
	want := Config{Interface: "enp1s0", IPv4: Family{Mode: "static", Addresses: []string{"192.168.1.10/24"}, Gateway: "192.168.1.1"},
		IPv6: Family{Mode: "static", Addresses: []string{"2001:db8::10/64"}, Gateway: "2001:db8::1"}, DNS: []string{"192.168.1.1", "1.1.1.1"}}
	if why != "" || !reflect.DeepEqual(c, want) {
		t.Errorf("static: %+v, why %q", c, why)
	}
	for name, text := range map[string]string{
		"glob":          "[Match]\nName=en* eth*\n\n[Network]\nDHCP=yes\n",
		"other mac":     "[Match]\nMACAddress=00:11:22:33:44:55\n\n[Network]\nDHCP=yes\n",
		"unknown key":   "[Match]\nName=enp1s0\n\n[Network]\nDHCP=yes\nVLAN=vlan10\n",
		"dhcp section":  "[Match]\nName=enp1s0\n\n[Network]\nDHCP=yes\n\n[DHCPv4]\nUseDNS=no\n",
		"comment":       "[Match]\nName=enp1s0\n# why\n[Network]\nDHCP=yes\n",
		"route":         "[Match]\nName=enp1s0\n\n[Network]\nAddress=10.0.0.2/24\n\n[Route]\nDestination=10.1.0.0/16\nGateway=10.0.0.1\n",
		"v6 static+ra":  "[Match]\nName=enp1s0\n\n[Network]\nDHCP=ipv4\nAddress=2001:db8::10/64\n",
		"two v4 gws":    "[Match]\nName=enp1s0\n\n[Network]\nAddress=10.0.0.2/24\nGateway=10.0.0.1\nGateway=10.0.0.3\n",
		"no match":      "[Network]\nDHCP=yes\n",
		"dhcp and addr": "[Match]\nName=enp1s0\n\n[Network]\nDHCP=yes\nAddress=10.0.0.2/24\n",
	} {
		if _, why := fromNetworkd(text, "enp1s0", mac); why == "" {
			t.Errorf("%s: editable", name)
		}
	}
}

func TestNetworkdWritesBack(t *testing.T) {
	for _, c := range []Config{
		{Interface: "enp1s0", IPv4: Family{Mode: "dhcp", Addresses: []string{}}, IPv6: Family{Mode: "auto", Addresses: []string{}}, DNS: []string{}, MTU: 9000},
		{Interface: "enp1s0", IPv4: Family{Mode: "static", Addresses: []string{"192.168.1.10/24"}, Gateway: "192.168.1.1"},
			IPv6: Family{Mode: "off", Addresses: []string{}}, DNS: []string{"9.9.9.9"}},
		{Interface: "enp1s0", IPv4: Family{Mode: "off", Addresses: []string{}},
			IPv6: Family{Mode: "static", Addresses: []string{"2001:db8::10/64", "fd00::10/64"}, Gateway: "fe80::1"}, DNS: []string{}},
	} {
		text := toNetworkd(c, []keyValue{{"MACAddress", mac}}, []string{"# kept"})
		got, why := fromNetworkd(text, "enp1s0", mac)
		if why != "" || !reflect.DeepEqual(got, c) {
			t.Errorf("read back:\n%s\ngot %+v (%s)\nwant %+v", text, got, why, c)
		}
		if !strings.HasPrefix(text, "# kept\n\n[Match]\nMACAddress="+mac+"\n") {
			t.Errorf("header or match not kept:\n%s", text)
		}
	}
}

func TestCheck(t *testing.T) {
	ok := Config{Interface: "enp1s0", IPv4: Family{Mode: "static", Addresses: []string{"192.168.1.10/24"}, Gateway: "192.168.1.1"}, IPv6: Family{Mode: "auto"}}
	if err := check(ok); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(c *Config){
		"bad name":          func(c *Config) { c.Interface = "en p1" },
		"no prefix":         func(c *Config) { c.IPv4.Addresses = []string{"192.168.1.10"} },
		"host prefix":       func(c *Config) { c.IPv4.Addresses = []string{"192.168.1.10/32"} },
		"v6 in v4":          func(c *Config) { c.IPv4.Addresses = []string{"2001:db8::1/64"} },
		"gateway elsewhere": func(c *Config) { c.IPv4.Gateway = "10.0.0.1" },
		"gateway on dhcp":   func(c *Config) { c.IPv4 = Family{Mode: "dhcp", Gateway: "192.168.1.1"} },
		"both off":          func(c *Config) { c.IPv4, c.IPv6 = Family{Mode: "off"}, Family{Mode: "off"} },
		"v4 auto":           func(c *Config) { c.IPv4 = Family{Mode: "auto"} },
		"bad dns":           func(c *Config) { c.DNS = []string{"dns.example"} },
		"mtu":               func(c *Config) { c.MTU = 100 },
	} {
		c := ok
		c.IPv4.Addresses = slices.Clone(ok.IPv4.Addresses)
		change(&c)
		if err := check(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

type fake struct {
	calls []string
	links string
}

func (f *fake) run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	switch name {
	case "networkctl":
		return []byte(f.links), nil
	case "nmcli":
		return nil, os.ErrNotExist
	}
	return nil, nil
}

func TestChangeConfirmUndo(t *testing.T) {
	dir := t.TempDir()
	f := &fake{links: `{"Interfaces":[{"Name":"enp0s6","Type":"ether","AdministrativeState":"unmanaged","HardwareAddress":[82,84,0,18,52,87]},` +
		`{"Name":"enp0s2","Type":"ether","AdministrativeState":"configured","NetworkFile":"/run/systemd/network/10-netplan-enp0s2.network","HardwareAddress":[82,84,0,18,52,86]},` +
		`{"Name":"docker0","Type":"bridge"}]}`}
	m := &Manager{NetworkDir: filepath.Join(dir, "network"), StateDir: filepath.Join(dir, "state"), Interfaces: filepath.Join(dir, "interfaces"),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Delay: 2 * time.Second, Window: 2 * time.Minute, run: f.run,
		now: func() time.Time { return time.Unix(1000, 0) }}
	st, err := m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Configs) != 2 || !st.Configs[0].Editable || st.Configs[1].Stack != "netplan" || st.Configs[1].Editable {
		t.Fatalf("configs %+v", st.Configs)
	}
	set := func(a SetArgs) (SetResult, error) {
		raw, _ := json.Marshal(a)
		r, err := m.HandleSet(context.Background(), raw)
		if err != nil {
			return SetResult{}, err
		}
		return r.(SetResult), nil
	}
	static := SetArgs{Interface: "enp0s6", IPv4: Family{Mode: "static", Addresses: []string{"10.0.3.20/24"}, Gateway: "10.0.3.2"}, IPv6: Family{Mode: "off"}}
	if _, err := set(SetArgs{Interface: "enp0s2", IPv4: Family{Mode: "dhcp"}, IPv6: Family{Mode: "auto"}}); err == nil {
		t.Error("the netplan interface was changed")
	}
	res, err := set(static)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(m.NetworkDir, "10-byonas-enp0s6.network")
	if b, _ := os.ReadFile(file); !strings.Contains(string(b), "Address=10.0.3.20/24\nGateway=10.0.3.2\n") {
		t.Errorf("file:\n%s", b)
	}
	if res.Token == "" || res.Deadline != 1120 {
		t.Errorf("result %+v", res)
	}
	joined := strings.Join(f.calls, "\n")
	for _, want := range []string{
		"systemd-run --unit=byonas-net-rollback --on-active=120s",
		"systemd-run --unit=byonas-net-apply --on-active=2000ms --timer-property=AccuracySec=100ms --collect --quiet /bin/sh -c networkctl reload && networkctl reconfigure enp0s6",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("no %q in\n%s", want, joined)
		}
	}
	restore, _ := os.ReadFile(filepath.Join(m.StateDir, "pending", "restore.sh"))
	if !strings.Contains(string(restore), "rm -f '"+file+"'\n") || !strings.Contains(string(restore), "ip address flush dev enp0s6 scope global") {
		t.Errorf("restore.sh:\n%s", restore)
	}
	if p := m.pending(); p == nil || p.Interface != "enp0s6" {
		t.Errorf("pending %+v", p)
	}
	if _, err := set(static); err == nil {
		t.Error("a second change while one waits")
	}
	confirm := func(tok string) error {
		raw, _ := json.Marshal(TokenArgs{Token: tok})
		_, err := m.HandleConfirm(context.Background(), raw)
		return err
	}
	if confirm("wrong") == nil {
		t.Error("a wrong token confirmed")
	}
	if err := confirm(res.Token); err != nil || m.pending() != nil {
		t.Errorf("confirm: %v, pending %+v", err, m.pending())
	}
	if confirm(res.Token) == nil {
		t.Error("confirmed twice")
	}
	// The file is there now: a change of it keeps the old for the rollback.
	if _, err := set(SetArgs{Interface: "enp0s6", IPv4: Family{Mode: "dhcp"}, IPv6: Family{Mode: "auto"}}); err != nil {
		t.Fatal(err)
	}
	restore, _ = os.ReadFile(filepath.Join(m.StateDir, "pending", "restore.sh"))
	if !strings.Contains(string(restore), "cat '") || strings.Contains(string(restore), "flush") {
		t.Errorf("restore.sh of an existing file:\n%s", restore)
	}
	if _, err := m.HandleUndo(context.Background(), json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(f.calls, "\n"), "/bin/sh "+filepath.Join(m.StateDir, "pending", "restore.sh")) {
		t.Errorf("undo did not run restore.sh: %v", f.calls)
	}
}

func TestOtherStack(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "interfaces"), []byte("auto lo\niface lo inet loopback\n\nallow-hotplug eno1\niface eno1 inet dhcp\n"), 0o644)
	m := &Manager{Interfaces: filepath.Join(dir, "interfaces"), run: (&fake{}).run}
	if s, _ := m.otherStack("eno1"); s != "ifupdown" {
		t.Errorf("eno1: %q", s)
	}
	if s, _ := m.otherStack("eno2"); s != "" {
		t.Errorf("eno2: %q", s)
	}
}
