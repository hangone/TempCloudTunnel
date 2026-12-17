package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runIsolated(t *testing.T, args ...string) payload {
	t.Helper()
	root := t.TempDir()
	t.Setenv("TCT_CONFIG", filepath.Join(root, "config.json"))
	t.Setenv("TCT_STATE_DIR", filepath.Join(root, "state"))
	t.Setenv("TENCENTCLOUD_SECRET_ID", "")
	t.Setenv("TENCENTCLOUD_SECRET_KEY", "")
	t.Setenv("TCT_CRED", filepath.Join(root, "missing-credentials.json"))
	var stdout, stderr bytes.Buffer
	code := Run(args, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("tct %s 退出码 = %d，stderr = %s，stdout = %s", strings.Join(args, " "), code, stderr.String(), stdout.String())
	}
	result := decodePayload(t, stdout.Bytes())
	if !result.OK {
		t.Fatalf("tct %s 返回失败：%s", strings.Join(args, " "), stdout.String())
	}
	return result
}

func TestCommandsCatalogListsEveryCommand(t *testing.T) {
	result := runIsolated(t, "commands")
	data := result.Data.(map[string]any)
	items, ok := data["commands"].([]any)
	if !ok {
		t.Fatalf("commands 字段类型 = %T", data["commands"])
	}
	names := map[string]bool{}
	for _, item := range items {
		entry, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("命令条目类型 = %T", item)
		}
		names[entry["name"].(string)] = true
	}
	for name := range commandNames {
		if !names[name] {
			t.Errorf("命令目录缺少 %s", name)
		}
	}
}

func TestEnvShellsEmitAllProxy(t *testing.T) {
	for _, shell := range []string{"sh", "fish", "powershell"} {
		t.Run(shell, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("TCT_CONFIG", filepath.Join(root, "config.json"))
			var stdout, stderr bytes.Buffer
			code := Run([]string{"env", "--shell", shell}, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("退出码 = %d，stderr = %s", code, stderr.String())
			}
			output := stdout.String()
			if !strings.Contains(output, "ALL_PROXY") || !strings.Contains(output, "socks5h://127.0.0.1:1080") {
				t.Fatalf("%s 脚本缺少 ALL_PROXY：%s", shell, output)
			}
			if !strings.Contains(output, "HTTP_PROXY") || strings.Contains(output, "http://127.0.0.1:1080") {
				t.Fatalf("%s 脚本的 HTTP_PROXY 指向了不存在的 HTTP 代理：%s", shell, output)
			}
		})
	}
}

func TestMCPPrintConfigForClients(t *testing.T) {
	for _, client := range []string{"codex", "claude-code"} {
		t.Run(client, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Run([]string{"mcp", "--print-config", client}, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("退出码 = %d，stderr = %s", code, stderr.String())
			}
			output := stdout.String()
			if !strings.Contains(output, "mcp") {
				t.Fatalf("%s 配置缺少 mcp 参数：%s", client, output)
			}
			if client == "codex" && !strings.Contains(output, "[mcp_servers.tct]") {
				t.Fatalf("codex 配置缺少表头：%s", output)
			}
			if client == "claude-code" && !strings.HasPrefix(output, "claude mcp add tct") {
				t.Fatalf("claude-code 配置缺少安装命令：%s", output)
			}
		})
	}
}

