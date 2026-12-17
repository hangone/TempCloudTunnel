package app

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hangone/TempCloudTunnel/internal/config"
)

func TestShouldUseText(t *testing.T) {
	cases := []struct {
		name    string
		options commandOptions
		tty     bool
		want    bool
	}{
		{"auto tty", commandOptions{OutputMode: "auto"}, true, true},
		{"auto pipe", commandOptions{OutputMode: "auto"}, false, false},
		{"empty tty", commandOptions{}, true, true},
		{"empty pipe", commandOptions{}, false, false},
		{"text pipe", commandOptions{OutputMode: "text"}, false, true},
		{"table pipe", commandOptions{OutputMode: "table"}, false, true},
		{"json tty", commandOptions{OutputMode: "json"}, true, false},
		{"text flag", commandOptions{Text: true, OutputMode: "json"}, false, true},
		{"json flag", commandOptions{JSON: true, OutputMode: "text"}, true, false},
		{"stream pipe", commandOptions{Stream: true}, false, true},
		{"stream json", commandOptions{Stream: true, JSON: true}, false, true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := shouldUseText(test.options, test.tty); got != test.want {
				t.Fatalf("shouldUseText = %v，期望 %v", got, test.want)
			}
		})
	}
}

func TestTTYErrorUsesFriendlyText(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{"--text", "--state-dir"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("退出码 = %d，stdout = %s", code, stdout.String())
	}
	if !strings.Contains(stdout.String(), "出错了") {
		t.Fatalf("错误输出 = %s", stdout.String())
	}
}

func TestGlobalFlagsWithoutCommandShowWelcome(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TCT_CONFIG", filepath.Join(root, "config.json"))
	var stdout, stderr bytes.Buffer
	code := Run([]string{"--text"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("退出码 = %d，stdout = %s", code, stdout.String())
	}
	if !strings.Contains(stdout.String(), "第一次使用") {
		t.Fatalf("--text 无命令未显示欢迎页：%s", stdout.String())
	}

	stdout.Reset()
	code = Run([]string{"--text", "--config", filepath.Join(root, "config.json")}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("--text --config 退出码 = %d，stdout = %s", code, stdout.String())
	}
	if !strings.Contains(stdout.String(), "第一次使用") {
		t.Fatalf("全局选项无命令未显示欢迎页：%s", stdout.String())
	}
}

func TestGlobalJSONWithoutCommandReturnsJSONError(t *testing.T) {
	for _, args := range [][]string{
		{"--json"},
		{"--json", "--config", "/tmp/tct-config.json"},
	} {
		var stdout, stderr bytes.Buffer
		code := Run(args, &stdout, &stderr)
		if code != 2 {
			t.Fatalf("tct %s 退出码 = %d，stdout = %s", strings.Join(args, " "), code, stdout.String())
		}
		var payload map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
			t.Fatalf("tct %s 输出不是 JSON：%v\n%s", strings.Join(args, " "), err, stdout.String())
		}
	}
}

func TestGlobalBooleanFlagRejectsValue(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{"--json=1", "status"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("退出码 = %d，stdout = %s", code, stdout.String())
	}
	if !strings.Contains(stdout.String(), "--json 不接受值") {
		t.Fatalf("错误输出 = %s", stdout.String())
	}
}

func TestConfiguredJSONInTerminalPrintsHint(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "config.json")
	loaded, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("读取默认配置失败：%v", err)
	}
	loaded.Output = "json"
	if err := config.Save(configPath, loaded); err != nil {
		t.Fatalf("写入配置失败：%v", err)
	}
	options := commandOptions{OutputMode: "json"}
	hint := outputModeHint(options, true)
	if !strings.Contains(hint, "tct config set output auto") {
		t.Fatalf("终端 JSON 模式没有恢复提示：%s", hint)
	}
	if hint := outputModeHint(options, false); hint != "" {
		t.Fatalf("管道模式不应提示：%s", hint)
	}
}

func TestWelcomePage(t *testing.T) {
	var buffer bytes.Buffer
	printWelcome(&buffer)
	output := buffer.String()
	for _, want := range []string{"tct quickstart", "tct quickstart --yes", `eval "$(tct env)"`, "tct check", "tct down", "tct skill install"} {
		if !strings.Contains(output, want) {
			t.Fatalf("欢迎页缺少 %q：%s", want, output)
		}
	}
}

func TestCommandCatalogReportsAutoOutput(t *testing.T) {
	data := commandCatalog()
	output := data["output"].(map[string]any)
	if output["default"] != "auto" {
		t.Fatalf("output.default = %v", output["default"])
	}
	if output["json_flag"] != "--json" {
		t.Fatalf("output.json_flag = %v", output["json_flag"])
	}
	if output["mode_flag"] != "--output" {
		t.Fatalf("output.mode_flag = %v", output["mode_flag"])
	}
}

func TestOutputFlagOverridesConfig(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "config.json")
	t.Setenv("TCT_CONFIG", configPath)
	loaded, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("读取默认配置失败：%v", err)
	}
	loaded.Output = "json"
	if err := config.Save(configPath, loaded); err != nil {
		t.Fatalf("写入配置失败：%v", err)
	}
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"status", "--output", "text", "--state-dir", filepath.Join(root, "state")}, &stdout, &stderr); code != 0 {
		t.Fatalf("退出码 = %d，stdout = %s", code, stdout.String())
	}
	if strings.HasPrefix(strings.TrimSpace(stdout.String()), "{") {
		t.Fatalf("--output text 未覆盖配置：%s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "状态") {
		t.Fatalf("文本输出缺少状态字段：%s", stdout.String())
	}
}

func TestOutputFlagBeforeCommand(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TCT_CONFIG", filepath.Join(root, "config.json"))
	t.Setenv("TCT_STATE_DIR", filepath.Join(root, "state"))
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"--output", "json", "status"}, &stdout, &stderr); code != 0 {
		t.Fatalf("退出码 = %d，stdout = %s", code, stdout.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
		t.Fatalf("输出不是 JSON：%v\n%s", err, stdout.String())
	}
}

func TestOutputFlagRejectsUnknownMode(t *testing.T) {
	for _, args := range [][]string{
		{"status", "--output", "bogus", "--json"},
		{"--output", "bogus", "status"},
	} {
		var stdout, stderr bytes.Buffer
		code := Run(args, &stdout, &stderr)
		if code != 2 {
			t.Fatalf("tct %s 退出码 = %d，stdout = %s", strings.Join(args, " "), code, stdout.String())
		}
		if !strings.Contains(stdout.String(), "--output 只能是 auto、text 或 json") {
			t.Fatalf("错误输出 = %s", stdout.String())
		}
	}
}

func TestOutputFlagRequiresValue(t *testing.T) {
	for _, args := range [][]string{
		{"--output"},
		{"status", "--output"},
	} {
		var stdout, stderr bytes.Buffer
		code := Run(args, &stdout, &stderr)
		if code != 2 {
			t.Fatalf("tct %s 退出码 = %d，stdout = %s", strings.Join(args, " "), code, stdout.String())
		}
	}
}
