package app

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type textOutput struct {
	writer  io.Writer
	command string
	width   int
	color   bool
	inPanel bool
	err     error
}

type textRows [][2]string

func (rows *textRows) optional(label, value string) {
	if value != "" {
		*rows = append(*rows, [2]string{label, value})
	}
}

func (out *textOutput) print(text string) {
	if out.err == nil {
		_, out.err = io.WriteString(out.writer, text)
	}
}

func (out *textOutput) printf(format string, args ...any) {
	if out.err == nil {
		_, out.err = fmt.Fprintf(out.writer, format, args...)
	}
}

func (out *textOutput) line(prefix, value string) {
	if value != "" {
		out.printf("%s%s\n", prefix, value)
	}
}

func (out *textOutput) block(title, text string) {
	if text == "" {
		return
	}
	out.print(title + "\n")
	out.print(text)
	if !strings.HasSuffix(text, "\n") {
		out.print("\n")
	}
}

func displayWidth(value string) int {
	width := 0
	for index := 0; index < len(value); {
		if value[index] == 0x1b {
			index = skipTextEscape(value, index)
			continue
		}
		char, size := utf8.DecodeRuneInString(value[index:])
		if char == utf8.RuneError && size == 1 {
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
		index += size
		switch char {
		case 0x9b:
			index = skipTextCSI(value, index)
		case 0x9d:
			index = skipTextControlString(value, index, true)
		case 0x90, 0x98, 0x9e, 0x9f:
			index = skipTextControlString(value, index, false)
		}
		switch {
		case char >= ' ' && char <= '~':
			width++
		case unicode.IsControl(char), unicode.In(char, unicode.M, unicode.Cf):
			continue
		case isWideTextRune(char):
			width += 2
		default:
			width++
		}
	}
	return width
}

func isWideTextRune(char rune) bool {
	switch {
	case char >= 0x1100 && char <= 0x115f:
		return true
	case char >= 0x231a && char <= 0x231b, char >= 0x2329 && char <= 0x232a,
		char >= 0x23e9 && char <= 0x23ec, char == 0x23f0, char == 0x23f3,
		char >= 0x25fd && char <= 0x25fe, char >= 0x2614 && char <= 0x2615,
		char >= 0x2648 && char <= 0x2653, char == 0x267f, char == 0x2693,
		char == 0x26a1, char >= 0x26aa && char <= 0x26ab, char >= 0x26bd && char <= 0x26be,
		char >= 0x26c4 && char <= 0x26c5, char == 0x26ce, char == 0x26d4, char == 0x26ea,
		char >= 0x26f2 && char <= 0x26f3, char == 0x26f5, char == 0x26fa, char == 0x26fd,
		char == 0x2705, char >= 0x270a && char <= 0x270b, char == 0x2728,
		char == 0x274c, char == 0x274e, char >= 0x2753 && char <= 0x2755,
		char == 0x2757, char >= 0x2795 && char <= 0x2797, char == 0x27b0, char == 0x27bf,
		char >= 0x2b1b && char <= 0x2b1c, char == 0x2b50, char == 0x2b55:
		return true
	case char >= 0x2e80 && char <= 0xa4cf && char != 0x303f:
		return true
	case char >= 0xa960 && char <= 0xa97f:
		return true
	case char >= 0xac00 && char <= 0xd7a3:
		return true
	case char >= 0xf900 && char <= 0xfaff:
		return true
	case char >= 0xfe10 && char <= 0xfe19:
		return true
	case char >= 0xfe30 && char <= 0xfe6f:
		return true
	case char >= 0xff01 && char <= 0xff60:
		return true
	case char >= 0xffe0 && char <= 0xffe6:
		return true
	case char >= 0x16fe0 && char <= 0x16ff1:
		return true
	case char >= 0x17000 && char <= 0x18d08:
		return true
	case char >= 0x1b000 && char <= 0x1b2ff:
		return true
	case char == 0x1f004, char == 0x1f0cf, char == 0x1f18e,
		char >= 0x1f191 && char <= 0x1f19a, char >= 0x1f200 && char <= 0x1f251:
		return true
	case char >= 0x1f300 && char <= 0x1faff:
		return true
	case char >= 0x20000 && char <= 0x3fffd:
		return true
	}
	return false
}

func sanitizeTextCell(value string) string {
	if value == "" {
		return ""
	}
	var builder strings.Builder
	builder.Grow(len(value))
	pendingSpace := false
	lastSpace := false
	writeSpace := func() {
		if builder.Len() > 0 && !lastSpace {
			builder.WriteByte(' ')
			lastSpace = true
		}
	}
	writeRune := func(char rune) {
		if pendingSpace {
			pendingSpace = false
			if char == ' ' {
				writeSpace()
				return
			}
			writeSpace()
		}
		builder.WriteRune(char)
		lastSpace = char == ' '
	}
	for index := 0; index < len(value); {
		if value[index] == 0x1b {
			index = skipTextEscape(value, index)
			continue
		}
		char, size := utf8.DecodeRuneInString(value[index:])
		if char == utf8.RuneError && size == 1 {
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
		if char >= 0x80 && char <= 0x9f {
			next := index + size
			switch char {
			case 0x9b:
				index = skipTextCSI(value, next)
			case 0x9d:
				index = skipTextControlString(value, next, true)
			case 0x90, 0x98, 0x9e, 0x9f:
				index = skipTextControlString(value, next, false)
			case 0x85:
				pendingSpace = true
				index = next
			default:
				index = next
			}
			continue
		}
		if isTextWhitespaceControl(char) {
			pendingSpace = true
			index += size
			continue
		}
		if char < 0x20 || char == 0x7f {
			index += size
			continue
		}
		if isBidiTextControl(char) || char == '\u2028' || char == '\u2029' {
			if char == '\u2028' || char == '\u2029' {
				pendingSpace = true
			}
			index += size
			continue
		}
		writeRune(char)
		index += size
	}
	return builder.String()
}

func isTextWhitespaceControl(char rune) bool {
	switch char {
	case '\t', '\n', '\r', '\v', '\f':
		return true
	}
	return false
}

func isBidiTextControl(char rune) bool {
	switch {
	case char == 0x061c, char == 0x200e, char == 0x200f,
		char >= 0x202a && char <= 0x202e,
		char >= 0x2066 && char <= 0x206f:
		return true
	}
	return false
}

func skipTextEscape(value string, start int) int {
	if start+1 >= len(value) {
		return start + 1
	}
	switch value[start+1] {
	case '[':
		return skipTextCSI(value, start+2)
	case ']':
		return skipTextControlString(value, start+2, true)
	case 'P', 'X', '^', '_':
		return skipTextControlString(value, start+2, false)
	}
	index := start + 1
	for index < len(value) && value[index] >= 0x20 && value[index] <= 0x2f {
		index++
	}
	if index < len(value) && value[index] >= 0x30 && value[index] <= 0x7e {
		index++
	}
	if index == start+1 {
		return start + 1
	}
	return index
}

func skipTextCSI(value string, start int) int {
	index := start
	for index < len(value) && value[index] >= 0x30 && value[index] <= 0x3f {
		index++
	}
	for index < len(value) && value[index] >= 0x20 && value[index] <= 0x2f {
		index++
	}
	if index < len(value) && value[index] >= 0x40 && value[index] <= 0x7e {
		return index + 1
	}
	return index
}

func skipTextControlString(value string, start int, allowBEL bool) int {
	for index := start; index < len(value); {
		if allowBEL && value[index] == 0x07 {
			return index + 1
		}
		if value[index] == 0x1b && index+1 < len(value) && value[index+1] == '\\' {
			return index + 2
		}
		char, size := utf8.DecodeRuneInString(value[index:])
		if char == utf8.RuneError && size == 1 {
			if value[index] == 0x9c {
				return index + 1
			}
			index++
			continue
		}
		if char == 0x9c {
			return index + size
		}
		index += size
	}
	return len(value)
}

func (out *textOutput) pairs(rows textRows) {
	lines := make([][]string, 0, len(rows))
	for index := range rows {
		if rows[index][1] != "" {
			lines = append(lines, rows[index][:])
		}
	}
	out.renderColumns(lines, false)
}

func (out *textOutput) table(header string, items []any, cells func(textFields) []string) {
	lines := [][]string{strings.Split(header, "\t")}
	for _, value := range items {
		item, ok := asMap(value)
		if !ok {
			lines = append(lines, []string{textCellValue(value)})
			continue
		}
		lines = append(lines, cells(item))
	}
	out.renderColumns(lines, true)
}

func (out *textOutput) renderColumns(lines [][]string, table bool) {
	if len(lines) == 0 {
		return
	}
	columns := 1
	for _, line := range lines {
		columns = max(columns, len(line))
	}
	normalized := make([][]string, len(lines))
	for rowIndex, line := range lines {
		row := make([]string, columns)
		for columnIndex, cell := range line {
			row[columnIndex] = sanitizeTextCell(cell)
		}
		normalized[rowIndex] = row
	}
	if table {
		for columnIndex := len(lines[0]); columnIndex < columns; columnIndex++ {
			normalized[0][columnIndex] = fmt.Sprintf("列 %d", columnIndex+1)
		}
	}
	out.columns(normalized, table)
}

func textCellsEmpty(cells []string) bool {
	for _, cell := range cells {
		if strings.TrimSpace(sanitizeTextCell(cell)) != "" {
			return false
		}
	}
	return true
}

func textCellValue(value any) string {
	if value == nil {
		return "无"
	}
	text := formatValue(value)
	if text == "" {
		text = fmt.Sprint(value)
	}
	if text == "" {
		return "无"
	}
	return text
}

func (out *textOutput) renderTextValue(value any) {
	if value == nil {
		out.print("无数据。\n")
		return
	}
	if text, ok := value.(string); ok {
		if text == "" {
			out.print("无数据。\n")
			return
		}
		out.print(text)
		if !strings.HasSuffix(text, "\n") {
			out.print("\n")
		}
		return
	}
	if isNumeric(value) {
		out.print(formatNumber(value) + "\n")
		return
	}
	if valueBool, ok := value.(bool); ok {
		out.print(boolLabel(valueBool, "是", "否") + "\n")
		return
	}
	if items, ok := sliceValue(value); ok {
		if len(items) == 0 {
			out.print("空列表。\n")
			return
		}
		for index, item := range items {
			out.printf("%d. %s\n", index+1, sanitizeTextCell(textCellValue(item)))
		}
		return
	}
	if fields, ok := asMap(value); ok {
		if len(fields) == 0 {
			out.print("无数据。\n")
			return
		}
		rows := make(textRows, 0, len(fields))
		for _, key := range slices.Sorted(maps.Keys(fields)) {
			rows = append(rows, [2]string{key, textCellValue(fields[key])})
		}
		out.pairs(rows)
		return
	}
	out.print(sanitizeTextCell(textCellValue(value)) + "\n")
}

var textCommands = map[string]func(*textOutput, textFields){
	"quickstart": (*textOutput).quickstart, "plan": (*textOutput).plan, "up": (*textOutput).up,
	"down": (*textOutput).cleanup, "terminate": (*textOutput).cleanup,
	"stop": (*textOutput).proxy, "restart": (*textOutput).proxy,
	"check": (*textOutput).check, "doctor": (*textOutput).doctor, "logs": (*textOutput).logs,
	"env": (*textOutput).env, "init": (*textOutput).initResult, "reap": (*textOutput).reap,
	"exec": (*textOutput).exec, "shell": (*textOutput).shell,
}

func renderTextPayload(writer io.Writer, value payload) error {
	return renderTextPayloadWithMode(writer, value, "auto")
}

func renderTextPayloadWithMode(writer io.Writer, value payload, mode string) error {
	out := newTextOutput(writer, strings.ToLower(strings.TrimSpace(value.Command)), mode)
	if !value.OK {
		return out.failure(value.Error)
	}
	data, ok := asMap(value.Data)
	if render := textCommands[out.command]; render != nil {
		if !ok {
			out.renderTextValue(value.Data)
			return out.err
		}
		if len(data) > 0 && !textCommandHasKnownField(out.command, data) {
			out.renderTextValue(value.Data)
			return out.err
		}
		render(&out, data)
		return out.err
	}
	switch out.command {
	case "list", "regions", "commands":
		return out.collection(value.Data, data)
	case "config":
		return out.config(value.Data, data)
	case "completion", "guide", "mcp":
		if content := asString(data["content"]); content != "" {
			out.print(content)
			return out.err
		}
		if !ok {
			out.renderTextValue(value.Data)
			return out.err
		}
	case "status":
		if !ok {
			out.renderTextValue(value.Data)
			return out.err
		}
		if len(data) > 0 && !textFieldsHaveAny(data, "active", "instance", "proxy", "cloud", "credentials_error",
			"proxy_error", "socks_url", "state_dir", "watchdog", "watchdog_error", "pending", "pending_error",
			"expires_at", "expire_at", "expires", "deadline", "ttl_seconds", "ttl", "cloud_error") {
			out.renderTextValue(value.Data)
			return out.err
		}
		return out.status(data, true)
	case "tui":
		if !ok {
			out.renderTextValue(value.Data)
			return out.err
		}
		if len(data) > 0 && !textFieldsHaveAny(data, "ready", "hints", "status", "config_path", "state_dir", "credentials", "actions") {
			out.renderTextValue(value.Data)
			return out.err
		}
		return renderTUISnapshotText(writer, data)
	}
	if value.Data == nil {
		out.renderTextValue(nil)
		return out.err
	}
	return renderJSON(writer, value.Data)
}

var textCommandFields = map[string][]string{
	"quickstart": {"apply", "ttl", "next_command", "estimate", "up", "check", "steps"},
	"plan":       {"recommended", "candidates", "count", "query_errors"},
	"up":         {"dry_run", "candidate", "instance", "proxy", "active", "reused", "socks_url", "host_key_fingerprint", "host_key_fingerprint_error", "expires_at", "expire_at", "expires", "deadline", "ttl_seconds", "ttl", "watchdog", "watchdog_error"},
	"down":       {"stopped", "instance", "security_group", "terminated", "done", "errors", "error", "status", "cloud_state", "state_retained", "id", "instance_id", "region", "proxy_stop_error", "proxy_error"},
	"terminate":  {"stopped", "instance", "security_group", "terminated", "done", "errors", "error", "status", "cloud_state", "state_retained", "id", "instance_id", "region", "proxy_stop_error", "proxy_error"},
	"stop":       {"proxy", "stopped", "instance", "socks_url", "host_key_fingerprint_error", "expires_at", "expire_at", "expires", "deadline", "ttl_seconds", "ttl", "watchdog", "watchdog_error"},
	"restart":    {"proxy", "stopped", "instance", "socks_url", "host_key_fingerprint_error", "expires_at", "expire_at", "expires", "deadline", "ttl_seconds", "ttl", "watchdog", "watchdog_error"},
	"check":      {"status_code", "duration_ms", "proxy", "url", "exit_ip"},
	"doctor":     {"ready", "checks", "credentials_error"},
	"logs":       {"path", "text"},
	"env":        {"script", "variables"},
	"init":       {"credentials_path", "credentials", "config_path", "state_dir", "path", "verified"},
	"reap":       {"dry_run", "reaped", "cleaned", "removed", "cleaned_instances", "checked", "checked_instances", "superseded", "skipped", "skipped_instances", "reason", "expired_items", "expires_at"},
	"exec":       {"exit_code", "duration_seconds", "signal", "stdout", "stderr"},
	"shell":      {"exit_code"},
}

func textCommandHasKnownField(command string, data textFields) bool {
	return textFieldsHaveAny(data, textCommandFields[command]...)
}

func textFieldsHaveAny(data textFields, keys ...string) bool {
	for _, key := range keys {
		if _, ok := data[key]; ok {
			return true
		}
	}
	return false
}

func (out *textOutput) shell(data textFields) {
	out.line("退出码: ", data.integer("exit_code"))
}

func (out *textOutput) proxy(data textFields) {
	proxy, _ := asMap(data["proxy"])
	state := proxy.str("state")
	if out.command == "stop" {
		out.line("代理状态：", localizedProxyState(state, boolLabel(asBool(data["stopped"]), "已停止", "暂时无法确认")))
		out.next("运行 tct down 清理实例并停止计费。")
		return
	}
	instance, _ := asMap(data["instance"])
	out.connection(data, state)
	var rows textRows
	rows.optional("实例 ID", instance.str("id", "instance_id"))
	rows.optional("地域", instance.str("region"))
	rows.optional("PID", proxy.str("pid"))
	out.pairs(rows)
}

func (out *textOutput) check(data textFields) {
	code := asInt(data["status_code"])
	verified := code >= 200 && code < 300 && data.str("exit_ip") != ""
	out.verdict(verified, boolLabel(verified, "代理出口正常。", "出口 IP 待确认。"))
	out.line("出口 IP：", data.str("exit_ip"))
	if verified {
		out.next(`运行 eval "$(tct env)" 在当前终端启用代理。`)
	} else {
		out.next("核对检测地址，再运行 tct check。")
	}
	out.pairs(textRows{
		{"HTTP 状态", data.integer("status_code")}, {"耗时", data.integer("duration_ms") + " 毫秒"},
		{"代理地址", data.str("proxy")}, {"检测地址", data.str("url")},
	})
}

func (out *textOutput) logs(data textFields) {
	out.printf("日志路径: %s\n", data.str("path"))
	if text := data.str("text"); text != "" {
		out.block("日志内容：", text)
	} else {
		out.print("日志内容：空\n")
	}
}

func (out *textOutput) reap(data textFields) {
	if asBool(data["dry_run"]) {
		out.heading("清理预览")
	}
	out.pairs(textRows{
		{"清理数量", data.integer("reaped", "cleaned", "removed", "cleaned_instances")},
		{"检查数量", data.integer("checked", "checked_instances")},
		{"跳过数量", data.integer("skipped", "skipped_instances")},
		{"跳过原因", data.str("reason")},
	})
	expired := asSlice(data["expired_items"])
	if len(expired) == 0 {
		out.line("到期时间：", data.str("expires_at"))
		return
	}
	out.table("实例 ID\t地域\t状态\t到期时间", expired, func(item textFields) []string {
		if len(item) > 0 && !textFieldsHaveAny(item, "id", "instance_id", "region", "state", "status", "cloud_state", "expires_at") {
			return []string{formatValue(map[string]any(item))}
		}
		return []string{item.str("id", "instance_id"), item.str("region"), localizedState(item.str("state", "status", "cloud_state")), item.str("expires_at")}
	})
}

func (out *textOutput) exec(data textFields) {
	seconds := strconv.FormatFloat(asFloat(data["duration_seconds"]), 'f', -1, 64)
	rows := textRows{{"退出码", data.integer("exit_code")}, {"耗时秒数", seconds}}
	rows.optional("信号", data.str("signal"))
	if asBool(data["timed_out"]) {
		rows = append(rows, [2]string{"已超时", "是"})
	}
	out.pairs(rows)
	out.block("标准输出:", data.str("stdout"))
	out.block("标准错误:", data.str("stderr"))
}

func (out *textOutput) failure(failure *apiError) error {
	if failure == nil {
		out.verdict(false, "出错了：命令执行失败，响应缺少错误信息。")
		return out.err
	}
	out.verdict(false, "出错了："+defaultText(failure.Message, "命令执行失败。"))
	details, _ := asMap(failure.Details)
	if doctor, ok := asMap(details["doctor"]); ok && failure.Code == "QUICKSTART_NOT_READY" {
		out.doctor(doctor)
		out.line("错误码：", failure.Code)
		return out.err
	}
	hint := strings.NewReplacer("details.last_error", "最近错误", "details.stdout", "标准输出", "details.stderr", "标准错误", "查看 details 中", "查看详情中").Replace(failure.Hint)
	if next := details.str("next_command"); next != "" && !strings.Contains(hint, next) {
		hint = next
	}
	if hint != failure.Message {
		out.next(hint)
	}
	out.line("错误码：", failure.Code)
	switch {
	case (failure.Code == "REMOTE_COMMAND_FAILED" || failure.Code == "REMOTE_COMMAND_TIMEOUT" ||
		failure.Code == "SSH_EXEC_FAILED") && (details["command"] != nil || details["exit_code"] != nil):
		out.exec(details)
	case out.command == "down" && details["instance"] != nil, out.command == "terminate" && details["terminated"] != nil:
		out.cleanupResult(details, hint == "")
	case len(details) > 0:
		out.errorDetails(details, failure.Message)
	default:
		switch typed := failure.Details.(type) {
		case nil:
		case string:
			out.line("详情：", strings.TrimSpace(typed))
		default:
			out.line("详情：", sanitizeTextCell(textCellValue(typed)))
		}
	}
	return out.err
}

func (out *textOutput) errorDetails(data textFields, message string) {
	var rows textRows
	fields := textRows{
		{"instance_id", "实例 ID"}, {"region", "地域"}, {"image_id", "镜像 ID"}, {"security_group", "安全组 ID"},
		{"error", "原因"}, {"reason", "原因"}, {"last_error", "最近错误"}, {"cleanup_error", "清理错误"},
		{"proxy_error", "代理错误"}, {"state_error", "状态错误"}, {"status_error", "状态错误"},
		{"proxy", "代理地址"}, {"url", "检测地址"}, {"status_code", "HTTP 状态"}, {"pid", "PID"},
		{"path", "路径"}, {"log", "日志路径"}, {"mode", "文件权限"}, {"version", "当前版本"}, {"expected", "所需版本"},
		{"run_id", "运行 ID"}, {"state_instance_id", "本地实例 ID"}, {"state_region", "本地地域"},
		{"pending_instance_id", "待确认实例 ID"}, {"pending_region", "待确认地域"},
	}
	for _, field := range fields {
		value := data.str(field[0])
		if value == "" {
			if raw := data[field[0]]; raw != nil {
				value = formatValue(raw)
			}
		}
		if value != message {
			rows.optional(field[1], value)
		}
	}
	if state := data.str("state", "cloud_state"); state != "" {
		rows.optional("状态", localizedState(state))
	}
	if status, ok := asMap(data["status"]); ok {
		rows.optional("代理错误", status.str("last_error"))
	}
	for _, id := range asSlice(data["run_ids"]) {
		if id != nil {
			rows.optional("运行 ID", textCellValue(id))
		}
	}
	for _, value := range asSlice(data["query_errors"]) {
		item, _ := asMap(value)
		message := cmp.Or(item.str("message"), item.str("code"))
		if message == "" {
			text := textCellValue(value)
			if text == "无" {
				continue
			}
			message = text
		}
		rows.optional(cmp.Or(item.str("region"), "地域查询"), message)
	}
	if len(rows) > 0 {
		out.heading("详情：")
		out.pairs(rows)
	}
	out.block("标准错误:", data.str("stderr"))
}

func (out *textOutput) quickstart(data textFields) {
	apply := asBool(data["apply"])
	next := data.str("next_command")
	var rows textRows
	if apply {
		up, _ := asMap(data["up"])
		instance, _ := asMap(up["instance"])
		check, _ := asMap(data["check"])
		if message := check.str("error"); message != "" {
			out.line("出口检查失败：", message)
		} else {
			out.line("出口 IP：", check.str("exit_ip"))
		}
		rows.optional("SOCKS URL", up.str("socks_url"))
		rows.lifetime(up)
		rows.optional("实例 ID", instance.str("id"))
		rows.optional("公网 IP", instance.str("ip"))
	} else {
		out.print("创建预览，实例创建后开始计费。\n")
		next = cmp.Or(next, "tct quickstart --yes")
	}
	rows.optional("实例存活时间", data.str("ttl"))
	estimate, _ := asMap(data["estimate"])
	if limit := asFloat(estimate["hourly_price_limit"]); limit > 0 {
		rows.optional("小时价上限", formatHourly(limit))
	}
	out.next(next)
	out.pairs(append(rows, [2]string{"公网流量", "按实际用量另行计费"}))
	statuses := map[string]string{"ok": "完成", "failed": "失败"}
	steps := map[string]string{
		"credentials": "配置凭据", "doctor": "检查环境", "plan": "选择机型",
		"up": "启动实例和代理", "check": "验证出口 IP", "down": "清理资源并停止计费",
	}
	if items := asSlice(data["steps"]); len(items) > 0 {
		out.print("\n")
		out.table(boolLabel(apply, "结果\t步骤\t对应命令", "步骤\t对应命令"), items, func(step textFields) []string {
			if len(step) > 0 && !textFieldsHaveAny(step, "name", "command", "status") {
				return []string{formatValue(map[string]any(step))}
			}
			name := step.str("name")
			cells := []string{cmp.Or(steps[name], name), step.str("command")}
			if apply {
				return append([]string{cmp.Or(statuses[step.str("status")], "待执行")}, cells...)
			}
			return cells
		})
	}
}

func (out *textOutput) plan(data textFields) {
	items := asSlice(data["candidates"])
	count := max(asInt(data["count"]), len(items))
	recommended, _ := asMap(data["recommended"])
	if len(recommended) > 0 {
		out.heading("推荐: " + strings.TrimSpace(recommended.str("instance_type")+"  "+formatHourly(recommended["hourly"])))
		if len(items) > 0 && reflect.DeepEqual(data["recommended"], items[0]) {
			items = items[1:]
		}
		count = max(count, 1)
	}
	if failed := asSlice(data["query_errors"]); len(failed) > 0 {
		out.verdict(false, fmt.Sprintf("查询失败地域：%d，价格仅供参考。", len(failed)))
	}
	if count > 0 {
		out.next("运行 tct up --ttl 2h 创建实例。")
	} else {
		out.next("调整筛选条件后重新运行 tct plan。")
	}
	if len(recommended) > 0 {
		out.candidateDetails(recommended)
	}
	out.printf("\n候选总数：%d", count)
	if len(items) > 0 && len(recommended) > 0 {
		out.printf("，另列 %d 个备选", len(items))
	}
	out.print("\n")
	if len(items) > 0 {
		out.table("元/小时\t机型\t地域\t可用区\tCPU\t内存(GB)\t库存\t镜像", items, func(item textFields) []string {
			if len(item) > 0 && !textFieldsHaveAny(item, "hourly", "instance_type", "region", "zone", "cpu", "memory_gb", "stock", "image_name", "image_id") {
				return []string{formatValue(map[string]any(item))}
			}
			return []string{strings.TrimSuffix(formatHourly(item["hourly"]), " 元/小时"), item.str("instance_type"),
				item.str("region"), item.str("zone"), formatNumber(item["cpu"]), formatNumber(item["memory_gb"]), item.str("stock"), formatImage(item)}
		})
	}
}

func (out *textOutput) candidateDetails(item textFields) {
	memory := formatNumber(item["memory_gb"])
	if memory != "" {
		memory += " GB"
	}
	out.pairs(textRows{
		{"地域", item.str("region")}, {"可用区", item.str("zone")},
		{"CPU", formatNumber(item["cpu"])}, {"内存", memory}, {"库存", item.str("stock")}, {"镜像", formatImage(item)},
	})
}

func (out *textOutput) actions(running bool) {
	var rows textRows
	if running {
		rows = textRows{{`  eval "$(tct env)"`, "在当前终端启用代理"}, {"  tct check", "验证代理出口"}}
	} else {
		rows.optional("  tct restart", "启动代理")
	}
	if out.command == "up" {
		rows.optional("  tct shell", "打开远端 shell")
	}
	rows.optional("  tct down", "清理实例并停止计费")
	out.print("\n")
	out.heading("下一步：")
	out.pairs(rows)
	out.print("\n")
}

func (out *textOutput) connection(data textFields, state string) {
	running := strings.EqualFold(state, "running") || state == "" && data.str("socks_url") != ""
	out.verdict(running, "代理状态："+localizedProxyState(state, boolLabel(running, "运行中", "待确认")))
	var rows textRows
	if running {
		rows.optional("SOCKS URL", data.str("socks_url"))
	}
	rows.lifetime(data)
	if expiryText(data) == "" {
		rows.optional("计费提醒", "实例持续计费，使用后请清理。")
	}
	rows.optional("主机键指纹错误", data.str("host_key_fingerprint_error"))
	out.pairs(rows)
	out.actions(running)
}

func (out *textOutput) up(data textFields) {
	if asBool(data["dry_run"]) {
		out.heading("创建预览")
		candidate, _ := asMap(data["candidate"])
		out.pairs(textRows{{"小时价", formatHourly(candidate["hourly"])}, {"机型", candidate.str("instance_type")}})
		out.line("预计到期时间：", expiryText(data))
		out.candidateDetails(candidate)
		return
	}
	instance, _ := asMap(data["instance"])
	proxy, _ := asMap(data["proxy"])
	out.connection(data, proxy.str("state"))
	var rows textRows
	if reused, ok := data["reused"].(bool); ok {
		rows.optional("实例来源", boolLabel(reused, "复用已有实例", "新建实例"))
	}
	rows = append(rows, textRows{
		{"实例 ID", instance.str("id")}, {"地域", instance.str("region")}, {"可用区", instance.str("zone")},
		{"公网 IP", instance.str("ip")}, {"机型", instance.str("instance_type")}, {"小时价", formatHourly(instance["price_hour"])},
	}...)
	rows.optional("主机键指纹", data.str("host_key_fingerprint"))
	out.pairs(rows)
}

func renderStatus(writer io.Writer, data textFields, isMap bool) error {
	out := newTextOutput(writer, "status", "auto")
	return out.status(data, isMap)
}

func (out *textOutput) status(data textFields, isMap bool) error {
	if !isMap {
		if len(data) == 0 {
			out.renderTextValue(nil)
			return out.err
		}
		return renderJSON(out.writer, data)
	}
	instance, _ := asMap(data["instance"])
	proxy, _ := asMap(data["proxy"])
	cloud, _ := asMap(data["cloud"])
	credentialsError := data.str("credentials_error")
	proxyError := cmp.Or(data.str("proxy_error"), proxy.str("last_error"))
	problems := textRows{{"凭据错误", credentialsError}, {"代理错误", proxyError}}
	if credentialsError == "" {
		problems.optional("云端错误", cloud.str("error"))
	}
	if len(instance) == 0 {
		out.print("状态：还没有实例。\n")
		if credentialsError != "" {
			out.next("运行 tct init 配置凭据。")
		} else {
			out.next("运行 tct up --ttl 2h 创建。")
		}
		out.pairs(problems)
		return out.err
	}
	state := strings.ToLower(proxy.str("state"))
	remote := strings.ToUpper(cloud.str("state"))
	gone := asBool(cloud["reclaimed"]) || remote == "NOT_FOUND" || remote == "TERMINATED"
	active := asBool(data["active"]) && state == "running" && !gone
	stopped := remote == "RUNNING" && state == "stopped"
	summary := "连接待确认"
	switch {
	case asBool(cloud["reclaimed"]):
		summary = "腾讯云已经回收"
	case gone:
		summary = localizedState(remote)
	case active:
		summary = "正在使用，代理运行中"
	case stopped:
		summary = "实例运行中，代理已停止"
	}
	out.verdict(active, "状态："+summary)
	var rows textRows
	if state == "running" && !gone {
		rows.optional("SOCKS URL", data.str("socks_url"))
	}
	rows.lifetime(data)
	out.pairs(rows)
	switch {
	case gone:
		out.next("运行 tct list 核对剩余资源。")
	case credentialsError != "":
		out.next("运行 tct init 配置凭据。")
	case active || stopped:
		out.actions(active)
	case proxyError != "":
		out.next("运行 tct logs 查看代理日志。")
	default:
		out.next("运行 tct list 核对云端状态。")
	}
	if !active && !stopped && !gone {
		problems.optional("云端状态", localizedState(remote))
		problems.optional("代理状态", localizedProxyState(state, cmp.Or(state, "待确认")))
	}
	out.pairs(append(problems, textRows{
		{"实例 ID", instance.str("id", "instance_id")}, {"地域", instance.str("region")},
		{"公网 IP", instance.str("ip")}, {"机型", instance.str("instance_type")}, {"名称", instance.str("name")},
	}...))
	return out.err
}

func (out *textOutput) cleanup(data textFields) {
	out.cleanupResult(data, true)
}

func (out *textOutput) cleanupResult(data textFields, suggest bool) {
	instance, _ := asMap(data["instance"])
	group, hasGroup := asMap(data["security_group"])
	down := out.command == "down"
	var rows textRows
	if !down && len(instance) == 0 {
		instance = data
	}
	if down && len(instance) == 0 {
		out.print("没有实例记录。\n")
	} else {
		terminated := instance.first("terminated", "done")
		status := instance.str("status")
		if status == "" && asBool(terminated) {
			status = "TERMINATED"
		}
		rows = textRows{{"实例状态", localizedState(status)}, {"实例 ID", instance.str("id", "instance_id")}, {"地域", instance.str("region")}}
		if cloud := instance.str("cloud_state"); cloud != "" && !strings.EqualFold(cloud, status) {
			rows.optional("云端状态", localizedState(cloud))
		}
		if retained := instance["state_retained"]; retained != nil {
			rows.optional("本地状态保留", yesNoValue(retained))
		}
		if terminated != nil && !strings.EqualFold(status, "TERMINATED") {
			rows.optional("实例已终止", yesNoValue(terminated))
		}
	}
	if down {
		rows.optional("本次停止代理", yesNoValue(data["stopped"]))
	}
	if hasGroup && (group.str("id") != "" || asBool(group["deleted"])) {
		rows.optional("安全组 ID", group.str("id"))
		rows.optional("安全组已删除", yesNoValue(group["deleted"]))
	}
	seen := map[string]bool{}
	var problems []string
	for _, source := range []textFields{instance, group} {
		for _, item := range append(slices.Clone(asSlice(source["errors"])), source["error"]) {
			if message := asString(item); message != "" && !seen[message] {
				seen[message] = true
				problems = append(problems, message)
			}
		}
	}
	if len(problems) > 0 {
		out.line("清理时遇到的问题：\n- ", strings.Join(problems, "\n- "))
		if suggest {
			out.next("运行 tct list 核对剩余资源。")
		}
	}
	out.line("停止代理时出错：", data.str("proxy_stop_error", "proxy_error"))
	out.pairs(rows)
}

func (out *textOutput) doctor(data textFields) {
	labels := map[string]string{
		"go": "Go 运行环境", "platform": "操作系统", "state_dir": "状态目录", "credentials": "腾讯云凭据",
		"cloud_client": "腾讯云客户端", "credentials_online": "腾讯云在线验证", "proxy_status": "本地代理进程", "default_port": "SOCKS5 端口",
	}
	var failed, warnings, passed [][]string
	next := "修正失败项后重新运行 tct doctor。"
	credentialsError := data.str("credentials_error")
	checks := asSlice(data["checks"])
	needsCredentials := slices.ContainsFunc(checks, func(item any) bool {
		check, _ := asMap(item)
		return check.str("name") == "credentials" && !asBool(check["ok"])
	})
	if needsCredentials {
		next = "运行 tct init 配置腾讯云凭据，再运行 tct doctor。"
	}
	for _, item := range checks {
		check, valid := asMap(item)
		if !valid {
			failed = append(failed, []string{"失败", "检查项", textCellValue(item)})
			continue
		}
		if len(check) > 0 && !textFieldsHaveAny(check, "name", "ok", "value", "error", "warning") {
			failed = append(failed, []string{"失败", "检查项", formatValue(map[string]any(check))})
			continue
		}
		name, ok := check.str("name"), asBool(check["ok"])
		if needsCredentials && (name == "cloud_client" || name == "credentials_online") {
			continue
		}
		label := cmp.Or(labels[name], name)
		value := doctorCheckValue(name, check["value"])
		message := cmp.Or(check.str("error"), check.str("warning"))
		if needsCredentials && name == "credentials" {
			message = cmp.Or(message, credentialsError)
			credentialsError = ""
		}
		if message != "" {
			if message == credentialsError {
				credentialsError = ""
			}
			if name == "credentials_online" || name == "credentials" || name == "cloud_client" || check["value"] == nil || value == "" {
				value = message
			} else {
				value = strings.TrimSuffix(message, "。") + "，" + value
			}
		}
		switch {
		case !ok:
			failed = append(failed, []string{"失败", label, value})
		case message != "":
			warnings = append(warnings, []string{"提醒", label, value})
		default:
			passed = append(passed, []string{"正常", label, value})
		}
	}
	switch {
	case len(failed) > 0:
		out.verdict(false, fmt.Sprintf("检查结果：还有 %d 项需要处理。", len(failed)))
	case !asBool(data["ready"]):
		out.verdict(false, "检查结果：环境待确认。")
		next = "重新运行 tct doctor 检查环境。"
	case len(warnings) > 0:
		out.verdict(false, fmt.Sprintf("检查结果：可以使用，有 %d 项提醒。", len(warnings)))
		next = "核对提醒后重新运行 tct doctor。"
	default:
		out.verdict(true, "检查结果：可以使用。")
		next = "运行 tct plan 查看低价机型。"
	}
	out.next(next)
	out.line("凭据问题：", credentialsError)
	if len(failed)+len(warnings)+len(passed) > 0 {
		out.print("\n")
		lines := slices.Concat([][]string{{"结果", "检查项", "说明"}}, failed, warnings, passed)
		out.columns(lines, true)
	}
}

func doctorCheckValue(name string, value any) string {
	item, ok := asMap(value)
	if !ok {
		return formatValue(value)
	}
	switch name {
	case "credentials":
		if !asBool(item["configured"]) {
			return "未配置"
		}
		if path := item.str("path"); path != "" {
			return "已配置，文件：" + path
		}
		if source := item.str("source"); source != "" {
			return "已配置，来源：" + source
		}
		return "已配置"
	case "cloud_client":
		return boolLabel(asBool(item["initialized"]), "已连接", "未连接")
	case "credentials_online":
		if regions := asInt(item["regions"]); regions > 0 {
			return fmt.Sprintf("通过，可访问 %d 个地域", regions)
		}
		return "通过"
	case "proxy_status":
		state := item.str("state")
		return localizedProxyState(state, cmp.Or(state, "无法确认"))
	case "default_port":
		return item.str("host") + ":" + item.integer("port") + boolLabel(asBool(item["busy"]), " 已被占用", " 可用")
	}
	return formatValue(value)
}

func (out *textOutput) collection(value any, data textFields) error {
	command := out.command
	items := asSlice(value)
	if len(items) == 0 {
		if command == "list" {
			items = collectionItems(data.first("instances", "items", "candidates"))
		} else {
			items = collectionItems(data.first(command, "items"))
		}
	}
	if len(items) == 0 {
		if command == "list" {
			_, isMap := asMap(value)
			_, isSlice := sliceValue(value)
			if value != nil && !isMap && !isSlice {
				out.renderTextValue(value)
				return out.err
			}
			if isMap && len(data) > 0 && !textFieldsHaveAny(data, "instances", "items", "candidates",
				"count", "cloud_error", "credentials_error") {
				out.renderTextValue(value)
				return out.err
			}
		} else {
			out.renderTextValue(value)
			return out.err
		}
	}
	switch command {
	case "regions":
		for index, item := range items {
			region := asString(item)
			if region == "" {
				entry, _ := asMap(item)
				region = entry.str("region", "id", "name")
			}
			if region == "" {
				region = textCellValue(item)
			}
			out.printf("%d. %s\n", index+1, sanitizeTextCell(region))
		}
	case "commands":
		out.table("名称\t破坏性\t需要云凭据\t说明", items, func(item textFields) []string {
			if len(item) > 0 && !textFieldsHaveAny(item, "name", "command", "destructive", "requires_cloud", "requires_credentials", "summary", "description") {
				return []string{formatValue(map[string]any(item))}
			}
			return []string{item.str("name", "command"), yesNoValue(item["destructive"]),
				yesNoValue(item.first("requires_cloud", "requires_credentials")), item.str("summary", "description")}
		})
	case "list":
		out.list(data, items)
	}
	return out.err
}

func collectionItems(raw any) []any {
	if raw == nil {
		return nil
	}
	if items, ok := sliceValue(raw); ok {
		return items
	}
	if fields, ok := asMap(raw); ok {
		if len(fields) > 0 {
			return []any{fields}
		}
		return nil
	}
	return []any{raw}
}

func (out *textOutput) list(data textFields, items []any) {
	var orphans, managed [][]string
	for _, value := range items {
		item, ok := asMap(value)
		if !ok {
			managed = append(managed, []string{textCellValue(value)})
			continue
		}
		if len(item) > 0 && !textFieldsHaveAny(item, "id", "instance_id", "name", "region", "state", "cloud_state",
			"ip", "source", "security_group", "orphan") {
			managed = append(managed, []string{formatValue(map[string]any(item))})
			continue
		}
		row := []string{item.str("id", "instance_id"), localizedState(item.str("state", "cloud_state")), item.str("region"),
			item.str("ip"), yesNoValue(item["orphan"]), sourceLabel(item.str("source", "security_group")), item.str("name")}
		if len(item) > 0 && textCellsEmpty(row) {
			row = []string{formatValue(map[string]any(item))}
		}
		if asBool(item["orphan"]) {
			orphans = append(orphans, row)
		} else {
			managed = append(managed, row)
		}
	}
	count := len(orphans) + len(managed)
	switch {
	case count == 0:
		out.print("没有实例记录。\n")
	case len(orphans) > 0:
		out.verdict(false, fmt.Sprintf("共 %d 台实例，其中 %d 台残留。", count, len(orphans)))
	default:
		out.printf("共 %d 台实例。\n", count)
	}
	credentials, cloud := data.str("credentials_error"), data.str("cloud_error")
	switch {
	case credentials != "":
		out.next("运行 tct init 配置凭据，再运行 tct list。")
	case cloud != "":
		out.next("运行 tct doctor 检查云端连接。")
	case len(orphans) > 0:
		out.next("核对残留实例的 ID 和地域。")
	case count == 0:
		out.next("运行 tct up --ttl 2h 创建实例。")
	}
	out.line("凭据问题：", credentials)
	if cloud != credentials {
		out.line("云端查询：", cloud)
	}
	if count > 0 {
		header := [][]string{{"实例 ID", "状态", "地域", "公网 IP", "是否残留", "记录来源", "名称"}}
		out.renderColumns(slices.Concat(header, orphans, managed), true)
	}
}

func (out *textOutput) env(data textFields) {
	if script := data.str("script"); script != "" {
		out.print(script)
	} else if variables, ok := asMap(data["variables"]); ok {
		for _, key := range slices.Sorted(maps.Keys(variables)) {
			out.printf("%s=%s\n", key, formatValue(variables[key]))
		}
	} else if list := asSlice(data["variables"]); len(list) > 0 {
		var rows textRows
		for _, value := range list {
			if entry, ok := asMap(value); ok {
				if key := entry.str("key", "name"); key != "" {
					rows = append(rows, [2]string{key, textCellValue(entry["value"])})
					continue
				}
				if len(entry) > 0 {
					rows = append(rows, [2]string{"变量", formatValue(map[string]any(entry))})
					continue
				}
			}
			rows = append(rows, [2]string{"变量", textCellValue(value)})
		}
		sort.Slice(rows, func(left, right int) bool { return rows[left][0] < rows[right][0] })
		out.pairs(rows)
	} else {
		out.err = renderJSON(out.writer, data)
	}
}

func (out *textOutput) config(original any, data textFields) error {
	action := strings.ToLower(data.str("action"))
	switch action {
	case "":
		if original == nil {
			out.renderTextValue(nil)
			return out.err
		}
		if _, isMap := asMap(original); !isMap {
			if _, isSlice := sliceValue(original); !isSlice {
				out.renderTextValue(original)
				return out.err
			}
		}
		return renderJSON(out.writer, original)
	case "path":
		path := data.str("path", "value")
		if path == "" {
			return renderJSON(out.writer, data)
		}
		out.line("配置文件: ", path)
		return out.err
	case "init", "show":
		target := data.first("config", "value", "data")
		if target == nil {
			return renderJSON(out.writer, data)
		}
		config, ok := asMap(target)
		if !ok {
			return renderJSON(out.writer, target)
		}
		if action == "init" {
			out.line("已写入默认配置：", data.str("path"))
		} else {
			out.line("配置文件: ", data.str("path"))
		}
		var rows textRows
		for _, key := range slices.Sorted(maps.Keys(config)) {
			rows = append(rows, [2]string{key, defaultText(formatValue(config[key]), "未设置")})
		}
		out.pairs(rows)
		return out.err
	}
	var rows textRows
	for _, key := range slices.Sorted(maps.Keys(data)) {
		if key == "action" || key == "ok" || key == "path" {
			continue
		}
		rows = append(rows, [2]string{key, defaultText(formatValue(data[key]), "无")})
	}
	if len(rows) == 0 {
		return renderJSON(out.writer, data)
	}
	out.pairs(rows)
	return out.err
}

func (out *textOutput) initResult(data textFields) {
	var rows textRows
	path := data.str("credentials_path")
	if credentials, ok := asMap(data["credentials"]); ok {
		path = cmp.Or(path, credentials.str("path"))
		rows.optional("SecretId", credentials.str("secret_id", "SecretId"))
	}
	rows.optional("凭据路径", path)
	rows.optional("配置路径", data.str("config_path"))
	rows.optional("状态目录", data.str("state_dir"))
	rows.optional("保存路径", data.str("path"))
	if asBool(data["verified"]) {
		out.print("腾讯云凭据验证通过。\n下一步：运行 tct plan 查看低价机型。\n")
	} else {
		out.print("腾讯云凭据已经保存，这次跳过了在线验证。\n下一步：运行 tct doctor 检查环境。\n")
	}
	out.pairs(rows)
}

type textFields map[string]any

func (data textFields) first(keys ...string) any {
	for _, key := range keys {
		if value := data[key]; value != nil {
			return value
		}
	}
	return nil
}

func (data textFields) str(keys ...string) string { return asString(data.first(keys...)) }

func (data textFields) integer(keys ...string) string {
	return strconv.Itoa(asInt(data.first(keys...)))
}

func decodeTextValue[Target any](value any) (Target, bool) {
	var zero Target
	if value == nil {
		return zero, false
	}
	if direct, ok := value.(Target); ok {
		return direct, true
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return zero, false
	}
	var result Target
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	if decoder.Decode(&result) != nil {
		return zero, false
	}
	return result, true
}

func asMap(value any) (textFields, bool) {
	if fields, ok := value.(textFields); ok {
		return fields, true
	}
	if direct, ok := value.(map[string]string); ok {
		result := make(textFields, len(direct))
		for key, item := range direct {
			result[key] = item
		}
		return result, true
	}
	return decodeTextValue[map[string]any](value)
}

func asSlice(value any) []any {
	items, _ := sliceValue(value)
	return items
}

func sliceValue(value any) ([]any, bool) {
	if value == nil {
		return nil, false
	}
	if direct, ok := value.([]string); ok {
		result := make([]any, len(direct))
		for index, item := range direct {
			result[index] = item
		}
		return result, true
	}
	if direct, ok := value.([]any); ok {
		return direct, true
	}
	return decodeTextValue[[]any](value)
}

func asString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case []byte:
		return string(typed)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(typed), 'f', -1, 32)
	case bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, uintptr, json.Number:
		return fmt.Sprint(typed)
	}
	return ""
}

