package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hangone/TempCloudTunnel/internal/cloud"

	tcerr "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
)

type fakeResource struct {
	described         []*cloud.RemoteInstance
	describeErr       error
	findResults       [][]cloud.RemoteInstance
	findErrs          []error
	findCalls         int
	createdIDs        []string
	createErr         error
	groups            []string
	groupRunIDs       []string
	groupDeleteErr    error
	terminateErr      error
	terminateErrs     []error
	waitTerminatedErr error
	terminateCalls    int
	groupsDeleted     []string
	deleteOrder       func(string)
	createRequests    []cloud.CreateRequest
	waitReadyErr      error
}

type fakeScanner struct {
	candidates map[string][]cloud.Candidate
}

func (scanner *fakeScanner) Regions(_ context.Context) ([]string, error) {
	regions := make([]string, 0, len(scanner.candidates))
	for region := range scanner.candidates {
		regions = append(regions, region)
	}
	sort.Strings(regions)
	return regions, nil
}

func (scanner *fakeScanner) ScanRegion(_ context.Context, region string, _ cloud.ScanOptions) ([]cloud.Candidate, error) {
	return scanner.candidates[region], nil
}

func (resource *fakeResource) DescribeInstance(_ context.Context, _, _ string) (*cloud.RemoteInstance, error) {
	if resource.describeErr != nil {
		return nil, resource.describeErr
	}
	if len(resource.described) == 0 {
		return nil, nil
	}
	item := resource.described[0]
	if len(resource.described) > 1 {
		resource.described = resource.described[1:]
	}
	return item, nil
}

func (resource *fakeResource) FindInstancesByRunID(_ context.Context, _, _ string) ([]cloud.RemoteInstance, error) {
	resource.findCalls++
	if len(resource.findErrs) > 0 {
		err := resource.findErrs[0]
		resource.findErrs = resource.findErrs[1:]
		if err != nil {
			return nil, err
		}
	}
	if len(resource.findResults) == 0 {
		return nil, nil
	}
	result := resource.findResults[0]
	if len(resource.findResults) > 1 {
		resource.findResults = resource.findResults[1:]
	}
	return result, nil
}

func (resource *fakeResource) ListInstances(_ context.Context, _ string) ([]cloud.RemoteInstance, error) {
	return nil, nil
}

func (resource *fakeResource) CreateSecurityGroup(_ context.Context, _, _, _ string, _ int, runID string) (string, error) {
	resource.groups = append(resource.groups, "sg-test")
	resource.groupRunIDs = append(resource.groupRunIDs, runID)
	return "sg-test", nil
}

func (resource *fakeResource) DeleteSecurityGroup(_ context.Context, _, groupID string) error {
	if resource.deleteOrder != nil {
		resource.deleteOrder(groupID)
	}
	if resource.groupDeleteErr != nil {
		return resource.groupDeleteErr
	}
	resource.groupsDeleted = append(resource.groupsDeleted, groupID)
	return nil
}

func (resource *fakeResource) CreateInstance(_ context.Context, _ string, request cloud.CreateRequest) (string, error) {
	resource.createRequests = append(resource.createRequests, request)
	if resource.createErr != nil {
		return "", resource.createErr
	}
	if len(resource.createdIDs) == 0 {
		return "ins-test", nil
	}
	instanceID := resource.createdIDs[0]
	if len(resource.createdIDs) > 1 {
		resource.createdIDs = resource.createdIDs[1:]
	}
	return instanceID, nil
}

func (resource *fakeResource) WaitForInstanceIP(_ context.Context, region, instanceID string, _ func(string)) (cloud.RemoteInstance, error) {
	if resource.waitReadyErr != nil {
		return cloud.RemoteInstance{}, resource.waitReadyErr
	}
	return cloud.RemoteInstance{ID: instanceID, IP: "203.0.113.10", State: "RUNNING"}, nil
}

func (resource *fakeResource) TerminateInstance(_ context.Context, _, _ string) error {
	resource.terminateCalls++
	if len(resource.terminateErrs) > 0 {
		err := resource.terminateErrs[0]
		resource.terminateErrs = resource.terminateErrs[1:]
		return err
	}
	return resource.terminateErr
}

func (resource *fakeResource) WaitForTerminated(_ context.Context, _, _ string) error {
	return resource.waitTerminatedErr
}

type followTestWriter struct {
	mu        sync.Mutex
	buffer    bytes.Buffer
	first     chan struct{}
	failed    chan struct{}
	failAfter int
}

func (writer *followTestWriter) Write(data []byte) (int, error) {
	writer.mu.Lock()
	remaining := len(data)
	if writer.failAfter > 0 {
		remaining = writer.failAfter - writer.buffer.Len()
		if remaining < 0 {
			remaining = 0
		}
		if remaining > len(data) {
			remaining = len(data)
		}
	}
	n, err := writer.buffer.Write(data[:remaining])
	shouldFail := writer.failAfter > 0 && writer.buffer.Len() >= writer.failAfter
	writer.mu.Unlock()
	if shouldFail {
		writer.signalFailure()
		return n, io.ErrClosedPipe
	}
	select {
	case writer.first <- struct{}{}:
	default:
	}
	return n, err
}

func (writer *followTestWriter) String() string {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	return writer.buffer.String()
}

func (writer *followTestWriter) signalFailure() {
	select {
	case writer.failed <- struct{}{}:
	default:
	}
}

func TestStatusAndDownRunWithoutCloudState(t *testing.T) {
	t.Setenv("TENCENTCLOUD_SECRET_ID", "")
	t.Setenv("TENCENTCLOUD_SECRET_KEY", "")
	t.Setenv("TCT_CRED", filepath.Join(t.TempDir(), "missing-credentials.json"))

	for _, test := range []struct {
		command string
		stderr  bool
	}{
		{command: "status", stderr: false},
		{command: "down", stderr: true},
	} {
		t.Run(test.command, func(t *testing.T) {
			stateDir := filepath.Join(t.TempDir(), "state")
			var stdout, stderr bytes.Buffer
			exitCode := Run([]string{test.command, "--state-dir", stateDir}, &stdout, &stderr)
			if exitCode != 0 {
				t.Fatalf("退出码 = %d，stdout = %s，stderr = %s", exitCode, stdout.String(), stderr.String())
			}
			if stderr.Len() != 0 {
				t.Fatalf("stderr = %q", stderr.String())
			}
			payload := decodePayload(t, stdout.Bytes())
			if !payload.OK || payload.Command != test.command {
				t.Fatalf("响应 = %#v", payload)
			}
			data := payload.Data.(map[string]any)
			if test.command == "status" {
				if data["instance"] != nil || boolValue(data["active"]) {
					t.Fatalf("空状态 status = %#v", data)
				}
				proxy := data["proxy"].(map[string]any)
				if proxy["state"] != "stopped" {
					t.Fatalf("代理状态 = %v", proxy["state"])
				}
			} else {
				if boolValue(data["stopped"]) || data["instance"] != nil {
					t.Fatalf("空状态 down = %#v", data)
				}
			}
			assertPermission(t, stateDir, 0o700)
		})
	}
}

