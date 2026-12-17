package app

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"
)

const (
	panelTitle    = "1;36"
	panelSelected = "1;7"
	panelMuted    = "2"
	panelReady    = "1;32"
	panelNotice   = "1;33"
	panelDanger   = "1;31"
)

type panelLine struct{ style, text string }

func (panel *tuiPanel) resize() bool {
	width, height, err := term.GetSize(panel.input)
	if err != nil || width < 1 || height < 1 {
		width, height = 80, 24
	}
	changed := width != panel.width || height != panel.height
	panel.width, panel.height = width, height
	return changed
}

func (panel *tuiPanel) render(message string) {
	panel.message = message
	panel.draw()
}

func panelClip(value string, columns int) string {
	if columns <= 0 {
		return ""
	}
	if panelTextWidth(value) <= columns {
		return value
	}
	width := 0
	for index := 0; index < len(value); {
		size, cells := nextPanelCluster(value[index:])
		if size <= 0 {
			break
		}
		if width+cells > columns-1 {
			return value[:index] + "…"
		}
		width += cells
		index += size
	}
	return value
}

func (panel *tuiPanel) draw() {
	if panel.width == 0 || panel.height == 0 {
		panel.width, panel.height = 80, 24
	}
	lines := panel.frame()
	var buffer strings.Builder
	buffer.WriteString("\x1b[H")
	for index, line := range lines[:min(len(lines), panel.height)] {
		if index > 0 {
			buffer.WriteString("\r\n")
		}
		text := strings.ReplaceAll(sanitizePanelText(line.text), "\n", " ")
		text = panelClip(strings.ReplaceAll(text, "\t", "  "), panel.width-1)
		if line.style != "" && !panel.noColor {
			buffer.WriteString("\x1b[" + line.style + "m" + text + "\x1b[0m")
		} else {
			buffer.WriteString(text)
		}
		buffer.WriteString("\x1b[K")
	}
	buffer.WriteString("\x1b[J")
	_, _ = io.WriteString(panel.output, buffer.String())
}

