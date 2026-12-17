package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestProxyCheckResponse(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   io.Reader
		wantIP string
	}{
		{"split IP", 200, iotest.OneByteReader(strings.NewReader("192.0.2.1\n")), "192.0.2.1"},
		{"IPv6", 200, strings.NewReader("2001:db8::1"), "2001:db8::1"},
		{"timeout", 200, io.MultiReader(strings.NewReader("192.0.2.1"), iotest.ErrReader(context.DeadlineExceeded)), ""},
		{"invalid response", 200, strings.NewReader("invalid"), ""},
		{"upstream error", 503, strings.NewReader("192.0.2.1"), ""},
		{"oversized response", 200, strings.NewReader("192.0.2.1" + strings.Repeat(" ", 4096)), ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := &http.Response{StatusCode: test.status, Body: io.NopCloser(test.body)}
			result, err := proxyCheckResult(response, "localhost", "http://localhost", time.Now())
			if test.wantIP == "" {
				var failure *Error
				if !errors.As(err, &failure) || failure.Code != "PROXY_CHECK_FAILED" || result != nil {
					t.Fatalf("result = %v, error = %v", result, err)
				}
				return
			}
			if err != nil || result.(map[string]any)["exit_ip"] != test.wantIP {
				t.Fatalf("result = %v, error = %v", result, err)
			}
		})
	}
}
