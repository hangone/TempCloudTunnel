package app

import (
	"errors"
	"io"
	"os"
	"strings"

	"github.com/hangone/TempCloudTunnel/internal/config"
	"golang.org/x/term"
)

type tuiResult struct{ ExitCode int }

func tuiWantsJSON(options commandOptions) bool {
	return options.JSON || options.Output == "json"
}

func (command *commandContext) tui() (any, error) {
	if tuiWantsJSON(command.Options) {
		return command.tuiSnapshot()
	}
	return runTUIPanel(command)
}

func (command *commandContext) tuiSnapshot() (map[string]any, error) {
	data, err := command.status()
	if err != nil {
		return nil, err
	}
	status, _ := data.(map[string]any)
	instance, _ := asMap(status["instance"])
	proxy, _ := asMap(status["proxy"])
	cloud, _ := asMap(status["cloud"])
	present := len(instance) > 0
	running := strings.EqualFold(proxy.str("state"), "running")
	credentials := credentialStatus(command.Options.CredentialsPath)
	path, _ := config.Path(command.Options.ConfigPath)
	hints := make([]string, 0, 3)
	if !asBool(credentials["configured"]) {
		if message := asString(credentials["error"]); message != "" {
			hints = append(hints, "凭据不可用："+message+"。运行 tct doctor 查看检查结果。")
		} else {
			hints = append(hints, "运行 tct init 配置腾讯云凭据。")
		}
	}
	switch {
	case !present:
		hints = append(hints, "运行 tct quickstart --yes 创建实例和 SOCKS5 代理。")
	case cloud["reclaimed"] == true:
		hints = append(hints, "腾讯云实例已经回收，运行 tct down 清理本地记录。")
	default:
		hints = append(hints, boolLabel(running, `代理已就绪，运行 eval "$(tct env)" 在当前终端启用。`, "代理没有运行，运行 tct restart 恢复。"))
		if expiry := expiryText(status); expiry != "" {
			hints = append(hints, "实例到期时间："+expiry+"。")
		} else {
			hints = append(hints, "实例没有设置 TTL，会持续计费。任务结束运行 tct down。")
		}
	}
	return map[string]any{
		"ready": present && running, "hints": hints, "status": status,
		"config_path": path, "state_dir": command.Paths.StateDir, "credentials": credentials,
		"actions": tuiActions(!present && credentials["configured"] == true,
			tuiAction("c", "检查出口", "tct check", running),
			tuiAction("s", "打开远端 shell", "tct shell", present),
			tuiAction("l", "查看代理日志", "tct logs --lines 100", true),
			tuiAction("d", "销毁实例和代理", "tct down", present && command.Resource != nil),
		),
	}, nil
}

func tuiActions(canCreate bool, extra ...any) []any {
	actions := []any{
		tuiAction("n", "创建实例", "tct quickstart --yes --ttl 2h", canCreate),
		tuiAction("r", "刷新状态", "tct status", true),
	}
	return append(append(actions, extra...), tuiAction("q", "退出面板", "", true))
}

func tuiAction(key, label, command string, enabled bool) map[string]any {
	return map[string]any{"key": key, "label": label, "command": command, "enabled": enabled}
}

func tuiActionEnabled(snapshot map[string]any, key string) bool {
	for _, value := range asSlice(snapshot["actions"]) {
		if action, ok := asMap(value); ok && action.str("key") == key {
			return asBool(action["enabled"])
		}
	}
	return false
}

type tuiPanel struct {
	command  *commandContext
	output   io.Writer
	input    int
	state    *term.State
	snapshot map[string]any
	pending  string
	showLogs bool
}

func runTUIPanel(command *commandContext) (any, error) {
	panel := tuiPanel{command: command, input: int(os.Stdin.Fd()), output: command.Stdout}
	if !term.IsTerminal(panel.input) {
		return nil, fail("INTERACTIVE_TERMINAL_REQUIRED", "tct tui 需要交互式终端。查看状态请运行 tct status，机器读取请加 --json。")
	}
	if panel.output == nil {
		panel.output = os.Stdout
	}
	if err := panel.enter(); err != nil {
		return nil, err
	}
	defer panel.close()
	panel.render("正在读取状态...")
	panel.refresh("")
	if err := panel.loop(os.Stdin); err != nil {
		return nil, err
	}
	return &tuiResult{}, nil
}

