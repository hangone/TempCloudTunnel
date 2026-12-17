package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestMessageReaderLineMode(t *testing.T) {
	reader := newMessageReader(strings.NewReader(`{"a":1}` + "\r\n" + `{"b":2}` + "\n"))
	first, err := reader.next()
	if err != nil {
		t.Fatalf("读取第一条失败: %v", err)
	}
	if string(first) != `{"a":1}` {
		t.Fatalf("首条内容为 %q", first)
	}
	second, err := reader.next()
	if err != nil {
		t.Fatalf("读取第二条失败: %v", err)
	}
	if string(second) != `{"b":2}` {
		t.Fatalf("第二条内容为 %q", second)
	}
	if _, err := reader.next(); !errors.Is(err, io.EOF) {
		t.Fatalf("结束后应返回 EOF，得到 %v", err)
	}
}

func TestMessageReaderLineModeWithoutTrailingNewline(t *testing.T) {
	reader := newMessageReader(strings.NewReader(`{"last":true}`))
	data, err := reader.next()
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if string(data) != `{"last":true}` {
		t.Fatalf("内容为 %q", data)
	}
}

func TestMessageReaderHeaderModeSkipsExtraHeaders(t *testing.T) {
	payload := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	input := "Content-Type: application/json\r\nContent-Length: " + strconv.Itoa(len(payload)) + "\r\n\r\n" + payload
	reader := newMessageReader(strings.NewReader(input))
	data, err := reader.next()
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if string(data) != payload {
		t.Fatalf("正文为 %q", data)
	}
}

func TestMessageReaderHeaderModeInvalidLength(t *testing.T) {
	reader := newMessageReader(strings.NewReader("Content-Length: abc\r\n\r\n{}"))
	if _, err := reader.next(); err == nil {
		t.Fatal("非法 Content-Length 应返回错误")
	}
}

func TestMessageReaderHeaderModeMissingLength(t *testing.T) {
	reader := newMessageReader(strings.NewReader("Content-Type: text/plain\r\n\r\n"))
	if _, err := reader.next(); err == nil {
		t.Fatal("缺少 Content-Length 应返回错误")
	}
}

func TestMessageReaderHeaderModeTooManyHeaders(t *testing.T) {
	var input strings.Builder
	for i := 0; i < 70; i++ {
		input.WriteString("X-Pad: 1\r\n")
	}
	input.WriteString("\r\n{}")
	reader := newMessageReader(strings.NewReader(input.String()))
	if _, err := reader.next(); err == nil {
		t.Fatal("消息头过多应返回错误")
	}
}

func TestMessageReaderHeaderModeTruncatedBody(t *testing.T) {
	reader := newMessageReader(strings.NewReader("Content-Length: 10\r\n\r\n{}"))
	if _, err := reader.next(); err == nil {
		t.Fatal("正文不足应返回错误")
	}
}

func TestMessageReaderHeaderModeTooLarge(t *testing.T) {
	reader := newMessageReader(strings.NewReader("Content-Length: 999999999\r\n\r\n{}"))
	if _, err := reader.next(); err == nil {
		t.Fatal("超过上限应返回错误")
	}
}

func TestMessageReaderDetectSkipsLeadingWhitespace(t *testing.T) {
	reader := newMessageReader(strings.NewReader("\n\n  \t\n" + `{"x":1}` + "\n"))
	data, err := reader.next()
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if string(data) != `{"x":1}` {
		t.Fatalf("内容为 %q", data)
	}
}

func TestMessageReaderRespondsWithoutWaitingForEOF(t *testing.T) {
	pr, pw := io.Pipe()
	done := make(chan []byte, 1)
	go func() {
		reader := newMessageReader(pr)
		data, _ := reader.next()
		done <- data
	}()
	if _, err := pw.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n")); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	select {
	case data := <-done:
		if string(data) != `{"jsonrpc":"2.0","id":1,"method":"ping"}` {
			t.Fatalf("内容为 %q", data)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("首条消息读取阻塞，客户端保持 stdin 打开时无法完成握手")
	}
	pw.Close()
}

func TestMessageReaderLongLineBeyondBuffer(t *testing.T) {
	text := strings.Repeat("a", 200*1024)
	payload := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo","arguments":{"text":"` + text + `"}}}`
	responses := run(t, testServer(), payload+"\n")
	if len(responses) != 1 {
		t.Fatalf("期望 1 条响应，得到 %d 条", len(responses))
	}
	result := decodeResult[ToolResult](t, responses[0])
	if len(result.Content[0].Text) != len(text) {
		t.Fatalf("长消息内容长度不符: %d", len(result.Content[0].Text))
	}
}

