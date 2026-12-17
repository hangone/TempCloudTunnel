package proxy

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

type miniSOCKS5Server struct {
	listener net.Listener
	mu       sync.Mutex
	closed   bool
}

func startMiniSOCKS5Server(t *testing.T, handle func(net.Conn)) (*miniSOCKS5Server, string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &miniSOCKS5Server{listener: listener}
	go func() {
		for {
			connection, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go func() {
				defer connection.Close()
				_ = connection.SetDeadline(time.Now().Add(5 * time.Second))
				handle(connection)
			}()
		}
	}()
	t.Cleanup(func() {
		server.mu.Lock()
		server.closed = true
		server.mu.Unlock()
		_ = listener.Close()
	})
	return server, listener.Addr().String()
}

func readSOCKS5Handshake(t *testing.T, connection net.Conn) []byte {
	t.Helper()
	header := make([]byte, 2)
	if _, err := io.ReadFull(connection, header); err != nil {
		t.Errorf("读取握手失败：%v", err)
		return nil
	}
	methods := make([]byte, int(header[1]))
	if _, err := io.ReadFull(connection, methods); err != nil {
		t.Errorf("读取认证方式失败：%v", err)
		return nil
	}
	return append(header, methods...)
}

func readSOCKS5ConnectRequest(t *testing.T, connection net.Conn) []byte {
	t.Helper()
	header := make([]byte, 4)
	if _, err := io.ReadFull(connection, header); err != nil {
		t.Errorf("读取请求头失败：%v", err)
		return nil
	}
	request := append([]byte{}, header...)
	switch header[3] {
	case 0x01:
		body := make([]byte, 4+2)
		if _, err := io.ReadFull(connection, body); err != nil {
			t.Errorf("读取 IPv4 目标失败：%v", err)
			return nil
		}
		request = append(request, body...)
	case 0x03:
		size := make([]byte, 1)
		if _, err := io.ReadFull(connection, size); err != nil {
			t.Errorf("读取域名长度失败：%v", err)
			return nil
		}
		request = append(request, size[0])
		body := make([]byte, int(size[0])+2)
		if _, err := io.ReadFull(connection, body); err != nil {
			t.Errorf("读取域名目标失败：%v", err)
			return nil
		}
		request = append(request, body...)
	case 0x04:
		body := make([]byte, 16+2)
		if _, err := io.ReadFull(connection, body); err != nil {
			t.Errorf("读取 IPv6 目标失败：%v", err)
			return nil
		}
		request = append(request, body...)
	default:
		t.Errorf("未知地址类型 %d", header[3])
		return nil
	}
	return request
}

