//go:build windows

package app

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

const stillActiveExitCode = 259

func configureExternalCommand(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
}

func acquireStateLock(directory string) (*os.File, error) {
	handle, err := os.OpenFile(filepath.Join(directory, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	var overlapped windows.Overlapped
	err = windows.LockFileEx(
		windows.Handle(handle.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, &overlapped,
	)
	if err != nil {
		_ = handle.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, errStateLocked
		}
		return nil, err
	}
	return handle, nil
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer windows.CloseHandle(handle)
	var exitCode uint32
	if err := windows.GetExitCodeProcess(handle, &exitCode); err != nil {
		return false
	}
	return exitCode == stillActiveExitCode
}

func detachProcess(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
	}
}

func terminateProcess(process *os.Process) error {
	return process.Kill()
}

func currentProcessGroupID() int {
	return 0
}

func reraiseSignal(received os.Signal) {
	code := 130
	if received == syscall.SIGTERM {
		code = 143
	}
	os.Exit(code)
}

func syncDirectory(string) error {
	return nil
}

func readProcessCommandLine(pid int) (string, error) {
	if pid <= 0 {
		return "", fmt.Errorf("进程号无效：%d", pid)
	}
	script := fmt.Sprintf(
		"$process = Get-CimInstance Win32_Process -Filter 'ProcessId=%d'; if ($null -ne $process -and $null -ne $process.CommandLine) { [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes([string]$process.CommandLine)) }",
		pid,
	)
	candidates := make([]string, 0, 3)
	if systemRoot := os.Getenv("SystemRoot"); systemRoot != "" {
		candidates = append(candidates, filepath.Join(systemRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe"))
	}
	candidates = append(candidates, "powershell.exe", "pwsh.exe")
	var output string
	var err error
	for _, executable := range candidates {
		output, err = runCommand(executable, "-NoProfile", "-NonInteractive", "-Command", script)
		if err == nil {
			break
		}
	}
	if err != nil {
		return "", err
	}
	encoded := strings.TrimSpace(strings.ReplaceAll(output, "\x00", ""))
	if encoded == "" {
		return "", nil
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	return strings.ReplaceAll(string(decoded), "\x00", ""), nil
}