func TestServePropagatesReadError(t *testing.T) {
	server := testServer()
	err := Serve(context.Background(), strings.NewReader("Content-Length: bad\r\n\r\n{}"), io.Discard, server)
	if err == nil {
		t.Fatal("传输错误应返回 error")
	}
	if !strings.Contains(err.Error(), "读取 MCP 输入失败") {
		t.Fatalf("错误信息缺少上下文: %v", err)
	}
}

func TestServePropagatesWriteError(t *testing.T) {
	server := testServer()
	err := Serve(context.Background(), strings.NewReader(lineRequest(1, "ping", "")), failingWriter{}, server)
	if err == nil {
		t.Fatal("写入失败应返回 error")
	}
	if !strings.Contains(err.Error(), "写入 MCP 输出失败") {
		t.Fatalf("错误信息缺少上下文: %v", err)
	}
}

type failingWriter struct{}

func (failingWriter) Write(p []byte) (int, error) {
	return 0, errors.New("磁盘已满")
}

func TestServeRejectsNilInputOutput(t *testing.T) {
	if err := Serve(context.Background(), nil, io.Discard, testServer()); err == nil {
		t.Fatal("nil input 应返回错误")
	}
	if err := Serve(context.Background(), strings.NewReader(""), nil, testServer()); err == nil {
		t.Fatal("nil output 应返回错误")
	}
}

func TestMessageReaderLineTooLarge(t *testing.T) {
	reader := newMessageReader(strings.NewReader(strings.Repeat("a", maxMessageSize+1)))
	if _, err := reader.next(); !errors.Is(err, errMessageTooLarge) {
		t.Fatalf("超长行应返回大小错误，得到 %v", err)
	}
}

func TestCallToolWithoutHandler(t *testing.T) {
	server := &Server{Name: "tct", Tools: []Tool{{Name: "empty"}}}
	responses := run(t, server, lineRequest(1, "tools/call", `{"name":"empty"}`))
	if responses[0].Error == nil || responses[0].Error.Code != codeInternalError {
		t.Fatalf("缺处理器应返回 -32603: %+v", responses[0])
	}
}

func TestReadResourceWithoutHandler(t *testing.T) {
	server := &Server{Name: "tct", Resources: []Resource{{URI: "tct://empty", Name: "empty"}}}
	responses := run(t, server, lineRequest(1, "resources/read", `{"uri":"tct://empty"}`))
	if responses[0].Error == nil || responses[0].Error.Code != codeInternalError {
		t.Fatalf("缺处理器应返回 -32603: %+v", responses[0])
	}
}

func TestInvalidJSONRPCVersion(t *testing.T) {
	responses := run(t, testServer(), `{"jsonrpc":"1.0","id":7,"method":"ping"}`+"\n")
	if len(responses) != 1 || responses[0].Error == nil || responses[0].Error.Code != codeInvalidRequest {
		t.Fatalf("错误版本应返回 -32600: %+v", responses[0])
	}
}

func TestLineInputNonObjectJSONReturnsInvalidRequest(t *testing.T) {
	input := "null\n42\n\"str\"\n[]\ntrue\n"
	responses := run(t, testServer(), input)
	if len(responses) != 5 {
		t.Fatalf("期望 5 条错误响应，得到 %d 条", len(responses))
	}
	for _, response := range responses {
		if response.Error == nil || response.Error.Code != codeInvalidRequest {
			t.Fatalf("非对象 JSON 应返回 -32600: %+v", response)
		}
		if string(response.ID) != "null" {
			t.Fatalf("非对象 JSON 错误响应 ID 应为 null，得到 %s", response.ID)
		}
	}
}

func TestBatchJSONArrayReturnsInvalidRequest(t *testing.T) {
	payload := `[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","id":2,"method":"ping"}]`
	responses := run(t, testServer(), payload+"\n")
	if len(responses) != 1 {
		t.Fatalf("batch 数组应返回 1 条错误响应，得到 %d 条", len(responses))
	}
	if responses[0].Error == nil || responses[0].Error.Code != codeInvalidRequest {
		t.Fatalf("batch 数组应返回 -32600: %+v", responses[0])
	}
	if string(responses[0].ID) != "null" {
		t.Fatalf("batch 错误响应 ID 应为 null，得到 %s", responses[0].ID)
	}
}

