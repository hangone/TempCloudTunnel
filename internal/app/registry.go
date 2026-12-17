package app

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/hangone/TempCloudTunnel/internal/completion"
	"github.com/hangone/TempCloudTunnel/internal/config"
)

type flagSpec struct {
	Name, Short    string
	Value, Default string
	Description    string
}

type commandSpec struct {
	Name, Summary, Usage       string
	Description, Category      string
	Arguments                  []string
	Destructive, RequiresCloud bool
	Interactive                bool
	Examples                   []string
	Flags                      []flagSpec
}

var globalFlags = []flagSpec{
	{Name: "config", Value: "PATH", Description: "配置文件路径，默认 ~/.config/tct/config.json"},
	{Name: "state-dir", Value: "PATH", Description: "运行状态目录，默认 ~/.local/state/tct"},
	{Name: "credentials", Value: "PATH", Description: "腾讯云凭据 JSON 文件"},
	{Name: "output", Value: "MODE", Description: "输出格式：auto、text 或 json"},
	{Name: "text", Description: "强制输出中文文本"},
	{Name: "json", Description: "强制输出 JSON"},
	{Name: "help", Short: "h", Description: "显示命令帮助"},
	{Name: "version", Description: "显示版本"},
}

var (
	maxHourlyFlag   = flagSpec{Name: "max-hourly", Value: "PRICE", Description: "每小时价格上限，单位元"}
	queryRegionFlag = flagSpec{Name: "region", Value: "REGION", Description: "只查询一个地域"}
	listenHostFlag  = flagSpec{Name: "listen-host", Value: "HOST", Default: defaultListenHost, Description: "SOCKS5 监听地址"}
	listenPortFlag  = flagSpec{Name: "listen-port", Value: "PORT", Default: "1080", Description: "SOCKS5 监听端口"}
	sshBindFlag     = flagSpec{Name: "ssh-bind-address", Value: "IP", Description: "连接 SSH 时使用的本机 IPv4"}
	remoteSSHFlags  = []flagSpec{
		sshBindFlag,
		{Name: "accept-new-host-key", Description: "记录首次连接的主机键，默认开启"},
		{Name: "wait-timeout", Value: "DURATION", Default: "12m", Description: "等待实例创建和 SSH 就绪的时间"},
	}
)

