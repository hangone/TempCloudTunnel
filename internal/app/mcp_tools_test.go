package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hangone/TempCloudTunnel/internal/mcp"
)

func boolPtr(value bool) *bool {
	return &value
}

func TestMCPToolSchemasIncludeFullCommandSet(t *testing.T) {
	tools := map[string]mcp.Tool{}
	for _, tool := range mcpTools(defaultOptions()) {
		tools[tool.Name] = tool
	}
	for _, name := range []string{"quickstart", "plan", "up", "status", "check", "exec", "logs", "doctor", "regions", "list", "stop", "restart", "down", "terminate", "reap"} {
		if _, ok := tools[name]; !ok {
			t.Fatalf("MCP 工具缺少 %s", name)
		}
	}
	upProperties, _ := tools["up"].InputSchema["properties"].(map[string]any)
	for _, field := range []string{"ssh_source", "security_group_id", "ssh_user", "ssh_port", "ssh_bind_address", "accept_new_host_key", "dry_run"} {
		if _, ok := upProperties[field]; !ok {
			t.Fatalf("up 缺少参数 %s", field)
		}
	}
	required, _ := tools["terminate"].InputSchema["required"].([]string)
	if strings.Join(required, ",") != "region,instance_id,confirmed" {
		t.Fatalf("terminate 必填参数 = %v", required)
	}
	reapProperties, _ := tools["reap"].InputSchema["properties"].(map[string]any)
	if _, ok := reapProperties["dry_run"]; !ok {
		t.Fatal("reap 缺少 dry_run 参数")
	}
}

func TestMCPTerminateRequiresConfirmation(t *testing.T) {
	isolationEnv(t)
	_, err := callMCPTool(context.Background(), defaultOptions(), "terminate", mcpToolArgs{
		Region:     "ap-guangzhou",
		InstanceID: "ins-test",
	})
	requireAppCode(t, err, "CONFIRMATION_REQUIRED")
	_, err = callMCPTool(context.Background(), defaultOptions(), "terminate", mcpToolArgs{Confirmed: true})
	requireAppCode(t, err, "ARGUMENT_INVALID")
}

func TestMCPNewToolArgumentsMapToOptions(t *testing.T) {
	options := defaultOptions()
	up := mcpToolArgs{
		Region:           "ap-guangzhou",
		ImageID:          "img-custom",
		SSHSource:        "203.0.113.0/24",
		SecurityGroupID:  "sg-custom",
		SSHUser:          "root",
		SSHPort:          intPtr(2222),
		SSHBindAddress:   "192.0.2.10",
		AcceptNewHostKey: boolPtr(false),
		DryRun:           true,
		ListenHost:       "127.0.0.1",
		ListenPort:       intPtr(1080),
		Name:             "custom",
		TTL:              "1h",
		Bandwidth:        intPtr(20),
		WaitTimeout:      "5m",
	}
	if err := up.apply("up", &options); err != nil {
		t.Fatalf("up 参数应用失败：%v", err)
	}
	if options.SSHSource != "203.0.113.0/24" || options.SecurityGroupID != "sg-custom" ||
		options.SSHUser != "root" || options.SSHPort != 2222 || options.SSHBindAddress != "192.0.2.10" ||
		options.AcceptNewHostKey || !options.DryRun || options.Name != "custom" || options.TTL != "1h" ||
		options.Bandwidth != 20 || options.WaitTimeout.String() != "5m0s" {
		t.Fatalf("up 参数映射 = %+v", options)
	}

	options = defaultOptions()
	if err := (mcpToolArgs{
		ListenPort:     intPtr(1081),
		SSHBindAddress: "192.0.2.11",
	}).apply("restart", &options); err != nil {
		t.Fatalf("restart 参数应用失败：%v", err)
	}
	if options.ListenPort != 1081 || options.SSHBindAddress != "192.0.2.11" {
		t.Fatalf("restart 参数映射 = %+v", options)
	}

	options = defaultOptions()
	if err := (mcpToolArgs{DryRun: true}).apply("reap", &options); err != nil {
		t.Fatalf("reap 参数应用失败：%v", err)
	}
	if !options.ReapDryRun {
		t.Fatal("reap dry_run 未映射到 ReapDryRun")
	}

	options = defaultOptions()
	if err := (mcpToolArgs{}).apply("stop", &options); err != nil {
		t.Fatalf("stop 参数应用失败：%v", err)
	}
}

func TestMCPTerminateHandlerReturnsErrorPayload(t *testing.T) {
	isolationEnv(t)
	tool := findMCPTool(t, mcpTools(defaultOptions()), "terminate")
	result, err := tool.Handler(context.Background(), json.RawMessage(`{"region":"ap-guangzhou","instance_id":"ins-test"}`))
	if err != nil {
		t.Fatalf("terminate 返回协议错误：%v", err)
	}
	if !result.IsError || len(result.Content) != 1 || !strings.Contains(result.Content[0].Text, "CONFIRMATION_REQUIRED") {
		t.Fatalf("terminate 未确认结果 = %#v", result)
	}
}
