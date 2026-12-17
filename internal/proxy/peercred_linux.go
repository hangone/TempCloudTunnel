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
		uid, supported = ucredUID(credentials)
	}); err != nil {
		return 0, false, err
	}
	return uid, supported, credentialErr
}

// ucredUID 把 SO_PEERCRED 返回的 UID 转换为进程 UID。
// Linux 对 TCP 套接字不提供对端凭据，内核返回 UID -1，此时按不支持处理。
func ucredUID(credentials *unix.Ucred) (int, bool) {
	if credentials == nil || credentials.Uid == ^uint32(0) {
		return 0, false
	}
	return int(credentials.Uid), true
}
