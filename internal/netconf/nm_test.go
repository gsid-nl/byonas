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
)

func TestSplitTerse(t *testing.T) {
	got := splitTerse(`uuid-1:enp5s0:/etc/NetworkManager/system-connections/Wired connection 1.nmconnection:Wired\: one\\x`)
	want := []string{"uuid-1", "enp5s0", "/etc/NetworkManager/system-connections/Wired connection 1.nmconnection", `Wired: one\x`}
	if !slices.Equal(got, want) {
		t.Errorf("splitTerse = %q", got)
	}
}

func TestNMSets(t *testing.T) {
	for state, want := range map[string]bool{"connected": true, "connecting (getting IP configuration)": true,
		"connected (externally)": false, "unmanaged": false, "disconnected": false, "": false} {
		if nmSets(state) != want {
			t.Errorf("nmSets(%q) = %v", state, !want)
		}
	}
}

// nmFake is the NAS of 2026-12-10: NetworkManager's Wired connection 1 and
// networkd's 10-nas.network both do DHCP on enp5s0, each with a default
// route; enp6s0 only mirrored by NetworkManager.
type nmFake struct{ calls []string }

func (f *nmFake) run(_ context.Context, name string, args ...string) ([]byte, error) {
	cmd := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, cmd)
	switch {
	case name == "networkctl":
		return []byte(`{"Interfaces":[{"Name":"enp5s0","Type":"ether","AdministrativeState":"configured","NetworkFile":"/etc/systemd/network/10-nas.network",` +
			`"HardwareAddress":[82,84,0,18,52,86],"Routes":[{"Family":2,"Destination":[0,0,0,0],"DestinationPrefixLength":0,"Gateway":[192,168,1,1],"Priority":1024,"ConfigSource":"DHCPv4"},` +
			`{"Family":2,"Destination":[0,0,0,0],"DestinationPrefixLength":0,"Gateway":[192,168,1,1],"Priority":100,"ConfigSource":"foreign"}]},` +
			`{"Name":"enp6s0","Type":"ether","AdministrativeState":"configured","NetworkFile":"/etc/systemd/network/20-b.network","HardwareAddress":[82,84,0,18,52,87]}]}`), nil
	case cmd == "nmcli -t -f DEVICE,STATE device":
		return []byte("enp5s0:connected\nenp6s0:connected (externally)\nlo:connected (externally)\n"), nil
	case strings.HasPrefix(cmd, "nmcli -t -f UUID,DEVICE,FILENAME,NAME connection show --active"):
		return []byte("u-1:enp5s0:/run/NetworkManager/system-connections/Wired connection 1.nmconnection:Wired connection 1\n"), nil
	case strings.HasPrefix(cmd, "nmcli -t -f ipv4.method"):
		return []byte("ipv4.method:auto\nipv4.addresses:\nipv4.gateway:--\nipv4.dns:\nipv6.method:auto\nipv6.addresses:\nipv6.gateway:--\nipv6.dns:\n"), nil
	case cmd == "ip -j -4 route show default dev enp5s0":
		return []byte(`[{"dst":"default","gateway":"192.168.1.1","protocol":"dhcp","metric":100},{"dst":"default","gateway":"192.168.1.1","protocol":"dhcp","metric":1024}]`), nil
	case name == "ip":
		return []byte("[]"), nil
	}
	return nil, nil
}

func TestNetworkManagerNextToNetworkd(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "network"), 0o755)
	os.WriteFile(filepath.Join(dir, "network", "20-b.network"), []byte("[Match]\nName=enp6s0\n\n[Network]\nDHCP=yes\n"), 0o644)
	f := &nmFake{}
	m := &Manager{NetworkDir: filepath.Join(dir, "network"), StateDir: filepath.Join(dir, "state"), Interfaces: filepath.Join(dir, "interfaces"),
		NMConfDir: filepath.Join(dir, "conf.d"), Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Delay: 2 * time.Second, Window: 2 * time.Minute,
		run: f.run, now: func() time.Time { return time.Unix(1000, 0) }}
	st, err := m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	a, b := st.Configs[0], st.Configs[1]
	if a.Stack != "networkd" || a.Editable || len(a.Also) != 1 || a.Also[0].Stack != "networkmanager" || a.Also[0].Connection != "Wired connection 1" ||
		a.Also[0].IPv4.Mode != "dhcp" || a.Also[0].IPv6.Mode != "auto" {
		t.Errorf("enp5s0 %+v", a)
	}
	if len(a.Routes) != 2 || a.Routes[0].By != "networkmanager" || a.Routes[0].Metric != 100 || a.Routes[1].By != "networkd" {
		t.Errorf("enp5s0 routes %+v", a.Routes)
	}
	// Only mirrored by NetworkManager: networkd's, and editable.
	if b.Stack != "networkd" || len(b.Also) != 0 || !b.Editable {
		t.Errorf("enp6s0 %+v", b)
	}

	release := func(name string) error {
		raw, _ := json.Marshal(NameArgs{Name: name})
		_, err := m.HandleRelease(context.Background(), raw)
		return err
	}
	if err := release("enp6s0"); err == nil {
		t.Error("released a port NetworkManager only mirrors")
	}
	if err := release("enp5s0"); err != nil {
		t.Fatal(err)
	}
	conf, _ := os.ReadFile(filepath.Join(dir, "conf.d", "90-byonas-unmanaged-enp5s0.conf"))
	if !strings.Contains(string(conf), "[device-byonas-enp5s0]\nmatch-device=interface-name:enp5s0\nmanaged=0\n") {
		t.Errorf("drop-in:\n%s", conf)
	}
	var apply, restore string
	for _, c := range f.calls {
		if strings.Contains(c, "byonas-net-apply") {
			apply = c
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "state", "pending", "restore.sh")); err == nil {
		restore = string(b)
	}
	if !strings.Contains(apply, "nmcli general reload conf && nmcli device set enp5s0 managed no && { ip -4 route del default via 192.168.1.1 dev enp5s0 metric 100 2>/dev/null || true; } && networkctl reconfigure enp5s0") ||
		strings.Contains(apply, "metric 1024") {
		t.Errorf("apply: %s", apply)
	}
	if !strings.Contains(restore, "rm -f '"+filepath.Join(dir, "conf.d", "90-byonas-unmanaged-enp5s0.conf")+"'\nnmcli general reload conf\nnmcli device set enp5s0 managed yes\nnmcli connection up uuid 'u-1'\n") {
		t.Errorf("restore:\n%s", restore)
	}
}
