package completion

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func sampleSpec() Spec {
	return Spec{
		Name:        "tct",
		Description: "腾讯云抢占式实例代理工具",
		GlobalFlags: []Flag{
			{Name: "region", Short: "r", Description: "指定地域", TakesValue: true, Values: []string{"ap-guangzhou", "ap-shanghai"}},
			{Name: "text", Description: "输出简洁文本"},
		},
		Commands: []Command{
			{
				Name:        "up",
				Description: "创建实例并启动代理",
				Flags: []Flag{
					{Name: "zone", Short: "z", Description: "指定可用区", TakesValue: true},
					{Name: "force", Description: "强制重建"},
				},
				Subcommands: []Command{
					{Name: "check", Description: "仅做检查"},
				},
			},
			{
				Name:        "status",
				Description: "显示当前状态",
				Flags: []Flag{
					{Name: "json", Description: "输出 JSON"},
				},
			},
			{
				Name:        "exec",
				Description: "执行远程命令",
				Flags: []Flag{
					{Name: "stream", Description: "实时转发输出"},
					{Name: "timeout", Description: "超时", TakesValue: true},
				},
			},
			{
				Name:        "completion",
				Description: "生成补全脚本",
				Arguments:   []string{"bash", "zsh", "fish", "powershell"},
			},
		},
	}
}

func trickySpec() Spec {
	return Spec{
		Name:        "tct",
		Description: "描述含 '单引号' \"双引号\" \\ 反斜杠 $HOME 美元符号",
		GlobalFlags: []Flag{
			{
				Name:        "region",
				Short:       "r",
				Description: "it's a \"quoted\" \\ path $HOME",
				TakesValue:  true,
				Values:      []string{"ap-guangzhou", "a'b"},
			},
		},
		Commands: []Command{
			{
				Name:        "up",
				Description: "it's \"quoted\" \\ $HOME",
			},
		},
	}
}

func TestGenerateIncludesCoreContent(t *testing.T) {
	spec := sampleSpec()
	enums := []string{"ap-guangzhou", "ap-shanghai"}
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		t.Run(shell, func(t *testing.T) {
			script, err := Generate(shell, spec)
			if err != nil {
				t.Fatalf("Generate(%q) 返回错误：%v", shell, err)
			}
			if !strings.HasSuffix(script, "\n") {
				t.Fatalf("脚本没有以换行结尾")
			}
			checks := []string{"tct", "up", "status", "check", "--region", "--text", "--zone", "--force", "--json"}
			if shell == "fish" {
				checks = []string{"tct", "up", "status", "check", "-l 'region'", "-l 'text'", "-l 'zone'", "-l 'force'", "-l 'json'"}
			}
			checks = append(checks, enums...)
			for _, want := range checks {
				if !strings.Contains(script, want) {
					t.Errorf("脚本缺少 %q", want)
				}
			}
			if !strings.Contains(script, "由 tct 生成") {
				t.Errorf("脚本头缺少生成说明")
			}
		})
	}
}

func TestGenerateShellCaseInsensitive(t *testing.T) {
	for _, shell := range []string{"BASH", "Zsh", "FISH", "PowerShell", "pwsh", "PWSH"} {
		if _, err := Generate(shell, sampleSpec()); err != nil {
			t.Errorf("Generate(%q) 返回错误：%v", shell, err)
		}
	}
}

func TestGenerateEscapesDescriptions(t *testing.T) {
	spec := trickySpec()
	cases := []struct {
		shell string
		want  []string
	}{
		{"bash", []string{`it's`}},
		{"zsh", []string{`\$HOME`, `\"quoted\"`}},
		{"fish", []string{`it\'s`, `\\ path`}},
		{"powershell", []string{`it''s`, `"quoted"`, `\ path`, `$HOME`}},
	}
	for _, tc := range cases {
		t.Run(tc.shell, func(t *testing.T) {
			script, err := Generate(tc.shell, spec)
			if err != nil {
				t.Fatalf("Generate(%q) 返回错误：%v", tc.shell, err)
			}
			for _, want := range tc.want {
				if !strings.Contains(script, want) {
					t.Errorf("脚本缺少转义片段 %q", want)
				}
			}
			assertScriptSyntax(t, tc.shell, script)
		})
	}
}

func TestGenerateRejectsUnsupportedShell(t *testing.T) {
	_, err := Generate("tcsh", sampleSpec())
	var target *Error
	if !errors.As(err, &target) {
		t.Fatalf("期望 *Error，实际 %T", err)
	}
	if target.Code != CodeShellUnsupported {
		t.Fatalf("错误码为 %q，期望 %q", target.Code, CodeShellUnsupported)
	}
	if !strings.Contains(target.Message, "tcsh") {
		t.Errorf("错误信息缺少 shell 名称：%s", target.Message)
	}
}

