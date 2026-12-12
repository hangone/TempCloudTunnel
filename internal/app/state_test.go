package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSaveMachineStateUsesPrivatePermissions(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "nested", "tct")
	stateFile := filepath.Join(stateDir, "state.json")
	state := &machineState{
		InstanceID:   "ins-test",
		Name:         "tct-test",
		Region:       "ap-guangzhou",
		Zone:         "ap-guangzhou-6",
		User:         "ubuntu",
		SSHPort:      22,
		InstanceType: "S5.MEDIUM4",
		ImageID:      "img-test",
	}

	if err := saveMachineState(stateFile, state); err != nil {
		t.Fatal(err)
	}
	assertPermission(t, stateDir, 0o700)
	assertPermission(t, stateFile, 0o600)

	loaded, err := loadMachineState(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.InstanceID != state.InstanceID || loaded.Region != state.Region {
		t.Fatalf("读取状态 = %#v", loaded)
	}
}

func TestSaveMachineStateRepairsInsecurePermissions(t *testing.T) {
	stateDir := t.TempDir()
	if err := os.Chmod(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stateFile := filepath.Join(stateDir, "state.json")
	if err := os.WriteFile(stateFile, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(stateFile, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := saveMachineState(stateFile, &machineState{InstanceID: "ins-repaired", Region: "ap-beijing"}); err != nil {
		t.Fatal(err)
	}
	assertPermission(t, stateDir, 0o700)
	assertPermission(t, stateFile, 0o600)
}

func TestLoadMachineStateRejectsCorruptJSON(t *testing.T) {
	stateDir := t.TempDir()
	stateFile := filepath.Join(stateDir, "state.json")
	if err := os.WriteFile(stateFile, []byte(`{"version":1,"instance_id":`), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := loadMachineState(stateFile)
	assertAppError(t, err, "STATE_INVALID")
}

func TestLoadMachineStateRejectsInsecurePermissions(t *testing.T) {
	stateDir := t.TempDir()
	stateFile := filepath.Join(stateDir, "state.json")
	content, err := json.Marshal(machineState{
		Version:    stateVersion,
		InstanceID: "ins-insecure",
		Region:     "ap-guangzhou",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stateFile, content, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(stateFile, 0o644); err != nil {
		t.Fatal(err)
	}

	_, err = loadMachineState(stateFile)
	assertAppError(t, err, "STATE_PERMISSIONS_INSECURE")
	appErr := &Error{}
	if !errors.As(err, &appErr) {
		t.Fatalf("错误类型 = %T", err)
	}
	details, ok := appErr.Details.(map[string]any)
	if !ok {
		t.Fatalf("错误详情 = %#v", appErr.Details)
	}
	if details["mode"] != "0644" {
		t.Fatalf("错误详情权限 = %v，期望 0644", details["mode"])
	}
}

func TestLoadProxyStateRejectsCorruptJSON(t *testing.T) {
	stateFile := filepath.Join(t.TempDir(), "proxy-status.json")
	if err := os.WriteFile(stateFile, []byte(`{"state":`), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := loadProxyState(stateFile)
	assertAppError(t, err, "RUNTIME_STATE_INVALID")
}

func assertPermission(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("%s 权限 = %04o，期望 %04o", path, got, want)
	}
}

func assertAppError(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("期望错误码 %s，实际没有错误", code)
	}
	var appErr *Error
	if !errors.As(err, &appErr) {
		t.Fatalf("错误类型 = %T，内容 = %v", err, err)
	}
	if appErr.Code != code {
		t.Fatalf("错误码 = %s，期望 %s，内容 = %s", appErr.Code, code, appErr.Message)
	}
	if appErr.ExitCode != 1 {
		t.Fatalf("错误退出码 = %d，期望 1", appErr.ExitCode)
	}
}
