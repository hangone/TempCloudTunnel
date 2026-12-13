package app

import (
	"bytes"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func isolatedTUICommand(t *testing.T) *commandContext {
	t.Helper()
	root := isolateCredentials(t)
	t.Setenv("HOME", root)
	t.Setenv("TCT_CONFIG", filepath.Join(root, "config.json"))
	t.Setenv("TCT_CRED", filepath.Join(root, "missing-credentials.json"))
	filePaths, err := resolvePaths(root)
	if err != nil {
		t.Fatal(err)
	}
	return &commandContext{Command: "tui", Options: defaultOptions(), Paths: filePaths, CredentialError: "未找到可用的腾讯云凭据"}
}

func TestTUISnapshotWithoutInstance(t *testing.T) {
	snapshot, err := isolatedTUICommand(t).tuiSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	_, ok := snapshot["status"].(map[string]any)
	if !ok || snapshot["ready"] != false || len(asSlice(snapshot["hints"])) == 0 || len(asSlice(snapshot["actions"])) != 7 {
		t.Fatalf("空实例快照 = %+v", snapshot)
	}
}

func TestTUIJSONRunsWithoutCloud(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	data := runIsolated(t, "tui", "--json").Data.(map[string]any)
	for _, key := range []string{"ready", "hints", "actions", "status", "config_path", "state_dir", "credentials"} {
		if _, exists := data[key]; !exists {
			t.Fatalf("快照缺少字段 %s", key)
		}
	}
}

func TestTUIWithoutTerminalReturnsInteractiveError(t *testing.T) {
	t.Setenv("TCT_STATE_DIR", isolatedTUICommand(t).Paths.StateDir)
	var stdout bytes.Buffer
	if code := Run([]string{"tui", "--text"}, &stdout, io.Discard); code != 1 {
		t.Fatalf("退出码 = %d，stdout = %s", code, stdout.String())
	}
	assertContains(t, stdout.String(), "INTERACTIVE_TERMINAL_REQUIRED")
}

func TestRenderTUISnapshotText(t *testing.T) {
	snapshot, err := isolatedTUICommand(t).tuiSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	output := renderTextForTest(t, "tui", snapshot)
	assertContains(t, output, "面板状态", "未就绪", "还没有实例", testSOCKSURL, "刷新状态", "当前不可用")
}

func TestTUIKeySequence(t *testing.T) {
	command := isolatedTUICommand(t)
	lock, err := acquireStateLock(command.Paths.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	for _, key := range []string{"n", "d"} {
		var output strings.Builder
		panel := tuiPanel{command: command, output: &output, snapshot: map[string]any{"actions": []any{tuiAction(key, "", "", true)}}}
		keys := "L" + key + "q" + key + "q" + key + strings.ToUpper(key) + "q"
		if err := panel.loop(strings.NewReader(keys)); err != nil {
			t.Fatal(err)
		}
		assertContains(t, output.String(), "暂无日志", "再次按 "+key, "已取消", "失败：状态目录正在被另一个")
		if panel.pending != "" || panel.showLogs || command.Command != "tui" || command.Options.Confirm || command.Options.QuickstartYes {
			t.Fatalf("按键 %q 后面板状态异常", keys)
		}
	}
}

func TestTUIFlagParsingWithSubcommands(t *testing.T) {
	t.Setenv("TCT_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	options, shown, err := parseCommand("config", []string{"get", "region", "--output", "text"}, io.Discard)
	if err != nil || shown || options.OutputMode != "text" || !slices.Equal(options.SubcommandArgs, []string{"get", "region"}) {
		t.Fatalf("解析结果 shown=%v mode=%q args=%v err=%v", shown, options.OutputMode, options.SubcommandArgs, err)
	}
}
