package app

import (
	stdcontext "context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hangone/TempCloudTunnel/internal/proxy"

	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

type execResult struct {
	ExitCode    int    `json:"exit_code"`
	Signal      string `json:"signal,omitempty"`
	Stdout      string `json:"stdout"`
	Stderr      string `json:"stderr"`
	InstanceID  string `json:"instance_id"`
	SSHHost     string `json:"ssh_host"`
	SSHUser     string `json:"ssh_user"`
	Command     string `json:"command"`
	DurationSec int64  `json:"duration_seconds"`
	TimedOut    bool   `json:"timed_out,omitempty"`
}

type shellResult struct {
	ExitCode   int    `json:"exit_code"`
	Signal     string `json:"signal,omitempty"`
	InstanceID string `json:"instance_id"`
}

type remoteCommandError struct {
	ExitCode int
	AppError *Error
}

func (err *remoteCommandError) Error() string {
	return err.AppError.Error()
}

func (command *commandContext) shell() (any, error) {
	input := int(os.Stdin.Fd())
	if !term.IsTerminal(input) {
		return nil, fail(
			"INTERACTIVE_TERMINAL_REQUIRED",
			"tct shell 需要交互式终端。一次性远程命令请使用 tct exec -- COMMAND。",
		)
	}
	started := time.Now()
	waitTimeout := command.waitTimeout()
	instance, _, err := command.ensureInstanceForRemote(waitTimeout)
	if err != nil {
		return nil, err
	}
	client, err := command.connectRemoteSSH(instance, waitTimeout, started, nil)
	if err != nil {
		return nil, fail("SSH_CONNECT_FAILED", "无法连接实例 SSH：%v", err)
	}
	defer client.Close()
	ctx, cancel := stdcontext.WithCancel(command.baseContext())
	defer cancel()
	session, err := client.NewSession()
	if err != nil {
		return nil, fail("SSH_SESSION_FAILED", "无法创建 SSH 会话：%v", err)
	}
	defer session.Close()
	width, height, err := term.GetSize(input)
	if err != nil {
		return nil, fail("TERMINAL_SIZE_FAILED", "无法读取终端尺寸：%v", err)
	}
	terminalMode := os.Getenv("TERM")
	if terminalMode == "" {
		terminalMode = "xterm-256color"
	}
	if err := session.RequestPty(terminalMode, height, width, ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}); err != nil {
		return nil, fail("SSH_PTY_FAILED", "实例拒绝分配 PTY：%v", err)
	}
	stdin, err := session.StdinPipe()
	if err != nil {
		return nil, fail("SSH_SESSION_FAILED", "打开远端输入流失败：%v", err)
	}
	output := command.Stdout
	if output == nil {
		output = os.Stdout
	}
	session.Stdout = output
	session.Stderr = output
	if err := session.Shell(); err != nil {
		return nil, fail("SSH_SHELL_FAILED", "无法启动远程 shell：%v", err)
	}
	terminal, err := makeTerminalRaw(input)
	if err != nil {
		return nil, err
	}
	defer terminal.Close()
	inputDone := make(chan struct{})
	go func() {
		defer close(inputDone)
		defer stdin.Close()
		forwardShellInput(ctx, os.Stdin, stdin)
	}()
	windowChanges := make(chan os.Signal, 1)
	signal.Notify(windowChanges, syscall.SIGWINCH)
	defer signal.Stop(windowChanges)
	resizeDone := make(chan struct{})
	defer close(resizeDone)
	go func() {
		for {
			select {
			case <-windowChanges:
				nextWidth, nextHeight, sizeErr := term.GetSize(input)
				if sizeErr == nil {
					_ = session.WindowChange(nextHeight, nextWidth)
				}
			case <-resizeDone:
				return
			}
		}
	}()
	waitErr := session.Wait()
	cancel()
	_ = client.Close()
	<-inputDone
	if waitErr != nil {
		var exitError *ssh.ExitError
		if errors.As(waitErr, &exitError) {
			return &shellResult{
				InstanceID: instance.InstanceID,
				ExitCode:   exitError.ExitStatus(),
				Signal:     exitError.Signal(),
			}, nil
		}
		return nil, fail("SSH_SHELL_FAILED", "远程 shell 已退出：%v", waitErr)
	}
	return &shellResult{InstanceID: instance.InstanceID}, nil
}

