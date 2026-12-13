package app

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hangone/TempCloudTunnel/internal/config"

	"golang.org/x/term"
)

const version = "0.3.0"

func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "__proxy" {
		return runProxyDaemon(args[1:])
	}
	if len(args) > 0 && args[0] == "__watchdog" {
		return runWatchdog(args[1:])
	}
	original := args
	args, hoistErr := hoistGlobalFlags(args)
	if hoistErr != nil {
		return renderFailure(stdout, "", hoistErr, requestedTextOutput(original, stdout))
	}
	if len(args) == 0 || containsOnlyOutputFlags(args) {
		if len(args) == 0 && writerIsTerminal(stdout) || requestedTextOutput(original, stdout) {
			printWelcome(stdout)
			return 0
		}
		return renderFailure(stdout, "", fail("ARGUMENT_INVALID", "需要命令，可运行 tct --help。"), false)
	}
	if len(args) == 1 && (args[0] == "--version" || args[0] == "-version" || args[0] == "version") {
		fmt.Fprintf(stdout, "tct %s\n", version)
		return 0
	}
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		printHelp(stdout)
		return 0
	}
	if args[0] == "help" {
		return runHelp(args[1:], stdout)
	}

	command := args[0]
	if !commandNames[command] {
		return renderFailure(stdout, "", fail("ARGUMENT_INVALID", "未知命令：%s。运行 tct --help 查看命令列表。", command), requestedTextOutput(args, stdout))
	}
	flags := args[1:]
	request := scanRequest(flags)
	switch {
	case request.version && !request.help:
		fmt.Fprintf(stdout, "tct %s\n", version)
		return 0
	case command == "completion":
		return runCompletion(flags, stdout, stderr)
	case command == "mcp":
		return runMCPCommand(flags, stdout, stderr)
	}
	options, helpShown, err := request.parse(command, flags, stdout)
	if err != nil {
		return renderFailure(stdout, command, err, requestedTextOutput(args[1:], stdout))
	}
	if helpShown {
		return 0
	}
	isTerminal := writerIsTerminal(stdout)
	options.Text = shouldUseText(options, isTerminal)
	if hint := outputModeHint(options, isTerminal); hint != "" {
		fmt.Fprintln(stderr, hint)
	}
	switch command {
	case "guide":
		return runGuide(options, stdout)
	case "commands":
		return renderCommandCatalog(stdout, options)
	case "skill":
		return runSkillCommand(options, stdout)
	case "shell", "tui":
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			if command == "shell" {
				return renderFailure(stdout, command, fail("INTERACTIVE_TERMINAL_REQUIRED",
					"tct shell 需要交互式终端。一次性远程命令请使用 tct exec -- COMMAND。"), options.Text)
			}
			if !tuiWantsJSON(options) {
				return renderFailure(stdout, command, fail("INTERACTIVE_TERMINAL_REQUIRED",
					"tct tui 需要交互式终端。查看状态请运行 tct status，机器读取请加 --json。"), options.Text)
			}
		}
	}
	filePaths, pathErr := resolvePaths(options.StateDir)
	if pathErr != nil {
		return renderFailure(stdout, command, pathErr.(*Error), options.Text)
	}
	if needsStateDirectory(command, options) {
		if err := ensureStateDir(filePaths.StateDir); err != nil {
			return renderFailure(stdout, command, err.(*Error), options.Text)
		}
	}
	if command == "logs" && options.Follow {
		if err := followLogs(filePaths.ProxyLog, options.Lines, stdout); err != nil {
			if logErr, ok := err.(*Error); ok {
				return renderFailure(stdout, command, logErr, options.Text)
			}
			return renderFailure(stdout, command, fail("LOG_READ_FAILED", "无法读取代理日志：%v", err), true)
		}
		return 0
	}

	runner := commandContext{Command: command, Options: options, Paths: filePaths, Stdout: stdout, Stderr: stderr}
	data, executeErr := runner.run()
	if executeErr != nil {
		if result, ok := executeErr.(*remoteCommandError); ok {
			if options.Text {
				_ = writeRemoteText(stdout, stderr, result.AppError.Details.(*execResult))
			} else {
				_ = renderJSON(stdout, failure(command, result.AppError))
			}
			return result.ExitCode
		}
		converted, ok := executeErr.(*Error)
		if !ok {
			converted = fail("INTERNAL_ERROR", "命令执行失败：%v", executeErr)
		}
		return renderFailure(stdout, command, converted, options.Text)
	}
	if command == "exec" && options.Text {
		result := data.(*execResult)
		if err := writeRemoteText(stdout, stderr, result); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return result.ExitCode
	}
	if command == "shell" {
		return data.(*shellResult).ExitCode
	}
	if command == "tui" && !tuiWantsJSON(options) {
		return data.(*tuiResult).ExitCode
	}
	if command == "env" && !options.JSON {
		result := data.(map[string]any)
		if script, ok := result["script"].(string); ok {
			_, _ = io.WriteString(stdout, script)
			return 0
		}
	}
	if err := renderOutput(stdout, success(command, data), options.Text); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func runHelp(args []string, stdout io.Writer) int {
	helpArgs := helpPositionalArgs(args)
	invalid := func(message string) int {
		return renderFailure(stdout, "", fail("ARGUMENT_INVALID", "%s", message), requestedTextOutput(args, stdout))
	}
	if len(helpArgs) == 0 {
		printHelp(stdout)
		return 0
	}
	if strings.HasPrefix(helpArgs[0], "-") {
		return invalid("tct help 需要命令名，例如 tct help up。")
	}
	if !commandNames[helpArgs[0]] {
		return invalid("未知命令：" + helpArgs[0] + "。")
	}
	if len(helpArgs) > 2 {
		return invalid("tct help 只接受命令名和可选的子命令名。")
	}
	subcommand := ""
	if len(helpArgs) == 2 {
		subcommand = helpArgs[1]
	}
	if subcommand != "" {
		if len(subcommandSpecs[helpArgs[0]]) == 0 {
			return invalid("tct help 只接受一个命令名。")
		}
		if findSubcommandSpec(helpArgs[0], subcommand) == nil {
			return invalid(fmt.Sprintf("%s 没有子命令 %s。运行 tct help %s 查看可用操作。", helpArgs[0], subcommand, helpArgs[0]))
		}
	}
	printCommandHelpFor(stdout, helpArgs[0], subcommand)
	return 0
}

