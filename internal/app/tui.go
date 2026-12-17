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
	"reflect"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hangone/TempCloudTunnel/internal/config"
	"golang.org/x/term"
)

type tuiResult struct{ ExitCode int }

var errTUIInterrupted = errors.New("面板收到退出信号。")

func tuiWantsJSON(options commandOptions) bool {
	return options.JSON || !options.Text && options.Output == "json"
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
	reclaimed := asBool(cloud["reclaimed"]) || reclaimedInstanceState(cloud.str("state"))
	running := strings.EqualFold(proxy.str("state"), "running") && !reclaimed
	active := asBool(status["active"])
	credentials := credentialStatus(command.Options.CredentialsPath)
	configured := asBool(credentials["configured"]) && command.Resource != nil && command.Scan != nil
	path, _ := config.Path(command.Options.ConfigPath)
	hints := make([]string, 0, 3)
	switch {
	case credentials["error"] != nil:
		hints = append(hints, asString(credentials["error"])+"。运行 tct doctor 查看修复方法。")
	case !asBool(credentials["configured"]):
		hints = append(hints, "运行 tct init 配置腾讯云凭据。")
	case !configured:
		hints = append(hints, "运行 tct doctor 检查腾讯云连接。")
	case !present:
		hints = append(hints, "运行 tct quickstart --yes 创建实例和 SOCKS5 代理。")
	case reclaimed:
		hints = append(hints, "腾讯云实例已经回收，运行 tct down 清理本地记录。")
	case cloud.str("error") != "":
		hints = append(hints, "云端查询失败，运行 tct doctor 检查连接。")
	case cloud.str("state") != "RUNNING":
		hints = append(hints, "等待实例进入运行状态，按 r 刷新。")
	case active:
		hints = append(hints, `在当前终端启用代理：eval "$(tct env)"`)
	default:
		hints = append(hints, "运行 tct restart 恢复代理。")
	}
	if present && !reclaimed {
		if expiry := expiryText(status); expiry != "" {
			hints = append(hints, "实例到期时间："+expiry+"。")
		} else {
			hints = append(hints, "实例持续计费，任务结束运行 tct down。")
		}
	}
	result := map[string]any{
		"ready": active, "hints": hints, "status": status,
		"config_path": path, "state_dir": command.Paths.StateDir, "credentials": credentials,
		"actions": tuiActions(!present && configured,
			tuiAction("c", "检查出口", "tct check", running),
			tuiAction("s", "打开远端 shell", "tct shell", present && configured && cloud.str("state") == "RUNNING"),
			tuiAction("l", "查看代理日志", "tct logs --lines 100", true),
			tuiAction("d", "销毁实例和代理", "tct down", present && configured),
		),
	}
	sanitized, _ := sanitizeSnapshot(result).(map[string]any)
	return sanitized, nil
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
	command   *commandContext
	output    io.Writer
	reader    io.Reader
	signals   <-chan os.Signal
	input     int
	state     *term.State
	snapshot  map[string]any
	pending   string
	showLogs  bool
	showHelp  bool
	report    string
	result    textFields
	quote     textFields
	logs      []string
	scroll    int
	selected  int
	width     int
	height    int
	message   string
	busy      string
	canCancel bool
	stopping  bool
	noColor   bool
	ttl       string
}

func tuiTerminalError() *Error {
	return failHint("INTERACTIVE_TERMINAL_REQUIRED", "面板需要终端输入和输出。", "查看状态用 tct status，读取快照用 tct tui --json。")
}