func (panel *tuiPanel) loop(input io.Reader) error {
	var buffer [1]byte
	for {
		if _, err := io.ReadFull(input, buffer[:]); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fail("TERMINAL_READ_FAILED", "无法读取终端输入：%v", err)
		}
		key := strings.ToLower(string(buffer[:]))
		switch {
		case panel.showLogs:
			if strings.Contains("ql\x03\x1b", key) {
				panel.showLogs = false
				panel.render("")
			}
		case panel.pending != "":
			panel.confirm(key)
		case key == "q", key == "\x03":
			return nil
		case key == "r":
			panel.render("正在刷新状态...")
			panel.refresh("")
		case key == "n" || key == "d":
			panel.request(key)
		case strings.Contains("cls", key):
			if err := panel.inspect(key); err != nil {
				return err
			}
		}
	}
}

func (panel *tuiPanel) enter() error {
	state, err := term.MakeRaw(panel.input)
	if err != nil {
		return fail("TERMINAL_RAW_FAILED", "无法切换终端到 raw 模式：%v", err)
	}
	panel.state = state
	_, _ = io.WriteString(panel.output, "\x1b[?1049h\x1b[?25l\x1b[2J\x1b[H")
	return nil
}

func (panel *tuiPanel) close() {
	_, _ = io.WriteString(panel.output, "\x1b[?25h\x1b[?1049l")
	if panel.state != nil {
		_ = term.Restore(panel.input, panel.state)
		panel.state = nil
	}
}

func (panel *tuiPanel) refresh(message string) {
	snapshot, err := panel.command.tuiSnapshot()
	if err != nil {
		snapshot = tuiFailureSnapshot(err)
		if message == "" {
			message = "状态读取失败：" + err.Error()
		} else {
			message += " 状态刷新失败：" + err.Error()
		}
	}
	panel.snapshot = snapshot
	panel.render(message)
}

func tuiFailureSnapshot(err error) map[string]any {
	message := "状态读取失败。"
	if err != nil {
		message = "状态读取失败：" + err.Error()
	}
	return map[string]any{
		"ready": false, "hints": []string{message}, "status": map[string]any{},
		"actions": tuiActions(false),
	}
}

func (panel *tuiPanel) request(key string) {
	create := key == "n"
	if tuiActionEnabled(panel.snapshot, key) {
		panel.pending = key
		panel.render(boolLabel(create, "再次按 n 创建 2 小时抢占式实例，按其他键取消。", "再次按 d 确认销毁实例和代理，按其他键取消。"))
		return
	}
	status, _ := asMap(panel.snapshot["status"])
	instance, _ := asMap(status["instance"])
	if create {
		panel.render(boolLabel(len(instance) > 0, "已有实例记录。运行 tct up 复用，或先按 d 销毁。", "创建需要腾讯云凭据。运行 tct init 配置后按 r 刷新。"))
	} else {
		panel.render(boolLabel(len(instance) > 0, "销毁需要腾讯云凭据。运行 tct init 配置后重试。", "当前没有实例记录。"))
	}
}

func (panel *tuiPanel) confirm(key string) {
	pending := panel.pending
	panel.pending = ""
	create := pending == "n"
	if key != pending {
		panel.render(boolLabel(create, "已取消创建。", "已取消销毁。"))
		return
	}
	child := *panel.command
	message := "实例和代理已清理。"
	if create {
		panel.render("正在创建实例和代理，通常需要 1 到 3 分钟...")
		child.Command, child.Options.QuickstartYes = "quickstart", true
		message = `实例和代理已创建，运行 eval "$(tct env)" 在当前终端启用。`
	} else {
		panel.render("正在销毁实例和代理...")
		child.Command, child.Options.Confirm = "down", true
	}
	if _, err := child.execute(); err != nil {
		message = boolLabel(create, "创建失败：", "销毁失败：") + err.Error()
	}
	panel.refresh(message)
}

func (panel *tuiPanel) inspect(key string) error {
	if key != "l" && !tuiActionEnabled(panel.snapshot, key) {
		panel.render(boolLabel(key == "s", "当前没有可用实例。运行 tct quickstart 查看创建流程。", "代理没有运行。运行 tct restart 后再检查出口。"))
		return nil
	}
	child := *panel.command
	if key == "s" {
		panel.close()
		child.Command = "shell"
		message := "已退出远端 shell。"
		if _, err := child.execute(); err != nil {
			message = "远端 shell 失败：" + err.Error()
		}
		if err := panel.enter(); err != nil {
			return err
		}
		panel.render(message)
		return nil
	}
	logs := key == "l"
	panel.render(boolLabel(logs, "正在读取代理日志...", "正在通过代理检查出口..."))
	child.Command = boolLabel(logs, "logs", "check")
	data, err := child.execute()
	result, _ := asMap(data)
	switch {
	case err != nil:
		panel.render(boolLabel(logs, "读取日志失败：", "出口检查失败：") + err.Error())
	case logs:
		panel.showLogs = true
		panel.render(sanitizePanelText(result.str("text")))
	default:
		panel.refresh("出口检查完成，出口 IP：" + defaultIfEmpty(result.str("exit_ip"), "未识别") + "。")
	}
	return nil
}

