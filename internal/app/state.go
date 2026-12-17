package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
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
	TTL                string  `json:"ttl,omitempty"`
	ExpiresAt          string  `json:"expires_at,omitempty"`
	ListenHost         string  `json:"listen_host,omitempty"`
	ListenPort         int     `json:"listen_port,omitempty"`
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
	TTL                string  `json:"ttl,omitempty"`
	ExpiresAt          string  `json:"expires_at,omitempty"`
	UpdatedAt          string  `json:"updated_at"`
}

type stateFileKind struct {
	label, unreadable, invalid string
}

var (
	machineFile = stateFileKind{"状态文件", "STATE_UNREADABLE", "STATE_INVALID"}
	pendingFile = stateFileKind{"待确认记录", "PENDING_STATE_UNREADABLE", "PENDING_STATE_INVALID"}
	proxyFile   = stateFileKind{"代理状态文件", "RUNTIME_STATE_INVALID", "RUNTIME_STATE_INVALID"}
)

func (kind stateFileKind) read(path string, target any) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if kind != pendingFile && errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if kind == proxyFile {
			return false, proxyReadError(path, err)
		}
		return false, fail(kind.unreadable, "无法检查%s %s：%v", kind.label, path, err)
	}
	mode := info.Mode()
	if !mode.IsRegular() || mode.Perm()&0o077 != 0 {
		switch kind {
		case pendingFile:
			return false, fail("PENDING_STATE_PERMISSIONS", "待确认记录必须是权限 0600 的普通文件：%s", path)
		case proxyFile:
			if !mode.IsRegular() {
				return false, fail(kind.invalid, "代理状态路径不是普通文件：%s", path)
			}
			return false, fail("RUNTIME_STATE_PERMISSIONS", "代理状态文件 %s 的权限是 %04o，请运行 chmod 600 修正。", path, mode.Perm())
		default:
			if !mode.IsRegular() {
				return false, fail(kind.invalid, "状态文件必须是普通文件：%s", path)
			}
			return false, failDetails("STATE_PERMISSIONS_INSECURE", "状态文件权限必须是 0600。", map[string]any{
				"path": path, "mode": fmt.Sprintf("%04o", mode.Perm()),
			})
		}
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return false, fail(kind.unreadable, "无法读取%s %s：%v", kind.label, path, err)
	}
	if err := json.Unmarshal(content, target); err != nil {
		return false, fail(kind.invalid, "%s不是有效 JSON：%s", kind.label, path)
	}
	return true, nil
}

func pendingRunPath(stateDir, runID string) string {
	return filepath.Join(stateDir, "pending-run-"+runID+".json")
}

func loadPendingRuns(stateDir string) ([]pendingRun, error) {
	matches, err := filepath.Glob(pendingRunPath(stateDir, "*"))
	if err != nil {
		return nil, fail("PENDING_STATE_INVALID", "无法检查待确认的实例创建记录：%v", err)
	}
	records := make([]pendingRun, 0, len(matches))
	for _, match := range matches {
		var record pendingRun
		if _, err := pendingFile.read(match, &record); err != nil {
			return nil, err
		}
		if record.Version != stateVersion || record.RunID == "" || record.Region == "" || record.Zone == "" ||
			record.InstanceType == "" || record.ImageID == "" || record.SecurityGroup == "" {
			return nil, fail("PENDING_STATE_INCOMPLETE", "待确认记录缺少必要字段：%s", match)
		}
		records = append(records, record)
	}
	return records, nil
}

func savePendingRun(stateDir string, record pendingRun) error {
	record.Version = stateVersion
	if record.CreatedAt == "" {
		record.CreatedAt = now()
	}
	return writePrivateJSON(pendingRunPath(stateDir, record.RunID), record)
}

func removePendingRun(stateDir, runID string) error {
	return removeIfExists(pendingRunPath(stateDir, runID))
}

func loadMachineState(path string) (*machineState, error) {
	var state struct {
		machineState
		Version *int `json:"version"`
	}
	if found, err := machineFile.read(path, &state); err != nil || !found {
		return nil, err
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
	if state.ExpiresAt != "" {
		if _, err := time.Parse(time.RFC3339, state.ExpiresAt); err != nil {
			return nil, fail("STATE_INVALID", "状态文件中的 expires_at 无效：%s", state.ExpiresAt)
		}
	}
	return &state.machineState, nil
}

func saveMachineState(path string, state *machineState) error {
	state.Version = stateVersion
	state.UpdatedAt = now()
	return writePrivateJSON(path, state)
}

func writePrivateJSON(path string, value any) error {
	directory := filepath.Dir(path)
	if err := ensureStateDir(directory); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fail("STATE_ENCODE_FAILED", "无法编码状态文件：%v", err)
	}
	encoded = append(encoded, '\n')
	handle, err := os.CreateTemp(directory, ".state-*.tmp")
	if err != nil {
		return fail("STATE_WRITE_FAILED", "无法写入临时状态文件：%v", err)
	}
	temporary := handle.Name()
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
	if err := syncDirectory(directory); err != nil {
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
