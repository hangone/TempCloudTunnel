package mcp

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
)

const (
	jsonRPCVersion         = "2.0"
	defaultProtocolVersion = "2025-11-25"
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
	JSONRPC string
	ID      json.RawMessage
	Method  string
	Params  json.RawMessage
	key     string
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
	cancel      context.CancelFunc
	stopOnce    sync.Once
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
	sessionCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	state := &session{
		Server: server, output: output, initialized: !server.RequireInitialization, cancel: cancel,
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

	readErr := state.read(sessionCtx, input)
	state.stop()
	state.workers.Wait()
	state.writeMu.Lock()
	writeErr := state.writeErr
	state.writeMu.Unlock()
	if writeErr != nil {
		return writeErr
	}
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, context.Canceled) {
		return fmt.Errorf("读取 MCP 输入失败: %w", readErr)
	}
	return nil
}

func (state *session) stop() {
	state.stopOnce.Do(func() {
		if state.cancel != nil {
			state.cancel()
		}
	})
}

func (state *session) read(ctx context.Context, input io.Reader) error {
	reader := newMessageReader(input)
	type readResult struct {
		data []byte
		err  error
	}
	inputs := make(chan readResult)
	go func() {
		defer close(inputs)
		for {
			data, err := reader.next()
			if err != nil {
				select {
				case inputs <- readResult{err: err}:
				case <-ctx.Done():
				}
				return
			}
			select {
			case inputs <- readResult{data: data}:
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
		case result, open := <-inputs:
			if !open {
				return nil
			}
			if result.err != nil {
				return result.err
			}
			if ctx.Err() != nil {
				return nil
			}
			state.dispatch(ctx, result.data)
			if ctx.Err() != nil {
				return nil
			}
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
	trimmed := bytes.TrimSpace(id)
	if len(trimmed) == 0 {
		return nil
	}
	switch trimmed[0] {
	case '"':
		var value string
		if err := json.Unmarshal(trimmed, &value); err != nil {
			return nil
		}
		normalized, err := json.Marshal(value)
		if err != nil {
			return nil
		}
		return normalized
	case 'n':
		if bytes.Equal(trimmed, []byte("null")) {
			return json.RawMessage("null")
		}
		return nil
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		normalized, ok := normalizeJSONNumber(trimmed)
		if !ok {
			return nil
		}
		return normalized
	default:
		return nil
	}
}

func canonicalIDKey(id json.RawMessage) string {
	trimmed := bytes.TrimSpace(id)
	if len(trimmed) == 0 {
		return ""
	}
	switch trimmed[0] {
	case '"':
		var value string
		if err := json.Unmarshal(trimmed, &value); err != nil {
			return ""
		}
		return "s:" + value
	case 'n':
		if bytes.Equal(trimmed, []byte("null")) {
			return "null"
		}
		return ""
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		negative, digits, exponent, ok := parseJSONNumber(trimmed)
		if !ok {
			return ""
		}
		sign := ""
		if negative && digits != "0" {
			sign = "-"
		}
		return "n:" + sign + digits + "e" + strconv.Itoa(exponent)
	default:
		return ""
	}
}

func parseJSONNumber(token []byte) (negative bool, digits string, exponent int, ok bool) {
	text := string(token)
	index := 0
	if index < len(text) && text[index] == '-' {
		negative = true
		index++
	}
	intStart := index
	for index < len(text) && text[index] >= '0' && text[index] <= '9' {
		index++
	}
	if index == intStart || (text[intStart] == '0' && index-intStart > 1) {
		return false, "", 0, false
	}
	intPart := text[intStart:index]
	fracPart := ""
	if index < len(text) && text[index] == '.' {
		index++
		fracStart := index
		for index < len(text) && text[index] >= '0' && text[index] <= '9' {
			index++
		}
		if index == fracStart {
			return false, "", 0, false
		}
		fracPart = text[fracStart:index]
	}
	expPart := 0
	if index < len(text) && (text[index] == 'e' || text[index] == 'E') {
		index++
		expNegative := false
		if index < len(text) && (text[index] == '+' || text[index] == '-') {
			expNegative = text[index] == '-'
			index++
		}
		expStart := index
		for index < len(text) && text[index] >= '0' && text[index] <= '9' {
			index++
		}
		if index == expStart {
			return false, "", 0, false
		}
		expDigits := strings.TrimLeft(text[expStart:index], "0")
		if len(expDigits) > 9 {
			return false, "", 0, false
		}
		if expDigits != "" {
			value, err := strconv.Atoi(expDigits)
			if err != nil {
				return false, "", 0, false
			}
			if expNegative {
				value = -value
			}
			expPart = value
		}
	}
	if index != len(text) {
		return false, "", 0, false
	}
	digits = strings.TrimLeft(intPart+fracPart, "0")
	exponent = expPart - len(fracPart)
	if digits == "" {
		return false, "0", 0, true
	}
	for len(digits) > 1 && digits[len(digits)-1] == '0' {
		digits = digits[:len(digits)-1]
		exponent++
	}
	return negative, digits, exponent, true
}

func normalizeJSONNumber(token []byte) (json.RawMessage, bool) {
	negative, digits, exponent, ok := parseJSONNumber(token)
	if !ok {
		return nil, false
	}
	if digits == "0" {
		return json.RawMessage("0"), true
	}
	sign := ""
	if negative {
		sign = "-"
	}
	if exponent >= 0 {
		if exponent <= 1024 && len(digits)+exponent <= 1024 {
			return json.RawMessage(sign + digits + strings.Repeat("0", exponent)), true
		}
		return json.RawMessage(sign + digits + "e" + strconv.Itoa(exponent)), true
	}
	position := len(digits) + exponent
	if position > 0 && len(digits) <= 1024 {
		return json.RawMessage(sign + digits[:position] + "." + digits[position:]), true
	}
	if position <= 0 && -position <= 1024 && len(digits) <= 1024 {
		return json.RawMessage(sign + "0." + strings.Repeat("0", -position) + digits), true
	}
	return json.RawMessage(sign + digits + "e" + strconv.Itoa(exponent)), true
}

func (state *session) parseRequest(raw []byte) (requestEnvelope, *rpcError) {
	var request requestEnvelope
	if len(bytes.TrimSpace(raw)) == 0 {
		return request, failure(codeInvalidRequest, "请求不能为空")
	}
	var object map[string]json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(&object); err != nil {
		var typeError *json.UnmarshalTypeError
		if errors.As(err, &typeError) {
			return request, failure(codeInvalidRequest, "请求必须是 JSON 对象")
		}
		return request, failure(codeParseError, "请求不是有效的 JSON: "+err.Error())
	}
	if object == nil {
		return request, failure(codeInvalidRequest, "请求必须是 JSON 对象")
	}
	parseFailed := false
	parseMessage := ""
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		parseFailed = true
		if err != nil {
			parseMessage = "请求格式无效: " + err.Error()
		} else {
			parseMessage = "请求格式无效: 存在多余内容"
		}
	}
	idRaw, hasID := object["id"]
	if hasID {
		canonical := canonicalID(idRaw)
		if canonical == nil {
			return requestEnvelope{}, failure(codeInvalidRequest, "请求 id 必须是 string、number 或 null")
		}
		request.ID = canonical
		request.key = canonicalIDKey(idRaw)
	}
	if value, present := object["jsonrpc"]; present {
		if err := json.Unmarshal(value, &request.JSONRPC); err != nil {
			parseFailed = true
			if parseMessage == "" {
				parseMessage = "请求格式无效: jsonrpc 必须是 string"
			}
		}
	}
	if value, present := object["method"]; present {
		if err := json.Unmarshal(value, &request.Method); err != nil {
			parseFailed = true
			if parseMessage == "" {
				parseMessage = "请求格式无效: method 必须是 string"
			}
		}
	}
	if params, present := object["params"]; present {
		request.Params = params
	}
	if parseFailed {
		return request, failure(codeInvalidRequest, parseMessage)
	}
	if request.ID == nil {
		if request.JSONRPC == jsonRPCVersion && strings.TrimSpace(request.Method) == "notifications/cancelled" {
			var params struct {
				RequestID json.RawMessage `json:"requestId"`
			}
			if json.Unmarshal(request.Params, &params) == nil {
				if key := canonicalIDKey(params.RequestID); key != "" {
					if cancel, ok := state.active.Load(key); ok {
						cancel.(context.CancelFunc)()
					}
				}
			}
		}
		return request, nil
	}
	switch {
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
	if ctx.Err() != nil {
		return
	}
	request, problem := state.parseRequest(raw)
	id := request.ID
	if problem != nil {
		state.write(encodeResponse(id, problem))
		return
	}
	if id == nil {
		return
	}
	key := request.key
	if key == "" {
		key = canonicalIDKey(id)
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
		out := execute(ctx)
		if ctx.Err() == nil {
			state.write(out)
		}
		return
	}
	requestCtx, cancel := context.WithCancel(ctx)
	if _, active := state.active.LoadOrStore(key, cancel); active {
		cancel()
		state.write(encodeResponse(id, failure(codeInvalidRequestID, "请求 ID 正在处理中，客户端必须为并发请求使用不同 ID。")))
		return
	}
	state.workers.Go(func() {
		defer cancel()
		defer state.active.Delete(key)
		out := execute(requestCtx)
		if requestCtx.Err() != nil {
			return
		}
		state.write(out)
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
		state.stop()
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
		switch version {
		case "2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25":
		default:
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
	return map[string]any{"contents": []Content{{URI: uri, MIMEType: cmp.Or(resource.MIMEType, "text/plain"), Text: text}}}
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
