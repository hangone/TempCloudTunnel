package app

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/hangone/TempCloudTunnel/internal/config"
)

type textFixture = map[string]any

const testSOCKSURL = "socks5h://127.0.0.1:1080"

func renderPayloadForTest(t *testing.T, value payload) string {
	t.Helper()
	var buffer bytes.Buffer
	if err := renderTextPayload(&buffer, value); err != nil {
		t.Fatalf("renderTextPayload(%s) 返回错误: %v", value.Command, err)
	}
	return buffer.String()
}

func renderTextForTest(t *testing.T, command string, data any) string {
	t.Helper()
	return renderPayloadForTest(t, payload{OK: true, Command: command, Data: data})
}

func assertContains(t *testing.T, output string, values ...string) {
	t.Helper()
	for _, value := range values {
		if !strings.Contains(output, value) {
			t.Fatalf("输出缺少 %q，实际输出:\n%s", value, output)
		}
	}
}

func assertNotContains(t *testing.T, output string, values ...string) {
	t.Helper()
	for _, value := range values {
		if strings.Contains(output, value) {
			t.Fatalf("输出包含多余内容 %q，实际输出:\n%s", value, output)
		}
	}
}

func TestTextDisplayWidth(t *testing.T) {
	for value, want := range map[string]int{
		"": 0, "ASCII": 5, "实例 ID": 7, "中文，Ａ": 8, "半角ｶ": 5,
		"한글": 4, "かな": 4, "𠀀": 2, "e\u0301": 1, "\u0308\u20dd": 0,
		"\x00\t\n\r\x1b\x7f\u0085": 0, "\u200d\ufe0f": 0,
		"\x1b[31m红\x1b[0m": 2, "\x1b]0;标题\x07a": 1, "\u009b31m红": 2, "✅": 2,
	} {
		if got := displayWidth(value); got != want {
			t.Errorf("displayWidth(%q) = %d, want %d", value, got, want)
		}
	}
}

