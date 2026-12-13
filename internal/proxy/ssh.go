package proxy

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

const (
	SSHKeepaliveInterval = 30 * time.Second
	SSHKeepaliveTimeout  = 90 * time.Second
)

type SSHOptions struct {
	Host              string
	Port              int
	User              string
	Password          string
	KnownHostsFile    string
	AcceptNewHostKey  bool
	BindAddress       string
	ConnectTimeout    time.Duration
	KeepaliveInterval time.Duration
}

type SSHTunnel struct {
	mu          sync.Mutex
	reconnectMu sync.Mutex
	options     SSHOptions
	client      *ssh.Client
	failed      error
	closed      bool
	keepalive   chan error
}

func NewSSHClient(ctx context.Context, options SSHOptions) (*ssh.Client, error) {
	if options.Port == 0 {
		options.Port = 22
	}
	if options.User == "" {
		options.User = "ubuntu"
	}
	if options.ConnectTimeout == 0 {
		options.ConnectTimeout = ConnectTimeout
	}
	tunnel := &SSHTunnel{options: options}
	return tunnel.connect(ctx)
}

func NewSSHTunnel(options SSHOptions) *SSHTunnel {
	if options.Port == 0 {
		options.Port = 22
	}
	if options.User == "" {
		options.User = "ubuntu"
	}
	if options.ConnectTimeout == 0 {
		options.ConnectTimeout = ConnectTimeout
	}
	if options.KeepaliveInterval == 0 {
		options.KeepaliveInterval = SSHKeepaliveInterval
	}
	return &SSHTunnel{
		options:   options,
		keepalive: make(chan error, 1),
	}
}

func (tunnel *SSHTunnel) Start(ctx context.Context) error {
	connection, err := tunnel.connect(ctx)
	if err != nil {
		return err
	}
	tunnel.mu.Lock()
	if tunnel.closed {
		tunnel.mu.Unlock()
		_ = connection.Close()
		return errors.New("SSH 隧道已关闭")
	}
	tunnel.client = connection
	tunnel.failed = nil
	tunnel.mu.Unlock()
	go tunnel.watch(connection)
	return nil
}

func (tunnel *SSHTunnel) DialContext(ctx context.Context, host, port string) (net.Conn, error) {
	client, err := tunnel.currentClient()
	if err != nil {
		if reconnectErr := tunnel.reconnect(ctx); reconnectErr != nil {
			return nil, reconnectErr
		}
		client, err = tunnel.currentClient()
		if err != nil {
			return nil, err
		}
	}
	type channelResult struct {
		channel ssh.Channel
		request <-chan *ssh.Request
		err     error
	}
	result := make(chan channelResult)
	abandoned := make(chan struct{})
	destination := net.JoinHostPort(host, port)
	go func() {
		channel, requests, channelErr := client.OpenChannel(
			"direct-tcpip",
			ssh.Marshal(newDirectTCPIPPayload(host, portNumber(port))),
		)
		select {
		case <-abandoned:
			if channel != nil {
				_ = channel.Close()
			}
		case result <- channelResult{channel: channel, request: requests, err: channelErr}:
		}
	}()
	select {
	case <-ctx.Done():
		close(abandoned)
		return nil, ctx.Err()
	case item := <-result:
		if item.err == nil && ctx.Err() != nil {
			_ = item.channel.Close()
			return nil, ctx.Err()
		}
		if item.err != nil {
			if isSSHFailure(item.err) {
				tunnel.markFailed(client, item.err)
			}
			return nil, item.err
		}
		go ssh.DiscardRequests(item.request)
		go io.Copy(io.Discard, item.channel.Stderr())
		return connectChannel(item.channel, destination), nil
	}
}

type directTCPIPPayload struct {
	Raddr string
	Rport uint32
	Laddr string
	Lport uint32
}

func newDirectTCPIPPayload(host string, port uint32) directTCPIPPayload {
	return directTCPIPPayload{
		Raddr: host,
		Rport: port,
		Laddr: net.IPv4zero.String(),
		Lport: 0,
	}
}

