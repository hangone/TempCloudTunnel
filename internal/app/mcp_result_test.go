package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hangone/TempCloudTunnel/internal/mcp"
)

// TestMCPResultPreservesRemoteCommandFailure 校验 exec 非零退出时 mcpResult
// 保留 stdout、stderr、exit_code，并把错误码归为 REMOTE_COMMAND_FAILED。
func TestMCPResultPreservesRemoteCommandFailure(t *testing.T) {
	result := &execResult{
		ExitCode:    7,
		Stdout:      "partial output",
		Stderr:      "boom",
		Command:     "exit 7",
		DurationSec: 2,
	}
	err := &remoteCommandError{
		ExitCode: 7,
		AppError: &Error{
			Code:     "REMOTE_COMMAND_FAILED",
			Message:  "远程命令退出码为 7。",
			Details:  result,
			ExitCode: 7,
		},
	}
	toolResult, handleErr := mcpResult(nil, err)
	if handleErr != nil {
		t.Fatalf("mcpResult 返回错误: %v", handleErr)
	}
	if !toolResult.IsError {
		t.Fatal("非零退出应标记 isError")
	}
	if len(toolResult.Content) != 1 {
		t.Fatalf("content 数量 = %d", len(toolResult.Content))
	}
	text := toolResult.Content[0].Text
	if !strings.Contains(text, "REMOTE_COMMAND_FAILED") {
		t.Fatalf("错误码应为 REMOTE_COMMAND_FAILED，得到: %s", text)
	}
	var payload struct {
		Data struct {
			ExitCode int    `json:"exit_code"`
			Stdout   string `json:"stdout"`
			Stderr   string `json:"stderr"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("结果不是合法 JSON: %v\n%s", err, text)
	}
	if payload.Data.ExitCode != 7 || payload.Data.Stdout != "partial output" || payload.Data.Stderr != "boom" {
		t.Fatalf("exec 结果字段丢失: %+v", payload.Data)
	}
}

func TestMCPToolCatalogIncludesQuickstart(t *testing.T) {
	tools := mcpTools(defaultOptions())
	if len(tools) != 15 {
		t.Fatalf("MCP 工具数量 = %d，期望 15", len(tools))
	}
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	joined := strings.Join(names, ",")
	for _, name := range []string{"quickstart", "stop", "restart", "terminate", "reap"} {
		if !strings.Contains(joined, name) {
			t.Fatalf("MCP 工具缺少 %s：%v", name, names)
		}
	}
	for _, tool := range tools {
		if tool.Name != "quickstart" {
			continue
		}
		properties, ok := tool.InputSchema["properties"].(map[string]any)
		if !ok {
			t.Fatalf("quickstart 参数 schema = %#v", tool.InputSchema)
		}
		for _, name := range []string{"ttl", "max_hourly", "apply"} {
			if _, exists := properties[name]; !exists {
				t.Fatalf("quickstart 缺少参数 %s", name)
			}
		}
		if tool.Annotations["destructiveHint"] != true {
			t.Fatalf("quickstart 未标记 destructiveHint：%#v", tool.Annotations)
		}
	}
}

func TestMCPQuickstartDryRunDoesNotAccessCloud(t *testing.T) {
	root := t.TempDir()
	options := defaultOptions()
	options.ConfigPath = filepath.Join(root, "config.json")
	options.StateDir = filepath.Join(root, "state")
	options.QuickstartTTL = "30m"
	var output bytes.Buffer
	code := Run([]string{"quickstart", "--ttl", "30m", "--json", "--state-dir", options.StateDir, "--config", options.ConfigPath}, &output, io.Discard)
	if code != 0 {
		t.Fatalf("quickstart 退出码 = %d，输出 = %s", code, output.String())
	}
	result := decodePayload(t, output.Bytes())
	data, ok := result.Data.(map[string]any)
	if !ok {
		t.Fatalf("quickstart 响应 = %#v", result.Data)
	}
	if data["apply"] != false {
		t.Fatalf("quickstart apply = %v，期望 false", data["apply"])
	}
	if _, exists := data["up"]; exists {
		t.Fatalf("dry-run 不应创建实例：%#v", data["up"])
	}
}

func TestMCPResultPreservesErrorDetails(t *testing.T) {
	err := failDetails("CREDENTIALS_MISSING", "缺少凭据。", map[string]any{
		"searched_files": []string{"~/.config/tct/credentials.json"},
	})
	toolResult, handleErr := mcpResult(nil, err)
	if handleErr != nil {
		t.Fatalf("mcpResult 返回错误: %v", handleErr)
	}
	if !toolResult.IsError {
		t.Fatal("错误结果应标记 isError")
	}
	var payload struct {
		Error struct {
			Code    string         `json:"code"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	if decodeErr := json.Unmarshal([]byte(toolResult.Content[0].Text), &payload); decodeErr != nil {
		t.Fatalf("结果不是合法 JSON: %v", decodeErr)
	}
	if payload.Error.Code != "CREDENTIALS_MISSING" {
		t.Fatalf("错误码 = %q", payload.Error.Code)
	}
	if _, ok := payload.Error.Details["searched_files"]; !ok {
		t.Fatalf("错误详情丢失: %s", toolResult.Content[0].Text)
	}
}

func TestMCPArgumentErrorsUseStableCode(t *testing.T) {
	_, err := decodeMCPArgs(json.RawMessage(`{"unknown_field":true}`), nil)
	if err == nil {
		t.Fatal("未知字段应返回错误")
	}
	appErr, ok := err.(*Error)
	if !ok {
		t.Fatalf("错误类型 = %T", err)
	}
	if appErr.Code != "ARGUMENT_INVALID" || appErr.ExitCode != 2 {
		t.Fatalf("参数错误 = %#v", appErr)
	}
}

func TestMCPOptionsLoadConfigDefaults(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "config.json")
	if err := os.WriteFile(configPath, []byte(`{
  "version": 1,
  "region": "ap-guangzhou",
  "max_hourly": 0.09,
  "listen_port": 3128,
  "bandwidth_mbps": 20,
  "output": "json",
  "color": "auto"
}`), 0o600); err != nil {
		t.Fatal(err)
	}
	options, err := mcpOptions(commandOptions{ConfigPath: configPath})
	if err != nil {
		t.Fatal(err)
	}
	if options.Region != "ap-guangzhou" || options.MaxHourly != 0.09 || options.ListenPort != 3128 || options.Bandwidth != 20 {
		t.Fatalf("配置默认值未加载: %#v", options)
	}
}

func TestMCPDoctorReportsMissingCredentials(t *testing.T) {
	isolationEnv(t)
	options := defaultOptions()
	options.StateDir = filepath.Join(t.TempDir(), "state")
	options.CredentialsPath = filepath.Join(t.TempDir(), "missing.json")
	options.ListenPort = freeTestPort(t)
	options.DoctorOffline = true

	data, err := executeMCPTool(context.Background(), "doctor", options)
	if err != nil {
		t.Fatalf("doctor 返回错误：%v", err)
	}
	result := data.(map[string]any)
	if message, _ := result["credentials_error"].(string); message == "" {
		t.Fatalf("缺少 credentials_error：%#v", result)
	}
	check := findDoctorCheck(t, result, "cloud_client")
	if ok, _ := check["ok"].(bool); ok {
		t.Fatalf("cloud_client 检查未失败：%#v", check)
	}
	if ready, _ := result["ready"].(bool); ready {
		t.Fatalf("cloud_client 失败时 ready = true")
	}
}

func TestMCPListReportsMissingCredentials(t *testing.T) {
	isolationEnv(t)
	options := defaultOptions()
	options.StateDir = filepath.Join(t.TempDir(), "state")
	options.CredentialsPath = filepath.Join(t.TempDir(), "missing.json")

	data, err := executeMCPTool(context.Background(), "list", options)
	if err != nil {
		t.Fatalf("list 返回错误：%v", err)
	}
	result := data.(map[string]any)
	if message, _ := result["credentials_error"].(string); message == "" {
		t.Fatalf("缺少 credentials_error：%#v", result)
	}
}

func TestMCPStateResourceReturnsNullWithoutState(t *testing.T) {
	isolationEnv(t)
	global := commandOptions{StateDir: filepath.Join(t.TempDir(), "state")}
	var stateResource mcp.Resource
	for _, resource := range mcpResources(global) {
		if resource.URI == "tct://state" {
			stateResource = resource
			break
		}
	}
	if stateResource.Handler == nil {
		t.Fatal("缺少 tct://state 资源")
	}
	content, err := stateResource.Handler(context.Background())
	if err != nil {
		t.Fatalf("读取 tct://state 失败：%v", err)
	}
	if strings.TrimSpace(content) != "null" {
		t.Fatalf("空状态内容 = %q，期望 null", content)
	}
}

func TestMCPSkillResourceServesEmbeddedSkill(t *testing.T) {
	global := commandOptions{StateDir: filepath.Join(t.TempDir(), "state")}
	var skillResource mcp.Resource
	for _, resource := range mcpResources(global) {
		if resource.URI == "tct://skill" {
			skillResource = resource
			break
		}
	}
	if skillResource.Handler == nil {
		t.Fatal("缺少 tct://skill 资源")
	}
	content, err := skillResource.Handler(context.Background())
	if err != nil {
		t.Fatalf("读取 tct://skill 失败：%v", err)
	}
	if !strings.HasPrefix(content, "---\nname: tct\n") {
		t.Fatalf("tct://skill 内容缺少 frontmatter：%s", content[:80])
	}
	catalog := commandCatalog()
	mcpData, ok := catalog["mcp"].(map[string]any)
	if !ok {
		t.Fatalf("命令目录缺少 mcp 段：%#v", catalog)
	}
	resources, ok := mcpData["resources"].([]string)
	if !ok || !containsString(resources, "tct://skill") {
		t.Fatalf("命令目录 resources = %#v", mcpData["resources"])
	}
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func TestMCPStatusResourcePreservesBusinessErrorCode(t *testing.T) {
	isolationEnv(t)
	global := commandOptions{
		StateDir:        filepath.Join(t.TempDir(), "state"),
		CredentialsPath: filepath.Join(t.TempDir(), "missing.json"),
	}
	if err := saveMachineState(filepath.Join(global.StateDir, "state.json"), &machineState{
		InstanceID: "ins-test",
		Region:     "ap-guangzhou",
	}); err != nil {
		t.Fatal(err)
	}
	var statusResource mcp.Resource
	for _, resource := range mcpResources(global) {
		if resource.URI == "tct://status" {
			statusResource = resource
			break
		}
	}
	if statusResource.Handler == nil {
		t.Fatal("缺少 tct://status 资源")
	}
	content, err := statusResource.Handler(context.Background())
	if err != nil {
		t.Fatalf("凭据缺失时 status 资源返回错误：%v", err)
	}
	if !strings.Contains(content, `"credentials_error"`) || !strings.Contains(content, `"UNKNOWN"`) {
		t.Fatalf("status 资源缺少凭据状态：%s", content)
	}
}

func TestMCPToolSchemasDeclareRanges(t *testing.T) {
	tools := map[string]mcp.Tool{}
	for _, tool := range mcpTools(defaultOptions()) {
		tools[tool.Name] = tool
	}
	cases := []struct {
		tool     string
		property string
		minimum  float64
		maximum  float64
	}{
		{"up", "bandwidth", 1, 200},
		{"up", "listen_port", 1, 65535},
		{"logs", "lines", 1, 10000},
	}
	for _, test := range cases {
		schema := tools[test.tool].InputSchema
		properties, _ := schema["properties"].(map[string]any)
		property, _ := properties[test.property].(map[string]any)
		minimum, minimumOK := property["minimum"].(int)
		maximum, maximumOK := property["maximum"].(int)
		if !minimumOK || !maximumOK || float64(minimum) != test.minimum || float64(maximum) != test.maximum {
			t.Errorf("%s.%s 范围 = %v..%v，期望 %v..%v", test.tool, test.property, property["minimum"], property["maximum"], test.minimum, test.maximum)
		}
	}
	upAnnotations := tools["up"].Annotations
	if destructive, _ := upAnnotations["destructiveHint"].(bool); !destructive {
		t.Errorf("up 缺少 destructiveHint")
	}
}

func TestMCPLogsRejectsOutOfRangeLines(t *testing.T) {
	isolationEnv(t)
	options := defaultOptions()
	options.StateDir = filepath.Join(t.TempDir(), "state")
	tools := mcpTools(options)
	var logsTool mcp.Tool
	for _, tool := range tools {
		if tool.Name == "logs" {
			logsTool = tool
			break
		}
	}
	result, err := logsTool.Handler(context.Background(), json.RawMessage(`{"lines":10001}`))
	if err != nil {
		t.Fatalf("logs 返回协议错误：%v", err)
	}
	if !result.IsError || !strings.Contains(result.Content[0].Text, "LOG_LINES_INVALID") {
		t.Fatalf("越界结果 = %#v", result)
	}
}

func TestMCPExecWithoutTimeoutLeavesExecTimeoutUnset(t *testing.T) {
	isolationEnv(t)
	tools := mcpTools(defaultOptions())
	execTool := findMCPTool(t, tools, "exec")
	schema := execTool.InputSchema
	properties := schema["properties"].(map[string]any)
	timeout := properties["timeout"].(map[string]any)
	if description, _ := timeout["description"].(string); !strings.Contains(description, "默认不限制") {
		t.Fatalf("exec.timeout 说明 = %q", description)
	}
}

func findMCPTool(t *testing.T, tools []mcp.Tool, name string) mcp.Tool {
	t.Helper()
	for _, tool := range tools {
		if tool.Name == name {
			return tool
		}
	}
	t.Fatalf("缺少 MCP 工具 %s", name)
	return mcp.Tool{}
}

func TestMCPPlanValidatesCrossFieldArguments(t *testing.T) {
	isolationEnv(t)
	tool := findMCPTool(t, mcpTools(defaultOptions()), "plan")
	result, err := tool.Handler(context.Background(), json.RawMessage(`{"zone":"ap-guangzhou-3"}`))
	if err != nil {
		t.Fatalf("plan 返回协议错误：%v", err)
	}
	if !result.IsError || !strings.Contains(result.Content[0].Text, "ZONE_REQUIRES_REGION") {
		t.Fatalf("plan 跨字段校验结果 = %#v", result)
	}
}

func TestMCPUpValidatesNameAndImageOptions(t *testing.T) {
	isolationEnv(t)
	tool := findMCPTool(t, mcpTools(defaultOptions()), "up")
	cases := []struct {
		name string
		args string
		code string
	}{
		{"超长实例名", `{"name":"` + strings.Repeat("a", 113) + `"}`, "INSTANCE_NAME_TOO_LONG"},
		{"镜像缺少地域", `{"image_id":"img-custom"}`, "IMAGE_ID_REQUIRES_REGION"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			result, err := tool.Handler(context.Background(), json.RawMessage(test.args))
			if err != nil {
				t.Fatalf("up 返回协议错误：%v", err)
			}
			if !result.IsError || !strings.Contains(result.Content[0].Text, test.code) {
				t.Fatalf("up 校验结果 = %#v", result)
			}
		})
	}
}

func TestMCPUsesConfigDefaultsWhenArgsOmitted(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "config.json")
	if err := os.WriteFile(configPath, []byte(`{
  "version": 1,
  "region": "ap-guangzhou",
  "ttl": "90m",
  "bandwidth_mbps": 25,
  "listen_port": 2080,
  "output": "json",
  "color": "auto"
}`), 0o600); err != nil {
		t.Fatal(err)
	}
	options, err := mcpOptions(commandOptions{ConfigPath: configPath})
	if err != nil {
		t.Fatal(err)
	}
	if options.Region != "ap-guangzhou" || options.TTL != "90m" || options.Bandwidth != 25 || options.ListenPort != 2080 {
		t.Fatalf("配置默认值 = %#v", options)
	}
	up := findMCPTool(t, mcpTools(defaultOptions()), "up")
	args, decodeErr := decodeMCPArgs(json.RawMessage(`{"no_proxy":true}`), up.InputSchema["properties"].(map[string]any))
	if decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if args.TTL != "" || args.Region != "" || args.Bandwidth != nil || args.ListenPort != nil {
		t.Fatalf("缺省参数产生了覆盖值：%#v", args)
	}
}

