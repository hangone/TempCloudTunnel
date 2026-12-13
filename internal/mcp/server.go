package mcp

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
)

const (
	jsonRPCVersion         = "2.0"
	defaultProtocolVersion = "2025-06-18"
	keyMessages            = "messages"
	codeParseError         = -32700
	codeInvalidRequest     = -32600
	codeMethodNotFound     = -32601
	codeInvalidParams      = -32602
	codeInternalError      = -32603
	codeInvalidRequestID   = codeInvalidRequest
	codeNotInitialized     = -32003
	codeResourceNotFound   = -32002
)

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func failure(code int, message string) *rpcError {
	return &rpcError{Code: code, Message: message}
}

type requestEnvelope struct {
	JSONRPC   string          `json:"jsonrpc"`
	IgnoredID json.RawMessage `json:"ID"`
	ID        json.RawMessage `json:"id"`
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params"`
}

type responseEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type session struct {
	*Server
	tools       map[string]Tool
	resources   map[string]Resource
	prompts     map[string]Prompt
	initialized bool
	active      sync.Map
	workers     sync.WaitGroup
	output      io.Writer
	writeMu     sync.Mutex
	writeErr    error
}

// Serve 在给定输入输出上运行 MCP stdio 服务，阻塞到输入结束或 ctx 取消。
func Serve(ctx context.Context, input io.Reader, output io.Writer, server *Server) error {
	switch {
	case server == nil:
		return errors.New("MCP 服务配置为空")
	case input == nil:
		return errors.New("MCP 输入为空")
	case output == nil:
		return errors.New("MCP 输出为空")
	}
	state := &session{
		Server: server, output: output, initialized: !server.RequireInitialization,
		tools:     make(map[string]Tool, len(server.Tools)),
		resources: make(map[string]Resource, len(server.Resources)),
		prompts:   make(map[string]Prompt, len(server.Prompts)),
	}
	for _, tool := range server.Tools {
		state.tools[tool.Name] = tool
	}
	for _, resource := range server.Resources {
		state.resources[resource.URI] = resource
	}
	for _, prompt := range server.Prompts {
		state.prompts[prompt.Name] = prompt
	}

	readErr := state.read(ctx, input)
	state.workers.Wait()
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, context.Canceled) {
		return fmt.Errorf("读取 MCP 输入失败: %w", readErr)
	}
	return state.writeErr
}

