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

func (current node) scope() string { return shQuote(" " + strings.Join(current.valueFlags, " ") + " ") }

func (out *script) shell(zsh bool) {
	function := "_" + shellIdentifier(out.Name)
	out.printf("%s() {\n", function)
	if zsh {
		out.WriteString(`    local index=2 cursor=$CURRENT
    local -a __tct_commands specs
    local value
`)
	} else {
		out.WriteString(`    local index=1 cursor=$COMP_CWORD
    local -a words=("${COMP_WORDS[@]}")
    local -a positional=() options=()
    local value candidate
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
        local token="${cur%%=*}" prefix="${cur#*=}"
        case "$command_path" in
`)
	for _, commandPath := range slices.Sorted(maps.Keys(out.enums)) {
		enums := out.enums[commandPath]
		if len(enums) == 0 {
			continue
		}
		out.printf("            %s)\n", shQuote(commandPath))
		out.WriteString("                case \"$token\" in\n")
		for _, token := range slices.Sorted(maps.Keys(enums)) {
			values := enums[token]
			out.printf("                    %s)\n", shQuote(token))
			if zsh {
				out.printf("                        for value in %s; do\n", quoted(values, " ", shQuote))
				out.WriteString(`                            if [[ "$value" == "$prefix"* ]]; then
                                compadd -Q -- "$token=$value"
                            fi
                        done
`)
			} else {
				out.WriteString("                        COMPREPLY=()\n")
				out.printf("                        for value in %s; do\n", quoted(values, " ", shQuote))
				out.WriteString(`                            if [[ "$value" == "$prefix"* ]]; then
                                COMPREPLY+=("$token=$value")
                            fi
                        done
`)
			}
			out.WriteString("                        return 0 ;;\n")
		}
		out.WriteString("                esac\n                ;;\n")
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
		out.printf(`    COMPREPLY=()
    if [[ "$cur" == -* ]]; then
        for candidate in "${options[@]}"; do
            if [[ "$candidate" == "$cur"* ]]; then
                COMPREPLY+=("$candidate")
            fi
        done
    else
        for candidate in "${positional[@]}" "${options[@]}"; do
            if [[ "$candidate" == "$cur"* ]]; then
                COMPREPLY+=("$candidate")
            fi
        done
    fi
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
		tokens := flag.tokens()
		if len(tokens) == 0 {
			continue
		}
		out.printf("                %s)\n", quoted(tokens, "|", shQuote))
		if len(flag.Values) > 0 {
			out.WriteString("                    COMPREPLY=()\n")
			out.printf("                    for value in %s; do\n", quoted(flag.Values, " ", shQuote))
			out.WriteString(`                        if [[ "$value" == "$cur"* ]]; then
                            COMPREPLY+=("$value")
                        fi
                    done
`)
		}
		out.WriteString("                    return 0 ;;\n")
	}
	out.printf("            esac\n            positional=(%s) options=(%s)\n",
		quoted(current.positional, " ", shQuote), quoted(current.options, " ", shQuote))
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

func fishSafeWord(value string) bool {
	if value == "" {
		return false
	}
	for _, runeValue := range value {
		switch {
		case runeValue >= 'a' && runeValue <= 'z':
		case runeValue >= 'A' && runeValue <= 'Z':
		case runeValue >= '0' && runeValue <= '9':
		case strings.ContainsRune("_./:+-", runeValue):
		default:
			return false
		}
	}
	return true
}

func fishConditionWord(value string) string {
	if fishSafeWord(value) {
		return value
	}
	return fishQuote(value)
}

func fishArguments(values []string) string {
	tokens := make([]string, len(values))
	for index, value := range values {
		if fishSafeWord(value) {
			tokens[index] = value
		} else {
			tokens[index] = fishQuote(value)
		}
	}
	return fishQuote(strings.Join(tokens, " "))
}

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
			name := fishConditionWord(current.Name)
			condition, seen := "__fish_use_subcommand", "__fish_seen_subcommand_from "+name
			if current.path != current.Name {
				parent := "__fish_seen_subcommand_from " + fishConditionWord(current.parent) + "; and "
				condition, seen = parent+"not "+seen, parent+seen
			}
			out.printf("%s -n %s -a %s%s\n", base, fishQuote(condition), fishArguments([]string{singleLine(current.Name)}), fishDescription(current.Description))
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
					out.printf(" -f -a %s", fishArguments(flag.Values))
				}
			}
			out.printf("%s\n", fishDescription(flag.Description))
		}
		if len(current.Arguments) > 0 {
			out.printf("%s -f -a %s\n", prefix, fishArguments(current.Arguments))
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
	for _, scopePath := range slices.Sorted(maps.Keys(out.enums)) {
		enums := out.enums[scopePath]
		if len(enums) == 0 {
			continue
		}
		out.printf("        %s = @{\n", psQuote(scopePath))
		for _, token := range slices.Sorted(maps.Keys(enums)) {
			out.printf("            %s = %s\n", psQuote(token), psArray(enums[token]))
		}
		out.WriteString("        }\n")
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
    $scopeEnums = $enumValues[$path]
    if ($null -eq $scopeEnums) { $scopeEnums = @{} }
    $prev = if ($words.Count) { $words[-1] }
    if ($wordToComplete -match '^(--[^=]+)=(.*)$') {
        $token = $Matches[1]
        if (!$scopeEnums.ContainsKey($token)) { return }
        $candidates = @($scopeEnums[$token] | ForEach-Object { "${token}=$_" })
    } elseif ($prev -and ($scopeValueFlags -contains $prev)) {
        if (!$scopeEnums.ContainsKey($prev)) { return }
        $candidates = $scopeEnums[$prev]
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
