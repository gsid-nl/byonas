package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// On Linux NetworkManager makes the tunnel, as it runs the network on most
// desktops and keeps the DNS servers. The connection is in its folder under
// /run, so it is gone after a restart of the machine.

const (
	nmUUID   = "6f0c8a0e-5d5b-4d5c-9a53-62796f6e6173"
	nmFolder = "/run/NetworkManager/system-connections"
)

type nmTunnel struct {
	dir string
	run func(ctx context.Context, args ...string) (string, error)
}

func systemTunnel(Dirs) tunnel { return nmTunnel{nmFolder, nmcli} }

func nmcli(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nmcli", args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (t nmTunnel) file() string { return filepath.Join(t.dir, tunnelName+".nmconnection") }

func (t nmTunnel) Able(ctx context.Context) error {
	if _, err := exec.LookPath("nmcli"); err != nil {
		return errors.New("the VPN needs NetworkManager")
	}
	if out, err := t.run(ctx, "-t", "-f", "RUNNING", "general"); err != nil || out != "running" {
		return errors.New("the VPN needs NetworkManager, which does not run here")
	}
	return nil
}

func (t nmTunnel) Prepare(context.Context) error { return nil }

func (t nmTunnel) Up(ctx context.Context, c VPNConfig) error {
	if err := os.MkdirAll(t.dir, 0o755); err != nil {
		return err
	}
	// A file NetworkManager must never see half: it reads them by itself
	// when it starts.
	tmp := filepath.Join(t.dir, "."+tunnelName+".new")
	if err := os.WriteFile(tmp, []byte(keyfile(c)), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, t.file()); err != nil {
		return err
	}
	if out, err := t.run(ctx, "connection", "load", t.file()); err != nil {
		return fmt.Errorf("NetworkManager did not take the VPN: %s", out)
	}
	if out, err := t.run(ctx, "--wait", "20", "connection", "up", "uuid", nmUUID); err != nil {
		return fmt.Errorf("NetworkManager: %s", out)
	}
	return nil
}

func (t nmTunnel) Down(ctx context.Context) error {
	out, err := t.run(ctx, "connection", "delete", "uuid", nmUUID)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 10 { // there is none
		err = nil
	}
	if rerr := os.Remove(t.file()); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return rerr
	}
	if err != nil {
		return fmt.Errorf("NetworkManager: %s", out)
	}
	return nil
}

// keyfile is the connection in NetworkManager's own format. Its high metric
// lets a direct way to the home network go first.
func keyfile(c VPNConfig) string {
	var b strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	p("# Made by byonas-agent, which takes it away when this machine is at home.")
	p("[connection]\nid=%s\nuuid=%s\ntype=wireguard\ninterface-name=%s\nautoconnect=false", tunnelName, nmUUID, tunnelName)
	p("\n[wireguard]\nmtu=1420\nprivate-key=%s", c.PrivateKey)
	p("\n[wireguard-peer.%s]\nendpoint=%s\npreshared-key=%s\npreshared-key-flags=0\nallowed-ips=%s;", c.Net.PublicKey, c.Net.Endpoint,
		c.Net.PresharedKey, strings.Join(c.Net.AllowedIPs, ";"))
	p("\n[ipv4]\nmethod=manual\naddress1=%s/32\nroute-metric=5000", c.Net.Address)
	if dns := dns4(c.Net); len(dns) > 0 {
		// ~ and the priority: it is asked for every name, as the page
		// says, next to no other.
		p("dns=%s;\ndns-search=~;\ndns-priority=-50", strings.Join(dns, ";"))
	}
	p("\n[ipv6]\nmethod=disabled")
	return b.String()
}

// linkDialer connects through one network interface, whatever the routes
// say.
func linkDialer(l link) *net.Dialer {
	return &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IP(l.addr.AsSlice())}, Control: func(_, _ string, c syscall.RawConn) error {
		var err error
		if cerr := c.Control(func(fd uintptr) {
			err = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, l.name)
		}); cerr != nil {
			return cerr
		}
		return err
	}}
}
