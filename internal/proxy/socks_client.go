package proxy

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

var (
	ErrSOCKS5Handshake       = errors.New("SOCKS5 握手失败")
	ErrSOCKS5Rejected        = errors.New("SOCKS5 请求被拒绝")
	ErrSOCKS5AuthUnsupported = errors.New("SOCKS5 代理要求认证，客户端只支持无认证")
)

type SOCKS5Dialer struct {
	ProxyAddress string
	Timeout      time.Duration
}

type SOCKS5Error struct {
	Code    byte
	Message string
}

func (e *SOCKS5Error) Error() string {
	return fmt.Sprintf("SOCKS5 代理拒绝请求：%s（REP=%d）", e.Message, e.Code)
}

func (e *SOCKS5Error) Unwrap() error {
	return ErrSOCKS5Rejected
}

func (d SOCKS5Dialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	switch network {
	case "tcp", "tcp4", "tcp6":
	default:
		return nil, fmt.Errorf("SOCKS5 拨号不支持网络 %q，只支持 tcp、tcp4、tcp6", network)
	}
	host, port, err := splitSOCKS5Target(address)
	if err != nil {
		return nil, err
	}
	proxyAddress := strings.TrimSpace(d.ProxyAddress)
	if proxyAddress == "" {
		return nil, errors.New("SOCKS5 代理地址为空")
	}
	if _, _, err := net.SplitHostPort(proxyAddress); err != nil {
		return nil, fmt.Errorf("SOCKS5 代理地址 %q 无效：%v", proxyAddress, err)
	}
	timeout := d.Timeout
	if timeout <= 0 {
		timeout = ConnectTimeout
	}
	dialer := net.Dialer{Timeout: timeout}
	connection, err := dialer.DialContext(ctx, "tcp", proxyAddress)
	if err != nil {
		return nil, fmt.Errorf("连接 SOCKS5 代理 %s 失败：%w", proxyAddress, err)
	}
	deadline := time.Now().Add(timeout)
	if contextDeadline, ok := ctx.Deadline(); ok && contextDeadline.Before(deadline) {
		deadline = contextDeadline
	}
	_ = connection.SetDeadline(deadline)
	stopWatch := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			_ = connection.Close()
		case <-stopWatch:
		}
	}()
	handshakeErr := socks5Handshake(connection, host, port)
	close(stopWatch)
	<-watchDone
	if handshakeErr != nil {
		_ = connection.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, handshakeErr
	}
	if ctx.Err() != nil {
		_ = connection.Close()
		return nil, ctx.Err()
	}
	_ = connection.SetDeadline(time.Time{})
	return connection, nil
}

func splitSOCKS5Target(address string) (string, int, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return "", 0, fmt.Errorf("SOCKS5 目标地址 %q 无效：%v", address, err)
	}
	if host == "" {
		return "", 0, errors.New("SOCKS5 目标主机为空")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("SOCKS5 目标端口 %q 无效", portText)
	}
	return host, port, nil
}

func socks5Handshake(connection net.Conn, host string, port int) error {
	if _, err := connection.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		return fmt.Errorf("%w：发送认证请求失败：%v", ErrSOCKS5Handshake, err)
	}
	method := make([]byte, 2)
	if _, err := io.ReadFull(connection, method); err != nil {
		return fmt.Errorf("%w：读取认证响应失败：%v", ErrSOCKS5Handshake, err)
	}
	if method[0] != 0x05 {
		return fmt.Errorf("%w：认证响应版本为 %d", ErrSOCKS5Handshake, method[0])
	}
	switch method[1] {
	case 0x00:
	case 0xFF:
		return fmt.Errorf("%w：代理返回 0xFF", ErrSOCKS5AuthUnsupported)
	default:
		return fmt.Errorf("%w：代理选择了不支持的认证方式 %d", ErrSOCKS5Handshake, method[1])
	}
	request, err := socks5ConnectRequest(host, port)
	if err != nil {
		return err
	}
	if _, err := connection.Write(request); err != nil {
		return fmt.Errorf("%w：发送连接请求失败：%v", ErrSOCKS5Handshake, err)
	}
	return socks5ReadReply(connection)
}

func socks5ConnectRequest(host string, port int) ([]byte, error) {
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("SOCKS5 目标端口 %d 无效", port)
	}
	request := []byte{0x05, 0x01, 0x00}
	if ip := net.ParseIP(host); ip != nil {
		if ipv4 := ip.To4(); ipv4 != nil {
			request = append(request, 0x01)
			request = append(request, ipv4...)
		} else {
			request = append(request, 0x04)
			request = append(request, ip.To16()...)
		}
	} else {
		if err := validateDomain(host); err != nil {
			return nil, err
		}
		request = append(request, 0x03, byte(len(host)))
		request = append(request, host...)
	}
	portBytes := make([]byte, 2)
	binary.BigEndian.PutUint16(portBytes, uint16(port))
	request = append(request, portBytes...)
	return request, nil
}

func socks5ReadReply(connection net.Conn) error {
	header := make([]byte, 4)
	if _, err := io.ReadFull(connection, header); err != nil {
		return fmt.Errorf("%w：读取连接响应失败：%v", ErrSOCKS5Handshake, err)
	}
	if header[0] != 0x05 {
		return fmt.Errorf("%w：连接响应版本为 %d", ErrSOCKS5Handshake, header[0])
	}
	if header[2] != 0x00 {
		return fmt.Errorf("%w：连接响应保留字段为 %d", ErrSOCKS5Handshake, header[2])
	}
	length := 0
	switch header[3] {
	case 0x01:
		length = 4
	case 0x03:
		size := make([]byte, 1)
		if _, err := io.ReadFull(connection, size); err != nil {
			return fmt.Errorf("%w：读取响应域名长度失败：%v", ErrSOCKS5Handshake, err)
		}
		length = int(size[0])
	case 0x04:
		length = 16
	default:
		return fmt.Errorf("%w：连接响应地址类型 %d 不受支持", ErrSOCKS5Handshake, header[3])
	}
	if _, err := io.ReadFull(connection, make([]byte, length+2)); err != nil {
		return fmt.Errorf("%w：读取连接响应地址失败：%v", ErrSOCKS5Handshake, err)
	}
	if header[1] != 0x00 {
		return &SOCKS5Error{Code: header[1], Message: socks5ReplyMessage(header[1])}
	}
	return nil
}

func socks5ReplyMessage(code byte) string {
	switch code {
	case 1:
		return "一般失败"
	case 2:
		return "规则拒绝"
	case 3:
		return "网络不可达"
	case 4:
		return "主机不可达"
	case 5:
		return "连接被拒绝"
	case 6:
		return "TTL 过期"
	case 7:
		return "命令不支持"
	case 8:
		return "地址类型不支持"
	default:
		return "未知错误"
	}
}
