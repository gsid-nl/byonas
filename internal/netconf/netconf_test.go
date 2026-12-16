package netconf

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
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
		"bridge port":   "[Match]\nName=enp1s0\n\n[Network]\nBridge=br0\n",
		"route metric":  "[Match]\nName=enp1s0\n\n[Network]\nAddress=10.0.0.2/24\n\n[Route]\nGateway=10.0.0.1\nMetric=50\n",
		"policy rule":   "[Match]\nName=enp1s0\n\n[Network]\nDHCP=yes\n\n[RoutingPolicyRule]\nTable=10\n",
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
		text := toNetworkd(c, []keyValue{{"MACAddress", mac}}, []string{"# kept"}, nil)
		got, why := fromNetworkd(text, "enp1s0", mac)
		if why != "" || !reflect.DeepEqual(got, c) {
			t.Errorf("read back:\n%s\ngot %+v (%s)\nwant %+v", text, got, why, c)
		}
		if !strings.HasPrefix(text, "# kept\n\n[Match]\nMACAddress="+mac+"\n") {
			t.Errorf("header or match not kept:\n%s", text)
		}
	}
}

// TestNetworkdKeeps: the NAS's own file, with DHCP settings byonas does not
// handle, can be changed; they stay as they were.
func TestNetworkdKeeps(t *testing.T) {
	nas := "[Match]\nMACAddress=74:56:3c:52:e5:15\n\n[Link]\nMTUBytes=9000\nRequiredForOnline=routable\n\n[Network]\nDHCP=yes\nIPv6AcceptRA=yes\nLLMNR=no\n\n[DHCPv4]\nClientIdentifier=mac\nUseDNS=no\n\n[IPv6AcceptRA]\nUseDNS=no\n"
	c, why := fromNetworkd(nas, "enp5s0", mac)
	want := []string{"[Link] RequiredForOnline=routable", "[Network] LLMNR=no", "[DHCPv4] ClientIdentifier=mac", "[DHCPv4] UseDNS=no", "[IPv6AcceptRA] UseDNS=no"}
	if why != "" || c.IPv4.Mode != "dhcp" || c.MTU != 9000 || !slices.Equal(c.Kept, want) {
		t.Fatalf("read: %+v, why %q", c, why)
	}
	c.IPv4 = Family{Mode: "static", Addresses: []string{"192.168.1.35/24"}, Gateway: "192.168.1.1"}
	c.DNS = []string{"1.1.1.1"}
	text := toNetworkd(c, matchOf(nas), nil, keptOf(nas))
	wantText := "[Match]\nMACAddress=74:56:3c:52:e5:15\n\n[Link]\nMTUBytes=9000\nRequiredForOnline=routable\n\n" +
		"[Network]\nAddress=192.168.1.35/24\nGateway=192.168.1.1\nDNS=1.1.1.1\nLLMNR=no\n\n[DHCPv4]\nClientIdentifier=mac\nUseDNS=no\n\n[IPv6AcceptRA]\nUseDNS=no\n"
	if text != wantText {
		t.Errorf("written:\n%s\nwant:\n%s", text, wantText)
	}
	if got, why := fromNetworkd(text, "enp5s0", mac); why != "" || got.IPv4.Mode != "static" || !slices.Equal(got.Kept, want) {
		t.Errorf("read back: %+v, why %q", got, why)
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
		"systemd-run --unit=byonas-net-rollback-cre66i9s --on-active=120s",
		"systemd-run --unit=byonas-net-apply-cre66i9s --on-active=2000ms --timer-property=AccuracySec=100ms --property=KillMode=process --collect --quiet /bin/sh -c exec >",
		"\nnetworkctl reload && networkctl reconfigure enp0s6\necho $? >",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("no %q in\n%s", want, joined)
		}
	}
	restore, _ := os.ReadFile(filepath.Join(m.StateDir, "pending", "restore.sh"))
	if !strings.Contains(string(restore), "rm -f '"+file+"'\n") || !strings.Contains(string(restore), "ip address flush dev enp0s6 scope global") {
		t.Errorf("restore.sh:\n%s", restore)
	}
	if p := m.pending(); p == nil || p.Interface != "enp0s6" || p.Failed != "" {
		t.Errorf("pending %+v", p)
	}
	if err := (func() error {
		raw, _ := json.Marshal(TokenArgs{Token: res.Token})
		_, err := m.HandleConfirm(context.Background(), raw)
		return err
	})(); err == nil {
		t.Error("confirmed before the change was loaded")
	}
	os.WriteFile(filepath.Join(m.StateDir, "pending", "apply.status"), []byte("1\n"), 0o600)
	os.WriteFile(filepath.Join(m.StateDir, "pending", "apply.log"), []byte("a\nb\nc\nd\nFailed to reconfigure\n"), 0o600)
	if p := m.pending(); p == nil || p.Failed != "b\nc\nd\nFailed to reconfigure" {
		t.Errorf("failed load: %+v", p)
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
	if confirm(res.Token) == nil {
		t.Error("confirmed after a failed load")
	}
	os.WriteFile(filepath.Join(m.StateDir, "pending", "apply.status"), []byte("0\n"), 0o600)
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
	if !strings.Contains(string(restore), "install -m 0644 '") || strings.Contains(string(restore), "flush") {
		t.Errorf("restore.sh of an existing file:\n%s", restore)
	}
	if _, err := m.HandleUndo(context.Background(), json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(f.calls, "\n"), "/bin/sh "+filepath.Join(m.StateDir, "pending", "restore.sh")) {
		t.Errorf("undo did not run restore.sh: %v", f.calls)
	}
}

