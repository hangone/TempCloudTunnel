package app

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hangone/TempCloudTunnel/internal/cloud"
)

func TestCombineErrorsPreservesAppErrorCode(t *testing.T) {
	first := errors.New("停止代理失败")
	second := fail("INSTANCE_PROTECTED", "实例开启了销毁保护。")
	combined := combineErrors(first, second)
	var appErr *Error
	if !errors.As(combined, &appErr) || appErr.Code != "INSTANCE_PROTECTED" {
		t.Fatalf("组合错误 = %#v", combined)
	}
	if !errors.Is(combined, first) || !errors.Is(combined, second) {
		t.Fatalf("组合错误丢失原因：%v", combined)
	}
	if !strings.Contains(combined.Error(), "停止代理失败") || !strings.Contains(combined.Error(), "销毁保护") {
		t.Fatalf("组合错误文本 = %s", combined.Error())
	}
}

func TestReusableRejectsRestrictedAndFailedOperation(t *testing.T) {
	tests := []struct {
		name   string
		remote cloud.RemoteInstance
		code   string
	}{
		{
			name:   "受限状态",
			remote: cloud.RemoteInstance{ID: "ins-r", State: "RUNNING", RestrictState: "RESTRICTING", LatestOperation: "RunInstances"},
			code:   "INSTANCE_RESTRICTED",
		},
		{
			name:   "最近操作失败",
			remote: cloud.RemoteInstance{ID: "ins-r", State: "RUNNING", RestrictState: "NORMAL", LatestOperation: "RunInstances", LatestOperationState: "FAILED"},
			code:   "INSTANCE_OPERATION_FAILED",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			remote := test.remote
			resource := &fakeResource{described: []*cloud.RemoteInstance{&remote}}
			current := &machineState{InstanceID: "ins-r", Region: "ap-guangzhou", User: "ubuntu", SSHPort: 22}
			command := commandContext{
				Options:  commandOptions{},
				Paths:    mustResolveTestPaths(t),
				Resource: resource,
			}
			instance, reclaimed, err := command.reusable(context.Background(), current)
			var appErr *Error
			if !errors.As(err, &appErr) || appErr.Code != test.code {
				t.Fatalf("错误 = %#v，期望 %s", err, test.code)
			}
			if instance != nil || reclaimed {
				t.Fatalf("不可复用实例返回 instance=%#v reclaimed=%v", instance, reclaimed)
			}
		})
	}
}

func TestDownKeepsStateWhenInstanceIsProtected(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	state := &machineState{
		InstanceID:         "ins-protected",
		Region:             "ap-guangzhou",
		SecurityGroup:      "sg-protected",
		SecurityGroupOwned: true,
	}
	if err := saveMachineState(filePaths.StateFile, state); err != nil {
		t.Fatal(err)
	}
	resource := &fakeResource{
		described: []*cloud.RemoteInstance{{ID: "ins-protected", State: "RUNNING", DisableApiTermination: true}},
	}
	command := commandContext{Command: "down", Paths: filePaths, Resource: resource}
	result, err := command.down()
	var appErr *Error
	if !errors.As(err, &appErr) || appErr.Code != "INSTANCE_PROTECTED" {
		t.Fatalf("错误 = %#v，期望 INSTANCE_PROTECTED", err)
	}
	data, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("返回结果 = %#v", result)
	}
	instance, _ := data["instance"].(map[string]any)
	if instance["status"] != "PROTECTED" || instance["terminated"] != false || instance["state_retained"] != true {
		t.Fatalf("实例状态 = %#v", data["instance"])
	}
	if resource.terminateCalls != 0 || len(resource.groupsDeleted) != 0 {
		t.Fatalf("保护实例被终止或删除了安全组：terminate=%d groups=%#v", resource.terminateCalls, resource.groupsDeleted)
	}
	loaded, loadErr := loadMachineState(filePaths.StateFile)
	if loadErr != nil || loaded == nil || loaded.InstanceID != "ins-protected" {
		t.Fatalf("保护实例的本地状态 = %#v, %v", loaded, loadErr)
	}
}

