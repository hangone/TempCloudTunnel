package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/hangone/TempCloudTunnel/internal/cloud"
)

// isolationEnv 清空真实凭据相关环境变量，避免测试读到本机配置。
func isolationEnv(t *testing.T) {
	t.Helper()
	t.Setenv("TENCENTCLOUD_SECRET_ID", "")
	t.Setenv("TENCENTCLOUD_SECRET_KEY", "")
	t.Setenv("TCT_CRED", "")
	t.Setenv("TCT_ALLOW_PROJECT_CREDENTIALS", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
}

func writeCredential(t *testing.T, directory, name, content string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatalf("写入凭据文件失败：%v", err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatalf("设置凭据文件权限失败：%v", err)
	}
	return path
}

func runDoctorJSON(t *testing.T, arguments ...string) (map[string]any, int) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	exitCode := Run(append([]string{"doctor", "--offline"}, arguments...), &stdout, &stderr)
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q", stderr.String())
	}
	payload := decodePayload(t, stdout.Bytes())
	if !payload.OK {
		t.Fatalf("doctor 返回失败：%s", stdout.String())
	}
	return payload.Data.(map[string]any), exitCode
}

func findDoctorCheck(t *testing.T, data map[string]any, name string) map[string]any {
	t.Helper()
	switch checks := data["checks"].(type) {
	case []map[string]any:
		for _, check := range checks {
			if check["name"] == name {
				return check
			}
		}
	case []any:
		for _, value := range checks {
			if check, isMap := value.(map[string]any); isMap && check["name"] == name {
				return check
			}
		}
	default:
		t.Fatalf("checks 类型 = %T", data["checks"])
	}
	t.Fatalf("没有找到检查项 %s", name)
	return nil
}

func TestDoctorCredentialCheckFailsForInvalidFiles(t *testing.T) {
	isolationEnv(t)
	freePort := freeTestPort(t)

	tests := []struct {
		name  string
		setup func(t *testing.T, directory string) string
	}{
		{
			name: "非法 JSON",
			setup: func(t *testing.T, directory string) string {
				return writeCredential(t, directory, "invalid.json", "{bad", 0o600)
			},
		},
		{
			name: "缺少 SecretKey",
			setup: func(t *testing.T, directory string) string {
				return writeCredential(t, directory, "missing.json", `{"SecretId":"AKIDx"}`, 0o600)
			},
		},
		{
			name: "空文件",
			setup: func(t *testing.T, directory string) string {
				return writeCredential(t, directory, "empty.json", "", 0o600)
			},
		},
		{
			name: "目录",
			setup: func(t *testing.T, directory string) string {
				path := filepath.Join(directory, "creds-dir")
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatalf("创建目录失败：%v", err)
				}
				return path
			},
		},
		{
			name: "0600 符号链接",
			setup: func(t *testing.T, directory string) string {
				target := writeCredential(t, directory, "target.json", `{"SecretId":"AKIDx","SecretKey":"key"}`, 0o600)
				link := filepath.Join(directory, "link.json")
				if err := os.Symlink(target, link); err != nil {
					t.Skipf("当前平台不支持符号链接：%v", err)
				}
				return link
			},
		},
		{
			name: "FIFO",
			setup: func(t *testing.T, directory string) string {
				if runtime.GOOS == "windows" {
					t.Skip("Windows 不支持命名管道")
				}
				path := filepath.Join(directory, "creds.fifo")
				if err := syscall.Mkfifo(path, 0o600); err != nil {
					t.Skipf("无法创建 FIFO：%v", err)
				}
				return path
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			credentialsPath := test.setup(t, t.TempDir())
			stateDir := filepath.Join(t.TempDir(), "state")
			data, exitCode := runDoctorJSON(t,
				"--state-dir", stateDir,
				"--credentials", credentialsPath,
				"--listen-port", strconv.Itoa(freePort),
			)
			if exitCode != 0 {
				t.Fatalf("退出码 = %d", exitCode)
			}
			check := findDoctorCheck(t, data, "credentials")
			if ok, _ := check["ok"].(bool); ok {
				t.Fatalf("非法凭据被判为通过：%#v", check)
			}
			if errText, _ := check["error"].(string); errText == "" {
				t.Fatalf("检查项缺少 error：%#v", check)
			}
			if ready, _ := data["ready"].(bool); ready {
				t.Fatalf("凭据失败时 ready = true：%#v", data["checks"])
			}
		})
	}
}