func TestTextColumnAlignment(t *testing.T) {
	var buffer bytes.Buffer
	out := textOutput{writer: &buffer}
	out.pairs(textRows{{"实例 ID", "ins-1"}, {"IP", "127.0.0.1"}, {"空白", ""}})
	out.table("地域\t状态\t名称", []any{
		textFixture{"region": "北京", "state": "运行中", "name": "甲"},
		textFixture{"region": "Cafe\u0301", "state": "OK", "name": "乙"},
	}, func(item textFields) []string {
		return []string{item.str("region"), item.str("state"), item.str("name")}
	})
	want := "实例 ID  ins-1\nIP       127.0.0.1\n" +
		"地域  状态    名称\n北京  运行中  甲\nCafe\u0301  OK      乙\n"
	if got := buffer.String(); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestRenderTextQuickstart(t *testing.T) {
	data := textFixture{
		"apply": false, "ttl": "2h", "next_command": "tct quickstart --yes",
		"estimate": textFixture{"hourly_price_limit": 0.25},
		"steps": []any{
			textFixture{"name": "up", "command": "tct up --ttl 2h", "status": "pending"},
			textFixture{"name": "down", "command": "tct down", "status": "pending"},
		},
	}
	preview := renderTextForTest(t, "quickstart", data)
	assertContains(t, preview, "创建预览", "0.2500 元/小时", "公网流量", "tct up --ttl 2h", "tct down")
	assertNotContains(t, preview, "待执行", "执行创建")
	if strings.Count(preview, "tct quickstart --yes") != 1 || strings.Index(preview, "下一步") > strings.Index(preview, "步骤") {
		t.Fatalf("预览输出为 %s", preview)
	}
	data["apply"] = true
	data["up"] = textFixture{"socks_url": testSOCKSURL, "instance": textFixture{"id": "ins-1"}}
	data["check"] = textFixture{"error": "连接超时"}
	data["next_command"] = "tct check"
	result := renderTextForTest(t, "quickstart", data)
	if !strings.HasPrefix(result, "出口检查失败：连接超时\n") {
		t.Fatalf("出口检查结果为 %s", result)
	}
	assertContains(t, result, testSOCKSURL, "ins-1", "下一步：tct check", "tct down")
	assertNotContains(t, result, "创建预览", "tct quickstart --yes")
}

func TestRenderTextQuickstartDoctorFailure(t *testing.T) {
	details := textFixture{"doctor": textFixture{"ready": false, "checks": []any{
		textFixture{"name": "credentials", "ok": false, "error": "凭据路径错误"},
	}}}
	output := renderPayloadForTest(t, payload{Command: "quickstart", Error: &apiError{
		Code: "QUICKSTART_NOT_READY", Message: "环境检查失败。", Details: details,
	}})
	assertContains(t, output, "出错了：环境检查失败。", "QUICKSTART_NOT_READY", "凭据路径错误", "tct init", "tct doctor")
	assertNotContains(t, output, `"checks"`, "tct down")
}

func TestDoctorShowsOneCredentialAction(t *testing.T) {
	output := renderTextForTest(t, "doctor", textFixture{
		"ready": false, "credentials_error": "凭据缺失。",
		"checks": []any{
			textFixture{"name": "credentials", "ok": false, "error": "请配置凭据", "value": textFixture{"configured": false}},
			textFixture{"name": "cloud_client", "ok": false, "error": "凭据缺失。", "value": textFixture{"initialized": false}},
		},
	})
	assertContains(t, output, "还有 1 项需要处理", "请配置凭据", "tct init")
	assertNotContains(t, output, "腾讯云客户端", "凭据问题", "。，")
}

func TestRenderTextStatusActions(t *testing.T) {
	data := textFixture{
		"instance": textFixture{"id": "ins-1", "region": "ap-test"}, "socks_url": testSOCKSURL,
		"proxy": textFixture{"state": "stopped"}, "cloud": textFixture{"state": "RUNNING"},
	}
	stopped := renderTextForTest(t, "status", data)
	assertContains(t, stopped, "tct restart", "tct down", "ap-test")
	assertNotContains(t, stopped, testSOCKSURL, "tct env")
	data["cloud"] = textFixture{"reclaimed": true, "state": "NOT_FOUND"}
	reclaimed := renderTextForTest(t, "status", data)
	assertContains(t, reclaimed, "腾讯云已经回收", "tct list")
	assertNotContains(t, reclaimed, "tct restart", "tct env")
	data["cloud"] = textFixture{"state": "UNKNOWN", "error": "查询超时"}
	data["proxy"] = textFixture{"state": "unknown", "last_error": "读取失败"}
	unknown := renderTextForTest(t, "status", data)
	assertContains(t, unknown, "查询超时", "读取失败", "tct logs")
	assertNotContains(t, unknown, "tct restart", "tct env")
}

func TestRenderTextUpPreviewAndStoppedProxy(t *testing.T) {
	preview := renderTextForTest(t, "up", textFixture{
		"dry_run": true, "candidate": textFixture{"instance_type": "TEST", "hourly": 0.1},
	})
	assertContains(t, preview, "创建预览", "TEST", "0.1000 元/小时")
	assertNotContains(t, preview, "tct down", "tct env", "持续计费")
	expiry := "2026-12-13T10:00:00Z"
	stopped := renderTextForTest(t, "up", textFixture{
		"active": false, "proxy": textFixture{"state": "stopped"}, "expires_at": expiry,
		"watchdog": textFixture{"enabled": true, "expires_at": expiry},
	})
	assertContains(t, stopped, "已停止", "tct restart", "tct down", "已启用")
	assertNotContains(t, stopped, "SOCKS URL", "tct env", "tct check")
	if strings.Count(stopped, expiry) != 1 {
		t.Fatalf("到期时间输出为 %s", stopped)
	}
}

func TestRenderTextCheckRequiresValidResponse(t *testing.T) {
	for _, result := range []textFixture{{"status_code": 200}, {"status_code": 503, "exit_ip": "192.0.2.1"}} {
		output := renderTextForTest(t, "check", result)
		assertContains(t, output, "出口 IP 待确认", "HTTP 状态")
		assertNotContains(t, output, "出口正常", "tct env")
	}
}

func TestRenderTextPreservesJSON(t *testing.T) {
	value := payload{OK: true, Command: "status", Data: textFixture{
		"instance": textFixture{"id": "ins-1"}, "cloud": textFixture{"state": "RUNNING"},
		"expires_at": "2026-12-13T10:00:00Z",
		"watchdog":   textFixture{"enabled": true, "expires_at": "2026-12-13T10:00:00Z"},
	}}
	var before, after bytes.Buffer
	if err := renderJSON(&before, value); err != nil {
		t.Fatal(err)
	}
	renderPayloadForTest(t, value)
	if err := renderJSON(&after, value); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before.Bytes(), after.Bytes()) {
		t.Fatalf("JSON changed from %s to %s", before.String(), after.String())
	}
}

