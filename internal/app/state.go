package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

const stateVersion = 1

type pendingRun struct {
	Version            int     `json:"version"`
	RunID              string  `json:"run_id"`
	ClientToken        string  `json:"client_token"`
	Region             string  `json:"region"`
	Zone               string  `json:"zone"`
	InstanceName       string  `json:"instance_name"`
	SSHUser            string  `json:"ssh_user"`
	SSHPort            int     `json:"ssh_port"`
	InstanceType       string  `json:"instance_type"`
	ImageID            string  `json:"image_id"`
	Arch               string  `json:"arch,omitempty"`
	Hourly             float64 `json:"hourly,omitempty"`
	SecurityGroup      string  `json:"security_group"`
	SecurityGroupOwned bool    `json:"security_group_owned"`
	SSHSource          string  `json:"ssh_source,omitempty"`
	Password           string  `json:"password"`
	CreatedAt          string  `json:"created_at"`
}

type machineState struct {
	Version            int     `json:"version"`
	InstanceID         string  `json:"instance_id"`
	Name               string  `json:"name"`
	Region             string  `json:"region"`
	Zone               string  `json:"zone"`
	IP                 string  `json:"ip,omitempty"`
	User               string  `json:"user"`
	SSHPort            int     `json:"ssh_port"`
	Password           string  `json:"password,omitempty"`
	SecurityGroup      string  `json:"security_group,omitempty"`
	SecurityGroupOwned bool    `json:"security_group_owned"`
	InstanceType       string  `json:"instance_type"`
	ImageID            string  `json:"image_id"`
	Arch               string  `json:"arch,omitempty"`
	PriceHour          float64 `json:"price_hour,omitempty"`
	Created            string  `json:"created"`
	SSHSource          string  `json:"ssh_source,omitempty"`
	CloudState         string  `json:"cloud_state,omitempty"`
	ListenHost         string  `json:"listen_host,omitempty"`
	ListenPort         int     `json:"listen_port,omitempty"`
	UpdatedAt          string  `json:"updated_at"`
}

func pendingRunPath(stateDir, runID string) string {
	return filepath.Join(stateDir, fmt.Sprintf("pending-run-%s.json", runID))
}

func loadPendingRuns(stateDir string) ([]pendingRun, error) {
	matches, err := filepath.Glob(filepath.Join(stateDir, "pending-run-*.json"))
	if err != nil {
		return nil, fail("PENDING_STATE_INVALID", "无法检查待确认的实例创建记录：%v", err)
	}
	records := make([]pendingRun, 0, len(matches))
	for _, match := range matches {
		info, statErr := os.Lstat(match)
		if statErr != nil {
			return nil, fail("PENDING_STATE_UNREADABLE", "无法检查待确认记录 %s：%v", match, statErr)
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
			return nil, fail("PENDING_STATE_PERMISSIONS", "待确认记录必须是权限 0600 的普通文件：%s", match)
		}
		content, readErr := os.ReadFile(match)
		if readErr != nil {
			return nil, fail("PENDING_STATE_UNREADABLE", "无法读取待确认记录 %s：%v", match, readErr)
		}
		var record pendingRun
		if err := json.Unmarshal(content, &record); err != nil {
			return nil, fail("PENDING_STATE_INVALID", "待确认记录不是有效 JSON：%s", match)
		}
		if record.Version != stateVersion ||
			record.RunID == "" ||
			record.Region == "" ||
			record.Zone == "" ||
			record.InstanceType == "" ||
			record.ImageID == "" ||
			record.SecurityGroup == "" {
			return nil, fail("PENDING_STATE_INCOMPLETE", "待确认记录缺少必要字段：%s", match)
		}
		records = append(records, record)
	}
	return records, nil
}

func savePendingRun(stateDir string, record pendingRun) error {
	record.Version = stateVersion
	record.CreatedAt = now()
	return writePrivateJSON(pendingRunPath(stateDir, record.RunID), record)
}

func removePendingRun(stateDir, runID string) error {
	return removeIfExists(pendingRunPath(stateDir, runID))
}

func loadMachineState(path string) (*machineState, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fail("STATE_UNREADABLE", "无法检查状态文件 %s：%v", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fail("STATE_INVALID", "状态文件必须是普通文件：%s", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, failDetails("STATE_PERMISSIONS_INSECURE", "状态文件权限必须是 0600。", map[string]any{
			"path": path,
			"mode": fmt.Sprintf("%04o", info.Mode().Perm()),
		})
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, fail("STATE_UNREADABLE", "无法读取状态文件 %s：%v", path, err)
	}
	var state struct {
		machineState
		Version *int `json:"version"`
	}
	if err := json.Unmarshal(content, &state); err != nil {
		return nil, fail("STATE_INVALID", "状态文件不是有效 JSON：%s", path)
	}
	if state.Version == nil || *state.Version != stateVersion {
		version := any(nil)
		if state.Version != nil {
			version = *state.Version
		}
		return nil, failDetails(
			"STATE_VERSION_UNSUPPORTED",
			fmt.Sprintf("状态文件版本不受支持：%s", path),
			map[string]any{"version": version, "expected": stateVersion},
		)
	}
	state.machineState.Version = *state.Version
	return &state.machineState, nil
}

func saveMachineState(path string, state *machineState) error {
	state.Version = stateVersion
	state.UpdatedAt = now()
	return writePrivateJSON(path, state)
}

func writePrivateJSON(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fail("STATE_DIR_CREATE_FAILED", "无法创建状态目录 %s：%v", filepath.Dir(path), err)
	}
	if err := os.Chmod(filepath.Dir(path), 0o700); err != nil {
		return fail("STATE_DIR_PERMISSIONS_FAILED", "无法设置状态目录权限：%v", err)
	}
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fail("STATE_ENCODE_FAILED", "无法编码状态文件：%v", err)
	}
	encoded = append(encoded, '\n')
	temporary := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	handle, err := os.OpenFile(temporary, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fail("STATE_WRITE_FAILED", "无法写入临时状态文件：%v", err)
	}
	removeTemporary := true
	defer func() {
		_ = handle.Close()
		if removeTemporary {
			_ = os.Remove(temporary)
		}
	}()
	if _, err := handle.Write(encoded); err != nil {
		return fail("STATE_WRITE_FAILED", "无法写入临时状态文件：%v", err)
	}
	if err := handle.Sync(); err != nil {
		return fail("STATE_SYNC_FAILED", "无法同步状态文件：%v", err)
	}
	if err := handle.Chmod(0o600); err != nil {
		return fail("STATE_PERMISSIONS_FAILED", "无法设置状态文件权限：%v", err)
	}
	if err := handle.Close(); err != nil {
		return fail("STATE_WRITE_FAILED", "无法关闭临时状态文件：%v", err)
	}
	if err := os.Rename(temporary, path); err != nil {
		return fail("STATE_RENAME_FAILED", "无法替换状态文件 %s：%v", path, err)
	}
	removeTemporary = false
	if err := syncDirectory(filepath.Dir(path)); err != nil {
		return fail("STATE_SYNC_FAILED", "无法同步状态目录：%v", err)
	}
	return nil
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}
