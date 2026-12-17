package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hangone/TempCloudTunnel/internal/config"
	"github.com/hangone/TempCloudTunnel/internal/mcp"
)

func runMCPCommand(args []string, stdout, stderr io.Writer) int {
	global, args, parseErr := parseMCPGlobalFlags(args)
	if parseErr != nil {
		return renderFailure(stdout, "mcp", parseErr, global.Text)
	}
	if commandHelpOnly(args) {
		printCommandHelp(stdout, "mcp")
		return 0
	}
	client := ""
	for len(args) > 0 {
		argument := args[0]
		args = args[1:]
		name, value, hasValue := strings.Cut(argument, "=")
		if name != "--print-config" {
			return renderFailure(stdout, "mcp", fail("ARGUMENT_INVALID", "未知 mcp 参数：%s。", argument), global.Text)
		}
		if !hasValue && len(args) > 0 {
			value, args = args[0], args[1:]
		}
		if strings.TrimSpace(value) == "" {
			return renderFailure(stdout, "mcp", fail("ARGUMENT_INVALID", "--print-config 需要客户端名称，可选 codex、claude、claude-desktop、claude_desktop、claude-code、cursor、vscode、vs-code。"), global.Text)
		}
		client = value
	}
	if client != "" {
		launch, err := mcpConfigStructured(client, global)
		if err != nil {
			return renderFailure(stdout, "mcp", err, global.Text)
		}
		if !global.JSON {
			_, _ = io.WriteString(stdout, launch[mcpSnippetKey(client)].(string))
		} else if err := renderJSON(stdout, success("mcp", launch)); err != nil {
			_, _ = fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := mcp.Serve(ctx, os.Stdin, stdout, buildMCPServer(global)); err != nil {
		_, _ = fmt.Fprintf(stderr, "MCP 服务退出：%v\n", err)
		return 1
	}
	return 0
}

func parseMCPGlobalFlags(args []string) (commandOptions, []string, *Error) {
	global := commandOptions{}
	rest := make([]string, 0, len(args))
	for index := 0; index < len(args); index++ {
		argument := args[index]
		if !strings.HasPrefix(argument, "-") {
			rest = append(rest, argument)
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(argument, "-"), "=")
		var target *string
		switch name {
		case "text":
			global.Text = true
			continue
		case "json":
			global.JSON = true
			continue
		case "config":
			target = &global.ConfigPath
		case "state-dir":
			target = &global.StateDir
		case "credentials":
			target = &global.CredentialsPath
		default:
			rest = append(rest, argument)
			continue
		}
		if !hasValue {
			if index+1 >= len(args) || strings.HasPrefix(args[index+1], "-") {
				return global, nil, fail("ARGUMENT_INVALID", "--%s 需要路径参数。", name)
			}
			index++
			value = args[index]
		}
		*target = value
	}
	if global.Text && global.JSON {
		global.Text = false
		return global, nil, fail("ARGUMENT_INVALID", "--text 和 --json 不能同时使用。")
	}
	return global, rest, nil
}

func buildMCPServer(global commandOptions) *mcp.Server {
	return &mcp.Server{
		Name:                  "tct",
		Title:                 "TempCloudTunnel",
		Version:               version,
		RequireInitialization: true,
		Instructions: `tct 管理腾讯云抢占式 CVM 和本机 SOCKS5 代理。
可用工具：quickstart、plan、up、status、check、exec、logs、doctor、regions、list、stop、restart、terminate、reap、down。
完整操作手册读取 tct://skill 资源，也可以运行 tct guide skill 安装到客户端。
标准流程：先调用 quickstart 查看步骤，再按需调用 plan 选择机型，调用 up 创建实例，调用 check 验证，任务结束后调用 down。
建议每次 up 设置 ttl 参数，不传 ttl 时实例不会自动过期。down 和 terminate 需要 confirmed=true。失败后读取错误码，按错误码决定重试或停止。`,
		Tools:     mcpTools(global),
		Resources: mcpResources(global),
		Prompts:   mcpPrompts(),
	}
}

type mcpToolArgs struct {
	Region           string   `json:"region,omitempty"`
	Zone             string   `json:"zone,omitempty"`
	InstanceType     string   `json:"instance_type,omitempty"`
	ImageID          string   `json:"image_id,omitempty"`
	MaxHourly        *float64 `json:"max_hourly,omitempty"`
	TTL              string   `json:"ttl,omitempty"`
	Bandwidth        *int     `json:"bandwidth,omitempty"`
	Name             string   `json:"name,omitempty"`
	ListenHost       string   `json:"listen_host,omitempty"`
	ListenPort       *int     `json:"listen_port,omitempty"`
	NoProxy          bool     `json:"no_proxy,omitempty"`
	WaitTimeout      string   `json:"wait_timeout,omitempty"`
	SSHSource        string   `json:"ssh_source,omitempty"`
	SecurityGroupID  string   `json:"security_group_id,omitempty"`
	SSHUser          string   `json:"ssh_user,omitempty"`
	SSHPort          *int     `json:"ssh_port,omitempty"`
	SSHBindAddress   string   `json:"ssh_bind_address,omitempty"`
	AcceptNewHostKey *bool    `json:"accept_new_host_key,omitempty"`
	DryRun           bool     `json:"dry_run,omitempty"`
	InstanceID       string   `json:"instance_id,omitempty"`
	Command          string   `json:"command,omitempty"`
	Timeout          string   `json:"timeout,omitempty"`
	URL              string   `json:"url,omitempty"`
	Lines            *int     `json:"lines,omitempty"`
	Confirmed        bool     `json:"confirmed,omitempty"`
	Apply            bool     `json:"apply,omitempty"`
}

func decodeMCPArgs(raw json.RawMessage, properties map[string]any) (mcpToolArgs, error) {
	var args mcpToolArgs
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return args, nil
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return args, fail("ARGUMENT_INVALID", "参数必须是 JSON 对象。")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return args, fail("ARGUMENT_INVALID", "参数 JSON 无效：%v", err)
	}
	for field := range fields {
		if _, ok := properties[field]; !ok {
			return args, fail("ARGUMENT_INVALID", "请移除当前工具的多余参数 %q。", field)
		}
	}
	if err := json.Unmarshal(trimmed, &args); err != nil {
		return args, fail("ARGUMENT_INVALID", "参数 JSON 无效：%v", err)
	}
	return args, nil
}

func mcpOptions(global commandOptions) (commandOptions, error) {
	options := defaultOptions()
	options.ConfigPath = global.ConfigPath
	options.StateDir = global.StateDir
	options.CredentialsPath = global.CredentialsPath
	cfg, err := config.Load(options.ConfigPath)
	if err != nil {
		return options, configError(err)
	}
	applyConfigDefaults(&options, cfg, nil)
	return options, nil
}

func callMCPTool(ctx context.Context, global commandOptions, name string, args mcpToolArgs) (any, error) {
	if (name == "down" || name == "terminate") && !args.Confirmed {
		return nil, fail("CONFIRMATION_REQUIRED", "调用 %s 需要 confirmed=true。", name)
	}
	if name == "exec" && strings.TrimSpace(args.Command) == "" {
		return nil, fail("ARGUMENT_INVALID", "command 不能为空。")
	}
	options, err := mcpOptions(global)
	if err != nil {
		return nil, err
	}
	if err := args.apply(name, &options); err != nil {
		return nil, err
	}
	return executeMCPTool(ctx, name, options)
}

func executeMCPTool(ctx context.Context, command string, options commandOptions) (any, error) {
	filePaths, err := resolvePaths(options.StateDir)
	if err != nil {
		return nil, err
	}
	if err := ensureStateDir(filePaths.StateDir); err != nil {
		return nil, err
	}
	runner := commandContext{Command: command, Options: options, Paths: filePaths, Context: ctx}
	return runner.run()
}

func mcpResult(data any, err error) (mcp.ToolResult, error) {
	result := mcp.ToolResult{IsError: err != nil}
	if err != nil {
		var appErr *Error
		if !errors.As(err, &appErr) {
			appErr = fail("INTERNAL_ERROR", "%v", err)
		}
		var remoteErr *remoteCommandError
		payload := map[string]any{"ok": false}
		if errors.As(err, &remoteErr) {
			appErr = remoteErr.AppError
			if output, ok := appErr.Details.(*execResult); ok {
				payload["data"] = output
			}
		}
		detail := map[string]any{"code": appErr.Code, "message": appErr.Message, "hint": appErr.Hint}
		if appErr.Details != nil {
			detail["details"] = appErr.Details
		}
		payload["error"] = detail
		data = payload
	}
	result.StructuredContent = data
	text, marshalErr := mcpJSON(data, nil)
	if marshalErr != nil {
		return mcp.ToolResult{}, marshalErr
	}
	result.Content = []mcp.Content{{Type: "text", Text: text}}
	return result, nil
}

func (args mcpToolArgs) apply(name string, options *commandOptions) error {
	switch name {
	case "plan", "up", "quickstart":
		if args.MaxHourly != nil {
			options.MaxHourly = *args.MaxHourly
		}
		if options.MaxHourly < 0 {
			return fail("MAX_HOURLY_INVALID", "max_hourly 必须大于等于零。")
		}
	}
	switch name {
	case "quickstart":
		options.QuickstartYes = args.Apply
		options.QuickstartTTL = defaultIfEmpty(args.TTL, defaultQuickstartTTL)
		_, err := parseTTL(options.QuickstartTTL)
		return err
	case "up":
		options.TTL = defaultIfEmpty(args.TTL, options.TTL)
		options.Name = defaultIfEmpty(args.Name, options.Name)
		options.ListenHost = defaultIfEmpty(args.ListenHost, options.ListenHost)
		options.NoProxy = args.NoProxy
		options.SSHSource = defaultIfEmpty(args.SSHSource, options.SSHSource)
		options.SecurityGroupID = defaultIfEmpty(args.SecurityGroupID, options.SecurityGroupID)
		options.SSHUser = defaultIfEmpty(args.SSHUser, options.SSHUser)
		options.SSHBindAddress = defaultIfEmpty(args.SSHBindAddress, options.SSHBindAddress)
		options.DryRun = args.DryRun
		if args.SSHPort != nil {
			options.SSHPort = *args.SSHPort
			if options.SSHPort < 1 || options.SSHPort > 65535 {
				return fail("SSH_PORT_INVALID", "ssh_port 必须在 1 到 65535 之间。")
			}
		}
		if args.AcceptNewHostKey != nil {
			options.AcceptNewHostKey = *args.AcceptNewHostKey
		}
		if args.Bandwidth != nil {
			options.Bandwidth = *args.Bandwidth
		}
		if args.ListenPort != nil {
			options.ListenPort = *args.ListenPort
			if options.ListenPort < 1 || options.ListenPort > 65535 {
				return fail("LISTEN_PORT_INVALID", "listen_port 必须在 1 到 65535 之间。")
			}
		}
		if err := applyMCPDuration(args.WaitTimeout, &options.WaitTimeout); err != nil {
			return err
		}
		if _, err := parseTTL(options.TTL); err != nil {
			return err
		}
		if err := validateInstanceName(cloudInstanceName(options.Name)); err != nil {
			return err
		}
		fallthrough
	case "plan", "list":
		options.Region = defaultIfEmpty(args.Region, options.Region)
		if name == "list" {
			return nil
		}
		options.Zone, options.InstanceType, options.ImageID = args.Zone, args.InstanceType, args.ImageID
		return normalizeListenOptions(name, options)
	case "exec":
		options.RemoteCommand = args.Command
		return applyMCPTimeout(args.Timeout, &options.ExecTimeout)
	case "check":
		options.CheckURL = defaultIfEmpty(strings.TrimSpace(args.URL), options.CheckURL)
		return applyMCPTimeout(args.Timeout, &options.CheckTimeout)
	case "logs":
		if args.Lines != nil {
			options.Lines = *args.Lines
		}
		if options.Lines < 1 || options.Lines > 10000 {
			return fail("LOG_LINES_INVALID", "lines 必须在 1 到 10000 之间。")
		}
	case "stop":
		return nil
	case "restart":
		options.ListenHost = defaultIfEmpty(args.ListenHost, options.ListenHost)
		options.SSHBindAddress = defaultIfEmpty(args.SSHBindAddress, options.SSHBindAddress)
		if args.ListenPort != nil {
			options.ListenPort = *args.ListenPort
			if options.ListenPort < 1 || options.ListenPort > 65535 {
				return fail("LISTEN_PORT_INVALID", "listen_port 必须在 1 到 65535 之间。")
			}
		}
		return normalizeListenOptions("restart", options)
	case "terminate":
		options.Region = defaultIfEmpty(args.Region, options.Region)
		options.InstanceID = args.InstanceID
		options.Confirm = args.Confirmed
		if options.Region == "" || options.InstanceID == "" {
			return fail("ARGUMENT_INVALID", "terminate 需要 region 和 instance_id。")
		}
		return nil
	case "reap":
		options.ReapDryRun = args.DryRun
		return nil
	}
	return nil
}

func mcpTools(global commandOptions) []mcp.Tool {
	readOnly := map[string]any{"readOnlyHint": true}
	creates := map[string]any{"readOnlyHint": false, "destructiveHint": true}
	price := map[string]any{"type": "number", "description": "每小时价格上限，单位元"}
	text := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	boolean := func(description string) map[string]any {
		return map[string]any{"type": "boolean", "description": description}
	}
	integer := func(description string, maximum int) map[string]any {
		return map[string]any{"type": "integer", "description": description, "minimum": 1, "maximum": maximum}
	}
	tool := func(name, title, description string, annotations, properties map[string]any, required ...string) mcp.Tool {
		schema := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
		if len(required) > 0 {
			schema["required"] = required
		}
		return mcp.Tool{
			Name: name, Title: title, Description: description, InputSchema: schema, Annotations: annotations,
			Handler: func(ctx context.Context, raw json.RawMessage) (mcp.ToolResult, error) {
				args, err := decodeMCPArgs(raw, properties)
				if err != nil {
					return mcpResult(nil, err)
				}
				return mcpResult(callMCPTool(ctx, global, name, args))
			},
		}
	}
	return []mcp.Tool{
		tool("quickstart", "查看或执行首次代理创建流程",
			"默认返回完整步骤，不访问腾讯云。apply=true 时依次执行环境检查、选型、创建实例和出口验证，会创建按秒计费的抢占式实例。",
			creates, map[string]any{
				"ttl":        text("实例存活时间，例如 30m、2h、8h，默认 2h"),
				"max_hourly": price,
				"apply":      boolean("确认执行并创建计费资源，默认 false"),
			}),
		tool("plan", "查询低价抢占式机型",
			"扫描腾讯云可访问地域，返回按价格排序的 SPOTPAID 候选机型。不创建资源。",
			readOnly, map[string]any{
				"region":        text("只查询一个地域，例如 ap-guangzhou"),
				"zone":          text("只查询一个可用区"),
				"instance_type": text("只查询一个机型"),
				"image_id":      text("使用指定镜像，需要同时提供 region"),
				"max_hourly":    price,
			}),
		tool("up", "创建实例并启动 SOCKS5",
			"复用或创建抢占式实例，建立 SSH 隧道并启动本机 SOCKS5。返回实例 ID、SOCKS URL 和到期时间。",
			creates, map[string]any{
				"region":              text("只扫描一个地域"),
				"zone":                text("指定可用区，需要 region"),
				"instance_type":       text("指定 CVM 机型"),
				"image_id":            text("使用指定镜像，需要 region"),
				"max_hourly":          price,
				"ttl":                 text("实例存活时间，例如 2h。不传时使用配置文件中的 ttl"),
				"bandwidth":           integer("公网出带宽 Mbps，默认 10", 200),
				"name":                text("实例名称标签"),
				"listen_host":         text("SOCKS5 监听地址，默认 127.0.0.1"),
				"listen_port":         integer("SOCKS5 监听端口，默认 1080", 65535),
				"no_proxy":            boolean("创建实例但不启动本地 SOCKS5"),
				"wait_timeout":        text("等待实例和代理就绪的时间，例如 12m"),
				"ssh_source":          text("安全组 SSH 来源，默认 0.0.0.0/0 全开放，支持 auto、IPv4 或 CIDR"),
				"security_group_id":   text("复用已有安全组，需要同时提供 region"),
				"ssh_user":            text("SSH 用户名，默认 ubuntu"),
				"ssh_port":            integer("SSH 端口，默认 22；非 22 端口需要同时指定 image_id 和 region", 65535),
				"ssh_bind_address":    text("连接 SSH 使用的本机 IPv4"),
				"accept_new_host_key": boolean("首次连接时记录 SSH 主机键，默认 true"),
				"dry_run":             boolean("只选择候选机型，不创建资源"),
			}),
		tool("status", "查看实例和代理状态",
			"合并本地状态、代理进程和腾讯云实例状态，返回 active、SOCKS URL、TTL 和 watchdog。", readOnly, map[string]any{}),
		tool("exec", "执行远程命令", "在实例上执行一次性命令，返回 exit_code、stdout、stderr 和耗时。",
			map[string]any{"readOnlyHint": false}, map[string]any{
				"command": text("要执行的远程命令"),
				"timeout": text("超时，例如 30s，默认不限制"),
			}, "command"),
		tool("check", "验证代理出口 IP", "通过本机 SOCKS5 请求出口 IP 服务，返回状态码、出口 IP 和耗时。",
			readOnly, map[string]any{
				"url":     text("返回出口 IP 的 HTTP 地址，默认 https://api.ipify.org"),
				"timeout": text("请求超时，例如 10s，默认 15s"),
			}),
		tool("down", "停止代理并终止资源", "停止本地代理，终止状态文件中的实例，删除安全组。工具调用必须传 confirmed=true。",
			map[string]any{"destructiveHint": true}, map[string]any{"confirmed": boolean("确认终止云资源")}, "confirmed"),
		tool("logs", "读取代理日志", "读取代理日志最后若干行。", readOnly,
			map[string]any{"lines": integer("读取最后 N 行，默认 200", 10000)}),
		tool("doctor", "检查运行环境", "检查状态目录、凭据、代理状态和端口。", readOnly, map[string]any{}),
		tool("regions", "列出可访问地域", "列出当前凭据可访问的腾讯云地域。", readOnly, map[string]any{}),
		tool("list", "列出托管实例", "合并状态文件与腾讯云 ManagedBy=tct 标签实例。", readOnly,
			map[string]any{"region": text("只查询一个地域")}),
		tool("stop", "停止本地 SOCKS5 代理", "停止本地代理进程，保留云实例和状态文件。",
			map[string]any{"readOnlyHint": false}, map[string]any{}),
		tool("restart", "重启本地 SOCKS5 代理", "使用状态文件中的实例重新启动 SOCKS5 代理，可调整监听地址和端口。",
			map[string]any{"readOnlyHint": false}, map[string]any{
				"listen_host":      text("SOCKS5 监听地址，默认 127.0.0.1"),
				"listen_port":      integer("SOCKS5 监听端口，默认 1080", 65535),
				"ssh_bind_address": text("连接 SSH 使用的本机 IPv4"),
			}),
		tool("terminate", "终止指定实例", "终止带 ManagedBy=tct 标签的腾讯云实例。调用必须传 confirmed=true。",
			map[string]any{"destructiveHint": true}, map[string]any{
				"region":      text("实例所在地域，例如 ap-guangzhou"),
				"instance_id": text("腾讯云实例 ID，例如 ins-xxxx"),
				"confirmed":   boolean("确认终止云资源"),
			}, "region", "instance_id", "confirmed"),
		tool("reap", "清理超过 TTL 的实例", "检查状态文件中的到期时间，终止过期实例并停止代理；dry_run=true 时只报告。",
			map[string]any{"destructiveHint": true}, map[string]any{
				"dry_run": boolean("只报告过期实例，不执行终止"),
			}),
	}
}

func mcpJSON(data any, err error) (string, error) {
	if err != nil {
		return "", err
	}
	encoded, err := json.MarshalIndent(data, "", "  ")
	return string(encoded), err
}

func mcpResources(global commandOptions) []mcp.Resource {
	catalog := sync.OnceValues(func() (string, error) {
		return mcpJSON(commandCatalog(), nil)
	})
	resource := func(name, title, description, mime string, handler func(context.Context) (string, error)) mcp.Resource {
		return mcp.Resource{
			URI: "tct://" + name, Name: name, Title: title, Description: description, MIMEType: mime, Handler: handler,
		}
	}
	status := func(ctx context.Context) (string, error) {
		return mcpJSON(callMCPTool(ctx, global, "status", mcpToolArgs{}))
	}
	state := func(context.Context) (string, error) {
		filePaths, err := resolvePaths(global.StateDir)
		if err != nil {
			return "", err
		}
		machine, err := loadMachineState(filePaths.StateFile)
		if err != nil || machine == nil {
			return mcpJSON(nil, err)
		}
		return mcpJSON(instanceViewOf(machine), nil)
	}
	return []mcp.Resource{
		resource("status", "实例和代理状态", "读取 tct status 的 JSON 数据。", "application/json", status),
		resource("commands", "命令目录", "读取全部命令、参数和示例。", "application/json",
			func(context.Context) (string, error) { return catalog() }),
		resource("state", "本地状态", "读取本地实例状态，密码字段已剔除。", "application/json", state),
		resource("skill", "tct Agent Skill", "完整的 tct 操作手册，包含标准流程、成本规则、错误码和安装方法。", "text/markdown",
			func(context.Context) (string, error) { return embeddedSkill, nil }),
	}
}

func mcpPrompts() []mcp.Prompt {
	return []mcp.Prompt{
		{
			Name:        "open-cheap-proxy",
			Title:       "开通低价代理",
			Description: "按预算创建抢占式实例并启动 SOCKS5。",
			Arguments: []mcp.PromptArgument{
				{Name: "budget", Description: "每小时价格上限，例如 0.08"},
				{Name: "ttl", Description: "实例存活时间，例如 2h"},
			},
			Handler: func(ctx context.Context, args map[string]string) ([]mcp.Content, error) {
				budget := defaultIfEmpty(args["budget"], "0.08")
				ttl := defaultIfEmpty(args["ttl"], "2h")
				text := fmt.Sprintf(`使用 tct 开通一个低价的腾讯云代理。

1. 调用 plan 工具，参数 max_hourly=%s，读取返回结果中的 recommended。
2. 调用 up 工具，参数 max_hourly=%s、ttl=%s。
3. 确认返回的 socks_url 和 expires_at。
4. 调用 check 工具，确认 status_code 为 2xx 且 exit_ip 包含有效的出口 IP。验证失败时报告错误。
5. 告诉用户 SOCKS URL、出口 IP 验证结果、实例 ID、地域和到期时间。
6. 任务结束时调用 down，参数 confirmed=true。`, budget, budget, ttl)
				return []mcp.Content{{Type: "text", Text: text}}, nil
			},
		},
		{
			Name:        "diagnose-proxy",
			Title:       "诊断代理",
			Description: "检查实例、代理和日志，定位故障。",
			Handler: func(context.Context, map[string]string) ([]mcp.Content, error) {
				text := `使用 tct 诊断本地代理。

1. 调用 status 工具，检查 active、proxy.state 和 cloud.state。
2. 若 proxy.state 不是 running，调用 logs 工具读取最后 200 行。
3. 调用 doctor 工具检查凭据、状态目录和端口。
4. 需要恢复代理时调用 up 工具，复用现有实例并重启 SOCKS5。
5. 需要销毁资源时调用 down 工具，参数 confirmed=true。
6. 需要只停本地代理时调用 stop 工具，需要恢复代理时调用 restart 工具，需要重建实例时调用 down 后再调用 up。
7. 汇总实例 ID、地域、SOCKS URL、错误码和下一步命令。`
				return []mcp.Content{{Type: "text", Text: text}}, nil
			},
		},
	}
}

func mcpSnippetKey(client string) string {
	if strings.EqualFold(client, "claude-code") {
		return "install_command"
	}
	return "snippet"
}

func mcpConfigStructured(client string, global commandOptions) (map[string]any, *Error) {
	name := strings.ToLower(client)
	switch name {
	case "claude-desktop", "claude_desktop":
		name = "claude"
	case "vs-code":
		name = "vscode"
	}
	command, args := mcpLaunchCommand(global)
	var snippet string
	switch name {
	case "codex":
		quoted := make([]string, len(args))
		for index, value := range args {
			quoted[index] = strconv.Quote(value)
		}
		snippet = fmt.Sprintf("[mcp_servers.tct]\ncommand = %q\nargs = [%s]\n", command, strings.Join(quoted, ", "))
	case "claude-code":
		parts := []string{"claude mcp add tct --", shellQuote(command), shellQuote(args[0])}
		for index := 1; index+1 < len(args); index += 2 {
			parts = append(parts, args[index], shellQuote(args[index+1]))
		}
		snippet = strings.Join(parts, " ") + "\n"
	case "claude", "cursor", "vscode":
		section, transport := "mcpServers", ""
		if name == "vscode" {
			section, transport = "servers", "      \"type\": \"stdio\",\n"
		}
		encoded, _ := json.Marshal(args)
		snippet = fmt.Sprintf(`{
  %q: {
    "tct": {
%s      "command": %q,
      "args": %s
    }
  }
}
`, section, transport, command, encoded)
	default:
		return nil, fail("MCP_CLIENT_UNKNOWN", "未知客户端：%s。可用 codex、claude、claude-desktop、claude_desktop、claude-code、cursor、vscode、vs-code。", client)
	}
	return map[string]any{
		"client":            name,
		"config":            map[string]any{"transport": "stdio", "command": command, "args": args},
		mcpSnippetKey(name): snippet,
	}, nil
}

// mcpLaunchCommand 返回客户端应启动的 tct 路径和参数。
func mcpLaunchCommand(global commandOptions) (string, []string) {
	tctPath, err := os.Executable()
	if err != nil || tctPath == "" {
		tctPath = "tct"
	}
	args := []string{"mcp"}
	addPath := func(flag, value string) {
		if strings.TrimSpace(value) == "" {
			return
		}
		if expanded, expandErr := expandPath(strings.TrimSpace(value)); expandErr == nil {
			value = expanded
		} else if absolute, absErr := filepath.Abs(value); absErr == nil {
			value = absolute
		}
		args = append(args, flag, value)
	}
	addPath("--config", global.ConfigPath)
	addPath("--state-dir", global.StateDir)
	addPath("--credentials", global.CredentialsPath)
	return tctPath, args
}

func applyMCPDuration(value string, target *time.Duration) error {
	if value == "" {
		return nil
	}
	duration, err := time.ParseDuration(value)
	if err != nil {
		return fail("DURATION_INVALID", "时间格式无效：%s。使用 30s、5m、2h。", value)
	}
	if duration <= 0 {
		return fail("DURATION_INVALID", "时间必须大于零：%s", value)
	}
	*target = duration
	return nil
}

func applyMCPTimeout(value string, target *time.Duration) error {
	if value == "" {
		return nil
	}
	duration, err := time.ParseDuration(value)
	if err != nil {
		return fail("DURATION_INVALID", "时间格式无效：%s。使用 30s、5m、2h。", value)
	}
	if duration < 0 {
		return fail("DURATION_INVALID", "时间不能为负数：%s", value)
	}
	*target = duration
	return nil
}