func TestMCPPrintConfigIncludesGlobalFlags(t *testing.T) {
	root := t.TempDir()
	var stdout, stderr bytes.Buffer
	code := Run([]string{
		"mcp",
		"--print-config", "codex",
		"--state-dir", filepath.Join(root, "state"),
		"--credentials", filepath.Join(root, "credentials.json"),
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("退出码 = %d，stderr = %s", code, stderr.String())
	}
	output := stdout.String()
	if !strings.Contains(output, "--state-dir") || !strings.Contains(output, filepath.Join(root, "state")) {
		t.Fatalf("配置缺少 state-dir：%s", output)
	}
	if !strings.Contains(output, "--credentials") || !strings.Contains(output, filepath.Join(root, "credentials.json")) {
		t.Fatalf("配置缺少 credentials：%s", output)
	}
}

func TestMCPPrintConfigJSON(t *testing.T) {
	root := t.TempDir()
	var stdout, stderr bytes.Buffer
	code := Run([]string{
		"mcp", "--print-config", "codex", "--json",
		"--state-dir", filepath.Join(root, "state"),
		"--credentials", filepath.Join(root, "credentials.json"),
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("退出码 = %d，stderr = %s", code, stderr.String())
	}
	result := decodePayload(t, stdout.Bytes())
	data := result.Data.(map[string]any)
	if data["client"] != "codex" {
		t.Fatalf("client = %v", data["client"])
	}
	config := data["config"].(map[string]any)
	args := config["args"].([]any)
	if len(args) != 5 || args[0] != "mcp" {
		t.Fatalf("config.args = %#v", args)
	}
	if snippet, _ := data["snippet"].(string); !strings.Contains(snippet, "[mcp_servers.tct]") {
		t.Fatalf("snippet = %q", data["snippet"])
	}
}

func TestCompletionJSON(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{"completion", "bash", "--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("退出码 = %d，stderr = %s", code, stderr.String())
	}
	result := decodePayload(t, stdout.Bytes())
	data := result.Data.(map[string]any)
	if data["shell"] != "bash" {
		t.Fatalf("shell = %v", data["shell"])
	}
	if script, _ := data["script"].(string); !strings.Contains(script, "_tct") {
		t.Fatalf("script 缺少补全函数：%q", data["script"])
	}
}

func TestCompletionRejectsGlobalAndUnknownFlags(t *testing.T) {
	for _, flag := range []string{"--config", "--state-dir", "--credentials", "--bogus"} {
		var stdout, stderr bytes.Buffer
		code := Run([]string{"completion", "bash", flag}, &stdout, &stderr)
		if code != 2 {
			t.Fatalf("completion %s 退出码 = %d，stdout = %s，stderr = %s", flag, code, stdout.String(), stderr.String())
		}
		result := decodePayload(t, stdout.Bytes())
		if result.OK || result.Error == nil || result.Error.Code != "ARGUMENT_INVALID" {
			t.Fatalf("completion %s 响应 = %#v", flag, result)
		}
	}
}

func TestInitNonInteractiveWithoutCredentials(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TCT_CONFIG", filepath.Join(root, "config.json"))
	t.Setenv("TCT_CRED", filepath.Join(root, "credentials.json"))
	var stdout, stderr bytes.Buffer
	code := Run([]string{"init", "--non-interactive"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("退出码 = %d，期望 1；stdout = %s", code, stdout.String())
	}
	result := decodePayload(t, stdout.Bytes())
	if result.OK || result.Error == nil || result.Error.Code != "CREDENTIALS_MISSING" {
		t.Fatalf("错误响应 = %#v", result)
	}
}

func TestInitWritesDefaultConfig(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "config.json")
	credentialPath := filepath.Join(root, "credentials.json")
	t.Setenv("TCT_CONFIG", configPath)
	t.Setenv("TCT_CRED", credentialPath)
	var stdout, stderr bytes.Buffer
	code := Run([]string{"init", "--non-interactive", "--skip-verify", "--secret-id", "AKIDtest", "--secret-key", "secret"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("退出码 = %d，stderr = %s，stdout = %s", code, stderr.String(), stdout.String())
	}
	result := decodePayload(t, stdout.Bytes())
	data := result.Data.(map[string]any)
	if data["config_created"] != true {
		t.Fatalf("config_created = %v", data["config_created"])
	}
	if data["config_path"] != configPath {
		t.Fatalf("config_path = %v，期望 %s", data["config_path"], configPath)
	}
	if _, leaked := data["secret_id"]; leaked {
		t.Fatalf("init 默认 JSON 不应返回 SecretId：%v", data)
	}
	content, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("读取配置失败：%v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(content, &decoded); err != nil {
		t.Fatalf("配置 JSON 无效：%v", err)
	}
	if decoded["listen_port"].(float64) != 1080 {
		t.Fatalf("默认配置 listen_port = %v", decoded["listen_port"])
	}
}

func TestArgumentErrorsExitWithCodeTwo(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TCT_CONFIG", filepath.Join(root, "config.json"))
	t.Setenv("TCT_STATE_DIR", filepath.Join(root, "state"))
	cases := [][]string{
		{"up", "--listen-port", "70000"},
		{"up", "--ttl", "nope"},
		{"plan", "--max-hourly", "-1"},
		{"logs", "--lines", "-1"},
		{"up", "--zone", "ap-guangzhou-3"},
		{"config"},
		{"config", "get"},
		{"config", "nosuch"},
		{"env", "--shell", "tcsh"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Run(args, &stdout, &stderr)
			if code != 2 {
				t.Fatalf("tct %s 退出码 = %d，期望 2；stdout = %s", strings.Join(args, " "), code, stdout.String())
			}
			result := decodePayload(t, stdout.Bytes())
			if result.OK || result.Error == nil {
				t.Fatalf("tct %s 错误响应 = %#v", strings.Join(args, " "), result)
			}
			if result.Error.Hint == "" {
				t.Fatalf("tct %s 错误 %s 缺少 hint", strings.Join(args, " "), result.Error.Code)
			}
		})
	}
}

func TestVersionAndHelpRejectExtraArguments(t *testing.T) {
	cases := [][]string{
		{"--version", "extra"},
		{"help", "up", "extra"},
	}
	for _, args := range cases {
		var stdout, stderr bytes.Buffer
		code := Run(args, &stdout, &stderr)
		if code != 2 {
			t.Fatalf("tct %s 退出码 = %d，期望 2；stdout = %s", strings.Join(args, " "), code, stdout.String())
		}
	}
}

func TestGlobalPathFlagRequiresSeparateValue(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TCT_CONFIG", filepath.Join(root, "config.json"))
	t.Setenv("TCT_STATE_DIR", filepath.Join(root, "state"))
	cases := []struct {
		args []string
		name string
	}{
		{[]string{"--state-dir"}, "--state-dir"},
		{[]string{"--config"}, "--config"},
		{[]string{"--credentials"}, "--credentials"},
		{[]string{"--state-dir", "--text", "status"}, "--state-dir"},
	}
	for _, test := range cases {
		var stdout, stderr bytes.Buffer
		code := Run(test.args, &stdout, &stderr)
		if code != 2 {
			t.Fatalf("tct %s 退出码 = %d，stdout = %s", strings.Join(test.args, " "), code, stdout.String())
		}
		output := stdout.String()
		if strings.HasPrefix(strings.TrimSpace(output), "{") {
			result := decodePayload(t, stdout.Bytes())
			if result.Error == nil || result.Error.Code != "ARGUMENT_INVALID" {
				t.Fatalf("tct %s 响应 = %#v", strings.Join(test.args, " "), result)
			}
			if !strings.Contains(result.Error.Message, test.name) {
				t.Fatalf("tct %s 错误信息 = %s", strings.Join(test.args, " "), result.Error.Message)
			}
			continue
		}
		if !strings.Contains(output, "ARGUMENT_INVALID") {
			t.Fatalf("tct %s 错误码缺失，输出 = %s", strings.Join(test.args, " "), stdout.String())
		}
		if !strings.Contains(output, test.name) {
			t.Fatalf("tct %s 错误信息 = %s", strings.Join(test.args, " "), stdout.String())
		}
	}
}

func TestWaitTimeoutAndBandwidthValidation(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TCT_CONFIG", filepath.Join(root, "config.json"))
	t.Setenv("TCT_STATE_DIR", filepath.Join(root, "state"))
	cases := []struct {
		args []string
		code string
	}{
		{[]string{"up", "--bandwidth", "0", "--dry-run"}, "BANDWIDTH_INVALID"},
		{[]string{"up", "--bandwidth", "201", "--dry-run"}, "BANDWIDTH_INVALID"},
		{[]string{"up", "--wait-timeout", "0s", "--dry-run"}, "DURATION_INVALID"},
		{[]string{"up", "--wait-timeout", "-5s", "--dry-run"}, "DURATION_INVALID"},
		{[]string{"plan", "--max-hourly", "NaN"}, "MAX_HOURLY_INVALID"},
		{[]string{"plan", "--max-hourly", "Inf"}, "MAX_HOURLY_INVALID"},
		{[]string{"logs", "--lines", "0"}, "LOG_LINES_INVALID"},
	}
	for _, test := range cases {
		var stdout, stderr bytes.Buffer
		code := Run(test.args, &stdout, &stderr)
		if code != 2 {
			t.Fatalf("tct %s 退出码 = %d，stdout = %s", strings.Join(test.args, " "), code, stdout.String())
		}
		result := decodePayload(t, stdout.Bytes())
		if result.OK || result.Error == nil || result.Error.Code != test.code {
			t.Fatalf("tct %s 错误 = %#v，期望 %s", strings.Join(test.args, " "), result.Error, test.code)
		}
	}
}

func TestReapDryRunSkipsCloudAndReportsEmptyState(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TCT_CONFIG", filepath.Join(root, "config.json"))
	t.Setenv("TCT_STATE_DIR", filepath.Join(root, "state"))
	t.Setenv("TENCENTCLOUD_SECRET_ID", "")
	t.Setenv("TENCENTCLOUD_SECRET_KEY", "")
	t.Setenv("TCT_CRED", filepath.Join(root, "missing-credentials.json"))
	var stdout, stderr bytes.Buffer
	code := Run([]string{"reap", "--dry-run"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("退出码 = %d，stderr = %s，stdout = %s", code, stderr.String(), stdout.String())
	}
	result := decodePayload(t, stdout.Bytes())
	data := result.Data.(map[string]any)
	if data["dry_run"] != true || data["checked"].(float64) != 0 {
		t.Fatalf("reap 结果 = %#v", data)
	}
}

func TestConfigSetAndGetRoundTrip(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TCT_CONFIG", filepath.Join(root, "config.json"))
	invoke := func(args ...string) payload {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if code := Run(args, &stdout, &stderr); code != 0 {
			t.Fatalf("tct %s 退出码 = %d，stderr = %s", strings.Join(args, " "), code, stderr.String())
		}
		return decodePayload(t, stdout.Bytes())
	}
	invoke("config", "set", "region", "ap-guangzhou")
	result := invoke("config", "get", "region")
	data := result.Data.(map[string]any)
	if data["value"] != "ap-guangzhou" {
		t.Fatalf("config get region = %v", data["value"])
	}
}

func TestStateExpiredMatchesExpiry(t *testing.T) {
	past := &machineState{ExpiresAt: "2020-01-01T00:00:00Z"}
	if !stateExpired(past) {
		t.Fatal("过期状态未识别")
	}
	future := &machineState{ExpiresAt: "2099-01-01T00:00:00Z"}
	if stateExpired(future) {
		t.Fatal("未来状态被误判为过期")
	}
	if stateExpired(&machineState{}) {
		t.Fatal("空到期时间被误判为过期")
	}
	if stateExpired(nil) {
		t.Fatal("空状态被误判为过期")
	}
}

func TestRenderStatusShowsReclaimedAndWatchdog(t *testing.T) {
	output := renderTextForTest(t, "status", map[string]any{
		"active": false,
		"instance": map[string]any{
			"id": "ins-test", "name": "TempCloudTunnel", "instance_type": "SA2.MEDIUM2", "ip": "203.0.113.10",
		},
		"cloud":     map[string]any{"present": false, "state": "NOT_FOUND", "reclaimed": true},
		"proxy":     map[string]any{"state": "stopped"},
		"socks_url": "socks5h://127.0.0.1:1080",
		"watchdog":  map[string]any{"enabled": true, "expires_at": "2026-12-13T10:00:00Z", "pid": 4321},
	})
	assertContains(t, output, "腾讯云已经回收", "已启用", "PID 4321")

	disabled := renderTextForTest(t, "status", map[string]any{
		"active":   false,
		"instance": nil,
		"proxy":    map[string]any{"state": "stopped"},
		"watchdog": map[string]any{"enabled": false},
	})
	assertContains(t, disabled, "还没有实例", "tct up --ttl")
	assertNotContains(t, disabled, "pid=", "state=")
}

func TestGlobalFlagsBeforeCommand(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TCT_CONFIG", filepath.Join(root, "config.json"))
	t.Setenv("TCT_STATE_DIR", filepath.Join(root, "state"))
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"--text", "status"}, &stdout, &stderr); code != 0 {
		t.Fatalf("退出码 = %d，stderr = %s", code, stderr.String())
	}
	if strings.HasPrefix(strings.TrimSpace(stdout.String()), "{") {
		t.Fatalf("全局 --text 未生效：%s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "状态") {
		t.Fatalf("status 文本输出缺少字段：%s", stdout.String())
	}
}

func TestUnknownCommandTextMode(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{"--text", "nope"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("退出码 = %d", code)
	}
	if !strings.Contains(stdout.String(), "错误码：ARGUMENT_INVALID") {
		t.Fatalf("文本错误输出 = %s", stdout.String())
	}
}

func TestHoistedTextAppliesToHelpErrors(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{"--text", "help", "bogus"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("退出码 = %d，stdout = %s", code, stdout.String())
	}
	if !strings.Contains(stdout.String(), "错误码：ARGUMENT_INVALID") {
		t.Fatalf("tct --text help bogus 未输出文本错误：%s", stdout.String())
	}
}

func TestConfigHelpAfterValuedGlobalFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{"config", "--config", filepath.Join(t.TempDir(), "config.json"), "get", "--help"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("退出码 = %d，stdout = %s，stderr = %s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "tct config get") {
		t.Fatalf("未显示 config get 帮助：%s", stdout.String())
	}
}

func TestStatusWithoutStateOmitsCredentialsError(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TCT_CONFIG", filepath.Join(root, "config.json"))
	t.Setenv("TCT_STATE_DIR", filepath.Join(root, "state"))
	t.Setenv("TENCENTCLOUD_SECRET_ID", "")
	t.Setenv("TENCENTCLOUD_SECRET_KEY", "")
	t.Setenv("TCT_CRED", filepath.Join(root, "missing.json"))
	var stdout, stderr bytes.Buffer
	code := Run([]string{"status", "--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("退出码 = %d，stdout = %s，stderr = %s", code, stdout.String(), stderr.String())
	}
	result := decodePayload(t, stdout.Bytes())
	data := result.Data.(map[string]any)
	if _, exists := data["credentials_error"]; exists {
		t.Fatalf("无本地状态时 status 包含 credentials_error：%#v", data)
	}
	cloudData := data["cloud"].(map[string]any)
	if cloudData["state"] != nil || cloudData["present"] != nil || cloudData["reclaimed"] != false {
		t.Fatalf("无本地状态时 cloud = %#v", cloudData)
	}
}

func TestTextAndJSONAreMutuallyExclusive(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{"status", "--text", "--json"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("退出码 = %d，stdout = %s", code, stdout.String())
	}
	result := decodePayload(t, stdout.Bytes())
	if result.OK || result.Error == nil || result.Error.Code != "ARGUMENT_INVALID" {
		t.Fatalf("参数冲突响应 = %#v", result)
	}
}

func TestTerminateArgumentErrorsPrecedeCredentials(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TCT_CONFIG", filepath.Join(root, "config.json"))
	t.Setenv("TCT_STATE_DIR", filepath.Join(root, "state"))
	t.Setenv("TENCENTCLOUD_SECRET_ID", "")
	t.Setenv("TENCENTCLOUD_SECRET_KEY", "")
	t.Setenv("TCT_CRED", filepath.Join(root, "missing-credentials.json"))
	caseList := [][]string{
		{"terminate"},
		{"terminate", "--region", "ap-guangzhou"},
		{"terminate", "--instance-id", "ins-1"},
	}
	for _, args := range caseList {
		var stdout, stderr bytes.Buffer
		code := Run(args, &stdout, &stderr)
		if code != 2 {
			t.Fatalf("%v 退出码 = %d，stdout = %s", args, code, stdout.String())
		}
		result := decodePayload(t, stdout.Bytes())
		if result.Error == nil || result.Error.Code != "ARGUMENT_INVALID" {
			t.Fatalf("%v 错误 = %#v", args, result)
		}
	}
}

func TestGlobalFlagsBeforeSpecialCommands(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TCT_CONFIG", filepath.Join(root, "config.json"))
	t.Setenv("TCT_STATE_DIR", filepath.Join(root, "state"))
	cases := [][]string{
		{"--text", "commands"},
		{"--json", "commands"},
		{"--text", "help", "up"},
		{"--text", "completion", "bash"},
		{"--text", "mcp", "--print-config", "codex"},
	}
	for _, args := range cases {
		var stdout, stderr bytes.Buffer
		code := Run(args, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("%v 退出码 = %d，stderr = %s，stdout = %s", args, code, stderr.String(), stdout.String())
		}
		if strings.TrimSpace(stdout.String()) == "" {
			t.Fatalf("%v 没有输出", args)
		}
	}
}

func TestMCPHelpSucceeds(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"mcp", "--help"}, &stdout, &stderr); code != 0 {
		t.Fatalf("退出码 = %d，stdout = %s", code, stdout.String())
	}
	if !strings.Contains(stdout.String(), "mcp") {
		t.Fatalf("帮助输出 = %s", stdout.String())
	}
}

func TestHelpFlagForEveryCommand(t *testing.T) {
	for _, name := range sortedCommandNames() {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run([]string{name, "--help"}, &stdout, &stderr); code != 0 {
				t.Fatalf("tct %s --help 退出码 = %d，stdout = %s，stderr = %s", name, code, stdout.String(), stderr.String())
			}
			if !strings.Contains(stdout.String(), "用法：") {
				t.Fatalf("tct %s --help 缺少用法：%s", name, stdout.String())
			}
		})
	}
}