func TestTerminateReportsProtectedInstance(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	if err := saveMachineState(filePaths.StateFile, &machineState{InstanceID: "ins-protected", Region: "ap-guangzhou"}); err != nil {
		t.Fatal(err)
	}
	resource := &fakeResource{
		described: []*cloud.RemoteInstance{{ID: "ins-protected", State: "RUNNING", ManagedBy: "tct", DisableApiTermination: true}},
	}
	command := commandContext{
		Command:  "terminate",
		Options:  commandOptions{Region: "ap-guangzhou", InstanceID: "ins-protected", Confirm: true},
		Paths:    filePaths,
		Resource: resource,
	}
	result, err := command.terminate()
	var appErr *Error
	if !errors.As(err, &appErr) || appErr.Code != "INSTANCE_PROTECTED" {
		t.Fatalf("错误 = %#v，期望 INSTANCE_PROTECTED", err)
	}
	data, _ := result.(map[string]any)
	if data["terminated"] != false || data["disable_api_termination"] != true {
		t.Fatalf("终止结果 = %#v", data)
	}
	if resource.terminateCalls != 0 {
		t.Fatalf("保护实例仍调用了 TerminateInstance %d 次", resource.terminateCalls)
	}
	if loaded, loadErr := loadMachineState(filePaths.StateFile); loadErr != nil || loaded == nil {
		t.Fatalf("终止保护实例后本地状态丢失：%#v, %v", loaded, loadErr)
	}
}

func TestCheckReportsProxyNotRunning(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	command := commandContext{
		Command: "check",
		Options: commandOptions{ListenHost: "127.0.0.1", ListenPort: 1080},
		Paths:   filePaths,
	}
	result, err := command.check()
	var appErr *Error
	if !errors.As(err, &appErr) || appErr.Code != "PROXY_NOT_RUNNING" {
		t.Fatalf("错误 = %#v，期望 PROXY_NOT_RUNNING", err)
	}
	if result != nil {
		t.Fatalf("代理未运行时返回了结果：%#v", result)
	}
	details, _ := appErr.Details.(map[string]any)
	proxy, _ := asMap(details["proxy"])
	if details["state"] != "stopped" || proxy["state"] != "stopped" {
		t.Fatalf("代理未运行详情 = %#v", appErr.Details)
	}
}

func TestRestartInheritsStoredListenAddress(t *testing.T) {
	for _, test := range []struct {
		name         string
		explicitPort bool
		configured   int
		statePort    int
		expectedPort int
	}{
		{"继承状态端口", false, 1080, 18080, 18080},
		{"显式参数覆盖", true, 19090, 18080, 19090},
	} {
		t.Run(test.name, func(t *testing.T) {
			filePaths := mustResolveTestPaths(t)
			state := &machineState{
				InstanceID: "ins-restart",
				Region:     "ap-guangzhou",
				IP:         "203.0.113.10",
				User:       "ubuntu",
				SSHPort:    22,
				Password:   "secret",
				ListenHost: "127.0.0.1",
				ListenPort: test.statePort,
			}
			if err := saveMachineState(filePaths.StateFile, state); err != nil {
				t.Fatal(err)
			}
			var captured launchOptions
			options := defaultOptions()
			options.ListenPort = test.configured
			options.ListenPortSet = test.explicitPort
			command := commandContext{
				Command: "restart",
				Options: options,
				Paths:   filePaths,
				launchProxyHook: func(options launchOptions) (proxyState, error) {
					captured = options
					return proxyState{State: "running", ListenHost: options.ListenHost, ListenPort: options.ListenPort}, nil
				},
			}
			result, err := command.restart()
			if err != nil {
				t.Fatalf("restart 失败：%v", err)
			}
			if captured.ListenPort != test.expectedPort {
				t.Fatalf("启动代理端口 = %d，期望 %d", captured.ListenPort, test.expectedPort)
			}
			if !strings.Contains(asString(result.(map[string]any)["socks_url"]), ":"+strconv.Itoa(test.expectedPort)) {
				t.Fatalf("socks_url = %v", result.(map[string]any)["socks_url"])
			}
		})
	}
}

