package proxy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestHostKeyFingerprintMatchesPortSeparately(t *testing.T) {
	first := newTestSigner(t)
	second := newTestSigner(t)
	knownHosts := filepath.Join(t.TempDir(), "known_hosts")
	content := "192.0.2.10:22 " + string(ssh.MarshalAuthorizedKey(first.PublicKey())) +
		"[192.0.2.10]:2222 " + string(ssh.MarshalAuthorizedKey(second.PublicKey())) +
		"192.0.2.11 " + string(ssh.MarshalAuthorizedKey(first.PublicKey()))
	if err := os.WriteFile(knownHosts, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	firstPrint, err := HostKeyFingerprint(knownHosts, "192.0.2.10", 22)
	if err != nil {
		t.Fatal(err)
	}
	secondPrint, err := HostKeyFingerprint(knownHosts, "192.0.2.10", 2222)
	if err != nil {
		t.Fatal(err)
	}
	if firstPrint == "" || secondPrint == "" || firstPrint == secondPrint {
		t.Fatalf("端口主机键指纹 = %q / %q", firstPrint, secondPrint)
	}
	for _, test := range []struct {
		host string
		port int
	}{
		{"192.0.2.10", 2200},
		{"192.0.2.11", 2200},
	} {
		fingerprint, err := HostKeyFingerprint(knownHosts, test.host, test.port)
		if err != nil || fingerprint != "" {
			t.Fatalf("HostKeyFingerprint(%s, %d) = %q, %v，期望空结果", test.host, test.port, fingerprint, err)
		}
	}
	defaultPort, err := HostKeyFingerprint(knownHosts, "192.0.2.11", 22)
	if err != nil || defaultPort != firstPrint {
		t.Fatalf("裸主机名 22 端口指纹 = %q, %v，期望 %q", defaultPort, err, firstPrint)
	}
}

func TestNewSSHTunnelNormalizesKeepalive(t *testing.T) {
	for _, value := range []time.Duration{0, -time.Second} {
		tunnel := NewSSHTunnel(SSHOptions{KeepaliveInterval: value})
		if tunnel.options.KeepaliveInterval != SSHKeepaliveInterval {
			t.Fatalf("KeepaliveInterval(%s) = %s，期望 %s", value, tunnel.options.KeepaliveInterval, SSHKeepaliveInterval)
		}
	}
	custom := 3 * time.Second
	if tunnel := NewSSHTunnel(SSHOptions{KeepaliveInterval: custom}); tunnel.options.KeepaliveInterval != custom {
		t.Fatalf("正值 KeepaliveInterval = %s", tunnel.options.KeepaliveInterval)
	}
}

func startTestSSHTunnel(t *testing.T) *SSHTunnel {
	t.Helper()
	server := newStallSSHServer(t, newTestSigner(t))
	t.Cleanup(func() { _ = server.Close() })
	host, portText, err := net.SplitHostPort(server.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	tunnel := NewSSHTunnel(SSHOptions{
		Host:             host,
		Port:             port,
		User:             "ubuntu",
		Password:         "secret",
		KnownHostsFile:   filepath.Join(t.TempDir(), "known_hosts"),
		AcceptNewHostKey: true,
		ConnectTimeout:   2 * time.Second,
	})
	t.Cleanup(func() { _ = tunnel.Close() })
	return tunnel
}

func TestSSHTunnelStartRejectsDuplicateAndClosed(t *testing.T) {
	tunnel := startTestSSHTunnel(t)
	if err := tunnel.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	shared, err := tunnel.currentClient()
	if err != nil {
		t.Fatal(err)
	}
	if err := tunnel.Start(context.Background()); !errors.Is(err, ErrSSHPermanent) {
		t.Fatalf("重复 Start 错误 = %v，期望 ErrSSHPermanent", err)
	}
	current, err := tunnel.currentClient()
	if err != nil || current != shared {
		t.Fatalf("重复 Start 后 client = %p，原 client = %p，错误 = %v", current, shared, err)
	}
	if err := tunnel.Close(); err != nil {
		t.Fatal(err)
	}
	if err := tunnel.Start(context.Background()); !errors.Is(err, ErrSSHPermanent) {
		t.Fatalf("关闭后 Start 错误 = %v，期望 ErrSSHPermanent", err)
	}
}

func TestSSHTunnelReconnectClearsOldFailure(t *testing.T) {
	tunnel := startTestSSHTunnel(t)
	if err := tunnel.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	client, err := tunnel.currentClient()
	if err != nil {
		t.Fatal(err)
	}
	tunnel.markFailed(client, errors.New("网络断开"))
	if tunnel.Failure() == nil {
		t.Fatal("标记失败后 Failure 为空")
	}
	select {
	case <-tunnel.Failures():
	default:
		t.Fatal("标记失败后没有通知 Failures")
	}
	if err := tunnel.reconnect(context.Background()); err != nil {
		t.Fatalf("重建隧道失败：%v", err)
	}
	if tunnel.Failure() != nil {
		t.Fatalf("重连成功后仍有失败状态：%v", tunnel.Failure())
	}
	select {
	case failure := <-tunnel.Failures():
		t.Fatalf("重连成功后仍保留旧失败：%v", failure)
	default:
	}

	sendFailure(tunnel.keepalive, errors.New("残留失败"))
	if err := tunnel.reconnect(context.Background()); err != nil {
		t.Fatalf("探测重连失败：%v", err)
	}
	select {
	case failure := <-tunnel.Failures():
		t.Fatalf("探测成功后仍保留旧失败：%v", failure)
	default:
	}
}

func TestSSHTunnelStartWithRetryStopsOnPermanentError(t *testing.T) {
	tunnel := NewSSHTunnel(SSHOptions{Password: ""})
	attempts := 0
	err := tunnel.StartWithRetry(context.Background(), time.Millisecond, func(error) { attempts++ })
	if !errors.Is(err, ErrSSHPermanent) {
		t.Fatalf("错误 = %v，期望 ErrSSHPermanent", err)
	}
	if attempts != 0 {
		t.Fatalf("永久错误仍回调重试 %d 次", attempts)
	}
}

func TestSSHTunnelDialRejectsInvalidPort(t *testing.T) {
	tunnel := NewSSHTunnel(SSHOptions{})
	for _, port := range []string{"0", "-1", "65536", "abc", ""} {
		if _, err := tunnel.DialContext(context.Background(), "example.com", port); err == nil ||
			!strings.Contains(err.Error(), "目标端口") {
			t.Fatalf("DialContext 端口 %q 错误 = %v", port, err)
		}
	}
}

func TestSOCKS5DialerKeepsConnectionAfterContextCancel(t *testing.T) {
	_, address := startMiniSOCKS5Server(t, func(connection net.Conn) {
		readSOCKS5Handshake(t, connection)
		_, _ = connection.Write([]byte{5, 0})
		readSOCKS5ConnectRequest(t, connection)
		writeSOCKS5Reply(connection, 0)
		buffer := make([]byte, 4)
		if _, err := io.ReadFull(connection, buffer); err != nil {
			return
		}
		_, _ = connection.Write(buffer)
	})
	ctx, cancel := context.WithCancel(context.Background())
	dialer := SOCKS5Dialer{ProxyAddress: address, Timeout: 2 * time.Second}
	connection, err := dialer.DialContext(ctx, "tcp", "example.com:80")
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	cancel()
	time.Sleep(20 * time.Millisecond)
	_ = connection.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := connection.Write([]byte("ping")); err != nil {
		t.Fatalf("取消后写入失败：%v", err)
	}
	response := make([]byte, 4)
	if _, err := io.ReadFull(connection, response); err != nil {
		t.Fatalf("取消后读取失败：%v", err)
	}
	if string(response) != "ping" {
		t.Fatalf("回显 = %q", response)
	}
}

func TestSOCKS5DialerRejectsMalformedReplies(t *testing.T) {
	cases := []struct {
		name         string
		methodReply  []byte
		connectReply []byte
		wantCode     byte
	}{
		{name: "版本错误", methodReply: []byte{4, 0}},
		{name: "不支持的认证方式", methodReply: []byte{5, 2}},
		{name: "保留字段非零", methodReply: []byte{5, 0}, connectReply: []byte{5, 0, 1, 1, 0, 0, 0, 0, 0, 0}},
		{name: "地址类型不支持", methodReply: []byte{5, 0}, connectReply: []byte{5, 0, 0, 5}},
		{name: "地址被截断", methodReply: []byte{5, 0}, connectReply: []byte{5, 0, 0, 1, 1, 2}},
		{name: "连接被拒绝", methodReply: []byte{5, 0}, connectReply: []byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0}, wantCode: 5},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			_, address := startMiniSOCKS5Server(t, func(connection net.Conn) {
				readSOCKS5Handshake(t, connection)
				_, _ = connection.Write(test.methodReply)
				if len(test.methodReply) != 2 || test.methodReply[0] != 5 || test.methodReply[1] != 0 {
					return
				}
				readSOCKS5ConnectRequest(t, connection)
				if test.connectReply != nil {
					_, _ = connection.Write(test.connectReply)
				}
			})
			dialer := SOCKS5Dialer{ProxyAddress: address, Timeout: 2 * time.Second}
			_, err := dialer.DialContext(context.Background(), "tcp", "example.com:80")
			if err == nil {
				t.Fatal("畸形响应未返回错误")
			}
			if test.wantCode != 0 {
				var socksErr *SOCKS5Error
				if !errors.As(err, &socksErr) || socksErr.Code != test.wantCode {
					t.Fatalf("错误 = %v，期望 SOCKS5Error %d", err, test.wantCode)
				}
				return
			}
			if !errors.Is(err, ErrSOCKS5Handshake) {
				t.Fatalf("错误 = %v，期望 ErrSOCKS5Handshake", err)
			}
		})
	}
}