func TestDoctorReadySemantics(t *testing.T) {
	credentialsPath := filepath.Join(t.TempDir(), "credentials.json")
	if err := os.WriteFile(credentialsPath, []byte(`{"SecretId":"test-id","SecretKey":"test-key"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	runDoctor := func(t *testing.T, stateDir string, port int) map[string]any {
		t.Helper()
		var stdout, stderr bytes.Buffer
		exitCode := Run([]string{
			"doctor",
			"--state-dir", stateDir,
			"--credentials", credentialsPath,
			"--listen-host", defaultListenHost,
			"--listen-port", strconv.Itoa(port),
			"--offline",
		}, &stdout, &stderr)
		if exitCode != 0 || stderr.Len() != 0 {
			t.Fatalf("退出码 = %d，stdout = %s，stderr = %s", exitCode, stdout.String(), stderr.String())
		}
		payload := decodePayload(t, stdout.Bytes())
		if !payload.OK {
			t.Fatalf("doctor 失败：%s", stdout.String())
		}
		return payload.Data.(map[string]any)
	}

	t.Run("busy port makes doctor not ready", func(t *testing.T) {
		stateDir := filepath.Join(t.TempDir(), "state")
		port := freeTestPort(t)
		listener, err := net.Listen("tcp", net.JoinHostPort(defaultListenHost, strconv.Itoa(port)))
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()

		result := runDoctor(t, stateDir, port)
		if boolValue(result["ready"]) {
			t.Fatalf("端口被外部进程占用时 ready = true：%#v", result["checks"])
		}
		portCheck := findCheck(t, result, "default_port")
		if boolValue(portCheck["ok"]) {
			t.Fatalf("占用端口检查通过：%#v", portCheck)
		}
	})

	t.Run("insecure state directory makes doctor not ready", func(t *testing.T) {
		stateDir := filepath.Join(t.TempDir(), "state")
		if err := ensureStateDir(stateDir); err != nil {
			t.Fatal(err)
		}
		port := freeTestPort(t)

		filePaths, err := resolvePaths(stateDir)
		if err != nil {
			t.Fatal(err)
		}
		options := commandOptions{
			CredentialsPath: credentialsPath,
			ListenHost:      defaultListenHost,
			ListenPort:      port,
		}
		command := commandContext{Command: "doctor", Options: options, Paths: filePaths}
		data, err := command.execute()
		if err != nil {
			t.Fatal(err)
		}
		result := data.(map[string]any)
		stateCheck := findCheck(t, result, "state_dir")
		if !boolValue(stateCheck["ok"]) {
			t.Fatalf("doctor 未修复状态目录权限：%#v", stateCheck)
		}
		assertPermission(t, stateDir, 0o700)
	})

	t.Run("all checks pass", func(t *testing.T) {
		stateDir := filepath.Join(t.TempDir(), "state")
		if err := ensureStateDir(stateDir); err != nil {
			t.Fatal(err)
		}
		port := freeTestPort(t)

		result := runDoctor(t, stateDir, port)
		if !boolValue(result["ready"]) {
			t.Fatalf("所有检查通过时 ready = false：%#v", result["checks"])
		}
	})
}

func TestLogsFollowMissingFileAndRotation(t *testing.T) {
	stateDir := t.TempDir()
	logPath := filepath.Join(stateDir, "proxy.log")
	writer := &followTestWriter{first: make(chan struct{}, 1), failed: make(chan struct{}, 1), failAfter: 9}
	done := make(chan error, 1)
	go func() {
		done <- followLogs(logPath, 200, writer)
	}()

	waitForFileSize(t, logPath, 0)
	info, err := os.Stat(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("首次创建的日志权限 = %04o，期望 0600", info.Mode().Perm())
	}

	handle, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := handle.WriteString("old\n"); err != nil {
		t.Fatal(err)
	}
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
	waitForFileSize(t, logPath, 4)
	waitForWriterText(t, writer, "old\n")
	if err := os.Rename(logPath, logPath+".1"); err != nil {
		t.Fatal(err)
	}
	rotated, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rotated.WriteString("new\nx"); err != nil {
		t.Fatal(err)
	}
	if err := rotated.Close(); err != nil {
		t.Fatal(err)
	}

	select {
	case <-writer.failed:
	case <-time.After(5 * time.Second):
		t.Fatal("followLogs 没有读取轮转后的新日志")
	}
	select {
	case err := <-done:
		if !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("followLogs 错误 = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("followLogs 没有响应写入错误退出")
	}
	if got := writer.String(); !strings.Contains(got, "old\n") || !strings.Contains(got, "new\n") {
		t.Fatalf("follow 输出 = %q，期望包含旧日志和轮转后的新日志", got)
	}
}

func TestOpenRotatedLog(t *testing.T) {
	stateDir := t.TempDir()
	logPath := filepath.Join(stateDir, "proxy.log")
	if err := os.Chmod(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte(strings.Repeat("x", proxyLogRotateSize)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(logPath, 0o644); err != nil {
		t.Fatal(err)
	}
	handle, err := openRotatedLog(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := handle.WriteString("after rotation"); err != nil {
		t.Fatal(err)
	}
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
	assertPermission(t, logPath, 0o600)
	assertPermission(t, logPath+".1", 0o600)

	rotated, err := os.Stat(logPath + ".1")
	if err != nil {
		t.Fatal(err)
	}
	if rotated.Size() != proxyLogRotateSize {
		t.Fatalf("轮转文件大小 = %d，期望 %d", rotated.Size(), proxyLogRotateSize)
	}
	content, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "after rotation" {
		t.Fatalf("新日志 = %q", content)
	}
}

func TestCLIArgumentErrorsExitWithTwo(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	tests := [][]string{
		{},
		{"unknown"},
		{"status", "--unknown"},
		{"status", "extra"},
		{"plan", "--max-hourly", "not-a-number"},
		{"logs", "--lines", "not-a-number"},
		{"doctor", "--listen-port", "invalid"},
		{"shell", "extra"},
	}

	for _, args := range tests {
		name := strings.Join(args, " ")
		if name == "" {
			name = "missing command"
		}
		t.Run(name, func(t *testing.T) {
			fullArgs := append([]string{}, args...)
			if len(args) > 0 && commandNames[args[0]] {
				fullArgs = append(fullArgs, "--state-dir", stateDir)
			}
			var stdout, stderr bytes.Buffer
			exitCode := Run(fullArgs, &stdout, &stderr)
			if exitCode != 2 {
				t.Fatalf("退出码 = %d，期望 2；stdout = %s，stderr = %s", exitCode, stdout.String(), stderr.String())
			}
			payload := decodePayload(t, stdout.Bytes())
			if payload.OK || payload.Error == nil || payload.Error.Code != "ARGUMENT_INVALID" {
				t.Fatalf("参数错误响应 = %#v", payload)
			}
		})
	}
}

func TestCustomSSHPortRequiresCustomImage(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	arguments := []string{
		"up",
		"--state-dir", stateDir,
		"--ssh-port", "2222",
	}
	var stdout, stderr bytes.Buffer
	exitCode := Run(arguments, &stdout, &stderr)
	if exitCode != 2 {
		t.Fatalf("退出码 = %d，期望 2；stdout = %s，stderr = %s", exitCode, stdout.String(), stderr.String())
	}
	payload := decodePayload(t, stdout.Bytes())
	if payload.OK || payload.Error == nil || payload.Error.Code != "SSH_PORT_REQUIRES_CUSTOM_IMAGE" {
		t.Fatalf("错误响应 = %#v", payload)
	}
}

func TestDownContinuesCloudCleanupAfterProxyStopFailure(t *testing.T) {
	stateDir := t.TempDir()
	filePaths, err := resolvePaths(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveMachineState(filePaths.StateFile, &machineState{
		InstanceID:         "ins-down",
		Region:             "ap-guangzhou",
		SecurityGroup:      "sg-down",
		SecurityGroupOwned: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filePaths.ProxyStatus, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	resource := &fakeResource{described: []*cloud.RemoteInstance{{ID: "ins-down", State: "RUNNING"}}}
	command := commandContext{
		Options:  commandOptions{},
		Paths:    filePaths,
		Resource: resource,
	}
	result, err := command.down()
	if err == nil {
		t.Fatal("代理状态损坏时 down 返回了成功")
	}
	if resource.terminateCalls != 1 {
		t.Fatalf("终止实例调用次数 = %d，期望 1", resource.terminateCalls)
	}
	if len(resource.groupsDeleted) != 1 || resource.groupsDeleted[0] != "sg-down" {
		t.Fatalf("删除的安全组 = %#v", resource.groupsDeleted)
	}
	data := result.(map[string]any)
	instance := data["instance"].(map[string]any)
	if !boolValue(instance["terminated"]) {
		t.Fatalf("down 结果 = %#v", data)
	}
	if !fileExists(filePaths.StateFile) {
		t.Fatal("代理未确认停止时 state.json 被删除")
	}
}

func TestDownRemovesOrphanSecurityGroupWithoutStateFile(t *testing.T) {
	stateDir := t.TempDir()
	filePaths, err := resolvePaths(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	resource := &fakeResource{}
	command := commandContext{Paths: filePaths, Resource: resource}
	if err := command.saveSecurityGroupRecord("ap-guangzhou", "sg-orphan"); err != nil {
		t.Fatal(err)
	}
	result, err := command.down()
	if err != nil {
		t.Fatal(err)
	}
	if len(resource.groupsDeleted) != 1 || resource.groupsDeleted[0] != "sg-orphan" {
		t.Fatalf("删除的安全组 = %#v", resource.groupsDeleted)
	}
	if fileExists(command.securityGroupRecordPath("ap-guangzhou")) {
		t.Fatal("遗留安全组记录仍然存在")
	}
	if boolValue(result.(map[string]any)["stopped"]) {
		t.Fatalf("无本地代理时 stopped = %#v", result)
	}
}

func TestDownRemovesOrphanGroupsAfterActiveInstanceCleanup(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	state := &machineState{
		InstanceID:         "ins-active",
		Region:             "ap-guangzhou",
		SecurityGroup:      "sg-active",
		SecurityGroupOwned: true,
	}
	if err := saveMachineState(filePaths.StateFile, state); err != nil {
		t.Fatal(err)
	}
	command := commandContext{Paths: filePaths}
	if err := command.saveSecurityGroupRecord("ap-beijing", "sg-stale"); err != nil {
		t.Fatal(err)
	}
	resource := &fakeResource{
		described: []*cloud.RemoteInstance{{ID: state.InstanceID, State: "RUNNING"}},
	}
	resource.deleteOrder = func(groupID string) {
		if groupID == state.SecurityGroup && resource.terminateCalls == 0 {
			t.Fatalf("安全组 %s 在实例终止前被删除", groupID)
		}
	}
	command.Resource = resource
	if _, err := command.down(); err != nil {
		t.Fatal(err)
	}
	if len(resource.groupsDeleted) != 2 {
		t.Fatalf("删除的安全组 = %#v，期望当前安全组和遗留安全组", resource.groupsDeleted)
	}
	if fileExists(command.securityGroupRecordPath("ap-beijing")) {
		t.Fatal("遗留安全组记录仍然存在")
	}
	if fileExists(filePaths.StateFile) {
		t.Fatal("清理成功后 state.json 仍然存在")
	}
}

func TestDownKeepsRecoveryStateWhenTerminationIsUnconfirmed(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	state := &machineState{
		InstanceID:         "ins-pending-down",
		Region:             "ap-guangzhou",
		SecurityGroup:      "sg-pending-down",
		SecurityGroupOwned: true,
	}
	if err := saveMachineState(filePaths.StateFile, state); err != nil {
		t.Fatal(err)
	}
	resource := &fakeResource{
		described:         []*cloud.RemoteInstance{{ID: state.InstanceID, State: "RUNNING"}},
		terminateErr:      errors.New("终止请求失败"),
		waitTerminatedErr: errors.New("等待终止超时"),
	}
	command := commandContext{Paths: filePaths, Resource: resource}
	result, err := command.down()
	if err == nil {
		t.Fatal("终止失败时 down 返回了成功")
	}
	if !fileExists(filePaths.StateFile) {
		t.Fatal("终止未确认时 state.json 被删除")
	}
	if !fileExists(command.securityGroupRecordPath(state.Region)) {
		t.Fatal("终止未确认时安全组记录被删除")
	}
	if len(resource.groupsDeleted) != 0 {
		t.Fatalf("终止未确认时删除了安全组：%#v", resource.groupsDeleted)
	}
	data := result.(map[string]any)
	instance := data["instance"].(map[string]any)
	if boolValue(instance["terminated"]) {
		t.Fatalf("终止失败却报告 terminated=true：%#v", instance)
	}
}

func TestDownKeepsResourcesWhenDescribeFails(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	state := &machineState{
		InstanceID:         "ins-query-failed",
		Region:             "ap-guangzhou",
		SecurityGroup:      "sg-query-failed",
		SecurityGroupOwned: true,
	}
	if err := saveMachineState(filePaths.StateFile, state); err != nil {
		t.Fatal(err)
	}
	resource := &fakeResource{describeErr: errors.New("无法连接到腾讯云")}
	command := commandContext{Paths: filePaths, Resource: resource}
	result, err := command.down()
	if err == nil {
		t.Fatal("查询失败时 down 返回了成功")
	}
	if !fileExists(filePaths.StateFile) {
		t.Fatal("查询失败时 state.json 被删除")
	}
	if !fileExists(command.securityGroupRecordPath(state.Region)) {
		t.Fatal("查询失败时安全组记录被删除")
	}
	if len(resource.groupsDeleted) != 0 || resource.terminateCalls != 0 {
		t.Fatalf("查询失败后仍修改了云资源：groups=%#v terminate=%d", resource.groupsDeleted, resource.terminateCalls)
	}
	if createCalls := len(resource.createRequests); createCalls != 0 {
		t.Fatalf("查询失败后创建了 %d 个实例", createCalls)
	}
	instance := result.(map[string]any)["instance"].(map[string]any)
	if boolValue(instance["terminated"]) {
		t.Fatalf("查询失败却报告 terminated=true：%#v", instance)
	}
}

func TestDownTreatsEmptyDescribeAsUnconfirmed(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	state := &machineState{
		InstanceID:         "ins-empty-describe",
		Region:             "ap-guangzhou",
		SecurityGroup:      "sg-empty-describe",
		SecurityGroupOwned: true,
	}
	if err := saveMachineState(filePaths.StateFile, state); err != nil {
		t.Fatal(err)
	}
	resource := &fakeResource{}
	command := commandContext{Paths: filePaths, Resource: resource}
	result, err := command.down()
	requireAppCode(t, err, "INSTANCE_QUERY_UNCONFIRMED")
	if !fileExists(filePaths.StateFile) {
		t.Fatal("查询结果不明确时 state.json 被删除")
	}
	if !fileExists(command.securityGroupRecordPath(state.Region)) {
		t.Fatal("查询结果不明确时安全组记录未保留")
	}
	if resource.terminateCalls != 0 || len(resource.groupsDeleted) != 0 {
		t.Fatalf("查询结果不明确时修改了云资源：terminate=%d groups=%#v", resource.terminateCalls, resource.groupsDeleted)
	}
	instance := result.(map[string]any)["instance"].(map[string]any)
	if boolValue(instance["terminated"]) {
		t.Fatalf("查询结果不明确却报告 terminated=true：%#v", instance)
	}
}

func TestDownKeepsSecurityGroupUntilTerminationIsConfirmed(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	state := &machineState{
		InstanceID:         "ins-wait-timeout",
		Region:             "ap-guangzhou",
		SecurityGroup:      "sg-wait-timeout",
		SecurityGroupOwned: true,
	}
	if err := saveMachineState(filePaths.StateFile, state); err != nil {
		t.Fatal(err)
	}
	resource := &fakeResource{
		described:         []*cloud.RemoteInstance{{ID: state.InstanceID, State: "RUNNING"}},
		waitTerminatedErr: errors.New("等待终止超时"),
	}
	command := commandContext{Paths: filePaths, Resource: resource}
	result, err := command.down()
	if err == nil {
		t.Fatal("终止未确认时 down 返回了成功")
	}
	if len(resource.groupsDeleted) != 0 {
		t.Fatalf("终止未确认时删除了安全组：%#v", resource.groupsDeleted)
	}
	if !fileExists(filePaths.StateFile) || !fileExists(command.securityGroupRecordPath(state.Region)) {
		t.Fatal("终止未确认时删除了恢复记录")
	}
	instance := result.(map[string]any)["instance"].(map[string]any)
	if boolValue(instance["terminated"]) {
		t.Fatalf("等待超时却报告 terminated=true：%#v", instance)
	}
}

func TestDownUnconfirmedWaitKeepsLocalState(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	state := &machineState{
		InstanceID:         "ins-wait-unconfirmed",
		Region:             "ap-guangzhou",
		SecurityGroup:      "sg-wait-unconfirmed",
		SecurityGroupOwned: true,
	}
	if err := saveMachineState(filePaths.StateFile, state); err != nil {
		t.Fatal(err)
	}
	resource := &fakeResource{
		described:         []*cloud.RemoteInstance{{ID: state.InstanceID, State: "RUNNING"}},
		waitTerminatedErr: cloud.ErrInstanceUnconfirmed,
	}
	command := commandContext{Paths: filePaths, Resource: resource}
	result, err := command.down()
	var appErr *Error
	if !errors.As(err, &appErr) || appErr.Code != "INSTANCE_QUERY_UNCONFIRMED" {
		t.Fatalf("错误码 = %#v", err)
	}
	if len(resource.groupsDeleted) != 0 {
		t.Fatalf("终止未确认时删除了安全组：%#v", resource.groupsDeleted)
	}
	if !fileExists(filePaths.StateFile) || !fileExists(command.securityGroupRecordPath(state.Region)) {
		t.Fatal("终止未确认时删除了恢复记录")
	}
	instance := result.(map[string]any)["instance"].(map[string]any)
	if boolValue(instance["terminated"]) {
		t.Fatalf("等待未确认却报告 terminated=true：%#v", instance)
	}
	if instance["status"] != "UNCONFIRMED" || instance["cloud_state"] != "RUNNING" {
		t.Fatalf("状态字段 = %#v", instance)
	}
}

func TestGroupRetryStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	attempts := 0
	resource := &fakeResource{groupDeleteErr: errors.Join(cloud.ErrSecurityGroupInUse, errors.New("busy")), deleteOrder: func(string) {
		attempts++
		cancel()
	}}
	command := commandContext{Resource: resource, Paths: mustResolveTestPaths(t)}
	err := command.deleteOwnedGroup(ctx, &machineState{SecurityGroup: "sg-test", SecurityGroupOwned: true})
	if attempts != 1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("attempts = %d, error = %v", attempts, err)
	}
}

func TestDeleteInstanceAndGroupKeepsSecurityGroupWhenWaitFails(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	state := &machineState{
		InstanceID:         "ins-delete-wait-failed",
		Region:             "ap-guangzhou",
		SecurityGroup:      "sg-delete-wait-failed",
		SecurityGroupOwned: true,
	}
	if err := saveMachineState(filePaths.StateFile, state); err != nil {
		t.Fatal(err)
	}
	resource := &fakeResource{waitTerminatedErr: errors.New("等待终止超时")}
	command := commandContext{Paths: filePaths, Resource: resource}
	if err := command.deleteInstanceAndGroup(context.Background(), state); err == nil {
		t.Fatal("终止未确认时清理返回了成功")
	}
	if len(resource.groupsDeleted) != 0 {
		t.Fatalf("终止未确认时删除了安全组：%#v", resource.groupsDeleted)
	}
	if !fileExists(filePaths.StateFile) {
		t.Fatal("终止未确认时删除了 state.json")
	}
}

func TestCreateInstanceRecoversLostResponseByRunID(t *testing.T) {
	resource := &fakeResource{
		createErr:   errors.New("响应丢失"),
		findResults: [][]cloud.RemoteInstance{{{ID: "ins-recovered", State: "PENDING"}}},
	}
	command := commandContext{
		Options:  commandOptions{Name: "tct", SSHUser: "ubuntu", SSHPort: 22, SSHSource: "203.0.113.10"},
		Paths:    mustResolveTestPaths(t),
		Resource: resource,
	}
	state, err := command.createInstance(context.Background(), []cloud.Candidate{{
		Region: "ap-guangzhou", Zone: "ap-guangzhou-3", InstanceType: "S5.MEDIUM4",
		ImageID: "img-test", Arch: "x86_64", Hourly: 0.1,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if state.InstanceID != "ins-recovered" || state.IP != "203.0.113.10" {
		t.Fatalf("恢复后的实例 = %#v", state)
	}
	if len(resource.createRequests) != 1 || resource.createRequests[0].RunID == "" {
		t.Fatalf("创建请求 = %#v", resource.createRequests)
	}
}

func TestEmptyInstanceIDKeepsPendingRun(t *testing.T) {
	resource := &fakeResource{createdIDs: []string{""}, findResults: [][]cloud.RemoteInstance{{{State: "PENDING"}}}}
	command := commandContext{Options: defaultOptions(), Paths: mustResolveTestPaths(t), Resource: resource}
	command.Options.SSHSource = "203.0.113.10"
	candidate := cloud.Candidate{Region: "ap-guangzhou", Zone: "a", InstanceType: "small", ImageID: "img-test"}
	_, err := command.createInstance(t.Context(), []cloud.Candidate{candidate, candidate})
	var appErr *Error
	if !errors.As(err, &appErr) || appErr.Code != "INSTANCE_CREATE_UNCERTAIN" {
		t.Fatalf("create: %v", err)
	}
	if len(resource.createRequests) != 1 || len(resource.groupsDeleted) > 0 || !hasPendingRecords(command.Paths.StateDir) {
		t.Fatal("expected one request with pending state and security group retained")
	}
}

func TestUpUsesPlannedCandidates(t *testing.T) {
	resource := &fakeResource{}
	command := commandContext{Options: defaultOptions(), Paths: mustResolveTestPaths(t), Resource: resource}
	command.Options.SSHSource, command.Options.NoProxy = "203.0.113.10", true
	candidates := []cloud.Candidate{{Region: "ap-guangzhou", Zone: "a", InstanceType: "small", ImageID: "img-test"}}
	if _, err := command.upWithCandidates(candidates); err != nil {
		t.Fatal(err)
	}
	if len(resource.createRequests) != 1 || resource.createRequests[0].InstanceType != "small" {
		t.Fatal("expected one request with the planned instance type")
	}
}

func TestCreateInstanceStopsAfterUncertainRecovery(t *testing.T) {
	synctest.Test(t, testUncertainRecovery)
}

func testUncertainRecovery(t *testing.T) {
	resource := &fakeResource{
		createErr: errors.New("响应丢失"),
		findErrs:  []error{errors.New("标签查询失败")},
	}
	command := commandContext{
		Options:  commandOptions{Name: "tct", SSHUser: "ubuntu", SSHPort: 22, SSHSource: "203.0.113.10"},
		Paths:    mustResolveTestPaths(t),
		Resource: resource,
	}
	candidates := []cloud.Candidate{
		{Region: "ap-guangzhou", Zone: "ap-guangzhou-3", InstanceType: "S5.MEDIUM4", ImageID: "img-a", Arch: "x86_64"},
		{Region: "ap-shanghai", Zone: "ap-shanghai-2", InstanceType: "S5.MEDIUM4", ImageID: "img-b", Arch: "x86_64"},
	}
	_, err := command.createInstance(context.Background(), candidates)
	appErr, ok := err.(*Error)
	if !ok || appErr.Code != "INSTANCE_CREATE_UNCERTAIN" {
		t.Fatalf("错误 = %#v，期望 INSTANCE_CREATE_UNCERTAIN", err)
	}
	if len(resource.createRequests) != 1 {
		t.Fatalf("创建请求次数 = %d，期望 1", len(resource.createRequests))
	}
	if resource.findCalls < 2 {
		t.Fatalf("标签查询次数 = %d，期望轮询", resource.findCalls)
	}
}

func TestCreateInstanceContinuesAfterDefiniteCreateError(t *testing.T) {
	synctest.Test(t, testDefiniteCreateError)
}

func testDefiniteCreateError(t *testing.T) {
	resource := &fakeResource{
		createErr: &tcerr.TencentCloudSDKError{
			Code:    "ResourceInsufficient",
			Message: "库存不足",
		},
	}
	command := commandContext{
		Options:  commandOptions{Name: "tct", SSHUser: "ubuntu", SSHPort: 22, SSHSource: "203.0.113.10"},
		Paths:    mustResolveTestPaths(t),
		Resource: resource,
	}
	candidates := []cloud.Candidate{
		{Region: "ap-guangzhou", Zone: "ap-guangzhou-3", InstanceType: "S5.MEDIUM4", ImageID: "img-a", Arch: "x86_64"},
		{Region: "ap-shanghai", Zone: "ap-shanghai-2", InstanceType: "S5.MEDIUM4", ImageID: "img-b", Arch: "x86_64"},
	}
	_, err := command.createInstance(context.Background(), candidates)
	appErr, ok := err.(*Error)
	if !ok || appErr.Code != "INSTANCE_CREATE_FAILED" {
		t.Fatalf("错误 = %#v，期望 INSTANCE_CREATE_FAILED", err)
	}
	if len(resource.createRequests) != 2 {
		t.Fatalf("创建请求次数 = %d，期望 2", len(resource.createRequests))
	}
	if len(resource.groupsDeleted) != 2 {
		t.Fatalf("删除的安全组 = %#v，期望两个候选地域的安全组", resource.groupsDeleted)
	}
}

func TestUpCleansSecurityGroupsFromFailedCandidate(t *testing.T) {
	synctest.Test(t, testFailedCandidateCleanup)
}

func testFailedCandidateCleanup(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	resource := &fakeResource{
		createErr: &tcerr.TencentCloudSDKError{
			Code:    "ResourceInsufficient",
			Message: "库存不足",
		},
	}
	scan := &fakeScanner{candidates: map[string][]cloud.Candidate{
		"ap-beijing": {
			{
				Region: "ap-beijing", Zone: "ap-beijing-2", InstanceType: "S5.MEDIUM4",
				ImageID: "img-beijing", Arch: "x86_64",
			},
		},
		"ap-guangzhou": {
			{
				Region: "ap-guangzhou", Zone: "ap-guangzhou-3", InstanceType: "S5.MEDIUM4",
				ImageID: "img-guangzhou", Arch: "x86_64",
			},
		},
	}}
	command := commandContext{
		Options:  commandOptions{Name: "tct", SSHUser: "ubuntu", SSHPort: 22, SSHSource: "203.0.113.10"},
		Paths:    filePaths,
		Resource: resource,
		Scan:     scan,
	}
	if _, err := command.up(); err == nil {
		t.Fatal("两个候选都创建失败时 up 返回了成功")
	}
	if len(resource.groupsDeleted) != 2 {
		t.Fatalf("up 失败后删除的安全组 = %#v", resource.groupsDeleted)
	}
	if hasSecurityGroupRecords(filePaths.StateDir) {
		t.Fatal("up 失败后仍留有安全组记录")
	}
}

func TestPendingRunReconcilesWithMatchingState(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	state := &machineState{
		InstanceID: "ins-existing",
		Region:     "ap-guangzhou",
		User:       "ubuntu",
		SSHPort:    22,
	}
	if err := saveMachineState(filePaths.StateFile, state); err != nil {
		t.Fatal(err)
	}
	record := pendingRun{
		RunID:              "run-conflict",
		ClientToken:        "tct-run-conflict",
		Region:             "ap-guangzhou",
		Zone:               "ap-guangzhou-3",
		InstanceName:       "tct",
		SSHUser:            "ubuntu",
		SSHPort:            22,
		InstanceType:       "S5.MEDIUM4",
		ImageID:            "img-conflict",
		SecurityGroup:      "sg-conflict",
		SecurityGroupOwned: true,
		Password:           "test-password",
	}
	if err := savePendingRun(filePaths.StateDir, record); err != nil {
		t.Fatal(err)
	}
	resource := &fakeResource{
		findResults: [][]cloud.RemoteInstance{{{ID: state.InstanceID, State: "RUNNING"}}},
	}
	command := commandContext{Paths: filePaths, Resource: resource}
	for name, reconcile := range map[string]func(context.Context) error{
		"up":   command.reconcilePendingRuns,
		"down": command.reconcilePendingRunsForDown,
	} {
		t.Run(name, func(t *testing.T) {
			if err := saveMachineState(filePaths.StateFile, state); err != nil {
				t.Fatal(err)
			}
			if err := savePendingRun(filePaths.StateDir, record); err != nil {
				t.Fatal(err)
			}
			err := reconcile(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			current, loadErr := loadMachineState(filePaths.StateFile)
			if loadErr != nil {
				t.Fatal(loadErr)
			}
			if current == nil || current.InstanceID != "ins-existing" {
				t.Fatalf("对账后的状态 = %#v", current)
			}
			if fileExists(pendingRunPath(filePaths.StateDir, record.RunID)) {
				t.Fatal("对账后的待确认记录仍然存在")
			}
		})
	}
}

func TestPendingRunWithMismatchedStateRemainsAmbiguous(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	state := &machineState{
		InstanceID: "ins-existing",
		Region:     "ap-guangzhou",
		User:       "ubuntu",
		SSHPort:    22,
	}
	if err := saveMachineState(filePaths.StateFile, state); err != nil {
		t.Fatal(err)
	}
	record := pendingRun{
		RunID:              "run-other",
		ClientToken:        "tct-run-other",
		Region:             "ap-beijing",
		Zone:               "ap-beijing-2",
		InstanceName:       "tct",
		SSHUser:            "ubuntu",
		SSHPort:            22,
		InstanceType:       "S5.MEDIUM4",
		ImageID:            "img-other",
		SecurityGroup:      "sg-other",
		SecurityGroupOwned: true,
		Password:           "test-password",
	}
	if err := savePendingRun(filePaths.StateDir, record); err != nil {
		t.Fatal(err)
	}
	resource := &fakeResource{
		findResults: [][]cloud.RemoteInstance{{{ID: "ins-other", State: "RUNNING"}}},
	}
	command := commandContext{Paths: filePaths, Resource: resource}
	err := command.reconcilePendingRuns(context.Background())
	appErr, ok := err.(*Error)
	if !ok || appErr.Code != "PENDING_RUNS_AMBIGUOUS" {
		t.Fatalf("错误 = %#v，期望 PENDING_RUNS_AMBIGUOUS", err)
	}
	details := appErr.Details.(map[string]any)
	if details["pending_instance_id"] != "ins-other" || details["state_instance_id"] != "ins-existing" {
		t.Fatalf("歧义详情 = %#v", details)
	}
	if !fileExists(pendingRunPath(filePaths.StateDir, record.RunID)) {
		t.Fatal("实例不匹配时删除了待确认记录")
	}
}

func TestPendingRunSkipsProtectedSecurityGroupWhileReconciling(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	record := pendingRun{
		RunID:              "run-pending-protected",
		ClientToken:        "tct-run-protected",
		Region:             "ap-guangzhou",
		Zone:               "ap-guangzhou-3",
		InstanceName:       "tct",
		SSHUser:            "ubuntu",
		SSHPort:            22,
		InstanceType:       "S5.MEDIUM4",
		ImageID:            "img-protected",
		SecurityGroup:      "sg-pending-protected",
		SecurityGroupOwned: true,
		Password:           "test-password",
	}
	if err := savePendingRun(filePaths.StateDir, record); err != nil {
		t.Fatal(err)
	}
	command := commandContext{Paths: filePaths}
	if err := command.saveSecurityGroupRecord(record.Region, record.SecurityGroup); err != nil {
		t.Fatal(err)
	}
	resource := &fakeResource{
		findResults: [][]cloud.RemoteInstance{{{ID: "ins-pending-protected", State: "PENDING"}}},
	}
	command.Resource = resource
	if err := command.reconcilePendingRuns(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(resource.groupsDeleted) != 0 {
		t.Fatalf("对账时删除了待确认实例的安全组：%#v", resource.groupsDeleted)
	}
	state, err := loadMachineState(filePaths.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	if state == nil || state.SecurityGroup != record.SecurityGroup {
		t.Fatalf("对账后的状态 = %#v", state)
	}
}

func TestUpReconcilesPendingRunBeforeCreating(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	record := pendingRun{
		RunID:              "run-pending",
		ClientToken:        "tct-run-pending",
		Region:             "ap-guangzhou",
		Zone:               "ap-guangzhou-3",
		InstanceName:       "tct",
		SSHUser:            "ubuntu",
		SSHPort:            22,
		InstanceType:       "S5.MEDIUM4",
		ImageID:            "img-pending",
		Arch:               "x86_64",
		Hourly:             0.1,
		SecurityGroup:      "sg-pending",
		SecurityGroupOwned: true,
		Password:           "test-password",
	}
	if err := savePendingRun(filePaths.StateDir, record); err != nil {
		t.Fatal(err)
	}
	resource := &fakeResource{
		findResults: [][]cloud.RemoteInstance{{{ID: "ins-pending", State: "PENDING"}}},
	}
	command := commandContext{Paths: filePaths, Resource: resource}
	if err := command.reconcilePendingRuns(context.Background()); err != nil {
		t.Fatal(err)
	}
	state, err := loadMachineState(filePaths.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	if state == nil || state.InstanceID != "ins-pending" || state.SecurityGroup != "sg-pending" {
		t.Fatalf("对账后的状态 = %#v", state)
	}
	if fileExists(pendingRunPath(filePaths.StateDir, record.RunID)) {
		t.Fatal("已核对的待确认记录仍然存在")
	}
}

func TestReconcilePendingRunWaitsForInstance(t *testing.T) {
	synctest.Test(t, testDelayedInstance)
}

func testDelayedInstance(t *testing.T) {
	resource := &fakeResource{
		findResults: [][]cloud.RemoteInstance{
			nil,
			{{ID: "ins-delayed", State: "PENDING"}},
		},
	}
	command := commandContext{
		Paths:    mustResolveTestPaths(t),
		Resource: resource,
	}
	instanceID, found, err := command.reconcilePendingRun(
		context.Background(),
		pendingRun{RunID: "run-delayed", Region: "ap-guangzhou"},
		2500*time.Millisecond,
	)
	if err != nil {
		t.Fatal(err)
	}
	if !found || instanceID != "ins-delayed" {
		t.Fatalf("等待后的结果 = %q, %v", instanceID, found)
	}
	if resource.findCalls != 2 {
		t.Fatalf("查询次数 = %d，期望 2", resource.findCalls)
	}
}

func TestReconcilePendingRunIgnoresTerminatedInstance(t *testing.T) {
	resource := &fakeResource{
		findResults: [][]cloud.RemoteInstance{
			{{ID: "ins-terminated", State: "TERMINATED"}},
		},
	}
	command := commandContext{
		Paths:    mustResolveTestPaths(t),
		Resource: resource,
	}
	instanceID, found, err := command.reconcilePendingRun(
		context.Background(),
		pendingRun{RunID: "run-terminated", Region: "ap-guangzhou"},
		0,
	)
	if err != nil {
		t.Fatal(err)
	}
	if found || instanceID != "" {
		t.Fatalf("已终止实例被当成待确认实例：%q, %v", instanceID, found)
	}
}

func TestTerminateRejectsUnmanagedInstance(t *testing.T) {
	for _, test := range []struct {
		name      string
		saveLocal bool
	}{
		{name: "无本地状态"},
		{name: "本地状态一致但缺少托管标签", saveLocal: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			filePaths := mustResolveTestPaths(t)
			if test.saveLocal {
				if err := saveMachineState(filePaths.StateFile, &machineState{
					InstanceID: "ins-unmanaged",
					Region:     "ap-guangzhou",
				}); err != nil {
					t.Fatal(err)
				}
			}
			resource := &fakeResource{
				described: []*cloud.RemoteInstance{{
					ID:        "ins-unmanaged",
					State:     "RUNNING",
					Name:      "someone-elses-server",
					ManagedBy: "",
				}},
			}
			command := commandContext{
				Options: commandOptions{
					Region:     "ap-guangzhou",
					InstanceID: "ins-unmanaged",
					Confirm:    true,
				},
				Paths:    filePaths,
				Resource: resource,
			}
			_, err := command.terminate()
			if err == nil {
				t.Fatal("未托管实例被 terminate 接受")
			}
			appErr, ok := err.(*Error)
			if !ok || appErr.Code != "INSTANCE_NOT_MANAGED" {
				t.Fatalf("错误 = %#v", err)
			}
			if resource.terminateCalls != 0 {
				t.Fatalf("未托管实例被终止 %d 次", resource.terminateCalls)
			}
		})
	}
}

func TestTerminateCleansLocalStateForReclaimedInstance(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	state := &machineState{
		InstanceID:         "ins-reclaimed",
		Region:             "ap-guangzhou",
		SecurityGroup:      "sg-reclaimed",
		SecurityGroupOwned: true,
	}
	if err := saveMachineState(filePaths.StateFile, state); err != nil {
		t.Fatal(err)
	}
	resource := &fakeResource{describeErr: cloud.ErrInstanceNotFound}
	command := commandContext{
		Options: commandOptions{
			Region:     state.Region,
			InstanceID: state.InstanceID,
			Confirm:    true,
		},
		Paths:    filePaths,
		Resource: resource,
	}
	result, err := command.terminate()
	if err != nil {
		t.Fatal(err)
	}
	data := result.(map[string]any)
	if !boolValue(data["terminated"]) || !boolValue(data["already_gone"]) {
		t.Fatalf("terminate 结果 = %#v", data)
	}
	if len(resource.groupsDeleted) != 1 || resource.groupsDeleted[0] != state.SecurityGroup {
		t.Fatalf("删除的安全组 = %#v", resource.groupsDeleted)
	}
	if fileExists(filePaths.StateFile) {
		t.Fatal("实例已回收时 state.json 仍然存在")
	}
}

func TestTerminateReleasesOnlyMatchingLocalState(t *testing.T) {
	for _, test := range []struct {
		name   string
		region string
		retain bool
	}{
		{"matching region", "ap-guangzhou", false},
		{"different region", "ap-shanghai", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			checkTerminateLocalState(t, test.region, test.retain)
		})
	}
}

func checkTerminateLocalState(t *testing.T, region string, retain bool) {
	t.Helper()
	filePaths := mustResolveTestPaths(t)
	state := &machineState{
		InstanceID:         "ins-managed",
		Region:             "ap-guangzhou",
		SecurityGroup:      "sg-managed",
		SecurityGroupOwned: true,
	}
	if err := saveMachineState(filePaths.StateFile, state); err != nil {
		t.Fatal(err)
	}
	if err := saveProxyState(filePaths.ProxyStatus, proxyState{State: "stopped"}); err != nil {
		t.Fatal(err)
	}
	resource := &fakeResource{
		described: []*cloud.RemoteInstance{{
			ID:        state.InstanceID,
			State:     "RUNNING",
			Name:      "tct-managed",
			ManagedBy: "tct",
			Tags:      map[string]string{"ManagedBy": "tct"},
		}},
	}
	command := commandContext{
		Options: commandOptions{
			Region:     region,
			InstanceID: state.InstanceID,
			Confirm:    true,
		},
		Paths:    filePaths,
		Resource: resource,
	}
	result, err := command.terminate()
	if err != nil {
		t.Fatal(err)
	}
	data := result.(map[string]any)
	if !boolValue(data["terminated"]) {
		t.Fatalf("terminate 结果 = %#v", data)
	}
	if retain && len(resource.groupsDeleted) != 0 ||
		!retain && (len(resource.groupsDeleted) != 1 || resource.groupsDeleted[0] != state.SecurityGroup) {
		t.Fatalf("删除的安全组 = %#v", resource.groupsDeleted)
	}
	for _, path := range []string{filePaths.StateFile, filePaths.ProxyStatus} {
		if exists := fileExists(path); exists != retain {
			t.Fatalf("%s 存在 = %t，期望 %t", path, exists, retain)
		}
	}
}

func TestDownReconcilesPendingRunBeforeCleanup(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	record := pendingRun{
		RunID:              "run-down-pending",
		ClientToken:        "tct-run-down-pending",
		Region:             "ap-guangzhou",
		Zone:               "ap-guangzhou-3",
		InstanceName:       "tct",
		SSHUser:            "ubuntu",
		SSHPort:            22,
		InstanceType:       "S5.MEDIUM4",
		ImageID:            "img-down-pending",
		Arch:               "x86_64",
		SecurityGroup:      "sg-down-pending",
		SecurityGroupOwned: true,
		Password:           "test-password",
	}
	if err := savePendingRun(filePaths.StateDir, record); err != nil {
		t.Fatal(err)
	}
	resource := &fakeResource{
		findResults: [][]cloud.RemoteInstance{{{ID: "ins-down-pending", State: "RUNNING"}}},
		described:   []*cloud.RemoteInstance{{ID: "ins-down-pending", State: "RUNNING"}},
	}
	command := commandContext{Paths: filePaths, Resource: resource}
	_, err := command.down()
	if err != nil {
		t.Fatal(err)
	}
	if resource.terminateCalls != 1 {
		t.Fatalf("终止实例调用次数 = %d，期望 1", resource.terminateCalls)
	}
	if len(resource.groupsDeleted) != 1 || resource.groupsDeleted[0] != "sg-down-pending" {
		t.Fatalf("删除的安全组 = %#v", resource.groupsDeleted)
	}
}

func TestReusableKeepsInstanceForUnknownCloudState(t *testing.T) {
	resource := &fakeResource{
		described: []*cloud.RemoteInstance{{ID: "ins-repair", State: "REPAIRING"}},
	}
	current := &machineState{
		InstanceID:         "ins-repair",
		Region:             "ap-guangzhou",
		User:               "ubuntu",
		SSHPort:            22,
		SecurityGroup:      "sg-repair",
		SecurityGroupOwned: true,
	}
	command := commandContext{
		Options:  commandOptions{},
		Paths:    mustResolveTestPaths(t),
		Resource: resource,
	}
	instance, reclaimed, err := command.reusable(context.Background(), current)
	appErr, ok := err.(*Error)
	if !ok || appErr.Code != "INSTANCE_NOT_READY" {
		t.Fatalf("错误 = %#v", err)
	}
	if instance != nil || reclaimed {
		t.Fatalf("未知状态被当成可回收：instance=%#v reclaimed=%v", instance, reclaimed)
	}
	if len(resource.groupsDeleted) != 0 {
		t.Fatalf("未知状态删除了安全组：%#v", resource.groupsDeleted)
	}
}

func TestStatusUsesCloudAndProxyState(t *testing.T) {
	tests := []struct {
		name        string
		remote      *cloud.RemoteInstance
		describeErr error
		proxy       proxyState
		active      bool
		present     any
	}{
		{
			name:    "running proxy and instance",
			remote:  &cloud.RemoteInstance{ID: "ins-status", State: "RUNNING"},
			proxy:   proxyState{State: "stale"},
			active:  false,
			present: true,
		},
		{
			name:        "instance missing",
			describeErr: cloud.ErrInstanceNotFound,
			proxy:       proxyState{State: "running", PID: os.Getpid(), RunID: "run"},
			active:      false,
			present:     false,
		},
		{
			name:    "terminated instance",
			remote:  &cloud.RemoteInstance{ID: "ins-status", State: "TERMINATED"},
			proxy:   proxyState{State: "running", PID: os.Getpid(), RunID: "run"},
			active:  false,
			present: false,
		},
		{
			name:    "launch failed instance",
			remote:  &cloud.RemoteInstance{ID: "ins-status", State: "LAUNCH_FAILED"},
			proxy:   proxyState{State: "running", PID: os.Getpid(), RunID: "run"},
			active:  false,
			present: false,
		},
		{
			name:        "instance query unclear",
			describeErr: errors.New("无法连接到腾讯云"),
			proxy:       proxyState{State: "running", PID: os.Getpid(), RunID: "run"},
			active:      false,
			present:     nil,
		},
		{
			name:   "proxy belongs to another instance",
			remote: &cloud.RemoteInstance{ID: "ins-status", State: "RUNNING"},
			proxy: proxyState{
				State: "running", PID: os.Getpid(), RunID: "run", InstanceID: "ins-other",
			},
			active:  false,
			present: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			filePaths := mustResolveTestPaths(t)
			if err := saveMachineState(filePaths.StateFile, &machineState{
				InstanceID: "ins-status", Region: "ap-guangzhou",
			}); err != nil {
				t.Fatal(err)
			}
			if err := saveProxyState(filePaths.ProxyStatus, test.proxy); err != nil {
				t.Fatal(err)
			}
			resource := &fakeResource{}
			if test.remote != nil {
				resource.described = []*cloud.RemoteInstance{test.remote}
			}
			if test.describeErr != nil {
				resource.describeErr = test.describeErr
			}
			command := commandContext{Paths: filePaths, Resource: resource}
			result, err := command.status()
			if err != nil {
				t.Fatal(err)
			}
			data := result.(map[string]any)
			if boolValue(data["active"]) != test.active {
				t.Fatalf("active = %#v，期望 %v", data["active"], test.active)
			}
			cloudData := data["cloud"].(map[string]any)
			if cloudData["present"] != test.present {
				t.Fatalf("cloud present = %#v，期望 %#v", cloudData["present"], test.present)
			}
		})
	}
}

func mustResolveTestPaths(t *testing.T) paths {
	t.Helper()
	filePaths, err := resolvePaths(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return filePaths
}

func decodePayload(t *testing.T, content []byte) payload {
	t.Helper()
	var result payload
	if err := json.Unmarshal(content, &result); err != nil {
		t.Fatalf("JSON 输出无效：%v；内容 = %s", err, content)
	}
	return result
}

func decodeTrailingJSON(t *testing.T, content []byte) payload {
	t.Helper()
	for start := 0; start < len(content); start++ {
		if content[start] != '{' {
			continue
		}
		var result payload
		if json.Unmarshal(content[start:], &result) == nil {
			return result
		}
	}
	t.Fatalf("没有找到完整 JSON 对象：%q", content)
	return payload{}
}

func findCheck(t *testing.T, result map[string]any, name string) map[string]any {
	t.Helper()
	switch checks := result["checks"].(type) {
	case []map[string]any:
		for _, check := range checks {
			if check["name"] == name {
				return check
			}
		}
	case []any:
		for _, item := range checks {
			if check, ok := item.(map[string]any); ok && check["name"] == name {
				return check
			}
		}
	default:
		t.Fatalf("checks = %#v", result["checks"])
	}
	t.Fatalf("没有找到检查项 %s", name)
	return nil
}

func freeTestPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", net.JoinHostPort(defaultListenHost, "0"))
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

func waitForFileSize(t *testing.T, path string, size int64) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if info, err := os.Stat(path); err == nil && info.Size() == size {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待文件 %s 达到 %d 字节超时", path, size)
}

func waitForWriterText(t *testing.T, writer *followTestWriter, expected string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if writer.String() == expected {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待跟随输出 %q 超时，当前输出 %q", expected, writer.String())
}