func TestBashStopsAfterValueFlag(t *testing.T) {
	shellPath, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("环境没有 bash，跳过")
	}
	script, err := Generate("bash", sampleSpec())
	if err != nil {
		t.Fatalf("生成 bash 脚本失败：%v", err)
	}
	path := filepath.Join(t.TempDir(), "tct.bash")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatalf("写入脚本失败：%v", err)
	}
	cases := []struct {
		name  string
		words []string
		want  []string
		empty bool
	}{
		{name: "枚举值", words: []string{"tct", "--region", "ap"}, want: []string{"ap-guangzhou", "ap-shanghai"}},
		{name: "等号形式", words: []string{"tct", "--region=ap"}, want: []string{"--region=ap-guangzhou", "--region=ap-shanghai"}},
		{name: "无枚举取值后停止", words: []string{"tct", "up", "--zone", ""}, empty: true},
		{name: "子命令选项", words: []string{"tct", "status", "--j"}, want: []string{"--json"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			words := strings.Join(quoteAll(tc.words), " ")
			probe := "COMP_WORDS=(" + words + ")\nCOMP_CWORD=$((${#COMP_WORDS[@]}-1))\n_tct\nprintf '%s\\n' \"${COMPREPLY[@]}\"\n"
			output, err := exec.Command(shellPath, "-c", "source \"$1\"\n"+probe, "bash", path).CombinedOutput()
			if err != nil {
				t.Fatalf("bash 运行补全函数失败：%v\n%s", err, output)
			}
			got := strings.Split(strings.TrimSpace(string(output)), "\n")
			if tc.empty {
				if strings.TrimSpace(string(output)) != "" {
					t.Fatalf("期望空补全，实际：%s", output)
				}
				return
			}
			for _, want := range tc.want {
				if !containsString(got, want) {
					t.Errorf("补全结果缺少 %q，实际：%v", want, got)
				}
			}
		})
	}
}

func TestFishUsesExactConditions(t *testing.T) {
	script, err := Generate("fish", sampleSpec())
	if err != nil {
		t.Fatalf("生成 fish 脚本失败：%v", err)
	}
	if !strings.Contains(script, "__fish_use_subcommand") {
		t.Errorf("fish 脚本缺少 __fish_use_subcommand 条件")
	}
	if !strings.Contains(script, "__fish_seen_subcommand_from up; and not __fish_seen_subcommand_from check") {
		t.Errorf("fish 脚本缺少嵌套子命令排除条件")
	}
}

func TestBashHandlesDoubleDashAndScopedValues(t *testing.T) {
	shellPath, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("环境没有 bash，跳过")
	}
	script, err := Generate("bash", sampleSpec())
	if err != nil {
		t.Fatalf("生成 bash 脚本失败：%v", err)
	}
	path := filepath.Join(t.TempDir(), "tct.bash")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatalf("写入脚本失败：%v", err)
	}
	cases := []struct {
		name  string
		words []string
		want  []string
		empty bool
	}{
		{name: "exec 双横线后停止", words: []string{"tct", "exec", "--", ""}, empty: true},
		{name: "exec 双横线后带远端参数", words: []string{"tct", "exec", "--", "grep", "-r", ""}, empty: true},
		{name: "exec 自己的取值选项吞值", words: []string{"tct", "exec", "--timeout", "30s", ""}, want: []string{"--stream"}, empty: false},
		{name: "别的命令取值选项不吞值", words: []string{"tct", "status", "--zone", ""}, want: []string{"--json"}, empty: false},
		{name: "全局取值选项在子命令生效", words: []string{"tct", "status", "--region", "ap"}, want: []string{"ap-guangzhou", "ap-shanghai"}},
		{name: "completion 位置参数", words: []string{"tct", "completion", ""}, want: []string{"bash", "zsh", "fish", "powershell"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			words := strings.Join(quoteAll(tc.words), " ")
			probe := "COMP_WORDS=(" + words + ")\nCOMP_CWORD=$((${#COMP_WORDS[@]}-1))\n_tct\nprintf '%s\\n' \"${COMPREPLY[@]}\"\n"
			output, err := exec.Command(shellPath, "-c", "source \"$1\"\n"+probe, "bash", path).CombinedOutput()
			if err != nil {
				t.Fatalf("bash 运行补全函数失败：%v\n%s", err, output)
			}
			if tc.empty {
				if strings.TrimSpace(string(output)) != "" {
					t.Fatalf("期望空补全，实际：%s", output)
				}
				return
			}
			got := strings.Split(strings.TrimSpace(string(output)), "\n")
			for _, want := range tc.want {
				if !containsString(got, want) {
					t.Errorf("补全结果缺少 %q，实际：%v", want, got)
				}
			}
		})
	}
}