func forwardShellInput(ctx stdcontext.Context, input *os.File, output io.Writer) {
	buffer := make([]byte, 4096)
	for ctx.Err() == nil {
		ready, err := terminalReadable(input, 50)
		if err != nil || ctx.Err() != nil {
			return
		}
		if !ready {
			continue
		}
		count, err := input.Read(buffer)
		if count > 0 {
			if _, writeErr := output.Write(buffer[:count]); writeErr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

type rawTerminal struct {
	input       int
	state       *term.State
	restoreDone chan struct{}
	closeOnce   sync.Once
}

func makeTerminalRaw(input int) (*rawTerminal, error) {
	state, err := term.MakeRaw(input)
	if err != nil {
		return nil, fail("TERMINAL_RAW_FAILED", "无法切换终端到 raw 模式：%v", err)
	}
	restore := make(chan struct{})
	go func() {
		signals := make(chan os.Signal, 1)
		signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
		defer signal.Stop(signals)
		select {
		case received := <-signals:
			_ = term.Restore(input, state)
			signal.Reset(received)
			if process, processErr := os.FindProcess(os.Getpid()); processErr == nil {
				_ = process.Signal(received)
			}
		case <-restore:
		}
	}()
	return &rawTerminal{
		input:       input,
		state:       state,
		restoreDone: restore,
	}, nil
}

func (terminal *rawTerminal) Close() {
	terminal.closeOnce.Do(func() {
		_ = term.Restore(terminal.input, terminal.state)
		close(terminal.restoreDone)
	})
}

type syncBuffer struct {
	mu      sync.Mutex
	builder strings.Builder
}

func (buffer *syncBuffer) Write(data []byte) (int, error) {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	return buffer.builder.Write(data)
}

func (buffer *syncBuffer) String() string {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	return buffer.builder.String()
}

func (command *commandContext) exec(remoteCommand string) (any, error) {
	started := time.Now()
	waitTimeout := command.waitTimeout()
	instance, _, err := command.ensureInstanceForRemote(waitTimeout)
	if err != nil {
		return nil, err
	}
	client, err := command.connectRemoteSSH(instance, waitTimeout, started, func(connectErr error) {
		command.progress(fmt.Sprintf("SSH 未就绪，%s 后重试：%v", proxy.SSHRetryInterval, connectErr))
	})
	if err != nil {
		return nil, fail("SSH_CONNECT_FAILED", "无法连接实例 SSH：%v", err)
	}
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		return nil, fail("SSH_SESSION_FAILED", "无法创建 SSH 会话：%v", err)
	}
	defer session.Close()
	var stdout, stderr syncBuffer
	if command.Options.Stream {
		session.Stdout = command.Stdout
		session.Stderr = command.Stderr
	} else {
		session.Stdout = &stdout
		session.Stderr = &stderr
	}
	buildResult := func() *execResult {
		result := &execResult{
			Stdout:      stdout.String(),
			Stderr:      stderr.String(),
			InstanceID:  instance.InstanceID,
			SSHHost:     instance.IP,
			SSHUser:     instance.User,
			Command:     remoteCommand,
			DurationSec: int64(time.Since(started).Seconds()),
		}
		if command.Options.Stream {
			result.Stdout = ""
			result.Stderr = ""
		}
		return result
	}
	runCtx := command.baseContext()
	var cancelRun stdcontext.CancelFunc
	if command.Options.ExecTimeout > 0 {
		runCtx, cancelRun = stdcontext.WithTimeout(runCtx, command.Options.ExecTimeout)
		defer cancelRun()
	}
	done := make(chan error, 1)
	go func() {
		done <- session.Run(remoteCommand)
	}()
	var runErr error
	select {
	case runErr = <-done:
	case <-runCtx.Done():
		_ = session.Signal(ssh.SIGKILL)
		_ = session.Close()
		select {
		case runErr = <-done:
		case <-time.After(2 * time.Second):
		}
		result := buildResult()
		cause := runCtx.Err()
		if errors.Is(cause, stdcontext.DeadlineExceeded) {
			result.TimedOut = true
			timeoutErr := failCause("REMOTE_COMMAND_TIMEOUT", cause, "远程命令超过 %s。", command.Options.ExecTimeout)
			timeoutErr.Details = result
			return nil, timeoutErr
		}
		cancelledErr := failCause("SSH_EXEC_FAILED", cause, "远程命令已取消：%v", cause)
		cancelledErr.Details = result
		return nil, cancelledErr
	}
	exitCode := 0
	signalName := ""
	if runErr != nil {
		var exitError *ssh.ExitError
		if errors.As(runErr, &exitError) {
			exitCode = exitError.ExitStatus()
			signalName = exitError.Signal()
		} else {
			result := buildResult()
			execErr := failCause("SSH_EXEC_FAILED", runErr, "远程命令执行失败：%v", runErr)
			execErr.Details = result
			return nil, execErr
		}
	}
	result := buildResult()
	result.ExitCode = exitCode
	result.Signal = signalName
	if err := remoteExitError(result); err != nil {
		return nil, err
	}
	return result, nil
}

// connectRemoteSSH 在等待窗口内重试 SSH 连接，直到实例 sshd 就绪。
func (command *commandContext) connectRemoteSSH(instance *machineState, waitTimeout time.Duration, started time.Time, onRetry func(error)) (*ssh.Client, error) {
	if instance.Password == "" {
		return nil, fail("INSTANCE_PASSWORD_MISSING", "状态文件缺少实例 SSH 密码。")
	}
	remaining := waitTimeout - time.Since(started)
	if remaining < time.Second {
		remaining = time.Second
	}
	dialCtx, cancel := stdcontext.WithTimeout(command.baseContext(), remaining)
	defer cancel()
	return proxy.NewSSHClientWithRetry(dialCtx, proxy.SSHOptions{
		Host:             instance.IP,
		Port:             instance.SSHPort,
		User:             instance.User,
		Password:         instance.Password,
		KnownHostsFile:   command.Paths.KnownHosts,
		AcceptNewHostKey: command.Options.AcceptNewHostKey,
		BindAddress:      effectiveSSHBindAddress(command.Options.SSHBindAddress),
	}, proxy.SSHRetryInterval, onRetry)
}

func quoteRemoteCommand(parts []string) (string, error) {
	if len(parts) == 0 {
		return "", fail("REMOTE_COMMAND_REQUIRED", "tct exec 需要远程命令，例如 tct exec -- uname -a。")
	}
	quoted := make([]string, 0, len(parts))
	for _, part := range parts {
		if strings.IndexByte(part, 0) >= 0 {
			return "", fail("REMOTE_COMMAND_INVALID", "远程命令参数包含 NUL 字符。")
		}
		quoted = append(quoted, shellQuote(part))
	}
	return strings.Join(quoted, " "), nil
}

func shellQuote(value string) string {
	if value == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func writeRemoteText(stdout, stderr io.Writer, result *execResult) error {
	if result.Stdout != "" {
		if _, err := io.WriteString(stdout, result.Stdout); err != nil {
			return err
		}
	}
	if result.Stderr != "" {
		if _, err := io.WriteString(stderr, result.Stderr); err != nil {
			return err
		}
	}
	return nil
}

func remoteExitError(result *execResult) error {
	if result.ExitCode == 0 {
		return nil
	}
	return &remoteCommandError{
		ExitCode: result.ExitCode,
		AppError: &Error{
			Code:     "REMOTE_COMMAND_FAILED",
			Message:  fmt.Sprintf("远程命令退出码为 %d。", result.ExitCode),
			Details:  result,
			ExitCode: result.ExitCode,
		},
	}
}
