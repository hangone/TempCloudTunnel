package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLogTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "proxy.log")
	longLine := strings.Repeat("日志", 10000)
	for _, test := range []struct {
		text  string
		lines int
		want  string
	}{
		{"", 1, ""}, {"\n\n", 2, ""}, {"a\nb\n\n", 1, "b"}, {"a\r\nb", 2, "a\r\nb"},
		{"a\n\nb", 2, "\nb"}, {"a\nb", 3, "a\nb"}, {"a\n" + longLine + "\nend", 2, longLine + "\nend"},
		{"a\nb" + strings.Repeat("\n", 32768), 1, "b"}, {strings.Repeat("x\n", 220), 0, strings.Repeat("x\n", 199) + "x"},
	} {
		if err := os.WriteFile(path, []byte(test.text), 0o600); err != nil {
			t.Fatal(err)
		}
		got, _, err := logTail(path, test.lines, os.O_RDONLY)
		if err != nil || got != test.want {
			t.Fatalf("tail(%d bytes, %d lines) = %q, %v, want %q", len(test.text), test.lines, got, err, test.want)
		}
	}
	if err := os.Truncate(path, maxProxyLogSize+1); err != nil {
		t.Fatal(err)
	}
	_, _, err := logTail(path, 1, os.O_RDONLY)
	var logErr *Error
	if !errors.As(err, &logErr) || logErr.Code != "LOG_TOO_LARGE" {
		t.Fatalf("oversize log: %v", err)
	}
}

func TestLogRotationResetsOffset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "proxy.log")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("old\n")
	_, info, err := logTail(path, 1, os.O_RDONLY)
	if err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	poll := func() {
		t.Helper()
		info, err = readAppendedLog(path, info, &output)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, suffix := range []string{".1", ".2"} {
		if err := os.Rename(path, path+suffix); err != nil {
			t.Fatal(err)
		}
		poll()
		write("new\n")
		poll()
		poll()
		write("new\nmore\n")
		poll()
		write("x\n")
		poll()
	}
	if got := output.String(); got != strings.Repeat("new\nmore\nx\n", 2) {
		t.Fatalf("rotation output = %q", got)
	}
}
