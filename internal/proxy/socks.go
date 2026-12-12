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
	"sync"
	"time"
	"unicode"
)

const (
	ConnectTimeout = 15 * time.Second
	copyBufferSize = 64 * 1024
	maxDomainSize  = 255
)

type TunnelFactory func(context.Context, string, string) (net.Conn, error)

var (
	ErrDomainEmpty       = errors.New("SOCKS5 域名为空")
	ErrDomainInvalid     = errors.New("SOCKS5 域名包含非法字符")
	ErrAddressType       = errors.New("SOCKS5 地址类型不受支持")
	ErrCommand           = errors.New("SOCKS5 命令不受支持")
	ErrAuthentication    = errors.New("SOCKS5 客户端不支持无认证方式")
	ErrInvalidPort       = errors.New("SOCKS5 目标端口无效")
	ErrProtocolVersion   = errors.New("SOCKS5 协议版本或保留字段无效")
	ErrTunnelUnavailable = errors.New("SOCKS5 无法建立远程连接")
)

type ServeOptions struct {
	ListenHost string
	ListenPort int
	Tunnel     TunnelFactory
	OnReady    func(net.Addr)
	OnDone     func(error)
}

func Serve(ctx context.Context, options ServeOptions) error {
	if options.Tunnel == nil {
		return errors.New("SOCKS5 缺少远程连接工厂")
	}
	host := options.ListenHost
	if host == "" {
		host = "127.0.0.1"
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("SOCKS5 只允许监听回环地址，收到 %s", host)
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(options.ListenPort)))
	if err != nil {
		return fmt.Errorf("无法监听 SOCKS5 地址 %s：%w", net.JoinHostPort(host, strconv.Itoa(options.ListenPort)), err)
	}
	defer listener.Close()
	if options.OnReady != nil {
		options.OnReady(listener.Addr())
	}

	stop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = listener.Close()
		case <-stop:
		}
	}()
	defer close(stop)

	var connections sync.Map
	var active sync.WaitGroup
	var connectionsMu sync.Mutex
	stopped := false
	registerConnection := func(connection net.Conn) bool {
		connectionsMu.Lock()
		defer connectionsMu.Unlock()
		if stopped {
			return false
		}
		if ctx.Err() != nil {
			stopped = true
			return false
		}
		active.Add(1)
		connections.Store(connection, struct{}{})
		return true
	}
	closeConnections := func() {
		connectionsMu.Lock()
		stopped = true
		connectionsMu.Unlock()
		connections.Range(func(key, _ any) bool {
			_ = key.(net.Conn).Close()
			return true
		})
	}
	go func() {
		select {
		case <-ctx.Done():
			closeConnections()
		case <-stop:
		}
	}()
	defer active.Wait()
	for {
		connection, acceptErr := listener.Accept()
		if acceptErr != nil {
			if ctx.Err() != nil || errors.Is(acceptErr, net.ErrClosed) {
				if options.OnDone != nil {
					options.OnDone(nil)
				}
				return nil
			}
			if options.OnDone != nil {
				options.OnDone(acceptErr)
			}
			return acceptErr
		}
		if !registerConnection(connection) {
			_ = connection.Close()
			continue
		}
		go func() {
			defer func() {
				connections.Delete(connection)
				active.Done()
			}()
			_ = HandleContext(ctx, connection, options.Tunnel)
		}()
	}
}

func Handle(client net.Conn, tunnel TunnelFactory) error {
	return HandleContext(context.Background(), client, tunnel)
}

