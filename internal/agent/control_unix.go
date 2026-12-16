//go:build !windows

package agent

import (
	"context"
	"net"
	"os"
	"path/filepath"
)

func controlFile(d Dirs) string { return filepath.Join(d.Status, "control.sock") }

func listenControl(d Dirs) (net.Listener, error) {
	p := controlFile(d)
	os.Remove(p) // of a service that was killed
	ln, err := net.Listen("unix", p)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(p, 0o666); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

func dialControl(ctx context.Context, d Dirs) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "unix", controlFile(d))
}
