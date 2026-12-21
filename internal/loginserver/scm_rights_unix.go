//go:build unix

package loginserver

import (
	"fmt"
	"syscall"
)

// SendFD sends an open file descriptor across an AF_UNIX socket using SCM_RIGHTS.
func SendFD(sockFD int, fd int, payload []byte) error {
	if len(payload) == 0 {
		payload = []byte{0x01}
	}
	rights := syscall.UnixRights(fd)
	return syscall.Sendmsg(sockFD, payload, rights, nil, 0)
}

// RecvFD receives an open file descriptor sent over an AF_UNIX socket via SCM_RIGHTS.
func RecvFD(sockFD int) (int, []byte, error) {
	buf := make([]byte, 256)
	oob := make([]byte, syscall.CmsgSpace(4))
	n, oobn, _, _, err := syscall.Recvmsg(sockFD, buf, oob, 0)
	if err != nil {
		return -1, nil, err
	}
	cmsgs, err := syscall.ParseSocketControlMessage(oob[:oobn])
	if err != nil {
		return -1, nil, fmt.Errorf("parse control message: %w", err)
	}
	got := -1
	for _, cm := range cmsgs {
		fds, err := syscall.ParseUnixRights(&cm)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			if got == -1 {
				got = fd
			} else {
				// Close unexpected extra FDs so a peer cannot exhaust descriptors.
				_ = syscall.Close(fd)
			}
		}
	}
	if got != -1 {
		return got, append([]byte(nil), buf[:n]...), nil
	}
	return -1, nil, fmt.Errorf("no SCM_RIGHTS file descriptor received")
}