var commandSpecs = []commandSpec{
	{Name: "quickstart", Category: "入门", Summary: "按向导完成首次代理创建",
		Description: "先显示配置、体检、选型和创建步骤。默认不创建资源，加 --yes 才执行完整流程。跑完后运行 eval \"$(tct env)\" 启用代理，任务结束运行 tct down。",
		Examples:    []string{"tct quickstart", "tct quickstart --ttl 2h", "tct quickstart --ttl 30m --yes"},
		Flags: []flagSpec{
			{Name: "ttl", Value: "DURATION", Default: defaultQuickstartTTL, Description: "实例存活时间，例如 30m、2h、8h"},
			maxHourlyFlag,
			{Name: "yes", Description: "确认执行并创建按秒计费的抢占式实例"},
		},
	},
	{Name: "tui", Category: "入门", Summary: "打开交互式控制面板", Interactive: true,
		Description: "在终端显示实例、代理、云端状态、SOCKS URL、到期时间和快捷动作。面板内按 n 创建实例，r 刷新，c 检查出口，s 打开 shell，l 查看日志，d 销毁。需要交互式终端。加 --json 返回同一份面板状态快照。",
		Examples:    []string{"tct tui", "tct tui --json"},
	},
	{Name: "init", Category: "入门", Summary: "配置腾讯云凭据和默认参数",
		Description: "引导写入 SecretId、SecretKey 和默认配置，验证凭据后保存为 0600 文件。默认凭据路径 ~/.config/tct/credentials.json。",
		Examples:    []string{"tct init", "tct init --secret-id AKID... --secret-key ... --non-interactive", "tct init --force"},
		Flags: []flagSpec{
			{Name: "secret-id", Value: "ID", Description: "腾讯云 SecretId"},
			{Name: "secret-key", Value: "KEY", Description: "腾讯云 SecretKey"},
			{Name: "token", Value: "TOKEN", Description: "腾讯云临时凭据 Token"},
			{Name: "force", Description: "覆盖已有凭据文件，并把配置文件重置为默认值"},
			{Name: "skip-verify", Description: "跳过凭据验证"},
			{Name: "non-interactive", Description: "不读取提示，缺少参数时报错"},
		},
	},
	{Name: "plan", Category: "实例", Summary: "查询低价抢占式机型", RequiresCloud: true,
		Description: "扫描账号可访问地域，返回按小时价、库存、地域排序的 SPOTPAID 候选机型，不创建资源。",
		Examples:    []string{"tct plan", "tct plan --region ap-guangzhou", "tct plan --max-hourly 0.08"},
		Flags: []flagSpec{
			queryRegionFlag,
			{Name: "zone", Value: "ZONE", Description: "只查询一个可用区，需要 --region"},
			{Name: "instance-type", Value: "TYPE", Description: "只查询一个机型"},
			{Name: "image-id", Value: "ID", Description: "使用指定镜像，需要 --region"},
			maxHourlyFlag,
		},
	},
	{Name: "up", Category: "实例", Summary: "创建实例并启动 SOCKS5", RequiresCloud: true,
		Description: "复用运行中的实例，或创建新的抢占式实例，建立 SSH 隧道并在本机启动 SOCKS5 代理。",
		Examples:    []string{"tct up --ttl 2h", "tct up --max-hourly 0.08 --listen-port 1080", "tct up --dry-run", "tct up --no-proxy"},
		Flags: []flagSpec{
			{Name: "region", Value: "REGION", Description: "只扫描一个地域"},
			{Name: "zone", Value: "ZONE", Description: "指定可用区，需要 --region"},
			{Name: "instance-type", Value: "TYPE", Description: "指定 CVM 机型"},
			{Name: "image-id", Value: "ID", Description: "指定镜像，需要 --region"},
			maxHourlyFlag,
			{Name: "ttl", Value: "DURATION", Description: "实例存活时间，例如 30m、2h、8h"},
			{Name: "bandwidth", Value: "MBPS", Default: "10", Description: "公网出带宽，单位 Mbps"},
			{Name: "ssh-source", Value: "SOURCE", Default: defaultSSHSource, Description: "安全组 SSH 来源，0.0.0.0/0 全开放，支持 auto 或 IPv4/CIDR"},
			{Name: "security-group-id", Value: "ID", Description: "复用安全组，需要 --region"},
			{Name: "name", Value: "NAME", Default: "TempCloudTunnel", Description: "实例名称，自动追加 TempCloudTunnel- 前缀"},
			listenHostFlag,
			listenPortFlag,
			{Name: "ssh-user", Value: "USER", Default: "ubuntu", Description: "SSH 用户名"},
			{Name: "ssh-port", Value: "PORT", Default: "22", Description: "SSH 端口"},
			sshBindFlag,
			{Name: "accept-new-host-key", Description: "首次连接时记录 SSH 主机键，默认开启"},
			{Name: "wait-timeout", Value: "DURATION", Default: "12m", Description: "等待实例公网 IP、SSH 就绪和代理启动的总时长"},
			{Name: "dry-run", Description: "只选择候选机型，不创建资源"},
			{Name: "no-proxy", Description: "创建实例但不启动本地 SOCKS5"},
		},
	},
	{Name: "status", Category: "运行", Summary: "查看实例、代理和到期时间", RequiresCloud: true,
		Description: "合并本地状态、代理进程和腾讯云实例状态，输出 active、SOCKS URL、TTL 和 watchdog 信息。",
		Examples:    []string{"tct status", "tct status --json"},
	},
	{Name: "list", Category: "实例", Summary: "列出本地和云端托管实例", RequiresCloud: true,
		Description: "合并状态文件与腾讯云 ManagedBy=tct 标签实例，标记 orphan。",
		Examples:    []string{"tct list", "tct list --region ap-guangzhou"},
		Flags:       []flagSpec{queryRegionFlag},
	},
	{Name: "stop", Category: "运行", Summary: "停止本地 SOCKS5 代理",
		Description: "停止本地代理进程，保留云实例和状态文件，之后可以 restart。",
		Examples:    []string{"tct stop", "tct stop --json"},
	},
	{Name: "restart", Category: "运行", Summary: "重启本地 SOCKS5 代理",
		Description: "使用状态文件中的实例和端口重新启动本地 SOCKS5 代理。",
		Examples:    []string{"tct restart", "tct restart --listen-port 1081"},
		Flags:       []flagSpec{listenHostFlag, listenPortFlag, sshBindFlag},
	},
	{Name: "down", Category: "实例", Summary: "停止代理并终止云资源", Destructive: true, RequiresCloud: true,
		Description: "停止本地代理，终止状态文件记录的实例，删除本次创建的安全组。",
		Examples:    []string{"tct down", "tct down --json"},
	},
	{Name: "terminate", Category: "实例", Summary: "终止指定实例", Destructive: true, RequiresCloud: true,
		Description: "按实例 ID 终止腾讯云实例。实例必须带 ManagedBy=tct 标签，命令要求 --yes。",
		Usage:       "tct terminate --region REGION --instance-id ID --yes [选项]",
		Examples:    []string{"tct terminate --region ap-guangzhou --instance-id ins-xxxx --yes"},
		Flags: []flagSpec{
			{Name: "region", Value: "REGION", Description: "实例所在地域"},
			{Name: "instance-id", Value: "ID", Description: "腾讯云实例 ID"},
			{Name: "yes", Description: "确认终止实例"},
		},
	},
	{Name: "reap", Category: "实例", Summary: "清理超过 TTL 的实例", Destructive: true, RequiresCloud: true,
		Description: "检查状态文件中的到期时间，终止过期实例并停止代理。配合 cron 可以实现自动回收。",
		Examples:    []string{"tct reap", "tct reap --dry-run"},
		Flags:       []flagSpec{{Name: "dry-run", Description: "只报告过期实例，不执行终止"}},
	},
	{Name: "shell", Category: "远程", Summary: "打开交互式 SSH shell", RequiresCloud: true, Interactive: true,
		Description: "复用或创建实例，打开带 PTY 的交互式 SSH shell，支持窗口尺寸同步。",
		Examples:    []string{"tct shell", "tct shell --wait-timeout 20m"},
		Flags:       remoteSSHFlags,
	},
	{Name: "exec", Category: "远程", Summary: "执行一次性远程命令", RequiresCloud: true,
		Description: "在实例上执行一次性命令，保留远端退出码，区分 stdout 和 stderr，可选实时输出和超时。",
		Usage:       "tct exec [选项] -- COMMAND [ARG...]",
		Examples: []string{
			"tct exec -- uname -a",
			"tct exec --text -- systemctl --failed",
			"tct exec --stream -- apt-get update",
			"tct exec --timeout 30s -- curl -s https://api.ipify.org",
		},
		Flags: slices.Concat([]flagSpec{
			{Name: "stream", Description: "实时转发 stdout 和 stderr，优先于 JSON 输出"},
			{Name: "timeout", Value: "DURATION", Description: "远程命令超时，例如 30s、5m"},
		}, remoteSSHFlags),
	},
	{Name: "check", Category: "诊断", Summary: "验证代理出口 IP",
		Description: "通过本地 SOCKS5 代理请求出口 IP 服务，验证代理链路和出口地址。",
		Examples:    []string{"tct check", "tct check --url https://api.ipify.org --timeout 10s"},
		Flags: []flagSpec{
			{Name: "url", Value: "URL", Default: defaultCheckURL, Description: "返回出口 IP 的 HTTP 地址"},
			{Name: "timeout", Value: "DURATION", Default: "15s", Description: "请求超时"},
			listenHostFlag,
			listenPortFlag,
		},
	},
	{Name: "env", Category: "运行", Summary: "输出代理环境变量",
		Description: "生成 sh、fish 或 PowerShell 的代理环境变量脚本，便于当前 shell 直接使用。",
		Examples:    []string{"eval \"$(tct env)\"", "tct env --shell fish | source", "tct env --shell powershell"},
		Flags: []flagSpec{
			{Name: "shell", Value: "SHELL", Default: "sh", Description: "输出格式：sh、bash、zsh、fish、powershell、pwsh"},
			listenHostFlag,
			listenPortFlag,
		},
	},
	{Name: "logs", Category: "诊断", Summary: "读取代理日志",
		Description: "读取代理日志最后若干行，支持持续跟随。--follow 与 --json 同时使用时仍输出文本流。",
		Examples:    []string{"tct logs", "tct logs --lines 500 --text", "tct logs --follow", "tct logs --follow --json"},
		Flags: []flagSpec{
			{Name: "lines", Value: "N", Default: "200", Description: "读取最后 N 行"},
			{Name: "follow", Description: "持续输出新日志"},
		},
	},
	{Name: "doctor", Category: "诊断", Summary: "检查环境、凭据和端口",
		Description: "检查状态目录、凭据、在线认证、代理状态和监听端口，输出 ready。",
		Examples:    []string{"tct doctor", "tct doctor --json", "tct doctor --offline"},
		Flags:       []flagSpec{listenHostFlag, listenPortFlag, {Name: "offline", Description: "跳过在线凭据检查"}},
	},
	{Name: "regions", Category: "诊断", Summary: "列出可访问地域", RequiresCloud: true,
		Description: "列出当前腾讯云账号可访问的地域。",
		Examples:    []string{"tct regions", "tct regions --json"},
	},
	{Name: "config", Category: "配置", Summary: "读写用户配置",
		Description: "管理 ~/.config/tct/config.json，支持读取、修改、重置配置，也支持查看当前配置键。",
		Usage:       "tct config path|show|get KEY|set KEY VALUE|init",
		Arguments:   []string{"path", "show", "get", "set", "init"},
		Examples:    []string{"tct config path", "tct config show", "tct config set max_hourly 0.08", "tct config get listen_port"},
	},
	{Name: "completion", Category: "集成", Summary: "生成 shell 补全脚本",
		Description: "输出对应 shell 的补全脚本，包含子命令、选项和枚举值。",
		Usage:       "tct completion bash|zsh|fish|powershell|pwsh",
		Arguments:   []string{"bash", "zsh", "fish", "powershell", "pwsh"},
		Examples: []string{
			"tct completion zsh > ~/.zfunc/_tct",
			"tct completion bash > /etc/bash_completion.d/tct",
			"tct completion fish | source",
		},
	},
	{Name: "commands", Category: "集成", Summary: "输出机器可读命令目录",
		Description: "输出所有命令、参数、示例和退出码，供 Agent 构建调用。",
		Usage:       "tct commands",
		Examples:    []string{"tct commands", "tct commands | jq '.data.commands[].name'"},
	},
	{Name: "guide", Category: "集成", Summary: "查看内置教程",
		Description: "在终端阅读快速开始、凭据、Agent、MCP、Skill 和排错教程。",
		Usage:       "tct guide [quickstart|credentials|agent|mcp|skill|troubleshooting]",
		Arguments:   guideTopics(),
		Examples:    []string{"tct guide", "tct guide quickstart", "tct guide mcp", "tct guide troubleshooting"},
	},
	{Name: "skill", Category: "集成", Summary: "查看和安装 Agent Skill",
		Description: "输出内置的 tct Skill，显示客户端安装路径，或把 SKILL.md 安装到 Codex、Claude Code 或项目目录。",
		Usage:       "tct skill show|path|install [选项]",
		Arguments:   []string{"show", "path", "install"},
		Examples: []string{
			"tct skill show",
			"tct skill path --client codex",
			"tct skill install --client codex",
			"tct skill install --client claude",
			"tct skill install --project",
		},
		Flags: slices.Clone(skillFlagSpecs),
	},
	{Name: "mcp", Category: "集成", Summary: "启动 MCP stdio 服务",
		Description: "把 tct 的能力暴露为 MCP 工具、资源和提示词，供 Codex、Claude、Cursor 等客户端调用。",
		Usage:       "tct mcp [--print-config CLIENT]",
		Examples: []string{
			"tct mcp",
			"tct mcp --print-config codex",
			"tct mcp --print-config claude",
			"tct commands | jq '.data.mcp.tools'",
		},
		Flags: []flagSpec{
			{Name: "print-config", Value: "CLIENT", Description: "打印客户端配置，可选 codex、claude（claude-desktop、claude_desktop）、claude-code、cursor、vscode（vs-code）"},
		},
	},
	{Name: "help", Category: "入门", Summary: "显示命令帮助",
		Description: "显示总览、某个命令或命令子操作的完整帮助。help 始终输出文本，用于人类阅读。",
		Usage:       "tct help [COMMAND [SUBCOMMAND]]",
		Examples:    []string{"tct help", "tct help up", "tct help config get", "tct help guide mcp", "tct help quickstart"},
	},
}

