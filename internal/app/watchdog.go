package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hangone/TempCloudTunnel/internal/cloud"
)

type watchdogRecord struct {
	PID        int
	ExpiresAt  string
	Token      string
	Credential string
}

func startWatchdog(filePaths paths, expiresAt, credentialPath string) error {
	if expiresAt == "" {
		return nil
	}
	if credentialPath != "" {
		absolute, err := filepath.Abs(credentialPath)
		if err != nil {
			return fmt.Errorf("无法解析凭据文件路径：%w", err)
		}
		credentialPath = absolute
	}
	existing := readWatchdogRecord(filePaths.WatchdogPID)
	if existing.PID > 0 && processAlive(existing.PID) {
		if existing.ExpiresAt == expiresAt && existing.Credential == credentialPath {
			return nil
		}
		terminateWatchdog(filePaths)
	}
	token, err := newRunID()
	if err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("无法定位当前可执行文件：%w", err)
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		return fmt.Errorf("无法解析当前可执行文件路径：%w", err)
	}
	command := exec.Command(executable,
		"__watchdog",
		"--state-dir", filePaths.StateDir,
		"--expires-at", expiresAt,
		"--watchdog-token", token,
	)
	if credentialPath != "" {
		command.Args = append(command.Args, "--credentials", credentialPath)
	}
	command.Stdin = nil
	command.Stdout = nil
	command.Stderr = nil
	command.Dir = filePaths.StateDir
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := command.Start(); err != nil {
		return err
	}
	content := fmt.Sprintf("%d\n%s\n%s\n%s\n", command.Process.Pid, expiresAt, token, credentialPath)
	if err := os.WriteFile(filePaths.WatchdogPID, []byte(content), 0o600); err != nil {
		_ = command.Process.Kill()
		return fmt.Errorf("写入 watchdog PID 失败：%w", err)
	}
	return command.Process.Release()
}

func runWatchdog(args []string) int {
	stateDir := argumentValue(args, "--state-dir")
	expiresAt := argumentValue(args, "--expires-at")
	credentialPath := argumentValue(args, "--credentials")
	if stateDir == "" || expiresAt == "" {
		return 2
	}
	filePaths, err := resolvePaths(stateDir)
	if err != nil {
		return 1
	}
	deadline, parseErr := time.Parse(time.RFC3339, expiresAt)
	if parseErr != nil {
		return 2
	}
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	<-timer.C
	if !watchdogOwnsRecord(filePaths.WatchdogPID, os.Getpid()) {
		return 0
	}
	for attempt := 1; attempt <= 5; attempt++ {
		err = reapExpired(filePaths, credentialPath)
		if err == nil {
			removeOwnWatchdogRecord(filePaths.WatchdogPID, os.Getpid())
			return 0
		}
		appendWatchdogLog(filePaths.ProxyLog, fmt.Sprintf("到期回收第 %d 次失败：%v", attempt, err))
		if attempt < 5 {
			time.Sleep(30 * time.Second)
		}
	}
	removeOwnWatchdogRecord(filePaths.WatchdogPID, os.Getpid())
	return 1
}

func appendWatchdogLog(path, message string) {
	handle, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer handle.Close()
	_, _ = fmt.Fprintf(handle, "%s watchdog: %s\n", time.Now().Format(time.RFC3339), message)
}

func reapExpired(filePaths paths, credentialPath string) error {
	creds, credentialErr := loadCredentials(credentialPath)
	if credentialErr != nil {
		return credentialErr
	}
	client, clientErr := cloud.NewTencentClient(cloud.Credentials{
		SecretID:  creds.SecretID,
		SecretKey: creds.SecretKey,
	})
	if clientErr != nil {
		return clientErr
	}
	options := defaultOptions()
	options.StateDir = filePaths.StateDir
	commandContext := &commandContext{
		Command:  "reap",
		Options:  options,
		Paths:    filePaths,
		Scan:     client,
		Resource: client,
	}
	_, executeErr := commandContext.execute()
	return executeErr
}

func watchdogStatus(filePaths paths) map[string]any {
	state, err := loadMachineState(filePaths.StateFile)
	if err != nil || state == nil || state.ExpiresAt == "" {
		return map[string]any{"enabled": false}
	}
	record := readWatchdogRecord(filePaths.WatchdogPID)
	if record.PID <= 0 || !processAlive(record.PID) {
		return map[string]any{"enabled": false, "expires_at": state.ExpiresAt}
	}
	expiresAt := record.ExpiresAt
	if expiresAt == "" {
		expiresAt = state.ExpiresAt
	}
	return map[string]any{
		"enabled":    true,
		"expires_at": expiresAt,
		"pid":        record.PID,
		"instances":  1,
	}
}

func readWatchdogRecord(path string) watchdogRecord {
	content, err := os.ReadFile(path)
	if err != nil {
		return watchdogRecord{}
	}
	lines := strings.Split(strings.TrimSpace(string(content)), "\n")
	record := watchdogRecord{}
	if len(lines) > 0 {
		if pid, parseErr := strconv.Atoi(strings.TrimSpace(lines[0])); parseErr == nil && pid > 0 {
			record.PID = pid
		}
	}
	if len(lines) > 1 {
		record.ExpiresAt = strings.TrimSpace(lines[1])
	}
	if len(lines) > 2 {
		record.Token = strings.TrimSpace(lines[2])
	}
	if len(lines) > 3 {
		record.Credential = strings.TrimSpace(lines[3])
	}
	return record
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = process.Signal(syscall.Signal(0))
	if err == nil {
		return true
	}
	if errors.Is(err, syscall.EPERM) {
		return true
	}
	if errors.Is(err, syscall.ESRCH) || errors.Is(err, os.ErrProcessDone) {
		return false
	}
	return false
}

func terminateWatchdog(filePaths paths) {
	record := readWatchdogRecord(filePaths.WatchdogPID)
	if record.PID > 0 && record.PID != os.Getpid() && processAlive(record.PID) {
		commandLine, err := readProcessCommandLine(record.PID)
		verified := err == nil &&
			strings.Contains(commandLine, "__watchdog") &&
			strings.Contains(commandLine, "--state-dir") &&
			strings.Contains(commandLine, filePaths.StateDir)
		if record.Token != "" {
			verified = verified && strings.Contains(commandLine, record.Token)
		}
		if verified {
			if process, findErr := os.FindProcess(record.PID); findErr == nil {
				_ = process.Signal(syscall.SIGTERM)
			}
		}
	}
	_ = os.Remove(filePaths.WatchdogPID)
}

func clearWatchdog(filePaths paths) error {
	terminateWatchdog(filePaths)
	return nil
}

func watchdogOwnsRecord(path string, pid int) bool {
	record := readWatchdogRecord(path)
	return record.PID == pid
}

func removeOwnWatchdogRecord(path string, pid int) {
	record := readWatchdogRecord(path)
	if record.PID != pid {
		return
	}
	err := os.Remove(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return
	}
}
