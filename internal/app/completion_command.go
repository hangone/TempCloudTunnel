package app

import (
	"fmt"
	"io"
	"strings"

	"github.com/hangone/TempCloudTunnel/internal/completion"
)

func runCompletion(args []string, stdout, stderr io.Writer) int {
	remaining, textOutput, jsonOutput, helpRequested, parseErr := parseCompletionArgs(args)
	if parseErr != nil {
		return renderFailure(stdout, "completion", parseErr, textOutput || (!jsonOutput && writerIsTerminal(stdout)))
	}
	if textOutput && jsonOutput {
		return renderFailure(stdout, "completion", &Error{
			Code:     "ARGUMENT_INVALID",
			Message:  "--text 和 --json 不能同时使用。",
			Hint:     hintForCode("ARGUMENT_INVALID"),
			ExitCode: 2,
		}, writerIsTerminal(stdout))
	}
	if helpRequested {
		printCommandHelp(stdout, "completion")
		return 0
	}
	if len(remaining) != 1 {
		return renderFailure(stdout, "completion", &Error{
			Code:     "ARGUMENT_INVALID",
			Message:  "用法：tct completion bash|zsh|fish|powershell。",
			Hint:     hintForCode("ARGUMENT_INVALID"),
			ExitCode: 2,
		}, textOutput || (!jsonOutput && writerIsTerminal(stdout)))
	}
	script, err := completion.Generate(remaining[0], completionSpec())
	if err != nil {
		code := "COMPLETION_FAILED"
		message := err.Error()
		if typed, ok := err.(*completion.Error); ok {
			code = typed.Code
			message = typed.Message
		}
		return renderFailure(stdout, "completion", &Error{
			Code:     code,
			Message:  message,
			Hint:     hintForCode(code),
			ExitCode: 2,
		}, textOutput || (!jsonOutput && writerIsTerminal(stdout)))
	}
	if jsonOutput {
		if err := renderJSON(stdout, success("completion", map[string]any{
			"shell":  remaining[0],
			"script": script,
		})); err != nil {
			_, _ = fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	_, writeErr := io.WriteString(stdout, script)
	if writeErr != nil {
		_, _ = fmt.Fprintln(stderr, writeErr)
		return 1
	}
	return 0
}

func parseCompletionArgs(args []string) ([]string, bool, bool, bool, *Error) {
	remaining := make([]string, 0, len(args))
	textOutput := false
	jsonOutput := false
	for index := 0; index < len(args); index++ {
		argument := args[index]
		if argument == "--help" || argument == "-h" {
			return nil, false, false, true, nil
		}
		name, _, hasValue := strings.Cut(strings.TrimLeft(argument, "-"), "=")
		switch {
		case argument == "--json":
			jsonOutput = true
		case argument == "--text":
			textOutput = true
		case strings.HasPrefix(argument, "-") && (name == "config" || name == "state-dir" || name == "credentials"):
			if !hasValue {
				if index+1 >= len(args) {
					return nil, false, false, false, &Error{
						Code:     "ARGUMENT_INVALID",
						Message:  "--" + name + " 需要路径参数。",
						Hint:     hintForCode("ARGUMENT_INVALID"),
						ExitCode: 2,
					}
				}
				index++
			}
		default:
			remaining = append(remaining, argument)
		}
	}
	return remaining, textOutput, jsonOutput, false, nil
}
