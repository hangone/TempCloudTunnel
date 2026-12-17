//go:build unix

package app

import (
	"errors"
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

func configureTerminal() {}

func enableTerminalRaw(fd int) (*term.State, error) {
	return term.MakeRaw(fd)
}

func restoreTerminal(fd int, state *term.State) error {
	return term.Restore(fd, state)
}

func terminalSize(fd int) (int, int, error) {
	return term.GetSize(fd)
}

func terminalReadable(file *os.File, timeout int) (bool, error) {
	descriptors := []unix.PollFd{{Fd: int32(file.Fd()), Events: unix.POLLIN}}
	for {
		count, err := unix.Poll(descriptors, timeout)
		if !errors.Is(err, unix.EINTR) {
			return count > 0, err
		}
	}
}

func watchTerminalResize(input int, onChange func(width, height int)) func() {
	changes := make(chan os.Signal, 1)
	signal.Notify(changes, syscall.SIGWINCH)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-changes:
				if width, height, err := term.GetSize(input); err == nil {
					onChange(width, height)
				}
			case <-done:
				return
			}
		}
	}()
	return func() {
		signal.Stop(changes)
		close(done)
	}
}