// The installer's files: a fixed address with its dns comment, and DHCP
// with an autoconfigured IPv6 stanza.
const installerStatic = `# This file describes the network interfaces available on your system
# and how to activate them. For more information, see interfaces(5).

source /etc/network/interfaces.d/*

# The loopback network interface
auto lo
iface lo inet loopback

# The primary network interface
allow-hotplug eno1
iface eno1 inet static
	address 192.168.1.10/24
	gateway 192.168.1.1
	# dns-* options are implemented by the resolvconf package, if installed
	dns-nameservers 192.168.1.1
	dns-search home.example
`

const installerDHCP = `auto lo
iface lo inet loopback

# The primary network interface
allow-hotplug eno1
iface eno1 inet dhcp
# This is an autoconfigured IPv6 interface
iface eno1 inet6 auto
`

func TestIfupdownReading(t *testing.T) {
	c, why := fromIfupdown(parseIfupdown("i", installerStatic, "eno1"), "eno1")
	want := Config{Interface: "eno1", IPv4: Family{Mode: "static", Addresses: []string{"192.168.1.10/24"}, Gateway: "192.168.1.1"},
		IPv6: Family{Mode: "auto", Addresses: []string{}}, DNS: []string{"192.168.1.1"}}
	if why != "" || !reflect.DeepEqual(c, want) {
		t.Errorf("static: %+v, why %q", c, why)
	}
	c, why = fromIfupdown(parseIfupdown("i", installerDHCP, "eno1"), "eno1")
	if why != "" || c.IPv4.Mode != "dhcp" || c.IPv6.Mode != "auto" {
		t.Errorf("dhcp: %+v, why %q", c, why)
	}
	old := "iface eno1 inet static\n    address 10.0.0.2\n    netmask 255.255.255.0\n    mtu 9000\n"
	if c, why := fromIfupdown(parseIfupdown("i", old, "eno1"), "eno1"); why != "" || c.IPv4.Addresses[0] != "10.0.0.2/24" || c.MTU != 9000 {
		t.Errorf("netmask: %+v, why %q", c, why)
	}
	for name, text := range map[string]string{
		"bridge":       "iface eno1 inet dhcp\n\tbridge_ports eno2\n",
		"hook":         "iface eno1 inet static\n\taddress 10.0.0.2/24\n\tpost-up ip route add 10.1.0.0/16 via 10.0.0.9\n",
		"manual":       "iface eno1 inet manual\n",
		"two inet":     "iface eno1 inet dhcp\niface eno1 inet static\n\taddress 10.0.0.2/24\n",
		"no prefix":    "iface eno1 inet static\n\taddress 10.0.0.2\n",
		"continuation": "iface eno1 inet static\n\taddress 10.0.0.2/24 \\\n\tgateway 10.0.0.1\n",
		"mapping":      "mapping eno1\n\tscript /usr/local/bin/pick\niface eno1 inet dhcp\n",
		"only auto":    "auto eno1\n",
		"dhcpv6":       "iface eno1 inet dhcp\niface eno1 inet6 dhcp\n",
	} {
		if _, why := fromIfupdown(parseIfupdown("i", text, "eno1"), "eno1"); why == "" {
			t.Errorf("%s: editable", name)
		}
	}
	if f := parseIfupdown("i", installerStatic, "eno2"); f.mentions() {
		t.Errorf("eno2 is in it: %+v", f)
	}
}