func runTUIPanel(command *commandContext) (any, error) {
	panel := tuiPanel{command: command, input: int(os.Stdin.Fd()), output: command.Stdout}
	if panel.output == nil {
		panel.output = os.Stdout
	}
	if !term.IsTerminal(panel.input) || !writerIsTerminal(panel.output) {
		return nil, tuiTerminalError()
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	panel.signals = signals
	panel.noColor = !terminalColorEnabled(panel.output, command.Options.Color)
	if err := panel.enter(); err != nil {
		return nil, err
	}
	defer panel.close()
	panel.refresh("", false)
	if err := panel.loop(os.Stdin); err != nil {
		if errors.Is(err, errTUIInterrupted) {
			panel.close()
			return &tuiResult{}, nil
		}
		return nil, err
	}
	panel.close()
	panel.printHandoff()
	return &tuiResult{}, nil
}

func (panel *tuiPanel) loop(input io.Reader) error {
	panel.reader = input
	minute := time.Now().Unix() / 60
	for !panel.stopping {
		select {
		case <-panel.signals:
			return errTUIInterrupted
		default:
		}
		key, err := readPanelKey(input, 250)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fail("TERMINAL_READ_FAILED", "读取终端输入失败：%v", err)
		}
		if key == "" {
			now := time.Now().Unix() / 60
			if panel.resize() || now != minute && len(panel.instance()) > 0 {
				minute = now
				panel.draw()
			}
			continue
		}
		if key == "\x03" {
			return nil
		}
		if panel.state != nil && panel.resize() {
			panel.pending = ""
			if key != "q" && key != "esc" {
				for {
					queued, readErr := panel.readKey(0)
					if queued == "\x03" || readErr != nil {
						return readErr
					}
					if queued == "" {
						break
					}
				}
				panel.draw()
				continue
			}
		}
		if err := panel.handleKey(key); err != nil {
			return err
		}
	}
	return nil
}

func (panel *tuiPanel) enter() error {
	state, err := enableTerminalRaw(panel.input)
	if err != nil {
		return fail("TERMINAL_RAW_FAILED", "无法切换终端到 raw 模式：%v", err)
	}
	panel.state = state
	panel.resize()
	_, _ = io.WriteString(panel.output, "\x1b[?1049h\x1b[?25l\x1b[?2004h\x1b[2J\x1b[H")
	return nil
}

func (panel *tuiPanel) close() {
	if panel.state == nil {
		return
	}
	state := panel.state
	panel.state = nil
	if panel.output != nil {
		_, _ = io.WriteString(panel.output, "\x1b[?2004l\x1b[?25h\x1b[?1049l")
	}
	_ = restoreTerminal(panel.input, state)
}

func (panel *tuiPanel) refresh(message string, manual bool) {
	if panel.stopping {
		panel.draw()
		return
	}
	selected := ""
	if manual {
		selected = panel.menu()[panel.selected].key
	}
	child := *panel.command
	data, err := panel.runTask(&child, "正在读取状态", manual, func() (any, error) {
		if panel.snapshot != nil {
			if err := child.prepareCloud(); err != nil {
				return nil, err
			}
		}
		return child.tuiSnapshot()
	})
	if errors.Is(err, context.Canceled) {
		panel.render("已取消刷新。")
		return
	}
	snapshot, _ := data.(map[string]any)
	if err != nil {
		snapshot = tuiFailureSnapshot(err)
		message = strings.TrimSpace(message + " 状态读取失败：" + err.Error())
	}
	panel.command = &child
	panel.snapshot, panel.quote = snapshot, nil
	panel.selected = 0
	for index, action := range panel.menu() {
		if action.key == selected {
			panel.selected = index
		}
	}
	panel.render(message)
}

func tuiFailureSnapshot(err error) map[string]any {
	message := "状态读取失败。"
	if err != nil {
		message = "状态读取失败：" + err.Error()
	}
	snapshot := map[string]any{
		"ready": false, "hints": []string{message}, "status": map[string]any{},
		"actions": tuiActions(false, tuiAction("l", "查看代理日志", "tct logs --lines 100", true)),
	}
	sanitized, _ := sanitizeSnapshot(snapshot).(map[string]any)
	return sanitized
}

