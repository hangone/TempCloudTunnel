package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

func TestRequestEnvelopeEdges(t *testing.T) {
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","ID":7,"method":"ping"}`,
		`{"jsonrpc":"2.0","Id":8,"method":"ping"}`,
		`{"jsonrpc":"2.0","iD":9,"method":"ping"}`,
		`{"jsonrpc":"2.0","method":42}`,
		`{"jsonrpc":"2.0","method":"ping","id":1} {}`,
		`{"jsonrpc":"2.0","method":42,"id":2}`,
		`{"jsonrpc":"2.0","method":"ping","id":"\u0061"}`,
		`{"jsonrpc":"2.0","method":"ping","id":null}`,
	}, "\n")
	responses := run(t, testServer(), input)
	if len(responses) != 5 {
		t.Fatalf("收到 %d 条响应，期望 5 条", len(responses))
	}
	nullErrors := 0
	nullResults := 0
	for _, response := range responses {
		switch string(response.ID) {
		case "1", "2":
			if response.Error == nil || response.Error.Code != codeInvalidRequest {
				t.Fatalf("期望请求格式错误，收到 %+v", response)
			}
		case `"a"`:
			if string(response.Result) != "{}" {
				t.Fatalf("ping 响应为 %+v", response)
			}
		case "null":
			if response.Error != nil {
				if response.Error.Code != codeInvalidRequest {
					t.Fatalf("预期缺少 id 的解析失败返回 -32600，收到 %+v", response)
				}
				nullErrors++
			} else if string(response.Result) != "{}" {
				t.Fatalf("ping 响应为 %+v", response)
			} else {
				nullResults++
			}
		default:
			t.Fatalf("收到额外响应 %+v", response)
		}
	}
	if nullErrors != 1 || nullResults != 1 {
		t.Fatalf("null ID 响应数量异常: 错误 %d 条，成功 %d 条", nullErrors, nullResults)
	}
}

func TestCanonicalIDRejectsContainersAndNormalizesNumbers(t *testing.T) {
	for _, raw := range []string{`{"a":1}`, `[1]`, `true`, `false`} {
		if got := canonicalID(json.RawMessage(raw)); got != nil {
			t.Fatalf("非法 ID %s 应被拒绝，得到 %s", raw, got)
		}
	}
	if got := string(canonicalID(json.RawMessage(`1.0`))); got != "1" {
		t.Fatalf("1.0 应规范化为 1，得到 %s", got)
	}
	if got := string(canonicalID(json.RawMessage(`1e2`))); got != "100" {
		t.Fatalf("1e2 应规范化为 100，得到 %s", got)
	}
	if got := string(canonicalID(json.RawMessage(`12345678901234567890`))); got != "12345678901234567890" {
		t.Fatalf("大整数 ID 应保持精度，得到 %s", got)
	}
}

func TestInvalidRequestIDs(t *testing.T) {
	for _, id := range []string{`{}`, `[1]`, `true`, `false`} {
		responses := run(t, testServer(), `{"jsonrpc":"2.0","id":`+id+`,"method":"ping"}`+"\n")
		if len(responses) != 1 {
			t.Fatalf("id=%s 期望 1 条响应，得到 %d 条", id, len(responses))
		}
		if responses[0].Error == nil || responses[0].Error.Code != codeInvalidRequest {
			t.Fatalf("id=%s 应返回 -32600: %+v", id, responses[0])
		}
		if string(responses[0].ID) != "null" {
			t.Fatalf("id=%s 错误响应 ID 应为 null，得到 %s", id, responses[0].ID)
		}
	}
}

func TestMissingIDParseFailureGetsErrorResponse(t *testing.T) {
	responses := run(t, testServer(), `{"jsonrpc":"2.0","method":42}`+"\n")
	if len(responses) != 1 {
		t.Fatalf("缺少 id 的解析失败请求应返回 1 条错误响应，得到 %d 条", len(responses))
	}
	if responses[0].Error == nil || responses[0].Error.Code != codeInvalidRequest {
		t.Fatalf("应返回 -32600: %+v", responses[0])
	}
	if string(responses[0].ID) != "null" {
		t.Fatalf("错误响应 ID 应为 null，得到 %s", responses[0].ID)
	}
}

func TestNumericIDCanonicalResponse(t *testing.T) {
	responses := run(t, testServer(), `{"jsonrpc":"2.0","id":1.0,"method":"ping"}`+"\n")
	if len(responses) != 1 {
		t.Fatalf("期望 1 条响应，得到 %d 条", len(responses))
	}
	if string(responses[0].ID) != "1" {
		t.Fatalf("数值 ID 应规范化，得到 %s", responses[0].ID)
	}
	if string(responses[0].Result) != "{}" {
		t.Fatalf("ping 响应为 %+v", responses[0])
	}
}

