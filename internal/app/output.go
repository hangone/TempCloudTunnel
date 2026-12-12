package app

import (
	"bytes"
	"encoding/json"
	"fmt"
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
		OK:      false,
		Command: command,
		Error: &apiError{
			Code:    err.Code,
			Message: err.Message,
			Details: err.Details,
		},
		GeneratedAt: now(),
	}
}

func renderJSON(w io.Writer, value any) error {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(encoded))
	return err
}

func renderText(w io.Writer, value payload) error {
	if !value.OK {
		_, err := fmt.Fprintf(w, "%s: %s\n", value.Error.Code, value.Error.Message)
		return err
	}
	var buffer bytes.Buffer
	if err := renderJSON(&buffer, value.Data); err != nil {
		return err
	}
	_, err := io.Copy(w, &buffer)
	return err
}

func now() string {
	return time.Now().UTC().Truncate(time.Second).Format(time.RFC3339)
}
