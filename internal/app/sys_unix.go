//go:build unix

package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

func configureExternalCommand(*exec.Cmd) {}

func acquireStateLock(directory string) (*os.File, error) {
	handle, err := os.OpenFile(directory+"/.lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(handle.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = handle.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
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
	return false
}

func detachProcess(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func terminateProcess(process *os.Process) error {
	return process.Signal(syscall.SIGTERM)
}

func currentProcessGroupID() int {
	pgid, err := syscall.Getpgid(os.Getpid())
	if err != nil {
		return 0
	}
	return pgid
}

func reraiseSignal(received os.Signal) {
	if process, err := os.FindProcess(os.Getpid()); err == nil {
		_ = process.Signal(received)
	}
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

func readProcessCommandLine(pid int) (string, error) {
	path := fmt.Sprintf("/proc/%d/cmdline", pid)
	content, readErr := os.ReadFile(path)
	if readErr == nil {
		return strings.ReplaceAll(string(content), "\x00", " "), nil
	}
	if errors.Is(readErr, fs.ErrNotExist) || errors.Is(readErr, fs.ErrPermission) {
		return readProcessCommandLinePS(pid)
	}
	return "", readErr
}

func readProcessCommandLinePS(pid int) (string, error) {
	command, err := runCommand("ps", "-p", strconv.Itoa(pid), "-o", "command=")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(command), nil
}
