package netconf

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

func testManager(dir string, f *fake) *Manager {
	return &Manager{NetworkDir: filepath.Join(dir, "network"), StateDir: filepath.Join(dir, "state"), Interfaces: filepath.Join(dir, "interfaces"),
		Ifup: filepath.Join(dir, "ifup"), NetplanDirs: []string{filepath.Join(dir, "lib"), filepath.Join(dir, "etc"), filepath.Join(dir, "run")},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Delay: 2 * time.Second, Window: 2 * time.Minute, run: f.run,
		now: func() time.Time { return time.Unix(1000, 0) }}
}

func call(m *Manager, h func(*Manager) func(context.Context, json.RawMessage) (any, error), args any) error {
	raw, _ := json.Marshal(args)
	_, err := h(m)(context.Background(), raw)
	return err
}

func bondH(m *Manager) func(context.Context, json.RawMessage) (any, error)   { return m.HandleBond }
func unbondH(m *Manager) func(context.Context, json.RawMessage) (any, error) { return m.HandleUnbond }

var dhcpBond = BondArgs{Name: "bond0", Mode: "active-backup", Ports: []string{"enp0s6", "enp0s7"}, IPv4: Family{Mode: "dhcp"}, IPv6: Family{Mode: "auto"}}

func TestNetdev(t *testing.T) {
	text := toNetdev("bond0", mac, "802.3ad", []string{"# kept"})
	name, mode, why := fromNetdev(text)
	if name != "bond0" || mode != "802.3ad" || why != "" || !strings.Contains(text, "MIIMonitorSec=100ms\nLACPTransmitRate=fast\nTransmitHashPolicy=layer3+4\n") {
		t.Errorf("%s: %s %s %q", text, name, mode, why)
	}
	if _, _, why := fromNetdev("[NetDev]\nName=bond0\nKind=bond\n\n[Bond]\nARPIntervalSec=1s\n"); why == "" {
		t.Error("an ARP monitor is editable")
	}
	if c, why := fromNetworkd(toBondPort("enp0s6", "bond0", nil, nil), "enp0s6", mac); c.Master != "bond0" || why != "" {
		t.Errorf("port: %+v %q", c, why)
	}
}