func (panel *tuiPanel) frame() []panelLine {
	if panel.height < 5 || panel.width < 22 {
		return []panelLine{{panelNotice, "请放大窗口"}, {"", "至少 22 列 5 行"}, {"", "q 退出"}}
	}
	if panel.showHelp || panel.showLogs || panel.report != "" {
		return panel.page()
	}
	if panel.pending != "" {
		return panel.confirmation()
	}
	compact := panel.width < 58 || panel.height < 16
	name := boolLabel(compact, "tct", "TempCloudTunnel")
	lines := []panelLine{{panelTitle, "  " + name + "    " + panel.headline()}}
	rule := panelLine{panelMuted, "  " + strings.Repeat("─", min(panel.width-5, 76))}
	if !compact {
		lines = append(lines, rule)
	}
	if panel.busy != "" {
		for _, row := range wrapPanelRows([]string{panel.busy}, panel.width-3) {
			if len(lines) < panel.height-1 {
				lines = append(lines, panelLine{panelNotice, "  " + row})
			}
		}
		footer := boolLabel(panel.canCancel, "Esc 取消  q 退出", "q 操作完成后退出")
		if panel.stopping {
			footer = "操作结束后退出"
		}
		return append(lines, panelLine{panelMuted, "  " + footer})
	}
	summary := panel.summary(compact)
	menu := panel.menu()
	footer := "  ↑↓ 选择    Enter 执行    ? 详情和帮助    q 退出"
	if compact {
		footer = " ↑↓ 选择  Enter 执行  ? 帮助  q 退出"
		if panel.width < 38 {
			footer = "↑↓ Enter ?帮助 q 退出"
		}
	}
	remaining := panel.height - len(lines) - 1
	var feedback []panelLine
	if panel.message != "" {
		style := panelReady
		switch {
		case strings.Contains(panel.message, "失败"):
			style = panelDanger
		case strings.HasPrefix(panel.message, "已取消"):
			style = panelMuted
		case strings.Contains(panel.message, "计费") || strings.Contains(panel.message, "待确认") || strings.HasPrefix(panel.message, "按"):
			style = panelNotice
		}
		rows := wrapPanelRows([]string{strings.ReplaceAll(sanitizePanelText(panel.message), "\n", " ")}, panel.width-3)
		for _, row := range rows[:min(len(rows), 3, remaining-2)] {
			feedback = append(feedback, panelLine{style, "  " + row})
		}
		if len(feedback) < len(rows) {
			last := &feedback[len(feedback)-1]
			last.text = panelClip(last.text, panel.width-10) + "  ? 详情"
		}
		remaining -= len(feedback)
	}
	reserved := min(len(summary), max(1, remaining-3))
	visible := min(len(menu), remaining-reserved)
	lines = append(lines, summary[:reserved]...)
	if !compact && remaining-reserved-visible >= 2 {
		lines = append(lines, panelLine{}, panelLine{panelTitle, "  选择操作"})
	}
	start := min(max(0, panel.selected-visible/2), len(menu)-visible)
	for index, action := range menu[start : start+visible] {
		style, marker := "", "   "
		if action.key == "d" {
			style = panelDanger
		}
		if index+start == panel.selected {
			style, marker = panelSelected, " > "
		}
		label := marker + action.key + "  " + action.label
		if panel.width >= 55 {
			label += strings.Repeat(" ", max(2, 24-panelTextWidth(label))) + action.detail
		} else if visible < len(menu) && index+start == panel.selected {
			position := fmt.Sprintf("%d/%d", panel.selected+1, len(menu))
			label = panelClip(label, panel.width-len(position)-3)
			label += strings.Repeat(" ", panel.width-panelTextWidth(label)-len(position)-2) + position
		}
		lines = append(lines, panelLine{style, label})
	}
	if len(lines)+len(feedback)+1 < panel.height {
		lines = append(lines, rule)
	}
	lines = append(lines, feedback...)
	return append(lines, panelLine{panelMuted, footer})
}

func (panel *tuiPanel) headline() string {
	credentials, _ := asMap(panel.snapshot["credentials"])
	switch {
	case panel.snapshot == nil:
		return "控制面板"
	case len(credentials) == 0:
		return "状态读取失败"
	case asBool(panel.snapshot["ready"]):
		return "代理已就绪"
	case !asBool(credentials["configured"]):
		return "待配置凭据"
	case len(panel.instance()) == 0:
		return "待创建实例"
	case tuiActionEnabled(panel.snapshot, "s") && !tuiActionEnabled(panel.snapshot, "c"):
		return "代理已暂停"
	default:
		return "实例待检查"
	}
}

