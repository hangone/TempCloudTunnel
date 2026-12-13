package app

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func BenchmarkLogs(bench *testing.B) {
	directory := bench.TempDir()
	path := filepath.Join(directory, "proxy.log")
	line := strings.Repeat("a", 63) + "\n"
	for _, fixture := range []struct {
		name string
		size int
	}{{"8KiB", 8 << 10}, {"4MiB", 4 << 20}} {
		if err := os.WriteFile(path, bytes.Repeat([]byte(line), fixture.size/len(line)), 0o600); err != nil {
			bench.Fatal(err)
		}
		command := commandContext{Paths: paths{ProxyLog: path}, Options: defaultOptions()}
		bench.Run(fixture.name+"/Read200", func(bench *testing.B) {
			want := min(fixture.size, 200*len(line)) - 1
			for bench.Loop() {
				data, err := command.logs()
				if err != nil || len(data.(map[string]any)["text"].(string)) != want {
					bench.Fatalf("logs: %v, want %d bytes", err, want)
				}
			}
		})
		bench.Run(fixture.name+"/CLI", func(bench *testing.B) {
			args := []string{"logs", "--json", "--state-dir", directory, "--config", filepath.Join(directory, "config.json")}
			for bench.Loop() {
				if code := Run(args, io.Discard, io.Discard); code != 0 {
					bench.Fatalf("logs exit code %d", code)
				}
			}
		})
	}
}

func BenchmarkMCPCommands(bench *testing.B) {
	for _, resource := range mcpResources(defaultOptions()) {
		if resource.URI == "tct://commands" {
			for bench.Loop() {
				text, err := resource.Handler(bench.Context())
				if err != nil || len(text) == 0 {
					bench.Fatalf("tct://commands: %v", err)
				}
			}
			return
		}
	}
	bench.Fatal("missing tct://commands")
}
