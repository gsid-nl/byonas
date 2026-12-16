package agent

import (
	"context"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"
)

// handshakeTime: WireGuard sends its first message again after 5 seconds.
const handshakeTime = 7 * time.Second

// handshake asks the NAS's WireGuard server for a session, from this
// program alone: nothing of the machine's network settings changes. nil
// when the server answers, so the VPN would work from here.
func handshake(ctx context.Context, c VPNConfig) error {
	ctx, cancel := context.WithTimeout(ctx, handshakeTime)
	defer cancel()
	host, port, err := net.SplitHostPort(c.Net.Endpoint)
	if err != nil {
		return err
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return err
	}
	n, err := net.LookupPort("udp", port)
	if err != nil {
		return err
	}
	// The first: IPv4 goes before IPv6 here, as in most homes it is the
	// one the port is forwarded for.
	ip := ips[0]
	for _, i := range ips {
		if i.Unmap().Is4() {
			ip = i
			break
		}
	}
	conf, err := uapi(c, netip.AddrPortFrom(ip.Unmap(), uint16(n)))
	if err != nil {
		return err
	}
	dev := device.NewDevice(newNoTun(), conn.NewStdNetBind(), &device.Logger{Verbosef: device.DiscardLogf, Errorf: device.DiscardLogf})
	defer dev.Close()
	if err := dev.IpcSet(conf); err != nil {
		return err
	}
	if err := dev.Up(); err != nil {
		return err
	}
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("the VPN server at %s does not answer", c.Net.Endpoint)
		case <-t.C:
		}
		s, err := dev.IpcGet()
		if err != nil {
			return err
		}
		for line := range strings.SplitSeq(s, "\n") {
			if v, ok := strings.CutPrefix(line, "last_handshake_time_sec="); ok && v != "0" {
				return nil
			}
		}
	}
}

// uapi is c as wireguard-go takes it. The keepalive makes it send
// something, so it asks for a session.
func uapi(c VPNConfig, server netip.AddrPort) (string, error) {
	var keys [3]string
	for i, k := range []string{c.PrivateKey, c.Net.PublicKey, c.Net.PresharedKey} {
		b, err := decodeKey(k)
		if err != nil {
			return "", err
		}
		keys[i] = hex.EncodeToString(b)
	}
	return fmt.Sprintf("private_key=%s\npublic_key=%s\npreshared_key=%s\nendpoint=%s\npersistent_keepalive_interval=25\n", keys[0], keys[1], keys[2], server), nil
}

// noTun is a network interface that is not there: nothing comes from it,
// and what is for it goes nowhere.
type noTun struct {
	events chan tun.Event
	closed chan struct{}
}

func newNoTun() *noTun {
	return &noTun{events: make(chan tun.Event), closed: make(chan struct{})}
}

func (t *noTun) File() *os.File           { return nil }
func (t *noTun) MTU() (int, error)        { return 1420, nil }
func (t *noTun) Name() (string, error)    { return "none", nil }
func (t *noTun) Events() <-chan tun.Event { return t.events }
func (t *noTun) BatchSize() int           { return 1 }

func (t *noTun) Read([][]byte, []int, int) (int, error) {
	<-t.closed
	return 0, os.ErrClosed
}

func (t *noTun) Write(b [][]byte, _ int) (int, error) { return len(b), nil }

func (t *noTun) Close() error {
	select {
	case <-t.closed:
	default:
		close(t.closed)
		close(t.events)
	}
	return nil
}
