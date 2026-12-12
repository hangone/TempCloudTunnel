package app

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/hangone/TempCloudTunnel/internal/cloud"

	"golang.org/x/term"
)

const version = "0.2.0"

var commandNames = map[string]bool{
	"plan":   true,
	"up":     true,
	"status": true,
	"down":   true,
	"doctor": true,
	"logs":   true,
	"shell":  true,
	"exec":   true,
}

func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "__proxy" {
		return runProxyDaemon(args[1:])
	}
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, "tct: 需要命令，可运行 tct --help")
		return renderFailure(stdout, "", &Error{
			Code:     "ARGUMENT_INVALID",
			Message:  "需要命令，可运行 tct --help。",
			ExitCode: 2,
		}, false)
	}
	if args[0] == "--version" || args[0] == "-version" || args[0] == "version" {
		_, _ = fmt.Fprintf(stdout, "tct %s\n", version)
		return 0
	}
	if args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		printHelp(stdout)
		return 0
	}

	command := args[0]
	if !commandNames[command] {
		return renderFailure(stdout, "", &Error{
			Code:     "ARGUMENT_INVALID",
			Message:  fmt.Sprintf("未知命令：%s。", command),
			ExitCode: 2,
		}, false)
	}
	options, helpShown, err := parseCommand(command, args[1:], stdout)
	if err != nil {
		return renderFailure(stdout, command, err, options.Text)
	}
	if helpShown {
		return 0
	}
	if command == "shell" && !term.IsTerminal(int(os.Stdin.Fd())) {
		return renderFailure(stdout, command, fail(
			"INTERACTIVE_TERMINAL_REQUIRED",
			"tct shell 需要交互式终端。一次性远程命令请使用 tct exec -- COMMAND。",
		), options.Text)
	}
	filePaths, pathErr := resolvePaths(options.StateDir)
	if pathErr != nil {
		return renderFailure(stdout, command, pathErr.(*Error), options.Text)
	}
	if command != "logs" || !options.Follow {
		if err := ensureStateDir(filePaths.StateDir); err != nil {
			return renderFailure(stdout, command, err.(*Error), options.Text)
		}
	}
	credentials := credentials{}
	var scan scanner
	var resources resourceClient
	needsCloud := command == "plan" || command == "up" || command == "shell" || command == "exec"
	if (command == "status" || command == "down") && fileExists(filePaths.StateFile) {
		needsCloud = true
	}
	if command == "down" && (hasSecurityGroupRecords(filePaths.StateDir) || hasPendingRecords(filePaths.StateDir)) {
		needsCloud = true
	}
	if needsCloud {
		var loadErr error
		credentials, loadErr = loadCredentials(options.CredentialsPath)
		if loadErr != nil {
			return renderFailure(stdout, command, loadErr.(*Error), options.Text)
		}
		client, clientErr := cloud.NewTencentClient(cloud.Credentials{
			SecretID:  credentials.SecretID,
			SecretKey: credentials.SecretKey,
		})
		if clientErr != nil {
			return renderFailure(stdout, command, fail("CLOUD_CLIENT_FAILED", "无法创建腾讯云客户端：%v", clientErr), options.Text)
		}
		scan = client
		resources = client
	}
	data, executeErr := execute(command, options, scan, resources, credentials, filePaths)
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
	if command == "logs" && options.Follow {
		if err := followLogs(filePaths.ProxyLog, options.Lines, stdout); err != nil {
			return renderFailure(stdout, command, fail("LOG_READ_FAILED", "无法读取代理日志：%v", err), true)
		}
		return 0
	}
	if command == "exec" && options.Text {
		result := data.(*execResult)
		if err := writeRemoteText(stdout, stderr, result); err != nil {
			_, _ = fmt.Fprintln(stderr, err)
			return 1
		}
		return result.ExitCode
	}
	if command == "shell" {
		return data.(*shellResult).ExitCode
	}
	if options.Text {
		if err := renderText(stdout, success(command, data)); err != nil {
			_, _ = fmt.Fprintln(stderr, err)
			return 1
		}
	} else if err := renderJSON(stdout, success(command, data)); err != nil {
		_, _ = fmt.Fprintln(stderr, err)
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
	payload := failure(command, err)
	if text {
		_ = renderText(stdout, payload)
	} else {
		_ = renderJSON(stdout, payload)
	}
	if err.ExitCode == 0 {
		return 1
	}
	return err.ExitCode
}

