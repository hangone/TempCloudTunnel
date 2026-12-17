package mcp_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hangone/TempCloudTunnel/internal/app"
)

// withStdin 把进程 os.Stdin 临时替换为给定管道读端，测试结束后恢复。
func withStdin(t *testing.T, read *os.File) {
	t.Helper()
	original := os.Stdin
	os.Stdin = read
	t.Cleanup(func() { os.Stdin = original })
}

// runMCP 启动 tct mcp，逐条发送请求并读回响应。
func startMCP(t *testing.T, args ...string) (send func(string), read func() map[string]any, stop func()) {
	t.Helper()
	inReader, inWriter, err := os.Pipe()
	if err != nil {
		t.Fatalf("创建输入管道失败: %v", err)
	}
	outReader, outWriter, err := os.Pipe()
	if err != nil {
		t.Fatalf("创建输出管道失败: %v", err)
	}
	withStdin(t, inReader)

	runArgs := append([]string{"mcp"}, args...)
	done := make(chan int, 1)
	go func() {
		done <- app.Run(runArgs, outWriter, io.Discard)
		_ = outWriter.Close()
	}()

	lines := make(chan string, 16)
	go func() {
		reader := bufio.NewReader(outReader)
		for {
			line, readErr := reader.ReadString('\n')
			if len(line) > 0 {
				lines <- line
			}
			if readErr != nil {
				return
			}
		}
	}()

	send = func(payload string) {
		if _, writeErr := io.WriteString(inWriter, payload+"\n"); writeErr != nil {
			t.Fatalf("写入请求失败: %v", writeErr)
		}
	}
	read = func() map[string]any {
		select {
		case line := <-lines:
			var resp map[string]any
			if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &resp); err != nil {
				t.Fatalf("响应不是合法 JSON: %v\n%s", err, line)
			}
			return resp
		case <-time.After(5 * time.Second):
			t.Fatal("等待 MCP 响应超时")
			return nil
		}
	}
	stop = func() {
		_ = inWriter.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
		_ = outReader.Close()
	}
	return send, read, stop
}

