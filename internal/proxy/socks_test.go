package proxy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"
)

func TestHandleSOCKS5Requests(t *testing.T) {
	tests := []struct {
		name    string
		request []byte
		host    string
		port    string
		wantErr error
	}{
		{
			name:    "ipv4",
			request: []byte{5, 1, 0, 1, 192, 0, 2, 10, 0, 80},
			host:    "192.0.2.10",
			port:    "80",
		},
		{
			name:    "domain",
			request: []byte{5, 1, 0, 3, 11, 'e', 'x', 'a', 'm', 'p', 'l', 'e', '.', 'c', 'o', 'm', 1, 187},
			host:    "example.com",
			port:    "443",
		},
		{
			name:    "ipv6",
			request: []byte{5, 1, 0, 4, 0x20, 0x01, 0x0d, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 53},
			host:    "2001:db8::1",
			port:    "53",
		},
		{
			name:    "empty domain",
			request: []byte{5, 1, 0, 3, 0, 0, 80},
			wantErr: ErrDomainEmpty,
		},
		{
			name:    "invalid domain",
			request: []byte{5, 1, 0, 3, 3, 'a', ' ', 'b', 0, 80},
			wantErr: ErrDomainInvalid,
		},
		{
			name:    "invalid port",
			request: []byte{5, 1, 0, 1, 192, 0, 2, 10, 0, 0},
			wantErr: ErrInvalidPort,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client, server := net.Pipe()
			defer client.Close()
			defer server.Close()
			var tunnelHost, tunnelPort string
			tunnelCalled := make(chan struct{}, 1)
			done := make(chan error, 1)
			go func() {
				done <- Handle(server, func(_ context.Context, host, port string) (net.Conn, error) {
					tunnelHost = host
					tunnelPort = port
					tunnelCalled <- struct{}{}
					return nil, errors.New("停止测试")
				})
			}()
			if _, err := client.Write([]byte{5, 1, 0}); err != nil {
				t.Fatal(err)
			}
			response := make([]byte, 2)
			if _, err := io.ReadFull(client, response); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(response, []byte{5, 0}) {
				t.Fatalf("认证响应 = %v", response)
			}
			writeDone := make(chan error, 1)
			go func() {
				_, writeErr := client.Write(test.request)
				writeDone <- writeErr
			}()
			reply := make([]byte, 10)
			if _, err := io.ReadFull(client, reply); err != nil {
				t.Fatal(err)
			}
			if reply[1] == 0 {
				t.Fatalf("隧道失败回复码 = %d，期望非零", reply[1])
			}
			err := <-done
			if test.wantErr != nil {
				if !errors.Is(err, test.wantErr) {
					t.Fatalf("错误 = %v，期望 %v", err, test.wantErr)
				}
				<-writeDone
				return
			}
			if err := <-writeDone; err != nil {
				t.Fatal(err)
			}
			if len(tunnelCalled) != 1 || tunnelHost != test.host || tunnelPort != test.port {
				t.Fatalf("目标 = %s:%s，期望 %s:%s", tunnelHost, tunnelPort, test.host, test.port)
			}
		})
	}
}

func TestHandleRejectsAuthentication(t *testing.T) {
	for _, methods := range [][]byte{{}, {2}} {
		client, server := net.Pipe()
		done := make(chan error, 1)
		go func() {
			done <- Handle(server, nil)
		}()
		request := append([]byte{5, byte(len(methods))}, methods...)
		if _, err := client.Write(request); err != nil {
			t.Fatal(err)
		}
		response := make([]byte, 2)
		if _, err := io.ReadFull(client, response); err != nil {
			t.Fatal(err)
		}
		_ = client.Close()
		if !bytes.Equal(response, []byte{5, 0xff}) {
			t.Fatalf("认证拒绝 = %v", response)
		}
		if err := <-done; !errors.Is(err, ErrAuthentication) {
			t.Fatalf("错误 = %v", err)
		}
	}
}

func TestReadDestinationIPv4(t *testing.T) {
	packet := []byte{192, 0, 2, 1, 0x1f, 0x90}
	host, port, err := readDestination(bytes.NewReader(packet), 1)
	if err != nil {
		t.Fatal(err)
	}
	if host != "192.0.2.1" || port != 8080 {
		t.Fatalf("目标 = %s:%d", host, port)
	}
}