func TestHeaderModeNonObjectBodyReturnsInvalidRequest(t *testing.T) {
	payload := `null`
	input := "Content-Length: " + strconv.Itoa(len(payload)) + "\r\n\r\n" + payload
	responses := run(t, testServer(), input)
	if len(responses) != 1 {
		t.Fatalf("Content-Length 非对象正文应返回 1 条错误响应，得到 %d 条", len(responses))
	}
	if responses[0].Error == nil || responses[0].Error.Code != codeInvalidRequest {
		t.Fatalf("Content-Length 非对象正文应返回 -32600: %+v", responses[0])
	}
}

func TestHeaderModeEmptyBodyReturnsInvalidRequest(t *testing.T) {
	second := `{"jsonrpc":"2.0","id":2,"method":"ping"}`
	input := "Content-Length: 0\r\n\r\n" +
		"Content-Length: " + strconv.Itoa(len(second)) + "\r\n\r\n" + second
	responses := run(t, testServer(), input)
	if len(responses) != 2 {
		t.Fatalf("Content-Length 0 应返回 1 条错误响应并继续处理后续请求，得到 %d 条", len(responses))
	}
	if responses[0].Error == nil || responses[0].Error.Code != codeInvalidRequest {
		t.Fatalf("Content-Length 0 应返回 -32600: %+v", responses[0])
	}
	if string(responses[0].ID) != "null" {
		t.Fatalf("空正文错误响应 ID 应为 null，得到 %s", responses[0].ID)
	}
	if string(responses[1].Result) != "{}" {
		t.Fatalf("空正文之后的请求未被处理: %s", responses[1].Result)
	}
}

func TestNotificationWithInvalidJSONRPCIsSilent(t *testing.T) {
	responses := run(t, testServer(), `{"jsonrpc":"1.0","method":"ping"}`+"\n"+lineRequest(2, "ping", ""))
	if len(responses) != 1 {
		t.Fatalf("无 ID 的错误请求不应产生响应，得到 %d 条", len(responses))
	}
}

func TestCallToolInvalidParams(t *testing.T) {
	responses := run(t, testServer(), lineRequest(1, "tools/call", `{"arguments":[]}`))
	if responses[0].Error == nil || responses[0].Error.Code != codeInvalidParams {
		t.Fatalf("非法参数应返回 -32602: %+v", responses[0])
	}
}

func TestCallToolMissingName(t *testing.T) {
	responses := run(t, testServer(), lineRequest(1, "tools/call", `{"arguments":{}}`))
	if responses[0].Error == nil || responses[0].Error.Code != codeInvalidParams {
		t.Fatalf("缺工具名应返回 -32602: %+v", responses[0])
	}
}

func TestCallToolDeepErrorMessage(t *testing.T) {
	server := &Server{
		Name: "tct",
		Tools: []Tool{{
			Name: "decode",
			Handler: func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
				var value int
				if err := json.Unmarshal(args, &value); err != nil {
					return ToolResult{}, err
				}
				return ToolResult{Content: []Content{{Type: "text", Text: "ok"}}}, nil
			},
		}},
	}
	responses := run(t, server, lineRequest(1, "tools/call", `{"name":"decode","arguments":{"x":1}}`))
	result := decodeResult[ToolResult](t, responses[0])
	if !result.IsError || !strings.Contains(result.Content[0].Text, "工具 decode 执行失败") {
		t.Fatalf("解码错误应转为 isError: %+v", result)
	}
}

func TestResourceDefaultMIMEType(t *testing.T) {
	server := &Server{
		Name: "tct",
		Resources: []Resource{{
			URI:     "tct://plain",
			Name:    "plain",
			Handler: func(context.Context) (string, error) { return "文本", nil },
		}},
	}
	responses := run(t, server, lineRequest(1, "resources/read", `{"uri":"tct://plain"}`))
	read := decodeResult[struct {
		Contents []struct {
			MIMEType string `json:"mimeType"`
		} `json:"contents"`
	}](t, responses[0])
	if read.Contents[0].MIMEType != "text/plain" {
		t.Fatalf("默认 MIME 为 %q", read.Contents[0].MIMEType)
	}
}

func TestResourceHandlerError(t *testing.T) {
	server := &Server{
		Name: "tct",
		Resources: []Resource{{
			URI:  "tct://broken",
			Name: "broken",
			Handler: func(context.Context) (string, error) {
				return "", errors.New("磁盘损坏")
			},
		}},
	}
	responses := run(t, server, lineRequest(1, "resources/read", `{"uri":"tct://broken"}`))
	if responses[0].Error == nil || responses[0].Error.Code != codeInternalError {
		t.Fatalf("资源错误应返回 -32603: %+v", responses[0])
	}
}

