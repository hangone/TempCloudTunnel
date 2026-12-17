package app

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/term"
)

func TestShellQuote(t *testing.T) {
	tests := map[string]string{
		"":            "''",
		"plain":       "'plain'",
		"two words":   "'two words'",
		"it's":        "'it'\"'\"'s'",
		"$(whoami)":   "'$(whoami)'",
		"a; rm -rf /": "'a; rm -rf /'",
		"line\nbreak": "'line\nbreak'",
	}
	for input, want := range tests {
		if got := shellQuote(input); got != want {
			t.Errorf("shellQuote(%q) = %q，期望 %q", input, got, want)
		}
	}
}

func TestQuoteRemoteCommand(t *testing.T) {
	got, err := quoteRemoteCommand([]string{"printf", "%s\n", "hello world"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "'printf' '%s\n' 'hello world'"; got != want {
		t.Fatalf("远程命令 = %q，期望 %q", got, want)
	}
	if _, err := quoteRemoteCommand([]string{"echo", "bad\x00value"}); err == nil {
		t.Fatal("包含 NUL 的参数应被拒绝")
	}
}

func TestCloudInstanceNameUsesFixedPrefix(t *testing.T) {
	tests := map[string]string{
		"":                  "TempCloudTunnel",
		"dev":               "TempCloudTunnel-dev",
		"TempCloudTunnel":   "TempCloudTunnel",
		"TempCloudTunnel-1": "TempCloudTunnel-1",
		"tct":               "TempCloudTunnel-tct",
	}
	for input, want := range tests {
		if got := cloudInstanceName(input); got != want {
			t.Errorf("cloudInstanceName(%q) = %q，期望 %q", input, got, want)
		}
	}
}

func TestValidateInstanceNameRejectsNamesOver128Bytes(t *testing.T) {
	if err := validateInstanceName("TempCloudTunnel-" + strings.Repeat("a", 112)); err != nil {
		t.Fatal(err)
	}
	if err := validateInstanceName("TempCloudTunnel-" + strings.Repeat("a", 113)); err == nil || err.Code != "INSTANCE_NAME_TOO_LONG" {
		t.Fatalf("超长名称错误 = %#v", err)
	}
}

func TestUpRejectsInstanceNameOver128BytesBeforeCloudAccess(t *testing.T) {
	var stdout, stderr bytes.Buffer
	exitCode := Run([]string{
		"up",
		"--name", strings.Repeat("a", 113),
		"--state-dir", t.TempDir(),
	}, &stdout, &stderr)
	if exitCode != 2 {
		t.Fatalf("退出码 = %d，期望 2；stdout = %s，stderr = %s", exitCode, stdout.String(), stderr.String())
	}
	payload := decodePayload(t, stdout.Bytes())
	if payload.OK || payload.Error == nil || payload.Error.Code != "INSTANCE_NAME_TOO_LONG" {
		t.Fatalf("错误响应 = %#v", payload)
	}
}

func TestExecWithoutCommandExitsWithTwo(t *testing.T) {
	var stdout, stderr bytes.Buffer
	exitCode := Run([]string{"exec"}, &stdout, &stderr)
	if exitCode != 2 {
		t.Fatalf("退出码 = %d，期望 2；stdout = %s，stderr = %s", exitCode, stdout.String(), stderr.String())
	}
	payload := decodePayload(t, stdout.Bytes())
	if payload.OK || payload.Error == nil || payload.Error.Code != "REMOTE_COMMAND_REQUIRED" {
		t.Fatalf("错误响应 = %#v", payload)
	}
}

func TestExecKeepsRemoteHelpAndFlags(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"exec", "--", "ls", "-h"}, "'ls' '-h'"},
		{[]string{"exec", "--", "ls", "--help"}, "'ls' '--help'"},
		{[]string{"exec", "--", "ls", "--version"}, "'ls' '--version'"},
		{[]string{"exec", "--text", "--", "systemctl", "--failed"}, "'systemctl' '--failed'"},
	}
	for _, test := range tests {
		options, helpShown, err := parseCommand(test.args[0], test.args[1:], io.Discard)
		if err != nil {
			t.Fatalf("%v: %v", test.args, err)
		}
		if helpShown {
			t.Fatalf("%v: 误显示本地帮助", test.args)
		}
		if options.RemoteCommand != test.want {
			t.Fatalf("%v: 远程命令 = %q，期望 %q", test.args, options.RemoteCommand, test.want)
		}
	}
}