func TestSOCKS5HandleProtocolRejections(t *testing.T) {
	t.Run("握手版本错误", func(t *testing.T) {
		client, server := net.Pipe()
		defer client.Close()
		done := make(chan error, 1)
		go func() { done <- Handle(server, nil) }()
		_, _ = client.Write([]byte{4, 1, 0})
		if err := <-done; !errors.Is(err, ErrProtocolVersion) {
			t.Fatalf("错误 = %v，期望 ErrProtocolVersion", err)
		}
	})
	for _, test := range []struct {
		name    string
		request []byte
		code    byte
		wantErr error
	}{
		{"请求版本错误", []byte{4, 1, 0, 1, 192, 0, 2, 1, 0, 80}, 1, ErrProtocolVersion},
		{"保留字段非零", []byte{5, 1, 1, 1, 192, 0, 2, 1, 0, 80}, 1, ErrProtocolVersion},
		{"不支持的 BIND 命令", []byte{5, 2, 0, 1, 192, 0, 2, 1, 0, 80}, 7, ErrCommand},
		{"不支持的地址类型", []byte{5, 1, 0, 5}, 8, ErrAddressType},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, server := net.Pipe()
			defer client.Close()
			done := make(chan error, 1)
			go func() { done <- Handle(server, nil) }()
			if _, err := client.Write([]byte{5, 1, 0}); err != nil {
				t.Fatal(err)
			}
			method := make([]byte, 2)
			if _, err := io.ReadFull(client, method); err != nil || !bytes.Equal(method, []byte{5, 0}) {
				t.Fatalf("认证响应 = %v，错误 = %v", method, err)
			}
			_ = client.SetDeadline(time.Now().Add(2 * time.Second))
			go func() {
				_, _ = client.Write(test.request)
			}()
			reply := make([]byte, 10)
			if _, err := io.ReadFull(client, reply); err != nil {
				t.Fatal(err)
			}
			if reply[0] != 5 || reply[1] != test.code {
				t.Fatalf("回复 = %v，期望 REP=%d", reply, test.code)
			}
			if err := <-done; !errors.Is(err, test.wantErr) {
				t.Fatalf("错误 = %v，期望 %v", err, test.wantErr)
			}
		})
	}
	t.Run("HTTP CONNECT 被拒绝", func(t *testing.T) {
		client, server := net.Pipe()
		done := make(chan error, 1)
		go func() { done <- Handle(server, nil) }()
		_, _ = io.WriteString(client, "CONNECT example.com:443 HTTP/1.1\r\n\r\n")
		_ = client.Close()
		if err := <-done; !errors.Is(err, ErrProtocolVersion) {
			t.Fatalf("错误 = %v，期望 ErrProtocolVersion", err)
		}
	})
}

