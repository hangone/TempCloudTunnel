package app

import (
	"bytes"
	"io"
	"strings"
	"testing"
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
	assertContains(t, empty, "还没有实例", "现在没有实例。运行 tct up --ttl 2h 创建。")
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
		Details: textFixture{"region": "ap-guangzhou"},
	}
	output := renderPayloadForTest(t, payload{Command: "up", Error: failure})
	assertContains(t, output, "出错了：没有符合条件的可售抢占式实例。", "详情：", `"region": "ap-guangzhou"`, "错误码：NO_SELLABLE_CANDIDATE")
	assertContains(t, renderPayloadForTest(t, payload{Command: "up"}), "出错了：")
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
