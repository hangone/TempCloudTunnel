package app

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/hangone/TempCloudTunnel/internal/completion"
)

func TestHelpScreenSize(t *testing.T) {
	for _, columns := range []int{40, 80} {
		t.Run(strconv.Itoa(columns), func(t *testing.T) {
			t.Setenv("COLUMNS", strconv.Itoa(columns))
			checkHelpLayout(t, columns)
		})
	}
}

func checkHelpLayout(t *testing.T, width int) {
	t.Helper()
	check := func(page, text string, maxRows int) {
		t.Helper()
		lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
		if maxRows > 0 && len(lines) > maxRows {
			t.Errorf("%s 占 %d 行，目标为 %d 行以内", page, len(lines), maxRows)
		}
		for _, line := range lines {
			columns := displayWidth(line)
			if columns > width {
				t.Errorf("%s 占 %d 列：%s", page, columns, line)
			}
			if strings.ContainsAny(line, "\t\x1b") || line != strings.TrimRight(line, " ") {
				t.Errorf("%s 输出应为纯文本，行尾留白应为零：%q", page, line)
			}
		}
	}
	var buffer bytes.Buffer
	printWelcome(&buffer)
	check("welcome", buffer.String(), 20)
	buffer.Reset()
	printHelp(&buffer)
	helpRows := 24
	if width == 40 {
		helpRows = 36
	}
	check("help", buffer.String(), helpRows)
	for _, spec := range commandSpecs {
		buffer.Reset()
		printCommandHelp(&buffer, spec.Name)
		check(spec.Name, buffer.String(), 0)
		for _, sub := range subcommandSpecs[spec.Name] {
			buffer.Reset()
			printSubcommandHelp(&buffer, &spec, sub.Name)
			check(sub.Usage, buffer.String(), 0)
		}
	}
	buffer.Reset()
	runGuide(commandOptions{}, &buffer)
	check("guide", buffer.String(), 24)
	for _, topic := range guideTopics() {
		buffer.Reset()
		runGuide(commandOptions{SubcommandArgs: []string{topic}}, &buffer)
		check("guide "+topic, buffer.String(), 24)
	}
}

func TestHelpCoversRegistry(t *testing.T) {
	var overview bytes.Buffer
	printHelp(&overview)
	for _, spec := range commandSpecs {
		if !strings.Contains(overview.String(), "tct "+spec.Name) {
			t.Errorf("总帮助缺少 tct %s", spec.Name)
		}
		var page bytes.Buffer
		printCommandHelp(&page, spec.Name)
		for _, flags := range [][]flagSpec{spec.Flags, globalFlags} {
			for _, flag := range flags {
				if !strings.Contains(page.String(), "--"+flag.Name) {
					t.Errorf("%s 帮助缺少 --%s", spec.Name, flag.Name)
				}
			}
		}
	}
}