func TestPendingRunRestoresTTLAndListenSettings(t *testing.T) {
	stateDir := t.TempDir()
	createdAt := "2026-12-17T00:00:00Z"
	record := pendingRun{
		RunID:              "run-pending-meta",
		Region:             "ap-guangzhou",
		Zone:               "ap-guangzhou-3",
		InstanceName:       "TempCloudTunnel-test",
		InstanceType:       "S5.MEDIUM4",
		ImageID:            "img-test",
		SSHUser:            "ubuntu",
		SSHPort:            22,
		Password:           "secret",
		SecurityGroup:      "sg-test",
		SecurityGroupOwned: true,
		CreatedAt:          createdAt,
		TTL:                "2h",
		ExpiresAt:          "2030-01-01T00:00:00Z",
		ListenHost:         "127.0.0.1",
		ListenPort:         18080,
	}
	if err := savePendingRun(stateDir, record); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadPendingRuns(stateDir)
	if err != nil || len(loaded) != 1 {
		t.Fatalf("待确认记录 = %#v, %v", loaded, err)
	}
	if loaded[0].CreatedAt != createdAt || loaded[0].TTL != "2h" || loaded[0].ExpiresAt != "2030-01-01T00:00:00Z" ||
		loaded[0].ListenHost != "127.0.0.1" || loaded[0].ListenPort != 18080 {
		t.Fatalf("待确认记录字段 = %#v", loaded[0])
	}
	machine := loaded[0].machine("ins-pending-meta")
	if machine.TTL != "2h" || machine.ExpiresAt != "2030-01-01T00:00:00Z" ||
		machine.ListenHost != "127.0.0.1" || machine.ListenPort != 18080 {
		t.Fatalf("恢复实例状态 = %#v", machine)
	}
}

func TestDaemonIgnoresFailureFromOtherRun(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	if err := saveProxyState(filePaths.ProxyStatus, proxyState{
		State: "failed", RunID: "run-old", PID: 123, LastError: "旧进程失败",
	}); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	_, err := waitForProxyContext(context.Background(), filePaths, os.Getpid(), "run-new", 250*time.Millisecond)
	var appErr *Error
	if !errors.As(err, &appErr) || appErr.Code != "PROXY_START_FAILED" {
		t.Fatalf("错误 = %#v，期望 PROXY_START_FAILED", err)
	}
	if !strings.Contains(appErr.Message, "代理启动超时") {
		t.Fatalf("错误消息 = %s，期望等待超时", appErr.Message)
	}
	if time.Since(started) < 150*time.Millisecond {
		t.Fatalf("旧 RunID 的失败状态立即终止了等待：%s", time.Since(started))
	}
}

func TestStatusReportsTerminatedInstanceAndCloudMetadata(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	if err := saveMachineState(filePaths.StateFile, &machineState{
		InstanceID: "ins-status-meta", Region: "ap-guangzhou", IP: "203.0.113.10",
	}); err != nil {
		t.Fatal(err)
	}
	remote := &cloud.RemoteInstance{
		ID: "ins-status-meta", State: "TERMINATED", Zone: "ap-guangzhou-3",
		InstanceType: "S5.MEDIUM4", InstanceChargeType: "SPOTPAID",
		SecurityGroupIds: []string{"sg-test"}, ManagedBy: "tct", RunID: "run-meta",
		RestrictState: "NORMAL", LatestOperation: "TerminateInstances", LatestOperationState: "SUCCESS",
	}
	resource := &fakeResource{described: []*cloud.RemoteInstance{remote}}
	command := commandContext{Paths: filePaths, Resource: resource}
	result, err := command.status()
	if err != nil {
		t.Fatal(err)
	}
	data := result.(map[string]any)
	if data["active"] != false {
		t.Fatalf("已终止实例 active = %#v", data["active"])
	}
	cloudData, _ := data["cloud"].(map[string]any)
	if cloudData["present"] != false || cloudData["reclaimed"] != true || cloudData["state"] != "TERMINATED" ||
		cloudData["zone"] != "ap-guangzhou-3" || cloudData["managed_by"] != "tct" ||
		cloudData["latest_operation_state"] != "SUCCESS" {
		t.Fatalf("云端字段 = %#v", cloudData)
	}
}

