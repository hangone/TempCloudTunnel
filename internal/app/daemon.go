package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/hangone/TempCloudTunnel/internal/proxy"
)

const (
	proxyStartGrace    = 10 * time.Second
	proxyStopTimeout   = 8 * time.Second
	proxyLogRotateSize = 4 * 1024 * 1024
)

type launchOptions struct {
	State        *machineState
	ListenHost   string
	ListenPort   int
	SSHUser      string
	SSHPort      int
	BindAddress  string
	AcceptNewKey bool
	WaitTimeout  time.Duration
	Paths        paths
	Context      context.Context
}

func newRunID() (string, error) {
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return "", fail("RANDOM_FAILED", "无法生成运行标识：%v", err)
	}
	return hex.EncodeToString(random), nil
}

func launchProxy(options launchOptions) (proxyState, error) {
	if options.Context == nil {
		options.Context = context.Background()
	}
	waitTimeout := options.WaitTimeout
	if waitTimeout <= 0 {
		waitTimeout = defaultWaitTimeout
	}
	current, err := inspectProxy(options.Paths.ProxyStatus)
	if err != nil {
		return proxyState{}, err
	}
	if current.State == "running" || current.State == "starting" {
		stopped, stopErr := stopProxy(options.Paths.ProxyStatus)
		if stopErr != nil {
			return proxyState{}, stopErr
		}
		if !stopped {
			return proxyState{}, failDetails(
				"PROXY_STOP_UNVERIFIED",
				"无法验证并停止当前代理进程。",
				current,
			)
		}
	} else if current.State == "stale" || current.State == "stopped" || current.State == "failed" {
		_ = removeIfExists(options.Paths.ProxyStatus)
	}
	if options.State == nil || options.State.Password == "" {
		return proxyState{}, fail("INSTANCE_PASSWORD_MISSING", "状态文件缺少实例 SSH 密码。")
	}
	if options.State.IP == "" {
		return proxyState{}, fail("INSTANCE_NO_PUBLIC_IP", "实例没有公网 IP，无法启动代理。")
	}
	if options.ListenHost == "" {
		options.ListenHost = "127.0.0.1"
	}
	if options.SSHUser == "" {
		options.SSHUser = "ubuntu"
	}
	if options.SSHPort <= 0 {
		options.SSHPort = 22
	}
	runID, err := newRunID()
	if err != nil {
		return proxyState{}, err
	}
	secretHandle, err := os.CreateTemp(options.Paths.StateDir, ".proxy-secret-*")
	if err != nil {
		return proxyState{}, fail("PROXY_SECRET_CREATE_FAILED", "无法创建代理密码文件：%v", err)
	}
	secretPath := secretHandle.Name()
	if err := secretHandle.Chmod(0o600); err != nil {
		_ = secretHandle.Close()
		_ = os.Remove(secretPath)
		return proxyState{}, fail("PROXY_SECRET_PERMISSIONS_FAILED", "无法设置代理密码文件权限：%v", err)
	}
	if _, err := secretHandle.WriteString(options.State.Password); err != nil {
		_ = secretHandle.Close()
		_ = os.Remove(secretPath)
		return proxyState{}, fail("PROXY_SECRET_WRITE_FAILED", "无法写入代理密码文件：%v", err)
	}
	if err := secretHandle.Sync(); err != nil {
		_ = secretHandle.Close()
		_ = os.Remove(secretPath)
		return proxyState{}, fail("PROXY_SECRET_WRITE_FAILED", "无法同步代理密码文件：%v", err)
	}
	if err := secretHandle.Close(); err != nil {
		_ = os.Remove(secretPath)
		return proxyState{}, fail("PROXY_SECRET_WRITE_FAILED", "无法关闭代理密码文件：%v", err)
	}
	defer os.Remove(secretPath)

	logHandle, err := openRotatedLog(options.Paths.ProxyLog)
	if err != nil {
		return proxyState{}, fail("PROXY_LOG_OPEN_FAILED", "无法打开代理日志：%v", err)
	}
	defer logHandle.Close()

	executable, err := os.Executable()
	if err != nil {
		return proxyState{}, fail("PROXY_START_FAILED", "无法定位当前可执行文件：%v", err)
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		return proxyState{}, fail("PROXY_START_FAILED", "无法解析当前可执行文件路径：%v", err)
	}

	command := exec.Command(executable,
		"__proxy",
		"--state-file", options.Paths.ProxyStatus,
		"--log-file", options.Paths.ProxyLog,
		"--known-hosts", options.Paths.KnownHosts,
		"--secret-file", secretPath,
		"--run-id", runID,
		"--instance-id", options.State.InstanceID,
		"--ssh-host", options.State.IP,
		"--ssh-port", strconv.Itoa(options.SSHPort),
		"--ssh-user", options.SSHUser,
		"--listen-host", options.ListenHost,
		"--listen-port", strconv.Itoa(options.ListenPort),
		"--wait-timeout", waitTimeout.String(),
	)
	if options.BindAddress != "" {
		command.Args = append(command.Args, "--ssh-bind-address", options.BindAddress)
	}
	if options.AcceptNewKey {
		command.Args = append(command.Args, "--accept-new-host-key")
	}
	command.Stdin = nil
	command.Stdout = logHandle
	command.Stderr = logHandle
	command.Dir = options.Paths.StateDir
	detachProcess(command)
	_ = os.Remove(options.Paths.ProxyStatus)
	if err := command.Start(); err != nil {
		return proxyState{}, fail("PROXY_START_FAILED", "无法启动代理进程：%v", err)
	}
	pid := command.Process.Pid
	status, err := waitForProxyContext(options.Context, options.Paths, pid, runID, waitTimeout+proxyStartGrace)
	if err != nil {
		_ = command.Process.Kill()
		_ = command.Wait()
		return proxyState{}, err
	}
	go command.Wait()
	return status, nil
}