func TestResourceHandlerBusinessErrorAddsData(t *testing.T) {
	server := &Server{
		Name: "tct",
		Resources: []Resource{{
			URI:  "tct://credentials",
			Name: "credentials",
			Handler: func(context.Context) (string, error) {
				return "", codedTestError{code: "CREDENTIALS_MISSING", message: "未找到腾讯云凭据。"}
			},
		}},
	}
	responses := run(t, server, lineRequest(1, "resources/read", `{"uri":"tct://credentials"}`))
	if responses[0].Error == nil || responses[0].Error.Code != codeInternalError {
		t.Fatalf("资源错误应返回 -32603: %+v", responses[0])
	}
	if responses[0].Error.Data == nil || responses[0].Error.Data["code"] != "CREDENTIALS_MISSING" {
		t.Fatalf("error.data 缺少业务码: %+v", responses[0].Error)
	}
}

type codedTestError struct {
	code    string
	message string
}

func (e codedTestError) Error() string {
	return e.message
}

func (e codedTestError) ErrorCode() string {
	return e.code
}

func TestResourceMissingURI(t *testing.T) {
	responses := run(t, testServer(), lineRequest(1, "resources/read", `{}`))
	if responses[0].Error == nil || responses[0].Error.Code != codeInvalidParams {
		t.Fatalf("缺 URI 应返回 -32602: %+v", responses[0])
	}
}

func TestUnknownPrompt(t *testing.T) {
	responses := run(t, testServer(), lineRequest(1, "prompts/get", `{"name":"nope"}`))
	if responses[0].Error == nil || responses[0].Error.Code != codeInvalidParams {
		t.Fatalf("未知提示词应返回 -32602: %+v", responses[0])
	}
}

func TestPromptHandlerError(t *testing.T) {
	server := &Server{
		Name: "tct",
		Prompts: []Prompt{{
			Name: "broken",
			Handler: func(context.Context, map[string]string) ([]Content, error) {
				return nil, errors.New("模板损坏")
			},
		}},
	}
	responses := run(t, server, lineRequest(1, "prompts/get", `{"name":"broken"}`))
	if responses[0].Error == nil || responses[0].Error.Code != codeInternalError {
		t.Fatalf("提示词错误应返回 -32603: %+v", responses[0])
	}
}

func TestPromptMissingName(t *testing.T) {
	responses := run(t, testServer(), lineRequest(1, "prompts/get", `{}`))
	if responses[0].Error == nil || responses[0].Error.Code != codeInvalidParams {
		t.Fatalf("缺提示词名应返回 -32602: %+v", responses[0])
	}
}

func TestInitializeInvalidParams(t *testing.T) {
	responses := run(t, testServer(), lineRequest(1, "initialize", `{"protocolVersion":123}`))
	if responses[0].Error == nil || responses[0].Error.Code != codeInvalidParams {
		t.Fatalf("非法参数应返回 -32602: %+v", responses[0])
	}
}

func TestWriteMessageShortWrite(t *testing.T) {
	if err := writeMessage(shortWriter{}, []byte("abc")); err == nil {
		t.Fatal("短写应返回错误")
	}
}

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) {
	return 0, nil
}

func TestParseErrorIDIsNull(t *testing.T) {
	var out bytes.Buffer
	if err := Serve(context.Background(), strings.NewReader("{bad}\n"), &out, testServer()); err != nil {
		t.Fatalf("Serve 错误: %v", err)
	}
	var resp struct {
		ID *json.RawMessage `json:"id"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &resp); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if resp.ID != nil {
		t.Fatalf("解析错误响应的 id 应为 null，得到 %s", *resp.ID)
	}
}

func TestNullIDGetsErrorResponse(t *testing.T) {
	responses := run(t, testServer(), `{"jsonrpc":"2.0","id":null,"method":"tools/nope"}`+"\n")
	if len(responses) != 1 {
		t.Fatalf("id:null 应收到 1 条错误响应，得到 %d 条", len(responses))
	}
	if responses[0].Error == nil || responses[0].Error.Code != codeMethodNotFound {
		t.Fatalf("id:null 错误响应 = %+v", responses[0])
	}
	if string(responses[0].ID) != "null" {
		t.Fatalf("响应 id = %s，期望 null", responses[0].ID)
	}
}

func TestServeHandlesClientClosingInput(t *testing.T) {
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- Serve(context.Background(), pr, io.Discard, testServer())
	}()
	if _, err := pw.Write([]byte(lineRequest(1, "ping", ""))); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	pw.Close()
	if err := <-done; err != nil {
		t.Fatalf("输入关闭后应返回 nil，得到 %v", err)
	}
}
