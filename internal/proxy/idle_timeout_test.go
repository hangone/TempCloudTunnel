package proxy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func TestNormalizeServeLimitsDefaults(t *testing.T) {
	if defaultForwardMaxConns != 128 {
		t.Fatalf("默认并发上限常量 = %d，期望 128", defaultForwardMaxConns)
	}
	if defaultIdleTimeout != 10*time.Minute {
		t.Fatalf("默认空闲超时常量 = %s，期望 10m", defaultIdleTimeout)
	}
	maxConns, idleTimeout := normalizeServeLimits(ServeOptions{})
	if maxConns != 128 {
		t.Fatalf("默认并发上限 = %d，期望 128", maxConns)
	}
	if idleTimeout != 10*time.Minute {
		t.Fatalf("默认空闲超时 = %s，期望 10m", idleTimeout)
	}
	customConns, customIdle := normalizeServeLimits(ServeOptions{MaxConns: 7, IdleTimeout: 2 * time.Second})
	if customConns != 7 || customIdle != 2*time.Second {
		t.Fatalf("自定义限制 = %d / %s，期望 7 / 2s", customConns, customIdle)
	}
	fallbackConns, fallbackIdle := normalizeServeLimits(ServeOptions{MaxConns: -1, IdleTimeout: -time.Second})
	if fallbackConns != defaultForwardMaxConns || fallbackIdle != defaultIdleTimeout {
		t.Fatalf("负值限制 = %d / %s，期望默认值", fallbackConns, fallbackIdle)
	}
}

func completeSOCKS5Handshake(t *testing.T, connection net.Conn) {
	t.Helper()
	if _, err := connection.Write([]byte{5, 1, 0}); err != nil {
		t.Fatalf("写入握手请求失败：%v", err)
	}
	method := make([]byte, 2)
	if _, err := io.ReadFull(connection, method); err != nil {
		t.Fatalf("读取握手响应失败：%v", err)
	}
	if !bytes.Equal(method, []byte{5, 0}) {
		t.Fatalf("握手响应 = %v，期望 [5 0]", method)
	}
	if _, err := connection.Write([]byte{5, 1, 0, 1, 192, 0, 2, 1, 0, 80}); err != nil {
		t.Fatalf("写入连接请求失败：%v", err)
	}
	reply := make([]byte, 10)
	if _, err := io.ReadFull(connection, reply); err != nil {
		t.Fatalf("读取连接响应失败：%v", err)
	}
	if reply[1] != 0 {
		t.Fatalf("连接响应 REP=%d，期望 0", reply[1])
	}
}