func (panel *tuiPanel) request(key string) {
	if tuiActionEnabled(panel.snapshot, key) {
		panel.pending = key
		panel.ttl = defaultQuickstartTTL
		panel.render("")
		return
	}
	panel.render(panel.reason(key))
}

func (panel *tuiPanel) confirm(key string) {
	pending := panel.pending
	create := pending == "n"
	if !panel.canConfirm(panel.confirmationRows()) {
		key = "esc"
	}
	if create && (key == "left" || key == "right") {
		choices := panelTTLChoices
		for index, value := range choices {
			if value == panel.ttl {
				step := 1
				if key == "left" {
					step = -1
				}
				panel.ttl = choices[(index+step+len(choices))%len(choices)]
				break
			}
		}
		panel.draw()
		return
	}
	panel.pending = ""
	if key != pending {
		panel.render(boolLabel(create, "已取消创建。", "已取消销毁。"))
		return
	}
	child := *panel.command
	operation := boolLabel(create, "创建", "销毁")
	if create {
		child.Command, child.Options.QuickstartYes, child.Options.QuickstartTTL = "quickstart", true, panel.ttl
	} else {
		child.Command, child.Options.Confirm = "down", true
	}
	data, err := panel.change(&child, "正在"+operation+"实例和代理")
	message := "实例和代理已清理。"
	if err != nil {
		message = panelError(operation, err)
	} else if create {
		result, _ := asMap(data)
		check, _ := asMap(result["check"])
		message = "实例和代理已创建。" + exitSummary(check)
	}
	if panel.stopping {
		return
	}
	panel.refresh(message, false)
}

func panelError(action string, err error) string {
	if errors.Is(err, context.Canceled) {
		return "已取消" + action + "。"
	}
	message := action + "失败：" + err.Error()
	var detail *Error
	if errors.As(err, &detail) && detail.Hint != "" {
		message += " " + detail.Hint
	}
	return message
}

func (panel *tuiPanel) change(child *commandContext, stage string) (any, error) {
	expected := panel.instance()
	create := child.Command == "quickstart"
	return panel.runTask(child, stage, false, func() (any, error) {
		if err := ensureStateDir(child.Paths.StateDir); err != nil {
			return nil, err
		}
		lock, err := child.lockState()
		if err != nil {
			return nil, err
		}
		defer lock.Close()
		current, err := loadMachineState(child.Paths.StateFile)
		if err != nil {
			return nil, err
		}
		if create && current != nil || !create && (current == nil || current.InstanceID != expected.str("id") || current.Region != expected.str("region")) {
			return nil, fail("STATE_CHANGED", "实例记录已变更，请核对后重新操作。")
		}
		if child.Command == "restart" && current.ListenPort > 0 {
			child.Options.ListenPort = current.ListenPort
			child.Options.ListenHost = defaultText(current.ListenHost, child.Options.ListenHost)
			if err := normalizeListenOptions(child.Command, &child.Options); err != nil {
				return nil, err
			}
		}
		return child.executeUnlocked()
	})
}

func exitSummary(check textFields) string {
	status := asInt(check["status_code"])
	if address := check.str("exit_ip"); address != "" && status >= 200 && status < 300 {
		return "出口 IP  " + address + "  " + check.str("duration_ms") + " ms"
	}
	return "出口待确认，按 c 重试。" + check.str("error")
}

