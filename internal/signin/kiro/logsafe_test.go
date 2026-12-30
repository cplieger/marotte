package kiro

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
)

// A failed email read logs neither the profile ARN in the request URL nor a Location the control
// plane sent, which net/http quotes whole when it cannot parse it.
func TestReadEmail_AFailedReadLogsNoURLOrLocation(t *testing.T) {
	const (
		arn    = "arn:aws:codewhisperer:us-east-1:111:profile/profile-marker-0123"
		marker = "location-marker-0123"
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "/%zz/"+marker)
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	logs := &strings.Builder{}
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(logs, nil)))

	if got := New().readEmail(t.Context(), srv.URL, "access-token", arn); got != "" {
		t.Fatalf("readEmail = %q, want none", got)
	}
	out := logs.String()
	if !strings.Contains(out, "the account email could not be read") {
		t.Fatalf("no failure was logged:\n%s", out)
	}
	for _, secret := range []string{"profile-marker-0123", marker} {
		if strings.Contains(out, secret) {
			t.Errorf("%q reached the log:\n%s", secret, out)
		}
	}
}

// A body read that fails on a malformed trailer logs no text of that trailer, which net/http quotes.
func TestReadEmail_AFailedBodyReadLogsNoPeerText(t *testing.T) {
	const marker = "trailer-marker-0123"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprintf(buf, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n2\r\n{}\r\n0\r\n%s\r\n\r\n", marker)
		_ = buf.Flush()
	}))
	t.Cleanup(srv.Close)
	logs := &strings.Builder{}
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(logs, nil)))

	if got := New().readEmail(t.Context(), srv.URL, "access-token", "arn:aws:codewhisperer:us-east-1:111:profile/p"); got != "" {
		t.Fatalf("readEmail = %q, want none", got)
	}
	out := logs.String()
	if !strings.Contains(out, "the account email could not be read") {
		t.Fatalf("no failure was logged:\n%s", out)
	}
	if strings.Contains(out, marker) {
		t.Errorf("the trailer text reached the log:\n%s", out)
	}
}