func TestRelayHalfClose(t *testing.T) {
	address := freeTCPAddress(t)
	listener, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	leftClient, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer leftClient.Close()
	leftServer, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer leftServer.Close()

	rightListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer rightListener.Close()
	rightServer, err := net.Dial("tcp", rightListener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer rightServer.Close()
	rightClient, err := rightListener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer rightClient.Close()

	done := make(chan error, 1)
	go func() {
		done <- relay(leftServer, rightClient)
	}()
	message := []byte("hello")
	go func() {
		_, _ = leftClient.Write(message)
		_ = leftClient.(*net.TCPConn).CloseWrite()
	}()
	received := make([]byte, len(message))
	if _, err := io.ReadFull(rightServer, received); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(received, message) {
		t.Fatalf("收到 %q", received)
	}
	if _, err := rightServer.Write(message); err != nil {
		t.Fatal(err)
	}
	received = make([]byte, len(message))
	if _, err := io.ReadFull(leftClient, received); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(received, message) {
		t.Fatalf("返回 %q", received)
	}
	_ = rightServer.(*net.TCPConn).CloseWrite()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("中继没有结束")
	}
}

func freeTCPAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return address
}

func TestWriteReply(t *testing.T) {
	var output bytes.Buffer
	if err := writeReply(&output, 0); err != nil {
		t.Fatal(err)
	}
	expected := []byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	if !bytes.Equal(output.Bytes(), expected) {
		t.Fatalf("回复 = %v", output.Bytes())
	}
}

func TestServeCancellationClosesIdleConnection(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, ServeOptions{
			ListenHost: "127.0.0.1",
			ListenPort: 0,
			Tunnel: func(context.Context, string, string) (net.Conn, error) {
				return nil, errors.New("测试不建立隧道")
			},
			OnReady: func(address net.Addr) {
				ready <- address
			},
		})
	}()
	var address net.Addr
	select {
	case address = <-ready:
	case err := <-done:
		t.Fatalf("Serve 启动失败：%v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("等待 Serve 就绪超时")
	}
	connection, err := net.Dial("tcp", address.String())
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve 取消后没有退出")
	}
	_ = connection.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := connection.Read(make([]byte, 1)); err == nil {
		t.Fatal("Serve 取消后客户端连接仍然打开")
	}
}

func TestRelayContextCancellationClosesBlockedConnections(t *testing.T) {
	client, clientPeer := net.Pipe()
	remote, remotePeer := net.Pipe()
	defer clientPeer.Close()
	defer remotePeer.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- relayContext(ctx, client, remote)
	}()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("中继错误 = %v，期望 context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("取消后中继没有结束")
	}
}

func TestHandleContextKeepsRelayAfterConnectTimeout(t *testing.T) {
	synctest.Test(t, testRelayAfterConnectTimeout)
}

func testRelayAfterConnectTimeout(t *testing.T) {
	client, server := net.Pipe()
	remote, remotePeer := net.Pipe()
	defer remotePeer.Close()
	parent, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- HandleContext(parent, server, func(_ context.Context, _, _ string) (net.Conn, error) {
			return remote, nil
		})
	}()
	if _, err := client.Write([]byte{5, 1, 0}); err != nil {
		t.Fatal(err)
	}
	response := make([]byte, 2)
	if _, err := io.ReadFull(client, response); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Write([]byte{5, 1, 0, 1, 192, 0, 2, 1, 0, 80}); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 10)
	if _, err := io.ReadFull(client, reply); err != nil {
		t.Fatal(err)
	}
	time.Sleep(ConnectTimeout + 100*time.Millisecond)
	message := []byte("still-open")
	writeDone := make(chan error, 1)
	go func() {
		_, err := client.Write(message)
		writeDone <- err
	}()
	received := make([]byte, len(message))
	if _, err := io.ReadFull(remotePeer, received); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(received, message) {
		t.Fatalf("中继收到 %q", received)
	}
	if err := <-writeDone; err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("错误 = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("取消后连接没有结束")
	}
}
