//go:build !linux && !darwin

package transport

import "net"

func peerUID(_ net.Conn) (int, bool) {
	return 0, false
}