func waitForProxy(filePaths paths, pid int, runID string, timeout time.Duration) (proxyState, error) {
	return waitForProxyContext(context.Background(), filePaths, pid, runID, timeout)
}

func waitForProxyContext(ctx context.Context, filePaths paths, pid int, runID string, timeout time.Duration) (proxyState, error) {
	deadline := time.Now().Add(timeout)
	var last proxyState
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return proxyState{}, err
		}
		status, err := inspectProxy(filePaths.ProxyStatus)
		if err == nil {
			last = status
			if status.State == "running" && status.PID == pid && status.RunID == runID && status.ListenPort > 0 {
				return status, nil
			}
			if status.State == "failed" && status.RunID == runID {
				return proxyState{}, failDetails("PROXY_START_FAILED", "代理进程报告启动失败。", status)
			}
		}
		if !processExists(pid) {
			return proxyState{}, proxyFailure(err, filePaths, pid, "代理进程在启动期间退出", last)
		}
		select {
		case <-ctx.Done():
			return proxyState{}, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return proxyState{}, proxyFailure(nil, filePaths, pid, "代理启动超时", last)
}

func proxyFailure(loadErr error, filePaths paths, pid int, message string, state proxyState) error {
	details := map[string]any{
		"pid":    pid,
		"log":    filePaths.ProxyLog,
		"status": state,
	}
	if loadErr != nil {
		details["status_error"] = loadErr.Error()
	}
	return failDetails("PROXY_START_FAILED", message+"。", details)
}