func TestRenderTextPlan(t *testing.T) {
	candidate := func(region, zone, instanceType string, hourly float64) textFixture {
		return textFixture{
			"region": region, "zone": zone, "instance_type": instanceType, "hourly": hourly,
			"cpu": 2, "memory_gb": 4, "stock": "充足", "image_id": "img-ubuntu", "image_name": "Ubuntu 24.04",
		}
	}
	recommended := candidate("ap-guangzhou", "ap-guangzhou-3", "SA2.MEDIUM4", 0.05)
	other := candidate("ap-shanghai", "ap-shanghai-2", "SA3.MEDIUM4", 0.07)
	output := renderTextForTest(t, "plan", textFixture{
		"recommended": recommended, "candidates": []any{recommended, other}, "count": 2,
		"query_errors": []any{textFixture{"region": "ap-beijing", "code": "QUOTA"}},
	})
	assertContains(t, output, "推荐:", "ap-guangzhou", "SA2.MEDIUM4", "0.0500 元/小时", "Ubuntu 24.04")
	assertContains(t, output, "地域", "机型", "库存", "候选总数：2", "查询失败地域：1", "下一步：运行 tct up --ttl 2h")
	assertContains(t, output, "ap-shanghai", "SA3.MEDIUM4")
}

func TestRenderListEmptyText(t *testing.T) {
	output := renderTextForTest(t, "list", textFixture{
		"instances": []any{}, "count": 0, "cloud_error": "未配置腾讯云凭据，本次只列出本地状态",
	})
	assertContains(t, output, "没有实例记录。", "云端查询：未配置腾讯云凭据，本次只列出本地状态")
	assertNotContains(t, output, `"instances"`)
}

func TestRenderListShowsCredentialError(t *testing.T) {
	instance := textFixture{"id": "ins-1", "region": "ap-guangzhou", "state": "RUNNING"}
	for _, data := range []textFixture{
		{"instances": []any{}, "count": 0, "cloud_error": "无法查询腾讯云地域"},
		{"instances": []any{instance}, "count": 1},
	} {
		data["credentials_error"] = "未找到可用的腾讯云凭据"
		assertContains(t, renderTextForTest(t, "list", data), "凭据问题：未找到可用的腾讯云凭据")
	}
}

func TestRenderDownShowsCloudAndLocalState(t *testing.T) {
	output := renderTextForTest(t, "down", textFixture{
		"stopped": false,
		"instance": textFixture{
			"id": "ins-down", "region": "ap-guangzhou", "status": "UNCONFIRMED", "cloud_state": "RUNNING",
			"terminated": false, "state_retained": true, "errors": []any{"等待实例终止：结果不明确"},
		},
		"security_group": textFixture{"id": "sg-down", "deleted": false, "errors": []any{}},
	})
	assertContains(t, output, "ins-down", "暂时无法确认", "运行中", "本地状态保留", "是", "等待实例终止：结果不明确")
}

func TestRenderTerminateShowsResultState(t *testing.T) {
	output := renderTextForTest(t, "terminate", textFixture{
		"instance_id": "ins-terminate", "region": "ap-guangzhou",
		"status": "TERMINATED", "cloud_state": "TERMINATED", "state_retained": false, "terminated": true,
		"security_group": textFixture{"id": "sg-terminate", "deleted": true},
	})
	assertContains(t, output, "ins-terminate", "已终止", "本地状态保留", "否", "安全组已删除", "是")
}

func TestRenderReapShowsReapedCountAndExpiredItem(t *testing.T) {
	item := textFixture{
		"id": "ins-test", "region": "ap-guangzhou", "state": "RUNNING", "expires_at": "2026-12-13T10:00:00Z",
	}
	output := renderTextForTest(t, "reap", textFixture{
		"checked": 1, "reaped": 1, "skipped": 0, "dry_run": true, "expired": true, "expired_items": []any{item},
	})
	assertContains(t, output, "清理数量", "1", "ins-test", "ap-guangzhou", "2026-12-13T10:00:00Z")
}

func TestRenderTextUp(t *testing.T) {
	output := renderTextForTest(t, "up", textFixture{
		"reused": false, "host_key_fingerprint": "SHA256:abc123",
		"expires_at": "2026-12-13T10:00:00Z", "socks_url": testSOCKSURL,
		"instance": textFixture{
			"id": "ins-123", "region": "ap-guangzhou", "zone": "ap-guangzhou-3",
			"ip": "1.2.3.4", "instance_type": "SA2.MEDIUM4", "price_hour": 0.05,
		},
	})
	assertContains(t, output, "ins-123", "ap-guangzhou", "1.2.3.4", "SA2.MEDIUM4")
	assertContains(t, output, testSOCKSURL, "新建实例", "2026-12-13T10:00:00Z", "SHA256:abc123")
	assertContains(t, output, `eval "$(tct env)"`, "tct check", "tct down")
}

