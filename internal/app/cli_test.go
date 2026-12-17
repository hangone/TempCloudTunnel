package app

import (
	"bytes"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCLIRequestPriority(t *testing.T) {
	t.Setenv("TCT_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	for _, args := range [][]string{
		{"--text", "skill", "--client=codex", "--version", "path", "-h"},
		{"skill", "--help", "--dest", "folder", "path", "--", "--version"},
		{"skill", "--client", "--help", "path"},
	} {
		var got, want bytes.Buffer
		printCommandHelpFor(&want, "skill", "path")
		if code := Run(args, &got, io.Discard); code != 0 || got.String() != want.String() {
			t.Errorf("%q 退出码 %d，期望 skill path 帮助，实际 %s", args, code, got.String())
		}
	}
}

func TestCLITypoHints(t *testing.T) {
	t.Setenv("TCT_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	for _, example := range []struct {
		args []string
		hint string
	}{
		{[]string{"statsu"}, "tct help status"},
		{[]string{"help", "quikstart"}, "tct help quickstart"},
		{[]string{"up", "--ttll", "1h"}, "你想用 --ttl"},
		{[]string{"up", "--ttl"}, "请在 --ttl 后填写参数值"},
		{[]string{"status", "--hepl"}, "你想用 --help"},
		{[]string{"logs", "--lines", "foo"}, "--lines=200"},
		{[]string{"check", "--timeout", "later"}, "--timeout=30s"},
	} {
		var output bytes.Buffer
		code := Run(append([]string{"--text"}, example.args...), &output, io.Discard)
		if code != 2 || !strings.Contains(output.String(), example.hint) {
			t.Fatalf("%q 返回 %d，输出 %q", example.args, code, output.String())
		}
	}
}

func TestQuickstartPreviewKeepsLimits(t *testing.T) {
	data := runIsolated(t, "quickstart", "--ttl", "30m", "--max-hourly", "0.08", "--json").Data.(map[string]any)
	next := data["next_command"].(string)
	assertContains(t, next, "tct quickstart", "--ttl 30m", "--max-hourly 0.08", "--yes")
}

func TestCLISubcommandArguments(t *testing.T) {
	t.Setenv("TCT_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	args := []string{"--output", "text", "set", "region", "--state-dir=dir", "--json", "--", "--help"}
	original := slices.Clone(args)
	options, shown, err := parseCommand("config", args, io.Discard)
	if err != nil || shown || options.OutputMode != "json" || options.StateDir != "dir" {
		t.Fatalf("解析结果 err=%v help=%t mode=%q state=%q", err, shown, options.OutputMode, options.StateDir)
	}
	if !slices.Equal(options.SubcommandArgs, []string{"set", "region", "--", "--help"}) || !slices.Equal(args, original) {
		t.Fatalf("位置参数 %q，原始参数 %q", options.SubcommandArgs, args)
	}
}

func TestUpDefaultsToOpenSSHSource(t *testing.T) {
	t.Setenv("TCT_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	options, shown, err := parseCommand("up", nil, io.Discard)
	if err != nil || shown || options.SSHSource != defaultSSHSource {
		t.Fatalf("解析结果 err=%v help=%t source=%q", err, shown, options.SSHSource)
	}
	source, resolveErr := resolveSourceIP(t.Context(), "")
	if resolveErr != nil || source != defaultSSHSource {
		t.Fatalf("空来源解析 = %q, %v", source, resolveErr)
	}
}

func TestCLIConfigNegativeValues(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TCT_CONFIG", filepath.Join(root, "config.json"))
	t.Setenv("TCT_STATE_DIR", filepath.Join(root, "state"))
	for _, example := range []struct{ key, value string }{
		{"max_hourly", "-1"}, {"max_hourly", "-.05"}, {"bandwidth_mbps", "-1"},
		{"listen_port", "-1"}, {"ttl", "-30m"},
	} {
		var output bytes.Buffer
		args := []string{"config", "set", example.key, example.value, "--json"}
		code := Run(args, &output, io.Discard)
		result := decodePayload(t, output.Bytes())
		if code != 2 || result.Error == nil || result.Error.Code != "CONFIG_VALUE_INVALID" {
			t.Errorf("%q returned %d, %s", args, code, output.String())
		}
	}
	_, _, err := parseCommand("config", []string{"set", "max_hourly", "--typo"}, io.Discard)
	if err == nil || err.Code != "ARGUMENT_INVALID" {
		t.Errorf("expected flag error, got %v", err)
	}
}

func TestCLIListenPort(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TCT_CONFIG", filepath.Join(root, "config.json"))
	t.Setenv("TCT_STATE_DIR", filepath.Join(root, "state"))
	options, _, err := parseCommand("env", nil, io.Discard)
	if err != nil || options.ListenPort != defaultListenPort {
		t.Fatalf("default port = %d, err = %v", options.ListenPort, err)
	}
	if code := Run([]string{"config", "set", "listen_port", "9091"}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("config set returned %d", code)
	}
	for _, command := range []string{"env", "doctor", "check", "restart", "up"} {
		for _, args := range [][]string{{"--listen-port", "0"}, {"--listen-port=0"}} {
			_, _, err := parseCommand(command, args, io.Discard)
			if err == nil || err.Code != "LISTEN_PORT_INVALID" || err.ExitCode != 2 {
				t.Errorf("%s %q expected LISTEN_PORT_INVALID, got %v", command, args, err)
			}
		}
		for _, example := range []struct {
			args []string
			port int
		}{{nil, 9091}, {[]string{"--listen-port=8080"}, 8080}} {
			options, _, err := parseCommand(command, example.args, io.Discard)
			if err != nil || options.ListenPort != example.port {
				t.Errorf("%s %q port = %d, err = %v", command, example.args, options.ListenPort, err)
			}
		}
	}
}

func BenchmarkCLIParse(bench *testing.B) {
	bench.Setenv("TCT_CONFIG", filepath.Join(bench.TempDir(), "config.json"))
	for _, args := range [][]string{
		{"status"},
		{"logs", "--json"},
		{"config", "get", "region", "--output", "json"},
		{"up", "--region", "ap-test", "--ttl", "2h", "--dry-run"},
	} {
		bench.Run(args[0], func(bench *testing.B) {
			bench.ReportAllocs()
			for bench.Loop() {
				if _, shown, err := parseCommand(args[0], args[1:], io.Discard); err != nil || shown {
					bench.Fatalf("%q err=%v help=%t", args, err, shown)
				}
			}
		})
	}
}