var commandNames = buildCommandNames()

func init() {
	for index := range commandSpecs {
		spec := &commandSpecs[index]
		if spec.Usage == "" {
			spec.Usage = "tct " + spec.Name + " [选项]"
		}
	}
	findCommandSpec("help").Arguments = sortedCommandNames()
}

func buildCommandNames() map[string]bool {
	names := make(map[string]bool, len(commandSpecs))
	for _, spec := range commandSpecs {
		names[spec.Name] = true
	}
	return names
}

func findCommandSpec(name string) *commandSpec {
	for index := range commandSpecs {
		if commandSpecs[index].Name == name {
			return &commandSpecs[index]
		}
	}
	return nil
}

func printHelp(writer io.Writer) {
	page := newHelpPage(writer)
	page.title()
	page.line("用法：tct [全局选项] COMMAND [命令选项]", "tct help up 查看参数和示例")
	fmt.Fprintln(writer, "  tct --version\n\n入门")
	page.line("  tct 或 tct tui 打开交互面板", "tct guide 教程  tct help guide 目录")
	fmt.Fprintln(writer)
	page.task("选型创建", "regions", "plan", "up")
	page.task("管理代理", "status", "env", "stop", "restart")
	page.task("远程执行", "shell", "exec")
	page.task("排查问题", "doctor", "check", "logs")
	page.task("管理实例", "list", "reap", "terminate")
	page.task("配置接入", "completion", "config", "commands", "mcp", "skill")
	fmt.Fprintln(writer, "\n常用流程：")
	steps := textRows{{"tct quickstart", "只预览步骤，首次创建前用 tct init 配置凭据"}}
	if page.width < 70 {
		steps = textRows{{"tct quickstart", "只预览步骤"}, {"tct init", "配置腾讯云凭据"}}
	}
	page.rows(append(steps, textRows{
		{"tct quickstart --yes", "创建并按秒计费"},
		{`eval "$(tct env)"`, "启用代理"},
		{"tct down", "停止并清理资源"},
	}...))
	fmt.Fprintln(writer)
	if page.width < 80 {
		fmt.Fprintln(writer, "默认终端显示中文，管道和文件用 JSON。")
		fmt.Fprintln(writer, "env 和 completion 输出脚本。\nguide 和 help 输出说明文本。")
	} else {
		fmt.Fprintln(writer, "在终端里直接运行时默认输出中文表格和状态面板。写入管道或文件时默认输出 JSON。")
		fmt.Fprintln(writer, "`env` 输出 shell 脚本  `completion` 输出补全脚本  `guide` 和 `help` 输出说明文本")
	}
	page.globalFlags()
}

