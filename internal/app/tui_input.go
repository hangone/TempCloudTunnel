package app

import (
	"errors"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

func terminalReadable(file *os.File, timeout int) (bool, error) {
	descriptors := []unix.PollFd{{Fd: int32(file.Fd()), Events: unix.POLLIN}}
	for {
		count, err := unix.Poll(descriptors, timeout)
		if !errors.Is(err, unix.EINTR) {
			return count > 0, err
		}
	}
}

func panelByte(input io.Reader, timeout int) (byte, error) {
	if file, ok := input.(*os.File); ok {
		if ready, err := terminalReadable(file, timeout); err != nil || !ready {
			return 0, err
		}
	}
	var value [1]byte
	_, err := io.ReadFull(input, value[:])
	return value[0], err
}

const (
	panelEscapeTimeout = 60
	panelSequenceLimit = 32
	panelControlLimit  = 64 * 1024
	panelPasteLimit    = 8 * 1024 * 1024
)

var errPanelPasteTooLarge = errors.New("终端粘贴内容超过上限。")

func readPanelKey(input io.Reader, timeout int) (string, error) {
	first, err := panelByte(input, timeout)
	if err != nil || first == 0 {
		return "", err
	}
	if first != '\x1b' {
		return strings.ToLower(string(first)), nil
	}
	prefix, err := panelByte(input, panelEscapeTimeout)
	if err != nil {
		if errors.Is(err, io.EOF) {
			return "esc", nil
		}
		return "esc", err
	}
	switch prefix {
	case 0:
		return "esc", nil
	case '[':
		return readPanelCSIKey(input)
	case 'O':
		return readPanelSS3Key(input)
	case ']':
		return readPanelStringSequence(input, true)
	case 'P', 'X', '^', '_':
		return readPanelStringSequence(input, false)
	default:
		return "esc", nil
	}
}

func readPanelCSIKey(input io.Reader) (string, error) {
	var params strings.Builder
	final := byte(0)
	truncated := false
	for {
		value, err := panelByte(input, panelEscapeTimeout)
		if err != nil || value == 0 {
			return "ignore", err
		}
		if value >= 0x40 && value <= 0x7e {
			final = value
			break
		}
		if value < 0x20 || value > 0x3f {
			return "ignore", nil
		}
		if params.Len() >= panelSequenceLimit {
			truncated = true
			continue
		}
		params.WriteByte(value)
	}
	if truncated || final == 0 {
		return "ignore", nil
	}
	sequence := params.String() + string(final)
	switch sequence {
	case "200~":
		return readPanelBracketedPaste(input)
	case "5~":
		return "pageup", nil
	case "6~":
		return "pagedown", nil
	case "1~", "7~":
		return "home", nil
	case "4~", "8~":
		return "end", nil
	}
	switch final {
	case 'A', 'Z':
		return "up", nil
	case 'B':
		return "down", nil
	case 'C':
		return "right", nil
	case 'D':
		return "left", nil
	case 'H':
		return "home", nil
	case 'F':
		return "end", nil
	}
	return "ignore", nil
}

func readPanelSS3Key(input io.Reader) (string, error) {
	value, err := panelByte(input, panelEscapeTimeout)
	if err != nil || value == 0 {
		return "ignore", err
	}
	switch value {
	case 'A', 'Z':
		return "up", nil
	case 'B':
		return "down", nil
	case 'C':
		return "right", nil
	case 'D':
		return "left", nil
	case 'H':
		return "home", nil
	case 'F':
		return "end", nil
	}
	return "ignore", nil
}

func readPanelStringSequence(input io.Reader, allowBell bool) (string, error) {
	previousEscape := false
	for consumed := 0; consumed < panelControlLimit; consumed++ {
		value, err := panelByte(input, -1)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return "ignore", io.EOF
			}
			return "ignore", err
		}
		if value == '\x03' {
			return "\x03", nil
		}
		if allowBell && value == '\x07' {
			return "ignore", nil
		}
		if previousEscape && value == '\\' {
			return "ignore", nil
		}
		previousEscape = value == '\x1b'
	}
	return "ignore", nil
}

func readPanelBracketedPaste(input io.Reader) (string, error) {
	const endPaste = "\x1b[201~"
	matched := 0
	consumed := 0
	for {
		value, err := panelByte(input, -1)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return "ignore", io.EOF
			}
			return "ignore", err
		}
		if value == '\x03' {
			return "\x03", nil
		}
		consumed++
		if consumed > panelPasteLimit {
			return "ignore", errPanelPasteTooLarge
		}
		if value == endPaste[matched] {
			matched++
			if matched == len(endPaste) {
				return "ignore", nil
			}
		} else if value == '\x1b' {
			matched = 1
		} else {
			matched = 0
		}
	}
}