func (panel *tuiPanel) summary(compact bool) []panelLine {
	status, _ := asMap(panel.snapshot["status"])
	instance := panel.instance()
	proxy, _ := asMap(status["proxy"])
	cloud, _ := asMap(status["cloud"])
	credentials, _ := asMap(panel.snapshot["credentials"])
	var lines []panelLine
	if len(instance) == 0 {
		switch {
		case len(credentials) == 0:
			return []panelLine{{panelNotice, "  按 ? 查看错误，按 r 重试。"}}
		case credentials.str("error") != "":
			lines = append(lines, panelLine{panelNotice, "  按 v 诊断凭据，按 ? 查看文件路径。"})
		case !asBool(credentials["configured"]):
			lines = append(lines, panelLine{"", "  首次使用，按 i 配置凭据。"})
			if !compact {
				lines = append(lines, panelLine{"", "  准备腾讯云 CAM 的 SecretId 和 SecretKey。"},
					panelLine{panelMuted, "  验证后可查价、选时长，确认创建后开始计费。"})
			}
		case !tuiActionEnabled(panel.snapshot, "n"):
			lines = append(lines, panelLine{panelNotice, "  按 v 检查云端连接。"})
		default:
			lines = append(lines, panelLine{"", "  按 p 查价，按 n 选择使用时长。"})
			if !compact {
				lines = append(lines, panelLine{panelMuted, "  计划监听  " + status.str("socks_url")})
			}
		}
		return lines
	}
	state := localizedState(defaultText(cloud.str("state"), instance.str("cloud_state")))
	proxyState := localizedProxyState(proxy.str("state"), "待检查")
	if asBool(panel.snapshot["ready"]) {
		lines = append(lines, panelLine{panelReady, "  " + status.str("socks_url")})
	} else {
		lines = append(lines, panelLine{panelNotice, "  实例 " + state + "   代理 " + proxyState})
	}
	if asBool(cloud["reclaimed"]) || reclaimedInstanceState(cloud.str("state")) {
		lines = append(lines, panelLine{panelNotice, "  实例已回收，按 d 清理记录。"})
	} else {
		lines = append(lines, panelLifetime(status, compact))
		if cloud.str("error") != "" {
			lines = append(lines, panelLine{panelNotice, "  按 v 诊断环境，按 ? 查看错误。"})
		}
	}
	identity := "  " + instance.str("id") + "   " + instance.str("region")
	if !compact {
		identity += "   " + instance.str("ip")
	}
	lines = append(lines, panelLine{"", identity})
	if !compact {
		lines = append(lines, panelLine{panelMuted, "  " + instance.str("instance_type") + "   " + instance.str("zone") + "   " + formatHourly(instance["price_hour"])})
		if asBool(panel.snapshot["ready"]) {
			lines = append(lines, panelLine{"", "  按 q 退出并保留代理地址和启用命令。"})
		}
	}
	return lines
}

func panelLifetime(status textFields, compact bool) panelLine {
	watchdog, _ := asMap(status["watchdog"])
	instant, err := time.Parse(time.RFC3339, expiryText(status))
	if err != nil || !asBool(watchdog["enabled"]) {
		return panelLine{panelNotice, "  持续计费，按 d 手动回收。"}
	}
	remaining := time.Until(instant)
	if remaining <= 0 {
		return panelLine{panelNotice, "  已到期，按 r 核对回收结果。"}
	}
	minutes := int((remaining-1)/time.Minute) + 1
	left := fmt.Sprintf("%d 分钟", minutes)
	if minutes >= 60 {
		left = fmt.Sprintf("%dh %02dm", minutes/60, minutes%60)
	}
	stamp := instant.Local().Format("01-02 15:04 MST")
	if compact {
		stamp = instant.Local().Format("15:04")
	}
	return panelLine{"", "  剩余 " + left + "   自动回收 " + stamp}
}

func (panel *tuiPanel) printHandoff() {
	status, _ := asMap(panel.snapshot["status"])
	cloud, _ := asMap(status["cloud"])
	if len(panel.instance()) == 0 {
		if strings.Contains(panel.message, "失败") || panel.message == "实例和代理已清理。" {
			fmt.Fprintln(panel.output, sanitizePanelText(panel.message))
		}
		return
	}
	options := panel.command.Options
	command := "tct"
	if os.Args[0] == "./tct" {
		command = "./tct"
	}
	if options.StateDir != "" {
		command += " --state-dir " + shellQuote(options.StateDir)
	}
	if options.ConfigPath != "" {
		command += " --config " + shellQuote(options.ConfigPath)
	}
	if options.CredentialsPath != "" {
		command += " --credentials " + shellQuote(options.CredentialsPath)
	}
	if asBool(panel.snapshot["ready"]) {
		fmt.Fprintln(panel.output, "代理已就绪  "+sanitizePanelText(status.str("socks_url")))
		fmt.Fprintf(panel.output, "  启用代理  eval \"$(%s env)\"\n", command)
	} else if asBool(cloud["reclaimed"]) {
		fmt.Fprintln(panel.output, "实例已回收，清理本地记录请运行 "+command+" down")
		return
	} else {
		fmt.Fprintln(panel.output, "实例记录  "+sanitizePanelText(panel.instance().str("id"))+"  "+command+" status")
	}
	if expires, err := time.Parse(time.RFC3339, expiryText(status)); err == nil {
		fmt.Fprintln(panel.output, "  到期时间  "+expires.Local().Format("2006-01-02 15:04:05 MST"))
	}
	watchdog, _ := asMap(status["watchdog"])
	if !asBool(watchdog["enabled"]) {
		fmt.Fprintln(panel.output, "  实例持续计费，请手动回收。")
	}
	fmt.Fprintln(panel.output, "  销毁实例  "+command+" down")
}

