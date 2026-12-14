package openvpn

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// provider is a client file as VPN providers give it: certificates inline,
// a login, and Debian's DNS script.
const provider = `client
dev tun
proto udp
remote vpn1.example.net 1194
remote vpn2.example.net 443 tcp
resolv-retry infinite
nobind
persist-key
persist-tun
auth-user-pass
redirect-gateway def1
script-security 2
up /etc/openvpn/update-resolv-conf
down /etc/openvpn/update-resolv-conf
verb 3
<ca>
-----BEGIN CERTIFICATE-----
MIIB
-----END CERTIFICATE-----
</ca>
key-direction 1
<tls-auth>
-----BEGIN OpenVPN Static key V1-----
abcd
-----END OpenVPN Static key V1-----
</tls-auth>
`

func TestParse(t *testing.T) {
	c, err := parse(provider)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parse(provider + "http-proxy proxy.example 8080 auto basic\n"); err != nil {
		t.Errorf("http-proxy with auto: %v", err)
	}
	if !slices.Equal(c.remotes, []string{"vpn1.example.net 1194", "vpn2.example.net 443/tcp"}) || !c.full || !c.auth {
		t.Errorf("parse = %+v", c)
	}
	for name, text := range map[string]string{
		"a program":       strings.Replace(provider, "up /etc/openvpn/update-resolv-conf", "up /tmp/x.sh", 1),
		"a plugin":        provider + "plugin /usr/lib/x.so\n",
		"a log file":      provider + "log-append /var/log/x\n",
		"a ca file":       "client\nremote a 1194\nca ca.crt\n",
		"script-security": strings.Replace(provider, "script-security 2", "script-security 3", 1),
		"not a client":    "remote a 1194\n",
		"no server":       "client\ndev tun\n",
		"open block":      "client\nremote a 1194\n<ca>\nabc\n",
		"export certs":    provider + "tls-export-cert /tmp/certs\n",
		"proxy login":     provider + "http-proxy proxy.example 8080 /etc/shadow basic\n",
		"socks login":     provider + "socks-proxy proxy.example 1080 /root/creds\n",
	} {
		if _, err := parse(text); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

type fake struct {
	calls   []string
	active  map[string]string
	journal string
}

func (f *fake) run(_ context.Context, name string, args ...string) ([]byte, error) {
	cmd := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, cmd)
	switch {
	case name == "systemctl" && args[0] == "show":
		var b strings.Builder
		for _, u := range args[2:] {
			n := strings.TrimSuffix(strings.TrimPrefix(u, "openvpn-client@"), ".service")
			b.WriteString("Id=" + u + "\nActiveState=" + f.active[n] + "\nUnitFileState=disabled\n\n")
		}
		return []byte(b.String()), nil
	case name == "systemctl" && args[0] == "is-active":
		n := strings.TrimSuffix(strings.TrimPrefix(args[1], "openvpn-client@"), ".service")
		return []byte(f.active[n] + "\n"), nil
	case name == "journalctl":
		return []byte(f.journal), nil
	case name == "ip":
		return []byte(`[{"addr_info":[{"local":"10.8.0.6","prefixlen":24,"scope":"global"},{"local":"fe80::1","prefixlen":64,"scope":"link"}]}]`), nil
	}
	return nil, nil
}

func setup(t *testing.T) (*Manager, *fake) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "openvpn")
	os.WriteFile(bin, nil, 0o755)
	f := &fake{active: map[string]string{}}
	return &Manager{Dir: filepath.Join(dir, "client"), OpenVPN: bin, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Window: 45 * time.Second,
		run: f.run, now: func() time.Time { return time.Unix(1000, 0) }}, f
}

// TestImportTurnLogin: the login goes in a file of its own, auth-user-pass
// points at it, starting waits for the page and not for the server.
func TestImportTurnLogin(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	if err := m.Import(ctx, ImportArgs{Name: "office", Conf: provider}); err == nil {
		t.Error("imported a login file without a username")
	}
	if err := m.Import(ctx, ImportArgs{Name: "office", Conf: provider, User: "guido", Password: "s3cret"}); err != nil {
		t.Fatal(err)
	}
	conf, _ := os.ReadFile(m.file("office"))
	auth, _ := os.ReadFile(m.auth("office"))
	fi, _ := os.Stat(m.auth("office"))
	if !strings.Contains(string(conf), "\nauth-user-pass "+m.auth("office")+"\n") || string(auth) != "guido\ns3cret\n" || fi.Mode().Perm() != 0o600 {
		t.Errorf("conf:\n%s\nauth %q mode %v", conf, auth, fi.Mode())
	}
	if err := m.Import(ctx, ImportArgs{Name: "office", Conf: provider, User: "a", Password: "b"}); err == nil {
		t.Error("imported over an existing connection")
	}

	if err := m.Turn(ctx, "office", true); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(f.calls, func(c string) bool {
		return strings.HasPrefix(c, "systemd-run --unit=byonas-ovpn-undo-") && strings.HasSuffix(c, "systemctl stop --no-block openvpn-client@office.service")
	}) || !slices.Contains(f.calls, "systemctl start --no-block openvpn-client@office.service") {
		t.Errorf("calls %q", f.calls)
	}
	if err := m.Turn(ctx, "office", false); err == nil {
		t.Error("a second change while the first waits for the page")
	}
	if err := m.Keep(ctx, "office"); err != nil {
		t.Fatal(err)
	}

	// systemd says active from the start; OpenVPN's log says whether it
	// got there: first a failing handshake, then a restart that connects.
	f.active["office"] = "active"
	f.journal = "OpenVPN 2.6.14 x86_64-pc-linux-gnu\nTLS Error: TLS handshake failed\nSIGUSR1[soft,tls-error] received, process restarting\n"
	st, err := m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if c := st.Clients[0]; c.Active || !c.Connecting || c.Problem != "SIGUSR1[soft,tls-error] received, process restarting" && c.Problem != "TLS Error: TLS handshake failed" {
		t.Errorf("while failing %+v", c)
	}
	f.journal += "TUN/TAP device tun0 opened\nInitialization Sequence Completed\n"
	st, err = m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c := st.Clients[0]
	if !c.Active || c.User != "guido" || c.Interface != "tun0" || !slices.Equal(c.Addresses, []string{"10.8.0.6/24"}) || c.Why != "" {
		t.Errorf("client %+v", c)
	}

	// A new username, the password kept.
	if err := m.Login(ctx, LoginArgs{Name: "office", User: "guido2"}); err != nil {
		t.Fatal(err)
	}
	if auth, _ := os.ReadFile(m.auth("office")); string(auth) != "guido2\ns3cret\n" {
		t.Errorf("auth after login %q", auth)
	}
	if err := m.Delete(ctx, "office"); err == nil {
		t.Error("deleted a connection that is on")
	}
	f.active["office"] = "inactive"
	if err := m.Delete(ctx, "office"); err != nil || exists(m.auth("office")) || exists(m.file("office")) {
		t.Errorf("delete: %v", err)
	}
}