func flagParts(argument string) (string, string, bool) {
	if !strings.HasPrefix(argument, "-") {
		return "", "", false
	}
	return strings.Cut(strings.TrimLeft(argument, "-"), "=")
}

func globalValueFlag(name string) bool {
	return name == "config" || name == "state-dir" || name == "credentials" || name == "output"
}

func helpPositionalArgs(args []string) []string {
	positional := make([]string, 0, 2)
	for index := 0; index < len(args); index++ {
		argument := args[index]
		switch argument {
		case "--json", "--text", "--help", "-h":
			continue
		}
		name, _, inline := flagParts(argument)
		if globalValueFlag(name) {
			if !inline {
				index++
			}
			continue
		}
		positional = append(positional, argument)
	}
	return positional
}

// hoistGlobalFlags 把命令前的全局选项移到命令后，支持 tct --text status 这样的写法。
func hoistGlobalFlags(args []string) ([]string, *Error) {
	for index := 0; index < len(args); index++ {
		argument := args[index]
		if !strings.HasPrefix(argument, "-") {
			if index == 0 {
				return args, nil
			}
			combined := make([]string, len(args))
			combined[0] = argument
			copy(combined[1:], args[:index])
			copy(combined[index+1:], args[index+1:])
			return combined, nil
		}
		name, _, inline := flagParts(argument)
		switch {
		case globalValueFlag(name):
			if inline {
				continue
			}
			index++
			if index >= len(args) || strings.HasPrefix(args[index], "-") {
				if name == "output" {
					return nil, fail("ARGUMENT_INVALID", "--output 需要 auto、text 或 json。")
				}
				return nil, fail("ARGUMENT_INVALID", "--%s 需要路径参数。", name)
			}
		case name == "text" || name == "json":
			if inline {
				return nil, fail("ARGUMENT_INVALID", "--%s 不接受值。", name)
			}
		case !inline && (name == "help" || name == "h"):
			return []string{"--help"}, nil
		case !inline && name == "version":
			if index+1 != len(args) {
				return nil, fail("ARGUMENT_INVALID", "--version 不接受额外参数。")
			}
			return []string{"--version"}, nil
		default:
			return args, nil
		}
	}
	var output []string
	for _, argument := range args {
		if argument == "--text" || argument == "--json" {
			output = append(output, argument)
		}
	}
	return output, nil
}

func writerIsTerminal(writer io.Writer) bool {
	file, ok := writer.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}