var panelTTLChoices = []string{"30m", "1h", defaultQuickstartTTL, "4h", "8h"}

func (panel *tuiPanel) confirmationRows() []panelLine {
	var lines []panelLine
	if panel.pending == "n" {
		options := panel.command.Options
		limit := "按创建时的可售价格计费"
		if options.MaxHourly > 0 {
			limit = "价格上限  " + formatHourly(options.MaxHourly)
		}
		choices := append([]string(nil), panelTTLChoices...)
		for index, value := range choices {
			if panel.ttl == value {
				choices[index] = "[" + value + "]"
			}
		}
		duration, _ := time.ParseDuration(panel.ttl)
		deadline := time.Now().Add(duration).Format("01-02 15:04")
		lines = []panelLine{
			{panelTitle, "创建抢占式实例"},
			{panelSelected, "←  " + strings.Join(choices, "  ") + "  →"},
			{"", "预计回收  " + deadline},
			{panelNotice, "按秒计费，公网流量另计。"},
			{"", limit},
		}
		if hourly := asFloat(panel.quote["hourly"]); hourly > 0 {
			lines = append(lines, panelLine{panelReady, fmt.Sprintf("按上次报价估算  %.4f 元", hourly*duration.Hours())})
		}
		lines = append(lines, panelLine{"", "地域  " + defaultText(options.Region, "自动选择")},
			panelLine{"", "代理  " + socksURL(options.ListenHost, options.ListenPort)})
	} else {
		instance := panel.instance()
		lines = []panelLine{
			{panelDanger, "销毁实例和代理"},
			{"", "实例  " + instance.str("id")},
			{"", "地域  " + instance.str("region")},
			{"", "公网  " + defaultText(instance.str("ip"), "待确认")},
			{panelNotice, "终止实例并清理本地代理。"},
		}
	}
	var rows []panelLine
	for _, line := range lines {
		for _, row := range wrapPanelRows([]string{line.text}, panel.width-3) {
			rows = append(rows, panelLine{line.style, "  " + row})
		}
	}
	return rows
}

func (panel *tuiPanel) canConfirm(lines []panelLine) bool {
	return panel.width >= 28 && panel.height > len(lines)
}

func (panel *tuiPanel) confirmation() []panelLine {
	lines := panel.confirmationRows()
	if !panel.canConfirm(lines) {
		return []panelLine{{panelNotice, "请放大窗口查看确认信息"}, {"", "Esc 取消"}}
	}
	if len(lines)+2 <= panel.height {
		lines = append(lines, panelLine{})
	}
	footer := boolLabel(panel.pending == "n", "再次按 n 创建，Esc 取消", "再次按 d 销毁，Esc 取消")
	return append(lines, panelLine{panelTitle, "  " + footer})
}

func (panel *tuiPanel) pageSize() int { return max(1, panel.height-2) }