func TestCommandVersionFlag(t *testing.T) {
	for _, args := range [][]string{
		{"up", "--version"},
		{"completion", "--version"},
		{"mcp", "--version"},
	} {
		var stdout, stderr bytes.Buffer
		exitCode := Run(args, &stdout, &stderr)
		if exitCode != 0 {
			t.Fatalf("tct %s 退出码 = %d，stderr = %s", strings.Join(args, " "), exitCode, stderr.String())
		}
		if got := strings.TrimSpace(stdout.String()); got != "tct "+version {
			t.Fatalf("tct %s 输出 = %q，期望 %q", strings.Join(args, " "), got, "tct "+version)
		}
	}
}

func TestExecSeparatorProtectsRemoteVersionFlag(t *testing.T) {
	options, helpShown, err := parseCommand("exec", []string{"--", "true", "--version"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if helpShown {
		t.Fatal("误显示本地帮助")
	}
	if options.RemoteCommand != "'true' '--version'" {
		t.Fatalf("远程命令 = %q", options.RemoteCommand)
	}
}

func TestExecRequiresSeparator(t *testing.T) {
	options, helpShown, err := parseCommand("exec", []string{"--text", "uname", "-a"}, io.Discard)
	if err == nil || err.Code != "ARGUMENT_INVALID" || helpShown {
		t.Fatalf("缺少分隔符时结果 = %#v，helpShown = %t", options, helpShown)
	}
}

func TestShellWithoutTTYReturnsInteractiveError(t *testing.T) {
	if term.IsTerminal(int(os.Stdin.Fd())) {
		t.Skip("测试终端本身是 TTY")
	}
	var stdout, stderr bytes.Buffer
	exitCode := Run([]string{"shell", "--state-dir", t.TempDir()}, &stdout, &stderr)
	if exitCode != 1 {
		t.Fatalf("退出码 = %d，期望 1；stdout = %s，stderr = %s", exitCode, stdout.String(), stderr.String())
	}
	payload := decodePayload(t, stdout.Bytes())
	if payload.OK || payload.Error == nil || payload.Error.Code != "INTERACTIVE_TERMINAL_REQUIRED" {
		t.Fatalf("错误响应 = %#v", payload)
	}
}

func TestVersionAndHelpListRemoteCommands(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if exitCode := Run([]string{"--version"}, &stdout, &stderr); exitCode != 0 {
		t.Fatalf("版本命令退出码 = %d", exitCode)
	}
	if got := strings.TrimSpace(stdout.String()); got != "tct "+version {
		t.Fatalf("版本输出 = %q", got)
	}

	stdout.Reset()
	stderr.Reset()
	if exitCode := Run([]string{"--help"}, &stdout, &stderr); exitCode != 0 {
		t.Fatalf("帮助命令退出码 = %d", exitCode)
	}
	for _, command := range []string{"tct shell", "tct exec"} {
		if !strings.Contains(stdout.String(), command) {
			t.Errorf("帮助缺少 %q", command)
		}
	}
}

func TestExecTextWritesOutputStreamsSeparately(t *testing.T) {
	var stdout, stderr bytes.Buffer
	result := &execResult{Stdout: "out\n", Stderr: "err\n"}
	if err := writeRemoteText(&stdout, &stderr, result); err != nil {
		t.Fatal(err)
	}
	if stdout.String() != "out\n" || stderr.String() != "err\n" {
		t.Fatalf("stdout = %q，stderr = %q", stdout.String(), stderr.String())
	}
}

func TestShellReleasesInputForPanel(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	output, remote, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	defer remote.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		forwardShellInput(ctx, reader, remote)
	}()
	if _, err := writer.WriteString("exit\r"); err != nil {
		t.Fatal(err)
	}
	if err := output.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 5)
	if _, err := io.ReadFull(output, buffer); err != nil || string(buffer) != "exit\r" {
		t.Fatalf("shell input %q, error %v", buffer, err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("shell input still active")
	}
	if _, err := writer.WriteString("r"); err != nil {
		t.Fatal(err)
	}
	if key, err := readPanelKey(reader, 100); err != nil || key != "r" {
		t.Fatalf("panel key %q, error %v", key, err)
	}
}
