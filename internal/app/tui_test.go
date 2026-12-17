package app

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hangone/TempCloudTunnel/internal/cloud"
	"golang.org/x/term"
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
	assertContains(t, stdout.String(), "INTERACTIVE_TERMINAL_REQUIRED", "tct status", "tct tui --json")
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

func testPanel(t *testing.T) *tuiPanel {
	t.Helper()
	command := isolatedTUICommand(t)
	snapshot, err := command.tuiSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	return &tuiPanel{command: command, snapshot: snapshot, output: io.Discard, width: 80, height: 24, noColor: true}
}

func TestPanelKeyNavigation(t *testing.T) {
	panel := testPanel(t)
	if err := panel.loop(strings.NewReader("\x1b[B\x1bOB\r")); err != nil || !panel.showLogs {
		t.Fatalf("选择日志：%v，选中第 %d 项", err, panel.selected)
	}
	if err := panel.loop(strings.NewReader("q\x1b[Z?")); err != nil || !panel.showHelp || panel.selected != 1 {
		t.Fatalf("返回后打开帮助：%v，选中第 %d 项", err, panel.selected)
	}
	panel.height = 10
	if err := panel.loop(strings.NewReader("\x1b[6~")); err != nil || panel.scroll == 0 {
		t.Fatalf("帮助翻页：%v，偏移 %d", err, panel.scroll)
	}
	if err := panel.loop(strings.NewReader("\x03q")); err != nil || !panel.showHelp {
		t.Fatalf("Ctrl+C 应直接退出：%v", err)
	}
}

func TestPanelCreationConfirmation(t *testing.T) {
	panel := testPanel(t)
	panel.snapshot["credentials"] = map[string]any{"configured": true}
	panel.snapshot["actions"] = tuiActions(true)
	panel.command.Options.MaxHourly = 0.07
	var output strings.Builder
	panel.output = &output
	if err := panel.loop(strings.NewReader("\r\x1b[D\x1b[D")); err != nil {
		t.Fatal(err)
	}
	assertContains(t, output.String(), "按秒计费", "0.0700 元/小时", "再次按 n", "30m")
	if panel.ttl != "30m" || panel.pending != "n" || panel.command.Options.QuickstartTTL != "" {
		t.Fatalf("时长选择 %q，待确认操作 %q", panel.ttl, panel.pending)
	}
	if err := panel.loop(strings.NewReader("\x1b")); err != nil || panel.pending != "" {
		t.Fatalf("Esc 取消：%v", err)
	}
	assertContains(t, output.String(), "已取消创建")
	if fileExists(panel.command.Paths.StateFile) {
		t.Fatal("取消后应保持空状态")
	}
}

func TestPanelIgnoresPasteAndArrowSuffix(t *testing.T) {
	panel := testPanel(t)
	panel.snapshot["actions"] = tuiActions(true, tuiAction("d", "销毁", "tct down", true))
	keys := "\x1b[200~nndd\rqi\x1b[201~\x1b[D\x1b[1;5D\x1bOC"
	if err := panel.loop(strings.NewReader(keys)); err != nil || panel.pending != "" || panel.stopping || panel.message != "" {
		t.Fatalf("粘贴和方向键触发了操作：%v %q %q", err, panel.pending, panel.message)
	}
}

func TestPanelRejectsChangedTarget(t *testing.T) {
	panel := testPanel(t)
	panel.snapshot["actions"] = tuiActions(false, tuiAction("d", "销毁", "tct down", true))
	panel.snapshot["status"] = map[string]any{"instance": instanceView{ID: "ins-old", Region: "ap-test"}}
	if err := saveMachineState(panel.command.Paths.StateFile, &machineState{InstanceID: "ins-new", Region: "ap-test"}); err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	panel.output = &output
	if err := panel.loop(strings.NewReader("dd")); err != nil {
		t.Fatal(err)
	}
	assertContains(t, output.String(), "ins-old", "ap-test", "实例记录已变更")
	state, err := loadMachineState(panel.command.Paths.StateFile)
	if err != nil || state == nil || state.InstanceID != "ins-new" {
		t.Fatalf("应保留新实例记录：%v", err)
	}
}