func TestRenderTextStatus(t *testing.T) {
	output := renderTextForTest(t, "status", textFixture{
		"active": true, "socks_url": testSOCKSURL,
		"instance": textFixture{
			"id": "ins-123", "name": "TempCloudTunnel", "region": "ap-guangzhou", "instance_type": "SA2.MEDIUM4", "ip": "1.2.3.4",
		},
		"cloud":    textFixture{"present": true, "state": "RUNNING"},
		"proxy":    textFixture{"state": "running", "listen_host": "127.0.0.1", "listen_port": 1080},
		"watchdog": textFixture{"state": "running", "pid": 4321},
	})
	assertContains(t, output, "状态", "正在使用", "ins-123", "运行中", testSOCKSURL, "Watchdog", "4321")
	assertContains(t, output, `eval "$(tct env)"`, "tct check")
	empty := renderTextForTest(t, "status", textFixture{
		"active": false, "instance": nil, "proxy": textFixture{"state": "stopped"},
	})
	assertContains(t, empty, "还没有实例", "下一步：运行 tct up --ttl 2h 创建。")
	if strings.Count(empty, "没有实例") != 1 {
		t.Fatalf("重复的空状态提示：%s", empty)
	}
}

func TestRenderTextDoctor(t *testing.T) {
	checks := []any{
		textFixture{"name": "go", "ok": true, "value": "go1.26.0"},
		textFixture{"name": "state_dir", "ok": false, "value": "/tmp/tct", "error": "权限不足"},
		textFixture{"name": "credentials", "ok": true, "value": textFixture{"configured": true, "path": "/tmp/cred"}},
	}
	output := renderTextForTest(t, "doctor", textFixture{"ready": false, "checks": checks})
	assertContains(t, output, "正常", "失败", "Go 运行环境", "状态目录", "腾讯云凭据", "go1.26.0", "/tmp/tct", "权限不足")
	assertContains(t, output, "已配置，文件：/tmp/cred", "检查结果：还有 1 项需要处理")
	if !strings.HasPrefix(output, "检查结果：") || strings.Index(output, "权限不足") > strings.Index(output, "go1.26.0") {
		t.Fatalf("检查顺序为 %s", output)
	}
}

func TestRenderTextList(t *testing.T) {
	item := textFixture{
		"id": "ins-1", "name": "TempCloudTunnel", "region": "ap-guangzhou", "state": "RUNNING",
		"ip": "1.2.3.4", "source": "tct", "orphan": false,
	}
	output := renderTextForTest(t, "list", textFixture{"instances": []any{item}})
	assertContains(t, output, "实例 ID", "名称", "地域", "状态", "公网 IP", "记录来源", "是否残留")
	assertContains(t, output, "ins-1", "TempCloudTunnel", "ap-guangzhou", "运行中", "1.2.3.4", "tct 创建", "否")
}

func TestRenderTextEnv(t *testing.T) {
	script := "export ALL_PROXY=" + testSOCKSURL + "\n"
	if got := renderTextForTest(t, "env", textFixture{"script": script}); got != script {
		t.Fatalf("脚本输出为 %q", got)
	}
	variables := textFixture{"ALL_PROXY": testSOCKSURL, "HTTP_PROXY": testSOCKSURL}
	got := renderTextForTest(t, "env", textFixture{"variables": variables})
	if got != "ALL_PROXY="+testSOCKSURL+"\nHTTP_PROXY="+testSOCKSURL+"\n" {
		t.Fatalf("环境变量输出为 %q", got)
	}
}

func TestRenderTextConfig(t *testing.T) {
	path := renderTextForTest(t, "config", textFixture{"action": "path", "path": "/tmp/tct/config.json"})
	assertContains(t, path, "配置文件: /tmp/tct/config.json")
	config := textFixture{"region": "ap-guangzhou", "max_hourly": 0.1}
	show := renderTextForTest(t, "config", textFixture{"action": "show", "config": config})
	assertContains(t, show, "region", "ap-guangzhou", "max_hourly", "0.1")
	get := renderTextForTest(t, "config", textFixture{"action": "get", "key": "region", "value": "ap-guangzhou"})
	assertContains(t, get, "value", "ap-guangzhou")
}

