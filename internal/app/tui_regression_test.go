package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/term"
)

type oneByteReader struct{ data []byte }

func (reader *oneByteReader) Read(buffer []byte) (int, error) {
	if len(reader.data) == 0 {
		return 0, io.EOF
	}
	buffer[0] = reader.data[0]
	reader.data = reader.data[1:]
	return 1, nil
}

func TestReadPanelKeySplitsSequences(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"\x1b[B", "down"},
		{"\x1b[1;5D", "left"},
		{"\x1bOB", "down"},
		{"\x1b]0;title\x07", "ignore"},
		{"\x1b]0;title\x1b\\", "ignore"},
		{"\x1bP1$r\x1b\\", "ignore"},
		{"\x1b[200~n\x1b[B\x1b[201~", "ignore"},
		{"\x1b", "esc"},
	}
	for _, test := range cases {
		reader := &oneByteReader{data: []byte(test.input)}
		got, err := readPanelKey(reader, 5)
		if err != nil || got != test.want {
			t.Errorf("输入 %q 解析为 %q，错误 %v，期望 %q", test.input, got, err, test.want)
		}
	}
	long := "\x1b[" + strings.Repeat("1;", panelSequenceLimit) + "Dq"
	reader := &oneByteReader{data: []byte(long)}
	if got, err := readPanelKey(reader, 5); err != nil || got != "ignore" {
		t.Fatalf("超长 CSI 解析为 %q，错误 %v", got, err)
	}
	if got, err := readPanelKey(reader, 5); err != nil || got != "q" {
		t.Fatalf("超长 CSI 后的按键解析为 %q，错误 %v", got, err)
	}
}

func TestPanelSignalsRestoreTerminalOnce(t *testing.T) {
	panel := testPanel(t)
	panel.input = -1
	panel.state = &term.State{}
	var output strings.Builder
	panel.output = &output
	signals := make(chan os.Signal, 1)
	signals <- os.Interrupt
	panel.signals = signals
	if err := panel.loop(strings.NewReader("")); !errors.Is(err, errTUIInterrupted) {
		t.Fatalf("信号退出错误 = %v", err)
	}
	panel.close()
	panel.close()
	if panel.state != nil {
		t.Fatal("关闭后终端状态应清空")
	}
	if count := strings.Count(output.String(), "\x1b[?1049l"); count != 1 {
		t.Fatalf("终端恢复序列出现 %d 次", count)
	}
}

func TestPanelTaskCancelsOnSignal(t *testing.T) {
	panel := testPanel(t)
	panel.input = -1
	panel.state = &term.State{}
	panel.output = io.Discard
	signals := make(chan os.Signal, 1)
	panel.signals = signals
	child := *panel.command
	started := make(chan struct{})
	canceled := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := panel.runTask(&child, "处理中", true, func() (any, error) {
			close(started)
			<-child.Context.Done()
			close(canceled)
			return nil, child.Context.Err()
		})
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("任务没有开始")
	}
	signals <- os.Interrupt
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("信号取消返回 %v，期望 context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("信号没有取消任务")
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("任务上下文没有被取消")
	}
	if !panel.stopping {
		t.Fatal("信号应标记面板退出")
	}
}

func TestPanelRunTaskProgressDoesNotBlock(t *testing.T) {
	panel := testPanel(t)
	panel.input = -1
	panel.state = &term.State{}
	panel.output = io.Discard
	child := *panel.command
	done := make(chan error, 1)
	go func() {
		_, err := panel.runTask(&child, "批量", false, func() (any, error) {
			for index := 0; index < 1000; index++ {
				child.progress("推进")
			}
			return "完成", nil
		})
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("任务返回错误：%v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("进度发送阻塞了任务")
	}
}

func TestSanitizeSnapshotRemovesControlSequences(t *testing.T) {
	input := map[string]any{
		"text":   "a\x1b[31mb\r\nc\x07",
		"nested": map[string]any{"value": "x\x1b[2Jy"},
		"list":   []any{map[string]any{"key": "z\x00"}},
		"struct": instanceView{ID: "ins\x1b[2J"},
		"number": 3,
	}
	got, ok := sanitizeSnapshot(input).(map[string]any)
	if !ok {
		t.Fatalf("清洗结果类型 = %T", sanitizeSnapshot(input))
	}
	if got["text"] != "ab\nc" {
		t.Errorf("text 清洗为 %q", got["text"])
	}
	nested, _ := got["nested"].(map[string]any)
	if nested["value"] != "xy" {
		t.Errorf("nested.value 清洗为 %q", nested["value"])
	}
	list, _ := got["list"].([]any)
	item, _ := list[0].(map[string]any)
	if item["key"] != "z" {
		t.Errorf("list[0].key 清洗为 %q", item["key"])
	}
	view, _ := got["struct"].(map[string]any)
	if view["id"] != "ins" {
		t.Errorf("struct.id 清洗为 %q", view["id"])
	}
	if got["number"] != 3 {
		t.Errorf("number = %v", got["number"])
	}
}

func TestTUIJSONSnapshotHasNoControlCharacters(t *testing.T) {
	command := isolatedTUICommand(t)
	snapshot, err := command.tuiSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	if code := renderSuccessJSON(&buffer, "tui", snapshot); code != 0 {
		t.Fatalf("JSON 渲染退出码 = %d", code)
	}
	if strings.Contains(buffer.String(), "\x1b") {
		t.Fatalf("TUI 快照包含控制序列：%q", buffer.String())
	}
}

func TestPanelTinyWindowProtection(t *testing.T) {
	panel := testPanel(t)
	panel.width, panel.height = 10, 3
	var output strings.Builder
	panel.output = &output
	panel.render("")
	if !strings.Contains(output.String(), "放大窗") {
		t.Fatalf("小窗口没有提示：%q", output.String())
	}
	rows := strings.Split(output.String(), "\r\n")
	if len(rows) > panel.height {
		t.Fatalf("小窗口输出 %d 行，超过 %d 行", len(rows), panel.height)
	}
	if err := panel.handleKey("r"); err != nil || panel.busy != "" {
		t.Fatalf("小窗口按键应被忽略：%v", err)
	}
}
