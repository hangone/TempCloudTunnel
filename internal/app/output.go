package app

import (
	"encoding/json"
	"io"
	"time"
)

type payload struct {
	OK          bool      `json:"ok"`
	Command     string    `json:"command,omitempty"`
	Data        any       `json:"data,omitempty"`
	Error       *apiError `json:"error,omitempty"`
	GeneratedAt string    `json:"generated_at"`
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
	Hint    string `json:"hint,omitempty"`
}

func success(command string, data any) payload {
	return payload{
		OK:          true,
		Command:     command,
		Data:        data,
		GeneratedAt: now(),
	}
}

func failure(command string, err *Error) payload {
	return payload{
		Command: command,
		Error: &apiError{
			Code:    err.Code,
			Message: err.Message,
			Details: err.Details,
			Hint:    err.Hint,
		},
		GeneratedAt: now(),
	}
}

func renderSuccessJSON(writer io.Writer, command string, data any) int {
	if err := renderJSON(writer, success(command, data)); err != nil {
		return 1
	}
	return 0
}

func renderJSON(w io.Writer, value any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func renderText(w io.Writer, value payload) error {
	return renderTextPayload(w, value)
}

func now() string {
	return time.Now().UTC().Truncate(time.Second).Format(time.RFC3339)
}