func TestRenderTextConfigInit(t *testing.T) {
	output := renderTextForTest(t, "config", textFixture{
		"action": "init", "path": "/tmp/tct/config.json", "config": config.Default(), "created": true,
	})
	assertContains(t, output, "/tmp/tct/config.json", "listen_port", "1080", "ssh_user", "ubuntu")
	assertNotContains(t, output, "{", "}")
}

func TestRenderTextExec(t *testing.T) {
	output := renderTextForTest(t, "exec", textFixture{"exit_code": 0, "duration_seconds": 2, "stdout": "hello\n", "stderr": ""})
	assertContains(t, output, "退出码", "0", "耗时秒数", "2", "标准输出:\nhello\n")
	assertNotContains(t, output, "标准错误:")
	empty := renderTextForTest(t, "exec", textFixture{"exit_code": 1, "duration_seconds": 1, "stdout": "", "stderr": ""})
	assertContains(t, empty, "退出码", "1")
	assertNotContains(t, empty, "标准输出:", "标准错误:")
}

func TestRenderTextError(t *testing.T) {
	failure := &apiError{
		Code: "NO_SELLABLE_CANDIDATE", Message: "没有符合条件的可售抢占式实例。",
		Hint:    "运行 tct plan。",
		Details: textFixture{"region": "ap-guangzhou"},
	}
	output := renderPayloadForTest(t, payload{Command: "up", Error: failure})
	assertContains(t, output, "出错了：没有符合条件的可售抢占式实例。", "详情：", "地域  ap-guangzhou", "错误码：NO_SELLABLE_CANDIDATE")
	assertNotContains(t, output, `"region"`, "{", "map[")
	assertContains(t, output, "下一步：运行 tct plan。\n错误码：NO_SELLABLE_CANDIDATE\n详情：")
	assertContains(t, renderPayloadForTest(t, payload{Command: "up"}), "出错了：")
}

func TestTextPrioritizesActions(t *testing.T) {
	data := textFixture{
		"active": true, "socks_url": testSOCKSURL, "expires_at": "2026-12-13T12:00:00Z",
		"instance": textFixture{"id": "ins-1", "name": "demo"},
		"cloud":    textFixture{"state": "RUNNING"}, "proxy": textFixture{"state": "running"},
	}
	for _, command := range []string{"status", "up", "restart"} {
		output := renderTextForTest(t, command, data)
		assertContains(t, output, testSOCKSURL, `eval "$(tct env)"`, "tct down", "ins-1")
		if strings.Index(output, testSOCKSURL) > strings.Index(output, "tct env") || strings.Index(output, "tct down") > strings.Index(output, "ins-1") {
			t.Fatalf("%s 输出顺序：%s", command, output)
		}
	}
	data["proxy"] = textFixture{"state": "stopped"}
	assertNotContains(t, renderTextForTest(t, "up", data), testSOCKSURL, "tct env")
}

func TestTextPlanShowsRecommendationOnce(t *testing.T) {
	item := textFixture{"hourly": 0.05, "instance_type": "SA2.MEDIUM4", "region": "ap-test", "image_id": "img-1"}
	output := renderTextForTest(t, "plan", textFixture{"recommended": item, "candidates": []any{item}, "count": 1})
	assertContains(t, output, "SA2.MEDIUM4", "0.0500 元/小时", "tct up --ttl 2h", "img-1")
	if strings.Count(output, "SA2.MEDIUM4") != 1 || strings.Index(output, "tct up") > strings.Index(output, "img-1") {
		t.Fatalf("推荐机型和创建命令：%s", output)
	}
	assertNotContains(t, renderTextForTest(t, "plan", textFixture{"count": 0}), "tct up")
}

func TestTextNextSkipsTUI(t *testing.T) {
	for _, width := range []int{12, 80} {
		var buffer bytes.Buffer
		out := textOutput{writer: &buffer, inPanel: true, width: width}
		out.next("tct doctor")
		if buffer.Len() != 0 {
			t.Fatalf("面板重复提示：%q", buffer.String())
		}
		out.inPanel = false
		out.next("tct doctor")
		assertContains(t, buffer.String(), "下一步：", "tct doctor")
	}
}

