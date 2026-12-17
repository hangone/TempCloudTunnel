package proxy

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// bannerStallServer 接受 TCP 连接后保持静默，模拟 SSH banner 卡死的服务端。
func bannerStallServer(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var connections []net.Conn
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			connection, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			connections = append(connections, connection)
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
		for _, connection := range connections {
			_ = connection.Close()
		}
	})
	return listener.Addr().String()
}

func TestConnectTimesOutWhenBannerStalls(t *testing.T) {
	address := bannerStallServer(t)
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	tunnel := &SSHTunnel{
		options: SSHOptions{
			Host:           host,
			Port:           port,
			User:           "ubuntu",
			Password:       "secret",
			KnownHostsFile: t.TempDir() + "/known_hosts",
			ConnectTimeout: 300 * time.Millisecond,
		},
		keepalive: make(chan error, 1),
	}
	started := time.Now()
	client, err := tunnel.connect(context.Background())
	elapsed := time.Since(started)
	if err == nil {
		_ = client.Close()
		t.Fatal("banner 卡死时握手应当失败")
	}
	if elapsed > 5*time.Second {
		t.Fatalf("握手耗时 %s，没有使用 ConnectTimeout", elapsed)
	}
}

func TestIsSSHFailureClassifiesChannelErrors(t *testing.T) {
	channelErr := &ssh.OpenChannelError{Reason: ssh.ConnectionFailed, Message: "connection closed by target"}
	if isSSHFailure(channelErr) {
		t.Fatal("通道级错误被误判为隧道失败")
	}
	wrapped := errors.Join(errors.New("打开通道"), channelErr)
	if isSSHFailure(wrapped) {
		t.Fatal("被包装的通道级错误被误判为隧道失败")
	}
	if !isSSHFailure(io.EOF) {
		t.Fatal("io.EOF 应判定为隧道失败")
	}
	if !isSSHFailure(&net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded}) {
		t.Fatal("网络错误应判定为隧道失败")
	}
	if isSSHFailure(errors.New("ssh: handshake failed")) {
		t.Fatal("普通错误不应判定为隧道失败")
	}
}

func TestReconnectCancelKeepsSharedClient(t *testing.T) {
	signer := newTestSigner(t)
	server := newStallSSHServer(t, signer)
	defer server.Close()
	host, portText, err := net.SplitHostPort(server.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	knownHosts := t.TempDir() + "/known_hosts"
	tunnel := NewSSHTunnel(SSHOptions{
		Host:             host,
		Port:             port,
		User:             "ubuntu",
		Password:         "secret",
		KnownHostsFile:   knownHosts,
		AcceptNewHostKey: true,
		ConnectTimeout:   2 * time.Second,
	})
	if err := tunnel.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer tunnel.Close()
	shared, err := tunnel.currentClient()
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := tunnel.reconnect(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("reconnect 错误 = %v，期望 context.Canceled", err)
	}
	current, err := tunnel.currentClient()
	if err != nil {
		t.Fatalf("取消后共享 client 丢失：%v", err)
	}
	if current != shared {
		t.Fatal("取消后共享 client 被替换")
	}
	if tunnel.Failure() != nil {
		t.Fatalf("取消后隧道被标记失败：%v", tunnel.Failure())
	}
}

func TestServeAcceptedReturnsOnAcceptError(t *testing.T) {
	listener := &failingListener{
		closed: make(chan struct{}),
		err:    errors.New("accept 失败"),
	}
	tunnel := func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("测试不建立隧道")
	}
	doneCalls := make(chan error, 1)
	result := make(chan error, 1)
	go func() {
		result <- serveAccepted(context.Background(), listener, ServeOptions{
			Tunnel: tunnel,
			OnDone: func(err error) {
				doneCalls <- err
			},
		})
	}()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("Accept 失败时应当返回错误")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Accept 失败后 Serve 没有返回")
	}
	if !listener.isClosed() {
		t.Fatal("Accept 失败后 listener 没有关闭")
	}
	select {
	case err := <-doneCalls:
		if err == nil {
			t.Fatal("OnDone 应当收到错误")
		}
	case <-time.After(time.Second):
		t.Fatal("OnDone 没有调用")
	}
}

func TestServeForwardLimitsConcurrentTunnels(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan net.Addr, 1)
	done := make(chan error, 1)
	var started atomic.Int32
	tunnel := func(tunnelCtx context.Context, _, _ string) (net.Conn, error) {
		started.Add(1)
		local, peer := net.Pipe()
		go func() {
			defer peer.Close()
			<-tunnelCtx.Done()
		}()
		return local, nil
	}
	go func() {
		done <- ServeForward(ctx, ForwardOptions{
			ListenPort: 0,
			TargetHost: "target.internal",
			TargetPort: 22,
			Tunnel:     tunnel,
			MaxConns:   2,
			OnReady: func(address net.Addr) {
				ready <- address
			},
		})
	}()
	var address net.Addr
	select {
	case address = <-ready:
	case <-time.After(2 * time.Second):
		t.Fatal("OnReady 没有调用")
	}
	clients := make([]net.Conn, 0, 4)
	defer func() {
		for _, client := range clients {
			_ = client.Close()
		}
	}()
	for index := 0; index < 4; index++ {
		connection, err := net.Dial("tcp", address.String())
		if err != nil {
			t.Fatal(err)
		}
		clients = append(clients, connection)
	}
	deadline := time.Now().Add(2 * time.Second)
	for started.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	if count := started.Load(); count > 2 {
		t.Fatalf("并发隧道数 = %d，超过上限 2", count)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ServeForward 返回 %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("取消后 ServeForward 没有退出")
	}
}

