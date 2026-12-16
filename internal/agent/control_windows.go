package agent

import (
	"context"
	"net"

	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wireguard/ipc/namedpipe"
)

const controlPipe = `\\.\pipe\byonas-agent`

// listenControl: SYSTEM and the Administrators own the pipe; who is logged
// in at the machine may read and write it.
func listenControl(Dirs) (net.Listener, error) {
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GRGW;;;IU)")
	if err != nil {
		return nil, err
	}
	return (&namedpipe.ListenConfig{SecurityDescriptor: sd}).Listen(controlPipe)
}

func dialControl(ctx context.Context, _ Dirs) (net.Conn, error) {
	return namedpipe.DialContext(ctx, controlPipe)
}