// shouldUseText 按显式选项、配置文件和终端类型决定输出格式。
func shouldUseText(options commandOptions, terminal bool) bool {
	if options.Text {
		return true
	}
	if options.JSON {
		return false
	}
	switch options.OutputMode {
	case "text", "table":
		return true
	case "json":
		return false
	default:
		return terminal
	}
}

// outputModeHint 在终端里提示配置文件把输出固定成 JSON，帮助普通用户恢复中文输出。
func outputModeHint(options commandOptions, terminal bool) string {
	if !terminal || options.OutputMode != "json" || options.Text || options.JSON {
		return ""
	}
	return "当前配置把输出固定为 JSON。运行 tct config set output auto 可在终端恢复中文文本。"
}

// containsOnlyOutputFlags 判断参数是否只剩输出开关，用于把 tct --text 当作无命令。
func containsOnlyOutputFlags(args []string) bool {
	for _, argument := range args {
		if argument != "--text" && argument != "--json" {
			return false
		}
	}
	return true
}

// requestedTextOutput 用于命令解析完成前的错误，让终端用户直接看到中文提示。
func requestedTextOutput(args []string, stdout io.Writer) bool {
	text := false
	for _, argument := range args {
		name, _, _ := flagParts(argument)
		switch name {
		case "json":
			return false
		case "text":
			text = true
		}
	}
	if text {
		return true
	}
	if configured := configuredOutputMode(args); configured != "" {
		return configured == "text" || configured == "table"
	}
	return writerIsTerminal(stdout)
}

func configuredOutputMode(args []string) string {
	path := ""
	for index := 0; index < len(args); index++ {
		name, value, inline := flagParts(args[index])
		if name != "config" && name != "output" {
			continue
		}
		if !inline {
			index++
			if index == len(args) {
				break
			}
			value = args[index]
		}
		if name == "output" {
			return value
		}
		path = value
	}
	cfg, err := config.Load(path)
	if err != nil {
		return ""
	}
	return cfg.Output
}

func commandNeedsCloud(command string, filePaths paths, options commandOptions) bool {
	switch command {
	case "plan", "up", "shell", "exec", "regions":
		return true
	case "quickstart":
		return options.QuickstartYes
	case "terminate":
		return options.Region != "" && options.InstanceID != "" && options.Confirm
	case "reap", "down":
		return (command != "reap" || !options.ReapDryRun) && (fileExists(filePaths.StateFile) ||
			hasSecurityGroupRecords(filePaths.StateDir) || hasPendingRecords(filePaths.StateDir))
	}
	return false
}

func needsStateDirectory(command string, options commandOptions) bool {
	switch command {
	case "config", "env", "commands", "doctor", "tui", "completion", "guide", "help", "mcp", "skill":
		return false
	case "quickstart":
		return options.QuickstartYes
	}
	return true
}

func renderOutput(stdout io.Writer, result payload, text bool) error {
	if text {
		return renderText(stdout, result)
	}
	return renderJSON(stdout, result)
}

func renderCommandCatalog(stdout io.Writer, options commandOptions) int {
	if err := renderOutput(stdout, success("commands", commandCatalog()), options.Text); err != nil && !options.Text {
		return 1
	}
	return 0
}

func hasSecurityGroupRecords(stateDir string) bool {
	matches, err := filepath.Glob(filepath.Join(stateDir, "security-group-*.json"))
	return err == nil && len(matches) > 0
}

func hasPendingRecords(stateDir string) bool {
	matches, err := filepath.Glob(filepath.Join(stateDir, "pending-run-*.json"))
	return err == nil && len(matches) > 0
}

func renderFailure(stdout io.Writer, command string, err *Error, text bool) int {
	_ = renderOutput(stdout, failure(command, err), text)
	if err.ExitCode == 0 {
		return 1
	}
	return err.ExitCode
}

func defaultOptions() commandOptions {
	return commandOptions{
		ListenHost:       defaultListenHost,
		ListenPort:       defaultListenPort,
		Name:             defaultInstance,
		SSHUser:          "ubuntu",
		SSHPort:          22,
		AcceptNewHostKey: true,
		Lines:            200,
		WaitTimeout:      12 * time.Minute,
		Bandwidth:        10,
		EnvShell:         "sh",
		CheckURL:         defaultCheckURL,
		CheckTimeout:     15 * time.Second,
	}
}

type commandRequest struct {
	help, version bool
	separator     int
}

func scanRequest(args []string) commandRequest {
	request := commandRequest{separator: -1}
	for index, argument := range args {
		switch argument {
		case "--":
			request.separator = index
			return request
		case "--help", "-h":
			request.help = true
		case "--version", "-version":
			request.version = true
		}
	}
	return request
}

