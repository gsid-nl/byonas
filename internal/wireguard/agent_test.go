package wireguard

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/gsid-nl/byonas/internal/agentproto"
)

func TestAgentDevice(t *testing.T) {
	s, f := testServer(t)
	ctx := context.Background()
	// Nothing set up: nobody may, and taking away is fine.
	if v, err := s.Agent(ctx, AgentArgs{Agent: "laptop"}); err != nil || v.Allowed {
		t.Errorf("before the server: %+v %v", v, err)
	}
	if err := s.Allow(ctx, AllowArgs{Agent: "laptop"}); err != nil {
		t.Error(err)
	}
	if err := s.Allow(ctx, AllowArgs{Agent: "laptop", Allow: true}); err == nil {
		t.Error("allowed before the server is set up")
	}
	if err := s.Set(ctx, ServerArgs{Endpoint: "home.example.com", Port: 51820, Reach: "lan", LAN: []string{"192.168.1.0/24"}, DNS: []string{"192.168.1.35"}}); err != nil {
		t.Fatal(err)
	}
	f.active = true
	if _, err := s.Device(ctx, DeviceArgs{Name: "Laptop"}); err != nil {
		t.Fatal(err)
	}
	private := newKey()
	public, _ := publicKey(private)
	if v, err := s.Agent(ctx, AgentArgs{Agent: "laptop", PublicKey: public}); err != nil || v.Allowed {
		t.Errorf("a machine nobody allowed: %+v %v", v, err)
	}

	for range 2 { // the second changes nothing
		if err := s.Allow(ctx, AllowArgs{Agent: "laptop", Allow: true}); err != nil {
			t.Fatal(err)
		}
	}
	conf := func() string { b, _ := os.ReadFile(s.M.file(serverName)); return string(b) }
	st, _ := s.Status(ctx)
	if len(st.Devices) != 2 || st.Devices[1].Name != "laptop (2)" || st.Devices[1].Agent != "laptop" || !st.Devices[1].Waiting || strings.Contains(conf(), "laptop (2)") {
		t.Errorf("allowed: %+v\n%s", st.Devices, conf())
	}
	if _, err := s.Agent(ctx, AgentArgs{Agent: "laptop", PublicKey: "no key"}); err == nil {
		t.Error("took something that is no key")
	}
	f.calls = nil
	v, err := s.Agent(ctx, AgentArgs{Agent: "laptop", PublicKey: public})
	if err != nil {
		t.Fatal(err)
	}
	sc, _ := s.load()
	serverKey, _ := publicKey(sc.PrivateKey)
	want := agentproto.VPN{Allowed: true, Address: "10.91.7.3", Endpoint: "home.example.com:51820", PublicKey: serverKey, NAS: "10.91.7.1", Home: "192.168.1.35"}
	if v.Address != want.Address || v.Endpoint != want.Endpoint || v.PublicKey != want.PublicKey || v.NAS != want.NAS || v.Home != want.Home ||
		strings.Join(v.AllowedIPs, " ") != "10.91.7.1/32 192.168.1.0/24" || strings.Join(v.DNS, " ") != "192.168.1.35" {
		t.Errorf("got %+v", v)
	}
	if !strings.Contains(conf(), "PublicKey = "+public+"\nPresharedKey = "+v.PresharedKey+"\nAllowedIPs = 10.91.7.3/32\n") || !strings.Contains(strings.Join(f.calls, "\n"), "wg syncconf") {
		t.Errorf("the server does not know the key:\n%s\n%s", conf(), strings.Join(f.calls, "\n"))
	}
	// The next check-in writes nothing.
	f.calls = nil
	if _, err := s.Agent(ctx, AgentArgs{Agent: "laptop", PublicKey: public}); err != nil || len(f.calls) != 0 {
		t.Errorf("%v, calls %v", err, f.calls)
	}
	if _, err := s.Device(ctx, DeviceArgs{Name: "laptop (2)", Renew: true}); err == nil {
		t.Error("a new code for a machine that has its own key")
	}

	if err := s.Allow(ctx, AllowArgs{Agent: "laptop"}); err != nil || strings.Contains(conf(), public) {
		t.Errorf("taken away: %v\n%s", err, conf())
	}
	if v, err := s.Agent(ctx, AgentArgs{Agent: "laptop", PublicKey: public}); err != nil || v.Allowed {
		t.Errorf("after it was taken away: %+v %v", v, err)
	}
}