func asFloat(value any) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case float32:
		return float64(typed)
	case int:
		return float64(typed)
	case int32:
		return float64(typed)
	case int64:
		return float64(typed)
	case int8, int16, uint, uint8, uint16, uint32, uint64, uintptr:
		return asFloat(fmt.Sprintf("%d", typed))
	case string:
		return asFloat(json.Number(strings.TrimSpace(typed)))
	case json.Number:
		if number, err := typed.Float64(); err == nil {
			return number
		}
	}
	return 0
}

func asInt(value any) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case int8, int16, int32, uint, uint8, uint16, uint32, uint64, uintptr, float32, float64:
		return int(asFloat(typed))
	case string:
		if number, err := strconv.Atoi(strings.TrimSpace(typed)); err == nil {
			return number
		}
	case json.Number:
		if number, err := typed.Int64(); err == nil {
			return int(number)
		}
		if number, err := typed.Float64(); err == nil {
			return int(number)
		}
	}
	return 0
}

func asBool(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		parsed, _ := strconv.ParseBool(strings.TrimSpace(typed))
		return parsed
	case json.Number, float32, float64, int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64, uintptr:
		return asFloat(typed) != 0
	}
	return false
}

func boolLabel(value bool, yes, no string) string {
	if value {
		return yes
	}
	return no
}