func commandHelpOnly(args []string) bool { return scanRequest(args).help }

func parseCommand(command string, args []string, stdout io.Writer) (commandOptions, bool, *Error) {
	return scanRequest(args).parse(command, args, stdout)
}

func (request commandRequest) parse(command string, args []string, stdout io.Writer) (commandOptions, bool, *Error) {
	options := defaultOptions()
	switch command {
	case "quickstart":
		options.QuickstartTTL = defaultQuickstartTTL
	case "skill":
		options.SkillClient = "codex"
	case "up":
		options.SSHSource = "auto"
	}
	hasSubcommands := len(subcommandSpecs[command]) > 0
	if request.help {
		subcommand := ""
		if hasSubcommands {
			subcommand = helpSubcommand(args)
		}
		printCommandHelpFor(stdout, command, subcommand)
		return options, true, nil
	}
	var subcommand string
	if hasSubcommands {
		subcommand, args = splitSubcommand(args)
	}
	var remote []string
	if command == "exec" && request.separator >= 0 {
		remote = args[request.separator+1:]
		args = args[:request.separator+1]
	}
	explicit := map[string]bool{}
	if containsOnlyOutputFlags(args) {
		for _, argument := range args {
			explicit[argument[2:]] = true
		}
		args = nil
	} else {
		var err error
		options, args, err = parseFlags(command, args, options, explicit)
		if err != nil {
			return options, false, fail("ARGUMENT_INVALID", "%v", err)
		}
	}
	switch {
	case command == "exec":
		if len(args)+len(remote) == 0 {
			return options, false, fail("REMOTE_COMMAND_REQUIRED", "tct exec 需要远程命令，例如 tct exec -- uname -a。")
		}
		if request.separator < 0 {
			return options, false, fail("ARGUMENT_INVALID", "tct exec 的远程命令需要写在 -- 后面，例如 tct exec -- uname -a。")
		}
		if len(args) > 0 {
			remote = append(args[:len(args):len(args)], remote...)
		}
		remoteCommand, quoteErr := quoteRemoteCommand(remote)
		if quoteErr != nil {
			return options, false, quoteErr.(*Error)
		}
		options.RemoteCommand = remoteCommand
	case hasSubcommands:
		options.SubcommandArgs = args
		if subcommand != "" {
			options.SubcommandArgs = append([]string{subcommand}, args...)
		}
	case len(args) > 0:
		return options, false, fail("ARGUMENT_INVALID", "命令不接受额外参数：%s", strings.Join(args, " "))
	}
	cfg, cfgErr := config.Load(options.ConfigPath)
	if cfgErr != nil {
		return options, false, configError(cfgErr).(*Error)
	}
	applyConfigDefaults(&options, cfg, explicit)
	options.OutputMode = cfg.Output
	if explicit["output"] {
		if options.Output != "auto" && options.Output != "text" && options.Output != "json" {
			return options, false, fail("CONFIG_VALUE_INVALID", "--output 只能是 auto、text 或 json。")
		}
		options.OutputMode = options.Output
	}
	if explicit["text"] && explicit["json"] {
		return options, false, fail("ARGUMENT_INVALID", "--text 和 --json 不能同时使用。")
	}
	if explicit["text"] {
		options.Text = true
		options.OutputMode = "text"
	}
	if explicit["json"] {
		options.JSON = true
		options.OutputMode = "json"
	}
	options.SkillFlagsSet = explicit["client"] || explicit["project"] || explicit["dest"] || explicit["force"]
	if err := normalizeListenOptions(command, &options); err != nil {
		return options, false, err.(*Error)
	}
	if command == "quickstart" {
		if _, ttlErr := parseTTL(options.QuickstartTTL); ttlErr != nil {
			return options, false, ttlErr.(*Error)
		}
	}
	if command == "up" {
		if err := validateInstanceName(cloudInstanceName(options.Name)); err != nil {
			return options, false, err
		}
		if _, ttlErr := parseTTL(options.TTL); ttlErr != nil {
			return options, false, ttlErr.(*Error)
		}
	}
	return options, false, nil
}