func TestTextNarrowTables(t *testing.T) {
	var buffer bytes.Buffer
	out := textOutput{writer: &buffer, width: 40}
	out.list(nil, []any{
		listEntry{ID: "ins-local", State: "RUNNING", Region: "ap-guangzhou", IP: "192.0.2.1", Source: "state"},
		listEntry{ID: "ins-review", State: "RUNNING", Region: "ap-shanghai", IP: "192.0.2.2", Orphan: true, Source: "cloud", Name: "测试实例"},
	})
	output := buffer.String()
	assertContains(t, output, "2 台实例", "1 台残留", "ins-review", "ins-local", "ap-guangzhou", "192.0.2.2", "测试实例")
	if strings.Index(output, "ins-local") < strings.Index(output, "ins-review") {
		t.Fatalf("残留实例顺序：%s", output)
	}
	for _, line := range strings.Split(output, "\n") {
		if displayWidth(line) > out.width {
			t.Fatalf("表格超出 %d 列：%q", out.width, line)
		}
	}
	buffer.Reset()
	command := "tct quickstart --ttl 90m --yes --max-hourly 0.1234"
	step := "tct up --ttl 90m --max-hourly 0.1234 --region ap-test"
	out.quickstart(textFields{"next_command": command, "steps": []any{textFixture{"name": "up", "command": step}}})
	assertContains(t, buffer.String(), "\n  "+command+"\n", "\n  "+step+"\n")
}

func TestTextRestartExpiry(t *testing.T) {
	expires := "2026-12-13T12:00:00Z"
	output := renderTextForTest(t, "restart", textFixture{
		"instance": textFixture{"expires_at": expires}, "proxy": textFixture{"state": "running"},
		"watchdog": textFixture{"enabled": true, "expires_at": expires},
	})
	assertContains(t, output, "到期时间", "已启用")
	assertNotContains(t, output, "持续计费")
	if strings.Count(output, expires) != 1 {
		t.Fatalf("到期时间显示次数：%s", output)
	}
}

func TestTextDoctorWarningBeforeHealthyChecks(t *testing.T) {
	output := renderTextForTest(t, "doctor", textFixture{"ready": true, "checks": []textFixture{
		{"name": "go", "ok": true, "value": "go1.26"},
		{"name": "credentials_online", "ok": true, "warning": "查询超时"},
	}})
	assertContains(t, output, "1 项提醒", "查询超时", "go1.26", "tct doctor")
	if strings.Index(output, "查询超时") > strings.Index(output, "go1.26") {
		t.Fatalf("提醒顺序：%s", output)
	}
}

func TestTextStructuredFailure(t *testing.T) {
	value := payload{Command: "plan", Error: &apiError{
		Code: "REGION_SCAN_INCOMPLETE", Message: "地域查询失败。", Hint: "运行 tct plan。",
		Details: textFixture{"query_errors": []textFixture{{"region": "ap-test", "message": "连接超时"}}, "extra": []int{1, 2}},
	}}
	var before, after bytes.Buffer
	if err := renderJSON(&before, value); err != nil {
		t.Fatal(err)
	}
	output := renderPayloadForTest(t, value)
	assertContains(t, output, "tct plan", "ap-test", "连接超时")
	assertNotContains(t, output, "query_errors", "extra", "{", "map[")
	if err := renderJSON(&after, value); err != nil || !bytes.Equal(before.Bytes(), after.Bytes()) {
		t.Fatalf("JSON changed: %v, %s", err, after.String())
	}
	value = payload{Command: "exec", Error: &apiError{Code: "REMOTE_COMMAND_FAILED", Message: "远程命令退出。",
		Details: &execResult{ExitCode: 3, Stdout: "first\nsecond", Stderr: "failed"}}}
	output = renderPayloadForTest(t, value)
	assertContains(t, output, "退出码", "3", "first\nsecond", "标准错误:\nfailed")
	assertNotContains(t, output, "exit_code", `\n`, "ssh_host")
}

func TestTextColorAndPipes(t *testing.T) {
	var buffer bytes.Buffer
	value := success("doctor", textFixture{"ready": true})
	for _, noColor := range []string{"", "1"} {
		t.Setenv("NO_COLOR", noColor)
		for _, mode := range []string{"auto", "always", "never"} {
			buffer.Reset()
			if err := renderTextPayloadWithMode(&buffer, value, mode); err != nil {
				t.Fatal(err)
			}
			assertContains(t, buffer.String(), "检查结果", "tct plan")
			assertNotContains(t, buffer.String(), "\x1b")
		}
	}
	buffer.Reset()
	out := textOutput{writer: &buffer, color: true}
	out.doctor(textFields{"ready": true})
	out.verdict(false, "提醒")
	assertContains(t, buffer.String(), "\x1b[32m检查结果", "\x1b[36m下一步：\x1b[0m运行 tct plan", "\x1b[33m提醒\x1b[0m")
}