func yesNoValue(value any) string { return boolLabel(asBool(value), "是", "否") }

func isNumeric(value any) bool {
	switch value.(type) {
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, uintptr,
		float32, float64, json.Number:
		return true
	}
	return false
}

func formatNumber(value any) string {
	if !isNumeric(value) {
		text, _ := value.(string)
		return text
	}
	switch typed := value.(type) {
	case int:
		return strconv.Itoa(typed)
	case int8:
		return strconv.FormatInt(int64(typed), 10)
	case int16:
		return strconv.FormatInt(int64(typed), 10)
	case int32:
		return strconv.FormatInt(int64(typed), 10)
	case int64:
		return strconv.FormatInt(typed, 10)
	case uint:
		return strconv.FormatUint(uint64(typed), 10)
	case uint8:
		return strconv.FormatUint(uint64(typed), 10)
	case uint16:
		return strconv.FormatUint(uint64(typed), 10)
	case uint32:
		return strconv.FormatUint(uint64(typed), 10)
	case uint64:
		return strconv.FormatUint(typed, 10)
	case uintptr:
		return strconv.FormatUint(uint64(typed), 10)
	case json.Number:
		if integer, err := typed.Int64(); err == nil {
			return strconv.FormatInt(integer, 10)
		}
		if unsigned, err := strconv.ParseUint(typed.String(), 10, 64); err == nil {
			return strconv.FormatUint(unsigned, 10)
		}
		if number, err := typed.Float64(); err == nil {
			return formatNumber(number)
		}
		return typed.String()
	}
	number := asFloat(value)
	if number == float64(int64(number)) {
		return strconv.FormatInt(int64(number), 10)
	}
	return asString(number)
}