func parseFlags(command string, args []string, options commandOptions, explicit map[string]bool) (commandOptions, []string, error) {
	set := flag.NewFlagSet("tct "+command, flag.ContinueOnError)
	set.SetOutput(io.Discard)
	set.Usage = func() {}
	defineCommonFlags(set, &options)

	switch command {
	case "quickstart":
		set.StringVar(&options.QuickstartTTL, "ttl", options.QuickstartTTL, "实例存活时间，例如 30m、2h")
		set.Float64Var(&options.MaxHourly, "max-hourly", 0, "每小时价格上限")
		set.BoolVar(&options.QuickstartYes, "yes", false, "确认执行并创建计费实例")
	case "init":
		set.StringVar(&options.InitSecretID, "secret-id", "", "腾讯云 SecretId")
		set.StringVar(&options.InitSecretKey, "secret-key", "", "腾讯云 SecretKey")
		set.BoolVar(&options.InitForce, "force", false, "覆盖已有凭据")
		set.BoolVar(&options.InitSkipVerify, "skip-verify", false, "跳过凭据验证")
		set.BoolVar(&options.InitNonInteract, "non-interactive", false, "不读取交互输入")
	case "plan", "up":
		definePlanFlags(set, &options, command == "up")
	case "doctor":
		set.BoolVar(&options.DoctorOffline, "offline", false, "跳过在线凭据检查")
	case "logs":
		set.IntVar(&options.Lines, "lines", options.Lines, "读取最后行数")
		set.BoolVar(&options.Follow, "follow", false, "持续输出新日志")
	case "skill":
		set.StringVar(&options.SkillClient, "client", options.SkillClient, "客户端：codex、claude、agents")
		set.BoolVar(&options.SkillProject, "project", false, "安装到当前项目的 .agents/skills/tct/SKILL.md")
		set.StringVar(&options.SkillDest, "dest", "", "安装到指定 SKILL.md 路径")
		set.BoolVar(&options.SkillForce, "force", false, "覆盖已有 Skill 文件")
	case "shell", "exec":
		set.StringVar(&options.SSHBindAddress, "ssh-bind-address", "", "连接 SSH 时使用的本机 IPv4")
		set.BoolVar(&options.AcceptNewHostKey, "accept-new-host-key", true, "首次连接时记录 SSH 主机键")
		set.DurationVar(&options.WaitTimeout, "wait-timeout", options.WaitTimeout, "等待实例就绪的时间")
		if command == "exec" {
			set.BoolVar(&options.Stream, "stream", false, "实时转发输出")
			set.DurationVar(&options.ExecTimeout, "timeout", 0, "远程命令超时")
		}
	case "list":
		set.StringVar(&options.Region, "region", "", "只查询一个地域")
	case "terminate":
		set.StringVar(&options.Region, "region", "", "实例所在地域")
		set.StringVar(&options.InstanceID, "instance-id", "", "实例 ID")
		set.BoolVar(&options.Confirm, "yes", false, "确认终止")
	case "reap":
		set.BoolVar(&options.ReapDryRun, "dry-run", false, "只报告，不执行")
	case "check":
		set.StringVar(&options.CheckURL, "url", options.CheckURL, "出口 IP 服务地址")
		set.DurationVar(&options.CheckTimeout, "timeout", options.CheckTimeout, "请求超时")
	case "env":
		set.StringVar(&options.EnvShell, "shell", options.EnvShell, "输出格式：sh、bash、zsh、fish、powershell、pwsh")
	case "restart":
		set.StringVar(&options.SSHBindAddress, "ssh-bind-address", "", "连接 SSH 时使用的本机 IPv4")
	}
	switch command {
	case "doctor", "check", "env", "restart":
		set.StringVar(&options.ListenHost, "listen-host", options.ListenHost, "SOCKS5 监听地址")
		set.IntVar(&options.ListenPort, "listen-port", options.ListenPort, "SOCKS5 监听端口")
	}

	if err := set.Parse(args); err != nil {
		return options, nil, err
	}
	set.Visit(func(item *flag.Flag) { explicit[item.Name] = true })
	return options, set.Args(), nil
}

func takesSubcommandValue(argument string) bool {
	name, _, inline := flagParts(argument)
	return !inline && (globalValueFlag(name) || name == "client" || name == "dest")
}

func helpSubcommand(args []string) string {
	for index := 0; index < len(args); index++ {
		argument := args[index]
		if argument == "--" {
			break
		}
		if takesSubcommandValue(argument) {
			index++
			continue
		}
		if argument != "" && !strings.HasPrefix(argument, "-") {
			return argument
		}
	}
	return ""
}

