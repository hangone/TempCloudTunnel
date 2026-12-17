package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int            `json:"code"`
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	} `json:"error"`
}

func testServer() *Server {
	return &Server{
		Name:         "tct",
		Title:        "TempCloudTunnel",
		Version:      "9.9.9",
		Instructions: "先调用 tunnel_create 再调用 tunnel_proxy。",
		Tools: []Tool{
			{
				Name:        "echo",
				Title:       "回显",
				Description: "原样返回输入",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"text": map[string]any{"type": "string"},
					},
				},
				Annotations: map[string]any{"readOnlyHint": true},
				Handler: func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
					var in struct {
						Text string `json:"text"`
					}
					if err := json.Unmarshal(args, &in); err != nil {
						return ToolResult{}, err
					}
					return ToolResult{
						Content: []Content{{Type: "text", Text: in.Text}},
					}, nil
				},
			},
			{
				Name:        "boom",
				Description: "总是失败",
				Handler: func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
					return ToolResult{}, errors.New("模拟故障")
				},
			},
		},
		Resources: []Resource{
			{
				URI:         "tct://status",
				Name:        "status",
				Description: "运行状态",
				MIMEType:    "application/json",
				Handler: func(ctx context.Context) (string, error) {
					return `{"ok":true}`, nil
				},
			},
		},
		Prompts: []Prompt{
			{
				Name:        "start-tunnel",
				Description: "生成开站指令",
				Arguments: []PromptArgument{
					{Name: "region", Description: "地域", Required: true},
				},
				Handler: func(ctx context.Context, args map[string]string) ([]Content, error) {
					return []Content{{Type: "text", Text: "在 " + args["region"] + " 开站"}}, nil
				},
			},
		},
	}
}

func expectedResponseCount(t *testing.T, server *Server, input string) int {
	t.Helper()
	dry := &session{Server: server, initialized: !server.RequireInitialization}
	canceled := make(map[string]bool)
	reader := newMessageReader(strings.NewReader(input))
	count := 0
	for {
		data, err := reader.next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("测试输入解析失败: %v", err)
		}
		request, problem := dry.parseRequest(data)
		if problem != nil {
			count++
			continue
		}
		if request.ID == nil {
			continue
		}
		count++
		if request.Method == "initialize" {
			dry.initialized = true
		}
		if handlers[request.Method] != nil {
			key := request.key
			if key == "" {
				key = canonicalIDKey(request.ID)
			}
			dry.active.Store(key, context.CancelFunc(func() { canceled[key] = true }))
		}
	}
	return count - len(canceled)
}

// run 保持输入打开直到收到全部响应，再关闭输入并返回解析后的响应列表。
func run(t *testing.T, server *Server, input string) []rpcResponse {
	t.Helper()
	if !strings.HasSuffix(input, "\n") {
		input += "\n"
	}
	expected := expectedResponseCount(t, server, input)
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := Serve(context.Background(), inReader, outWriter, server)
		_ = outWriter.Close()
		done <- err
	}()
	lines := make(chan []byte, 256)
	go func() {
		defer close(lines)
		reader := bufio.NewReader(outReader)
		for {
			line, err := reader.ReadBytes('\n')
			if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
				lines <- append([]byte(nil), trimmed...)
			}
			if err != nil {
				return
			}
		}
	}()
	if _, err := io.WriteString(inWriter, input); err != nil {
		_ = inWriter.Close()
		t.Fatalf("写入请求失败: %v", err)
	}
	collected := make([][]byte, 0, expected)
	for len(collected) < expected {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatalf("期望 %d 条响应，仅收到 %d 条", expected, len(collected))
			}
			collected = append(collected, line)
		case <-time.After(2 * time.Second):
			t.Fatalf("等待第 %d 条响应超时，已收到 %d 条", len(collected)+1, len(collected))
		}
	}
	_ = inWriter.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve 返回错误: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("输入关闭后 Serve 未退出")
	}
	for line := range lines {
		collected = append(collected, line)
	}
	_ = outReader.Close()
	return parseResponses(t, bytes.Join(collected, []byte{'\n'}))
}