func (state *session) read(ctx context.Context, input io.Reader) error {
	reader := newMessageReader(input)
	if ctx.Done() == nil {
		for {
			data, err := reader.next()
			if err != nil {
				return err
			}
			state.dispatch(ctx, data)
		}
	}
	inputs := make(chan []byte)
	var readErr error
	go func() {
		defer close(inputs)
		for {
			data, err := reader.next()
			if err != nil {
				readErr = err
				return
			}
			select {
			case inputs <- data:
			case <-ctx.Done():
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			if closer, ok := input.(io.Closer); ok {
				_ = closer.Close()
			}
			return nil
		case data, open := <-inputs:
			if !open {
				return readErr
			}
			state.dispatch(ctx, data)
		}
	}
}

func writeMessage(output io.Writer, data []byte) error {
	for len(data) > 0 {
		written, err := output.Write(data)
		if err != nil {
			return err
		}
		if written <= 0 {
			return io.ErrShortWrite
		}
		data = data[written:]
	}
	return nil
}

func encodeResponse(id json.RawMessage, result any) []byte {
	response := responseEnvelope{JSONRPC: jsonRPCVersion, ID: id}
	if problem, ok := result.(*rpcError); ok {
		response.Error = problem
	} else {
		response.Result = result
	}
	data, err := json.Marshal(response)
	if err != nil {
		data = []byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32603,"message":"响应编码失败"}}`)
	}
	return append(data, '\n')
}

func canonicalID(id json.RawMessage) json.RawMessage {
	if len(id) == 0 || (id[0] != '{' && id[0] != '[' && !bytes.ContainsAny(id, "\\<>&\u2028\u2029")) {
		return id
	}
	decoder := json.NewDecoder(bytes.NewReader(id))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) == nil {
		id, _ = json.Marshal(value)
	}
	return id
}

func (state *session) parseRequest(raw []byte) (requestEnvelope, *rpcError) {
	var request requestEnvelope
	err := json.Unmarshal(raw, &request)
	if err != nil || bytes.TrimSpace(raw)[0] != '{' {
		var object map[string]json.RawMessage
		parseErr := json.NewDecoder(bytes.NewReader(raw)).Decode(&object)
		if _, typeError := parseErr.(*json.UnmarshalTypeError); parseErr != nil && !typeError {
			return requestEnvelope{}, failure(codeParseError, "请求不是有效的 JSON: "+parseErr.Error())
		}
		if object == nil {
			return requestEnvelope{}, failure(codeInvalidRequest, "请求必须是 JSON 对象")
		}
		request.ID = object["id"]
	}
	request.ID = canonicalID(request.ID)
	switch {
	case request.ID == nil:
		var params struct{ RequestID json.RawMessage }
		if err == nil && strings.TrimSpace(request.Method) == "notifications/cancelled" && json.Unmarshal(request.Params, &params) == nil {
			if cancel, ok := state.active.Load(string(canonicalID(params.RequestID))); ok {
				cancel.(context.CancelFunc)()
			}
		}
	case err != nil:
		return request, failure(codeInvalidRequest, "请求格式无效: "+err.Error())
	case request.JSONRPC != jsonRPCVersion:
		return request, failure(codeInvalidRequest, "jsonrpc 字段值必须为 2.0")
	case strings.TrimSpace(request.Method) == "":
		return request, failure(codeInvalidRequest, "缺少 method 字段")
	case strings.HasPrefix(request.Method, "notifications/"):
		return request, failure(codeInvalidRequest, "通知方法不能包含 id 字段")
	case !state.initialized && request.Method != "initialize" && request.Method != "ping":
		return request, failure(codeNotInitialized, "MCP 会话尚未初始化，请先调用 initialize。")
	}
	return request, nil
}

var handlers = map[string]func(*session, context.Context, json.RawMessage) any{
	"tools/call":     (*session).callTool,
	"resources/read": (*session).readResource,
	"prompts/get":    (*session).getPrompt,
}

func (state *session) dispatch(ctx context.Context, raw []byte) {
	request, problem := state.parseRequest(raw)
	id := request.ID
	if problem != nil {
		state.write(encodeResponse(id, problem))
		return
	}
	if id == nil {
		return
	}
	handler := handlers[request.Method]
	execute := func(ctx context.Context) (out []byte) {
		defer func() {
			if recovered := recover(); recovered != nil {
				out = encodeResponse(id, failure(codeInternalError, fmt.Sprintf("服务内部错误: %v", recovered)))
			}
		}()
		if handler != nil {
			return encodeResponse(id, handler(state, ctx, request.Params))
		}
		return encodeResponse(id, state.call(request.Method, request.Params))
	}
	if handler == nil {
		state.write(execute(ctx))
		return
	}
	requestCtx, cancel := context.WithCancel(ctx)
	key := string(id)
	if _, active := state.active.LoadOrStore(key, cancel); active {
		cancel()
		state.write(encodeResponse(id, failure(codeInvalidRequestID, "请求 ID 正在处理中，客户端必须为并发请求使用不同 ID。")))
		return
	}
	state.workers.Go(func() {
		defer cancel()
		defer state.active.Delete(key)
		state.write(execute(requestCtx))
	})
}

func (state *session) write(data []byte) {
	state.writeMu.Lock()
	defer state.writeMu.Unlock()
	if state.writeErr != nil {
		return
	}
	if err := writeMessage(state.output, data); err != nil {
		state.writeErr = fmt.Errorf("写入 MCP 输出失败: %w", err)
	}
}

type toolDescriptor struct {
	Name        string         `json:"name"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations"`
}

type resourceDescriptor struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	MIMEType    string `json:"mimeType,omitempty"`
}

type promptDescriptor struct {
	Name        string           `json:"name"`
	Title       string           `json:"title,omitempty"`
	Description string           `json:"description,omitempty"`
	Arguments   []PromptArgument `json:"arguments"`
}

func (state *session) call(method string, raw json.RawMessage) any {
	switch method {
	case "ping":
		return struct{}{}
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if problem := decodeParams(raw, &params); problem != nil {
			return problem
		}
		version := strings.TrimSpace(params.ProtocolVersion)
		if version != "2024-11-05" && version != "2025-03-26" {
			version = defaultProtocolVersion
		}
		state.initialized = true
		fixed := map[string]bool{"listChanged": false}
		return map[string]any{
			"protocolVersion": version, "instructions": state.Instructions,
			"capabilities": map[string]any{"tools": fixed, "resources": fixed, "prompts": fixed},
			"serverInfo":   map[string]string{"name": cmp.Or(state.Name, "tct"), "version": state.Version, "title": state.Title},
		}
	case "tools/list":
		tools := make([]toolDescriptor, len(state.Tools))
		for index, tool := range state.Tools {
			if len(tool.InputSchema) == 0 {
				tool.InputSchema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			if tool.Annotations == nil {
				tool.Annotations = map[string]any{}
			}
			tools[index] = toolDescriptor{tool.Name, tool.Title, tool.Description, tool.InputSchema, tool.Annotations}
		}
		return map[string]any{"tools": tools}
	case "resources/list":
		resources := make([]resourceDescriptor, len(state.Resources))
		for index, resource := range state.Resources {
			resources[index] = resourceDescriptor{resource.URI, resource.Name, resource.Title, resource.Description, resource.MIMEType}
		}
		return map[string]any{"resources": resources}
	case "prompts/list":
		prompts := make([]promptDescriptor, len(state.Prompts))
		for index, prompt := range state.Prompts {
			if prompt.Arguments == nil {
				prompt.Arguments = []PromptArgument{}
			}
			prompts[index] = promptDescriptor{prompt.Name, prompt.Title, prompt.Description, prompt.Arguments}
		}
		return map[string]any{"prompts": prompts}
	default:
		return failure(codeMethodNotFound, "方法不存在: "+method)
	}
}

func decodeParams(raw json.RawMessage, target any) *rpcError {
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, target); err != nil {
			return failure(codeInvalidParams, "参数无效: "+err.Error())
		}
	}
	return nil
}