func TestDoctorStateDirWriteProbeReportsReadOnly(t *testing.T) {
	isolationEnv(t)
	if os.Geteuid() == 0 {
		t.Skip("root 不受目录权限限制")
	}
	credentialsPath := writeCredential(t, t.TempDir(), "credentials.json",
		`{"SecretId":"AKIDx","SecretKey":"key"}`, 0o600)

	stateDir := filepath.Join(t.TempDir(), "state")
	if err := ensureStateDir(stateDir); err != nil {
		t.Fatalf("创建状态目录失败：%v", err)
	}
	if err := os.Chmod(stateDir, 0o500); err != nil {
		t.Fatalf("降权失败：%v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(stateDir, 0o700) })

	data, _ := runDoctorJSON(t,
		"--state-dir", stateDir,
		"--credentials", credentialsPath,
		"--listen-port", strconv.Itoa(freeTestPort(t)),
	)
	check := findDoctorCheck(t, data, "state_dir")
	if ok, _ := check["ok"].(bool); ok {
		t.Fatalf("只读状态目录被判为可写：%#v", check)
	}
	if errText, _ := check["error"].(string); errText == "" {
		t.Fatalf("只读目录缺少 error：%#v", check)
	}
	if ready, _ := data["ready"].(bool); ready {
		t.Fatalf("只读目录时 ready = true")
	}

	var textOut bytes.Buffer
	if exitCode := Run([]string{
		"doctor", "--text", "--offline",
		"--state-dir", stateDir,
		"--credentials", credentialsPath,
		"--listen-port", strconv.Itoa(freeTestPort(t)),
	}, &textOut, &bytes.Buffer{}); exitCode != 0 {
		t.Fatalf("文本模式退出码 = %d", exitCode)
	}
	if !strings.Contains(textOut.String(), "无法写入") {
		t.Fatalf("文本输出缺少写入错误：%s", textOut.String())
	}
	if !strings.Contains(textOut.String(), "状态目录") {
		t.Fatalf("文本输出缺少状态目录行：%s", textOut.String())
	}
}

func TestDoctorCloudClientFailureIsReported(t *testing.T) {
	isolationEnv(t)
	stateDir := filepath.Join(t.TempDir(), "state")
	if err := ensureStateDir(stateDir); err != nil {
		t.Fatalf("创建状态目录失败：%v", err)
	}
	filePaths, err := resolvePaths(stateDir)
	if err != nil {
		t.Fatalf("解析路径失败：%v", err)
	}
	options := defaultOptions()
	options.CredentialsPath = filepath.Join(t.TempDir(), "missing.json")
	options.ListenPort = freeTestPort(t)
	options.DoctorOffline = true

	command := commandContext{
		Command: "doctor", Options: options, Paths: filePaths,
		CredentialError: "无法创建腾讯云客户端：腾讯云 SecretId 和 SecretKey 必须同时提供",
	}
	data, executeErr := command.execute()
	if executeErr != nil {
		t.Fatalf("doctor 执行失败：%v", executeErr)
	}
	result := data.(map[string]any)
	if message, _ := result["credentials_error"].(string); message == "" {
		t.Fatalf("缺少 credentials_error：%#v", result)
	}
	check := findDoctorCheck(t, result, "cloud_client")
	if ok, _ := check["ok"].(bool); ok {
		t.Fatalf("cloud_client 检查未失败：%#v", check)
	}
	if errText, _ := check["error"].(string); errText == "" {
		t.Fatalf("cloud_client 缺少 error：%#v", check)
	}
	if ready, _ := result["ready"].(bool); ready {
		t.Fatalf("cloud_client 失败时 ready = true")
	}
}

func TestStatusSurvivesCorruptedProxyState(t *testing.T) {
	isolationEnv(t)
	stateDir := filepath.Join(t.TempDir(), "state")
	if err := ensureStateDir(stateDir); err != nil {
		t.Fatalf("创建状态目录失败：%v", err)
	}
	filePaths, err := resolvePaths(stateDir)
	if err != nil {
		t.Fatalf("解析路径失败：%v", err)
	}
	state := &machineState{
		InstanceID: "ins-status",
		Region:     "ap-guangzhou",
		TTL:        "2h",
		ExpiresAt:  "2030-01-01T00:00:00Z",
	}
	if err := saveMachineState(filePaths.StateFile, state); err != nil {
		t.Fatalf("写入状态失败：%v", err)
	}
	if err := os.WriteFile(filePaths.ProxyStatus, []byte("{"), 0o600); err != nil {
		t.Fatalf("写入代理状态失败：%v", err)
	}

	command := &commandContext{
		Options:  defaultOptions(),
		Paths:    filePaths,
		Resource: &stubDescribeResource{remote: &cloud.RemoteInstance{ID: "ins-status", State: "RUNNING"}},
	}
	data, err := command.status()
	if err != nil {
		t.Fatalf("status 返回错误：%v", err)
	}
	result := data.(map[string]any)
	if proxyError, _ := result["proxy_error"].(string); proxyError == "" {
		t.Fatalf("缺少 proxy_error：%#v", result)
	}
	proxy := result["proxy"].(proxyView)
	if proxy.State != "unknown" || proxy.LastError == "" {
		t.Fatalf("代理视图 = %#v", proxy)
	}
	if result["expires_at"] != "2030-01-01T00:00:00Z" {
		t.Fatalf("到期时间丢失：%#v", result["expires_at"])
	}
	cloudData := result["cloud"].(map[string]any)
	if cloudData["state"] != "RUNNING" {
		t.Fatalf("云状态 = %#v", cloudData)
	}
	if instance, ok := result["instance"].(instanceView); !ok || instance.ID != "ins-status" {
		t.Fatalf("实例主体丢失：%#v", result["instance"])
	}
	if _, ok := result["watchdog"]; !ok {
		t.Fatal("watchdog 字段丢失")
	}

	var textOut bytes.Buffer
	if err := renderStatus(&textOut, result, true); err != nil {
		t.Fatalf("渲染文本失败：%v", err)
	}
	if !strings.Contains(textOut.String(), "代理错误") {
		t.Fatalf("文本输出缺少代理错误：%s", textOut.String())
	}
}

func TestStatusWithoutCredentialsReturnsLocalSnapshot(t *testing.T) {
	isolationEnv(t)
	stateDir := filepath.Join(t.TempDir(), "state")
	if err := ensureStateDir(stateDir); err != nil {
		t.Fatalf("创建状态目录失败：%v", err)
	}
	filePaths, err := resolvePaths(stateDir)
	if err != nil {
		t.Fatalf("解析路径失败：%v", err)
	}
	state := &machineState{
		InstanceID: "ins-local-only",
		Region:     "ap-guangzhou",
		TTL:        "2h",
		ExpiresAt:  "2030-01-01T00:00:00Z",
	}
	if err := saveMachineState(filePaths.StateFile, state); err != nil {
		t.Fatalf("写入状态失败：%v", err)
	}
	options := defaultOptions()
	options.CredentialsPath = filepath.Join(t.TempDir(), "missing.json")
	command := &commandContext{
		Command:         "status",
		Options:         options,
		Paths:           filePaths,
		CredentialError: "未找到腾讯云凭据。",
	}
	data, statusErr := command.status()
	if statusErr != nil {
		t.Fatalf("status 返回错误：%v", statusErr)
	}
	result := data.(map[string]any)
	if result["credentials_error"] != "未找到腾讯云凭据。" {
		t.Fatalf("缺少 credentials_error：%#v", result)
	}
	if result["expires_at"] != "2030-01-01T00:00:00Z" || result["ttl"] != "2h" {
		t.Fatalf("本地 TTL 丢失：%#v", result)
	}
	cloudData := result["cloud"].(map[string]any)
	if cloudData["state"] != "UNKNOWN" || cloudData["present"] != nil {
		t.Fatalf("云端状态 = %#v", cloudData)
	}
	instance := result["instance"].(instanceView)
	if instance.ID != "ins-local-only" {
		t.Fatalf("实例主体丢失：%#v", instance)
	}

	var textOut bytes.Buffer
	if err := renderStatus(&textOut, result, true); err != nil {
		t.Fatalf("渲染文本失败：%v", err)
	}
	if !strings.Contains(textOut.String(), "凭据错误") {
		t.Fatalf("文本输出缺少凭据错误：%s", textOut.String())
	}
}

// stubDescribeResource 只实现 DescribeInstance，其余方法留空。
type stubDescribeResource struct {
	remote *cloud.RemoteInstance
	err    error
}

func (resource *stubDescribeResource) DescribeInstance(context.Context, string, string) (*cloud.RemoteInstance, error) {
	return resource.remote, resource.err
}

func (resource *stubDescribeResource) ListInstances(context.Context, string) ([]cloud.RemoteInstance, error) {
	return nil, nil
}

func (resource *stubDescribeResource) FindInstancesByRunID(context.Context, string, string) ([]cloud.RemoteInstance, error) {
	return nil, nil
}

func (resource *stubDescribeResource) CreateInstance(context.Context, string, cloud.CreateRequest) (string, error) {
	return "", errors.New("未实现")
}

func (resource *stubDescribeResource) WaitForInstanceIP(context.Context, string, string, func(string)) (cloud.RemoteInstance, error) {
	return cloud.RemoteInstance{}, errors.New("未实现")
}

func (resource *stubDescribeResource) TerminateInstance(context.Context, string, string) error {
	return errors.New("未实现")
}

func (resource *stubDescribeResource) WaitForTerminated(context.Context, string, string) error {
	return errors.New("未实现")
}

func (resource *stubDescribeResource) CreateSecurityGroup(context.Context, string, string, string, int, string) (string, error) {
	return "", errors.New("未实现")
}

func (resource *stubDescribeResource) DeleteSecurityGroup(context.Context, string, string) error {
	return errors.New("未实现")
}

func TestDownUnconfirmedKeepsStateAndSecurityGroup(t *testing.T) {
	isolationEnv(t)
	tests := []struct {
		name        string
		describe    *cloud.RemoteInstance
		describeErr error
		cloudState  string
	}{
		{name: "空结果", describe: nil, cloudState: "UNKNOWN"},
		{name: "显式未确认错误", describeErr: cloud.ErrInstanceUnconfirmed, cloudState: "UNKNOWN"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stateDir := filepath.Join(t.TempDir(), "state")
			if err := ensureStateDir(stateDir); err != nil {
				t.Fatalf("创建状态目录失败：%v", err)
			}
			filePaths, err := resolvePaths(stateDir)
			if err != nil {
				t.Fatalf("解析路径失败：%v", err)
			}
			state := &machineState{
				InstanceID:         "ins-unconfirmed",
				Region:             "ap-guangzhou",
				SecurityGroup:      "sg-unconfirmed",
				SecurityGroupOwned: true,
			}
			if err := saveMachineState(filePaths.StateFile, state); err != nil {
				t.Fatalf("写入状态失败：%v", err)
			}
			resource := &stubDescribeResource{remote: test.describe, err: test.describeErr}
			options := defaultOptions()
			options.Region = "ap-guangzhou"
			options.InstanceID = "ins-unconfirmed"
			options.Confirm = true
			command := &commandContext{
				Options:  options,
				Paths:    filePaths,
				Resource: resource,
			}
			data, downErr := command.down()
			if downErr == nil {
				t.Fatal("未确认状态时 down 返回成功")
			}
			var appErr *Error
			if !errors.As(downErr, &appErr) || appErr.Code != "INSTANCE_QUERY_UNCONFIRMED" {
				t.Fatalf("错误码 = %#v", downErr)
			}
			result := data.(map[string]any)
			instance := result["instance"].(map[string]any)
			if instance["status"] != "UNCONFIRMED" {
				t.Fatalf("status = %#v", instance["status"])
			}
			if instance["cloud_state"] != test.cloudState {
				t.Fatalf("cloud_state = %#v", instance["cloud_state"])
			}
			if terminated, _ := instance["terminated"].(bool); terminated {
				t.Fatalf("terminated = true")
			}
			if retained, _ := instance["state_retained"].(bool); !retained {
				t.Fatalf("state_retained = false")
			}
			if !fileExists(filePaths.StateFile) {
				t.Fatal("未确认时 state.json 被删除")
			}
			if !fileExists(filePaths.StateFile) || !fileExists(filepath.Join(stateDir, "security-group-ap-guangzhou.json")) {
				t.Fatal("未确认时恢复记录被删除")
			}
		})
	}
}

func TestTerminateUnconfirmedKeepsLocalState(t *testing.T) {
	isolationEnv(t)
	stateDir := filepath.Join(t.TempDir(), "state")
	if err := ensureStateDir(stateDir); err != nil {
		t.Fatalf("创建状态目录失败：%v", err)
	}
	filePaths, err := resolvePaths(stateDir)
	if err != nil {
		t.Fatalf("解析路径失败：%v", err)
	}
	state := &machineState{
		InstanceID:         "ins-terminate-unconfirmed",
		Region:             "ap-guangzhou",
		SecurityGroup:      "sg-terminate-unconfirmed",
		SecurityGroupOwned: true,
	}
	if err := saveMachineState(filePaths.StateFile, state); err != nil {
		t.Fatalf("写入状态失败：%v", err)
	}
	options := defaultOptions()
	options.Region = state.Region
	options.InstanceID = state.InstanceID
	options.Confirm = true
	command := &commandContext{
		Options:  options,
		Paths:    filePaths,
		Resource: &stubDescribeResource{err: cloud.ErrInstanceUnconfirmed},
	}
	result, terminateErr := command.terminate()
	var appErr *Error
	if !errors.As(terminateErr, &appErr) || appErr.Code != "INSTANCE_QUERY_UNCONFIRMED" {
		t.Fatalf("错误码 = %#v", terminateErr)
	}
	data := result.(map[string]any)
	if data["cloud_state"] != "UNKNOWN" || data["terminated"] != false {
		t.Fatalf("terminate 结果 = %#v", data)
	}
	if retained, _ := data["state_retained"].(bool); !retained {
		t.Fatalf("state_retained = false")
	}
	if !fileExists(filePaths.StateFile) {
		t.Fatal("未确认时 state.json 被删除")
	}
}

func TestHelpAcceptsOutputFlags(t *testing.T) {
	for _, test := range []struct {
		arguments []string
		expected  string
	}{
		{arguments: []string{"help", "--json"}, expected: "TempCloudTunnel"},
		{arguments: []string{"help", "--text"}, expected: "TempCloudTunnel"},
		{arguments: []string{"help", "up", "--json"}, expected: "tct up"},
		{arguments: []string{"help", "up", "--text"}, expected: "tct up"},
		{arguments: []string{"--json", "help", "up"}, expected: "tct up"},
		{arguments: []string{"--text", "help", "up"}, expected: "tct up"},
	} {
		var stdout, stderr bytes.Buffer
		if exitCode := Run(test.arguments, &stdout, &stderr); exitCode != 0 {
			t.Fatalf("%v 退出码 = %d，stderr = %s", test.arguments, exitCode, stderr.String())
		}
		if !strings.Contains(stdout.String(), test.expected) {
			t.Fatalf("%v 输出 = %s", test.arguments, stdout.String())
		}
	}
}

func TestDoctorProxyStatusStates(t *testing.T) {
	isolationEnv(t)
	stateDir := t.TempDir()
	t.Setenv("TCT_STATE_DIR", stateDir)
	if err := ensureStateDir(stateDir); err != nil {
		t.Fatal(err)
	}
	filePaths, err := resolvePaths(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		state       string
		lastError   string
		ok          bool
		wantWarning bool
	}{
		{state: "failed", lastError: "SSH 连接超时", ok: false},
		{state: "stale", ok: false},
		{state: "unknown", ok: false},
		{state: "stopped", ok: true, wantWarning: true},
	}
	for _, test := range tests {
		t.Run(test.state, func(t *testing.T) {
			if err := saveProxyState(filePaths.ProxyStatus, proxyState{State: test.state, LastError: test.lastError}); err != nil {
				t.Fatal(err)
			}
			data, code := runDoctorJSON(t)
			if code != 0 {
				t.Fatalf("doctor 退出码 = %d", code)
			}
			check := findDoctorCheck(t, data, "proxy_status")
			if got := boolValue(check["ok"]); got != test.ok {
				t.Fatalf("proxy_status.ok = %v，检查项 %#v", got, check)
			}
			if test.wantWarning && check["warning"] == nil {
				t.Fatalf("缺少 warning：%#v", check)
			}
			if !test.ok {
				if check["error"] == nil {
					t.Fatalf("缺少 error：%#v", check)
				}
				if test.lastError != "" && check["error"] != test.lastError {
					t.Fatalf("error = %v，期望 %s", check["error"], test.lastError)
				}
			}
		})
	}
}
