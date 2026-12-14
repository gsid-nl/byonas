//go:build !linux

package rpc

import "net"

// peerUID is not known here: byonasd runs on Linux only, the agent, which
// shares the package for its types, elsewhere too.
func peerUID(conn net.Conn) int { return -1 }