func portNumber(value string) uint32 {
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < 1 || parsed > 65535 {
		return 0
	}
	return uint32(parsed)
}

func connectChannel(channel ssh.Channel, destination string) net.Conn {
	if channel == nil {
		return nil
	}
	return &channelConnection{
		Conn:   sshChannelConn{Channel: channel},
		local:  channelAddr{network: "tcp", address: "127.0.0.1:0"},
		remote: channelAddr{network: "tcp", address: destination},
	}
}

type sshChannelConn struct {
	ssh.Channel
}

func (connection sshChannelConn) LocalAddr() net.Addr {
	return channelAddr{network: "tcp", address: "127.0.0.1:0"}
}

func (connection sshChannelConn) RemoteAddr() net.Addr {
	return channelAddr{network: "tcp", address: "0.0.0.0:0"}
}

func (connection sshChannelConn) SetDeadline(time.Time) error {
	return nil
}

func (connection sshChannelConn) SetReadDeadline(time.Time) error {
	return nil
}

func (connection sshChannelConn) SetWriteDeadline(time.Time) error {
	return nil
}

func isSSHFailure(err error) bool {
	if err == nil {
		return false
	}
	var openErr *ssh.OpenChannelError
	if errors.As(err, &openErr) {
		return false
	}
	var exitErr *ssh.ExitError
	if errors.As(err, &exitErr) {
		return false
	}
	if errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, io.ErrClosedPipe) ||
		errors.Is(err, net.ErrClosed) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}

// probeSSHClient 发送 keepalive 请求，ctx 结束时立即返回 ctx.Err。
func probeSSHClient(ctx context.Context, client *ssh.Client) error {
	done := make(chan error, 1)
	go func() {
		_, _, err := client.SendRequest("keepalive@openssh.com", true, nil)
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (tunnel *SSHTunnel) currentClient() (*ssh.Client, error) {
	tunnel.mu.Lock()
	defer tunnel.mu.Unlock()
	if tunnel.closed {
		return nil, errors.New("SSH 隧道已关闭")
	}
	if tunnel.failed != nil {
		return nil, tunnel.failed
	}
	if tunnel.client == nil {
		return nil, errors.New("SSH 隧道尚未连接")
	}
	return tunnel.client, nil
}

func (tunnel *SSHTunnel) reconnect(ctx context.Context) error {
	tunnel.reconnectMu.Lock()
	defer tunnel.reconnectMu.Unlock()
	tunnel.mu.Lock()
	closed := tunnel.closed
	existing := tunnel.client
	tunnel.mu.Unlock()
	if closed {
		return errors.New("SSH 隧道已关闭")
	}
	if existing != nil {
		probeCtx, cancelProbe := context.WithTimeout(ctx, SSHKeepaliveTimeout)
		probeErr := probeSSHClient(probeCtx, existing)
		cancelProbe()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if probeErr == nil {
			tunnel.mu.Lock()
			if tunnel.client == existing {
				tunnel.failed = nil
			}
			tunnel.mu.Unlock()
			return nil
		}
		tunnel.mu.Lock()
		if tunnel.client == existing {
			tunnel.failed = fmt.Errorf("SSH keepalive 失败：%w", probeErr)
			tunnel.client = nil
		}
		tunnel.mu.Unlock()
		_ = existing.Close()
	}
	connection, err := tunnel.connect(ctx)
	if err != nil {
		tunnel.mu.Lock()
		tunnel.failed = err
		tunnel.mu.Unlock()
		return err
	}
	tunnel.mu.Lock()
	if tunnel.closed {
		tunnel.mu.Unlock()
		_ = connection.Close()
		return errors.New("SSH 隧道已关闭")
	}
	tunnel.client = connection
	tunnel.failed = nil
	tunnel.mu.Unlock()
	go tunnel.watch(connection)
	return nil
}

func (tunnel *SSHTunnel) connect(ctx context.Context) (*ssh.Client, error) {
	if tunnel.options.Password == "" {
		return nil, errors.New("SSH 密码为空")
	}
	if tunnel.options.BindAddress != "" {
		ip := net.ParseIP(tunnel.options.BindAddress)
		if ip == nil || ip.To4() == nil {
			return nil, fmt.Errorf("SSH 绑定地址必须是 IPv4：%s", tunnel.options.BindAddress)
		}
	}
	callback, err := hostKeyCallback(tunnel.options)
	if err != nil {
		return nil, err
	}
	configuration := &ssh.ClientConfig{
		User: tunnel.options.User,
		Auth: []ssh.AuthMethod{
			ssh.Password(tunnel.options.Password),
		},
		HostKeyCallback: callback,
		Timeout:         tunnel.options.ConnectTimeout,
	}
	address := net.JoinHostPort(tunnel.options.Host, strconv.Itoa(tunnel.options.Port))
	dialer := &net.Dialer{Timeout: tunnel.options.ConnectTimeout}
	if tunnel.options.BindAddress != "" {
		dialer.LocalAddr = &net.TCPAddr{IP: net.ParseIP(tunnel.options.BindAddress)}
	}
	connection, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("无法连接 SSH 服务 %s：%w", address, err)
	}
	if tunnel.options.ConnectTimeout > 0 {
		_ = connection.SetDeadline(time.Now().Add(tunnel.options.ConnectTimeout))
	}
	handshakeDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = connection.Close()
		case <-handshakeDone:
		}
	}()
	clientConnection, channels, requests, err := ssh.NewClientConn(connection, address, configuration)
	_ = connection.SetDeadline(time.Time{})
	close(handshakeDone)
	if err != nil {
		_ = connection.Close()
		return nil, fmt.Errorf("SSH 握手失败 %s：%w", address, err)
	}
	if ctx.Err() != nil {
		_ = clientConnection.Close()
		return nil, ctx.Err()
	}
	return ssh.NewClient(clientConnection, channels, requests), nil
}