func TestMCPPrintConfigUsesAbsoluteStateDir(t *testing.T) {
	global := commandOptions{StateDir: "relstate"}
	result, err := mcpConfigStructured("codex", global)
	if err != nil {
		t.Fatalf("mcpConfigStructured: %v", err)
	}
	config := result["config"].(map[string]any)
	args := config["args"].([]string)
	found := false
	for index := 0; index+1 < len(args); index++ {
		if args[index] == "--state-dir" {
			found = filepath.IsAbs(args[index+1])
		}
	}
	if !found {
		t.Fatalf("--state-dir 未转换为绝对路径：%v", args)
	}
}

func TestMCPStatusRejectsUnknownFields(t *testing.T) {
	isolationEnv(t)
	root := t.TempDir()
	tools := mcpTools(commandOptions{StateDir: root, CredentialsPath: filepath.Join(root, "missing.json")})
	for _, test := range []struct{ name, args string }{
		{"status", `{"bogus":true}`},
		{"status", `{"lines":2}`},
		{"logs", `{"lines":1,"confirmed":false}`},
		{"logs", `{"Lines":2}`},
		{"down", `{"ttl":"2h"}`},
	} {
		tool := findMCPTool(t, tools, test.name)
		result, err := tool.Handler(t.Context(), json.RawMessage(test.args))
		if err != nil || !result.IsError || len(result.Content) != 1 {
			t.Errorf("%s %s: result = %#v, err = %v", test.name, test.args, result, err)
			continue
		}
		response := decodePayload(t, []byte(result.Content[0].Text))
		if response.Error == nil || response.Error.Code != "ARGUMENT_INVALID" {
			t.Errorf("%s %s: %s", test.name, test.args, result.Content[0].Text)
		}
	}
	for _, tool := range tools {
		if tool.InputSchema["additionalProperties"] != false {
			t.Errorf("%s must advertise a closed argument schema", tool.Name)
		}
	}
}