func TestGenerateEmitsPositionalArguments(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		t.Run(shell, func(t *testing.T) {
			script, err := Generate(shell, sampleSpec())
			if err != nil {
				t.Fatalf("Generate(%q) 返回错误：%v", shell, err)
			}
			for _, want := range []string{"bash", "zsh", "fish", "powershell"} {
				if !strings.Contains(script, want) {
					t.Errorf("%s 脚本缺少位置参数 %q", shell, want)
				}
			}
			assertScriptSyntax(t, shell, script)
		})
	}
}

func TestPowerShellHasCompleterRegistration(t *testing.T) {
	script, err := Generate("powershell", sampleSpec())
	if err != nil {
		t.Fatalf("生成 powershell 脚本失败：%v", err)
	}
	if !strings.Contains(script, "Register-ArgumentCompleter -Native -CommandName 'tct'") {
		t.Errorf("缺少 Register-ArgumentCompleter -Native 注册")
	}
	if !strings.Contains(script, "$enumValues = @{") {
		t.Errorf("缺少枚举值表")
	}
	if !strings.Contains(script, "if ($prev -and ($scopeValueFlags -contains $prev)) {") {
		t.Errorf("取值位置没有使用当前命令的 scopeValueFlags 判断")
	}
}

func quoteAll(values []string) []string {
	quoted := make([]string, 0, len(values))
	for _, value := range values {
		quoted = append(quoted, `"`+value+`"`)
	}
	return quoted
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestGenerateRejectsInvalidProgramName(t *testing.T) {
	names := []string{"", "-tct", "tct;rm -rf /", "tct name", "tct$(id)", "tct'"}
	for _, name := range names {
		spec := sampleSpec()
		spec.Name = name
		_, err := Generate("bash", spec)
		var target *Error
		if !errors.As(err, &target) {
			t.Fatalf("程序名 %q 应当返回 *Error，实际 %v", name, err)
		}
		if target.Code != CodeNameInvalid {
			t.Errorf("程序名 %q 的错误码为 %q，期望 %q", name, target.Code, CodeNameInvalid)
		}
	}
}

func TestGenerateAcceptsLegalProgramName(t *testing.T) {
	for _, name := range []string{"tct", "my-cli", "tool_v2", "a.b"} {
		spec := sampleSpec()
		spec.Name = name
		script, err := Generate("bash", spec)
		if err != nil {
			t.Errorf("程序名 %q 应被接受，返回错误：%v", name, err)
			continue
		}
		if !strings.Contains(script, "complete -F _"+shellIdentifier(name)+" "+name) {
			t.Errorf("程序名 %q 的 complete 行不正确", name)
		}
	}
}

func TestBashCompletionRuntime(t *testing.T) {
	shellPath, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("环境没有 bash，跳过")
	}
	script, err := Generate("bash", sampleSpec())
	if err != nil {
		t.Fatalf("生成 bash 脚本失败：%v", err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "tct.bash")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatalf("写入脚本失败：%v", err)
	}
	probe := `
COMP_WORDS=(tct "")
COMP_CWORD=1
_tct
printf '%s\n' "${COMPREPLY[@]}"
`
	output, err := exec.Command(shellPath, "-c", "source \"$1\"\n"+probe, "bash", path).CombinedOutput()
	if err != nil {
		t.Fatalf("bash 运行补全函数失败：%v\n%s", err, output)
	}
	got := string(output)
	for _, want := range []string{"up", "status", "--region"} {
		if !strings.Contains(got, want) {
			t.Errorf("根命令补全缺少 %q，输出：%s", want, got)
		}
	}
}

func TestZshCompletionRuntime(t *testing.T) {
	shellPath, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("环境没有 zsh，跳过")
	}
	script, err := Generate("zsh", sampleSpec())
	if err != nil {
		t.Fatalf("生成 zsh 脚本失败：%v", err)
	}
	path := filepath.Join(t.TempDir(), "tct.zsh")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatalf("写入脚本失败：%v", err)
	}
	probe := `
compdef() { : }
source "$1"
_describe() { print -r -- "describe:${@[-1]}" }
_arguments() { print -r -- "arguments:$*" }
run() {
    words=("$@")
    CURRENT=${#words}
    __tct_commands=()
    _tct
}
run tct ''
run tct up ''
run tct --region ''
`
	output, err := exec.Command(shellPath, "-c", probe, "zsh", path).CombinedOutput()
	if err != nil {
		t.Fatalf("zsh 运行补全函数失败：%v\n%s", err, output)
	}
	got := string(output)
	if !strings.Contains(got, "describe:__tct_commands") {
		t.Errorf("根命令没有走子命令补全，输出：%s", got)
	}
	if !strings.Contains(got, "arguments:") || !strings.Contains(got, "--region[") {
		t.Errorf("选项补全没有调用 _arguments，输出：%s", got)
	}
}