func printWelcome(writer io.Writer) {
	page := newHelpPage(writer)
	page.title()
	fmt.Fprintln(writer, "终端里运行 tct 或 tct tui 打开交互面板。")
	fmt.Fprintln(writer, "\n第一次使用")
	page.rows(textRows{
		{"tct quickstart", "只预览创建步骤"},
		{"tct init", "配置腾讯云凭据"},
		{"tct plan", "查看机型和小时价"},
	})
	fmt.Fprintln(writer, "\n创建和清理")
	fmt.Fprintln(writer, "  实例按秒计费，公网流量另计。")
	page.rows(textRows{
		{"tct quickstart --yes", "创建，默认 " + defaultQuickstartTTL},
		{`eval "$(tct env)"`, "Bash/Zsh 启用"},
		{"tct check", "验证出口 IP"},
		{"tct down", "停止并清理资源"},
	})
	fmt.Fprintln(writer, "\n查看帮助")
	page.rows(textRows{
		{"tct guide", "快速开始"},
		{"tct help", "按任务找命令"},
		{"tct help up", "参数和示例"},
		{"tct skill install --help", "安装 Skill"},
	})
}

func (page helpPage) options(command string, flags []flagSpec) {
	if len(flags) == 0 {
		return
	}
	if command != "up" {
		page.flags("命令选项", flags)
		return
	}
	var cost, instance, proxy, ssh []flagSpec
	for _, flag := range flags {
		switch flag.Name {
		case "ttl", "max-hourly", "dry-run":
			cost = append(cost, flag)
		case "listen-host", "listen-port", "no-proxy":
			proxy = append(proxy, flag)
		case "ssh-source", "security-group-id", "ssh-user", "ssh-port", "ssh-bind-address", "accept-new-host-key", "wait-timeout":
			ssh = append(ssh, flag)
		default:
			instance = append(instance, flag)
		}
	}
	page.flags("预算和时限", cost)
	page.flags("实例和地域", instance)
	page.flags("本地代理", proxy)
	page.flags("SSH 和安全组", ssh)
}