func parseResponses(t *testing.T, data []byte) []rpcResponse {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	responses := make([]rpcResponse, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var resp rpcResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("响应不是合法 JSON: %v\n%s", err, line)
		}
		if resp.JSONRPC != "2.0" {
			t.Fatalf("jsonrpc 字段为 %q", resp.JSONRPC)
		}
		responses = append(responses, resp)
	}
	sort.SliceStable(responses, func(left, right int) bool {
		return compareResponseIDs(responses[left].ID, responses[right].ID) < 0
	})
	return responses
}

func compareResponseIDs(left, right json.RawMessage) int {
	leftNull := len(left) == 0 || bytes.Equal(left, []byte("null"))
	rightNull := len(right) == 0 || bytes.Equal(right, []byte("null"))
	if leftNull && rightNull {
		return 0
	}
	if leftNull {
		return -1
	}
	if rightNull {
		return 1
	}
	return compareRawIDs(left, right)
}

func compareRawIDs(left, right json.RawMessage) int {
	leftValue, leftErr := strconv.ParseInt(string(left), 10, 64)
	rightValue, rightErr := strconv.ParseInt(string(right), 10, 64)
	if leftErr == nil && rightErr == nil {
		switch {
		case leftValue < rightValue:
			return -1
		case leftValue > rightValue:
			return 1
		default:
			return 0
		}
	}
	return bytes.Compare(left, right)
}

func lineRequest(id int, method string, params string) string {
	if params == "" {
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q}`+"\n", id, method)
	}
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q,"params":%s}`+"\n", id, method, params)
}

func decodeResult[T any](t *testing.T, resp rpcResponse) T {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("意外的错误响应: %d %s", resp.Error.Code, resp.Error.Message)
	}
	var value T
	if err := json.Unmarshal(resp.Result, &value); err != nil {
		t.Fatalf("解析 result 失败: %v\n%s", err, resp.Result)
	}
	return value
}

func TestInitializeHandshake(t *testing.T) {
	input := lineRequest(1, "initialize", `{"protocolVersion":"2025-03-26","clientInfo":{"name":"test","version":"1"}}`) +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n"
	responses := run(t, testServer(), input)
	if len(responses) != 1 {
		t.Fatalf("期望 1 条响应，得到 %d 条", len(responses))
	}
	got := decodeResult[struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    map[string]struct {
			ListChanged bool `json:"listChanged"`
		} `json:"capabilities"`
		ServerInfo struct {
			Name    string `json:"name"`
			Title   string `json:"title"`
			Version string `json:"version"`
		} `json:"serverInfo"`
		Instructions string `json:"instructions"`
	}](t, responses[0])
	if got.ProtocolVersion != "2025-03-26" {
		t.Fatalf("protocolVersion 未回显: %q", got.ProtocolVersion)
	}
	for _, capability := range []string{"tools", "resources", "prompts"} {
		entry, ok := got.Capabilities[capability]
		if !ok {
			t.Fatalf("缺少能力 %s", capability)
		}
		if entry.ListChanged {
			t.Fatalf("能力 %s 的 listChanged 应为 false", capability)
		}
	}
	if _, ok := got.Capabilities["logging"]; ok {
		t.Fatal("未实现日志推送，不应声明 logging 能力")
	}
	if got.ServerInfo.Name != "tct" || got.ServerInfo.Title != "TempCloudTunnel" || got.ServerInfo.Version != "9.9.9" {
		t.Fatalf("serverInfo 不符: %+v", got.ServerInfo)
	}
	if got.Instructions == "" {
		t.Fatal("缺少 instructions")
	}
}

func TestServerCanRequireInitialization(t *testing.T) {
	server := testServer()
	server.RequireInitialization = true
	responses := run(t, server, lineRequest(1, "tools/list", ""))
	if len(responses) != 1 || responses[0].Error == nil || responses[0].Error.Code != codeNotInitialized {
		t.Fatalf("未初始化请求应返回 -32003: %+v", responses)
	}

	responses = run(t, server, lineRequest(1, "initialize", `{}`)+lineRequest(2, "tools/list", ""))
	if len(responses) != 2 || responses[1].Error != nil {
		t.Fatalf("初始化后的请求应成功: %+v", responses)
	}
}

func TestInitializeDefaultProtocolVersion(t *testing.T) {
	responses := run(t, testServer(), lineRequest(1, "initialize", `{}`))
	got := decodeResult[struct {
		ProtocolVersion string `json:"protocolVersion"`
	}](t, responses[0])
	if got.ProtocolVersion != defaultProtocolVersion {
		t.Fatalf("默认协议版本为 %q", got.ProtocolVersion)
	}
}