func formatHourly(value any) string {
	if !isNumeric(value) {
		parsed, err := strconv.ParseFloat(strings.TrimSpace(asString(value)), 64)
		if err != nil {
			return ""
		}
		value = parsed
	}
	return strconv.FormatFloat(asFloat(value), 'f', 4, 64) + " 元/小时"
}

func formatImage(item textFields) string {
	name, id := item.str("image_name"), item.str("image_id")
	if name != "" && id != "" && name != id {
		return name + " (" + id + ")"
	}
	return cmp.Or(name, id)
}

func formatValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return "无"
	case string:
		return typed
	case bool:
		return yesNoValue(typed)
	case map[string]any:
		parts := slices.Sorted(maps.Keys(typed))
		for index, key := range parts {
			parts[index] = key + "=" + formatValue(typed[key])
		}
		return cmp.Or(strings.Join(parts, ", "), "无")
	case []any:
		if len(typed) == 0 {
			return "无"
		}
		parts := make([]string, 0, len(typed))
		for _, item := range typed {
			parts = append(parts, formatValue(item))
		}
		return cmp.Or(strings.Join(parts, "、"), "无")
	}
	if isNumeric(value) {
		return formatNumber(value)
	}
	if fields, ok := asMap(value); ok {
		return formatValue(map[string]any(fields))
	}
	if list, ok := sliceValue(value); ok {
		return formatValue(list)
	}
	if text := asString(value); text != "" {
		return text
	}
	if value == nil {
		return "无"
	}
	if text := fmt.Sprint(value); text != "" {
		return text
	}
	return "无"
}

