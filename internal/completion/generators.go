package completion

import (
	"maps"
	"slices"
	"strings"
)

func quoted(values []string, separator string, quote func(string) string) string {
	parts := make([]string, len(values))
	for index, value := range values {
		parts[index] = quote(value)
	}
	return strings.Join(parts, separator)
}

func shQuote(value string) string { return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'" }

func shWords(values []string) string { return shQuote(strings.Join(values, " ")) }

func (current node) scope() string { return shQuote(" " + strings.Join(current.valueFlags, " ") + " ") }

func (out *script) shell(zsh bool) {
	function := "_" + shellIdentifier(out.Name)
	out.printf("%s() {\n", function)
	if zsh {
		out.WriteString(`    local index=2 cursor=$CURRENT
    local -a __tct_commands specs
`)
	} else {
		out.WriteString(`    local index=1 cursor=$COMP_CWORD
    local -a words=("${COMP_WORDS[@]}")
`)
	}
	out.printf("    local scope=%s\n", out.nodes[0].scope())
	out.WriteString(`    local command_path='' word cur="${words[cursor]}" prev="${words[cursor-1]}"
    for ((; index < cursor; index++)); do
        word="${words[index]}"
        case "$word" in
            --) return 0 ;;
            --*=*) continue ;;
            -*)
                if [[ "$scope" == *" $word "* ]]; then ((index++)); fi
                continue ;;
        esac
        command_path="${command_path:+$command_path }$word"
        case "$command_path" in
`)
	for _, current := range out.nodes[1:] {
		out.printf("            %s) scope=%s ;;\n", shQuote(current.path), current.scope())
	}
	out.WriteString(`        esac
    done
    if [[ "$cur" == --*=* ]]; then
        local token="${cur%%=*}" prefix="${cur#*=}" value
        case "$token" in
`)
	for _, token := range slices.Sorted(maps.Keys(out.enums)) {
		values := out.enums[token]
		out.printf("            %s)\n", shQuote(token))
		if zsh {
			out.printf("                for value in %s; do\n", quoted(values, " ", shQuote))
			out.WriteString(`                    [[ "$value" == "$prefix"* ]] && compadd -Q -- "$token=$value"
                done
`)
		} else {
			out.printf("                COMPREPLY=($(compgen -P \"$token=\" -W %s -- \"$prefix\"))\n", shWords(values))
		}
		out.WriteString("                return 0 ;;\n")
	}
	out.WriteString("        esac\n    fi\n    case \"$command_path\" in\n")
	for _, current := range out.nodes {
		out.printf("        %s)\n", shQuote(current.path))
		if zsh {
			out.zshCommand(current)
		} else {
			out.bashCommand(current)
		}
		out.WriteString("            ;;\n")
	}
	out.WriteString("        *) return 0 ;;\n    esac\n")
	if zsh {
		out.printf(`}
if [ "$funcstack[1]" = %[1]s ]; then
    %[1]s
else
    compdef %[1]s %[2]s
fi
`, function, out.Name)
	} else {
		out.printf(`    [[ "$cur" == -* ]] && positional=''
    COMPREPLY=($(compgen -W "$positional $options" -- "$cur"))
    return 0
}
complete -F %s %s
`, function, out.Name)
	}
}

func (out *script) bashCommand(current node) {
	if current.path != "" && current.Description != "" {
		out.printf("            # %s：%s\n", singleLine(current.Name), singleLine(current.Description))
	}
	out.WriteString("            case \"$prev\" in\n")
	for _, flag := range current.flags {
		if !flag.TakesValue {
			continue
		}
		out.printf("                %s) ", quoted(flag.tokens(), "|", shQuote))
		if len(flag.Values) > 0 {
			out.printf("COMPREPLY=($(compgen -W %s -- \"$cur\")); ", shWords(flag.Values))
		}
		out.WriteString("return 0 ;;\n")
	}
	out.printf("            esac\n            local positional=%s options=%s\n", shWords(current.positional), shWords(current.options))
}

var zshEscapes = strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`, `:`, `\:`, `(`, `\(`, `)`, `\)`, `"`, `\"`, `$`, `\$`, "`", "\\`")

func (out *script) zshCommand(current node) {
	var specs, commands []string
	for _, flag := range current.flags {
		suffix := ""
		if flag.Description != "" {
			suffix = "[" + zshEscapes.Replace(singleLine(flag.Description)) + "]"
		}
		if flag.TakesValue {
			suffix += ":值:"
			if len(flag.Values) > 0 {
				suffix += "(" + zshEscapes.Replace(strings.Join(flag.Values, " ")) + ")"
			}
		}
		for _, token := range flag.tokens() {
			specs = append(specs, shQuote(token+suffix))
		}
	}
	if len(specs) > 0 {
		out.printf("            specs=(%s)\n", strings.Join(specs, " "))
		out.WriteString(`            if [[ "$scope" == *" $prev "* ]]; then
                _arguments -s "${specs[@]}"
                return 0
            fi
`)
	}
	for _, child := range current.Subcommands {
		entry := child.Name
		if child.Description != "" {
			entry += ":" + zshEscapes.Replace(singleLine(child.Description))
		}
		commands = append(commands, shQuote(entry))
	}
	if len(commands) > 0 {
		out.printf("            __tct_commands=(%s)\n", strings.Join(commands, " "))
		out.printf("            _describe -t commands %s __tct_commands\n", shQuote(singleLine(current.Name)+" 子命令"))
	}
	if len(current.Arguments) > 0 {
		out.printf("            __tct_commands=(%s)\n            compadd -a __tct_commands\n", quoted(current.Arguments, " ", shQuote))
	}
	if len(specs) > 0 {
		out.WriteString("            if [[ \"$cur\" == -* ]]; then _arguments -s \"${specs[@]}\"; fi\n")
	}
}

var fishEscapes = strings.NewReplacer(`\`, `\\`, `'`, `\'`)

func fishQuote(value string) string { return "'" + fishEscapes.Replace(value) + "'" }

func fishDescription(text string) string {
	if text == "" {
		return ""
	}
	return " -d " + fishQuote(singleLine(text))
}

func (out *script) fish() {
	base := "complete -c " + out.Name
	out.printf("%s -f\n\n", base)
	for _, current := range out.nodes {
		prefix := base
		if current.path != "" {
			condition, seen := "__fish_use_subcommand", "__fish_seen_subcommand_from "+current.Name
			if current.path != current.Name {
				parent := "__fish_seen_subcommand_from " + current.parent + "; and "
				condition, seen = parent+"not "+seen, parent+seen
			}
			out.printf("%s -n %s -a %s%s\n", base, fishQuote(condition), fishQuote(singleLine(current.Name)), fishDescription(current.Description))
			prefix = base + " -n " + fishQuote(seen)
		}
		for _, flag := range current.Flags {
			out.WriteString(prefix)
			if flag.Short != "" {
				out.printf(" -s %s", fishQuote(flag.Short))
			}
			if flag.Name != "" {
				out.printf(" -l %s", fishQuote(flag.Name))
			}
			if flag.TakesValue {
				out.WriteString(" -r")
				if len(flag.Values) > 0 {
					out.printf(" -f -a %s", fishQuote(strings.Join(flag.Values, " ")))
				}
			}
			out.printf("%s\n", fishDescription(flag.Description))
		}
		if len(current.Arguments) > 0 {
			out.printf("%s -f -a %s\n", prefix, fishQuote(strings.Join(current.Arguments, " ")))
		}
	}
}

func psQuote(value string) string { return "'" + strings.ReplaceAll(value, "'", "''") + "'" }

func psArray(values []string) string { return "@(" + quoted(values, ", ", psQuote) + ")" }

func (out *script) powerShell() {
	out.printf(`Register-ArgumentCompleter -Native -CommandName %s -ScriptBlock {
    param($wordToComplete, $commandAst, $cursorPosition)
    $words = @($commandAst.CommandElements | Select-Object -Skip 1 | ForEach-Object { $_.ToString() })
    if (($words.Count -gt 0) -and ($words[-1] -eq $wordToComplete)) {
        $words = @($words | Select-Object -First ($words.Count - 1))
    }
    $enumValues = @{
`, psQuote(out.Name))
	for _, token := range slices.Sorted(maps.Keys(out.enums)) {
		out.printf("        %s = %s\n", psQuote(token), psArray(out.enums[token]))
	}
	out.WriteString("    }\n    $descriptions = @{\n")
	descriptions := make(map[string]string)
	for _, current := range out.nodes {
		if current.Description != "" {
			descriptions[current.Name] = current.Description
		}
		for _, flag := range current.flags {
			if tokens := flag.tokens(); flag.Description != "" && len(tokens) > 0 {
				descriptions[tokens[0]] = flag.Description
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(descriptions)) {
		out.printf("        %s = %s\n", psQuote(key), psQuote(singleLine(descriptions[key])))
	}
	out.WriteString("    }\n    $scopes = @{\n")
	for _, current := range out.nodes {
		out.printf("        %s = @{ ValueFlags = %s; Options = %s; Positional = %s }\n",
			psQuote(current.path), psArray(current.valueFlags), psArray(current.options), psArray(current.positional))
	}
	out.WriteString(`    }
    $path = ''
    $scopeValueFlags = $scopes[$path].ValueFlags
    for ($i = 0; $i -lt $words.Count; $i++) {
        $word = $words[$i]
        if ($word -eq '--') { return }
        if ($word.StartsWith('-')) {
            if ($scopeValueFlags -contains $word) { $i++ }
            continue
        }
        if ($path) { $path = "$path $word" } else { $path = $word }
        if (!$scopes.ContainsKey($path)) { return }
        $scopeValueFlags = $scopes[$path].ValueFlags
    }
    $prev = if ($words.Count) { $words[-1] }
    if ($prev -and ($scopeValueFlags -contains $prev)) {
        if (!$enumValues.ContainsKey($prev)) { return }
        $candidates = $enumValues[$prev]
    } elseif ($wordToComplete.StartsWith('-')) {
        $candidates = $scopes[$path].Options
    } else {
        $candidates = $scopes[$path].Positional + $scopes[$path].Options
    }
    $candidates | Where-Object { $_.StartsWith($wordToComplete) } | ForEach-Object {
        $tip = $_
        if ($descriptions.ContainsKey($_)) { $tip = $descriptions[$_] }
        [System.Management.Automation.CompletionResult]::new($_, $_, 'ParameterValue', $tip)
    }
}
`)
}