func TestToolsListAndCall(t *testing.T) {
	input := lineRequest(1, "tools/list", "") +
		lineRequest(2, "tools/call", `{"name":"echo","arguments":{"text":"你好"}}`) +
		lineRequest(3, "tools/call", `{"name":"echo"}`) +
		lineRequest(4, "tools/call", `{"name":"boom"}`) +
		lineRequest(5, "tools/call", `{"name":"missing"}`)
	responses := run(t, testServer(), input)
	if len(responses) != 5 {
		t.Fatalf("期望 5 条响应，得到 %d 条", len(responses))
	}

	list := decodeResult[struct {
		Tools []struct {
			Name        string         `json:"name"`
			Title       string         `json:"title"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"inputSchema"`
			Annotations map[string]any `json:"annotations"`
		} `json:"tools"`
	}](t, responses[0])
	if len(list.Tools) != 2 {
		t.Fatalf("工具数量为 %d", len(list.Tools))
	}
	if list.Tools[0].Title != "回显" || list.Tools[0].Annotations["readOnlyHint"] != true {
		t.Fatalf("工具元信息不符: %+v", list.Tools[0])
	}
	if schema := list.Tools[1].InputSchema; schema["type"] != "object" {
		t.Fatalf("空输入 schema 未补全: %+v", schema)
	}

	call := decodeResult[ToolResult](t, responses[1])
	if call.IsError || len(call.Content) != 1 || call.Content[0].Text != "你好" {
		t.Fatalf("工具结果不符: %+v", call)
	}

	noArgs := decodeResult[ToolResult](t, responses[2])
	if noArgs.IsError || noArgs.Content[0].Text != "" {
		t.Fatalf("缺省参数执行结果不符: %+v", noArgs)
	}

	nullResponse := run(t, testServer(), lineRequest(1, "tools/call", `{"name":"echo","arguments":null}`))
	nullArgs := decodeResult[ToolResult](t, nullResponse[0])
	if nullArgs.IsError || nullArgs.Content[0].Text != "" {
		t.Fatalf("null 参数应按 {} 处理: %+v", nullArgs)
	}

	failure := decodeResult[ToolResult](t, responses[3])
	if !failure.IsError || !strings.Contains(failure.Content[0].Text, "模拟故障") {
		t.Fatalf("工具错误未转为 isError: %+v", failure)
	}

	if responses[4].Error == nil || responses[4].Error.Code != codeInvalidParams {
		t.Fatalf("未知工具应返回 -32602: %+v", responses[4])
	}
}

func TestResources(t *testing.T) {
	input := lineRequest(1, "resources/list", "") +
		lineRequest(2, "resources/read", `{"uri":"tct://status"}`) +
		lineRequest(3, "resources/read", `{"uri":"tct://missing"}`)
	responses := run(t, testServer(), input)

	list := decodeResult[struct {
		Resources []resourceDescriptor `json:"resources"`
	}](t, responses[0])
	if len(list.Resources) != 1 || list.Resources[0].MIMEType != "application/json" {
		t.Fatalf("资源列表不符: %+v", list.Resources)
	}

	read := decodeResult[struct {
		Contents []Content `json:"contents"`
	}](t, responses[1])
	if len(read.Contents) != 1 || read.Contents[0].Text != `{"ok":true}` || read.Contents[0].URI != "tct://status" {
		t.Fatalf("资源读取不符: %+v", read.Contents)
	}
	if read.Contents[0].MIMEType != "application/json" {
		t.Fatalf("资源 MIME 不符: %+v", read.Contents[0])
	}
	var raw struct {
		Contents []map[string]json.RawMessage `json:"contents"`
	}
	if err := json.Unmarshal(responses[1].Result, &raw); err != nil {
		t.Fatalf("解析资源原始结果失败: %v", err)
	}
	for _, field := range []string{"uri", "mimeType", "text"} {
		if _, ok := raw.Contents[0][field]; !ok {
			t.Fatalf("资源内容缺少字段 %s: %s", field, responses[1].Result)
		}
	}
	if _, ok := raw.Contents[0]["type"]; ok {
		t.Fatalf("资源内容不应包含 type 字段: %s", responses[1].Result)
	}
	if responses[2].Error == nil || responses[2].Error.Code != codeResourceNotFound {
		t.Fatalf("未知资源应返回 -32002: %+v", responses[2])
	}
}