func (panel *tuiPanel) handleKey(key string) error {
	if panel.showLogs || panel.showHelp || panel.report != "" {
		switch key {
		case "r":
			if panel.showLogs {
				return panel.inspect("l")
			}
			if panel.report != "" {
				return panel.inspect(panel.report)
			}
		case "n":
			if panel.report == "p" && tuiActionEnabled(panel.snapshot, "n") {
				panel.closePage()
				panel.request(key)
				return nil
			}
		case "q", "esc", "?", "l":
			panel.closePage()
		case "up", "k":
			panel.scroll--
		case "down", "j":
			panel.scroll++
		case "pageup", "left":
			panel.scroll -= panel.pageSize()
		case "pagedown", "right", " ":
			panel.scroll += panel.pageSize()
		case "home", "g":
			panel.scroll = 0
		case "end":
			panel.scroll = len(panel.pageContent())
		}
		panel.draw()
		return nil
	}
	if panel.pending != "" {
		panel.confirm(key)
		return nil
	}
	if panel.width > 0 && (panel.width < 22 || panel.height < 5) && key != "q" && key != "esc" {
		return nil
	}
	menu := panel.menu()
	switch key {
	case "q", "esc":
		panel.stopping = true
		return nil
	case "?", "h":
		panel.showHelp = true
		panel.scroll = 0
		panel.draw()
		return nil
	case "up", "k", "down", "j", "\t", "home", "end":
		switch key {
		case "up", "k":
			panel.selected = (panel.selected + len(menu) - 1) % len(menu)
		case "home":
			panel.selected = 0
		case "end":
			panel.selected = len(menu) - 1
		default:
			panel.selected = (panel.selected + 1) % len(menu)
		}
		panel.render("")
		return nil
	case "\r", "\n":
		key = menu[panel.selected].key
	}
	switch key {
	case "r":
		panel.refresh("状态已刷新。", true)
	case "n", "d":
		panel.request(key)
	case "i", "l", "c", "s", "p", "v", "x", "u":
		for _, action := range menu {
			if key == action.key {
				return panel.inspect(key)
			}
		}
		panel.render(panel.reason(key))
	}
	return nil
}

func (panel *tuiPanel) closePage() {
	panel.showHelp, panel.showLogs = false, false
	panel.scroll, panel.logs = 0, nil
	panel.report, panel.result = "", nil
}

func (panel *tuiPanel) instance() textFields {
	status, _ := asMap(panel.snapshot["status"])
	instance, _ := asMap(status["instance"])
	return instance
}

type panelAction struct{ key, label, detail string }

func (panel *tuiPanel) menu() []panelAction {
	credentials, _ := asMap(panel.snapshot["credentials"])
	var choices []panelAction
	add := func(key, label, detail string) {
		choices = append(choices, panelAction{key, label, detail})
	}
	if len(credentials) != 0 && !asBool(credentials["configured"]) && credentials.str("error") == "" {
		add("i", "配置腾讯云凭据", "隐藏输入，验证后保存到本机")
	}
	if tuiActionEnabled(panel.snapshot, "n") {
		add("n", "创建实例", "选择时长，确认后开始计费")
		add("p", "查询价格", "比较可售机型和小时价")
	}
	if tuiActionEnabled(panel.snapshot, "c") {
		add("c", "检查出口", "查看出口 IP 和延迟")
	} else if tuiActionEnabled(panel.snapshot, "s") {
		add("u", "恢复本地代理", "连接当前实例")
	}
	if tuiActionEnabled(panel.snapshot, "s") {
		add("s", "打开远端 shell", "输入 exit 返回面板")
	}
	if asBool(panel.snapshot["ready"]) {
		add("x", "暂停本地代理", "保留实例，继续计费")
	}
	add("v", "诊断环境", "检查凭据、目录和端口")
	add("l", "查看代理日志", "最近 100 行")
	add("r", "刷新状态", "重新读取凭据和实例状态")
	if tuiActionEnabled(panel.snapshot, "d") {
		add("d", "销毁实例", "核对实例后清理云资源")
	}
	return choices
}

func (panel *tuiPanel) reason(key string) string {
	if key == "i" {
		return "按 ? 查看凭据来源，按 v 诊断环境。"
	}
	if key == "n" && len(panel.instance()) > 0 {
		return "已有实例记录，按 r 核对状态。"
	}
	if key == "p" && len(panel.instance()) > 0 {
		return "当前实例的小时价见详情，按 ? 查看。"
	}
	if key != "n" && key != "p" && len(panel.instance()) == 0 {
		return "请先创建实例。按 ? 查看步骤。"
	}
	credentials, _ := asMap(panel.snapshot["credentials"])
	if len(credentials) == 0 || credentials.str("error") != "" {
		return "按 v 诊断环境，按 ? 查看详情。"
	}
	if !asBool(credentials["configured"]) {
		return "按 i 配置腾讯云凭据。"
	}
	if key == "c" && tuiActionEnabled(panel.snapshot, "s") {
		return "按 u 恢复本地代理，再按 c 检查出口。"
	}
	return "按 r 刷新云端状态，按 ? 查看详情。"
}