func TestNetworkdBond(t *testing.T) {
	dir := t.TempDir()
	ports := `{"Name":"enp0s6","Type":"ether","AdministrativeState":"unmanaged","HardwareAddress":[82,84,0,18,52,87]},` +
		`{"Name":"enp0s7","Type":"ether","AdministrativeState":"unmanaged","HardwareAddress":[82,84,0,18,52,88]}`
	f := &fake{links: `{"Interfaces":[` + ports + `]}`}
	m := testManager(dir, f)
	if err := call(m, bondH, dhcpBond); err != nil {
		t.Fatal(err)
	}
	read := func(name string) string { b, _ := os.ReadFile(filepath.Join(m.NetworkDir, name)); return string(b) }
	if nd := read("10-byonas-bond0.netdev"); !strings.Contains(nd, "Kind=bond\nMACAddress=52:54:00:12:34:57\n\n[Bond]\nMode=active-backup\n") {
		t.Errorf("netdev:\n%s", nd)
	}
	if !strings.Contains(read("10-byonas-bond0.network"), "Name=bond0\n\n[Network]\nDHCP=ipv4\n") || !strings.Contains(read("10-byonas-enp0s7.network"), "[Network]\nBond=bond0\n") {
		t.Errorf("network files:\n%s\n%s", read("10-byonas-bond0.network"), read("10-byonas-enp0s7.network"))
	}
	if !strings.Contains(strings.Join(f.calls, "\n"), "\nip link delete bond0 2>/dev/null && sleep 1; networkctl reload && networkctl reconfigure enp0s6 enp0s7 && { ip link show bond0") {
		t.Errorf("calls:\n%s", strings.Join(f.calls, "\n"))
	}
	os.RemoveAll(m.dir()) // as confirmed

	// networkd has made the bond.
	nw := filepath.Join(m.NetworkDir, "10-byonas-")
	f.links = `{"Interfaces":[` + strings.ReplaceAll(strings.ReplaceAll(ports, `"unmanaged"`, `"configured"`), `"HardwareAddress":[82,84,0,18,52,8`, `"NetworkFile":"`+nw+`PORT.network","HardwareAddress":[82,84,0,18,52,8`) +
		`,{"Name":"bond0","Type":"bond","Kind":"bond","AdministrativeState":"configured","NetworkFile":"` + nw + `bond0.network","HardwareAddress":[82,84,0,18,52,87]}]}`
	f.links = strings.Replace(strings.Replace(f.links, "PORT", "enp0s6", 1), "PORT", "enp0s7", 1)
	st, err := m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	b := st.Configs[2]
	if b.Kind != "bond" || !b.Editable || b.Bond.Mode != "active-backup" || !slices.Equal(b.Bond.Ports, []string{"enp0s6", "enp0s7"}) || b.IPv4.Mode != "dhcp" {
		t.Errorf("bond %+v %+v", b, b.Bond)
	}
	if p := st.Configs[0]; p.Master != "bond0" || p.Editable {
		t.Errorf("port %+v", p)
	}
	if err := call(m, unbondH, NameArgs{Name: "bond0"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(nw + "bond0.netdev"); err == nil {
		t.Error("the .netdev stayed")
	}
	if _, err := os.Stat(nw + "enp0s7.network"); err == nil {
		t.Error("the second port kept its file")
	}
	if got := read("10-byonas-enp0s6.network"); !strings.Contains(got, "[Network]\nDHCP=ipv4\n") {
		t.Errorf("first port:\n%s", got)
	}
}

func TestIfupdownBond(t *testing.T) {
	dir := t.TempDir()
	m := testManager(dir, &fake{links: `{"Interfaces":[{"Name":"enp0s6","Type":"ether","AdministrativeState":"unmanaged"},{"Name":"enp0s7","Type":"ether","AdministrativeState":"unmanaged"}]}`})
	start := "source /etc/network/interfaces.d/*\n\nauto lo\niface lo inet loopback\n\nallow-hotplug enp0s6\niface enp0s6 inet dhcp\n\nallow-hotplug enp0s7\niface enp0s7 inet static\n\taddress 10.0.4.20/24\n"
	os.WriteFile(m.Interfaces, []byte(start), 0o644)
	if err := call(m, bondH, dhcpBond); err == nil || !strings.Contains(err.Error(), "ifenslave") {
		t.Errorf("without ifenslave: %v", err)
	}
	os.MkdirAll(filepath.Join(dir, "if-pre-up.d"), 0o755)
	os.WriteFile(filepath.Join(dir, "if-pre-up.d", "ifenslave"), nil, 0o755)
	if err := call(m, bondH, dhcpBond); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(m.Interfaces)
	want := "source /etc/network/interfaces.d/*\n\nauto lo\niface lo inet loopback\n\nauto bond0\niface bond0 inet dhcp\n\tbond-slaves enp0s6 enp0s7\n\tbond-mode active-backup\n\tbond-miimon 100\n"
	if string(b) != want {
		t.Errorf("interfaces:\n%s", b)
	}
	c, why := fromIfupdown(parseIfupdown("i", string(b), "bond0"), "bond0")
	if why != "" || c.Kind != "bond" || c.Bond.Mode != "active-backup" || !slices.Equal(c.Bond.Ports, dhcpBond.Ports) {
		t.Errorf("read back: %+v %+v %q", c, c.Bond, why)
	}
	os.RemoveAll(m.dir())

	m.run = (&fake{links: `{"Interfaces":[{"Name":"enp0s6","Type":"ether","AdministrativeState":"unmanaged"},{"Name":"enp0s7","Type":"ether","AdministrativeState":"unmanaged"},{"Name":"bond0","Type":"ether","Kind":"bond","AdministrativeState":"unmanaged"}]}`}).run
	if err := call(m, unbondH, NameArgs{Name: "bond0"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(m.Interfaces); !strings.HasSuffix(string(b), "iface lo inet loopback\n\nallow-hotplug enp0s6\niface enp0s6 inet dhcp\n") {
		t.Errorf("after unbond:\n%s", b)
	}
}

func TestNetplanBond(t *testing.T) {
	dir := t.TempDir()
	f := &fake{links: `{"Interfaces":[` +
		`{"Name":"enp0s6","Type":"ether","AdministrativeState":"configured","NetworkFile":"/run/systemd/network/10-netplan-enp0s6.network","HardwareAddress":[82,84,0,18,52,87]},` +
		`{"Name":"enp0s7","Type":"ether","AdministrativeState":"configured","NetworkFile":"/run/systemd/network/10-netplan-enp0s7.network","HardwareAddress":[82,84,0,18,52,88]}]}`}
	m := testManager(dir, f)
	os.MkdirAll(m.NetplanDirs[1], 0o755)
	file := filepath.Join(m.NetplanDirs[1], "60-ports.yaml")
	os.WriteFile(file, []byte("network:\n  version: 2\n  ethernets:\n    enp0s6:\n      dhcp4: true\n    enp0s7:\n      addresses: [10.0.4.20/24]\n"), 0o600)
	if err := call(m, bondH, dhcpBond); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(file)
	for _, want := range []string{"    enp0s6: {}\n", "  bonds:\n    bond0:\n      interfaces: [enp0s6, enp0s7]\n      macaddress: 52:54:00:12:34:57\n      parameters:\n        mode: active-backup\n        mii-monitor-interval: 100\n      dhcp4: true\n"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("no %q in\n%s", want, b)
		}
	}
	c, why := fromNetplan(mapGet(mapGet(mapGet(root(&m.netplanFiles()[0].doc), "network"), "bonds"), "bond0"), "bond0")
	if why != "" || c.Kind != "bond" || c.Bond.Mode != "active-backup" || c.IPv4.Mode != "dhcp" {
		t.Errorf("read back: %+v %q", c, why)
	}
	if !strings.Contains(strings.Join(f.calls, "\n"), "\nip link delete bond0 2>/dev/null && sleep 1; netplan generate && networkctl reload && networkctl reconfigure enp0s6 enp0s7 && {") {
		t.Errorf("calls:\n%s", strings.Join(f.calls, "\n"))
	}
}

func TestNetplanUnbondBlockStyle(t *testing.T) {
	var doc yaml.Node
	yaml.Unmarshal([]byte("network:\n  ethernets:\n    enp0s6: {}\n"), &doc)
	n, _ := npEntry(&doc, "enp0s6")
	toNetplan(n, Config{Interface: "enp0s6", IPv4: Family{Mode: "dhcp"}, IPv6: Family{Mode: "auto"}})
	if b, _ := encodeYAML(&doc); !strings.Contains(string(b), "    enp0s6:\n      dhcp4: true\n") {
		t.Errorf("\n%s", b)
	}
}