func TestHelpHelpShowsOverview(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"help", "--help"}, &stdout, &stderr); code != 0 {
		t.Fatalf("退出码 = %d，stdout = %s", code, stdout.String())
	}
	if !strings.Contains(stdout.String(), "常用流程：") {
		t.Fatalf("help --help 未显示总览：%s", stdout.String())
	}
}

func TestHelpFlagWinsRegardlessOfPosition(t *testing.T) {
	for _, args := range [][]string{
		{"up", "--help", "--badflag"},
		{"up", "--badflag", "--help"},
		{"exec", "--help", "--", "true", "--badflag"},
	} {
		var stdout, stderr bytes.Buffer
		if code := Run(args, &stdout, &stderr); code != 0 {
			t.Fatalf("tct %s 退出码 = %d，stdout = %s", strings.Join(args, " "), code, stdout.String())
		}
		if !strings.Contains(stdout.String(), "用法：") {
			t.Fatalf("tct %s 缺少帮助：%s", strings.Join(args, " "), stdout.String())
		}
	}
}

func TestHelpAcceptsGlobalOptionsAndSubcommands(t *testing.T) {
	cases := []struct {
		args []string
		want []string
	}{
		{[]string{"help", "--config", "/tmp/tct.json", "up"}, []string{"tct up", "SOCKS5 代理"}},
		{[]string{"help", "--state-dir", "/tmp/tct-state", "up"}, []string{"tct up"}},
		{[]string{"help", "up", "--help"}, []string{"tct up"}},
		{[]string{"help", "config", "get"}, []string{"tct config get", "tct config get region"}},
		{[]string{"help", "guide", "mcp"}, []string{"tct guide mcp", "tct mcp --print-config codex"}},
		{[]string{"config", "get", "--help"}, []string{"tct config get", "tct config get region"}},
		{[]string{"config", "--config", "/tmp/tct.json", "get", "--help"}, []string{"tct config get", "tct config get region"}},
		{[]string{"guide", "quickstart", "--help"}, []string{"tct guide quickstart"}},
		{[]string{"skill", "--client", "codex", "path", "--help"}, []string{"tct skill path"}},
		{[]string{"skill", "--dest", "/tmp/tct-skill", "install", "--help"}, []string{"tct skill install"}},
	}
	for _, test := range cases {
		var stdout, stderr bytes.Buffer
		code := Run(test.args, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("tct %s 退出码 = %d，stdout = %s，stderr = %s", strings.Join(test.args, " "), code, stdout.String(), stderr.String())
		}
		for _, want := range test.want {
			if !strings.Contains(stdout.String(), want) {
				t.Fatalf("tct %s 输出缺少 %q：%s", strings.Join(test.args, " "), want, stdout.String())
			}
		}
	}
}