func defaultText(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func localizedState(value string) string {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "", "UNKNOWN", "UNCONFIRMED":
		return "暂时无法确认"
	case "RUNNING":
		return "运行中"
	case "PENDING", "STARTING":
		return "正在启动"
	case "STOPPING":
		return "正在停止"
	case "STOPPED":
		return "已停止"
	case "TERMINATING":
		return "正在终止"
	case "TERMINATED":
		return "已终止"
	case "NOT_FOUND":
		return "腾讯云上已不存在"
	}
	return value
}

func localizedProxyState(state, fallback string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "running", "stopped", "starting", "unknown":
		return localizedState(state)
	}
	return fallback
}

func sourceLabel(value string) string {
	labels := map[string]string{"state": "本地记录", "cloud": "云端发现", "tct": "tct 创建", "": "未知"}
	return cmp.Or(labels[strings.ToLower(strings.TrimSpace(value))], value)
}

func expiryText(data textFields) string {
	for _, key := range []string{"expires_at", "expire_at", "expires", "deadline"} {
		if value := data.str(key); value != "" {
			return value
		}
	}
	instance, _ := asMap(data["instance"])
	if expires := instance.str("expires_at"); expires != "" {
		return expires
	}
	if ttl := asInt(data.first("ttl_seconds", "ttl")); ttl > 0 {
		return fmt.Sprintf("剩余 %d 秒", ttl)
	}
	return ""
}

func (rows *textRows) lifetime(data textFields) {
	expiry := expiryText(data)
	rows.optional("到期时间", expiry)
	watchdog, _ := asMap(data["watchdog"])
	if message := cmp.Or(data.str("watchdog_error"), watchdog.str("error")); message != "" {
		rows.optional("Watchdog 错误", message)
	} else {
		rows.optional("Watchdog", watchdogText(data["watchdog"], expiry))
	}
}

func formatWatchdog(value any) string {
	return watchdogText(value, "")
}

func watchdogText(value any, shownExpiry string) string {
	if value == nil {
		return ""
	}
	watchdog, ok := asMap(value)
	if !ok {
		return formatValue(value)
	}
	state := watchdog.str("state", "status")
	if asBool(watchdog["enabled"]) {
		state = "已启用"
		if expires := watchdog.str("expires_at"); expires != "" && expires != shownExpiry {
			state += "，到期 " + expires
		}
	} else if state == "" {
		return "未启用"
	}
	if pid := asInt(watchdog["pid"]); pid > 0 {
		state += fmt.Sprintf("，PID %d", pid)
	}
	return state
}