func (panel *tuiPanel) render(message string) {
	var buffer strings.Builder
	out := textOutput{writer: &buffer}
	out.print("\x1b[2J\x1b[H\x1b[1mTempCloudTunnel 控制面板\x1b[0m\n\n")
	if panel.showLogs {
		out.printf("代理日志\n\n%s\n\n按 q 返回概览，按 Ctrl+C 退出。\n", defaultText(message, "  暂无日志。"))
	} else {
		if panel.snapshot != nil {
			_ = renderTUISnapshotText(&buffer, panel.snapshot)
		}
		out.line("\n消息：", message)
		out.print("\n按 q 退出面板。按 n 创建，r 刷新，c 检查出口，s 打开 shell，l 查看日志，d 销毁实例。\n")
	}
	_, _ = io.WriteString(panel.output, buffer.String())
}

func renderTUISnapshotText(writer io.Writer, snapshot map[string]any) error {
	out := textOutput{writer: writer}
	status, _ := asMap(snapshot["status"])
	out.pairs(textRows{
		{"面板状态", boolLabel(asBool(snapshot["ready"]), "已就绪", "未就绪")},
		{"配置文件", defaultText(asString(snapshot["config_path"]), "未确定")},
		{"状态目录", defaultText(asString(snapshot["state_dir"]), "未确定")},
		{"腾讯云凭据", tuiCredentialLabel(snapshot)},
	})
	out.print("\n实例\n")
	if instance, _ := asMap(status["instance"]); len(instance) == 0 {
		out.print("  还没有实例。运行 tct quickstart 查看创建流程。\n")
	} else {
		cloud, _ := asMap(status["cloud"])
		out.pairs(textRows{
			{"实例 ID", defaultText(instance.str("id"), "未知")},
			{"地域", strings.TrimSpace(instance.str("region") + " / " + instance.str("zone"))},
			{"机型", instance.str("instance_type")},
			{"公网 IP", defaultText(instance.str("ip"), "暂无")},
			{"云端状态", localizedState(defaultText(cloud.str("state"), instance.str("cloud_state")))},
			{"小时价", formatHourly(instance["price_hour"])},
		})
	}
	out.print("\n代理\n")
	proxy, _ := asMap(status["proxy"])
	state := proxy.str("state")
	out.pairs(textRows{
		{"代理状态", localizedProxyState(state, defaultText(state, "暂时无法确认"))},
		{"监听地址", strings.TrimSpace(proxy.str("listen_host") + ":" + proxy.str("listen_port"))},
		{"SOCKS URL", defaultText(status.str("socks_url"), "暂无")},
		{"到期时间", defaultText(expiryText(status), "没有设置 TTL")},
		{"Watchdog", defaultText(formatWatchdog(status["watchdog"]), "未启用")},
	})
	if hints := asSlice(snapshot["hints"]); len(hints) > 0 {
		out.print("\n下一步\n")
		for _, hint := range hints {
			out.printf("  - %s\n", asString(hint))
		}
	}
	if actions := asSlice(snapshot["actions"]); len(actions) > 0 {
		out.print("\n快捷操作\n")
		out.table("  按键\t操作\t对应命令\t状态", actions, func(action textFields) []string {
			state := boolLabel(asBool(action["enabled"]), "可用", "当前不可用")
			return []string{"  " + action.str("key"), action.str("label"), defaultText(action.str("command"), "无"), state}
		})
	}
	return out.err
}

func tuiCredentialLabel(snapshot map[string]any) string {
	credentials, _ := asMap(snapshot["credentials"])
	if !asBool(credentials["configured"]) {
		if message := credentials.str("error"); message != "" {
			return "不可用：" + message
		}
		return "未配置"
	}
	if path := credentials.str("path"); path != "" {
		return "已配置，文件：" + path
	}
	return boolLabel(credentials.str("source") == "environment", "已配置，来源：环境变量", "已配置")
}

func sanitizePanelText(value string) string {
	value = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(value)
	return strings.TrimRight(strings.Map(func(character rune) rune {
		if character == 0x7f || character < 0x20 && character != '\n' && character != '\t' {
			return -1
		}
		return character
	}, value), "\n")
}
