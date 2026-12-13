package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeStateFixture(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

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
	if loaded == nil || *loaded != *state || loaded.Version != stateVersion || loaded.UpdatedAt == "" {
		t.Fatalf("读取状态 = %#v", loaded)
	}
}

func TestSaveMachineStateRepairsInsecurePermissions(t *testing.T) {
	stateDir := t.TempDir()
	if err := os.Chmod(stateDir, 0o750); err != nil {
		t.Fatal(err)
	}
	stateFile := filepath.Join(stateDir, "state.json")
	writeStateFixture(t, stateFile, "{}", 0o644)

	if err := saveMachineState(stateFile, &machineState{InstanceID: "ins-repaired", Region: "ap-beijing"}); err != nil {
		t.Fatal(err)
	}
	assertPermission(t, stateDir, 0o750)
	assertPermission(t, stateFile, 0o600)
}

func TestLoadMachineStateRejectsCorruptJSON(t *testing.T) {
	stateFile := filepath.Join(t.TempDir(), "state.json")
	writeStateFixture(t, stateFile, `{"version":1,"instance_id":`, 0o600)
	_, err := loadMachineState(stateFile)
	assertAppError(t, err, "STATE_INVALID")
}

func TestLoadMachineStateRejectsInsecurePermissions(t *testing.T) {
	stateFile := filepath.Join(t.TempDir(), "state.json")
	writeStateFixture(t, stateFile, `{"version":1,"instance_id":"ins-insecure"}`, 0o644)
	_, err := loadMachineState(stateFile)
	details := assertAppError(t, err, "STATE_PERMISSIONS_INSECURE").Details.(map[string]any)
	if details["mode"] != "0644" || details["path"] != stateFile {
		t.Fatalf("权限错误详情 = %v", details)
	}
}

func TestLoadProxyStateRejectsCorruptJSON(t *testing.T) {
	stateFile := filepath.Join(t.TempDir(), "proxy-status.json")
	writeStateFixture(t, stateFile, `{"state":`, 0o600)
	_, err := loadProxyState(stateFile)
	assertAppError(t, err, "RUNTIME_STATE_INVALID")
}

func TestStateFileChecks(t *testing.T) {
	dir := t.TempDir()
	path := pendingRunPath(dir, "test")
	if state, err := loadMachineState(path); state != nil || err != nil {
		t.Fatalf("缺失的实例状态 = %v, %v", state, err)
	}
	if state, err := loadProxyState(path); state.State != "stopped" || err != nil {
		t.Fatalf("缺失的代理状态 = %v, %v", state, err)
	}
	writeStateFixture(t, path, "{", 0o644)
	_, err := loadProxyState(path)
	assertAppError(t, err, "RUNTIME_STATE_PERMISSIONS")
	_, err = loadPendingRuns(dir)
	assertAppError(t, err, "PENDING_STATE_PERMISSIONS")
	writeStateFixture(t, path, "{", 0o600)
	_, err = loadPendingRuns(dir)
	assertAppError(t, err, "PENDING_STATE_INVALID")
	writeStateFixture(t, path, "{}", 0o600)
	_, err = loadPendingRuns(dir)
	assertAppError(t, err, "PENDING_STATE_INCOMPLETE")
	_, err = loadProxyState(path)
	assertAppError(t, err, "RUNTIME_STATE_INVALID")
	_, err = loadMachineState(path)
	details := assertAppError(t, err, "STATE_VERSION_UNSUPPORTED").Details.(map[string]any)
	if version, ok := details["version"]; !ok || version != nil || details["expected"] != stateVersion {
		t.Fatalf("版本错误详情 = %v", details)
	}
}

func TestStateSymlinkRejected(t *testing.T) {
	dir := t.TempDir()
	path := pendingRunPath(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "missing"), path); err != nil {
		t.Fatal(err)
	}
	_, err := loadMachineState(path)
	assertAppError(t, err, "STATE_INVALID")
	_, err = loadProxyState(path)
	assertAppError(t, err, "RUNTIME_STATE_INVALID")
	_, err = loadPendingRuns(dir)
	assertAppError(t, err, "PENDING_STATE_PERMISSIONS")
}

func TestProxyStatusWriterGuards(t *testing.T) {
	writer := proxyStatusWriter{path: filepath.Join(t.TempDir(), "proxy-status.json")}
	running := proxyState{State: "running", RunID: "current"}
	for _, existing := range []proxyState{{State: "stopped"}, {State: "running", RunID: "other"}} {
		if err := saveProxyState(writer.path, existing); err != nil {
			t.Fatal(err)
		}
		if err := writer.save(running); err != nil {
			t.Fatal(err)
		}
		if got, err := loadProxyState(writer.path); err != nil || got != existing {
			t.Fatalf("写入后代理状态 = %+v, %v，期望 %+v", got, err, existing)
		}
	}
	writeStateFixture(t, writer.path, "{", 0o600)
	if err := writer.save(running); err != nil {
		t.Fatal(err)
	}
	if got, err := inspectProxy(writer.path); err != nil || got.State != "stale" || got.RunID != running.RunID {
		t.Fatalf("代理状态 = %+v, %v", got, err)
	}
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

func assertAppError(t *testing.T, err error, code string) *Error {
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
	return appErr
}