func TestPanelShellRejectsChangedTarget(t *testing.T) {
	command := isolatedTUICommand(t)
	command.Command, command.Options.InstanceID = "shell", "ins-test"
	command.Options.Region = "ap-test"
	resource := &fakeResource{describeErr: cloud.ErrInstanceNotFound}
	command.Resource = resource
	for _, instanceID := range []string{"ins-other", "ins-test"} {
		if err := saveMachineState(command.Paths.StateFile, &machineState{InstanceID: instanceID, Region: "ap-test"}); err != nil {
			t.Fatal(err)
		}
		instance, created, err := command.ensureInstanceForRemote(time.Second)
		if err == nil || instance != nil || created || len(resource.createRequests) > 0 {
			t.Fatalf("目标 %s 已变更，期望退出操作，实际 created=%v err=%v", instanceID, created, err)
		}
	}
}

func TestPanelShellReusesSelectedInstance(t *testing.T) {
	command := isolatedTUICommand(t)
	command.Command, command.Options.InstanceID = "shell", "ins-test"
	command.Options.Region = "ap-test"
	command.Resource = &fakeResource{described: []*cloud.RemoteInstance{{
		ID:            "ins-test",
		State:         "RUNNING",
		RestrictState: "NORMAL",
		IP:            "203.0.113.10",
	}}}
	if err := saveMachineState(command.Paths.StateFile, &machineState{
		InstanceID: "ins-test",
		Region:     "ap-test",
	}); err != nil {
		t.Fatal(err)
	}
	instance, created, err := command.ensureInstanceForRemote(2 * time.Second)
	if err != nil {
		t.Fatalf("复用选中实例失败：%v", err)
	}
	if created || instance == nil || instance.InstanceID != "ins-test" || instance.IP != "203.0.113.10" {
		t.Fatalf("复用结果 instance=%#v created=%v", instance, created)
	}
	if len(command.Resource.(*fakeResource).createRequests) != 0 {
		t.Fatal("复用选中实例时创建了新实例")
	}
}

func TestPanelInspectPauseAndResumeLocalProxy(t *testing.T) {
	command := isolatedTUICommand(t)
	if err := saveMachineState(command.Paths.StateFile, &machineState{
		InstanceID: "ins-tui",
		Region:     "ap-test",
		IP:         "203.0.113.10",
		ListenHost: "127.0.0.1",
		ListenPort: 1080,
	}); err != nil {
		t.Fatal(err)
	}
	var launched launchOptions
	command.launchProxyHook = func(options launchOptions) (proxyState, error) {
		launched = options
		return proxyState{State: "running", ListenHost: options.ListenHost, ListenPort: options.ListenPort}, nil
	}
	var output strings.Builder
	panel := &tuiPanel{
		command: command,
		snapshot: map[string]any{
			"status": map[string]any{
				"instance": instanceView{ID: "ins-tui", Region: "ap-test"},
			},
			"credentials": map[string]any{"configured": false},
		},
		output:  &output,
		width:   80,
		height:  24,
		noColor: true,
	}
	if err := panel.inspect("x"); err != nil {
		t.Fatalf("暂停本地代理失败：%v", err)
	}
	assertContains(t, output.String(), "本地代理已暂停")
	if info, err := inspectProxy(command.Paths.ProxyStatus); err != nil || info.State != "stopped" {
		t.Fatalf("暂停后的代理状态 = %#v，错误 = %v", info, err)
	}
	if err := panel.inspect("u"); err != nil {
		t.Fatalf("恢复本地代理失败：%v", err)
	}
	assertContains(t, output.String(), "本地代理已恢复")
	if launched.State == nil || launched.State.InstanceID != "ins-tui" || launched.State.IP != "203.0.113.10" {
		t.Fatalf("恢复代理启动参数 = %#v", launched)
	}
}