func TestMCPOpenCheapProxyPrompt(t *testing.T) {
	for _, prompt := range mcpPrompts() {
		if prompt.Name != "open-cheap-proxy" {
			continue
		}
		items, err := prompt.Handler(t.Context(), map[string]string{"budget": "0.12", "ttl": "45m"})
		if err != nil || len(items) != 1 {
			t.Fatalf("prompt = %#v, err = %v", items, err)
		}
		text := items[0].Text
		if strings.Contains(text, "data.recommended") || !strings.Contains(text, "recommended") {
			t.Errorf("expected unwrapped plan result: %s", text)
		}
		if strings.Count(text, "max_hourly=0.12") != 2 || !strings.Contains(text, "ttl=45m") {
			t.Errorf("expected budget and TTL: %s", text)
		}
		remaining := text
		for _, step := range []string{"plan", "up", "check", "exit_ip", "down", "confirmed=true"} {
			_, rest, found := strings.Cut(remaining, step)
			if !found {
				t.Fatalf("expected %q in workflow order: %s", step, text)
			}
			remaining = rest
		}
		return
	}
	t.Fatal("missing open-cheap-proxy prompt")
}

func TestMCPPrintConfigRejectsBlankClient(t *testing.T) {
	for _, args := range [][]string{
		{"--print-config", ""}, {"--print-config", " \t"}, {"--print-config="}, {"--print-config= "}, {"--print-config"},
	} {
		var output bytes.Buffer
		code := Run(append([]string{"mcp", "--json"}, args...), &output, io.Discard)
		if code != 2 {
			t.Errorf("%q: exit = %d, output = %s", args, code, output.String())
			continue
		}
		response := decodePayload(t, output.Bytes())
		if response.Error == nil || response.Error.Code != "ARGUMENT_INVALID" {
			t.Errorf("%q: %s", args, output.String())
		}
	}
}