func TestMCPAppSmokeInteractive(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TCT_STATE_DIR", filepath.Join(root, "state"))
	t.Setenv("TCT_CONFIG", filepath.Join(root, "config.json"))
	t.Setenv("TCT_CRED", filepath.Join(root, "credentials.json"))
	t.Setenv("TENCENTCLOUD_SECRET_ID", "")
	t.Setenv("TENCENTCLOUD_SECRET_KEY", "")

	send, read, stop := startMCP(t, "--state-dir", filepath.Join(root, "state"))
	defer stop()

	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	init := read()
	result, ok := init["result"].(map[string]any)
	if !ok {
		t.Fatalf("initialize 无 result: %+v", init)
	}
	if result["protocolVersion"] != "2025-06-18" {
		t.Fatalf("协议版本不符: %+v", result["protocolVersion"])
	}
	instructions, _ := result["instructions"].(string)
	if !strings.Contains(instructions, "check") {
		t.Fatalf("instructions 未提及 check 工具: %q", instructions)
	}

	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)

	send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	list := read()
	listResult, _ := list["result"].(map[string]any)
	rawTools, _ := listResult["tools"].([]any)
	names := make(map[string]bool, len(rawTools))
	for _, item := range rawTools {
		tool, _ := item.(map[string]any)
		if name, ok := tool["name"].(string); ok {
			names[name] = true
		}
	}
	want := []string{"quickstart", "plan", "up", "status", "check", "exec", "logs", "doctor", "regions", "list", "stop", "restart", "down", "terminate", "reap"}
	if len(names) != len(want) {
		t.Fatalf("工具数量 = %d，期望 %d：%v", len(names), len(want), names)
	}
	for _, name := range want {
		if !names[name] {
			t.Fatalf("缺少工具 %s：%v", name, names)
		}
	}

	send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"status","arguments":{}}}`)
	status := read()
	statusResult, ok := status["result"].(map[string]any)
	if !ok {
		t.Fatalf("status 调用失败: %+v", status)
	}
	if _, hasError := statusResult["isError"]; hasError {
		content, _ := statusResult["content"].([]any)
		t.Fatalf("无状态目录时 status 应可用，得到错误：%+v", content)
	}
	if content, _ := statusResult["content"].([]any); len(content) == 0 {
		t.Fatal("status 未返回内容")
	}

	send(`{"jsonrpc":"2.0","id":4,"method":"prompts/get","params":{"name":"open-cheap-proxy","arguments":{}}}`)
	prompt := read()
	promptResult, ok := prompt["result"].(map[string]any)
	if !ok {
		t.Fatalf("prompts/get 失败: %+v", prompt)
	}
	if msgs, _ := promptResult["messages"].([]any); len(msgs) != 1 {
		t.Fatalf("open-cheap-proxy 消息数量不符: %+v", promptResult)
	}
}

func TestMCPAppHelpAndPrintConfig(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := app.Run([]string{"mcp", "--help"}, &stdout, &stderr); code != 0 {
		t.Fatalf("tct mcp --help 退出码 = %d", code)
	}
	if !strings.Contains(stdout.String(), "tct mcp") {
		t.Fatalf("帮助输出缺少命令标题：%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := app.Run([]string{"--text", "mcp", "--print-config", "codex"}, &stdout, &stderr); code != 0 {
		t.Fatalf("--print-config codex 退出码 = %d，stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "[mcp_servers.tct]") {
		t.Fatalf("codex 配置缺少表头：%s", stdout.String())
	}
}

func TestMCPAppSmokeResourcesAndPrompts(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TCT_STATE_DIR", filepath.Join(root, "state"))
	t.Setenv("TCT_CONFIG", filepath.Join(root, "config.json"))
	t.Setenv("TCT_CRED", filepath.Join(root, "credentials.json"))
	t.Setenv("TENCENTCLOUD_SECRET_ID", "")
	t.Setenv("TENCENTCLOUD_SECRET_KEY", "")

	send, read, stop := startMCP(t, "--state-dir", filepath.Join(root, "state"))
	defer stop()
	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	_ = read()
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)

	send(`{"jsonrpc":"2.0","id":2,"method":"resources/list"}`)
	list := read()
	result, _ := list["result"].(map[string]any)
	resources, _ := result["resources"].([]any)
	uris := map[string]bool{}
	for _, item := range resources {
		resource, _ := item.(map[string]any)
		if uri, ok := resource["uri"].(string); ok {
			uris[uri] = true
		}
	}
	for _, uri := range []string{"tct://status", "tct://commands", "tct://state", "tct://skill"} {
		if !uris[uri] {
			t.Fatalf("资源列表缺少 %s：%v", uri, uris)
		}
	}

	send(`{"jsonrpc":"2.0","id":3,"method":"resources/read","params":{"uri":"tct://state"}}`)
	stateResponse := read()
	stateResult, _ := stateResponse["result"].(map[string]any)
	contents, _ := stateResult["contents"].([]any)
	if len(contents) != 1 {
		t.Fatalf("tct://state 内容数量 = %d", len(contents))
	}
	content, _ := contents[0].(map[string]any)
	if content["uri"] != "tct://state" || strings.TrimSpace(asStringForTest(content["text"])) != "null" {
		t.Fatalf("tct://state 内容 = %#v", content)
	}

	send(`{"jsonrpc":"2.0","id":4,"method":"prompts/list"}`)
	promptsResponse := read()
	promptsResult, _ := promptsResponse["result"].(map[string]any)
	prompts, _ := promptsResult["prompts"].([]any)
	names := map[string]bool{}
	for _, item := range prompts {
		prompt, _ := item.(map[string]any)
		if name, ok := prompt["name"].(string); ok {
			names[name] = true
		}
	}
	if !names["open-cheap-proxy"] || !names["diagnose-proxy"] {
		t.Fatalf("提示词列表 = %v", names)
	}

	send(`{"jsonrpc":"2.0","id":5,"method":"prompts/get","params":{"name":"diagnose-proxy","arguments":{}}}`)
	diagnose := read()
	diagnoseResult, _ := diagnose["result"].(map[string]any)
	messages, _ := diagnoseResult["messages"].([]any)
	if len(messages) != 1 {
		t.Fatalf("diagnose-proxy 消息数量 = %d", len(messages))
	}
	message, _ := messages[0].(map[string]any)
	messageContent, _ := message["content"].(map[string]any)
	text, _ := messageContent["text"].(string)
	if !strings.Contains(text, "stop") || !strings.Contains(text, "restart") || !strings.Contains(text, "down") || !strings.Contains(text, "confirmed=true") {
		t.Fatalf("diagnose-proxy 指引 = %q", text)
	}
}

func asStringForTest(value any) string {
	text, _ := value.(string)
	return text
}