func TestHelpUnknownSubcommandAndTextErrors(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"help", "config", "bogus", "--text"}, &stdout, &stderr); code != 2 {
		t.Fatalf("退出码 = %d", code)
	}
	if !strings.Contains(stdout.String(), "出错了") || !strings.Contains(stdout.String(), "错误码：ARGUMENT_INVALID") {
		t.Fatalf("帮助错误未使用文本输出：%s", stdout.String())
	}
}

func TestSpecialCommandsRejectTextAndJSONTogether(t *testing.T) {
	for _, args := range [][]string{
		{"completion", "bash", "--text", "--json"},
		{"mcp", "--print-config", "codex", "--text", "--json"},
	} {
		var stdout, stderr bytes.Buffer
		if code := Run(args, &stdout, &stderr); code != 2 {
			t.Fatalf("tct %s 退出码 = %d，stdout = %s", strings.Join(args, " "), code, stdout.String())
		}
		result := decodePayload(t, stdout.Bytes())
		if result.OK || result.Error == nil || result.Error.Code != "ARGUMENT_INVALID" {
			t.Fatalf("tct %s 响应 = %#v", strings.Join(args, " "), result)
		}
	}
}

func TestMCPPrintConfigEqualsForm(t *testing.T) {
	for _, argument := range []string{"--print-config=codex", "--print-config=claude"} {
		var stdout, stderr bytes.Buffer
		if code := Run([]string{"mcp", argument}, &stdout, &stderr); code != 0 {
			t.Fatalf("tct mcp %s 退出码 = %d，stdout = %s", argument, code, stdout.String())
		}
		if !strings.Contains(stdout.String(), "mcp") {
			t.Fatalf("tct mcp %s 未输出配置：%s", argument, stdout.String())
		}
	}
}