func (tunnel *SSHTunnel) watch(client *ssh.Client) {
	ticker := time.NewTicker(tunnel.options.KeepaliveInterval)
	defer ticker.Stop()
	for range ticker.C {
		tunnel.mu.Lock()
		closed := tunnel.closed || tunnel.client != client
		tunnel.mu.Unlock()
		if closed {
			return
		}
		done := make(chan error, 1)
		go func() {
			_, _, err := client.SendRequest("keepalive@openssh.com", true, nil)
			done <- err
		}()
		select {
		case err := <-done:
			if err != nil {
				tunnel.markFailed(client, err)
				return
			}
		case <-time.After(SSHKeepaliveTimeout):
			tunnel.markFailed(client, errors.New("SSH keepalive 超时"))
			return
		}
	}
}

func (tunnel *SSHTunnel) markFailed(client *ssh.Client, err error) {
	tunnel.mu.Lock()
	if tunnel.client != client {
		tunnel.mu.Unlock()
		return
	}
	tunnel.failed = fmt.Errorf("SSH 连接已断开：%w", err)
	_ = client.Close()
	tunnel.client = nil
	failure := tunnel.failed
	tunnel.mu.Unlock()
	sendFailure(tunnel.keepalive, failure)
}

func sendFailure(target chan error, failure error) {
	for {
		select {
		case target <- failure:
			return
		default:
			select {
			case <-target:
			default:
			}
		}
	}
}

func (tunnel *SSHTunnel) Failures() <-chan error {
	return tunnel.keepalive
}

func (tunnel *SSHTunnel) Failure() error {
	tunnel.mu.Lock()
	defer tunnel.mu.Unlock()
	return tunnel.failed
}

func (tunnel *SSHTunnel) Close() error {
	tunnel.mu.Lock()
	defer tunnel.mu.Unlock()
	tunnel.closed = true
	if tunnel.client != nil {
		err := tunnel.client.Close()
		tunnel.client = nil
		return err
	}
	return nil
}

