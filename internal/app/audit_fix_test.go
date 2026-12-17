package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hangone/TempCloudTunnel/internal/config"
)

func TestResolveSourceIPSkipsFailedServices(t *testing.T) {
	oldServices := sourceIPServices
	oldClient := sourceIPHTTPClient
	t.Cleanup(func() {
		sourceIPServices = oldServices
		sourceIPHTTPClient = oldClient
	})

	unavailable := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		http.Error(writer, "198.51.100.7", http.StatusServiceUnavailable)
	}))
	defer unavailable.Close()
	working := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(writer, " 203.0.113.9\n")
	}))
	defer working.Close()

	sourceIPServices = []string{unavailable.URL, working.URL}
	sourceIPHTTPClient = &http.Client{Timeout: 2 * time.Second}
	resolved, err := resolveSourceIP(context.Background(), "auto")
	if err != nil {
		t.Fatalf("解析公网 IP 失败：%v", err)
	}
	if resolved != "203.0.113.9/32" {
		t.Fatalf("解析结果 = %q，期望 203.0.113.9/32", resolved)
	}

	sourceIPServices = []string{unavailable.URL}
	if _, err := resolveSourceIP(context.Background(), "auto"); err == nil {
		t.Fatal("所有服务返回 503 时解析成功")
	} else {
		requireAppCode(t, err, "SOURCE_IP_UNRESOLVED")
	}
}

func TestResolveSourceIPExplicitValues(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   string
		code   string
	}{
		{name: "默认", source: "", want: defaultSSHSource},
		{name: "IPv4", source: " 192.0.2.10 ", want: "192.0.2.10/32"},
		{name: "CIDR", source: "192.0.2.10/24", want: "192.0.2.0/24"},
		{name: "IPv6", source: "2001:db8::1", code: "SOURCE_IP_NOT_IPV4"},
		{name: "IPv6 CIDR", source: "2001:db8::/64", code: "SOURCE_IP_NOT_IPV4"},
		{name: "非法地址", source: "not-an-ip", code: "SOURCE_IP_INVALID"},
		{name: "非法网段", source: "192.0.2.0/33", code: "SOURCE_IP_INVALID"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got, err := resolveSourceIP(context.Background(), test.source)
			if test.code != "" {
				if err == nil {
					t.Fatalf("resolveSourceIP(%q) = %q，期望错误 %s", test.source, got, test.code)
				}
				requireAppCode(t, err, test.code)
				return
			}
			if err != nil {
				t.Fatalf("resolveSourceIP(%q) 返回错误：%v", test.source, err)
			}
			if got != test.want {
				t.Fatalf("resolveSourceIP(%q) = %q，期望 %q", test.source, got, test.want)
			}
		})
	}
}

func TestCombineErrorsMergesSecondaryAppError(t *testing.T) {
	firstDetails := map[string]any{"instance_id": "ins-first"}
	first := failDetails("SECURITY_GROUP_DELETE_FAILED", "安全组删除失败。", firstDetails)
	second := failDetails("RUNTIME_STATE_INVALID", "代理状态损坏。", map[string]any{"path": "proxy-status.json"})
	second.Hint = "修复代理状态文件。"
	combined := combineErrors(first, second)

	var appErr *Error
	if !errors.As(combined, &appErr) {
		t.Fatalf("组合错误类型 = %T，期望 *Error", combined)
	}
	if appErr.Code != "SECURITY_GROUP_DELETE_FAILED" {
		t.Fatalf("主错误码 = %q，期望保留第一个错误码", appErr.Code)
	}
	if !errors.Is(combined, first) || !errors.Is(combined, second) {
		t.Fatalf("组合错误丢失原始错误：%v", combined)
	}
	details, ok := appErr.Details.(map[string]any)
	if !ok || details["instance_id"] != "ins-first" {
		t.Fatalf("主错误详情丢失：%#v", appErr.Details)
	}
	secondary, ok := details["secondary_errors"].([]any)
	if !ok || len(secondary) != 1 {
		t.Fatalf("次要错误详情 = %#v", details["secondary_errors"])
	}
	entry, _ := secondary[0].(map[string]any)
	if entry["code"] != "RUNTIME_STATE_INVALID" || entry["message"] != "代理状态损坏。" || entry["hint"] != "修复代理状态文件。" {
		t.Fatalf("次要错误条目 = %#v", entry)
	}
	nestedDetails, _ := entry["details"].(map[string]any)
	if nestedDetails["path"] != "proxy-status.json" {
		t.Fatalf("次要错误详情 = %#v", entry["details"])
	}
	if _, mutated := firstDetails["secondary_errors"]; mutated {
		t.Fatalf("合并次要错误修改了原始详情：%#v", firstDetails)
	}

	third := fail("STATE_REMOVE_FAILED", "状态文件删除失败。")
	merged := combineErrors(combined, third)
	if !errors.As(merged, &appErr) {
		t.Fatalf("三层组合错误类型 = %T", merged)
	}
	mergedDetails, _ := appErr.Details.(map[string]any)
	allSecondary, _ := mergedDetails["secondary_errors"].([]any)
	if len(allSecondary) != 2 {
		t.Fatalf("三层组合次要错误数量 = %d，期望 2", len(allSecondary))
	}
}

