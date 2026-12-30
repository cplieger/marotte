package auth

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
)

// auditedIP signs out through a peer that forwards a client's address and answers the address the audit line names.
func auditedIP(t *testing.T, hs *harness) string {
	t.Helper()
	var logs bytes.Buffer
	capture.SwapDefault(t, slog.New(slog.NewJSONHandler(&logs, nil)))
	mux := http.NewServeMux()
	hs.h.RegisterRoutes(mux)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/logout", http.NoBody)
	req.RemoteAddr = "10.0.0.2:5000"
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	mux.ServeHTTP(httptest.NewRecorder(), req)
	for dec := json.NewDecoder(&logs); ; {
		var rec struct {
			Msg string `json:"msg"`
			IP  string `json:"client_ip"`
		}
		if err := dec.Decode(&rec); err != nil {
			t.Fatalf("the sign-out left no audit line: %v", err)
		}
		if rec.Msg == "logout: request received" {
			return rec.IP
		}
	}
}

func TestAudit_NamesTheClientBehindAProxyTrustedAtTheRequest(t *testing.T) {
	if got := auditedIP(t, newHarness(t)); got != "10.0.0.2" {
		t.Errorf("client_ip without a set of proxies = %q, want the peer 10.0.0.2", got)
	}
	var trusted []netip.Prefix
	hs := newHarness(t, WithTrustedProxies(func() []netip.Prefix { return trusted }))
	if got := auditedIP(t, hs); got != "10.0.0.2" {
		t.Errorf("client_ip with nobody trusted = %q, want the peer 10.0.0.2", got)
	}
	trusted = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")}
	if got := auditedIP(t, hs); got != "203.0.113.9" {
		t.Errorf("client_ip once the peer is trusted = %q, want the forwarded client 203.0.113.9", got)
	}
}
