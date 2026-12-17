package proxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

type ForwardOptions struct {
	ListenHost  string
	ListenPort  int
	TargetHost  string
	TargetPort  int
	Tunnel      TunnelFactory
	MaxConns    int
	IdleTimeout time.Duration
	OnReady     func(net.Addr)
	OnDone      func(error)
}

const defaultForwardMaxConns = 128

func ServeForward(ctx context.Context, options ForwardOptions) (returnErr error) {
	if options.Tunnel == nil {
		return errors.New("端口转发缺少隧道工厂")
	}
	targetHost := strings.TrimSpace(options.TargetHost)
	if targetHost == "" {
		return errors.New("端口转发缺少目标主机")
	}
	if options.ListenPort < 0 || options.ListenPort > 65535 {
		return fmt.Errorf("端口转发监听端口 %d 无效", options.ListenPort)
	}
	if options.TargetPort < 1 || options.TargetPort > 65535 {
		return fmt.Errorf("端口转发目标端口 %d 无效", options.TargetPort)
	}
	listenHost := options.ListenHost
	if listenHost == "" {
		listenHost = "127.0.0.1"
	}
	ip := net.ParseIP(listenHost)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("端口转发只允许监听回环地址，收到 %s", listenHost)
	}
	listenAddress := net.JoinHostPort(listenHost, strconv.Itoa(options.ListenPort))
	listener, err := net.Listen("tcp", listenAddress)
	if err != nil {
		return fmt.Errorf("无法监听转发地址 %s：%w", listenAddress, err)
	}
	maxConns := options.MaxConns
	if maxConns <= 0 {
		maxConns = defaultForwardMaxConns
	}
	idleTimeout := options.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = defaultIdleTimeout
	}
	slots := make(chan struct{}, maxConns)

	var connectionsMu sync.Mutex
	connections := make(map[net.Conn]struct{})
	stopped := false
	var active sync.WaitGroup

	registerConnection := func(connection net.Conn) bool {
		connectionsMu.Lock()
		defer connectionsMu.Unlock()
		if stopped || ctx.Err() != nil {
			stopped = true
			return false
		}
		connections[connection] = struct{}{}
		active.Add(1)
		return true
	}
	unregisterConnection := func(connection net.Conn) {
		connectionsMu.Lock()
		delete(connections, connection)
		connectionsMu.Unlock()
		active.Done()
	}
	shutdown := func() {
		connectionsMu.Lock()
		stopped = true
		snapshot := make([]net.Conn, 0, len(connections))
		for connection := range connections {
			snapshot = append(snapshot, connection)
		}
		connectionsMu.Unlock()
		_ = listener.Close()
		for _, connection := range snapshot {
			_ = connection.Close()
		}
	}

	watchStop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			shutdown()
		case <-watchStop:
		}
	}()
	defer func() {
		close(watchStop)
		shutdown()
		active.Wait()
		if ctx.Err() != nil {
			returnErr = nil
		}
		if options.OnDone != nil {
			options.OnDone(returnErr)
		}
	}()

	if options.OnReady != nil {
		options.OnReady(listener.Addr())
	}
	for {
		connection, acceptErr := listener.Accept()
		if acceptErr != nil {
			if ctx.Err() != nil || errors.Is(acceptErr, net.ErrClosed) {
				if ctx.Err() != nil {
					return nil
				}
				return acceptErr
			}
			return acceptErr
		}
		select {
		case slots <- struct{}{}:
		default:
			_ = connection.Close()
			continue
		}
		if !registerConnection(connection) {
			<-slots
			_ = connection.Close()
			continue
		}
		go func() {
			defer func() { <-slots }()
			defer unregisterConnection(connection)
			serveForwardConnection(ctx, connection, targetHost, options.TargetPort, options.Tunnel, idleTimeout)
		}()
	}
}

func serveForwardConnection(ctx context.Context, client net.Conn, host string, port int, tunnel TunnelFactory, idleTimeout time.Duration) {
	defer client.Close()
	connectCtx, cancelConnect := context.WithTimeout(ctx, ConnectTimeout)
	remote, err := tunnel(connectCtx, host, strconv.Itoa(port))
	cancelConnect()
	if err != nil || remote == nil {
		return
	}
	defer remote.Close()
	_ = relayContextWithIdleTimeout(ctx, client, remote, idleTimeout)
}