func printCommandHelp(writer io.Writer, name string) {
	printCommandHelpFor(writer, name, "")
}

func printCommandHelpFor(writer io.Writer, name, subcommand string) {
	spec := findCommandSpec(name)
	if spec == nil {
		fmt.Fprintf(writer, "未知命令：%s。\n运行 tct --help 查看命令列表。\n", name)
		return
	}
	if subcommand != "" {
		printSubcommandHelp(writer, spec, subcommand)
		return
	}
	page := newHelpPage(writer)
	usage := spec.Usage
	switch name {
	case "guide":
		usage = "tct guide [主题]"
	case "config":
		usage = "tct config 操作 [键] [值]"
	case "completion":
		usage = "tct completion SHELL"
	case "terminate":
		usage = "tct terminate [选项]"
	case "exec":
		usage = "tct exec [选项] -- CMD [ARG...]"
	}
	fmt.Fprintf(writer, "用法：%s\n", usage)
	examples := spec.Examples
	switch name {
	case "guide":
		fmt.Fprintln(writer, "直接运行 tct guide 打开快速开始。\n\n"+guideIndex)
		examples = nil
	case "quickstart":
		page.line("默认只预览步骤。", "首次使用先运行 tct init 配置凭据。")
		page.line("加 --yes 创建实例并检查出口。", "实例按秒计费，公网流量另计。")
		examples = []string{"tct quickstart --ttl 30m", "tct quickstart --ttl 30m --yes", `eval "$(tct env)"`, "tct down"}
	case "tui":
		fmt.Fprintln(writer, "交互终端里运行 tct 打开面板。")
		page.line("上下键选择，回车执行。", "按 ? 查看帮助，按 q 退出。")
		fmt.Fprintln(writer, "\n快捷键")
		page.rows(textRows{
			{"准备", "i 配置凭据  p 查价  v 诊断"},
			{"创建", "n 选时长，左右调整，n 确认"},
			{"检查", "r 刷新  c 检查出口  l 查看日志"},
			{"代理", "x 暂停本地代理  u 恢复"},
			{"远程", "s 打开 SSH shell"},
			{"清理", "d 核对实例，再按 d 销毁"},
		})
		fmt.Fprintln(writer, "  Esc 取消操作。暂停代理后实例仍计费。")
		fmt.Fprintln(writer, "\n读取面板快照\n  tct tui --json")
		examples = nil
	case "init":
		page.line("验证腾讯云凭据，以 0600 权限保存到", "~/.config/tct/credentials.json")
		examples = []string{"tct init", "tct guide credentials"}
	case "up":
		page.line("复用实例或创建按秒计费的实例。", "默认启动本地 SOCKS5 代理。")
		page.line("用 --ttl 设置回收时间。", "任务结束运行 tct down。")
		examples = []string{"tct up --dry-run", "tct up --ttl 2h --max-hourly 0.08"}
	case "plan":
		page.line("只查询抢占式机型。", "按小时价、库存和地域排序。")
	case "status":
		fmt.Fprintln(writer, "查看实例、代理地址和自动回收时间。")
	case "list":
		page.line("列出本地记录和云端托管实例。", "orphan 表示仅在云端找到的实例。")
	case "stop":
		page.line("只停本地代理，云实例继续计费。", "运行 tct restart 恢复代理。")
	case "restart":
		fmt.Fprintln(writer, "用已有实例重启本地 SOCKS5 代理。")
	case "down":
		page.line("停止本地代理，终止当前实例。", "同时删除本次创建的安全组。")
	case "terminate":
		page.line("按地域和实例 ID 终止实例。", "实例须带 ManagedBy=tct 标签。")
		fmt.Fprintln(writer, "必填项  --region  --instance-id  --yes")
		if displayWidth(examples[0])+2 > page.width {
			examples = []string{strings.Replace(examples[0], " --instance-id", " \\\n    --instance-id", 1)}
		}
	case "reap":
		fmt.Fprintln(writer, "终止超过 TTL 的实例并停止代理。")
		examples = []string{"tct reap --dry-run", "tct reap"}
	case "shell":
		page.line("打开交互式 SSH shell。", "按需创建计费实例。")
	case "check":
		fmt.Fprintln(writer, "通过本地 SOCKS5 代理验证出口 IP。")
		examples = []string{"tct check", "tct check --timeout 10s"}
	case "env":
		fmt.Fprintln(writer, "在当前 shell 启用代理环境变量。")
	case "logs":
		page.line("查看最近的代理日志。", "--follow 优先于 --json，输出文本流。")
		examples = []string{"tct logs --lines 50", "tct logs --follow"}
	case "doctor":
		page.line("检查环境、凭据、代理和端口。", "ready 表示环境就绪。")
	case "regions":
		fmt.Fprintln(writer, "列出账号可用的腾讯云地域。")
	case "config":
		page.line("管理 ~/.config/tct/config.json。", "运行 tct help config get 查看配置键。")
		fmt.Fprintln(writer, "\n可用操作")
		page.rows(textRows{{"path", "查看路径"}, {"show", "查看配置"}, {"get KEY", "读取配置"}, {"set KEY VALUE", "修改配置"}, {"init", "重置为默认值"}})
		examples = []string{"tct config get listen_port", "tct config set max_hourly 0.08"}
	case "completion":
		page.line("生成 shell 补全脚本。", "支持 bash、zsh、fish、powershell、pwsh")
		examples = []string{"tct completion zsh > ~/.zfunc/_tct", "tct completion fish | source"}
	case "commands":
		fmt.Fprintln(writer, "查看命令、选项、示例和退出码。")
		examples = []string{"tct commands --json", "tct guide agent"}
	case "skill":
		page.line("查看和安装 Agent Skill。", "运行 tct help skill install 查看选项。")
		examples = []string{"tct skill show", "tct skill path", "tct skill install --client codex"}
	case "exec":
		page.line("在实例上执行 -- 后的命令。", "保留远端退出码、stdout 和 stderr。")
		examples = spec.Examples[:3]
	case "mcp":
		page.line("启动 MCP stdio 服务。", "运行 tct guide mcp 查看客户端配置。")
		page.line("  codex claude claude-desktop", "claude_desktop claude-code", "cursor vscode vs-code")
		examples = spec.Examples[:2]
	case "help":
		fmt.Fprintln(writer, "查看命令或子命令的参数和示例。")
		examples = spec.Examples[:3]
	}
	if spec.Destructive {
		fmt.Fprintln(writer, "清理云资源前请核对实例 ID 和地域。")
	}
	if spec.RequiresCloud {
		fmt.Fprintln(writer, "首次使用请运行 tct init 配置云凭据。")
	}
	if spec.Interactive && name != "tui" {
		fmt.Fprintln(writer, "需要交互式终端。脚本请用 tct exec。")
	}
	page.examples(examples)
	page.options(name, spec.Flags)
	fmt.Fprintln(writer)
	page.globalFlags()
}