func TestTextTerminalPolicy(t *testing.T) {
	if !writerIsTerminal(os.Stdout) {
		t.Skip("requires a terminal")
	}
	t.Setenv("TERM", "xterm")
	t.Setenv("NO_COLOR", "")
	out := newTextOutput(os.Stdout, "doctor", "auto")
	if !out.color || out.width <= 0 || newTextOutput(os.Stdout, "doctor", "never").color {
		t.Fatal("unexpected terminal defaults")
	}
	t.Setenv("NO_COLOR", "1")
	if newTextOutput(os.Stdout, "doctor", "always").color {
		t.Fatal("NO_COLOR must take precedence")
	}
}

func TestRenderTextUnknownCommand(t *testing.T) {
	assertContains(t, renderTextForTest(t, "mystery", textFixture{"value": 42}), `"value": 42`)
	assertContains(t, renderTextForTest(t, "", []any{"a", "b"}), `"a"`, `"b"`)
}

func TestRenderTextLineEndings(t *testing.T) {
	for _, text := range []string{"100%", "100%\n"} {
		logs := renderTextForTest(t, "logs", textFixture{"text": text})
		if logs != "日志路径: \n日志内容：\n100%\n" {
			t.Fatalf("日志输出为 %q", logs)
		}
		output := renderTextForTest(t, "exec", textFixture{"stdout": text, "stderr": "提示\n\n"})
		if !strings.HasSuffix(output, "标准输出:\n100%\n标准错误:\n提示\n\n") {
			t.Fatalf("执行输出为 %q", output)
		}
	}
}

func TestRenderTextWriteError(t *testing.T) {
	reader, writer := io.Pipe()
	reader.Close()
	defer writer.Close()
	for _, command := range []string{"logs", "plan", "doctor", "exec"} {
		err := renderTextPayload(writer, payload{OK: true, Command: command, Data: textFixture{}})
		if err != io.ErrClosedPipe {
			t.Fatalf("%s 写入错误为 %v", command, err)
		}
	}
}