func runCancelCase(t *testing.T, requestLine, cancelLine string) {
	t.Helper()
	started := make(chan struct{})
	cancelled := make(chan struct{})
	server := &Server{
		Name: "tct",
		Tools: []Tool{{
			Name: "slow",
			Handler: func(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
				close(started)
				<-ctx.Done()
				close(cancelled)
				return ToolResult{}, ctx.Err()
			},
		}},
	}
	var out bytes.Buffer
	pr, pw := io.Pipe()
	defer pw.Close()
	done := make(chan error, 1)
	go func() {
		done <- Serve(context.Background(), pr, &out, server)
	}()
	if _, err := io.WriteString(pw, requestLine+"\n"); err != nil {
		t.Fatalf("写入请求失败: %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("慢工具未开始执行")
	}
	if _, err := io.WriteString(pw, cancelLine+"\n"); err != nil {
		t.Fatalf("写入取消通知失败: %v", err)
	}
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("慢工具未收到取消")
	}
	_ = pw.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve 返回错误: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve 未退出")
	}
	if out.Len() != 0 {
		t.Fatalf("取消的请求不应写响应，收到: %s", out.String())
	}
}

func TestCancelLargeIntegerID(t *testing.T) {
	runCancelCase(t,
		`{"jsonrpc":"2.0","id":12345678901234567890,"method":"tools/call","params":{"name":"slow"}}`,
		`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":12345678901234567890}}`)
}

func TestCancelMatchesEquivalentNumberIDs(t *testing.T) {
	cases := []struct {
		name      string
		requestID string
		cancelID  string
	}{
		{"fraction-to-integer", "1.0", "1"},
		{"integer-to-fraction", "1", "1.0"},
		{"exponent-to-integer", "1e2", "100"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			runCancelCase(t,
				`{"jsonrpc":"2.0","id":`+test.requestID+`,"method":"tools/call","params":{"name":"slow"}}`,
				`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":`+test.cancelID+`}}`)
		})
	}
}

func TestCancelledRequestProducesNoResponse(t *testing.T) {
	server := &Server{
		Name: "tct",
		Tools: []Tool{{
			Name: "slow",
			Handler: func(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
				<-ctx.Done()
				return ToolResult{}, ctx.Err()
			},
		}},
	}
	input := lineRequest(1, "tools/call", `{"name":"slow"}`) +
		`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}` + "\n"
	responses := run(t, server, input)
	if len(responses) != 0 {
		t.Fatalf("取消的请求应保持静默，收到 %+v", responses)
	}
}

func TestEOFCancelsInFlightRequests(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})
	server := &Server{
		Name: "tct",
		Tools: []Tool{{
			Name: "slow",
			Handler: func(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
				close(started)
				<-ctx.Done()
				close(cancelled)
				return ToolResult{}, ctx.Err()
			},
		}},
	}
	var out bytes.Buffer
	pr, pw := io.Pipe()
	defer pw.Close()
	done := make(chan error, 1)
	go func() {
		done <- Serve(context.Background(), pr, &out, server)
	}()
	if _, err := io.WriteString(pw, lineRequest(1, "tools/call", `{"name":"slow"}`)); err != nil {
		t.Fatalf("写入请求失败: %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("慢工具未开始执行")
	}
	_ = pw.Close()
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("输入 EOF 后慢工具未取消")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("输入 EOF 后 Serve 应返回 nil，得到 %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("输入 EOF 后 Serve 未等待在途请求退出")
	}
	if out.Len() != 0 {
		t.Fatalf("被会话取消的请求不应写响应，收到: %s", out.String())
	}
}

func TestWriteFailureCancelsSession(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})
	server := &Server{
		Name: "tct",
		Tools: []Tool{
			{
				Name: "slow",
				Handler: func(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
					close(started)
					<-ctx.Done()
					close(cancelled)
					return ToolResult{}, ctx.Err()
				},
			},
			{
				Name: "fast",
				Handler: func(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
					return ToolResult{Content: []Content{{Type: "text", Text: "fast"}}}, nil
				},
			},
		},
	}
	pr, pw := io.Pipe()
	defer pw.Close()
	done := make(chan error, 1)
	go func() {
		done <- Serve(context.Background(), pr, failingWriter{}, server)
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
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "写入 MCP 输出失败") {
			t.Fatalf("写失败应返回错误，得到 %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("写响应失败后 Serve 未退出")
	}
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("写响应失败后慢工具未取消")
	}
}
