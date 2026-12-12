package app

import "fmt"

type Error struct {
	Code     string
	Message  string
	Details  any
	ExitCode int
}

func (e *Error) Error() string {
	return e.Message
}

func fail(code, format string, args ...any) *Error {
	return &Error{
		Code:     code,
		Message:  fmt.Sprintf(format, args...),
		ExitCode: 1,
	}
}

func failDetails(code, message string, details any) *Error {
	return &Error{
		Code:     code,
		Message:  message,
		Details:  details,
		ExitCode: 1,
	}
}