func TestGuideNavigation(t *testing.T) {
	var index, intro bytes.Buffer
	printCommandHelp(&index, "guide")
	if runGuide(commandOptions{}, &intro) != 0 || intro.String() != guideTexts["quickstart"] {
		t.Fatal("默认教程应显示快速开始")
	}
	for _, topic := range guideTopics() {
		if !strings.Contains(index.String(), "tct guide "+topic) || !strings.Contains(intro.String(), "tct guide "+topic) {
			t.Errorf("教程目录应列出 %s", topic)
		}
		var page bytes.Buffer
		options := commandOptions{SubcommandArgs: []string{topic}}
		if runGuide(options, &page) != 0 || !strings.Contains(page.String(), "tct help guide") {
			t.Errorf("%s 教程应提供返回目录的命令", topic)
		}
		plain := page.String()
		page.Reset()
		options.JSON = true
		var result struct {
			OK   bool
			Data struct{ Topic, Content string }
		}
		if runGuide(options, &page) != 0 || json.Unmarshal(page.Bytes(), &result) != nil {
			t.Fatalf("%s 教程应输出有效 JSON", topic)
		}
		if !result.OK || result.Data.Topic != topic || result.Data.Content != guideTexts[topic] {
			t.Errorf("%s 教程 JSON 应包含主题和原文", topic)
		}
		if result.Data.Content != plain {
			t.Errorf("%s 教程 JSON 和文本应逐字相同", topic)
		}
	}
}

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
	if got, want := strings.Join(valuesOf("skill", "client"), ","), "codex,claude,agents"; got != want {
		t.Errorf("skill --client 枚举 = %s，期望 %s", got, want)
	}
	skillInstall, ok := subcommandByName(commands["skill"].Subcommands, "install")
	if !ok {
		t.Fatalf("补全规格缺少 skill install 子命令")
	}
	installClientValues := ""
	for _, specFlag := range skillInstall.Flags {
		if specFlag.Name == "client" {
			installClientValues = strings.Join(specFlag.Values, ",")
		}
	}
	if installClientValues != "codex,claude,agents" {
		t.Errorf("skill install --client 枚举 = %s，期望 codex,claude,agents", installClientValues)
	}
	globalNames := map[string]bool{}
	helpShort := ""
	for _, flag := range spec.GlobalFlags {
		globalNames[flag.Name] = true
		if flag.Name == "help" {
			helpShort = flag.Short
		}
	}
	for _, name := range []string{"help", "version"} {
		if !globalNames[name] {
			t.Errorf("全局补全缺少 --%s", name)
		}
	}
	if helpShort != "h" {
		t.Errorf("全局补全 help 短选项 = %q，期望 h", helpShort)
	}
	if got := strings.Join(commands["guide"].Arguments, ","); got != "quickstart,credentials,agent,mcp,skill,troubleshooting" {
		t.Errorf("guide 位置参数 = %s", got)
	}
	if subcommands := commands["config"].Subcommands; len(subcommands) != 5 {
		t.Errorf("config 子命令数量 = %d，期望 5", len(subcommands))
	}
}

func subcommandByName(subcommands []completion.Command, name string) (completion.Command, bool) {
	for _, subcommand := range subcommands {
		if subcommand.Name == name {
			return subcommand, true
		}
	}
	return completion.Command{}, false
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

func TestCommandCatalogFlagSchema(t *testing.T) {
	data := commandCatalog()
	hasHelpShort := false
	for _, item := range data["global_flags"].([]any) {
		flag := item.(map[string]any)
		if description, _ := flag["description"].(string); description == "" {
			t.Errorf("全局选项 %s 缺少 description", flag["name"])
		}
		if flag["name"] == "help" && flag["short"] == "h" {
			hasHelpShort = true
		}
	}
	if !hasHelpShort {
		t.Error("全局选项 help 缺少短选项 h")
	}
	hasSubcommandFlags := false
	for name, items := range data["subcommands"].(map[string]any) {
		for _, item := range items.([]any) {
			entry := item.(map[string]any)
			flags, ok := entry["flags"].([]any)
			if !ok {
				continue
			}
			hasSubcommandFlags = hasSubcommandFlags || len(flags) > 0
			for _, raw := range flags {
				flag := raw.(map[string]any)
				for _, key := range []string{"name", "value", "default", "description"} {
					if _, exists := flag[key]; !exists {
						t.Errorf("子命令 %s %s 的选项缺少字段 %s", name, entry["name"], key)
					}
				}
			}
		}
	}
	if !hasSubcommandFlags {
		t.Error("子命令目录缺少 flags 字段")
	}
}

func TestCompletionSkipsGlobalFlagsForProtocolCommands(t *testing.T) {
	spec := completionSpec()
	for _, command := range spec.Commands {
		if command.Name != "mcp" && command.Name != "completion" {
			continue
		}
		if !command.SkipGlobalFlags {
			t.Errorf("%s 应跳过全局选项补全", command.Name)
		}
		for _, flag := range command.Flags {
			if flag.Name == "output" {
				t.Errorf("%s 补全不应包含 --output", command.Name)
			}
		}
	}
	for _, flag := range spec.GlobalFlags {
		if flag.Name == "output" {
			if got, want := strings.Join(flag.Values, ","), "auto,json,text"; got != want {
				t.Errorf("--output 枚举 = %s，期望 %s", got, want)
			}
			return
		}
	}
	t.Error("全局补全缺少 --output")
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
