package agent

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestNetworkManager(t *testing.T) {
	var calls []string
	tun := nmTunnel{t.TempDir(), func(_ context.Context, args ...string) (string, error) {
		calls = append(calls, strings.Join(args, " "))
		return "", nil
	}}
	c, _ := newVPNConfig()
	c.Net = testVPN(t)
	if err := tun.Up(context.Background(), *c); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(tun.file())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"autoconnect=false\n", "private-key=" + c.PrivateKey + "\n", "[wireguard-peer." + c.Net.PublicKey + "]\nendpoint=home.example.com:51820\n",
		"allowed-ips=10.91.7.1/32;192.168.1.0/24;\n", "address1=10.91.7.3/32\nroute-metric=5000\ndns=192.168.1.35;\n", "[ipv6]\nmethod=disabled\n"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("no %q in\n%s", want, b)
		}
	}
	if fi, _ := os.Stat(tun.file()); fi.Mode().Perm() != 0o600 {
		t.Errorf("others may read the key: %v", fi.Mode())
	}
	if err := tun.Down(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tun.file()); !os.IsNotExist(err) {
		t.Error("the key stays behind")
	}
	want := "connection load " + tun.file() + "\n--wait 20 connection up uuid " + nmUUID + "\nconnection delete uuid " + nmUUID
	if got := strings.Join(calls, "\n"); got != want {
		t.Errorf("calls:\n%s", got)
	}
}