func TestMCPGlobalPathFlagRequiresSeparateValue(t *testing.T) {
	cases := [][]string{
		{"mcp", "--state-dir"},
		{"mcp", "--state-dir", "--json"},
		{"mcp", "--config", "--print-config", "codex"},
	}
	for _, args := range cases {
		var stdout, stderr bytes.Buffer
		code := Run(args, &stdout, &stderr)
		if code != 2 {
			t.Fatalf("tct %s 退出码 = %d，stdout = %s", strings.Join(args, " "), code, stdout.String())
		}
		result := decodePayload(t, stdout.Bytes())
		if result.Error == nil || result.Error.Code != "ARGUMENT_INVALID" {
			t.Fatalf("tct %s 响应 = %#v", strings.Join(args, " "), result)
		}
	}
}

func TestMCPPrintConfigTextErrorsStayText(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{"--text", "mcp", "--print-config", "bogus"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("退出码 = %d，stdout = %s", code, stdout.String())
	}
	if !strings.Contains(stdout.String(), "错误码：MCP_CLIENT_UNKNOWN") {
		t.Fatalf("--text 参数错误未输出文本：%s", stdout.String())
	}
}

func TestMCPHelpWinsBeforeUnknownArgument(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"mcp", "--badflag", "--help"}, &stdout, &stderr); code != 0 {
		t.Fatalf("退出码 = %d，stdout = %s", code, stdout.String())
	}
	if !strings.Contains(stdout.String(), "用法：") {
		t.Fatalf("未显示 mcp 帮助：%s", stdout.String())
	}
}