func (panel *tuiPanel) inspect(key string) error {
	child := *panel.command
	if key == "s" || key == "i" {
		panel.close()
		label, message := "远端 shell", "已退出远端 shell。"
		if key == "i" {
			child.Command = "init"
			child.Stderr = panel.output
			child.Progress = func(stage string) { fmt.Fprintln(panel.output, stage) }
			label, message = "配置凭据", "腾讯云凭据已验证并保存。"
		} else {
			child.Command = "shell"
			child.Options.InstanceID = panel.instance().str("id")
			child.Options.Region = panel.instance().str("region")
			fmt.Fprintln(panel.output, "正在连接", child.Options.InstanceID, "，输入 exit 返回面板。")
		}
		if _, err := child.execute(); err != nil {
			message = panelError(label, err)
		}
		if err := panel.enter(); err != nil {
			return err
		}
		panel.refresh(message, false)
		return nil
	}
	if key == "x" || key == "u" {
		child.Command = boolLabel(key == "x", "stop", "restart")
		action := boolLabel(key == "x", "暂停本地代理", "恢复本地代理")
		_, err := panel.change(&child, "正在"+action)
		message := boolLabel(key == "x", "本地代理已暂停，实例继续计费。", "本地代理已恢复。按 c 检查出口。")
		if err != nil {
			message = panelError(action, err)
		}
		panel.refresh(message, false)
		return nil
	}
	if key == "p" || key == "v" {
		panel.closePage()
		if key == "p" {
			panel.quote = nil
		}
		child.Command = boolLabel(key == "p", "plan", "doctor")
		label := boolLabel(key == "p", "查询价格", "诊断环境")
		data, err := panel.runTask(&child, "正在"+label, true, child.execute)
		if err != nil {
			panel.render(panelError(label, err))
			return nil
		}
		panel.report = key
		panel.result, _ = asMap(data)
		if key == "p" {
			panel.quote, _ = asMap(panel.result["recommended"])
		}
		panel.render("")
		return nil
	}
	if key == "l" {
		child.Command, child.Options.Lines = "logs", 100
		data, err := child.execute()
		if err != nil {
			panel.showLogs = false
			panel.render("读取日志失败：" + err.Error())
			return nil
		}
		result, _ := asMap(data)
		panel.showLogs = true
		panel.logs = strings.Split(defaultText(sanitizePanelText(result.str("text")), "暂无日志。"), "\n")
		panel.scroll = len(panel.pageContent())
		panel.draw()
		return nil
	}
	child.Command = "check"
	data, err := panel.runTask(&child, "正在检查代理出口", true, child.execute)
	if err != nil {
		panel.render(panelError("出口检查", err))
	} else {
		result, _ := asMap(data)
		panel.render(exitSummary(result))
	}
	return nil
}

func (panel *tuiPanel) runTask(child *commandContext, stage string, cancelable bool, run func() (any, error)) (any, error) {
	if panel.state == nil {
		return run()
	}
	ctx, cancel := context.WithCancel(child.baseContext())
	defer cancel()
	previous := child.Context
	child.Context = ctx
	panel.canCancel = cancelable
	finished := false
	defer func() {
		if !finished {
			return
		}
		child.Context, child.Progress, panel.busy = previous, nil, ""
	}()
	progress := make(chan string, 16)
	child.Progress = func(value string) {
		select {
		case progress <- value:
		default:
		}
	}
	type taskOutcome struct {
		data any
		err  error
	}
	outcomes := make(chan taskOutcome, 1)
	go func() {
		data, err := run()
		outcomes <- taskOutcome{data: data, err: err}
	}()
	started := time.Now()
	canceled := false
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		message := fmt.Sprintf("%s  %ds", stage, int(time.Since(started).Seconds()))
		if message != panel.busy || panel.resize() {
			panel.busy = message
			panel.draw()
		}
		select {
		case <-panel.signals:
			panel.stopping = true
			cancel()
			return nil, context.Canceled
		case outcome := <-outcomes:
			draining := !canceled
			for draining {
				select {
				case next := <-progress:
					panel.busy = next
					panel.draw()
				default:
					draining = false
				}
			}
			finished = true
			if canceled {
				return nil, context.Canceled
			}
			return outcome.data, outcome.err
		case stage = <-progress:
		case <-ticker.C:
			for {
				key, readErr := panel.readKey(0)
				if key == "esc" && cancelable {
					canceled = true
					cancel()
					break
				}
				if readErr != nil || key == "q" || key == "\x03" {
					panel.stopping = true
					panel.draw()
					if cancelable || panel.snapshot == nil {
						cancel()
					}
					break
				}
				if key == "" {
					break
				}
			}
		}
	}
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
	proxyRows := textRows{
		{"代理状态", localizedProxyState(state, defaultText(state, "暂时无法确认"))},
		{"SOCKS URL", defaultText(status.str("socks_url"), "暂无")},
	}
	if instance, _ := asMap(status["instance"]); len(instance) > 0 {
		proxyRows.optional("到期时间", defaultText(expiryText(status), "手动回收"))
		proxyRows.optional("自动回收进程", formatWatchdog(status["watchdog"]))
	}
	out.pairs(proxyRows)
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