func (state *session) callTool(ctx context.Context, raw json.RawMessage) any {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if problem := decodeParams(raw, &params); problem != nil {
		return problem
	}
	name := strings.TrimSpace(params.Name)
	tool, ok := state.tools[name]
	switch {
	case name == "":
		return failure(codeInvalidParams, "缺少工具名称")
	case !ok:
		return failure(codeInvalidParams, "未知工具: "+name)
	case tool.Handler == nil:
		return failure(codeInternalError, "工具 "+name+" 未实现处理器")
	}
	if len(params.Arguments) == 0 || string(params.Arguments) == "null" {
		params.Arguments = json.RawMessage(`{}`)
	}
	result, err := tool.Handler(ctx, params.Arguments)
	if err != nil {
		text := fmt.Sprintf("工具 %s 执行失败: %v", name, err)
		return ToolResult{Content: []Content{{Type: "text", Text: text}}, IsError: true}
	}
	if result.Content == nil {
		result.Content = []Content{}
	}
	return result
}

func (state *session) readResource(ctx context.Context, raw json.RawMessage) any {
	var params struct {
		URI string `json:"uri"`
	}
	if problem := decodeParams(raw, &params); problem != nil {
		return problem
	}
	uri := strings.TrimSpace(params.URI)
	resource, ok := state.resources[uri]
	switch {
	case uri == "":
		return failure(codeInvalidParams, "缺少资源 URI")
	case !ok:
		return failure(codeResourceNotFound, "资源不存在: "+uri)
	case resource.Handler == nil:
		return failure(codeInternalError, "资源 "+uri+" 未实现处理器")
	}
	text, err := resource.Handler(ctx)
	if err != nil {
		data := map[string]string{"message": err.Error()}
		var coded interface{ ErrorCode() string }
		if errors.As(err, &coded) && strings.TrimSpace(coded.ErrorCode()) != "" {
			data["code"] = coded.ErrorCode()
		}
		return &rpcError{codeInternalError, fmt.Sprintf("读取资源 %s 失败: %v", uri, err), data}
	}
	return map[string]any{"contents": []map[string]string{{"uri": uri, "mimeType": cmp.Or(resource.MIMEType, "text/plain"), "text": text}}}
}

func (state *session) getPrompt(ctx context.Context, raw json.RawMessage) any {
	var params struct {
		Name      string            `json:"name"`
		Arguments map[string]string `json:"arguments"`
	}
	if problem := decodeParams(raw, &params); problem != nil {
		return problem
	}
	name := strings.TrimSpace(params.Name)
	prompt, ok := state.prompts[name]
	if name == "" {
		return failure(codeInvalidParams, "缺少提示词名称")
	}
	if !ok {
		return failure(codeInvalidParams, "未知提示词: "+name)
	}
	for _, argument := range prompt.Arguments {
		if _, present := params.Arguments[argument.Name]; argument.Required && !present {
			return failure(codeInvalidParams, fmt.Sprintf("提示词 %s 缺少必需参数 %s", name, argument.Name))
		}
	}
	if prompt.Handler == nil {
		return failure(codeInternalError, "提示词 "+name+" 未实现处理器")
	}
	if params.Arguments == nil {
		params.Arguments = map[string]string{}
	}
	contents, err := prompt.Handler(ctx, params.Arguments)
	if err != nil {
		return failure(codeInternalError, fmt.Sprintf("渲染提示词 %s 失败: %v", name, err))
	}
	type promptMessage struct {
		Role    string  `json:"role"`
		Content Content `json:"content"`
	}
	msgs := make([]promptMessage, len(contents))
	for index, content := range contents {
		content.Type = cmp.Or(content.Type, "text")
		msgs[index] = promptMessage{"user", content}
	}
	return map[string]any{"description": prompt.Description, keyMessages: msgs}
}