func TestPanelFrameFitsTerminal(t *testing.T) {
	panel := testPanel(t)
	panel.snapshot["ready"] = true
	panel.snapshot["status"] = map[string]any{
		"instance":  instanceView{ID: "ins-test", IP: "192.0.2.1", Region: "ap-test", Zone: "ap-test-1"},
		"socks_url": testSOCKSURL, "expires_at": "2030-01-02T01:02:03Z", "watchdog": map[string]any{"enabled": true},
	}
	panel.snapshot["actions"] = tuiActions(false, tuiAction("c", "检查出口", "tct check", true), tuiAction("s", "打开远端 shell", "tct shell", true), tuiAction("d", "销毁", "tct down", true))
	panel.snapshot["credentials"] = map[string]any{"configured": true}
	for _, size := range [][2]int{{80, 24}, {56, 15}, {40, 10}, {24, 6}, {22, 5}} {
		panel.width, panel.height = size[0], size[1]
		var output strings.Builder
		panel.output = &output
		panel.render("检查结果" + strings.Repeat("较长的中文", 50) + "\x1b[2J")
		frame := output.String()
		assertContains(t, frame, "q 退出", "> c")
		if size[0] == 80 {
			assertContains(t, frame, testSOCKSURL, "自动回收", "ins-test", "192.0.2.1")
		}
		rows := strings.Split(frame, "\r\n")
		if len(rows) > panel.height || strings.Contains(frame, "\x1b[2J") {
			t.Fatalf("窗口 %v 输出 %q", size, frame)
		}
		for _, row := range rows {
			plain := strings.NewReplacer("\x1b[H", "", "\x1b[K", "", "\x1b[J", "").Replace(row)
			if displayWidth(plain) >= panel.width {
				t.Errorf("窗口 %v 行溢出 %q", size, plain)
			}
		}
	}
}