func hostKeyCallback(options SSHOptions) (ssh.HostKeyCallback, error) {
	if err := ensureKnownHosts(options.KnownHostsFile); err != nil {
		return nil, err
	}
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		baseCallback, err := knownhosts.New(options.KnownHostsFile)
		if err != nil {
			return fmt.Errorf("无法读取 SSH known_hosts：%w", err)
		}
		err = baseCallback(hostname, remote, key)
		if err == nil {
			return nil
		}
		var keyError *knownhosts.KeyError
		if !errors.As(err, &keyError) {
			return err
		}
		if len(keyError.Want) > 0 {
			return fmt.Errorf(
				"SSH 主机键不匹配 %s，期望 SHA256:%s，实际 SHA256:%s",
				hostname,
				fingerprint(keyError.Want[0].Key),
				fingerprint(key),
			)
		}
		if !options.AcceptNewHostKey {
			return fmt.Errorf("SSH 主机键尚未记录 %s，SHA256:%s", hostname, fingerprint(key))
		}
		return appendKnownHost(options.KnownHostsFile, hostname, key)
	}, nil
}

func ensureKnownHosts(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("无法创建 SSH known_hosts 目录：%w", err)
	}
	handle, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("无法创建 SSH known_hosts：%w", err)
	}
	if err := handle.Chmod(0o600); err != nil {
		_ = handle.Close()
		return err
	}
	return handle.Close()
}

func appendKnownHost(path, hostname string, key ssh.PublicKey) error {
	hostname = knownhosts.Normalize(hostname)
	line := knownhosts.Line([]string{hostname}, key)
	handle, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer handle.Close()
	if _, err := io.WriteString(handle, line+"\n"); err != nil {
		return err
	}
	if err := handle.Sync(); err != nil {
		return err
	}
	return handle.Chmod(0o600)
}

func fingerprint(key ssh.PublicKey) string {
	sum := sha256.Sum256(key.Marshal())
	return base64.RawStdEncoding.EncodeToString(sum[:])
}

func HostKeyFingerprint(path, host string, port int) (string, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	lookup := knownhosts.Normalize(net.JoinHostPort(host, strconv.Itoa(port)))
	for _, line := range strings.Split(string(content), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		for _, name := range strings.Split(fields[0], ",") {
			if name != lookup && name != host {
				continue
			}
			encoded, decodeErr := base64.StdEncoding.DecodeString(fields[2])
			if decodeErr != nil {
				continue
			}
			sum := sha256.Sum256(encoded)
			return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:]), nil
		}
	}
	return "", nil
}

func DiscoverSSHBindAddress() string {
	for _, interfaceName := range []string{"en0", "en1"} {
		command := exec.Command("ipconfig", "getifaddr", interfaceName)
		output, err := command.Output()
		if err != nil {
			continue
		}
		address := strings.TrimSpace(string(output))
		ip := net.ParseIP(address)
		if ip != nil && ip.To4() != nil && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
			return address
		}
	}
	return ""
}

type channelConnection struct {
	net.Conn
	local  net.Addr
	remote net.Addr
}

func (connection *channelConnection) LocalAddr() net.Addr {
	return connection.local
}

func (connection *channelConnection) RemoteAddr() net.Addr {
	return connection.remote
}

func (connection *channelConnection) SetDeadline(time.Time) error {
	return nil
}

func (connection *channelConnection) SetReadDeadline(time.Time) error {
	return nil
}

func (connection *channelConnection) SetWriteDeadline(time.Time) error {
	return nil
}

func (connection *channelConnection) CloseWrite() error {
	if closer, ok := connection.Conn.(interface{ CloseWrite() error }); ok {
		return closer.CloseWrite()
	}
	return nil
}

type channelAddr struct {
	network string
	address string
}

func (address channelAddr) Network() string {
	return address.network
}

func (address channelAddr) String() string {
	return address.address
}
