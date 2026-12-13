package app

import (
	"bytes"
	"strings"
	"testing"

	"github.com/hangone/TempCloudTunnel/internal/completion"
)

func TestHelpIncludesVersionAndJSON(t *testing.T) {
	var buffer bytes.Buffer
	printHelp(&buffer)
	output := buffer.String()
	for _, want := range []string{
		"--version", "--json",
		"  tct --version\n\n入门\n",
		"停止并清理资源\n\n在终端里直接运行",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("总帮助缺少 %q：\n%s", want, output)
		}
	}
}

func TestHelpDescribesAutoOutput(t *testing.T) {
	var buffer bytes.Buffer
	printHelp(&buffer)
	output := buffer.String()
	for _, want := range []string{"在终端里直接运行时默认输出中文表格和状态面板", "写入管道或文件时默认输出 JSON", "`env` 输出 shell 脚本", "`completion` 输出补全脚本", "`guide` 和 `help` 输出说明文本"} {
		if !strings.Contains(output, want) {
			t.Errorf("帮助缺少输出说明 %q：\n%s", want, output)
		}
	}
}

func TestHelpGlobalFlagsIncludeHelpAndVersion(t *testing.T) {
	var buffer bytes.Buffer
	printHelp(&buffer)
	for _, want := range []string{"--help，-h", "--version"} {
		if !strings.Contains(buffer.String(), want) {
			t.Errorf("全局选项缺少 %q：\n%s", want, buffer.String())
		}
	}
}

func TestHelpInitMentionsCredentialsPath(t *testing.T) {
	var buffer bytes.Buffer
	printCommandHelp(&buffer, "init")
	if !strings.Contains(buffer.String(), "~/.config/tct/credentials.json") {
		t.Fatalf("init 帮助缺少默认凭据路径：\n%s", buffer.String())
	}
}

func TestHelpConfigNoDotKeyClaim(t *testing.T) {
	var buffer bytes.Buffer
	printCommandHelp(&buffer, "config")
	if strings.Contains(buffer.String(), "点号键") {
		t.Fatalf("config 帮助包含已删除的点号键描述：\n%s", buffer.String())
	}
}

func TestHelpMCPDoesNotDuplicateGlobalFlags(t *testing.T) {
	var buffer bytes.Buffer
	printCommandHelp(&buffer, "mcp")
	output := buffer.String()
	for _, name := range []string{"--config", "--state-dir", "--credentials"} {
		if count := strings.Count(output, name); count != 1 {
			t.Errorf("mcp 帮助中 %s 出现 %d 次，期望 1 次：\n%s", name, count, output)
		}
	}
}

func TestCatalogMCPMatchesImplementation(t *testing.T) {
	data := commandCatalog()
	mcpSection, ok := data["mcp"].(map[string]any)
	if !ok {
		t.Fatalf("mcp 字段类型 = %T", data["mcp"])
	}
	tools, ok := mcpSection["tools"].([]string)
	if !ok {
		t.Fatalf("mcp.tools 字段类型 = %T", mcpSection["tools"])
	}
	prompts, ok := mcpSection["prompts"].([]string)
	if !ok {
		t.Fatalf("mcp.prompts 字段类型 = %T", mcpSection["prompts"])
	}
	if got, want := strings.Join(tools, ","), strings.Join(mcpToolNames(), ","); got != want {
		t.Errorf("commands 目录的 MCP 工具与实现不一致：目录 %s，实现 %s", got, want)
	}
	if got, want := strings.Join(prompts, ","), strings.Join(mcpPromptNames(), ","); got != want {
		t.Errorf("commands 目录的 MCP 提示词与实现不一致：目录 %s，实现 %s", got, want)
	}
	if len(tools) == 0 || len(prompts) == 0 {
		t.Fatalf("MCP 目录为空：tools=%v prompts=%v", tools, prompts)
	}
}

func TestGuideMCPListsEveryTool(t *testing.T) {
	guide, ok := guideTexts["mcp"]
	if !ok {
		t.Fatal("缺少 mcp 教程")
	}
	for _, name := range mcpToolNames() {
		if !strings.Contains(guide, name) {
			t.Errorf("mcp 教程缺少工具 %s", name)
		}
	}
}

func TestCompletionSpecEnums(t *testing.T) {
	spec := completionSpec()
	commands := map[string]completion.Command{}
	for _, command := range spec.Commands {
		commands[command.Name] = command
	}
	valuesOf := func(command, flag string) []string {
		t.Helper()
		entry, ok := commands[command]
		if !ok {
			t.Fatalf("补全规格缺少命令 %s", command)
		}
		for _, specFlag := range entry.Flags {
			if specFlag.Name == flag {
				return specFlag.Values
			}
		}
		t.Fatalf("命令 %s 的补全规格缺少选项 %s", command, flag)
		return nil
	}
	if got, want := strings.Join(valuesOf("env", "shell"), ","), "sh,bash,zsh,fish,powershell,pwsh"; got != want {
		t.Errorf("env --shell 枚举 = %s，期望 %s", got, want)
	}
	if got, want := strings.Join(valuesOf("mcp", "print-config"), ","), "codex,claude,claude-code,cursor,vscode"; got != want {
		t.Errorf("mcp --print-config 枚举 = %s，期望 %s", got, want)
	}
	completionCommand, ok := commands["completion"]
	if !ok {
		t.Fatalf("补全规格缺少 completion 命令")
	}
	if got, want := strings.Join(completionCommand.Arguments, ","), "bash,zsh,fish,powershell,pwsh"; got != want {
		t.Errorf("completion 位置参数 = %s，期望 %s", got, want)
	}
	globalNames := map[string]bool{}
	for _, flag := range spec.GlobalFlags {
		globalNames[flag.Name] = true
	}
	for _, name := range []string{"help", "version"} {
		if !globalNames[name] {
			t.Errorf("全局补全缺少 --%s", name)
		}
	}
	if got := strings.Join(commands["guide"].Arguments, ","); got != "quickstart,credentials,agent,mcp,skill,troubleshooting" {
		t.Errorf("guide 位置参数 = %s", got)
	}
	if subcommands := commands["config"].Subcommands; len(subcommands) != 5 {
		t.Errorf("config 子命令数量 = %d，期望 5", len(subcommands))
	}
}

func TestCommandCatalogCloudDependencies(t *testing.T) {
	data := commandCatalog()
	commands := data["commands"].([]any)
	requiresCloud := map[string]bool{}
	arguments := map[string][]string{}
	for _, item := range commands {
		command := item.(map[string]any)
		name := command["name"].(string)
		requiresCloud[name], _ = command["requires_cloud"].(bool)
		arguments[name] = command["arguments"].([]string)
	}
	for _, name := range []string{"plan", "up", "status", "down", "terminate", "reap", "shell", "exec", "regions"} {
		if !requiresCloud[name] {
			t.Errorf("%s 的 requires_cloud = false", name)
		}
	}
	if got := strings.Join(arguments["help"], ","); got != strings.Join(sortedCommandNames(), ",") {
		t.Errorf("help 参数 = %s", got)
	}
	if len(arguments["guide"]) != 6 || len(arguments["config"]) != 5 {
		t.Errorf("guide/config 参数 = %v/%v", arguments["guide"], arguments["config"])
	}
}

func TestCompletionSpecHasEveryCommand(t *testing.T) {
	spec := completionSpec()
	got := map[string]bool{}
	for _, command := range spec.Commands {
		got[command.Name] = true
	}
	for name := range commandNames {
		if !got[name] {
			t.Errorf("补全规格缺少命令 %s", name)
		}
	}
}
