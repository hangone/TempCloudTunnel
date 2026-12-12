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
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return proxyState{State: "stopped"}, nil
	}
	if err != nil {
		return proxyState{}, fail("RUNTIME_STATE_INVALID", "无法读取代理状态文件 %s：%v", path, err)
	}
	info, statErr := os.Stat(path)
	if statErr != nil || !info.Mode().IsRegular() {
		return proxyState{}, fail("RUNTIME_STATE_INVALID", "代理状态路径不是普通文件：%s", path)
	}
	var state proxyState
	if err := json.Unmarshal(content, &state); err != nil {
		return proxyState{}, fail("RUNTIME_STATE_INVALID", "代理状态文件不是有效 JSON：%s", path)
	}
	if state.State == "" {
		return proxyState{}, fail("RUNTIME_STATE_INVALID", "代理状态文件缺少 state 字段：%s", path)
	}
	return state, nil
}

func saveProxyState(path string, state proxyState) error {
	return writePrivateJSON(path, state)
}

func saveRunningProxyState(path string, state proxyState) error {
	_, err := os.Stat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err == nil {
		var existing proxyState
		content, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if json.Unmarshal(content, &existing) == nil {
			if existing.State == "stopped" && state.State == "running" {
				return nil
			}
			if existing.RunID != "" && existing.RunID != state.RunID {
				return nil
			}
		}
	}
	return saveProxyState(path, state)
}

func inspectProxy(path string) (proxyState, error) {
	state, err := loadProxyState(path)
	if err != nil {
		return proxyState{}, err
	}
	if state.State != "running" {
		return state, nil
	}
	if state.PID <= 0 || state.RunID == "" {
		state.State = "stale"
		state.RecordedPID = state.PID
		state.PID = 0
		return state, nil
	}
	ok, err := verifyProxyProcess(state.PID, state.RunID)
	if err != nil {
		return proxyState{}, err
	}
	if !ok {
		state.State = "stale"
		state.RecordedPID = state.PID
		state.PID = 0
	}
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