func printSubcommandHelp(writer io.Writer, spec *commandSpec, subcommand string) {
	sub := findSubcommandSpec(spec.Name, subcommand)
	if sub == nil {
		fmt.Fprintf(writer, "未知子命令：%s %s。\n运行 tct help %s 查看可用操作。\n", spec.Name, subcommand, spec.Name)
		return
	}
	page := newHelpPage(writer)
	fmt.Fprintf(writer, "用法：%s\n", sub.Usage)
	examples := sub.Examples
	switch spec.Name + " " + sub.Name {
	case "config get":
		fmt.Fprintln(writer, "读取一个配置键。可用键如下。")
		keys := configKeys()
		page.line("  "+keys[0], keys[1:]...)
	case "config set":
		page.line("校验并写入配置。", "传空字符串可清除 region 或 ttl。")
	case "skill install":
		page.line("默认保留已有的 SKILL.md。", "加 --force 覆盖。")
		examples = []string{"tct skill install", "tct skill install --client claude", "tct skill install --project"}
	case "guide quickstart":
		fmt.Fprintln(writer, "配置凭据、创建代理和清理资源。")
	case "guide credentials":
		fmt.Fprintln(writer, "核对 CAM 权限和凭据读取顺序。")
	case "guide agent":
		fmt.Fprintln(writer, "查看 JSON 契约、退出码和成本规则。")
	case "guide mcp":
		fmt.Fprintln(writer, "查看 MCP 客户端配置和工具清单。")
	case "guide skill":
		fmt.Fprintln(writer, "给 Codex、Claude Code 或项目安装 Skill。")
	case "guide troubleshooting":
		fmt.Fprintln(writer, "按错误码排查常见问题。")
	default:
		fmt.Fprintln(writer, sub.Description)
	}
	if spec.Name == "guide" {
		fmt.Fprintln(writer, "运行 tct help guide 查看全部主题。")
	}
	page.examples(examples)
	page.options(spec.Name, sub.Flags)
	fmt.Fprintln(writer)
	page.globalFlags()
}

type subcommandSpec struct {
	Name, Description, Usage string
	Examples                 []string
	Flags                    []flagSpec
}

func findSubcommandSpec(command, subcommand string) *subcommandSpec {
	for index := range subcommandSpecs[command] {
		sub := &subcommandSpecs[command][index]
		if sub.Name == subcommand {
			return sub
		}
	}
	return nil
}