func TestInitializeUnknownProtocolVersionFallsBack(t *testing.T) {
	responses := run(t, testServer(), lineRequest(1, "initialize", `{"protocolVersion":"2099-01-01"}`))
	got := decodeResult[struct {
		ProtocolVersion string `json:"protocolVersion"`
	}](t, responses[0])
	if got.ProtocolVersion != defaultProtocolVersion {
		t.Fatalf("未知协议版本应回退为 %q，得到 %q", defaultProtocolVersion, got.ProtocolVersion)
	}
}

func TestInitializeProtocolVersionNegotiation(t *testing.T) {
	cases := []struct {
		requested string
		want      string
	}{
		{"2024-11-05", "2024-11-05"},
		{"2025-03-26", "2025-03-26"},
		{"2025-06-18", "2025-06-18"},
		{"2099-01-01", defaultProtocolVersion},
	}
	for _, test := range cases {
		t.Run(test.requested, func(t *testing.T) {
			responses := run(t, testServer(), lineRequest(1, "initialize", `{"protocolVersion":"`+test.requested+`"}`))
			if len(responses) != 1 {
				t.Fatalf("期望 1 条响应，得到 %d 条", len(responses))
			}
			got := decodeResult[struct {
				ProtocolVersion string `json:"protocolVersion"`
			}](t, responses[0])
			if got.ProtocolVersion != test.want {
				t.Fatalf("请求 %q 返回协议版本 %q，期望 %q", test.requested, got.ProtocolVersion, test.want)
			}
		})
	}
}

func TestPrompts(t *testing.T) {
	input := lineRequest(1, "prompts/list", "") +
		lineRequest(2, "prompts/get", `{"name":"start-tunnel","arguments":{"region":"ap-guangzhou"}}`) +
		lineRequest(3, "prompts/get", `{"name":"start-tunnel"}`)
	responses := run(t, testServer(), input)

	list := decodeResult[struct {
		Prompts []promptDescriptor `json:"prompts"`
	}](t, responses[0])
	if len(list.Prompts) != 1 || len(list.Prompts[0].Arguments) != 1 || !list.Prompts[0].Arguments[0].Required {
		t.Fatalf("提示词列表不符: %+v", list.Prompts)
	}

	got := decodeResult[map[string]any](t, responses[1])
	if got["description"] != "生成开站指令" {
		t.Fatalf("提示词描述不符: %+v", got)
	}
	rawMsgs, ok := got[keyMessages].([]any)
	if !ok || len(rawMsgs) != 1 {
		t.Fatalf("提示词消息不符: %+v", got)
	}
	msg := rawMsgs[0].(map[string]any)
	if msg["role"] != "user" {
		t.Fatalf("消息角色不符: %+v", msg)
	}
	content := msg["content"].(map[string]any)
	if content["type"] != "text" || content["text"] != "在 ap-guangzhou 开站" {
		t.Fatalf("消息内容不符: %+v", content)
	}

	if responses[2].Error == nil || responses[2].Error.Code != codeInvalidParams {
		t.Fatalf("缺必需参数应返回 -32602: %+v", responses[2])
	}
}

func TestPromptWireKeyIsMessages(t *testing.T) {
	responses := run(t, testServer(), lineRequest(1, "prompts/get", `{"name":"start-tunnel","arguments":{"region":"x"}}`))
	if !bytes.Contains(responses[0].Result, []byte(`"messages":[{"role":"user"`)) {
		t.Fatalf("messages 字段的线上格式不符: %s", responses[0].Result)
	}
}

func TestContentLengthInput(t *testing.T) {
	payloads := []string{
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo","arguments":{"text":"header"}}}`,
	}
	var input bytes.Buffer
	for _, payload := range payloads {
		fmt.Fprintf(&input, "Content-Length: %d\r\n\r\n%s", len(payload), payload)
	}
	responses := run(t, testServer(), input.String())
	if len(responses) != 2 {
		t.Fatalf("期望 2 条响应，得到 %d 条", len(responses))
	}
	if string(responses[0].Result) != "{}" {
		t.Fatalf("ping 结果不符: %s", responses[0].Result)
	}
	call := decodeResult[ToolResult](t, responses[1])
	if call.Content[0].Text != "header" {
		t.Fatalf("Content-Length 输入解析失败: %+v", call)
	}
}

