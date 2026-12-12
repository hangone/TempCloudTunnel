//go:build unix

package app

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

const syscallSignalZero = syscall.Signal(0)

var errStateLocked = errors.New("状态目录正在被另一个 TCT 命令使用")

func runCommand(name string, args ...string) (string, error) {
	output, err := exec.Command(name, args...).Output()
	return string(output), err
}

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