func TestEmptyCommandSet(t *testing.T) {
	spec := Spec{Name: "7.app-cli"}
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		t.Run(shell, func(t *testing.T) {
			script, err := Generate(shell, spec)
			if err != nil {
				t.Fatal(err)
			}
			if (shell == "bash" || shell == "zsh") && !strings.Contains(script, "__7_app_cli() {") {
				t.Errorf("期望函数名 __7_app_cli，脚本为 %s", script)
			}
			assertScriptSyntax(t, shell, script)
		})
	}
}

func TestNestedCompletion(t *testing.T) {
	spec := sampleSpec()
	spec.Commands[0].Subcommands[0].Flags = []Flag{
		{Name: "mode", Short: "m", TakesValue: true, Values: []string{"fast", "auto"}},
	}
	spec.Commands[1].Flags = []Flag{{Name: "mode", TakesValue: true, Values: []string{"auto", "slow"}}}
	t.Run("PowerShellScopes", func(t *testing.T) {
		script, err := Generate(" PWSH ", spec)
		if err != nil {
			t.Fatal(err)
		}
		for _, fragment := range []string{
			"'--mode' = @('fast', 'auto', 'slow')",
			"'up check' = @{ ValueFlags = @('--mode', '--region', '-m', '-r');",
			"'status' = @{ ValueFlags = @('--mode', '--region', '-r');",
		} {
			if !strings.Contains(script, fragment) {
				t.Errorf("期望 PowerShell 包含 %q", fragment)
			}
		}
	})
	for _, test := range []struct {
		shell, probe, want string
	}{
		{"bash", `
run() {
    COMP_WORDS=("$@")
    COMP_CWORD=$(($# - 1))
    COMPREPLY=()
    _tct
    echo "${COMPREPLY[*]}"
}
run tct -r ap-shanghai up -z zone check -m ''
run tct status --mode ''
run tct --mode=
`, "fast auto\nauto slow\n--mode=fast --mode=auto --mode=slow\n"},
		{"zsh", `
compadd() { print -r -- "${@[-1]}" }
_arguments() { [[ "$*" == *'--mode:值:(fast auto)'* ]] && print nested }
run() { words=("$@"); CURRENT=$#; _tct }
run tct up -z zone check -m ''
run tct --mode=a
run tct exec -- --mode=s
`, "nested\n--mode=auto\n"},
		{"fish", `complete -C 'tct up check --mode f'`, "fast\n"},
		{"pwsh", `
function Invoke-TestCompletion($elements, $prefix) {
    $ast = [pscustomobject]@{ CommandElements = $elements }
    & $script:completer $prefix $ast 0 | ForEach-Object { $_.CompletionText }
}
Invoke-TestCompletion @('tct', 'up', '-z', 'zone', 'check', '-m', 'f') 'f'
Invoke-TestCompletion @('tct', 'up', '--zone') ''
Invoke-TestCompletion @('tct', 'status', '--m') '--m'
Invoke-TestCompletion @('tct', 'exec', '--') ''
`, "fast\n--mode\n"},
	} {
		t.Run(test.shell, func(t *testing.T) {
			shell, err := exec.LookPath(test.shell)
			if err != nil {
				t.Skip(err)
			}
			script, err := Generate(test.shell, spec)
			if err != nil {
				t.Fatal(err)
			}
			args := []string{"-c", script + test.probe}
			switch test.shell {
			case "zsh":
				args = []string{"-f", "-c", "compdef() { : }\n" + script + test.probe}
			case "fish":
				args = append([]string{"--no-config"}, args...)
			case "pwsh":
				stub := `function Register-ArgumentCompleter([switch]$Native, $CommandName, $ScriptBlock) { $script:completer = $ScriptBlock }`
				args = []string{"-NoProfile", "-NonInteractive", "-Command", stub + "\n" + script + test.probe}
			}
			if output, err := exec.Command(shell, args...).CombinedOutput(); err != nil || strings.ReplaceAll(string(output), "\r\n", "\n") != test.want {
				t.Fatalf("运行结果 %v，输出 %q，期望 %q", err, output, test.want)
			}
		})
	}
}

// assertScriptSyntax 用真实 shell 校验脚本语法，shell 不存在时跳过。
func assertScriptSyntax(t *testing.T, shell, script string) {
	t.Helper()
	switch shell {
	case "bash", "zsh", "fish":
	default:
		return
	}
	shellPath, err := exec.LookPath(shell)
	if err != nil {
		t.Skipf("环境没有 %s，跳过语法检查", shell)
	}
	path := filepath.Join(t.TempDir(), "script")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatalf("写入脚本失败：%v", err)
	}
	if output, err := exec.Command(shellPath, "-n", path).CombinedOutput(); err != nil {
		t.Fatalf("%s -n 校验失败：%v\n%s", shell, err, output)
	}
}