func parseCommand(command string, args []string, stdout io.Writer) (commandOptions, bool, *Error) {
	options := commandOptions{
		ListenHost:       defaultListenHost,
		ListenPort:       defaultListenPort,
		Name:             defaultInstance,
		SSHUser:          "ubuntu",
		SSHPort:          22,
		AcceptNewHostKey: true,
		Lines:            200,
	}
	set := flag.NewFlagSet("tct "+command, flag.ContinueOnError)
	set.SetOutput(io.Discard)
	set.Usage = func() {}
	defineCommonFlags(set, &options, command)
	if command == "plan" || command == "up" {
		definePlanFlags(set, &options, command == "up")
	}
	if command == "doctor" {
		set.StringVar(&options.ListenHost, "listen-host", options.ListenHost, "SOCKS5 监听地址")
		set.IntVar(&options.ListenPort, "listen-port", options.ListenPort, "SOCKS5 监听端口")
	}
	if command == "logs" {
		set.IntVar(&options.Lines, "lines", options.Lines, "读取日志的最后行数")
		set.BoolVar(&options.Follow, "follow", false, "读取已有日志后持续等待新行")
	}
	if command == "shell" || command == "exec" {
		set.StringVar(&options.SSHBindAddress, "ssh-bind-address", "", "连接 SSH 时使用的本机 IPv4")
		set.BoolVar(&options.AcceptNewHostKey, "accept-new-host-key", true, "首次连接时记录 SSH 主机键")
	}
	localArgs, remoteArgs, splitArgs := splitCommandArguments(command, args)
	if splitArgs {
		localArgs = append(localArgs, "--")
	}
	if err := set.Parse(localArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printCommandHelp(stdout, command)
			return options, true, nil
		}
		return options, false, &Error{
			Code:     "ARGUMENT_INVALID",
			Message:  err.Error(),
			ExitCode: 2,
		}
	}
	if command == "exec" {
		setArgs := append([]string{}, set.Args()...)
		if splitArgs {
			setArgs = append(setArgs, remoteArgs...)
		}
		if len(setArgs) == 0 {
			return options, false, &Error{
				Code:     "REMOTE_COMMAND_REQUIRED",
				Message:  "tct exec 需要远程命令，例如 tct exec -- uname -a。",
				ExitCode: 2,
			}
		}
		if !splitArgs {
			return options, false, &Error{
				Code:     "ARGUMENT_INVALID",
				Message:  "tct exec 的远程命令需要写在 -- 后面，例如 tct exec -- uname -a。",
				ExitCode: 2,
			}
		}
		remoteCommand, quoteErr := quoteRemoteCommand(setArgs)
		if quoteErr != nil {
			return options, false, quoteErr.(*Error)
		}
		options.RemoteCommand = remoteCommand
	} else {
		if set.NArg() > 0 {
			return options, false, &Error{
				Code:     "ARGUMENT_INVALID",
				Message:  "命令不接受额外参数：" + strings.Join(set.Args(), " "),
				ExitCode: 2,
			}
		}
	}
	if !splitArgs && containsArgument(args, "--help", "-h") {
		printCommandHelp(stdout, command)
		return options, true, nil
	}
	if err := normalizeListenOptions(command, &options); err != nil {
		return options, false, err.(*Error)
	}
	if command == "up" {
		if err := validateInstanceName(cloudInstanceName(options.Name)); err != nil {
			return options, false, err
		}
	}
	return options, false, nil
}

func splitCommandArguments(command string, args []string) ([]string, []string, bool) {
	if command != "exec" {
		return args, nil, false
	}
	for index, argument := range args {
		if argument == "--" {
			return args[:index], args[index+1:], true
		}
	}
	return args, nil, false
}

