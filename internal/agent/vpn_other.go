//go:build !linux && !windows

package agent

import (
	"context"
	"errors"
	"net"
)

type noTunnel struct{}

func systemTunnel(Dirs) tunnel { return noTunnel{} }

func (noTunnel) Able(context.Context) error {
	return errors.New("the agent does not do the VPN on this system yet")
}
func (noTunnel) Prepare(context.Context) error       { return nil }
func (noTunnel) Up(context.Context, VPNConfig) error { return errors.ErrUnsupported }
func (noTunnel) Down(context.Context) error          { return nil }

func linkDialer(l link) *net.Dialer {
	return &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IP(l.addr.AsSlice())}}
}