func writeSOCKS5Reply(connection net.Conn, code byte) {
	_, _ = connection.Write([]byte{0x05, code, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
}

func TestSOCKS5DialerEncodesTargetAndRelays(t *testing.T) {
	requests := make(chan []byte, 1)
	_, address := startMiniSOCKS5Server(t, func(connection net.Conn) {
		if handshake := readSOCKS5Handshake(t, connection); !bytes.Equal(handshake, []byte{5, 1, 0}) {
			t.Errorf("握手 = %v", handshake)
		}
		if _, err := connection.Write([]byte{5, 0}); err != nil {
			t.Errorf("写认证响应失败：%v", err)
			return
		}
		requests <- readSOCKS5ConnectRequest(t, connection)
		writeSOCKS5Reply(connection, 0)
		echoed := make([]byte, 4)
		if _, err := io.ReadFull(connection, echoed); err != nil {
			return
		}
		_, _ = connection.Write(echoed)
	})
	dialer := SOCKS5Dialer{ProxyAddress: address, Timeout: 2 * time.Second}

	connection, err := dialer.DialContext(context.Background(), "tcp", "example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	request := <-requests
	expected := []byte{5, 1, 0, 3, 11, 'e', 'x', 'a', 'm', 'p', 'l', 'e', '.', 'c', 'o', 'm', 1, 187}
	if !bytes.Equal(request, expected) {
		t.Fatalf("域名请求 = %v，期望 %v", request, expected)
	}
	if _, err := connection.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	response := make([]byte, 4)
	if _, err := io.ReadFull(connection, response); err != nil {
		t.Fatal(err)
	}
	if string(response) != "ping" {
		t.Fatalf("回显 = %q", response)
	}
}

func TestSOCKS5DialerEncodesIPv4AndIPv6(t *testing.T) {
	tests := []struct {
		name     string
		network  string
		address  string
		expected []byte
	}{
		{
			name:     "ipv4",
			network:  "tcp4",
			address:  "192.0.2.10:80",
			expected: []byte{5, 1, 0, 1, 192, 0, 2, 10, 0, 80},
		},
		{
			name:     "ipv6",
			network:  "tcp6",
			address:  "[2001:db8::1]:53",
			expected: []byte{5, 1, 0, 4, 0x20, 0x01, 0x0d, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 53},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requests := make(chan []byte, 1)
			_, address := startMiniSOCKS5Server(t, func(connection net.Conn) {
				readSOCKS5Handshake(t, connection)
				_, _ = connection.Write([]byte{5, 0})
				requests <- readSOCKS5ConnectRequest(t, connection)
				writeSOCKS5Reply(connection, 0)
			})
			dialer := SOCKS5Dialer{ProxyAddress: address, Timeout: 2 * time.Second}
			connection, err := dialer.DialContext(context.Background(), test.network, test.address)
			if err != nil {
				t.Fatal(err)
			}
			_ = connection.Close()
			request := <-requests
			if !bytes.Equal(request, test.expected) {
				t.Fatalf("请求 = %v，期望 %v", request, test.expected)
			}
		})
	}
}

func TestSOCKS5DialerMapsReplyCodes(t *testing.T) {
	tests := []struct {
		code    byte
		message string
	}{
		{1, "一般失败"},
		{2, "规则拒绝"},
		{3, "网络不可达"},
		{4, "主机不可达"},
		{5, "连接被拒绝"},
		{6, "TTL 过期"},
		{7, "命令不支持"},
		{8, "地址类型不支持"},
	}
	for _, test := range tests {
		t.Run(test.message, func(t *testing.T) {
			_, address := startMiniSOCKS5Server(t, func(connection net.Conn) {
				readSOCKS5Handshake(t, connection)
				_, _ = connection.Write([]byte{5, 0})
				readSOCKS5ConnectRequest(t, connection)
				writeSOCKS5Reply(connection, test.code)
			})
			dialer := SOCKS5Dialer{ProxyAddress: address, Timeout: 2 * time.Second}
			_, err := dialer.DialContext(context.Background(), "tcp", "example.com:80")
			if !errors.Is(err, ErrSOCKS5Rejected) {
				t.Fatalf("错误 = %v，期望 ErrSOCKS5Rejected", err)
			}
			var socksErr *SOCKS5Error
			if !errors.As(err, &socksErr) {
				t.Fatalf("错误 = %v，期望 *SOCKS5Error", err)
			}
			if socksErr.Code != test.code || socksErr.Message != test.message {
				t.Fatalf("错误码 = %d %s，期望 %d %s", socksErr.Code, socksErr.Message, test.code, test.message)
			}
			if !bytes.Contains([]byte(err.Error()), []byte(test.message)) {
				t.Fatalf("错误文本 = %q", err.Error())
			}
		})
	}
}

func TestSOCKS5DialerRejectsAuthentication(t *testing.T) {
	_, address := startMiniSOCKS5Server(t, func(connection net.Conn) {
		readSOCKS5Handshake(t, connection)
		_, _ = connection.Write([]byte{5, 0xff})
	})
	dialer := SOCKS5Dialer{ProxyAddress: address, Timeout: 2 * time.Second}
	_, err := dialer.DialContext(context.Background(), "tcp", "example.com:80")
	if !errors.Is(err, ErrSOCKS5AuthUnsupported) {
		t.Fatalf("错误 = %v，期望 ErrSOCKS5AuthUnsupported", err)
	}
}

func TestSOCKS5DialerRejectsBadHandshake(t *testing.T) {
	_, address := startMiniSOCKS5Server(t, func(connection net.Conn) {
		readSOCKS5Handshake(t, connection)
		_, _ = connection.Write([]byte{4, 0})
	})
	dialer := SOCKS5Dialer{ProxyAddress: address, Timeout: 2 * time.Second}
	_, err := dialer.DialContext(context.Background(), "tcp", "example.com:80")
	if !errors.Is(err, ErrSOCKS5Handshake) {
		t.Fatalf("错误 = %v，期望 ErrSOCKS5Handshake", err)
	}
}

func TestSOCKS5DialerContextCancellation(t *testing.T) {
	handshake := make(chan struct{})
	_, address := startMiniSOCKS5Server(t, func(connection net.Conn) {
		readSOCKS5Handshake(t, connection)
		close(handshake)
		buffer := make([]byte, 1)
		_, _ = connection.Read(buffer)
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dialer := SOCKS5Dialer{ProxyAddress: address, Timeout: 5 * time.Second}
	done := make(chan error, 1)
	go func() {
		_, err := dialer.DialContext(ctx, "tcp", "example.com:80")
		done <- err
	}()
	select {
	case <-handshake:
	case <-time.After(2 * time.Second):
		t.Fatal("等待代理接收握手超时")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("错误 = %v，期望 context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("取消后拨号没有返回")
	}
}

func TestSOCKS5DialerValidatesInput(t *testing.T) {
	dialer := SOCKS5Dialer{ProxyAddress: "127.0.0.1:1"}
	if _, err := dialer.DialContext(context.Background(), "udp", "example.com:80"); err == nil {
		t.Fatal("udp 网络应当报错")
	}
	if _, err := dialer.DialContext(context.Background(), "tcp", "example.com"); err == nil {
		t.Fatal("缺少端口的地址应当报错")
	}
	if _, err := dialer.DialContext(context.Background(), "tcp", "example.com:0"); err == nil {
		t.Fatal("端口 0 应当报错")
	}
	if _, err := dialer.DialContext(context.Background(), "tcp", "example.com:70000"); err == nil {
		t.Fatal("端口 70000 应当报错")
	}
	empty := SOCKS5Dialer{}
	if _, err := empty.DialContext(context.Background(), "tcp", "example.com:80"); err == nil {
		t.Fatal("空代理地址应当报错")
	}
}

func TestSOCKS5ConnectRequestPortEncoding(t *testing.T) {
	request, err := socks5ConnectRequest("example.com", 65535)
	if err != nil {
		t.Fatal(err)
	}
	if binary.BigEndian.Uint16(request[len(request)-2:]) != 65535 {
		t.Fatalf("端口编码 = %v", request[len(request)-2:])
	}
}