func TestQuickstartCheckFailureReturnsQuickstartFailed(t *testing.T) {
	t.Setenv("TENCENTCLOUD_SECRET_ID", "id-test")
	t.Setenv("TENCENTCLOUD_SECRET_KEY", "key-test")
	t.Setenv("TENCENTCLOUD_SESSION_TOKEN", "")
	filePaths := mustResolveTestPaths(t)
	if err := os.Chmod(filePaths.StateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
	if listenErr != nil {
		t.Fatal(listenErr)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	resource := &fakeResource{}
	command := commandContext{
		Command: "quickstart",
		Options: commandOptions{
			QuickstartYes: true,
			QuickstartTTL: "0s",
			ListenHost:    "127.0.0.1",
			ListenPort:    port,
			Bandwidth:     10,
			SSHUser:       "ubuntu",
			SSHPort:       22,
			WaitTimeout:   time.Minute,
			SSHSource:     defaultSSHSource,
			MaxHourly:     0,
		},
		Paths:    filePaths,
		Scan:     &fakeScanner{candidates: map[string][]cloud.Candidate{"ap-guangzhou": testReadyCandidates()}},
		Resource: resource,
		launchProxyHook: func(options launchOptions) (proxyState, error) {
			return proxyState{State: "running", ListenHost: options.ListenHost, ListenPort: options.ListenPort}, nil
		},
	}
	result, err := command.quickstart()
	var appErr *Error
	if !errors.As(err, &appErr) || appErr.Code != "QUICKSTART_FAILED" {
		t.Fatalf("错误 = %#v，期望 QUICKSTART_FAILED", err)
	}
	details, _ := asMap(appErr.Details)
	if details == nil {
		t.Fatalf("错误详情为空：%#v", result)
	}
	steps := asSlice(details["steps"])
	failedCheck := false
	for _, item := range steps {
		step, _ := asMap(item)
		if step != nil && step.str("name") == "check" && step.str("status") == "failed" {
			failedCheck = true
		}
	}
	if !failedCheck {
		t.Fatalf("check 步骤未标记失败：%#v", details["steps"])
	}
	if resource.terminateCalls != 0 {
		t.Fatalf("出口检查失败后终止了实例 %d 次", resource.terminateCalls)
	}
}

func TestTCTStateDirExpandTilde(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	filePaths, err := resolvePaths("~/state")
	if err != nil {
		t.Fatal(err)
	}
	if filePaths.StateDir != filepath.Join(home, "state") {
		t.Fatalf("状态目录 = %s", filePaths.StateDir)
	}
}

func TestWatchdogCredentialPathIsAbsolute(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("TENCENTCLOUD_SECRET_ID", "")
	t.Setenv("TENCENTCLOUD_SECRET_KEY", "")
	t.Setenv("TENCENTCLOUD_SESSION_TOKEN", "")
	t.Setenv("TCT_CRED", "")
	if got, want := resolveWatchdogCredentialPath("~/creds.json"), filepath.Join(root, "creds.json"); got != want {
		t.Fatalf("显式凭据路径 = %s，期望 %s", got, want)
	}
	directory := filepath.Join(root, "config", "tct")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "credentials.json")
	if err := os.WriteFile(path, []byte(`{"SecretId":"id-test","SecretKey":"key-test"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := resolveWatchdogCredentialPath(""); got != path {
		t.Fatalf("默认凭据路径 = %s，期望 %s", got, path)
	}
}
