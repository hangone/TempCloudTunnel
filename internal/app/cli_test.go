package app

import (
	"bytes"
	"io"
	"path/filepath"
	"slices"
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