func (panel *tuiPanel) readKey(timeout int) (string, error) {
	input := panel.reader
	if input == nil {
		input = os.Stdin
	}
	if timeout == 0 {
		if _, ok := input.(*os.File); !ok {
			return "", nil
		}
	}
	return readPanelKey(input, timeout)
}

func sanitizeSnapshot(value any) any {
	switch typed := value.(type) {
	case nil:
		return nil
	case string:
		return sanitizePanelText(typed)
	case []string:
		result := make([]string, len(typed))
		for index, item := range typed {
			result[index] = sanitizePanelText(item)
		}
		return result
	case []any:
		result := make([]any, len(typed))
		for index, item := range typed {
			result[index] = sanitizeSnapshot(item)
		}
		return result
	case textFields:
		result := make(textFields, len(typed))
		for key, item := range typed {
			result[sanitizePanelText(key)] = sanitizeSnapshot(item)
		}
		return result
	case map[string]string:
		result := make(map[string]string, len(typed))
		for key, item := range typed {
			result[sanitizePanelText(key)] = sanitizePanelText(item)
		}
		return result
	case map[string]any:
		result := make(map[string]any, len(typed))
		for key, item := range typed {
			result[sanitizePanelText(key)] = sanitizeSnapshot(item)
		}
		return result
	}
	kind := reflect.TypeOf(value).Kind()
	switch kind {
	case reflect.Struct, reflect.Slice, reflect.Map, reflect.Pointer:
		encoded, err := json.Marshal(value)
		if err == nil {
			var decoded any
			decoder := json.NewDecoder(bytes.NewReader(encoded))
			decoder.UseNumber()
			if decoder.Decode(&decoded) == nil {
				return sanitizeSnapshot(decoded)
			}
		}
	}
	return value
}

func sanitizePanelText(value string) string {
	var builder strings.Builder
	builder.Grow(len(value))
	for index := 0; index < len(value); {
		if value[index] == 0x1b {
			index = skipTextEscape(value, index)
			continue
		}
		character, size := utf8.DecodeRuneInString(value[index:])
		if character == utf8.RuneError && size == 1 {
			switch value[index] {
			case 0x9b:
				index = skipTextCSI(value, index+1)
			case 0x9d:
				index = skipTextControlString(value, index+1, true)
			case 0x90, 0x98, 0x9e, 0x9f:
				index = skipTextControlString(value, index+1, false)
			default:
				index++
			}
			continue
		}
		if character >= 0x80 && character <= 0x9f {
			next := index + size
			switch character {
			case 0x9b:
				index = skipTextCSI(value, next)
			case 0x9d:
				index = skipTextControlString(value, next, true)
			case 0x90, 0x98, 0x9e, 0x9f:
				index = skipTextControlString(value, next, false)
			default:
				index = next
			}
			continue
		}
		if character == '\r' {
			index += size
			if index < len(value) && value[index] == '\n' {
				index++
			}
			builder.WriteByte('\n')
			continue
		}
		if character == '\n' || character == '\t' {
			builder.WriteRune(character)
			index += size
			continue
		}
		if unicode.IsControl(character) || isBidiTextControl(character) {
			index += size
			continue
		}
		builder.WriteRune(character)
		index += size
	}
	return strings.TrimRight(builder.String(), "\n")
}
