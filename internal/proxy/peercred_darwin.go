//go:build darwin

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
		credentials, err := unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
		if err != nil {
			if errors.Is(err, unix.ENOPROTOOPT) || errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EINVAL) {
				return
			}
			credentialErr = err
			return
		}
		if credentials.Uid == 0 && credentials.Ngroups == 0 {
			// macOS TCP 套接字不提供对端凭证，内核返回全零 Xucred。
			return
		}
		uid = int(credentials.Uid)
		supported = true
	}); err != nil {
		return 0, false, err
	}
	return uid, supported, credentialErr
}
