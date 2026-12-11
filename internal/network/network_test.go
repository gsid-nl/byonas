package network

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestRead(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "resolv.conf"), []byte("nameserver 127.0.0.53\noptions edns0 trust-ad\n"), 0o644)
	os.MkdirAll(filepath.Join(dir, "net/enp0s2"), 0o755)
	os.WriteFile(filepath.Join(dir, "net/enp0s2/speed"), []byte("1000\n"), 0o644)
	addr, err := os.ReadFile("testdata/ip-addr-vm.json")
	if err != nil {
		t.Fatal(err)
	}
	r := &Reader{ResolvConf: filepath.Join(dir, "resolv.conf"), SysNet: filepath.Join(dir, "net"),
		run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			switch {
			case name == "ip" && args[1] == "-d":
				return addr, nil
			case name == "ip" && args[1] == "route":
				return []byte(`[{"dst":"default","gateway":"192.168.1.1","dev":"enp0s2","protocol":"dhcp","metric":100,"flags":[]}]`), nil
			case name == "ip":
				return []byte(`[]`), nil
			case name == "resolvectl":
				return []byte("Global:\nLink 2 (enp0s2): 192.168.1.1 1.1.1.1#cloudflare-dns.com\nLink 3 (docker0):\n"), nil
			}
			return nil, errors.New("unexpected " + name)
		}}
	st, err := r.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, i := range st.Interfaces {
		names = append(names, i.Name)
	}
	// No loopback, no veth.
	if !slices.Equal(names, []string{"enp0s2", "docker0", "br-9c6e78a0214b", "br-8783bc94b5d5", "br-719f94043c6a"}) {
		t.Errorf("interfaces %v", names)
	}
	e := st.Interfaces[0]
	if e.Kind != "ethernet" || e.State != "up" || e.Speed != 1000 || e.Docker || e.RX == 0 || len(e.Addresses) != 3 ||
		e.Addresses[0].Address != "10.0.2.15" || e.Addresses[0].Prefix != 24 || !e.Addresses[0].Dynamic {
		t.Errorf("enp0s2 %+v", e)
	}
	if d := st.Interfaces[1]; d.Kind != "bridge" || !d.Docker {
		t.Errorf("docker0 %+v", d)
	}
	if len(st.Gateways) != 1 || st.Gateways[0].Address != "192.168.1.1" || st.Gateways[0].Interface != "enp0s2" {
		t.Errorf("gateways %+v", st.Gateways)
	}
	if !slices.Equal(st.DNS, []string{"192.168.1.1", "1.1.1.1"}) {
		t.Errorf("dns %v", st.DNS)
	}
}
