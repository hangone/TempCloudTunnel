package mcp

import (
	"context"
	"encoding/json"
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
	if len(responses) != 4 {
		t.Fatalf("收到 %d 条响应，期望 4 条", len(responses))
	}
	for _, response := range responses {
		switch string(response.ID) {
		case "1", "2":
			if response.Error == nil || response.Error.Code != codeInvalidRequest {
				t.Fatalf("期望请求格式错误，收到 %+v", response)
			}
		case `"a"`, "null":
			if string(response.Result) != "{}" {
				t.Fatalf("ping 响应为 %+v", response)
			}
		default:
			t.Fatalf("收到额外响应 %+v", response)
		}
	}
}

func TestAsyncWriteErrorAtEOF(t *testing.T) {
	input := strings.NewReader(lineRequest(1, "tools/call", `{"name":"echo"}`))
	if err := Serve(context.Background(), input, failingWriter{}, testServer()); err == nil {
		t.Fatal("期望收到异步写入错误")
	}
}

func TestCancelLargeIntegerID(t *testing.T) {
	server := testServer()
	server.Tools[0].Handler = func(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
		select {
		case <-ctx.Done():
			return ToolResult{}, nil
		case <-time.After(2 * time.Second):
			return ToolResult{}, context.DeadlineExceeded
		}
	}
	input := `{"jsonrpc":"2.0","id":12345678901234567890,"method":"tools/call","params":{"name":"echo"}}
{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":12345678901234567890}}`
	responses := run(t, server, input)
	if len(responses) != 1 || decodeResult[ToolResult](t, responses[0]).IsError {
		t.Fatalf("取消请求超时或响应数量异常，收到 %+v", responses)
	}
}