func TestIfupdownWritesBack(t *testing.T) {
	f := parseIfupdown("i", installerStatic, "eno1")
	dhcp := Config{Interface: "eno1", IPv4: Family{Mode: "dhcp", Addresses: []string{}}, IPv6: Family{Mode: "auto", Addresses: []string{}}, DNS: []string{"9.9.9.9"}}
	text := toIfupdown(f, dhcp, "allow-hotplug", nil)
	wantText := strings.Replace(installerStatic, `iface eno1 inet static
	address 192.168.1.10/24
	gateway 192.168.1.1
	# dns-* options are implemented by the resolvconf package, if installed
	dns-nameservers 192.168.1.1
`, `iface eno1 inet dhcp
	# dns-* options are implemented by the resolvconf package, if installed
	dns-nameservers 9.9.9.9
`, 1)
	if text != wantText {
		t.Errorf("static to dhcp:\n%s", text)
	}
	for _, c := range []Config{
		dhcp,
		{Interface: "eno1", IPv4: Family{Mode: "static", Addresses: []string{"192.168.1.20/24", "192.168.1.21/24"}, Gateway: "192.168.1.1"},
			IPv6: Family{Mode: "static", Addresses: []string{"2001:db8::20/64"}, Gateway: "fe80::1"}, DNS: []string{"192.168.1.1"}, MTU: 9000},
		{Interface: "eno1", IPv4: Family{Mode: "off", Addresses: []string{}}, IPv6: Family{Mode: "auto", Addresses: []string{}}, DNS: []string{"2001:db8::53"}},
	} {
		for _, start := range []string{installerStatic, installerDHCP} {
			text := toIfupdown(parseIfupdown("i", start, "eno1"), c, "allow-hotplug", nil)
			got, why := fromIfupdown(parseIfupdown("i", text, "eno1"), "eno1")
			if why != "" || !reflect.DeepEqual(got, c) {
				t.Errorf("read back:\n%s\ngot %+v (%s)\nwant %+v", text, got, why, c)
			}
			if !strings.Contains(text, "iface lo inet loopback\n") || strings.Count(text, "allow-hotplug eno1") != 1 {
				t.Errorf("the rest of the file changed:\n%s", text)
			}
		}
	}
	// The DHCP file keeps its IPv6 stanza where it was.
	if text := toIfupdown(parseIfupdown("i", installerDHCP, "eno1"), dhcp, "allow-hotplug", nil); !strings.HasSuffix(text,
		"iface eno1 inet dhcp\n\tdns-nameservers 9.9.9.9\n# This is an autoconfigured IPv6 interface\niface eno1 inet6 auto\n") {
		t.Errorf("dhcp:\n%s", text)
	}
	// A port nothing named before comes at the end, raised at boot.
	text = toIfupdown(parseIfupdown("i", installerDHCP+"\n\n", "eno2"), Config{Interface: "eno2", IPv4: Family{Mode: "static", Addresses: []string{"10.0.0.2/24"}},
		IPv6: Family{Mode: "auto"}}, "allow-hotplug", nil)
	if !strings.HasSuffix(text, "iface eno1 inet6 auto\n\nallow-hotplug eno2\niface eno2 inet static\n\taddress 10.0.0.2/24\n") {
		t.Errorf("new port:\n%s", text)
	}
	// A stanza without an auto line gets one.
	eno3 := dhcp
	eno3.Interface = "eno3"
	text = toIfupdown(parseIfupdown("i", "iface eno3 inet dhcp\n", "eno3"), eno3, "allow-hotplug", nil)
	if !strings.HasPrefix(text, "allow-hotplug eno3\niface eno3 inet dhcp\n") {
		t.Errorf("unmarked:\n%s", text)
	}
	for name, c := range map[string]Config{
		"v6 off":   {IPv4: Family{Mode: "dhcp"}, IPv6: Family{Mode: "off"}},
		"dhcp mtu": {IPv4: Family{Mode: "dhcp"}, IPv6: Family{Mode: "auto"}, MTU: 9000},
	} {
		if checkIfupdown(c) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestIfupdownChange(t *testing.T) {
	dir := t.TempDir()
	ifaces := filepath.Join(dir, "interfaces")
	os.WriteFile(ifaces, []byte("source /etc/network/interfaces.d/*\n\nauto lo\niface lo inet loopback\n\nallow-hotplug enp0s7\niface enp0s7 inet dhcp\n"), 0o644)
	f := &fake{links: `{"Interfaces":[{"Name":"enp0s7","Type":"ether","AdministrativeState":"unmanaged","HardwareAddress":[82,84,0,18,52,88]}]}`}
	m := &Manager{NetworkDir: filepath.Join(dir, "network"), StateDir: filepath.Join(dir, "state"), Interfaces: ifaces, Ifup: filepath.Join(dir, "ifup"),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Delay: 2 * time.Second, Window: 2 * time.Minute, run: f.run,
		now: func() time.Time { return time.Unix(1000, 0) }}
	st, err := m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if c := st.Configs[0]; c.Stack != "ifupdown" || c.Writer != "ifupdown" || !c.Editable || c.IPv4.Mode != "dhcp" {
		t.Fatalf("config %+v", c)
	}
	set := func(a SetArgs) error {
		raw, _ := json.Marshal(a)
		_, err := m.HandleSet(context.Background(), raw)
		return err
	}
	if err := set(SetArgs{Interface: "enp0s7", IPv4: Family{Mode: "dhcp"}, IPv6: Family{Mode: "auto"}, DNS: []string{"9.9.9.9"}}); err == nil {
		t.Error("DNS servers without a hook that hands them on")
	}
	if err := set(SetArgs{Interface: "enp0s7", IPv4: Family{Mode: "static", Addresses: []string{"10.0.4.20/24"}, Gateway: "10.0.4.2"}, IPv6: Family{Mode: "auto"}}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(ifaces); !strings.HasSuffix(string(b), "allow-hotplug enp0s7\niface enp0s7 inet static\n\taddress 10.0.4.20/24\n\tgateway 10.0.4.2\n") {
		t.Errorf("interfaces:\n%s", b)
	}
	old := filepath.Join(m.StateDir, "pending", "old.0")
	if b, _ := os.ReadFile(old); !strings.Contains(string(b), "iface enp0s7 inet dhcp") {
		t.Errorf("old copy:\n%s", b)
	}
	if !strings.Contains(strings.Join(f.calls, "\n"), "\nifdown --force -i '"+old+"' enp0s7 2>/dev/null; ip address flush dev enp0s7 scope global; ifup enp0s7\n") {
		t.Errorf("apply: %v", f.calls)
	}
	restore, _ := os.ReadFile(filepath.Join(m.StateDir, "pending", "restore.sh"))
	if !strings.Contains(string(restore), "ifdown --force -i '"+filepath.Join(m.StateDir, "pending", "new.0")+"' enp0s7") {
		t.Errorf("restore.sh:\n%s", restore)
	}

	// Without networkd a new port goes to ifupdown, when it is installed.
	m2 := &Manager{Interfaces: ifaces, Ifup: filepath.Join(dir, "ifup"), run: (&fake{}).run}
	if c := m2.config(link{Name: "eno9", noNetworkd: true}); c.Editable {
		t.Errorf("no ifup, but editable: %+v", c)
	}
	os.WriteFile(m2.Ifup, nil, 0o755)
	if c := m2.config(link{Name: "eno9", noNetworkd: true}); !c.Editable || c.Writer != "ifupdown" || c.NewFile != ifaces {
		t.Errorf("new port: %+v", c)
	}
}

const cloudInit = `# This file is generated from information provided by the datasource.  Changes
# to it will not persist across an instance reboot.
network:
  version: 2
  ethernets:
    enp0s2:
      match:
        macaddress: "52:54:00:12:34:56"
      dhcp4: true
      dhcp6: true
      set-name: "enp0s2"
`

const subiquity = `# This is the network config written by 'subiquity'
network:
  ethernets:
    enp1s0:
      addresses:
      - 192.168.1.10/24
      nameservers:
        addresses:
        - 192.168.1.1
        search: [home.example]
      routes:
      - to: default
        via: 192.168.1.1
  version: 2
`

func entry(t *testing.T, text, id string) (*yaml.Node, *yaml.Node) {
	t.Helper()
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatal(err)
	}
	return &doc, ethernet(&doc, id)
}

func TestNetplanReading(t *testing.T) {
	_, n := entry(t, cloudInit, "enp0s2")
	if c, why := fromNetplan(n, "enp0s2"); why != "" || c.IPv4.Mode != "dhcp" || c.IPv6.Mode != "auto" {
		t.Errorf("cloud-init: %+v, why %q", c, why)
	}
	_, n = entry(t, subiquity, "enp1s0")
	want := Config{Interface: "enp1s0", IPv4: Family{Mode: "static", Addresses: []string{"192.168.1.10/24"}, Gateway: "192.168.1.1"},
		IPv6: Family{Mode: "auto", Addresses: []string{}}, DNS: []string{"192.168.1.1"}}
	if c, why := fromNetplan(n, "enp1s0"); why != "" || !reflect.DeepEqual(c, want) {
		t.Errorf("subiquity: %+v, why %q", c, why)
	}
	for name, body := range map[string]string{
		"metric":       "addresses: [10.0.0.2/24]\nroutes:\n- to: default\n  via: 10.0.0.1\n  metric: 50",
		"other route":  "addresses: [10.0.0.2/24]\nroutes:\n- to: 10.1.0.0/16\n  via: 10.0.0.1",
		"two gateways": "addresses: [10.0.0.2/24]\ngateway4: 10.0.0.1\nroutes:\n- to: default\n  via: 10.0.0.3",
		"lifetime":     "addresses:\n- 10.0.0.2/24:\n    lifetime: 0",
		"dhcp+addr":    "dhcp4: true\naddresses: [10.0.0.2/24]",
		"v6 and ra":    "dhcp4: true\naddresses: [2001:db8::2/64]",
		"bond key":     "dhcp4: true\nvirtual-function-count: 2",
		"renderer":     "dhcp4: true\nrenderer: NetworkManager",
	} {
		lines := strings.ReplaceAll(body, "\n", "\n      ")
		_, n := entry(t, "network:\n  ethernets:\n    eno1:\n      "+lines+"\n", "eno1")
		_, why := fromNetplan(n, "eno1")
		if name == "renderer" {
			// The entry reads; netplanFile refuses it.
			continue
		}
		if why == "" {
			t.Errorf("%s: editable", name)
		}
	}
}

func TestNetplanWritesBack(t *testing.T) {
	for _, c := range []Config{
		{Interface: "x", IPv4: Family{Mode: "dhcp", Addresses: []string{}}, IPv6: Family{Mode: "auto", Addresses: []string{}}, DNS: []string{}, MTU: 9000},
		{Interface: "x", IPv4: Family{Mode: "static", Addresses: []string{"192.168.1.20/24"}, Gateway: "192.168.1.1"},
			IPv6: Family{Mode: "static", Addresses: []string{"2001:db8::20/64"}, Gateway: "fe80::1"}, DNS: []string{"9.9.9.9", "2001:db8::53"}},
		{Interface: "x", IPv4: Family{Mode: "static", Addresses: []string{"10.0.0.2/24"}}, IPv6: Family{Mode: "off", Addresses: []string{}}, DNS: []string{}},
	} {
		for _, start := range []struct{ text, id string }{{cloudInit, "enp0s2"}, {subiquity, "enp1s0"}} {
			doc, n := entry(t, start.text, start.id)
			toNetplan(n, c)
			b, err := encodeYAML(doc)
			if err != nil {
				t.Fatal(err)
			}
			_, n2 := entry(t, string(b), start.id)
			got, why := fromNetplan(n2, "x")
			if why != "" || !reflect.DeepEqual(got, c) {
				t.Errorf("read back:\n%s\ngot %+v (%s)\nwant %+v", b, got, why, c)
			}
			if !strings.HasPrefix(string(b), strings.SplitN(start.text, "\n", 2)[0]+"\n") {
				t.Errorf("header comment lost:\n%s", b)
			}
			if start.id == "enp0s2" && !strings.Contains(string(b), "macaddress: \"52:54:00:12:34:56\"") {
				t.Errorf("match lost:\n%s", b)
			}
			if start.id == "enp1s0" && !strings.Contains(string(b), "search: [home.example]") {
				t.Errorf("search lost:\n%s", b)
			}
		}
	}
}

func TestNetplanChange(t *testing.T) {
	dir := t.TempDir()
	dirs := []string{filepath.Join(dir, "lib"), filepath.Join(dir, "etc"), filepath.Join(dir, "run")}
	for _, d := range dirs {
		os.MkdirAll(d, 0o755)
	}
	file := filepath.Join(dirs[1], "50-cloud-init.yaml")
	os.WriteFile(file, []byte(cloudInit), 0o600)
	f := &fake{links: `{"Interfaces":[{"Name":"enp0s2","Type":"ether","AdministrativeState":"configured","NetworkFile":"/run/systemd/network/10-netplan-enp0s2.network","HardwareAddress":[82,84,0,18,52,86]}]}`}
	m := &Manager{NetworkDir: filepath.Join(dir, "network"), StateDir: filepath.Join(dir, "state"), Interfaces: filepath.Join(dir, "interfaces"), NetplanDirs: dirs,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Delay: 2 * time.Second, Window: 2 * time.Minute, run: f.run,
		now: func() time.Time { return time.Unix(1000, 0) }}
	st, err := m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if c := st.Configs[0]; c.Stack != "netplan" || c.Writer != "netplan" || !c.Editable || c.File != file {
		t.Fatalf("config %+v", c)
	}
	raw, _ := json.Marshal(SetArgs{Interface: "enp0s2", IPv4: Family{Mode: "static", Addresses: []string{"10.0.2.20/24"}, Gateway: "10.0.2.2"}, IPv6: Family{Mode: "auto"}})
	if _, err := m.HandleSet(context.Background(), raw); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(file)
	if !strings.Contains(string(b), "addresses: [10.0.2.20/24]") || strings.Contains(string(b), "dhcp4") || !strings.Contains(string(b), "dhcp6: true") {
		t.Errorf("file:\n%s", b)
	}
	joined := strings.Join(f.calls, "\n")
	for _, want := range []string{"netplan generate --root-dir ", "\nnetplan generate && networkctl reload && networkctl reconfigure enp0s2\n"} {
		if !strings.Contains(joined, want) {
			t.Errorf("no %q in\n%s", want, joined)
		}
	}
	m.undo(context.Background())

	// A second file for the same entry, or the file shadowed from /run:
	// byonas leaves it.
	os.WriteFile(filepath.Join(dirs[1], "90-more.yaml"), []byte("network:\n  ethernets:\n    enp0s2:\n      mtu: 9000\n"), 0o600)
	if c := m.netplanConfig("enp0s2", "", "enp0s2"); c.Editable {
		t.Errorf("two files: %+v", c)
	}
	os.Remove(filepath.Join(dirs[1], "90-more.yaml"))
	os.WriteFile(filepath.Join(dirs[2], "50-cloud-init.yaml"), []byte(cloudInit), 0o600)
	if c := m.netplanConfig("enp0s2", "", "enp0s2"); c.Editable {
		t.Errorf("shadowed by /run: %+v", c)
	}
}

// TestRecover: the machine restarted, or byonasd did, while a change waited
// for its confirmation.
func TestRecover(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "network", "10-byonas-enp0s6.network")
	state := filepath.Join(dir, "state")
	// restore.sh runs for real, with programs that do nothing.
	bin := filepath.Join(dir, "bin")
	os.MkdirAll(bin, 0o755)
	for _, p := range []string{"networkctl", "systemctl", "ip"} {
		os.WriteFile(filepath.Join(bin, p), []byte("#!/bin/sh\n"), 0o755)
	}
	timer := "inactive\n" // as after a restart of the machine: timers made by systemd-run are gone
	m := &Manager{NetworkDir: filepath.Dir(file), StateDir: state, Interfaces: filepath.Join(dir, "interfaces"),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Delay: 2 * time.Second, Window: 2 * time.Minute, now: time.Now,
		run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			switch {
			case name == "/bin/sh":
				c := exec.CommandContext(ctx, name, args...)
				c.Env = []string{"PATH=" + bin + ":/usr/bin:/bin"}
				return c.CombinedOutput()
			case name == "systemctl" && args[0] == "is-active":
				return []byte(timer), nil
			}
			return nil, nil
		}}
	ctx := context.Background()
	m.Recover(ctx) // nothing waits
	const old = "[Match]\nName=enp0s6\n\n[Network]\nDHCP=yes\n"
	os.MkdirAll(filepath.Dir(file), 0o755)
	change := func() SetResult {
		t.Helper()
		if err := os.WriteFile(file, []byte(old), 0o640); err != nil {
			t.Fatal(err)
		}
		r, err := m.change(ctx, oneFile("enp0s6", file, []byte("wrong"), 0, "true", []string{"networkctl reload"}))
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(file); string(b) != "wrong" {
			t.Fatalf("not changed: %q", b)
		}
		return r
	}

	change()
	timer = "active\n" // only byonasd restarted: the timer takes care of it
	m.Recover(ctx)
	if b, _ := os.ReadFile(file); string(b) != "wrong" || m.pending() == nil {
		t.Errorf("taken back while the timer still runs: %q", b)
	}
	timer = "inactive\n"
	m.Recover(ctx)
	b, err := os.ReadFile(file)
	fi, _ := os.Stat(file)
	if err != nil || string(b) != old || fi.Mode().Perm() != 0o640 || m.pending() != nil {
		t.Errorf("after a restart: %q %v %v, pending %v", b, err, fi.Mode(), m.pending())
	}

	// A change that was confirmed stays, also after a restart.
	r := change()
	os.WriteFile(filepath.Join(state, "pending", "apply.status"), []byte("0\n"), 0o600)
	if err := m.confirm(ctx, r.Token); err != nil {
		t.Fatal(err)
	}
	m.Recover(ctx)
	if b, _ := os.ReadFile(file); string(b) != "wrong" {
		t.Errorf("a confirmed change was taken back: %q", b)
	}
}