func TestServeLimitsConcurrentConnections(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan net.Addr, 1)
	done := make(chan error, 1)
	var tunnelCalls atomic.Int32
	tunnel := func(_ context.Context, _, _ string) (net.Conn, error) {
		tunnelCalls.Add(1)
		local, peer := net.Pipe()
		go func() {
			defer peer.Close()
			buffer := make([]byte, 8)
			for {
				if _, err := peer.Read(buffer); err != nil {
					return
				}
			}
		}()
		return local, nil
	}
	go func() {
		done <- Serve(ctx, ServeOptions{
			ListenHost: "127.0.0.1",
			ListenPort: 0,
			Tunnel:     tunnel,
			MaxConns:   1,
			OnReady:    func(address net.Addr) { ready <- address },
		})
	}()
	var address net.Addr
	select {
	case address = <-ready:
	case err := <-done:
		t.Fatalf("Serve 启动失败：%v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("Serve 启动超时")
	}
	first, err := net.Dial("tcp", address.String())
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	completeSOCKS5Handshake(t, first)
	deadline := time.Now().Add(2 * time.Second)
	for tunnelCalls.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if tunnelCalls.Load() != 1 {
		t.Fatal("第一个连接没有建立隧道")
	}
	second, err := net.Dial("tcp", address.String())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	_ = second.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := second.Read(make([]byte, 1)); err == nil {
		t.Fatal("超过 MaxConns 的连接保持打开")
	}
	time.Sleep(100 * time.Millisecond)
	if count := tunnelCalls.Load(); count != 1 {
		t.Fatalf("超过上限的连接调用了隧道，调用次数 = %d", count)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("取消后 Serve 返回 %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("取消后 Serve 没有退出")
	}
}

func TestRelayIdleTimeoutClosesBothSides(t *testing.T) {
	client, clientPeer := net.Pipe()
	remote, remotePeer := net.Pipe()
	defer clientPeer.Close()
	defer remotePeer.Close()
	started := time.Now()
	done := make(chan error, 1)
	go func() {
		done <- relayContextWithIdleTimeout(context.Background(), client, remote, 80*time.Millisecond)
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrIdleTimeout) {
			t.Fatalf("中继错误 = %v，期望 ErrIdleTimeout", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("空闲连接在超时后仍保持中继")
	}
	if elapsed := time.Since(started); elapsed < 40*time.Millisecond {
		t.Fatalf("中继在 %s 结束，早于空闲超时", elapsed)
	}
	_ = clientPeer.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := clientPeer.Read(make([]byte, 1)); err == nil {
		t.Fatal("空闲超时后客户端对端保持打开")
	}
	_ = remotePeer.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := remotePeer.Read(make([]byte, 1)); err == nil {
		t.Fatal("空闲超时后远端对端保持打开")
	}
}

func TestRelayIdleTimeoutRefreshesOnActivity(t *testing.T) {
	client, clientPeer := net.Pipe()
	remote, remotePeer := net.Pipe()
	defer clientPeer.Close()
	defer remotePeer.Close()
	done := make(chan error, 1)
	go func() {
		done <- relayContextWithIdleTimeout(context.Background(), client, remote, 150*time.Millisecond)
	}()
	for index := 0; index < 5; index++ {
		writeDone := make(chan error, 1)
		go func() {
			_, err := clientPeer.Write([]byte("ping"))
			writeDone <- err
		}()
		received := make([]byte, 4)
		if _, err := io.ReadFull(remotePeer, received); err != nil {
			t.Fatalf("第 %d 次远端读取失败：%v", index, err)
		}
		if err := <-writeDone; err != nil {
			t.Fatalf("第 %d 次客户端写入失败：%v", index, err)
		}
		time.Sleep(40 * time.Millisecond)
	}
	select {
	case err := <-done:
		t.Fatalf("活跃连接在超时前结束：%v", err)
	default:
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrIdleTimeout) {
			t.Fatalf("停止流量后中继返回 %v，期望 ErrIdleTimeout", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("停止流量后中继没有按空闲超时结束")
	}
}

func TestRelayIdleTimeoutPreservesHalfClose(t *testing.T) {
	leftListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer leftListener.Close()
	leftClient, err := net.Dial("tcp", leftListener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer leftClient.Close()
	leftServer, err := leftListener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer leftServer.Close()

	rightListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer rightListener.Close()
	rightClient, err := net.Dial("tcp", rightListener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer rightClient.Close()
	rightServer, err := rightListener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer rightServer.Close()

	done := make(chan error, 1)
	go func() {
		done <- relayContextWithIdleTimeout(context.Background(), leftServer, rightClient, 2*time.Second)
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
	case err := <-done:
		if err != nil {
			t.Fatalf("半关闭中继返回 %v，期望 nil", err)
		}
	case <-time.After(time.Second):
		t.Fatal("半关闭后中继没有结束")
	}
}

func TestServeClosesIdleClientAfterIdleTimeout(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan net.Addr, 1)
	done := make(chan error, 1)
	idleTimeout := 150 * time.Millisecond
	tunnel := func(_ context.Context, _, _ string) (net.Conn, error) {
		local, peer := net.Pipe()
		go func() {
			defer peer.Close()
			_, _ = io.Copy(io.Discard, peer)
		}()
		return local, nil
	}
	go func() {
		done <- Serve(ctx, ServeOptions{
			ListenHost:  "127.0.0.1",
			ListenPort:  0,
			Tunnel:      tunnel,
			IdleTimeout: idleTimeout,
			OnReady:     func(address net.Addr) { ready <- address },
		})
	}()
	var address net.Addr
	select {
	case address = <-ready:
	case err := <-done:
		t.Fatalf("Serve 启动失败：%v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("Serve 启动超时")
	}
	connection, err := net.Dial("tcp", address.String())
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	completeSOCKS5Handshake(t, connection)
	started := time.Now()
	_ = connection.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := connection.Read(make([]byte, 1)); err == nil {
		t.Fatal("空闲连接在 IdleTimeout 后保持可读")
	}
	if elapsed := time.Since(started); elapsed < idleTimeout/2 {
		t.Fatalf("空闲连接在 %s 关闭，早于 IdleTimeout %s", elapsed, idleTimeout)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("取消后 Serve 返回 %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("取消后 Serve 没有退出")
	}
}

func TestServeForwardClosesIdleClientAfterIdleTimeout(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan net.Addr, 1)
	done := make(chan error, 1)
	idleTimeout := 150 * time.Millisecond
	tunnel := func(_ context.Context, _, _ string) (net.Conn, error) {
		local, peer := net.Pipe()
		go func() {
			defer peer.Close()
			_, _ = io.Copy(io.Discard, peer)
		}()
		return local, nil
	}
	go func() {
		done <- ServeForward(ctx, ForwardOptions{
			ListenHost:  "127.0.0.1",
			ListenPort:  0,
			TargetHost:  "target.internal",
			TargetPort:  22,
			Tunnel:      tunnel,
			IdleTimeout: idleTimeout,
			OnReady:     func(address net.Addr) { ready <- address },
		})
	}()
	var address net.Addr
	select {
	case address = <-ready:
	case err := <-done:
		t.Fatalf("ServeForward 启动失败：%v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("ServeForward 启动超时")
	}
	connection, err := net.Dial("tcp", address.String())
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	started := time.Now()
	_ = connection.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := connection.Read(make([]byte, 1)); err == nil {
		t.Fatal("转发空闲连接在 IdleTimeout 后保持可读")
	}
	if elapsed := time.Since(started); elapsed < idleTimeout/2 {
		t.Fatalf("转发空闲连接在 %s 关闭，早于 IdleTimeout %s", elapsed, idleTimeout)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("取消后 ServeForward 返回 %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("取消后 ServeForward 没有退出")
	}
}
