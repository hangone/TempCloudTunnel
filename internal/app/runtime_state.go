package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"sync"
)

type proxyState struct {
	State       string `json:"state"`
	PID         int    `json:"pid,omitempty"`
	PGID        int    `json:"pgid,omitempty"`
	RunID       string `json:"run_id,omitempty"`
	InstanceID  string `json:"instance_id,omitempty"`
	ListenHost  string `json:"listen_host,omitempty"`
	ListenPort  int    `json:"listen_port,omitempty"`
	SSHHost     string `json:"ssh_host,omitempty"`
	SSHPort     int    `json:"ssh_port,omitempty"`
	StartedAt   string `json:"started_at,omitempty"`
	StoppedAt   string `json:"stopped_at,omitempty"`
	LastError   string `json:"last_error,omitempty"`
	RecordedPID int    `json:"recorded_pid,omitempty"`
}

func loadProxyState(path string) (proxyState, error) {
	var state proxyState
	found, err := proxyFile.read(path, &state)
	if err != nil {
		return proxyState{}, err
	}
	if !found {
		state.State = "stopped"
	} else if state.State == "" {
		return proxyState{}, fail("RUNTIME_STATE_INVALID", "代理状态文件缺少 state 字段：%s", path)
	}
	return state, nil
}

func saveProxyState(path string, state proxyState) error {
	return writePrivateJSON(path, state)
}

func proxyReadError(path string, err error) error {
	return fail("RUNTIME_STATE_INVALID", "无法读取代理状态文件 %s：%v", path, err)
}

func saveRunningProxyState(path string, state proxyState) error {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return saveProxyState(path, state)
	} else if err != nil {
		return proxyReadError(path, err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return proxyReadError(path, err)
	}
	var existing proxyState
	if json.Unmarshal(content, &existing) == nil {
		if existing.State == "stopped" && state.State == "running" ||
			existing.RunID != "" && state.RunID != "" && existing.RunID != state.RunID {
			return nil
		}
	}
	return saveProxyState(path, state)
}

func inspectProxy(path string) (proxyState, error) {
	state, err := loadProxyState(path)
	if err != nil || state.State != "running" && state.State != "starting" {
		return state, err
	}
	if state.PID > 0 && state.RunID != "" {
		ok, err := verifyProxyProcess(state.PID, state.RunID)
		if err != nil {
			return proxyState{}, err
		}
		if ok {
			return state, nil
		}
	}
	state.State, state.RecordedPID, state.PID = "stale", state.PID, 0
	return state, nil
}

func processExists(pid int) bool {
	if pid <= 0 {
		return false
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = process.Signal(os.Signal(syscallSignalZero))
	return err == nil || errors.Is(err, os.ErrPermission)
}

func verifyProxyProcess(pid int, runID string) (bool, error) {
	if !processExists(pid) {
		return false, nil
	}
	commandLine, err := readProcessCommandLine(pid)
	if err != nil {
		return false, nil
	}
	return strings.Contains(commandLine, "__proxy") && strings.Contains(commandLine, runID), nil
}

type proxyStatusWriter struct {
	mu   sync.Mutex
	path string
}

func (writer *proxyStatusWriter) save(state proxyState) error {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	return saveRunningProxyState(writer.path, state)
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