var subcommandSpecs = map[string][]subcommandSpec{
	"skill": skillSubcommandSpecs,
	"config": {
		{Name: "path", Usage: "tct config path",
			Description: "输出最终使用的配置文件路径。",
			Examples:    []string{"tct config path", "tct config path --json"},
		},
		{Name: "show", Usage: "tct config show",
			Description: "输出完整配置和配置文件路径。",
			Examples:    []string{"tct config show", "tct config show --text"},
		},
		{Name: "get", Usage: "tct config get KEY",
			Description: "读取一个配置键。可用键：" + strings.Join(configKeys(), ", ") + "。",
			Examples:    []string{"tct config get region", "tct config get listen_port", "tct config get ttl"},
		},
		{Name: "set", Usage: "tct config set KEY VALUE",
			Description: "校验并写入一个配置键。传空字符串可以清除 region 或 ttl。",
			Examples:    []string{"tct config set max_hourly 0.08", "tct config set region ap-guangzhou", "tct config set ttl 2h"},
		},
		{Name: "init", Usage: "tct config init",
			Description: "写入出厂默认配置，已有配置会被覆盖。",
			Examples:    []string{"tct config init", "tct config show --text"},
		},
	},
	"guide": {
		guideEntry("quickstart", "从安装、配置凭据到创建代理和清理资源的完整流程。",
			"tct guide", "tct guide quickstart"),
		guideEntry("credentials", "腾讯云 CAM 子账号、最小权限、凭据读取顺序和检查命令。",
			"tct guide credentials", "tct doctor"),
		guideEntry("agent", "Agent 的 JSON 契约、退出码、标准调用流程和成本规则。",
			"tct guide agent", "tct guide agent --json", "tct commands --json"),
		guideEntry("mcp", "Codex、Claude、Cursor、VS Code 的 MCP 配置和工具清单。",
			"tct guide mcp", "tct mcp --print-config codex", "tct mcp --print-config claude"),
		guideEntry("skill", "安装 tct Skill 到 Codex、Claude Code 或项目目录，让 Agent 自动掌握操作流程。",
			"tct guide skill", "tct skill install --client codex"),
		guideEntry("troubleshooting", "按错误码排查凭据、库存、镜像、端口、代理和主机键问题。",
			"tct guide troubleshooting", "tct doctor", "tct logs --lines 100"),
	},
}

func guideEntry(name, description string, examples ...string) subcommandSpec {
	return subcommandSpec{Name: name, Usage: "tct guide " + name, Description: description, Examples: examples}
}

var skillSubcommandSpecs = []subcommandSpec{
	{Name: "show", Usage: "tct skill show",
		Description: "把内置 SKILL.md 输出到终端。",
		Examples:    []string{"tct skill show", "tct skill show --json"},
	},
	{Name: "path", Usage: "tct skill path --client codex",
		Description: "显示某个客户端的 Skill 安装路径。",
		Examples:    []string{"tct skill path", "tct skill path --client claude", "tct skill path --project"},
		Flags:       skillFlagSpecs,
	},
	{Name: "install", Usage: "tct skill install --client codex",
		Description: "安装 SKILL.md。默认拒绝覆盖已有文件，加 --force 覆盖。",
		Examples: []string{
			"tct skill install",
			"tct skill install --client claude",
			"tct skill install --project",
			"tct skill install --dest ./skills/tct/SKILL.md",
			"tct help skill install",
		},
		Flags: skillFlagSpecs,
	},
}

var skillFlagSpecs = []flagSpec{
	{Name: "client", Value: "CLIENT", Default: "codex", Description: "客户端：codex、claude、agents。agents 写入当前项目 .agents/skills/tct/SKILL.md"},
	{Name: "project", Description: "安装到当前项目的 .agents/skills/tct/SKILL.md"},
	{Name: "dest", Value: "PATH", Description: "安装到指定 SKILL.md 路径"},
	{Name: "force", Description: "覆盖已有 Skill 文件"},
}

func configKeys() []string {
	return config.Keys()
}