func defineCommonFlags(set *flag.FlagSet, options *commandOptions, command string) {
	set.StringVar(&options.StateDir, "state-dir", "", "运行状态目录")
	set.StringVar(&options.CredentialsPath, "credentials", "", "腾讯云凭据 JSON 文件")
	set.BoolVar(&options.Text, "text", false, "输出简洁文本")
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
		set.StringVar(&options.Name, "name", defaultInstance, "实例名称，自动追加 TempCloudTunnel- 前缀")
		set.StringVar(&options.ListenHost, "listen-host", defaultListenHost, "本机 SOCKS5 监听地址")
		set.IntVar(&options.ListenPort, "listen-port", defaultListenPort, "本机 SOCKS5 监听端口")
		set.StringVar(&options.SSHUser, "ssh-user", "ubuntu", "SSH 用户")
		set.IntVar(&options.SSHPort, "ssh-port", 22, "SSH 端口")
		set.StringVar(&options.SSHBindAddress, "ssh-bind-address", "", "连接 SSH 时使用的本机 IPv4")
		set.BoolVar(&options.AcceptNewHostKey, "accept-new-host-key", true, "首次连接时记录 SSH 主机键")
	}
}

func printHelp(writer io.Writer) {
	_, _ = fmt.Fprintln(writer, `TempCloudTunnel 使用腾讯云抢占式 CVM 提供本机 SOCKS5 代理。

用法：
  tct plan [选项]
  tct up [选项]
  tct status [选项]
  tct down [选项]
  tct doctor [选项]
  tct logs [选项]
  tct shell [选项]
  tct exec [选项] -- COMMAND [ARG...]

全局选项：
  --state-dir PATH    运行状态目录，默认 ~/.local/state/tct
  --credentials PATH  腾讯云凭据 JSON 文件
  --text              输出简洁文本
  --version           显示版本

管理命令和 exec 默认输出一个 JSON 文档，供脚本和 AI agent 调用。`)
}

func printCommandHelp(writer io.Writer, command string) {
	_, _ = fmt.Fprintf(writer, "tct %s\n\n", command)
	switch command {
	case "plan":
		_, _ = fmt.Fprintln(writer, "查询并排序腾讯云 SPOTPAID 可售机型，不创建资源。")
	case "up":
		_, _ = fmt.Fprint(writer, "复用现有实例或创建 SPOTPAID 实例，并启动本机 SOCKS5。\n\n")
		_, _ = fmt.Fprintln(writer, `选项：
  --region REGION            只扫描一个地域
  --zone ZONE                只选择一个可用区
  --instance-type TYPE       只选择一个机型
  --image-id IMAGE           使用指定镜像
  --max-hourly PRICE         限制每小时折扣价
  --ssh-source SOURCE        SSH 来源，默认 auto
  --security-group-id ID     复用安全组
  --name NAME                实例标签，完整名称为 TempCloudTunnel-NAME
  --listen-host HOST         SOCKS5 监听地址
  --listen-port PORT         SOCKS5 监听端口
  --ssh-user USER            SSH 用户
  --ssh-port PORT            SSH 端口
  --ssh-bind-address IP      SSH 出站绑定地址
  --accept-new-host-key      记录首次连接的主机键`)
	case "status":
		_, _ = fmt.Fprintln(writer, "显示本地代理与腾讯云实例状态。")
	case "down":
		_, _ = fmt.Fprintln(writer, "停止代理，终止状态文件记录的实例和安全组。")
	case "doctor":
		_, _ = fmt.Fprintln(writer, "检查状态目录、凭据和本地端口。")
	case "logs":
		_, _ = fmt.Fprint(writer, "读取代理日志。\n\n选项：\n  --lines N     读取最后 N 行\n  --follow      持续输出新日志\n")
	case "shell":
		_, _ = fmt.Fprint(writer, "复用或创建实例，直接打开交互式 SSH shell。\n\n选项：\n  --ssh-bind-address IP      SSH 出站绑定地址\n  --accept-new-host-key      记录首次连接的主机键\n")
	case "exec":
		_, _ = fmt.Fprint(writer, "在实例上执行一次性命令，默认返回 JSON。\n\n用法：\n  tct exec -- uname -a\n  tct exec --text -- systemctl --failed\n")
	}
	_, _ = fmt.Fprintln(writer, "\n公共选项：\n  --state-dir PATH     运行状态目录\n  --credentials PATH   腾讯云凭据 JSON 文件\n  --text               输出简洁文本")
}

func containsArgument(args []string, values ...string) bool {
	for _, argument := range args {
		for _, candidate := range values {
			if argument == candidate {
				return true
			}
		}
	}
	return false
}
