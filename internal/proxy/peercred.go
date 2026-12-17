package proxy

import (
	"fmt"
	"net"
	"os"
)

// verifyPeerUser 校验本机 TCP 对端与当前进程使用同一用户 ID。
// net.Pipe 等非 TCP 连接以及无法读取凭证的平台直接放行。
func verifyPeerUser(connection net.Conn) error {
	tcpConnection, ok := connection.(*net.TCPConn)
	if !ok {
		return nil
	}
	uid, supported, err := tcpPeerUID(tcpConnection)
	if err != nil {
		return fmt.Errorf("读取 TCP 对端凭证失败：%w", err)
	}
	if !supported {
		return nil
	}
	return verifyPeerUID(uid)
}

func verifyPeerUID(uid int) error {
	if current := os.Getuid(); uid != current {
		return fmt.Errorf("SOCKS5 拒绝其它用户进程的连接：对端 UID=%d，当前 UID=%d", uid, current)
	}
	return nil
}