func TestLineInput(t *testing.T) {
	input := lineRequest(1, "ping", "") +
		"\n" +
		lineRequest(2, "ping", "")
	responses := run(t, testServer(), input)
	if len(responses) != 2 {
		t.Fatalf("空行应被跳过，得到 %d 条响应", len(responses))
	}
}

func TestRecoversAfterInvalidJSON(t *testing.T) {
	input := "{not json}\n" +
		lineRequest(2, "ping", "")
	responses := run(t, testServer(), input)
	if len(responses) != 2 {
		t.Fatalf("期望 2 条响应，得到 %d 条", len(responses))
	}
	if responses[0].Error == nil || responses[0].Error.Code != codeParseError {
		t.Fatalf("非法 JSON 应返回 -32700: %+v", responses[0])
	}
	if string(responses[1].Result) != "{}" {
		t.Fatalf("后续请求未被处理: %s", responses[1].Result)
	}
}

func TestInvalidRequestAndUnknownMethod(t *testing.T) {
	input := "[]\n" +
		`{"jsonrpc":"2.0","id":2}` + "\n" +
		`{"jsonrpc":"2.0","id":3,"method":"tools/nope"}` + "\n"
	responses := run(t, testServer(), input)
	if len(responses) != 3 {
		t.Fatalf("期望 3 条响应，得到 %d 条", len(responses))
	}
	if responses[0].Error == nil || responses[0].Error.Code != codeInvalidRequest {
		t.Fatalf("非对象请求应返回 -32600: %+v", responses[0])
	}
	if responses[1].Error == nil || responses[1].Error.Code != codeInvalidRequest {
		t.Fatalf("缺 method 应返回 -32600: %+v", responses[1])
	}
	if responses[2].Error == nil || responses[2].Error.Code != codeMethodNotFound {
		t.Fatalf("未知方法应返回 -32601: %+v", responses[2])
	}
}