func HandleContext(parent context.Context, client net.Conn, tunnel TunnelFactory) error {
	if client == nil {
		return errors.New("SOCKS5 客户端连接为空")
	}
	defer client.Close()
	if deadline, ok := client.(interface{ SetDeadline(time.Time) error }); ok {
		_ = deadline.SetDeadline(time.Now().Add(ConnectTimeout))
		defer deadline.SetDeadline(time.Time{})
	}

	header := make([]byte, 2)
	if _, err := io.ReadFull(client, header); err != nil {
		return err
	}
	if header[0] != 5 {
		return ErrProtocolVersion
	}
	if header[1] == 0 {
		_, _ = client.Write([]byte{5, 0xff})
		return ErrAuthentication
	}
	methods := make([]byte, int(header[1]))
	if _, err := io.ReadFull(client, methods); err != nil {
		return err
	}
	supported := false
	for _, method := range methods {
		if method == 0 {
			supported = true
			break
		}
	}
	if !supported {
		_, _ = client.Write([]byte{5, 0xff})
		return ErrAuthentication
	}
	if _, err := client.Write([]byte{5, 0}); err != nil {
		return err
	}

	request := make([]byte, 4)
	if _, err := io.ReadFull(client, request); err != nil {
		return err
	}
	if request[0] != 5 || request[2] != 0 {
		_ = writeReply(client, 1)
		return ErrProtocolVersion
	}
	host, port, err := readDestination(client, request[3])
	if err != nil {
		_ = writeReply(client, 8)
		return err
	}
	if request[1] != 1 {
		_ = writeReply(client, 7)
		return ErrCommand
	}
	if port < 1 || port > 65535 {
		_ = writeReply(client, 1)
		return ErrInvalidPort
	}

	connectCtx, cancelConnect := context.WithTimeout(parent, ConnectTimeout)
	tunnelConnection, err := tunnel(connectCtx, host, strconv.Itoa(port))
	cancelConnect()
	if err != nil || tunnelConnection == nil {
		_ = writeReply(client, 5)
		return fmt.Errorf("%w：%v", ErrTunnelUnavailable, err)
	}
	defer tunnelConnection.Close()
	if err := writeReply(client, 0); err != nil {
		return err
	}
	if deadline, ok := client.(interface{ SetDeadline(time.Time) error }); ok {
		_ = deadline.SetDeadline(time.Time{})
	}

	return relayContext(parent, client, tunnelConnection)
}

func readDestination(reader io.Reader, addressType byte) (string, int, error) {
	var host string
	switch addressType {
	case 1:
		buffer := make([]byte, 4)
		if _, err := io.ReadFull(reader, buffer); err != nil {
			return "", 0, err
		}
		host = net.IP(buffer).String()
	case 3:
		lengthBuffer := make([]byte, 1)
		if _, err := io.ReadFull(reader, lengthBuffer); err != nil {
			return "", 0, err
		}
		length := int(lengthBuffer[0])
		if length == 0 {
			return "", 0, ErrDomainEmpty
		}
		buffer := make([]byte, length)
		if _, err := io.ReadFull(reader, buffer); err != nil {
			return "", 0, err
		}
		host = string(buffer)
		if err := validateDomain(host); err != nil {
			return "", 0, err
		}
	case 4:
		buffer := make([]byte, 16)
		if _, err := io.ReadFull(reader, buffer); err != nil {
			return "", 0, err
		}
		host = net.IP(buffer).String()
	default:
		return "", 0, ErrAddressType
	}
	portBuffer := make([]byte, 2)
	if _, err := io.ReadFull(reader, portBuffer); err != nil {
		return "", 0, err
	}
	return host, int(binary.BigEndian.Uint16(portBuffer)), nil
}

func validateDomain(host string) error {
	if host == "" {
		return ErrDomainEmpty
	}
	if len(host) > maxDomainSize {
		return ErrDomainInvalid
	}
	for _, character := range host {
		if unicode.IsControl(character) || unicode.IsSpace(character) {
			return ErrDomainInvalid
		}
	}
	if strings.ContainsAny(host, "\x00\r\n") {
		return ErrDomainInvalid
	}
	return nil
}

func writeReply(writer io.Writer, code byte) error {
	response := []byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0}
	_, err := writer.Write(response)
	return err
}

func relay(client, remote net.Conn) error {
	return relayContext(context.Background(), client, remote)
}

func relayContext(ctx context.Context, client, remote net.Conn) error {
	var group sync.WaitGroup
	group.Add(2)
	copyDirection := func(destination, source net.Conn) {
		defer group.Done()
		_, _ = io.CopyBuffer(destination, source, make([]byte, copyBufferSize))
		if closer, ok := destination.(interface{ CloseWrite() error }); ok {
			_ = closer.CloseWrite()
		} else {
			_ = destination.Close()
		}
	}
	go copyDirection(remote, client)
	go copyDirection(client, remote)
	done := make(chan struct{})
	go func() {
		group.Wait()
		close(done)
	}()
	select {
	case <-ctx.Done():
		_ = client.Close()
		_ = remote.Close()
		<-done
		return ctx.Err()
	case <-done:
	}
	return nil
}