func TestServeForwardUsesConnectTimeout(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan net.Addr, 1)
	done := make(chan error, 1)
	tunnelDeadline := make(chan bool, 1)
	tunnel := func(tunnelCtx context.Context, _, _ string) (net.Conn, error) {
		deadline, ok := tunnelCtx.Deadline()
		hasDeadline := ok && time.Until(deadline) <= ConnectTimeout+time.Second
		tunnelDeadline <- hasDeadline
		return nil, errors.New("测试拒绝建立隧道")
	}
	go func() {
		done <- ServeForward(ctx, ForwardOptions{
			ListenPort: 0,
			TargetHost: "target.internal",
			TargetPort: 22,
			Tunnel:     tunnel,
			OnReady: func(address net.Addr) {
				ready <- address
			},
		})
	}()
	var address net.Addr
	select {
	case address = <-ready:
	case err := <-done:
		t.Fatalf("ServeForward startup: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("ServeForward startup timed out")
	}
	connection, err := net.Dial("tcp", address.String())
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	select {
	case hasDeadline := <-tunnelDeadline:
		if !hasDeadline {
			t.Fatal("隧道调用 ctx 没有携带 ConnectTimeout")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("没有调用隧道")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ServeForward 返回 %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("取消后 ServeForward 没有退出")
	}
}

func TestTunnelFailureReplyMapping(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		expected byte
	}{
		{name: "deadline", err: context.DeadlineExceeded, expected: 4},
		{name: "canceled", err: context.Canceled, expected: 1},
		{name: "dns", err: &net.DNSError{Name: "example.invalid", IsNotFound: true}, expected: 4},
		{name: "dns timeout", err: &net.DNSError{Name: "example.invalid", IsTimeout: true}, expected: 4},
		{name: "network timeout", err: os.ErrDeadlineExceeded, expected: 4},
		{
			name:     "operation timeout",
			err:      &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded},
			expected: 4,
		},
		{
			name:     "connection refused",
			err:      &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)},
			expected: 5,
		},
		{
			name:     "network unreachable",
			err:      &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ENETUNREACH)},
			expected: 3,
		},
		{
			name:     "host unreachable",
			err:      &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.EHOSTUNREACH)},
			expected: 4,
		},
		{
			name:     "ssh connection failed",
			err:      &ssh.OpenChannelError{Reason: ssh.ConnectionFailed, Message: "连接被拒绝"},
			expected: 5,
		},
		{
			name:     "ssh resource shortage",
			err:      &ssh.OpenChannelError{Reason: ssh.ResourceShortage, Message: "资源不足"},
			expected: 1,
		},
		{
			name:     "ssh unknown channel type",
			err:      &ssh.OpenChannelError{Reason: ssh.UnknownChannelType, Message: "未知通道"},
			expected: 1,
		},
		{name: "unknown", err: errors.New("其它错误"), expected: 1},
		{name: "nil", err: nil, expected: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if actual := tunnelFailureReply(test.err); actual != test.expected {
				t.Fatalf("REP = %d，期望 %d", actual, test.expected)
			}
		})
	}
}

type failingListener struct {
	closed chan struct{}
	err    error
	once   atomic.Bool
}

func (listener *failingListener) Accept() (net.Conn, error) {
	return nil, listener.err
}

func (listener *failingListener) Close() error {
	if listener.once.CompareAndSwap(false, true) {
		close(listener.closed)
	}
	return nil
}

func (listener *failingListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1080}
}

func (listener *failingListener) isClosed() bool {
	select {
	case <-listener.closed:
		return true
	default:
		return false
	}
}

// stallSSHServer 提供能完成 SSH 握手但永不应答 keepalive 的服务端。
func newStallSSHServer(t *testing.T, signer ssh.Signer) net.Listener {
	t.Helper()
	configuration := &ssh.ServerConfig{
		PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) {
			return nil, nil
		},
	}
	configuration.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			connection, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go func() {
				defer connection.Close()
				serverConn, channels, requests, handshakeErr := ssh.NewServerConn(connection, configuration)
				if handshakeErr != nil {
					return
				}
				_ = serverConn
				go ssh.DiscardRequests(requests)
				for channel := range channels {
					_ = channel.Reject(ssh.Prohibited, "测试不支持通道")
				}
			}()
		}
	}()
	return listener
}

func newTestSigner(t *testing.T) ssh.Signer {
	t.Helper()
	path := t.TempDir() + "/host_key"
	writeTestKey(t, path)
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.ParsePrivateKey(content)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}
