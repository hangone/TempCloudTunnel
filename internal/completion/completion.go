// Package completion 生成 tct 的 shell 补全脚本。
package completion

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Flag 描述一个命令行选项。
type Flag struct {
	Name        string
	Short       string
	Description string
	TakesValue  bool
	Values      []string
}

// Command 描述一个子命令及其选项。
type Command struct {
	Name        string
	Description string
	Arguments   []string
	Flags       []Flag
	Subcommands []Command
	// SkipGlobalFlags 为 true 时，该命令的补全候选只包含自身 Flags。
	SkipGlobalFlags bool
}

// Spec 描述一个完整的命令行程序。
type Spec struct {
	Name        string
	Description string
	Commands    []Command
	GlobalFlags []Flag
}

// Error 表示补全脚本生成失败，Code 供程序判断失败原因。
type Error struct {
	Code    string
	Message string
}

func (err *Error) Error() string { return err.Message }

const (
	ShellBash       = "bash"
	ShellZsh        = "zsh"
	ShellFish       = "fish"
	ShellPowerShell = "powershell"

	CodeShellUnsupported = "COMPLETION_SHELL_UNSUPPORTED"
	CodeNameInvalid      = "COMPLETION_NAME_INVALID"
)

var programName = regexp.MustCompile(`^[a-zA-Z0-9_.][a-zA-Z0-9_.-]*$`)

// Generate 按 shell 生成补全脚本。shell 取值 bash、zsh、fish、powershell，
// 大小写不敏感，powershell 也接受 pwsh。
func Generate(shell string, spec Spec) (string, error) {
	if !programName.MatchString(spec.Name) {
		return "", &Error{CodeNameInvalid, fmt.Sprintf("程序名 %q 非法：只允许字母、数字、下划线、点和短横线，且不能以短横线开头。", spec.Name)}
	}
	name := strings.ToLower(strings.TrimSpace(shell))
	if name == "pwsh" {
		name = ShellPowerShell
	}
	output := script{Spec: spec, enums: make(map[string]map[string][]string)}
	if name == ShellZsh {
		output.printf("#compdef %s\n", spec.Name)
	}
	if description := strings.TrimSpace(singleLine(spec.Description)); description != "" {
		output.printf("# %s\n", description)
	}
	output.printf("# 由 %s 生成，请勿手工修改。\n# 重新生成：%s completion %s\n#\n", spec.Name, spec.Name, name)
	output.add(Command{Name: spec.Name, Flags: spec.GlobalFlags, Subcommands: spec.Commands}, "", "", nil)
	switch name {
	case ShellBash, ShellZsh:
		output.shell(name == ShellZsh)
	case ShellFish:
		output.fish()
	case ShellPowerShell:
		output.powerShell()
	default:
		return "", &Error{CodeShellUnsupported, fmt.Sprintf("不支持的 shell %q：可选 bash、zsh、fish、powershell、pwsh。", shell)}
	}
	return output.String(), nil
}

type script struct {
	strings.Builder
	Spec
	nodes []node
	enums map[string]map[string][]string
}

func (out *script) printf(format string, args ...any) { fmt.Fprintf(out, format, args...) }

type node struct {
	Command
	path, parent string
	flags        []Flag
	options      []string
	valueFlags   []string
	positional   []string
}

func (out *script) add(command Command, path, parent string, globals []Flag) {
	if command.SkipGlobalFlags {
		globals = nil
	}
	current := node{Command: command, path: path, parent: parent, flags: slices.Concat(globals, command.Flags)}
	childNames := make([]string, 0, len(command.Subcommands))
	for _, child := range command.Subcommands {
		childNames = append(childNames, child.Name)
		current.positional = appendUnique(current.positional, child.Name)
	}
	current.Arguments = nil
	for _, argument := range command.Arguments {
		if slices.Contains(childNames, argument) {
			continue
		}
		current.Arguments = appendUnique(current.Arguments, argument)
		current.positional = appendUnique(current.positional, argument)
	}
	for _, flag := range current.flags {
		for _, token := range flag.tokens() {
			current.options = appendUnique(current.options, token)
			if flag.TakesValue {
				current.valueFlags = appendUnique(current.valueFlags, token)
				if len(flag.Values) > 0 {
					out.addEnum(path, token, flag.Values)
				}
			}
		}
	}
	slices.Sort(current.valueFlags)
	out.nodes = append(out.nodes, current)
	for _, child := range command.Subcommands {
		out.add(child, strings.TrimPrefix(path+" "+child.Name, " "), command.Name, out.GlobalFlags)
	}
}

func (out *script) addEnum(path, token string, values []string) {
	scope := out.enums[path]
	if scope == nil {
		scope = make(map[string][]string)
		out.enums[path] = scope
	}
	scope[token] = appendUnique(scope[token], values...)
}

func (flag Flag) tokens() []string {
	var tokens []string
	if flag.Name != "" {
		tokens = append(tokens, "--"+flag.Name)
	}
	if flag.Short != "" {
		tokens = append(tokens, "-"+flag.Short)
	}
	return tokens
}

func appendUnique(target []string, values ...string) []string {
	for _, value := range values {
		if !slices.Contains(target, value) {
			target = append(target, value)
		}
	}
	return target
}

func shellIdentifier(name string) string {
	if name[0] >= '0' && name[0] <= '9' {
		name = "_" + name
	}
	return strings.NewReplacer("-", "_", ".", "_").Replace(name)
}

var singleLine = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ").Replace