func stopProxy(path string) (bool, error) {
	state, err := inspectProxy(path)
	if err != nil {
		var appErr *Error
		if !errors.As(err, &appErr) || appErr.Code != "PROXY_PID_UNVERIFIED" {
			_ = quarantineProxyState(path)
		}
		return false, err
	}
	if state.State == "stale" || state.State == "stopped" || state.State == "failed" {
		_ = removeIfExists(path)
		return false, nil
	}
	if state.State != "running" && state.State != "starting" {
		_ = removeIfExists(path)
		return false, nil
	}
	if state.PID <= 0 {
		state.State, state.RecordedPID, state.PID = "stale", state.PID, 0
		_ = saveProxyState(path, state)
		return false, failDetails("PROXY_PID_UNVERIFIED", "代理状态缺少可验证的进程号。", state)
	}
	verified, err := verifyProxyProcess(state.PID, state.RunID)
	if err != nil {
		return false, err
	}
	if !verified {
		state.State, state.RecordedPID, state.PID = "stale", state.PID, 0
		_ = saveProxyState(path, state)
		return false, failDetails("PROXY_PID_UNVERIFIED", "无法验证代理进程身份，未发送信号。", state)
	}
	process, err := os.FindProcess(state.PID)
	if err != nil {
		return false, nil
	}
	if err := terminateProcess(process); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			_ = removeIfExists(path)
			return false, nil
		}
		return false, fail("PROXY_STOP_FAILED", "无法停止代理进程：%v", err)
	}
	deadline := time.Now().Add(proxyStopTimeout)
	for time.Now().Before(deadline) {
		if !processExists(state.PID) {
			_ = removeIfExists(path)
			return true, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false, fail("PROXY_STOP_TIMEOUT", "代理进程未在超时内退出：%d", state.PID)
}

func quarantineProxyState(path string) error {
	target := path + ".invalid"
	_ = os.Remove(target)
	if err := os.Rename(path, target); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func runProxyDaemon(args []string) int {
	stateFile := argumentValue(args, "--state-file")
	logFile := argumentValue(args, "--log-file")
	knownHosts := argumentValue(args, "--known-hosts")
	secretFile := argumentValue(args, "--secret-file")
	runID := argumentValue(args, "--run-id")
	instanceID := argumentValue(args, "--instance-id")
	sshHost := argumentValue(args, "--ssh-host")
	listenHost := argumentValue(args, "--listen-host")
	sshUser := argumentValue(args, "--ssh-user")
	sshPort := integerValue(args, "--ssh-port", 22)
	listenPort := integerValue(args, "--listen-port", 1080)
	bindAddress := effectiveSSHBindAddress(argumentValue(args, "--ssh-bind-address"))
	acceptNewKey := hasFlag(args, "--accept-new-host-key")
	waitTimeout := defaultWaitTimeout
	if value := argumentValue(args, "--wait-timeout"); value != "" {
		if parsed, parseErr := time.ParseDuration(value); parseErr == nil && parsed > 0 {
			waitTimeout = parsed
		}
	}

	if stateFile == "" || logFile == "" || knownHosts == "" || secretFile == "" ||
		runID == "" || instanceID == "" || sshHost == "" || listenHost == "" {
		return 2
	}
	ctx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stopSignals()
	tunnelContext, cancelTunnel := context.WithCancel(ctx)
	defer cancelTunnel()
	password, err := os.ReadFile(secretFile)
	if err != nil {
		return 1
	}
	_ = os.Remove(secretFile)
	logHandle, err := openRotatedLog(logFile)
	if err != nil {
		return 1
	}
	defer logHandle.Close()
	logger := log.New(logHandle, "", log.LstdFlags)
	statusWriter := &proxyStatusWriter{path: stateFile}
	failProxy := func(code string, err error) {
		logger.Printf("%s: %v", code, err)
		_ = statusWriter.save(proxyState{
			State:      "failed",
			PID:        os.Getpid(),
			RunID:      runID,
			InstanceID: instanceID,
			LastError:  err.Error(),
		})
	}

	status := proxyState{
		State:      "starting",
		PID:        os.Getpid(),
		RunID:      runID,
		InstanceID: instanceID,
		ListenHost: listenHost,
		SSHHost:    sshHost,
		SSHPort:    sshPort,
		StartedAt:  now(),
	}
	var statusMu sync.Mutex
	var lastFailureMu sync.Mutex
	lastFailure := ""
	writeStatus := func() {
		statusMu.Lock()
		defer statusMu.Unlock()
		if err := statusWriter.save(status); err != nil {
			logger.Printf("state write failed: %v", err)
		}
	}
	if err := saveProxyState(stateFile, status); err != nil {
		logger.Printf("state write failed: %v", err)
	}

	tunnel := proxy.NewSSHTunnel(proxy.SSHOptions{
		Host:             sshHost,
		Port:             sshPort,
		User:             sshUser,
		Password:         string(password),
		KnownHostsFile:   knownHosts,
		AcceptNewHostKey: acceptNewKey,
		BindAddress:      bindAddress,
		ConnectTimeout:   proxy.ConnectTimeout,
	})
	waitCtx, cancelWait := context.WithTimeout(ctx, waitTimeout)
	attempt := 0
	logger.Printf("waiting for SSH %s@%s:%d (timeout %s)", sshUser, sshHost, sshPort, waitTimeout)
	err = tunnel.StartWithRetry(waitCtx, proxy.SSHRetryInterval, func(connectErr error) {
		attempt++
		logger.Printf("SSH not ready (attempt %d): %v", attempt, connectErr)
		statusMu.Lock()
		status.LastError = connectErr.Error()
		statusMu.Unlock()
		writeStatus()
	})
	cancelWait()
	if err != nil {
		failProxy("SSH_CONNECT_FAILED", err)
		return 1
	}
	defer tunnel.Close()
	go func() {
		<-tunnelContext.Done()
		_ = tunnel.Close()
	}()
	logger.Printf("SSH connected to %s@%s:%d", sshUser, sshHost, sshPort)
	statusMu.Lock()
	status.State = "running"
	status.LastError = ""
	statusMu.Unlock()
	tunnelMonitorStop := make(chan struct{})
	tunnelMonitorDone := make(chan struct{})
	tunnelFailed := make(chan error, 1)
	go func() {
		defer close(tunnelMonitorDone)
		for {
			select {
			case failure := <-tunnel.Failures():
				lastFailureMu.Lock()
				lastFailure = failure.Error()
				lastFailureMu.Unlock()
				logger.Printf("SSH tunnel failed: %v", failure)
				statusMu.Lock()
				status.LastError = lastFailure
				statusMu.Unlock()
				writeStatus()
				select {
				case tunnelFailed <- failure:
				default:
				}
			case <-tunnelMonitorStop:
				return
			}
		}
	}()
	go func() {
		select {
		case failure := <-tunnelFailed:
			logger.Printf("stopping SOCKS5 after SSH failure: %v", failure)
			cancelTunnel()
		case <-ctx.Done():
		}
	}()
	server := func() error {
		return proxy.Serve(tunnelContext, proxy.ServeOptions{
			ListenHost: listenHost,
			ListenPort: listenPort,
			Tunnel:     tunnel.DialContext,
			OnReady: func(address net.Addr) {
				statusMu.Lock()
				status.ListenPort = address.(*net.TCPAddr).Port
				status.PGID = currentProcessGroupID()
				statusMu.Unlock()
				writeStatus()
				logger.Printf("SOCKS5 listening on %s", address.String())
			},
		})
	}
	err = server()
	if err != nil {
		failProxy("PROXY_FAILED", err)
		tunnel.Close()
		close(tunnelMonitorStop)
		<-tunnelMonitorDone
		return 1
	} else {
		statusMu.Lock()
		status.State = "stopped"
		status.StoppedAt = now()
		lastFailureMu.Lock()
		if failure := tunnel.Failure(); failure != nil {
			lastFailure = failure.Error()
		}
		status.LastError = lastFailure
		lastFailureMu.Unlock()
		statusMu.Unlock()
		writeStatus()
	}
	tunnel.Close()
	close(tunnelMonitorStop)
	<-tunnelMonitorDone
	if ctx.Err() == nil && tunnel.Failure() != nil {
		statusMu.Lock()
		status.State = "failed"
		status.LastError = tunnel.Failure().Error()
		statusMu.Unlock()
		writeStatus()
		return 1
	}
	return 0
}

// effectiveSSHBindAddress 在 macOS 上为空配置选择非回环网卡 IPv4，避免系统路由选中 utun。
func effectiveSSHBindAddress(configured string) string {
	if configured != "" || runtime.GOOS != "darwin" {
		return configured
	}
	return proxy.DiscoverSSHBindAddress()
}

func openRotatedLog(path string) (*os.File, error) {
	info, err := os.Stat(path)
	if err == nil && info.Size() >= proxyLogRotateSize {
		_ = os.Remove(path + ".1")
		if err := os.Rename(path, path+".1"); err != nil {
			return nil, err
		}
		if err := os.Chmod(path+".1", 0o600); err != nil {
			return nil, err
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	handle, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if err := handle.Chmod(0o600); err != nil {
		_ = handle.Close()
		return nil, err
	}
	return handle, nil
}

func argumentValue(args []string, name string) string {
	for index := 0; index+1 < len(args); index++ {
		if args[index] == name {
			return args[index+1]
		}
	}
	return ""
}

func integerValue(args []string, name string, fallback int) int {
	value := argumentValue(args, name)
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return parsed
}

func hasFlag(args []string, name string) bool {
	for _, argument := range args {
		if argument == name {
			return true
		}
	}
	return false
}

func validateListenHost(host string) error {
	if host == "" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("SOCKS5 监听地址必须是回环 IPv4 或 IPv6 地址")
	}
	return nil
}

func portAvailable(host string, port int) bool {
	listener, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = listener.Close()
	return true
}