func TestSOCKS5HandleRelaysAfterSuccessfulConnect(t *testing.T) {
	client, server := net.Pipe()
	remote, peer := net.Pipe()
	defer peer.Close()
	go func() {
		buffer := make([]byte, 4)
		if _, err := io.ReadFull(peer, buffer); err != nil {
			return
		}
		_, _ = peer.Write(buffer)
	}()
	done := make(chan error, 1)
	go func() {
		done <- Handle(server, func(context.Context, string, string) (net.Conn, error) {
			return remote, nil
		})
	}()
	_ = client.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := client.Write([]byte{5, 1, 0}); err != nil {
		t.Fatal(err)
	}
	method := make([]byte, 2)
	if _, err := io.ReadFull(client, method); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Write([]byte{5, 1, 0, 1, 192, 0, 2, 1, 0, 80}); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 10)
	if _, err := io.ReadFull(client, reply); err != nil {
		t.Fatal(err)
	}
	if reply[1] != 0 {
		t.Fatalf("连接回复 = %v", reply)
	}
	if _, err := client.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	echo := make([]byte, 4)
	if _, err := io.ReadFull(client, echo); err != nil {
		t.Fatal(err)
	}
	if string(echo) != "ping" {
		t.Fatalf("中继回显 = %q", echo)
	}
	_ = client.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("关闭客户端后 Handle 没有退出")
	}
}

