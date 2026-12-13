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
	"text/tabwriter"
)

type textOutput struct {
	writer  io.Writer
	command string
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

func (out *textOutput) pairs(rows textRows) {
	out.tabulate(func(table *textOutput) {
		for _, row := range rows {
			table.printf("%s\t%s\n", row[0], row[1])
		}
	})
}

func (out *textOutput) table(header string, items []any, cells func(textFields) []string) {
	out.tabulate(func(table *textOutput) {
		table.print(header + "\n")
		for _, value := range items {
			if item, ok := asMap(value); ok {
				table.print(strings.Join(cells(item), "\t") + "\n")
			}
		}
	})
}

func (out *textOutput) tabulate(write func(*textOutput)) {
	if out.err != nil {
		return
	}
	table := tabwriter.NewWriter(out.writer, 0, 4, 2, ' ', 0)
	rows := textOutput{writer: table}
	write(&rows)
	out.err = rows.err
	if out.err == nil {
		out.err = table.Flush()
	}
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
	out := textOutput{writer: writer, command: strings.ToLower(strings.TrimSpace(value.Command))}
	if !value.OK {
		return out.failure(value.Error)
	}
	data, ok := asMap(value.Data)
	if render := textCommands[out.command]; render != nil {
		if !ok {
			return renderJSON(writer, data)
		}
		render(&out, data)
		return out.err
	}
	switch out.command {
	case "list", "regions", "commands":
		return out.collection(value.Data, data, ok)
	case "config":
		return out.config(value.Data, data)
	case "completion", "guide", "mcp":
		if content := asString(data["content"]); content != "" {
			out.print(content)
			return out.err
		}
	case "status":
		return renderStatus(writer, data, ok)
	case "tui":
		if !ok {
			return renderJSON(writer, data)
		}
		return renderTUISnapshotText(writer, data)
	}
	return renderJSON(writer, value.Data)
}

func (out *textOutput) shell(data textFields) {
	out.line("退出码: ", data.integer("exit_code"))
}

func (out *textOutput) proxy(data textFields) {
	var rows textRows
	if out.command == "stop" {
		rows.optional("代理已停止", yesNoValue(data["stopped"]))
	} else {
		if instance, ok := asMap(data["instance"]); ok {
			rows = textRows{{"实例 ID", instance.str("id", "instance_id")}, {"地域", instance.str("region")}}
		}
		rows = append(rows, [2]string{"SOCKS URL", data.str("socks_url")})
	}
	if proxy, ok := asMap(data["proxy"]); ok {
		state := proxy.str("state")
		rows.optional("代理状态", localizedProxyState(state, defaultText(state, "暂时无法确认")))
		if out.command == "restart" {
			rows.optional("PID", proxy.integer("pid"))
		}
	}
	out.pairs(rows)
}

func (out *textOutput) check(data textFields) {
	out.pairs(textRows{
		{"代理地址", data.str("proxy")}, {"检测地址", data.str("url")}, {"HTTP 状态", data.integer("status_code")},
		{"出口 IP", defaultText(data.str("exit_ip"), "未识别")}, {"耗时", data.integer("duration_ms") + " 毫秒"},
	})
	out.print("代理出口正常。\n下一步：运行 eval \"$(tct env)\" 在当前终端启用代理。\n")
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
	out.pairs(textRows{
		{"检查数量", data.integer("checked", "checked_instances")},
		{"清理数量", data.integer("reaped", "cleaned", "removed", "cleaned_instances")},
		{"跳过数量", data.integer("skipped", "skipped_instances")},
	})
	expired := asSlice(data["expired_items"])
	if len(expired) == 0 {
		out.print("没有到期实例需要清理。\n")
		return
	}
	out.table("实例 ID\t地域\t状态\t到期时间", expired, func(item textFields) []string {
		return []string{item.str("id", "instance_id"), item.str("region"), localizedState(item.str("state", "status")), item.str("expires_at")}
	})
}

func (out *textOutput) exec(data textFields) {
	seconds := strconv.FormatFloat(asFloat(data["duration_seconds"]), 'f', -1, 64)
	rows := textRows{{"退出码", data.integer("exit_code")}, {"耗时秒数", seconds}}
	rows.optional("信号", data.str("signal"))
	out.pairs(rows)
	out.block("标准输出:", data.str("stdout"))
	out.block("标准错误:", data.str("stderr"))
}

func (out *textOutput) failure(failure *apiError) error {
	if failure == nil {
		out.print("出错了：命令执行失败，响应缺少错误信息。\n")
		return out.err
	}
	out.printf("出错了：%s\n", failure.Message)
	out.line("你可以试试：", failure.Hint)
	if detailsPresent(failure.Details) {
		out.print("详情：\n")
		if out.err == nil {
			out.err = renderJSON(out.writer, failure.Details)
		}
	}
	out.printf("错误码：%s\n", failure.Code)
	return out.err
}

func detailsPresent(details any) bool {
	if text, ok := details.(string); ok {
		return strings.TrimSpace(text) != ""
	}
	value := reflect.ValueOf(details)
	switch value.Kind() {
	case reflect.Map, reflect.Slice, reflect.Array:
		return value.Len() > 0
	}
	return details != nil
}

func (out *textOutput) quickstart(data textFields) {
	rows := textRows{{"执行创建", yesNoValue(data["apply"])}, {"实例存活时间", data.str("ttl")}}
	estimate, _ := asMap(data["estimate"])
	if limit := asFloat(estimate["hourly_price_limit"]); limit > 0 {
		rows.optional("小时价上限", formatHourly(limit))
	}
	out.pairs(append(rows, [2]string{"公网流量", "按实际用量另行计费"}))
	out.print("步骤：\n")
	statuses := map[string]string{"ok": "[完成]", "failed": "[失败]"}
	steps := map[string]string{
		"credentials": "配置凭据", "doctor": "检查环境", "plan": "选择机型",
		"up": "创建实例和 SOCKS5", "check": "验证出口 IP", "down": "清理资源",
	}
	for index, value := range asSlice(data["steps"]) {
		if step, ok := asMap(value); ok {
			name := step.str("name")
			status := cmp.Or(statuses[step.str("status")], "[待执行]")
			out.printf("  %d. %s %s，运行 %s\n", index+1, status, cmp.Or(steps[name], name), step.str("command"))
		}
	}
	if up, ok := asMap(data["up"]); ok {
		instance, _ := asMap(up["instance"])
		out.pairs(textRows{
			{"实例 ID", instance.str("id")}, {"公网 IP", instance.str("ip")},
			{"SOCKS URL", up.str("socks_url")}, {"到期时间", expiryText(up)},
		})
	}
	check, _ := asMap(data["check"])
	if message := check.str("error"); message != "" {
		out.line("出口检查失败：", message)
	} else {
		out.line("出口 IP：", check.str("exit_ip"))
	}
	out.line("\n下一步：", data.str("next_command"))
	if asBool(data["apply"]) {
		out.print("任务结束后运行 tct down 停止计费。\n")
	} else {
		out.print("本次未创建资源。确认后运行 tct quickstart --yes。\n")
	}
}

func (out *textOutput) plan(data textFields) {
	if item, ok := asMap(data["recommended"]); ok {
		out.print("推荐:\n")
		memory := formatNumber(item["memory_gb"])
		if memory != "" {
			memory += " GB"
		}
		out.pairs(textRows{
			{"地域", item.str("region")}, {"可用区", item.str("zone")}, {"机型", item.str("instance_type")},
			{"CPU", formatNumber(item["cpu"])}, {"内存", memory}, {"小时价", formatHourly(item["hourly"])},
			{"库存", item.str("stock")}, {"镜像", formatImage(item)},
		})
	}
	if items := asSlice(data["candidates"]); len(items) > 0 {
		out.print("候选:\n")
		out.table("地域\t可用区\t机型\tCPU\t内存(GB)\t小时价\t库存\t镜像", items, func(item textFields) []string {
			return []string{item.str("region"), item.str("zone"), item.str("instance_type"), formatNumber(item["cpu"]),
				formatNumber(item["memory_gb"]), formatHourly(item["hourly"]), item.str("stock"), formatImage(item)}
		})
	}
	out.printf("候选总数：%d\n查询失败地域：%d\n", asInt(data["count"]), len(asSlice(data["query_errors"])))
	out.print("下一步：运行 tct up --ttl 2h 创建实例。\n")
}

const proxySteps = "下一步：\n  eval \"$(tct env)\"    在当前终端启用代理\n  tct check            验证代理出口\n"

func (out *textOutput) up(data textFields) {
	instance, _ := asMap(data["instance"])
	source := "未知"
	if reused, ok := data["reused"].(bool); ok {
		source = boolLabel(reused, "复用已有实例", "新建实例")
	}
	rows := textRows{
		{"实例 ID", instance.str("id")}, {"地域", instance.str("region")}, {"可用区", instance.str("zone")},
		{"公网 IP", instance.str("ip")}, {"机型", instance.str("instance_type")}, {"小时价", formatHourly(instance["price_hour"])},
		{"SOCKS URL", data.str("socks_url")}, {"实例来源", source},
	}
	expiry := expiryText(data)
	rows.optional("到期时间", expiry)
	rows.optional("主机键指纹", data.str("host_key_fingerprint"))
	rows.optional("主机键指纹错误", data.str("host_key_fingerprint_error"))
	rows.optional("Watchdog", formatWatchdog(data["watchdog"]))
	rows.optional("Watchdog 错误", data.str("watchdog_error"))
	out.pairs(rows)
	out.print("\n" + proxySteps + "  tct shell            打开远端 shell\n  tct down             停止并清理资源\n")
	if expiry == "" {
		out.print("\n提示：这次没有设置 TTL，实例会持续计费。\n")
	}
}

func renderStatus(writer io.Writer, data textFields, isMap bool) error {
	if !isMap {
		return renderJSON(writer, data)
	}
	out := textOutput{writer: writer}
	rows := textRows{{"状态", boolLabel(asBool(data["active"]), "正在使用", "空闲")}}
	instance, _ := asMap(data["instance"])
	if len(instance) == 0 {
		out.pairs(append(rows, [2]string{"实例", "还没有实例"}))
		out.print("现在没有实例。运行 tct up --ttl 2h 创建。\n")
		return out.err
	}
	var parts []string
	for _, key := range []string{"id", "name", "instance_type", "ip"} {
		if part := instance.str(key); strings.TrimSpace(part) != "" {
			parts = append(parts, part)
		}
	}
	rows.optional("实例", defaultText(strings.TrimSpace(strings.Join(parts, " / ")), "实例记录缺少字段"))
	cloud, _ := asMap(data["cloud"])
	cloudState := "暂时无法确认"
	if len(cloud) == 0 {
		cloudState = "本次没有查询"
	} else if cloud["reclaimed"] == true {
		cloudState = "腾讯云已经回收"
	} else if state := cloud.str("state"); state != "" {
		cloudState = localizedState(state)
	} else if message := cloud.str("error"); message != "" {
		cloudState += "：" + message
	}
	rows.optional("云端状态", cloudState)
	proxy, _ := asMap(data["proxy"])
	state := proxy.str("state")
	proxyState := "无代理记录"
	if len(proxy) > 0 {
		fallback := cmp.Or(state, "暂时无法确认")
		if message := proxy.str("last_error"); message != "" {
			fallback += "，原因：" + message
		}
		proxyState = localizedProxyState(state, fallback)
	}
	rows.optional("代理状态", proxyState)
	rows.optional("代理错误", data.str("proxy_error"))
	rows.optional("凭据错误", data.str("credentials_error"))
	rows = append(rows, [2]string{"SOCKS URL", data.str("socks_url")})
	rows.optional("到期时间", expiryText(data))
	rows.optional("Watchdog", formatWatchdog(data["watchdog"]))
	out.pairs(rows)
	if strings.ToLower(state) == "running" {
		out.print("代理正在运行。" + proxySteps)
	} else {
		out.print("实例还在，代理没有运行。运行 tct restart 重新启动代理。\n")
	}
	return out.err
}

func (out *textOutput) cleanup(data textFields) {
	instance, _ := asMap(data["instance"])
	group, hasGroup := asMap(data["security_group"])
	down := out.command == "down"
	var rows textRows
	if down {
		rows.optional("代理已停止", yesNoValue(data["stopped"]))
	} else if len(instance) == 0 {
		instance = data
	}
	if down && len(instance) == 0 {
		rows.optional("实例", "没有实例记录")
	} else {
		id, terminated := instance.str("id"), instance["terminated"]
		label, status, cloud := "实例状态", instance.str("status"), instance.str("cloud_state")
		if !down {
			id, terminated = instance.str("id", "instance_id"), instance.first("terminated", "done")
			label, status, cloud = "状态", defaultText(status, "TERMINATED"), defaultText(cloud, status)
		}
		rows = append(rows, textRows{
			{"实例 ID", id}, {"地域", instance.str("region")},
			{label, localizedState(status)}, {"云端状态", localizedState(cloud)},
			{"本地状态保留", yesNoValue(instance["state_retained"])}, {"实例已终止", yesNoValue(terminated)},
		}...)
	}
	if down && len(group) == 0 {
		rows.optional("安全组", "无安全组记录")
	} else if hasGroup {
		if down {
			rows.optional("安全组 ID", defaultText(group.str("id"), "无"))
		}
		rows.optional("安全组已删除", yesNoValue(group["deleted"]))
	}
	out.pairs(rows)
	if !down {
		return
	}
	seen := map[string]bool{}
	var problems []string
	for _, source := range []textFields{instance, group} {
		for _, item := range asSlice(source["errors"]) {
			if message := asString(item); message != "" && !seen[message] {
				seen[message] = true
				problems = append(problems, message)
			}
		}
	}
	if len(problems) > 0 {
		out.line("清理时遇到的问题：\n- ", strings.Join(problems, "\n- "))
		out.print("运行 tct list 核对实例，确认后再运行 tct terminate 清理。\n")
	} else {
		out.print("资源已经清理。\n")
	}
}

func (out *textOutput) doctor(data textFields) {
	labels := map[string]string{
		"go": "Go 运行环境", "platform": "操作系统", "state_dir": "状态目录", "credentials": "腾讯云凭据",
		"cloud_client": "腾讯云客户端", "credentials_online": "腾讯云在线验证", "proxy_status": "本地代理进程", "default_port": "SOCKS5 端口",
	}
	failed := 0
	next := "按上面的原因修正后重新运行 tct doctor。"
	out.table("结果\t检查项\t当前值", asSlice(data["checks"]), func(check textFields) []string {
		name, ok := check.str("name"), asBool(check["ok"])
		if !ok {
			failed++
			if name == "credentials" {
				next = "运行 tct init 配置腾讯云凭据，再运行 tct doctor。"
			}
		}
		value := doctorCheckValue(name, check["value"])
		if message := check.str("error"); message != "" {
			value = strings.TrimSpace(value + "，原因：" + message)
		}
		return []string{boolLabel(ok, "正常", "失败"), cmp.Or(labels[name], name), value}
	})
	out.line("凭据问题：", data.str("credentials_error"))
	if asBool(data["ready"]) {
		out.print("检查结果：可以使用。\n下一步：运行 tct plan 查看低价机型。\n")
	} else {
		out.printf("检查结果：还有 %d 项需要处理。\n下一步：%s\n", failed, next)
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

func (out *textOutput) collection(value any, data textFields, isMap bool) error {
	command := out.command
	items := asSlice(value)
	if len(items) == 0 {
		if command == "list" {
			items = asSlice(data.first("instances", "items", "candidates"))
		} else {
			items = asSlice(data.first(command, "items"))
		}
	}
	if len(items) == 0 && command != "list" {
		return renderJSON(out.writer, value)
	}
	switch command {
	case "regions":
		for index, item := range items {
			region := asString(item)
			if region == "" {
				entry, _ := asMap(item)
				region = entry.str("region", "id", "name")
			}
			out.printf("%d. %s\n", index+1, region)
		}
	case "commands":
		out.table("名称\t说明\t破坏性\t需要云凭据", items, func(item textFields) []string {
			return []string{item.str("name", "command"), item.str("summary", "description"),
				yesNoValue(item["destructive"]), yesNoValue(item.first("requires_cloud", "requires_credentials"))}
		})
	case "list":
		if len(items) == 0 {
			out.print("没有实例记录。\n")
			if !isMap {
				out.print("运行 tct up --ttl 2h 创建实例。\n")
			}
		} else {
			out.table("实例 ID\t名称\t地域\t状态\t公网 IP\t记录来源\t是否残留", items, func(item textFields) []string {
				source := cmp.Or(item.str("source"), item.str("security_group"))
				return []string{item.str("id", "instance_id"), item.str("name"), item.str("region"),
					localizedState(item.str("state", "cloud_state")), item.str("ip"), sourceLabel(source), yesNoValue(item["orphan"])}
			})
		}
		out.line("凭据问题：", data.str("credentials_error"))
		out.line("云端查询：", data.str("cloud_error"))
	}
	return out.err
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
			entry, _ := asMap(value)
			if key := entry.str("key", "name"); key != "" {
				rows = append(rows, [2]string{key, entry.str("value")})
			}
		}
		sort.Slice(rows, func(left, right int) bool { return rows[left][0] < rows[right][0] })
		out.pairs(rows)
	} else {
		out.err = renderJSON(out.writer, data)
	}
}

func (out *textOutput) config(original any, data textFields) error {
	switch strings.ToLower(data.str("action")) {
	case "":
		return renderJSON(out.writer, original)
	case "path":
		path := data.str("path", "value")
		if path == "" {
			return renderJSON(out.writer, data)
		}
		out.line("配置文件: ", path)
		return out.err
	case "show":
		target := data.first("config", "value", "data")
		if target == nil {
			return renderJSON(out.writer, data)
		}
		config, ok := asMap(target)
		if !ok {
			return renderJSON(out.writer, target)
		}
		out.line("配置文件: ", data.str("path"))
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
		switch data[key].(type) {
		case map[string]any, []any:
			continue
		}
		rows = append(rows, [2]string{key, formatValue(data[key])})
	}
	if len(rows) == 0 {
		return renderJSON(out.writer, data)
	}
	out.pairs(rows)
	return out.err
}

func (out *textOutput) initResult(data textFields) {
	var rows textRows
	if credentials, ok := asMap(data["credentials"]); ok {
		rows.optional("SecretId", defaultText(credentials.str("secret_id", "SecretId"), "未设置"))
		rows.optional("SecretKey", boolLabel(credentials.str("secret_key", "SecretKey") != "", "已隐藏", "未设置"))
		rows.optional("凭据路径", credentials.str("path"))
	}
	rows.optional("凭据路径", data.str("credentials_path"))
	rows.optional("配置路径", data.str("config_path"))
	rows.optional("状态目录", data.str("state_dir"))
	rows.optional("保存路径", data.str("path"))
	if len(rows) == 0 {
		out.err = renderJSON(out.writer, data)
		return
	}
	out.pairs(rows)
	if asBool(data["verified"]) {
		out.print("腾讯云凭据验证通过。\n下一步：运行 tct plan 查看低价机型。\n")
	} else {
		out.print("腾讯云凭据已经保存，这次跳过了在线验证。\n下一步：运行 tct doctor 检查环境。\n")
	}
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
	if direct, ok := value.([]string); ok {
		result := make([]any, len(direct))
		for index, item := range direct {
			result[index] = item
		}
		return result
	}
	items, _ := decodeTextValue[[]any](value)
	return items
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
	case bool, int, int32, int64, json.Number:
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
	case int32, float32, float64:
		return int(asFloat(typed))
	case string:
		if number, err := strconv.Atoi(strings.TrimSpace(typed)); err == nil {
			return number
		}
	case json.Number:
		if number, err := typed.Int64(); err == nil {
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
	case json.Number, float64, int, int64:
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
	case int, int32, int64, float32, float64, json.Number:
		return true
	}
	return false
}

func formatNumber(value any) string {
	if !isNumeric(value) {
		text, _ := value.(string)
		return text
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
	case bool:
		return yesNoValue(typed)
	case map[string]any:
		parts := slices.Sorted(maps.Keys(typed))
		for index, key := range parts {
			parts[index] = key + "=" + formatValue(typed[key])
		}
		return cmp.Or(strings.Join(parts, ", "), "无")
	case []any:
		if encoded, err := json.Marshal(typed); err == nil {
			return string(encoded)
		}
	}
	if isNumeric(value) {
		return formatNumber(value)
	}
	return fmt.Sprint(value)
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
	case "STOPPED", "STOPPING":
		return "已停止"
	case "TERMINATED", "TERMINATING":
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
	if ttl := asInt(data.first("ttl_seconds", "ttl")); ttl > 0 {
		return fmt.Sprintf("剩余 %d 秒", ttl)
	}
	return ""
}

func formatWatchdog(value any) string {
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
		if expires := watchdog.str("expires_at"); expires != "" {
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