func TestTUIWantsJSONMatrix(t *testing.T) {
	cases := []struct {
		name    string
		options commandOptions
		want    bool
	}{
		{name: "显式 JSON", options: commandOptions{JSON: true}, want: true},
		{name: "输出参数 JSON", options: commandOptions{Output: "json"}, want: true},
		{name: "配置文件 JSON", options: commandOptions{OutputMode: "json"}, want: false},
		{name: "文本覆盖 JSON", options: commandOptions{Text: true, Output: "json"}, want: false},
		{name: "输出参数文本", options: commandOptions{Output: "text"}, want: false},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := tuiWantsJSON(test.options); got != test.want {
				t.Fatalf("tuiWantsJSON(%#v) = %v，期望 %v", test.options, got, test.want)
			}
		})
	}

	root := t.TempDir()
	configPath := filepath.Join(root, "config.json")
	if err := os.WriteFile(configPath, []byte(`{"version":1,"output":"json"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TCT_CONFIG", configPath)
	options, shown, err := parseCommand("tui", []string{"--config", configPath}, io.Discard)
	if err != nil || shown {
		t.Fatalf("解析 tui 配置失败：shown=%v err=%v", shown, err)
	}
	if tuiWantsJSON(options) {
		t.Fatalf("配置文件 output=json 让终端面板变成 JSON 快照：%#v", options)
	}
	options, _, err = parseCommand("tui", []string{"--config", configPath, "--output", "json"}, io.Discard)
	if err != nil || !tuiWantsJSON(options) {
		t.Fatalf("显式 --output json 未选择 JSON：options=%#v err=%v", options, err)
	}
	options, _, err = parseCommand("tui", []string{"--config", configPath, "--text", "--output", "json"}, io.Discard)
	if err != nil || tuiWantsJSON(options) {
		t.Fatalf("--text 没有覆盖 --output json：options=%#v err=%v", options, err)
	}
}

func TestLoadMachineStateValidatesExpiresAt(t *testing.T) {
	root := t.TempDir()
	validPath := filepath.Join(root, "valid.json")
	if err := saveMachineState(validPath, &machineState{
		InstanceID: "ins-valid",
		Region:     "ap-guangzhou",
		ExpiresAt:  "2030-01-01T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadMachineState(validPath)
	if err != nil || loaded == nil || loaded.ExpiresAt != "2030-01-01T00:00:00Z" {
		t.Fatalf("合法到期时间读取失败：state=%#v err=%v", loaded, err)
	}

	emptyPath := filepath.Join(root, "empty.json")
	writeStateFixture(t, emptyPath, `{"version":1,"instance_id":"ins-empty","region":"ap-guangzhou"}`, 0o600)
	if _, err := loadMachineState(emptyPath); err != nil {
		t.Fatalf("空到期时间应当允许：%v", err)
	}

	invalidPath := filepath.Join(root, "invalid.json")
	writeStateFixture(t, invalidPath, `{"version":1,"instance_id":"ins-invalid","expires_at":"tomorrow"}`, 0o600)
	_, err = loadMachineState(invalidPath)
	requireAppCode(t, err, "STATE_INVALID")
}

func TestDecodeMCPArgsRejectsNonObjectAndNull(t *testing.T) {
	for _, raw := range []string{`null`, `[]`, `123`, `"text"`, `true`} {
		_, err := decodeMCPArgs(json.RawMessage(raw), map[string]any{})
		if err == nil {
			t.Fatalf("参数 %s 未被拒绝", raw)
		}
		requireAppCode(t, err, "ARGUMENT_INVALID")
	}
	args, err := decodeMCPArgs(nil, map[string]any{})
	if err != nil || args != (mcpToolArgs{}) {
		t.Fatalf("空参数解析结果 = %#v，错误 = %v", args, err)
	}
}

func TestMCPToolsRejectNullAndInvalidArguments(t *testing.T) {
	statusTool := findMCPTool(t, mcpTools(defaultOptions()), "status")
	result, err := statusTool.Handler(context.Background(), json.RawMessage(`null`))
	if err != nil {
		t.Fatalf("status 处理 null 返回协议错误：%v", err)
	}
	if !result.IsError || len(result.Content) != 1 || !strings.Contains(result.Content[0].Text, "ARGUMENT_INVALID") {
		t.Fatalf("status 处理 null 结果 = %#v", result)
	}

	cases := []struct {
		name string
		tool string
		args mcpToolArgs
		code string
	}{
		{"带宽过小", "up", mcpToolArgs{Bandwidth: intPtr(0)}, "BANDWIDTH_INVALID"},
		{"带宽过大", "up", mcpToolArgs{Bandwidth: intPtr(201)}, "BANDWIDTH_INVALID"},
		{"监听端口", "up", mcpToolArgs{ListenPort: intPtr(0)}, "LISTEN_PORT_INVALID"},
		{"监听地址", "up", mcpToolArgs{ListenHost: "0.0.0.0"}, "LISTEN_HOST_INVALID"},
		{"负价格上限", "up", mcpToolArgs{MaxHourly: floatPtr(-1)}, "MAX_HOURLY_INVALID"},
		{"无效 TTL", "up", mcpToolArgs{TTL: "nope"}, "TTL_INVALID"},
		{"零等待时间", "up", mcpToolArgs{WaitTimeout: "0s"}, "DURATION_INVALID"},
		{"镜像缺少地域", "plan", mcpToolArgs{ImageID: "img-custom"}, "IMAGE_ID_REQUIRES_REGION"},
		{"负命令超时", "exec", mcpToolArgs{Command: "date", Timeout: "-1s"}, "DURATION_INVALID"},
		{"负检查超时", "check", mcpToolArgs{Timeout: "-1s"}, "DURATION_INVALID"},
		{"零日志行数", "logs", mcpToolArgs{Lines: intPtr(0)}, "LOG_LINES_INVALID"},
		{"超量日志行数", "logs", mcpToolArgs{Lines: intPtr(10001)}, "LOG_LINES_INVALID"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			options := defaultOptions()
			err := test.args.apply(test.tool, &options)
			if err == nil {
				t.Fatal("参数校验返回 nil")
			}
			requireAppCode(t, err, test.code)
		})
	}

	options := defaultOptions()
	if err := (mcpToolArgs{Command: "date", Timeout: "0s"}).apply("exec", &options); err != nil {
		t.Fatalf("exec timeout=0s 应当成功：%v", err)
	}
	if options.ExecTimeout != 0 {
		t.Fatalf("exec timeout = %s，期望 0", options.ExecTimeout)
	}
	options = defaultOptions()
	if err := (mcpToolArgs{URL: "  https://example.com/ip  "}).apply("check", &options); err != nil {
		t.Fatalf("check 参数应用失败：%v", err)
	}
	if options.CheckURL != "https://example.com/ip" {
		t.Fatalf("check URL = %q", options.CheckURL)
	}
}

func TestMCPDownRequiresConfirmation(t *testing.T) {
	_, err := callMCPTool(context.Background(), defaultOptions(), "down", mcpToolArgs{})
	if err == nil {
		t.Fatal("未确认 down 返回 nil")
	}
	requireAppCode(t, err, "CONFIRMATION_REQUIRED")
}

func TestMCPResultIncludesStructuredContent(t *testing.T) {
	data := map[string]any{"active": true, "socks_url": testSOCKSURL}
	result, err := mcpResult(data, nil)
	if err != nil {
		t.Fatalf("mcpResult 返回错误：%v", err)
	}
	if result.IsError {
		t.Fatal("成功结果标记了 isError")
	}
	structured, ok := result.StructuredContent.(map[string]any)
	if !ok || structured["active"] != true || structured["socks_url"] != testSOCKSURL {
		t.Fatalf("StructuredContent = %#v", result.StructuredContent)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(result.Content[0].Text), &decoded); err != nil {
		t.Fatalf("Content 文本不是 JSON：%v", err)
	}
	if decoded["socks_url"] != testSOCKSURL {
		t.Fatalf("Content 文本 = %s", result.Content[0].Text)
	}
}

func TestMCPStateResourceRemovesPassword(t *testing.T) {
	root := t.TempDir()
	filePaths, err := resolvePaths(filepath.Join(root, "state"))
	if err != nil {
		t.Fatal(err)
	}
	if err := saveMachineState(filePaths.StateFile, &machineState{
		InstanceID: "ins-state",
		Region:     "ap-guangzhou",
		Password:   "ins-secret-password",
	}); err != nil {
		t.Fatal(err)
	}
	global := commandOptions{StateDir: filePaths.StateDir}
	var stateResource bool
	for _, resource := range mcpResources(global) {
		if resource.URI != "tct://state" {
			continue
		}
		stateResource = true
		content, err := resource.Handler(context.Background())
		if err != nil {
			t.Fatalf("读取 tct://state 失败：%v", err)
		}
		if strings.Contains(content, "ins-secret-password") || strings.Contains(content, `"password"`) {
			t.Fatalf("tct://state 暴露密码：%s", content)
		}
		if !strings.Contains(content, "ins-state") {
			t.Fatalf("tct://state 缺少实例字段：%s", content)
		}
	}
	if !stateResource {
		t.Fatal("缺少 tct://state 资源")
	}
}

func TestReleaseLocalStateCombinesGroupAndProxyFailures(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	state := &machineState{
		InstanceID:         "ins-release",
		Region:             "ap-guangzhou",
		SecurityGroup:      "sg-release",
		SecurityGroupOwned: true,
	}
	if err := saveMachineState(filePaths.StateFile, state); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filePaths.ProxyStatus, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	resource := &fakeResource{groupDeleteErr: errors.New("安全组仍被占用")}
	command := commandContext{
		Command:  "down",
		Options:  defaultOptions(),
		Paths:    filePaths,
		Resource: resource,
	}
	result := map[string]any{"terminated": true}
	err := command.releaseLocalState(context.Background(), state, result)
	if err == nil {
		t.Fatal("安全组和代理状态都失败时返回 nil")
	}
	var appErr *Error
	if !errors.As(err, &appErr) {
		t.Fatalf("组合错误类型 = %T", err)
	}
	if appErr.Code != "SECURITY_GROUP_DELETE_FAILED" {
		t.Fatalf("主错误码 = %q，期望 SECURITY_GROUP_DELETE_FAILED", appErr.Code)
	}
	details, _ := appErr.Details.(map[string]any)
	secondary, ok := details["secondary_errors"].([]any)
	if !ok || len(secondary) != 1 {
		t.Fatalf("次要错误 = %#v", details["secondary_errors"])
	}
	entry, _ := secondary[0].(map[string]any)
	if entry["code"] != "RUNTIME_STATE_INVALID" {
		t.Fatalf("次要错误码 = %v，期望 RUNTIME_STATE_INVALID", entry["code"])
	}
	if _, mutated := result["secondary_errors"]; mutated {
		t.Fatalf("合并错误修改了结果详情：%#v", result)
	}
	if !fileExists(filePaths.StateFile) {
		t.Fatal("清理失败时 state.json 被删除")
	}
}

func TestCredentialPriorityAndPrimaryPath(t *testing.T) {
	root := isolateCredentials(t)
	explicit := filepath.Join(root, "explicit.json")
	tctCred := filepath.Join(root, "tct-cred.json")
	xdgCred := filepath.Join(root, "xdg", "tct", "credentials.json")
	for path, id := range map[string]string{
		explicit: "id-explicit",
		tctCred:  "id-tct",
		xdgCred:  "id-xdg",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(`{"SecretId":"`+id+`","SecretKey":"key"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("TCT_CRED", tctCred)
	creds, err := loadCredentials(explicit)
	if err != nil || creds.SecretID != "id-explicit" {
		t.Fatalf("显式凭据结果 = %#v，错误 = %v", creds, err)
	}
	creds, err = loadCredentials("")
	if err != nil || creds.SecretID != "id-tct" {
		t.Fatalf("TCT_CRED 凭据结果 = %#v，错误 = %v", creds, err)
	}
	t.Setenv("TCT_CRED", "")
	creds, err = loadCredentials("")
	if err != nil || creds.SecretID != "id-xdg" {
		t.Fatalf("XDG 凭据结果 = %#v，错误 = %v", creds, err)
	}
	t.Setenv("TENCENTCLOUD_SECRET_ID", "id-env")
	t.Setenv("TENCENTCLOUD_SECRET_KEY", "key-env")
	creds, err = loadCredentials(explicit)
	if err != nil || creds.SecretID != "id-env" {
		t.Fatalf("环境变量凭据结果 = %#v，错误 = %v", creds, err)
	}

	t.Setenv("TCT_CRED", filepath.Join(root, "primary-tct.json"))
	if path, err := primaryCredentialPath(explicit); err != nil || path != explicit {
		t.Fatalf("显式 init 路径 = %q，错误 = %v", path, err)
	}
	if path, err := primaryCredentialPath(""); err != nil || path != filepath.Join(root, "primary-tct.json") {
		t.Fatalf("TCT_CRED init 路径 = %q，错误 = %v", path, err)
	}
	t.Setenv("TCT_CRED", "")
	if path, err := primaryCredentialPath(""); err != nil || path != xdgCred {
		t.Fatalf("XDG init 路径 = %q，错误 = %v", path, err)
	}
}

func TestConfigShowMergesDefaults(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "config.json")
	if err := os.WriteFile(configPath, []byte(`{"version":1,"region":"ap-guangzhou"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	command := commandContext{
		Command: "config",
		Options: commandOptions{ConfigPath: configPath, SubcommandArgs: []string{"show"}},
		Paths:   mustResolveTestPaths(t),
	}
	data, err := command.config([]string{"show"})
	if err != nil {
		t.Fatalf("config show 返回错误：%v", err)
	}
	result := data.(map[string]any)
	cfg, ok := result["config"].(config.Config)
	if !ok {
		t.Fatalf("config 字段类型 = %T", result["config"])
	}
	if cfg.Region != "ap-guangzhou" || cfg.ListenPort != 1080 || cfg.ListenHost != "127.0.0.1" ||
		cfg.Bandwidth != 10 || cfg.Output != "auto" || cfg.Color != "auto" {
		t.Fatalf("config show 配置 = %#v", cfg)
	}
}

func TestMCPPrintConfigClientMatrix(t *testing.T) {
	clients := map[string]struct {
		normalized string
		key        string
	}{
		"codex":          {"codex", "snippet"},
		"claude":         {"claude", "snippet"},
		"claude-code":    {"claude-code", "install_command"},
		"claude-desktop": {"claude", "snippet"},
		"cursor":         {"cursor", "snippet"},
		"vscode":         {"vscode", "snippet"},
		"vs-code":        {"vscode", "snippet"},
	}
	for client, expected := range clients {
		t.Run(client, func(t *testing.T) {
			result, appErr := mcpConfigStructured(client, defaultOptions())
			if appErr != nil {
				t.Fatalf("生成 %s 配置失败：%v", client, appErr)
			}
			if result["client"] != expected.normalized {
				t.Fatalf("client = %v，期望 %q", result["client"], expected.normalized)
			}
			snippet, _ := result[expected.key].(string)
			if strings.TrimSpace(snippet) == "" {
				t.Fatalf("缺少 %s 片段：%#v", expected.key, result)
			}
			if expected.normalized == "claude-code" && !strings.HasPrefix(snippet, "claude mcp add tct") {
				t.Fatalf("claude-code 安装命令 = %q", snippet)
			}
		})
	}
	if _, appErr := mcpConfigStructured("unknown", defaultOptions()); appErr == nil || appErr.Code != "MCP_CLIENT_UNKNOWN" {
		t.Fatalf("未知客户端错误 = %#v", appErr)
	}
}

func TestMCPPrintConfigJSONForAllClients(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{"mcp", "--print-config", "vs-code", "--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("退出码 = %d，stderr = %s", code, stderr.String())
	}
	result := decodePayload(t, stdout.Bytes())
	data := result.Data.(map[string]any)
	if data["client"] != "vscode" {
		t.Fatalf("client = %v", data["client"])
	}
	if snippet, _ := data["snippet"].(string); !strings.Contains(snippet, `"servers"`) {
		t.Fatalf("vscode snippet = %q", snippet)
	}
}

func intPtr(value int) *int {
	return &value
}

func floatPtr(value float64) *float64 {
	return &value
}