func TestNotificationHasNoResponse(t *testing.T) {
	input := `{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		lineRequest(2, "ping", "")
	responses := run(t, testServer(), input)
	if len(responses) != 1 {
		t.Fatalf("通知不应产生响应，得到 %d 条", len(responses))
	}
	if string(responses[0].ID) != "2" {
		t.Fatalf("响应 ID 不符: %s", responses[0].ID)
	}
}

func TestNotificationWithIDGetsErrorResponse(t *testing.T) {
	input := `{"jsonrpc":"2.0","id":9,"method":"notifications/progress"}` + "\n"
	responses := run(t, testServer(), input)
	if len(responses) != 1 {
		t.Fatalf("带 id 的通知应产生 1 条错误响应，得到 %d 条", len(responses))
	}
	if responses[0].Error == nil || responses[0].Error.Code != codeInvalidRequest {
		t.Fatalf("带 id 的通知应返回 -32600: %+v", responses[0])
	}
}

func TestRequestWithoutJSONRPCGetsErrorResponse(t *testing.T) {
	input := `{"id":1,"method":"ping"}` + "\n"
	responses := run(t, testServer(), input)
	if len(responses) != 1 {
		t.Fatalf("缺少 jsonrpc 应产生 1 条错误响应，得到 %d 条", len(responses))
	}
	if responses[0].Error == nil || responses[0].Error.Code != codeInvalidRequest {
		t.Fatalf("缺少 jsonrpc 应返回 -32600: %+v", responses[0])
	}
}

func TestDuplicateActiveRequestIDGetsErrorResponse(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	server := &Server{
		Name: "tct",
		Tools: []Tool{{
			Name: "slow",
			Handler: func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
				close(started)
				<-release
				return ToolResult{Content: []Content{{Type: "text", Text: "done"}}}, nil
			},
		}},
	}
	pr, pw := io.Pipe()
	outReader, outWriter := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- Serve(context.Background(), pr, outWriter, server)
	}()

	if _, err := io.WriteString(pw, lineRequest(1, "tools/call", `{"name":"slow"}`)); err != nil {
		t.Fatalf("写入首个请求失败: %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("首个请求未开始执行")
	}
	if _, err := io.WriteString(pw, lineRequest(1, "tools/call", `{"name":"slow"}`)); err != nil {
		t.Fatalf("写入重复请求失败: %v", err)
	}

	reader := bufio.NewReader(outReader)
	line, err := readLineWithTimeout(reader, 2*time.Second)
	if err != nil {
		t.Fatalf("读取重复 ID 响应失败: %v", err)
	}
	var response rpcResponse
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &response); err != nil {
		t.Fatalf("响应不是合法 JSON: %v\n%s", err, line)
	}
	if response.Error == nil || response.Error.Code != codeInvalidRequestID {
		t.Fatalf("重复 ID 应返回 -32600: %+v", response)
	}

	close(release)
	line, err = readLineWithTimeout(reader, 2*time.Second)
	if err != nil {
		t.Fatalf("读取首个请求响应失败: %v", err)
	}
	var firstResponse rpcResponse
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &firstResponse); err != nil {
		t.Fatalf("首个请求响应不是合法 JSON: %v\n%s", err, line)
	}
	if firstResponse.Error != nil {
		t.Fatalf("首个请求不应失败: %+v", firstResponse)
	}

	_ = pw.Close()
	select {
	case serveErr := <-done:
		if serveErr != nil {
			t.Fatalf("Serve 返回错误: %v", serveErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve 未退出")
	}
}

func TestSlowToolCanBeCancelledWhileOtherRequestsContinue(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})
	server := &Server{
		Name: "tct",
		Tools: []Tool{
			{
				Name: "slow",
				Handler: func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
					close(started)
					<-ctx.Done()
					close(cancelled)
					return ToolResult{}, ctx.Err()
				},
			},
			{
				Name: "fast",
				Handler: func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
					return ToolResult{Content: []Content{{Type: "text", Text: "fast"}}}, nil
				},
			},
		},
	}
	pr, pw := io.Pipe()
	outReader, outWriter := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- Serve(context.Background(), pr, outWriter, server)
	}()

	if _, err := io.WriteString(pw, lineRequest(1, "tools/call", `{"name":"slow"}`)); err != nil {
		t.Fatalf("写入慢请求失败: %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("慢工具未开始执行")
	}
	if _, err := io.WriteString(pw, lineRequest(2, "tools/call", `{"name":"fast"}`)); err != nil {
		t.Fatalf("写入快请求失败: %v", err)
	}
	if _, err := io.WriteString(pw, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`+"\n"); err != nil {
		t.Fatalf("写入取消通知失败: %v", err)
	}
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("慢工具未收到取消")
	}

	reader := bufio.NewReader(outReader)
	line, err := readLineWithTimeout(reader, 2*time.Second)
	if err != nil {
		t.Fatalf("读取响应失败: %v", err)
	}
	var response rpcResponse
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &response); err != nil {
		t.Fatalf("响应不是合法 JSON: %v\n%s", err, line)
	}
	if string(response.ID) != "2" {
		t.Fatalf("取消请求后只应收到快请求响应，得到 %+v", response)
	}
	result := decodeResult[ToolResult](t, response)
	if len(result.Content) != 1 || result.Content[0].Text != "fast" {
		t.Fatalf("快请求结果不符: %+v", result)
	}

	_ = pw.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve 返回错误: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("输入关闭后 Serve 未等待请求收尾")
	}
	if extra, err := readLineWithTimeout(reader, 100*time.Millisecond); err == nil {
		t.Fatalf("取消的请求不应写响应，收到: %s", extra)
	}
	_ = outReader.Close()
}

func readLineWithTimeout(reader *bufio.Reader, timeout time.Duration) (string, error) {
	type lineResult struct {
		line string
		err  error
	}
	result := make(chan lineResult, 1)
	go func() {
		line, err := reader.ReadString('\n')
		result <- lineResult{line: line, err: err}
	}()
	select {
	case value := <-result:
		return value.line, value.err
	case <-time.After(timeout):
		return "", errors.New("读取超时")
	}
}

func TestLargeIntegerIDIsPreserved(t *testing.T) {
	responses := run(t, testServer(), `{"jsonrpc":"2.0","id":12345678901234567890,"method":"ping"}`+"\n")
	if len(responses) != 1 {
		t.Fatalf("期望 1 条响应，得到 %d 条", len(responses))
	}
	if string(responses[0].ID) != "12345678901234567890" {
		t.Fatalf("响应 ID 精度丢失: %s", responses[0].ID)
	}
}

