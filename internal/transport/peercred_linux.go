//go:build linux

package transport

import (
	"net"

	"golang.org/x/sys/unix"
)

func peerUID(conn net.Conn) (int, bool) {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return 0, false
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, false
	}
	var uid int
	var credErr error
	err = raw.Control(func(fd uintptr) {
		var ucred *unix.Ucred
		ucred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		if credErr == nil {
			uid = int(ucred.Uid)
		}
	})
	if err != nil || credErr != nil {
		return 0, false
	}
	return uid, true
}
