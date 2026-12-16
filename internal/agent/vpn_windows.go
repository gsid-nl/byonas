package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// On Windows the tunnel is a service of WireGuard for Windows, which the
// agent installs when it is not there: a fixed version from wireguard.com,
// checked against the sha256 below, as with restic.

const (
	wgVersion = "1.1.1"
	wgSHA256  = "7bfed60ad61b785c914b38b61555a975488e1d3ec472dbfb2fcdf498fca75242"
	wgURL     = "https://download.wireguard.com/windows-client/wireguard-amd64-" + wgVersion + ".msi"
	wgService = "WireGuardTunnel$" + tunnelName
)

type wgTunnel struct{ dir string }

func systemTunnel(d Dirs) tunnel { return wgTunnel{d.Config} }

func wgProgram() string {
	pf := os.Getenv("ProgramFiles")
	if pf == "" {
		pf = `C:\Program Files`
	}
	return filepath.Join(pf, "WireGuard", "wireguard.exe")
}

func (t wgTunnel) file() string { return filepath.Join(t.dir, tunnelName+".conf") }

func (wgTunnel) Able(context.Context) error {
	if runtime.GOARCH != "amd64" && !fileExists(wgProgram()) {
		return errors.New("the VPN needs WireGuard for Windows: install it from wireguard.com")
	}
	return nil
}

// Prepare installs WireGuard for Windows.
func (t wgTunnel) Prepare(ctx context.Context) error {
	if fileExists(wgProgram()) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	msi := filepath.Join(t.dir, "wireguard.msi")
	defer os.Remove(msi)
	if err := fetchWireGuard(ctx, msi); err != nil {
		return fmt.Errorf("fetching WireGuard for Windows: %w", err)
	}
	out, err := exec.CommandContext(ctx, "msiexec.exe", "/i", msi, "/qn", "/norestart", "DO_NOT_LAUNCH=1").CombinedOutput()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == int(windows.ERROR_SUCCESS_REBOOT_REQUIRED) {
		err = nil
	}
	if err != nil {
		return fmt.Errorf("installing WireGuard for Windows: %w %s", err, strings.TrimSpace(string(out)))
	}
	if !fileExists(wgProgram()) {
		return errors.New("installing WireGuard for Windows: it is not there after all")
	}
	return nil
}

func fetchWireGuard(ctx context.Context, to string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, wgURL, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New(resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != wgSHA256 {
		return errors.New("it is not the file this agent knows (sha256)")
	}
	return os.WriteFile(to, b, 0o600)
}

func (t wgTunnel) Up(ctx context.Context, c VPNConfig) error {
	if err := t.Prepare(ctx); err != nil {
		return err
	}
	if err := t.Down(ctx); err != nil {
		return err
	}
	if err := secureDir(t.dir); err != nil {
		return err
	}
	if err := os.WriteFile(t.file(), []byte(wgConf(c)), 0o600); err != nil {
		return err
	}
	if out, err := exec.CommandContext(ctx, wgProgram(), "/installtunnelservice", t.file()).CombinedOutput(); err != nil {
		return fmt.Errorf("WireGuard for Windows: %w %s", err, strings.TrimSpace(string(out)))
	}
	return wgServiceDo(func(s *mgr.Service) error {
		// Not by itself at the start of Windows: the agent looks first
		// whether the machine is at home.
		if cfg, err := s.Config(); err == nil && cfg.StartType != mgr.StartManual {
			cfg.StartType, cfg.DelayedAutoStart = mgr.StartManual, false
			if err := s.UpdateConfig(cfg); err != nil {
				return err
			}
		}
		return wait(ctx, "WireGuard for Windows does not start the VPN", func() (bool, error) {
			st, err := s.Query()
			if err == nil && st.State == svc.Stopped {
				return false, fmt.Errorf("WireGuard for Windows could not start the VPN (code %d, %d)", st.Win32ExitCode, st.ServiceSpecificExitCode)
			}
			return err == nil && st.State == svc.Running, nil
		})
	})
}

func (t wgTunnel) Down(ctx context.Context) error {
	defer os.Remove(t.file())
	err := wgServiceDo(func(*mgr.Service) error { return nil })
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	if out, err := exec.CommandContext(ctx, wgProgram(), "/uninstalltunnelservice", tunnelName).CombinedOutput(); err != nil {
		return fmt.Errorf("WireGuard for Windows: %w %s", err, strings.TrimSpace(string(out)))
	}
	return wait(ctx, "WireGuard for Windows does not stop the VPN", func() (bool, error) {
		err := wgServiceDo(func(*mgr.Service) error { return nil })
		return errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST), nil
	})
}

// wgServiceDo does f with the tunnel's service.
func wgServiceDo(f func(*mgr.Service) error) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(wgService)
	if err != nil {
		return err
	}
	defer s.Close()
	return f(s)
}

// wait looks every quarter of a second, for 15 seconds, until ok.
func wait(ctx context.Context, what string, ok func() (bool, error)) error {
	for range 60 {
		if done, err := ok(); done || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return errors.New(what)
}

func wgConf(c VPNConfig) string {
	var b strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&b, f+"\r\n", a...) }
	p("[Interface]")
	p("PrivateKey = %s", c.PrivateKey)
	p("Address = %s/32", c.Net.Address)
	p("MTU = 1420")
	if dns := dns4(c.Net); len(dns) > 0 {
		p("DNS = %s", strings.Join(dns, ", "))
	}
	p("\r\n[Peer]")
	p("PublicKey = %s", c.Net.PublicKey)
	p("PresharedKey = %s", c.Net.PresharedKey)
	p("AllowedIPs = %s", strings.Join(c.Net.AllowedIPs, ", "))
	p("Endpoint = %s", c.Net.Endpoint)
	return b.String()
}

// linkDialer connects through one network interface: Windows sends from the
// one that has the address.
func linkDialer(l link) *net.Dialer {
	return &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IP(l.addr.AsSlice())}}
}
