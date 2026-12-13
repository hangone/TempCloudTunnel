package proxy

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

func startPipeEchoTunnel(t *testing.T) TunnelFactory {
	t.Helper()
	return func(ctx context.Context, _, _ string) (net.Conn, error) {
		local, peer := net.Pipe()
		go func() {
			defer peer.Close()
			buffer := make([]byte, 4096)
			for {
				read, err := peer.Read(buffer)
				if read > 0 {
					if _, writeErr := peer.Write(buffer[:read]); writeErr != nil {
						return
					}
				}
				if err != nil {
					return
				}
			}
		}()
		return local, nil
	}
}

func TestServeForwardRelaysBidirectionally(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan net.Addr, 1)
	done := make(chan error, 1)
	var once sync.Once
	doneCalls := make(chan error, 2)
	go func() {
		done <- ServeForward(ctx, ForwardOptions{
			ListenHost: "127.0.0.1",
			ListenPort: 0,
			TargetHost: "target.internal",
			TargetPort: 22,
			Tunnel:     startPipeEchoTunnel(t),
			OnReady: func(address net.Addr) {
				once.Do(func() {
					ready <- address
				})
			},
			OnDone: func(err error) {
				doneCalls <- err
			},
		})
	}()
	var address net.Addr
	select {
	case address = <-ready:
	case <-time.After(2 * time.Second):
		t.Fatal("OnReady 没有调用")
	}
	_, portText, err := net.SplitHostPort(address.String())
	if err != nil {
		t.Fatal(err)
	}
	if portText == "0" {
		t.Fatal("监听端口仍是 0")
	}
	connection, err := net.Dial("tcp", address.String())
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if _, err := connection.Write([]byte("forward")); err != nil {
		t.Fatal(err)
	}
	response := make([]byte, len("forward"))
	if _, err := io.ReadFull(connection, response); err != nil {
		t.Fatal(err)
	}
	if string(response) != "forward" {
		t.Fatalf("回显 = %q", response)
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
	select {
	case err := <-doneCalls:
		if err != nil {
			t.Fatalf("OnDone 收到 %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("OnDone 没有调用")
	}
	_ = connection.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := connection.Read(make([]byte, 1)); err == nil {
		t.Fatal("取消后客户端连接仍然打开")
	}
}

func TestServeForwardClosesClientWhenTunnelFails(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() {
		done <- ServeForward(ctx, ForwardOptions{
			ListenPort: 0,
			TargetHost: "target.internal",
			TargetPort: 22,
			Tunnel: func(context.Context, string, string) (net.Conn, error) {
				return nil, errors.New("隧道失败")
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
		t.Fatalf("ServeForward startup: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("ServeForward startup timed out")
	}
	connection, err := net.Dial("tcp", address.String())
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	_ = connection.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := connection.Read(make([]byte, 1)); err == nil {
		t.Fatal("隧道失败后客户端连接没有关闭")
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

func TestServeForwardValidatesOptions(t *testing.T) {
	ctx := context.Background()
	tunnel := func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("测试不建立隧道")
	}
	tests := []struct {
		name    string
		options ForwardOptions
	}{
		{
			name:    "缺少隧道",
			options: ForwardOptions{TargetHost: "example.com", TargetPort: 80},
		},
		{
			name:    "缺少目标",
			options: ForwardOptions{Tunnel: tunnel, TargetPort: 80},
		},
		{
			name:    "非回环监听",
			options: ForwardOptions{ListenHost: "0.0.0.0", TargetHost: "example.com", TargetPort: 80, Tunnel: tunnel},
		},
		{
			name:    "目标端口无效",
			options: ForwardOptions{TargetHost: "example.com", TargetPort: 0, Tunnel: tunnel},
		},
		{
			name:    "监听端口无效",
			options: ForwardOptions{ListenPort: 70000, TargetHost: "example.com", TargetPort: 80, Tunnel: tunnel},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := ServeForward(ctx, test.options); err == nil {
				t.Fatal("应当返回错误")
			}
		})
	}
}