func TestHandlerPanicReturnsInternalError(t *testing.T) {
	server := &Server{
		Name: "tct",
		Tools: []Tool{{
			Name: "panic",
			Handler: func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
				panic("kaboom")
			},
		}},
	}
	input := lineRequest(1, "tools/call", `{"name":"panic"}`) +
		lineRequest(2, "ping", "")
	responses := run(t, server, input)
	if len(responses) != 2 {
		t.Fatalf("期望 2 条响应，得到 %d 条", len(responses))
	}
	if responses[0].Error == nil || responses[0].Error.Code != codeInternalError {
		t.Fatalf("panic 应返回 -32603: %+v", responses[0])
	}
	if string(responses[0].ID) != "1" {
		t.Fatalf("panic 响应应保留请求 ID，得到 %s", responses[0].ID)
	}
	if string(responses[1].Result) != "{}" {
		t.Fatal("panic 后服务未继续处理")
	}
}

func TestContextCancelReturnsNil(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, pr, io.Discard, testServer())
	}()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ctx 取消应返回 nil，得到 %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ctx 取消后 Serve 未返回")
	}
}

func TestEOFReturnsNil(t *testing.T) {
	if err := Serve(context.Background(), strings.NewReader(""), io.Discard, testServer()); err != nil {
		t.Fatalf("空输入应返回 nil，得到 %v", err)
	}
}

func TestServeRejectsNilDependencies(t *testing.T) {
	if err := Serve(context.Background(), strings.NewReader(""), io.Discard, nil); err == nil {
		t.Fatal("nil server 应返回错误")
	}
}

// TestSmokeInteractiveSession 模拟真实客户端：stdin 常开，逐条写入请求并读取响应。
// 覆盖 initialize 立即响应、tools/list、tools/call 与 prompts/get。
func TestSmokeInteractiveSession(t *testing.T) {
	server := testServer()
	pr, pw := io.Pipe()
	outReader, outWriter := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- Serve(context.Background(), pr, outWriter, server)
	}()
	defer func() {
		pw.Close()
		<-done
	}()

	lines := make(chan string, 8)
	go func() {
		reader := bufio.NewReader(outReader)
		for {
			line, err := reader.ReadString('\n')
			if len(line) > 0 {
				lines <- line
			}
			if err != nil {
				return
			}
		}
	}()

	send := func(payload string) {
		if _, err := io.WriteString(pw, payload+"\n"); err != nil {
			t.Fatalf("写入失败: %v", err)
		}
	}
	readResponse := func() rpcResponse {
		select {
		case line := <-lines:
			var resp rpcResponse
			if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &resp); err != nil {
				t.Fatalf("响应不是合法 JSON: %v\n%s", err, line)
			}
			return resp
		case <-time.After(2 * time.Second):
			t.Fatal("客户端保持 stdin 打开时未及时收到响应")
			return rpcResponse{}
		}
	}

	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	init := decodeResult[struct {
		ProtocolVersion string         `json:"protocolVersion"`
		Capabilities    map[string]any `json:"capabilities"`
	}](t, readResponse())
	if init.ProtocolVersion != "2025-06-18" {
		t.Fatalf("握手协议版本不符: %q", init.ProtocolVersion)
	}
	for _, capability := range []string{"tools", "resources", "prompts"} {
		if _, ok := init.Capabilities[capability]; !ok {
			t.Fatalf("缺少能力 %s", capability)
		}
	}

	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)

	send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	list := decodeResult[struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}](t, readResponse())
	if len(list.Tools) != 2 || list.Tools[0].Name != "echo" || list.Tools[1].Name != "boom" {
		t.Fatalf("工具清单不符: %+v", list.Tools)
	}

	send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"text":"冒烟"}}}`)
	call := decodeResult[ToolResult](t, readResponse())
	if call.IsError || len(call.Content) != 1 || call.Content[0].Text != "冒烟" {
		t.Fatalf("工具调用结果不符: %+v", call)
	}

	send(`{"jsonrpc":"2.0","id":4,"method":"prompts/get","params":{"name":"start-tunnel","arguments":{"region":"ap-guangzhou"}}}`)
	prompt := decodeResult[map[string]any](t, readResponse())
	if msgs, ok := prompt[keyMessages].([]any); !ok || len(msgs) != 1 {
		t.Fatalf("提示词消息不符: %+v", prompt)
	}
}
