package mcp

import (
	"context"
	"io"
	"strings"
	"testing"
)

func BenchmarkServeBatch(bench *testing.B) {
	server := testServer()
	for _, method := range []string{"ping", "tools/list", "tools/call"} {
		bench.Run(method, func(bench *testing.B) {
			var input strings.Builder
			for id := range 128 {
				input.WriteString(lineRequest(id, method, `{"name":"echo","arguments":{"text":"hello"}}`))
			}
			batch := input.String()
			bench.ReportAllocs()
			for bench.Loop() {
				if err := Serve(context.Background(), strings.NewReader(batch), io.Discard, server); err != nil {
					bench.Fatal(err)
				}
			}
		})
	}
}
