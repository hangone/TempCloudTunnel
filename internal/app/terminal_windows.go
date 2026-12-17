//go:build windows

package app

import (
	"errors"
	"fmt"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/term"
)

var (
	kernel32DLL          = windows.NewLazySystemDLL("kernel32.dll")
	procPeekNamedPipe    = kernel32DLL.NewProc("PeekNamedPipe")
	procPeekConsoleInput = kernel32DLL.NewProc("PeekConsoleInputW")
	procReadConsoleInput = kernel32DLL.NewProc("ReadConsoleInputW")
)

type consoleInputRecord struct {
	EventType       uint16
	_               uint16
	KeyDown         int32
	RepeatCount     uint16
	VirtualKeyCode  uint16
	VirtualScanCode uint16
	UnicodeChar     uint16
	ControlKeyState uint32
}

func configureTerminal() {
	for _, fd := range []uintptr{os.Stdout.Fd(), os.Stderr.Fd()} {
		handle := windows.Handle(fd)
		var mode uint32
		if windows.GetConsoleMode(handle, &mode) == nil {
			_ = windows.SetConsoleMode(handle, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING|windows.ENABLE_PROCESSED_OUTPUT)
		}
	}
}

func enableTerminalRaw(fd int) (*term.State, error) {
	state, err := term.MakeRaw(fd)
	if err != nil {
		return nil, err
	}
	handle := windows.Handle(fd)
	var mode uint32
	if err := windows.GetConsoleMode(handle, &mode); err != nil {
		_ = term.Restore(fd, state)
		return nil, err
	}
	mode &^= windows.ENABLE_MOUSE_INPUT | windows.ENABLE_WINDOW_INPUT | windows.ENABLE_QUICK_EDIT_MODE
	mode |= windows.ENABLE_EXTENDED_FLAGS
	if err := windows.SetConsoleMode(handle, mode); err != nil {
		_ = term.Restore(fd, state)
		return nil, err
	}
	return state, nil
}

func restoreTerminal(fd int, state *term.State) error {
	return term.Restore(fd, state)
}

func terminalSize(fd int) (int, int, error) {
	width, height, err := term.GetSize(fd)
	if err == nil {
		return width, height, nil
	}
	for _, fallback := range []int{int(os.Stdout.Fd()), int(os.Stderr.Fd())} {
		if fallback == fd {
			continue
		}
		if nextWidth, nextHeight, fallbackErr := term.GetSize(fallback); fallbackErr == nil {
			return nextWidth, nextHeight, nil
		}
	}
	console, openErr := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if openErr == nil {
		defer console.Close()
		if nextWidth, nextHeight, sizeErr := term.GetSize(int(console.Fd())); sizeErr == nil {
			return nextWidth, nextHeight, nil
		}
	}
	return 0, 0, err
}

func terminalReadable(file *os.File, timeout int) (bool, error) {
	handle := windows.Handle(file.Fd())
	fileType, err := windows.GetFileType(handle)
	if err != nil {
		return false, err
	}
	if fileType == windows.FILE_TYPE_PIPE {
		return pipeReadable(handle, timeout)
	}
	if fileType == windows.FILE_TYPE_DISK {
		return true, nil
	}
	var mode uint32
	if windows.GetConsoleMode(handle, &mode) == nil {
		return consoleReadable(handle, timeout)
	}
	wait := uint32(windows.INFINITE)
	if timeout >= 0 {
		wait = uint32(timeout)
	}
	event, err := windows.WaitForSingleObject(handle, wait)
	if err != nil {
		return false, err
	}
	if event == windows.WAIT_OBJECT_0 {
		return true, nil
	}
	if event == uint32(windows.WAIT_TIMEOUT) {
		return false, nil
	}
	return false, fmt.Errorf("终端等待失败：%d", event)
}

func consoleReadable(handle windows.Handle, timeout int) (bool, error) {
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(time.Duration(timeout) * time.Millisecond)
	}
	for {
		ready, err := consoleInputReady(handle)
		if err != nil {
			return false, err
		}
		if ready {
			return true, nil
		}
		if timeout == 0 {
			return false, nil
		}
		wait := uint32(windows.INFINITE)
		if timeout > 0 {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return false, nil
			}
			wait = uint32(remaining / time.Millisecond)
			if wait == 0 {
				wait = 1
			}
		}
		event, err := windows.WaitForSingleObject(handle, wait)
		if err != nil {
			return false, err
		}
		if event == uint32(windows.WAIT_TIMEOUT) {
			return false, nil
		}
		if event != windows.WAIT_OBJECT_0 {
			return false, fmt.Errorf("终端等待失败：%d", event)
		}
	}
}

func consoleInputReady(handle windows.Handle) (bool, error) {
	for {
		var record consoleInputRecord
		var count uint32
		result, _, callErr := procPeekConsoleInput.Call(
			uintptr(handle),
			uintptr(unsafe.Pointer(&record)),
			1,
			uintptr(unsafe.Pointer(&count)),
		)
		if result == 0 {
			return false, callErr
		}
		if count == 0 {
			return false, nil
		}
		if consoleInputProducesCharacters(record) {
			return true, nil
		}
		var consumed uint32
		result, _, callErr = procReadConsoleInput.Call(
			uintptr(handle),
			uintptr(unsafe.Pointer(&record)),
			1,
			uintptr(unsafe.Pointer(&consumed)),
		)
		if result == 0 {
			return false, callErr
		}
	}
}

func consoleInputProducesCharacters(record consoleInputRecord) bool {
	if record.EventType != windows.KEY_EVENT || record.KeyDown == 0 {
		return false
	}
	if record.UnicodeChar != 0 {
		return true
	}
	if record.VirtualKeyCode >= 0x70 && record.VirtualKeyCode <= 0x87 {
		return true
	}
	switch record.VirtualKeyCode {
	case 0x08, 0x09, 0x0D, 0x1B,
		0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x27, 0x28,
		0x2D, 0x2E:
		return true
	}
	return false
}

func pipeReadable(handle windows.Handle, timeout int) (bool, error) {
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(time.Duration(timeout) * time.Millisecond)
	}
	for {
		var available uint32
		result, _, callErr := procPeekNamedPipe.Call(
			uintptr(handle),
			0, 0, 0,
			uintptr(unsafe.Pointer(&available)),
			0,
		)
		if result != 0 {
			if available > 0 {
				return true, nil
			}
		} else if errors.Is(callErr, windows.ERROR_BROKEN_PIPE) {
			return true, nil
		} else {
			return false, callErr
		}
		if timeout == 0 {
			return false, nil
		}
		if timeout > 0 && !time.Now().Before(deadline) {
			return false, nil
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func watchTerminalResize(input int, onChange func(width, height int)) func() {
	done := make(chan struct{})
	width, height, _ := terminalSize(input)
	go func() {
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				nextWidth, nextHeight, err := terminalSize(input)
				if err == nil && (nextWidth != width || nextHeight != height) {
					width, height = nextWidth, nextHeight
					onChange(width, height)
				}
			case <-done:
				return
			}
		}
	}()
	return func() { close(done) }
}