func (panel *tuiPanel) pageContent() []string {
	if panel.showLogs {
		return wrapPanelRows(panel.logs, panel.width-2)
	}
	var info strings.Builder
	if panel.report != "" {
		out := textOutput{writer: &info, width: panel.width - 2, inPanel: true}
		if panel.report == "p" {
			out.plan(panel.result)
		} else {
			out.doctor(panel.result)
		}
		return wrapPanelRows(strings.Split(sanitizePanelText(info.String()), "\n"), panel.width-2)
	}
	status, _ := asMap(panel.snapshot["status"])
	cloud, _ := asMap(status["cloud"])
	cloudError := ""
	if len(panel.instance()) > 0 {
		cloudError = cloud.str("error")
	}
	for _, message := range []string{panel.message, status.str("proxy_error"), cloudError} {
		if message != "" {
			info.WriteString(message + "\n\n")
		}
	}
	info.WriteString("↑↓ 或 j/k 选择，Enter 执行。Esc 或 q 返回，Ctrl+C 退出。\n\n")
	info.WriteString("首次使用\n  i  配置凭据      p  查询价格\n  n  选择使用时长，按 ← → 调整，再按 n 创建。\n\n")
	info.WriteString("管理实例\n  c  检查出口      s  打开 shell\n  x  暂停代理      u  恢复代理\n  d  核对实例和地域，再按 d 销毁。Esc 取消。\n\n")
	info.WriteString("排查问题\n  v  诊断环境      l  查看日志\n  r  刷新状态\n\n")
	out := textOutput{writer: &info}
	out.pairs(textRows{{"配置文件", asString(panel.snapshot["config_path"])}, {"状态目录", asString(panel.snapshot["state_dir"])}, {"凭据来源", tuiCredentialLabel(panel.snapshot)}})
	if len(panel.instance()) > 0 {
		info.WriteString("\n")
		_ = out.status(status, true)
	}
	return wrapPanelRows(strings.Split(sanitizePanelText(info.String()), "\n"), panel.width-2)
}

func wrapPanelRows(rows []string, columns int) []string {
	var lines []string
	limit := max(2, columns)
	for _, row := range rows {
		row = strings.ReplaceAll(row, "\t", "  ")
		width, start := 0, 0
		for index := 0; index < len(row); {
			size, cells := nextPanelCluster(row[index:])
			if size <= 0 {
				break
			}
			if width+cells > limit {
				lines = append(lines, row[start:index])
				width, start = 0, index
			}
			width += cells
			index += size
		}
		lines = append(lines, row[start:])
	}
	return lines
}

func (panel *tuiPanel) page() []panelLine {
	content := panel.pageContent()
	panel.scroll = max(0, min(panel.scroll, len(content)-panel.pageSize()))
	end := min(panel.scroll+panel.pageSize(), len(content))
	title := boolLabel(panel.showLogs, "代理日志", "详情和帮助")
	if panel.report != "" {
		title = boolLabel(panel.report == "p", "可售机型和价格", "环境诊断")
	}
	lines := []panelLine{{panelTitle, fmt.Sprintf(" %s    %d-%d / %d", title, panel.scroll+1, end, len(content))}}
	for _, line := range content[panel.scroll:end] {
		style := ""
		if strings.HasPrefix(line, "失败") {
			style = panelDanger
		} else if strings.HasPrefix(line, "推荐") || line == "首次使用" || line == "管理实例" || line == "排查问题" {
			style = panelTitle
		}
		lines = append(lines, panelLine{style, " " + line})
	}
	footer := " q 返回  ↑↓ 滚动  ← → 翻页  Home / End 首尾"
	if panel.showLogs || panel.report != "" {
		footer = " q 返回  r 刷新  ↑↓ 滚动  ← → 翻页  Home / End 首尾"
	}
	if panel.report == "p" {
		footer = " n 选时长  q 返回  r 刷新  ↑↓ 滚动  ←→ 翻页"
	}
	if panel.width <= panelTextWidth(footer) {
		footer = boolLabel(panel.showLogs || panel.report != "", " q 返回  r 刷新  ↑↓ 滚动  ←→ 翻页", " q 返回  ↑↓ 滚动  ←→ 翻页")
		if panel.report == "p" {
			footer = " n 选时长  q 返回  r 刷新  ↑↓ 滚动"
		}
	}
	return append(lines, panelLine{panelMuted, footer})
}