func TestServeForwardPropagatesTargetAndReleasesSlot(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan net.Addr, 1)
	targets := make(chan string, 4)
	var tunnelCalls atomic.Int32
	tunnel := func(tunnelCtx context.Context, host, port string) (net.Conn, error) {
		tunnelCalls.Add(1)
		targets <- net.JoinHostPort(host, port)
		local, peer := net.Pipe()
		go func() {
			defer peer.Close()
			<-tunnelCtx.Done()
		}()
		return local, nil
	}
	done := make(chan error, 1)
	go func() {
		done <- ServeForward(ctx, ForwardOptions{
			ListenHost: "127.0.0.1",
			ListenPort: 0,
			TargetHost: "target.internal",
			TargetPort: 22,
			MaxConns:   1,
			Tunnel:     tunnel,
			OnReady:    func(address net.Addr) { ready <- address },
		})
	}()
	var address net.Addr
	select {
	case address = <-ready:
	case <-time.After(2 * time.Second):
		t.Fatal("ServeForward 未就绪")
	}
	first, err := net.Dial("tcp", address.String())
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	select {
	case target := <-targets:
		if target != "target.internal:22" {
			t.Fatalf("隧道目标 = %q，期望 target.internal:22", target)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未调用隧道建立连接")
	}
	second, err := net.Dial("tcp", address.String())
	if err != nil {
		t.Fatal(err)
	}
	_ = second.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := second.Read(make([]byte, 1)); err == nil {
		t.Fatal("超过 MaxConns 的连接仍被转发")
	}
	_ = second.Close()
	if tunnelCalls.Load() != 1 {
		t.Fatalf("超限连接调用了隧道：%d 次", tunnelCalls.Load())
	}
	_ = first.Close()
	deadline := time.Now().Add(2 * time.Second)
	for tunnelCalls.Load() < 2 && time.Now().Before(deadline) {
		third, err := net.Dial("tcp", address.String())
		if err == nil {
			_ = third.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
			_, _ = third.Read(make([]byte, 1))
			_ = third.Close()
		}
		time.Sleep(20 * time.Millisecond)
	}
	if tunnelCalls.Load() < 2 {
		t.Fatal("连接关闭后并发槽位未释放")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("取消后 ServeForward 返回 %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("取消后 ServeForward 未退出")
	}
}

func TestSSHTunnelDirectTCPIPEndToEnd(t *testing.T) {
	echoListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoListener.Close()
	go func() {
		for {
			connection, acceptErr := echoListener.Accept()
			if acceptErr != nil {
				return
			}
			go func() {
				defer connection.Close()
				buffer := make([]byte, 64)
				for {
					count, readErr := connection.Read(buffer)
					if count > 0 {
						if _, writeErr := connection.Write(buffer[:count]); writeErr != nil {
							return
						}
					}
					if readErr != nil {
						return
					}
				}
			}()
		}
	}()

	configuration := &ssh.ServerConfig{
		PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil },
	}
	configuration.AddHostKey(newTestSigner(t))
	sshListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer sshListener.Close()
	go func() {
		for {
			raw, acceptErr := sshListener.Accept()
			if acceptErr != nil {
				return
			}
			go func() {
				defer raw.Close()
				serverConn, channels, requests, handshakeErr := ssh.NewServerConn(raw, configuration)
				if handshakeErr != nil {
					return
				}
				defer serverConn.Close()
				go ssh.DiscardRequests(requests)
				for incoming := range channels {
					if incoming.ChannelType() != "direct-tcpip" {
						_ = incoming.Reject(ssh.UnknownChannelType, "unsupported")
						continue
					}
					var payload directTCPIPPayload
					if err := ssh.Unmarshal(incoming.ExtraData(), &payload); err != nil {
						_ = incoming.Reject(ssh.ConnectionFailed, "bad payload")
						continue
					}
					target := net.JoinHostPort(payload.Raddr, strconv.Itoa(int(payload.Rport)))
					targetConn, dialErr := net.DialTimeout("tcp", target, 2*time.Second)
					if dialErr != nil {
						_ = incoming.Reject(ssh.ConnectionFailed, dialErr.Error())
						continue
					}
					channel, channelRequests, acceptErr := incoming.Accept()
					if acceptErr != nil {
						_ = targetConn.Close()
						continue
					}
					go ssh.DiscardRequests(channelRequests)
					go func() {
						defer channel.Close()
						defer targetConn.Close()
						go io.Copy(channel, targetConn)
						_, _ = io.Copy(targetConn, channel)
					}()
				}
			}()
		}
	}()

	host, portText, err := net.SplitHostPort(sshListener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	tunnel := NewSSHTunnel(SSHOptions{
		Host:             host,
		Port:             port,
		User:             "ubuntu",
		Password:         "secret",
		KnownHostsFile:   filepath.Join(t.TempDir(), "known_hosts"),
		AcceptNewHostKey: true,
		ConnectTimeout:   2 * time.Second,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := tunnel.Start(ctx); err != nil {
		t.Fatalf("启动 SSH 隧道失败：%v", err)
	}
	defer tunnel.Close()
	echoHost, echoPort, err := net.SplitHostPort(echoListener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	connection, err := tunnel.DialContext(ctx, echoHost, echoPort)
	if err != nil {
		t.Fatalf("打开 direct-tcpip 通道失败：%v", err)
	}
	defer connection.Close()
	if connection.RemoteAddr().String() != net.JoinHostPort(echoHost, echoPort) {
		t.Fatalf("通道远端地址 = %q", connection.RemoteAddr().String())
	}
	_ = connection.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := connection.Write([]byte("tunnel")); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 6)
	if _, err := io.ReadFull(connection, reply); err != nil {
		t.Fatal(err)
	}
	if string(reply) != "tunnel" {
		t.Fatalf("通道回显 = %q", reply)
	}
}
