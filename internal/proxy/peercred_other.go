//go:build !darwin && !linux

package proxy

import "net"

func tcpPeerUID(*net.TCPConn) (int, bool, error) {
	return 0, false, nil
}