func TestPanelLogWindow(t *testing.T) {
	panel := testPanel(t)
	panel.width, panel.height = 40, 8
	var log strings.Builder
	for index := 1; index <= 110; index++ {
		fmt.Fprintf(&log, "第 %d 行\x1b[2J\r\n", index)
	}
	if err := os.WriteFile(panel.command.Paths.ProxyLog, []byte(log.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := panel.loop(strings.NewReader("l")); err != nil || panel.scroll != 94 || len(panel.logs) != 100 {
		t.Fatalf("日志末页：%v 偏移 %d 行数 %d", err, panel.scroll, len(panel.logs))
	}
	if err := panel.loop(strings.NewReader("\x1b[H")); err != nil || panel.scroll != 0 || strings.Contains(panel.logs[0], "\x1b") {
		t.Fatalf("日志首页：%v 偏移 %d", err, panel.scroll)
	}
	assertContains(t, panel.logs[0], "第 11 行")
	if err := panel.loop(strings.NewReader("\x1b[6~")); err != nil || panel.scroll != panel.pageSize() {
		t.Fatalf("日志翻页：%v 偏移 %d", err, panel.scroll)
	}
	if err := panel.loop(strings.NewReader("r")); err != nil || panel.scroll != 94 {
		t.Fatalf("刷新日志：%v 偏移 %d", err, panel.scroll)
	}
	if rows := wrapPanelRows([]string{"出口地址 192.0.2.1"}, 8); len(rows) != 3 || rows[0] != "出口地址" {
		t.Fatalf("中文换行结果 %q", rows)
	}
}

func TestPanelProgressStages(t *testing.T) {
	panel := testPanel(t)
	var output strings.Builder
	panel.state, panel.output = &term.State{}, &output
	child := *panel.command
	result, err := panel.runTask(&child, "开始", false, func() (any, error) {
		child.progress("检查环境")
		child.progress("检查出口")
		return "完成", nil
	})
	if err != nil || result != "完成" || child.Context != nil || child.Progress != nil || panel.busy != "" {
		t.Fatalf("任务结果 %v，错误 %v", result, err)
	}
	assertContains(t, output.String(), "开始", "检查环境", "检查出口")
}

func TestPanelExitSummary(t *testing.T) {
	check := textFields{"exit_ip": "192.0.2.1", "duration_ms": 123, "status_code": 200}
	assertContains(t, exitSummary(check), "192.0.2.1", "123 ms")
	check["status_code"] = 503
	assertContains(t, exitSummary(check), "按 c 重试")
	assertContains(t, exitSummary(textFields{"error": "请求超时"}), "按 c 重试", "请求超时")
}

func TestPanelPriceToConfirmation(t *testing.T) {
	panel := testPanel(t)
	panel.width, panel.height = 40, 10
	panel.snapshot["credentials"] = map[string]any{"configured": true}
	panel.snapshot["actions"] = tuiActions(true)
	panel.command.Scan = &fakeScanner{candidates: map[string][]cloud.Candidate{
		"ap-test": {{Region: "ap-test", InstanceType: "small", Hourly: 0.04}},
	}}
	var output strings.Builder
	panel.output = &output
	if err := panel.loop(strings.NewReader("prn\x1b[D\x1b[D")); err != nil {
		t.Fatal(err)
	}
	assertContains(t, output.String(), "可售机型和价格", "0.0400 元/小时", "[2h]", "0.0800 元", "[30m]", "0.0200 元", "再次按 n 创建")
	assertNotContains(t, output.String(), "运行 tct up")
	if panel.pending != "n" || panel.report != "" || fileExists(panel.command.Paths.StateFile) {
		t.Fatal("查价后应停在确认页")
	}
}

func TestPanelDiagnosisAndRefresh(t *testing.T) {
	panel := testPanel(t)
	panel.width, panel.height = 40, 10
	var output strings.Builder
	panel.output = &output
	panel.refresh("", false)
	assertContains(t, output.String(), "> i")
	if err := panel.loop(strings.NewReader("j\r\x1b[Frqr")); err != nil {
		t.Fatal(err)
	}
	assertContains(t, output.String(), "环境诊断", "腾讯云凭据", "状态已刷新")
	if panel.report != "" || panel.menu()[panel.selected].key != "v" {
		t.Fatal("刷新后应保留选中的诊断操作")
	}
}

func TestPanelRequiresVisibleConfirmation(t *testing.T) {
	for _, key := range []string{"n", "d"} {
		panel := testPanel(t)
		panel.snapshot["actions"] = tuiActions(true, tuiAction("d", "销毁", "tct down", true))
		panel.snapshot["status"] = map[string]any{"instance": instanceView{ID: "ins-target", Region: "ap-test"}}
		panel.width, panel.height = 40, 5
		var output strings.Builder
		panel.output = &output
		if err := panel.loop(strings.NewReader(key + key)); err != nil {
			t.Fatal(err)
		}
		assertContains(t, output.String(), "请放大窗口", "已取消")
		assertNotContains(t, output.String(), "再次按", "失败")
	}
}

func TestPanelHandoff(t *testing.T) {
	panel := testPanel(t)
	panel.command.Options.StateDir = "example dir"
	panel.snapshot["ready"] = true
	panel.snapshot["status"] = map[string]any{
		"instance": instanceView{ID: "ins-test"}, "socks_url": testSOCKSURL,
		"expires_at": time.Now().Add(time.Hour).Format(time.RFC3339), "watchdog": map[string]any{"enabled": true},
	}
	var output strings.Builder
	panel.output = &output
	panel.printHandoff()
	assertContains(t, output.String(), testSOCKSURL, `eval "$(tct --state-dir 'example dir' env)"`, "到期时间", "tct --state-dir 'example dir' down")
	assertNotContains(t, output.String(), "\x1b", "手动回收")
	output.Reset()
	panel.snapshot["ready"] = false
	panel.printHandoff()
	assertContains(t, output.String(), "ins-test", " down")
	assertNotContains(t, output.String(), "eval", testSOCKSURL)
}