func TestTextTableUnevenRows(t *testing.T) {
	cells := func(item textFields) []string {
		if len(item) == 0 {
			return nil
		}
		switch item.str("kind") {
		case "extra":
			return []string{"甲", "运行中", "额外值"}
		case "short":
			return []string{"乙"}
		default:
			return []string{"丙", "已停止"}
		}
	}
	items := []any{
		textFixture{"kind": "extra"}, textFixture{"kind": "short"},
		textFixture{}, textFixture{"kind": "normal"},
	}
	var buffer bytes.Buffer
	out := textOutput{writer: &buffer}
	out.table("名称\t状态", items, cells)
	output := buffer.String()
	assertContains(t, output, "名称", "状态", "列 3", "甲", "运行中", "额外值", "乙", "丙", "已停止")
	lines := strings.Split(strings.TrimRight(output, "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("表格行数 = %d，期望 5：\n%s", len(lines), output)
	}
	if lines[3] != "" {
		t.Fatalf("空行渲染为 %q", lines[3])
	}
	columnStart := func(line, value string) int {
		index := strings.Index(line, value)
		if index < 0 {
			t.Fatalf("行缺少 %q：%q", value, line)
		}
		return displayWidth(line[:index])
	}
	if columnStart(lines[0], "状态") != columnStart(lines[1], "运行中") ||
		columnStart(lines[0], "状态") != columnStart(lines[4], "已停止") {
		t.Fatalf("列未对齐：\n%s", output)
	}
	buffer.Reset()
	out.width = 12
	out.table("名称\t状态", items, cells)
	assertContains(t, buffer.String(), "额外值", "甲", "运行中")
	buffer.Reset()
	out.width = 0
	out.table("A\tB\tC", []any{textFixture{}}, func(textFields) []string {
		return []string{"x"}
	})
	lines = strings.Split(strings.TrimRight(buffer.String(), "\n"), "\n")
	if len(lines) != 2 || lines[0] != "A  B  C" || lines[1] != "x" {
		t.Fatalf("短行表格输出为 %q", buffer.String())
	}
}

func TestTextTableNonMapItems(t *testing.T) {
	var buffer bytes.Buffer
	out := textOutput{writer: &buffer}
	items := []any{
		"文本", 7, false, nil, []any{"x", "y", map[string]any{"inner": []any{1, 2}}},
	}
	out.table("值", items, func(item textFields) []string {
		return []string{item.str("missing")}
	})
	output := buffer.String()
	assertContains(t, output, "文本", "7", "否", "无", "x、y", "inner", "1、2")
	lines := strings.Split(strings.TrimRight(output, "\n"), "\n")
	if len(lines) != len(items)+1 {
		t.Fatalf("表格行数 = %d，期望 %d：\n%s", len(lines), len(items)+1, output)
	}
}

func TestTextSanitizesTableCells(t *testing.T) {
	var buffer bytes.Buffer
	out := textOutput{writer: &buffer}
	rows := []textFixture{
		{"name": "\x1b[31m甲乙\x1b[0m", "note": "a\nb\tc\rd", "other": "x\x00y\u007fz"},
		{"name": "丙", "note": "\x1b]0;东\x07正常", "other": "\u009b31mC1\u009b0m"},
		{"name": "丁", "note": "x\u200ey\u202ez\u2066w", "other": "\x1b]8;;https://evil\x1b\\链接\x1b]8;;\x1b\\"},
	}
	out.table("名称\t备注\t其他", []any{rows[0], rows[1], rows[2]}, func(item textFields) []string {
		return []string{item.str("name"), item.str("note"), item.str("other")}
	})
	output := buffer.String()
	for _, forbidden := range []string{"\x1b", "\u009b", "\u200e", "\u202e", "\u2066", "\x00", "\x7f", "\x07", "\r"} {
		if strings.Contains(output, forbidden) {
			t.Fatalf("输出包含控制字符 %q：%q", forbidden, output)
		}
	}
	assertContains(t, output, "甲乙", "a b c d", "xyz", "正常", "C1", "xyzw", "链接")
	lines := strings.Split(strings.TrimRight(output, "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("单元格换行破坏表格行数：\n%s", output)
	}
	secondValues := []string{"a b c d", "正常", "xyzw"}
	thirdValues := []string{"xyz", "C1", "链接"}
	columnStart := func(line, value string) int {
		index := strings.Index(line, value)
		if index < 0 {
			t.Fatalf("行缺少 %q：%q", value, line)
		}
		return displayWidth(line[:index])
	}
	for _, line := range lines {
		if strings.Contains(line, "\t") {
			t.Fatalf("输出包含制表符：%q", line)
		}
	}
	for index := range secondValues {
		if columnStart(lines[index+1], secondValues[index]) != columnStart(lines[0], "备注") {
			t.Fatalf("第二列未对齐：\n%s", output)
		}
		if columnStart(lines[index+1], thirdValues[index]) != columnStart(lines[0], "其他") {
			t.Fatalf("第三列未对齐：\n%s", output)
		}
	}
	buffer.Reset()
	out.pairs(textRows{{"\x1b[31m名称\x1b[0m", "a\nb\tc"}})
	if got := buffer.String(); got != "名称  a b c\n" {
		t.Fatalf("pairs 清洗输出为 %q", got)
	}
}

func TestRenderTextNonMapData(t *testing.T) {
	commands := []string{"status", "plan", "logs", "list", "regions", "commands", "config", "tui"}
	samples := []struct {
		name  string
		value any
		want  []string
	}{
		{"array", []any{"alpha", map[string]any{"key": []any{7, true, nil}}}, []string{"alpha", "key", "7"}},
		{"string", "hello", []string{"hello"}},
		{"number", 42, []string{"42"}},
		{"bool", true, []string{"是"}},
		{"empty", []any{}, nil},
		{"nil", nil, nil},
		{"nested", map[string]any{"outer": map[string]any{"inner": []any{"x", "y"}}}, []string{"outer", "inner", "x", "y"}},
	}
	for _, sample := range samples {
		for _, command := range commands {
			t.Run(sample.name+"/"+command, func(t *testing.T) {
				output := renderTextForTest(t, command, sample.value)
				if strings.TrimSpace(output) == "" || strings.TrimSpace(output) == "null" {
					t.Fatalf("输出无效：%q", output)
				}
				for _, want := range sample.want {
					assertContains(t, output, want)
				}
			})
		}
	}
}

func TestRenderTextNestedMapValues(t *testing.T) {
	configOutput := renderTextForTest(t, "config", textFixture{
		"action": "get", "key": "nested",
		"value": map[string]any{"items": []any{1, "two"}, "flag": true},
	})
	assertContains(t, configOutput, "nested", "items", "1、two", "flag", "是")
	details := renderPayloadForTest(t, payload{Command: "plan", Error: &apiError{
		Code: "E", Message: "失败", Details: []any{"alpha", map[string]any{"n": 2}},
	}})
	assertContains(t, details, "详情：", "alpha", "n=2")
}