func splitSubcommand(args []string) (string, []string) {
	var subcommand string
	flags := make([]string, 0, len(args))
	var positional []string
	afterSeparator := false
	for index := 0; index < len(args); index++ {
		argument := args[index]
		if argument == "--" {
			afterSeparator = true
		}
		if strings.HasPrefix(argument, "-") && argument != "-" {
			target := &flags
			if afterSeparator {
				target = &positional
			}
			*target = append(*target, argument)
			if takesSubcommandValue(argument) && index+1 < len(args) {
				index++
				*target = append(*target, args[index])
			}
		} else if subcommand == "" {
			subcommand = argument
		} else {
			positional = append(positional, argument)
		}
	}
	return subcommand, append(flags, positional...)
}

func applyConfigDefaults(options *commandOptions, cfg config.Config, explicit map[string]bool) {
	if !explicit["region"] && cfg.Region != "" {
		options.Region = cfg.Region
	}
	if !explicit["max-hourly"] && cfg.MaxHourly > 0 {
		options.MaxHourly = cfg.MaxHourly
	}
	if !explicit["name"] && cfg.Name != "" {
		options.Name = cfg.Name
	}
	if !explicit["listen-host"] && cfg.ListenHost != "" {
		options.ListenHost = cfg.ListenHost
	}
	if !explicit["listen-port"] && cfg.ListenPort > 0 {
		options.ListenPort = cfg.ListenPort
	}
	if !explicit["ssh-user"] && cfg.SSHUser != "" {
		options.SSHUser = cfg.SSHUser
	}
	if !explicit["ssh-port"] && cfg.SSHPort > 0 {
		options.SSHPort = cfg.SSHPort
	}
	if !explicit["ttl"] && cfg.TTL != "" {
		options.TTL = cfg.TTL
	}
	if !explicit["bandwidth"] && cfg.Bandwidth > 0 {
		options.Bandwidth = cfg.Bandwidth
	}
}

func defineCommonFlags(set *flag.FlagSet, options *commandOptions) {
	set.StringVar(&options.ConfigPath, "config", "", "配置文件路径")
	set.StringVar(&options.StateDir, "state-dir", "", "运行状态目录")
	set.StringVar(&options.CredentialsPath, "credentials", "", "腾讯云凭据 JSON 文件")
	set.StringVar(&options.Output, "output", "", "输出格式：auto、text 或 json")
	set.BoolVar(&options.Text, "text", false, "输出人类可读文本")
	set.BoolVar(&options.JSON, "json", false, "强制输出 JSON")
}

func definePlanFlags(set *flag.FlagSet, options *commandOptions, creation bool) {
	set.StringVar(&options.Region, "region", "", "只扫描一个地域")
	set.StringVar(&options.Zone, "zone", "", "只扫描一个可用区，需要 --region")
	set.StringVar(&options.InstanceType, "instance-type", "", "只扫描一个机型")
	set.StringVar(&options.ImageID, "image-id", "", "使用指定镜像，需要 --region")
	set.Float64Var(&options.MaxHourly, "max-hourly", 0, "限制每小时折扣价")
	if creation {
		set.StringVar(&options.SSHSource, "ssh-source", "auto", "安全组 SSH 来源，auto 或 IPv4/CIDR")
		set.StringVar(&options.SecurityGroupID, "security-group-id", "", "复用安全组，需要 --region")
		set.StringVar(&options.Name, "name", defaultInstance, "实例名称")
		set.StringVar(&options.ListenHost, "listen-host", defaultListenHost, "本机 SOCKS5 监听地址")
		set.IntVar(&options.ListenPort, "listen-port", defaultListenPort, "本机 SOCKS5 监听端口")
		set.StringVar(&options.SSHUser, "ssh-user", "ubuntu", "SSH 用户")
		set.IntVar(&options.SSHPort, "ssh-port", 22, "SSH 端口")
		set.StringVar(&options.SSHBindAddress, "ssh-bind-address", "", "连接 SSH 时使用的本机 IPv4")
		set.BoolVar(&options.AcceptNewHostKey, "accept-new-host-key", true, "首次连接时记录 SSH 主机键")
		set.StringVar(&options.TTL, "ttl", "", "实例存活时间，例如 2h")
		set.IntVar(&options.Bandwidth, "bandwidth", 10, "公网出带宽 Mbps")
		set.DurationVar(&options.WaitTimeout, "wait-timeout", 12*time.Minute, "等待实例就绪的时间")
		set.BoolVar(&options.DryRun, "dry-run", false, "只选择候选机型，不创建资源")
		set.BoolVar(&options.NoProxy, "no-proxy", false, "创建实例但不启动本地代理")
	}
}
