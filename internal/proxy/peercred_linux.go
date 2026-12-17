//go:build linux

package proxy

import (
	"errors"
	"net"

	"golang.org/x/sys/unix"
)

func tcpPeerUID(connection *net.TCPConn) (int, bool, error) {
	raw, err := connection.SyscallConn()
	if err != nil {
		return 0, false, nil
	}
	var uid int
	var supported bool
	var credentialErr error
	if err := raw.Control(func(fd uintptr) {
		credentials, err := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		if err != nil {
			if errors.Is(err, unix.ENOPROTOOPT) || errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EINVAL) {
				return
			}
			credentialErr = err
			return
		}
		uid = int(credentials.Uid)
		supported = true
	}); err != nil {
		return 0, false, err
	}
	return uid, supported, credentialErr
}