func commandCatalog() map[string]any {
	commands := make([]any, 0, len(commandSpecs))
	for _, spec := range commandSpecs {
		flags := make([]any, 0, len(spec.Flags))
		for _, flag := range spec.Flags {
			flags = append(flags, flagCatalogEntry(flag))
		}
		commands = append(commands, map[string]any{
			"name": spec.Name, "summary": spec.Summary, "category": spec.Category,
			"usage": spec.Usage, "description": spec.Description, "examples": spec.Examples,
			"arguments": spec.Arguments, "flags": flags, "interactive": spec.Interactive,
			"destructive": spec.Destructive, "requires_cloud": spec.RequiresCloud,
		})
	}
	subcommands := make(map[string]any, 3)
	for name, subs := range subcommandSpecs {
		entries := make([]any, 0, len(subs))
		for _, sub := range subs {
			entry := map[string]any{
				"name": sub.Name, "description": sub.Description,
				"usage": sub.Usage, "examples": sub.Examples,
			}
			if len(sub.Flags) > 0 {
				subFlags := make([]any, 0, len(sub.Flags))
				for _, flag := range sub.Flags {
					subFlags = append(subFlags, flagCatalogEntry(flag))
				}
				entry["flags"] = subFlags
			}
			entries = append(entries, entry)
		}
		subcommands[name] = entries
	}
	flags := make([]any, 0, len(globalFlags))
	for _, flag := range globalFlags {
		flags = append(flags, flagCatalogEntry(flag))
	}
	return map[string]any{
		"name": "tct", "version": version, "description": "腾讯云抢占式 CVM 低价 SOCKS5 代理工具",
		"commands": commands, "subcommands": subcommands, "global_flags": flags,
		"exit_codes": map[string]any{"0": "成功", "1": "运行或业务错误", "2": "命令或参数错误"},
		"output": map[string]any{
			"default": "auto", "modes": []string{"auto", "text", "json"},
			"text_flag": "--text", "json_flag": "--json", "mode_flag": "--output",
			"auto_rule":   "stdout 是终端时输出中文表格和状态面板，stdout 是管道或文件时输出 JSON",
			"success_key": "ok", "error_key": "error.code",
		},
		"mcp": map[string]any{
			"transport": "stdio", "command": "tct mcp",
			"tools": mcpToolNames(), "prompts": mcpPromptNames(),
			"resources": []string{"tct://status", "tct://commands", "tct://state", "tct://skill"},
		},
	}
}

func flagCatalogEntry(flag flagSpec) map[string]any {
	entry := map[string]any{
		"name": flag.Name, "value": flag.Value,
		"default": flag.Default, "description": flag.Description,
	}
	if flag.Short != "" {
		entry["short"] = flag.Short
	}
	return entry
}

// mcpToolNames 从真实注册的 MCP 工具提取名称，保证 commands 目录与实现一致。
func mcpToolNames() []string {
	registered := mcpTools(defaultOptions())
	names := make([]string, 0, len(registered))
	for _, tool := range registered {
		names = append(names, tool.Name)
	}
	return names
}

// mcpPromptNames 从真实注册的 MCP 提示词提取名称。
func mcpPromptNames() []string {
	registered := mcpPrompts()
	names := make([]string, 0, len(registered))
	for _, prompt := range registered {
		names = append(names, prompt.Name)
	}
	return names
}

func sortedCommandNames() []string {
	return slices.Sorted(maps.Keys(commandNames))
}

func completionFlags(command string, flags []flagSpec) []completion.Flag {
	result := make([]completion.Flag, len(flags))
	for index, flag := range flags {
		result[index] = completion.Flag{
			Name: flag.Name, Short: flag.Short,
			Description: flag.Description, TakesValue: flag.Value != "",
		}
		switch {
		case flag.Name == "output":
			result[index].Values = []string{"auto", "json", "text"}
		case flag.Name == "color":
			result[index].Values = []string{"auto", "always", "never"}
		case command == "env" && flag.Name == "shell":
			result[index].Values = []string{"sh", "bash", "zsh", "fish", "powershell", "pwsh"}
		case command == "mcp" && flag.Name == "print-config":
			result[index].Values = []string{"codex", "claude", "claude-code", "cursor", "vscode"}
		case command == "skill" && flag.Name == "client":
			result[index].Values = []string{"codex", "claude", "agents"}
		}
		result[index].Values = append([]string(nil), result[index].Values...)
		if result[index].Values == nil {
			result[index].Values = []string{}
		}
	}
	return result
}

func completionSpec() completion.Spec {
	commands := make([]completion.Command, len(commandSpecs))
	for index, spec := range commandSpecs {
		commands[index] = completion.Command{
			Name: spec.Name, Description: spec.Summary, Arguments: spec.Arguments,
			Flags: completionFlags(spec.Name, spec.Flags), Subcommands: completionSubcommands(spec),
		}
		switch spec.Name {
		case "mcp":
			commands[index].SkipGlobalFlags = true
			commands[index].Flags = completionFlags(spec.Name, append(
				slices.Clone(spec.Flags), selectedFlags(globalFlags, "config", "state-dir", "credentials", "text", "json")...))
		case "completion":
			commands[index].SkipGlobalFlags = true
			commands[index].Flags = completionFlags(spec.Name, selectedFlags(globalFlags, "text", "json"))
		}
	}
	return completion.Spec{
		Name: "tct", Description: "腾讯云抢占式 CVM SOCKS5 代理工具",
		Commands: commands, GlobalFlags: completionFlags("", globalFlags),
	}
}

func completionSubcommands(spec commandSpec) []completion.Command {
	subs := subcommandSpecs[spec.Name]
	subcommands := make([]completion.Command, 0, len(subs))
	for _, sub := range subs {
		arguments := []string{}
		if spec.Name == "config" && (sub.Name == "get" || sub.Name == "set") {
			arguments = configKeys()
		}
		subcommands = append(subcommands, completion.Command{
			Name: sub.Name, Description: sub.Description, Arguments: arguments,
			Flags: completionFlags(spec.Name, sub.Flags),
		})
	}
	return subcommands
}

func selectedFlags(flags []flagSpec, names ...string) []flagSpec {
	selected := make([]flagSpec, 0, len(names))
	for _, name := range names {
		for _, flag := range flags {
			if flag.Name == name {
				selected = append(selected, flag)
				break
			}
		}
	}
	return selected
}
