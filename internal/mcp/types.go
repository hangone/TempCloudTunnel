// Package mcp 实现 Model Context Protocol 的 stdio 服务端，供 tct mcp 子命令嵌入。
//
// 服务端逐条读取请求，逐条写入 newline-delimited JSON 响应；输入同时接受
// newline-delimited JSON 和 Content-Length 头格式，格式在首条消息处自动探测。
// 包内只依赖标准库，工具、资源、提示词由调用方通过 Server 注册。
//
// 最小用法：
//
//	server := &mcp.Server{
//		Name:    "tct",
//		Version: "1.0.0",
//		Tools: []mcp.Tool{{
//			Name:        "ping",
//			Description: "返回 pong",
//			Handler: func(ctx context.Context, args json.RawMessage) (mcp.ToolResult, error) {
//				return mcp.ToolResult{Content: []mcp.Content{{Type: "text", Text: "pong"}}}, nil
//			},
//		}},
//	}
//	return mcp.Serve(ctx, os.Stdin, os.Stdout, server)
package mcp

import (
	"context"
	"encoding/json"
)

// Content 表示一条消息内容。Type 为 text 时使用 Text 字段，资源内容使用 URI、MIMEType 与 Text。
type Content struct {
	Type     string `json:"type,omitempty"`
	Text     string `json:"text,omitempty"`
	MIMEType string `json:"mimeType,omitempty"`
	URI      string `json:"uri,omitempty"`
}

// ToolResult 是工具调用的返回值。IsError 为真时客户端把 Content 当作错误信息展示。
type ToolResult struct {
	Content           []Content `json:"content"`
	StructuredContent any       `json:"structuredContent,omitempty"`
	IsError           bool      `json:"isError,omitempty"`
}

// Tool 描述一个可调用工具。Handler 收到原始 arguments JSON，缺省时收到 "{}"。
type Tool struct {
	Name        string
	Title       string
	Description string
	InputSchema map[string]any
	Annotations map[string]any
	Handler     func(context.Context, json.RawMessage) (ToolResult, error)
}

// Resource 描述一个可读取资源，URI 是全局唯一的标识。
type Resource struct {
	URI         string
	Name        string
	Title       string
	Description string
	MIMEType    string
	Handler     func(context.Context) (string, error)
}

// PromptArgument 描述提示词参数。
type PromptArgument struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// Prompt 描述一个提示词模板。Handler 根据参数生成消息内容。
type Prompt struct {
	Name        string
	Title       string
	Description string
	Arguments   []PromptArgument
	Handler     func(context.Context, map[string]string) ([]Content, error)
}

// Server 汇总服务端元信息与全部能力。
type Server struct {
	Name                  string
	Title                 string
	Version               string
	Instructions          string
	RequireInitialization bool
	Tools                 []Tool
	Resources             []Resource
	Prompts               []Prompt
}
