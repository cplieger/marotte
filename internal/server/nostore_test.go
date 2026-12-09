package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/cplieger/go/httpserver/v3"

	"github.com/cplieger/marotte/internal/httpreply"
)

// noStoreStack is the production route table and middleware stack with one allowed host and a
// static bundle holding one asset beside the shell.
func noStoreStack(t *testing.T) http.Handler {
	t.Helper()
	policy, invalid := httpserver.ParseHostList([]string{"marotte.example.com"},
		httpserver.WithHostResponder(httpreply.RefuseHost))
	if len(invalid) > 0 {
		t.Fatalf("test allowlist has invalid entries: %v", invalid)
	}
	s := docServer(t.TempDir(), WithHostPolicy(policy))
	s.cliRunner = &fakeCLIRunner{stdout: "kiro-cli 1.0.0"}
	s.staticFS = fstest.MapFS{
		"index.html": {Data: []byte("<!doctype html>")},
		"app.css":    {Data: []byte("body{}")},
	}
	idem := newIdempotencyCache(idempotencyTTL)
	t.Cleanup(idem.stop)
	return httpserver.Chain(s.routes(), s.middlewareStack(baseCSPPolicy, idem)...)
}

func TestAPIAnswersCarryNoStore(t *testing.T) {
	h := noStoreStack(t)
	const hook = `{"category":"hook","name":"After","trigger":"PostCompact","action":"agent","content":"Re-read the plan"}`
	cases := []struct {
		name, method, host, origin, path, body string
		want                                   int
	}{
		{"get", http.MethodGet, "marotte.example.com", "", "/api/version", "", http.StatusOK},
		{"post", http.MethodPost, "marotte.example.com", "http://marotte.example.com", "/api/workspace/kiro-docs/new", hook, http.StatusCreated},
		{"wrong method", http.MethodPost, "marotte.example.com", "http://marotte.example.com", "/api/version", "", http.StatusMethodNotAllowed},
		{"unknown endpoint", http.MethodGet, "marotte.example.com", "", "/api/no-such-route", "", http.StatusNotFound},
		{"bare api", http.MethodGet, "marotte.example.com", "", "/api", "", http.StatusNotFound},
		{"non-canonical path", http.MethodGet, "marotte.example.com", "", "/api//version", "", http.StatusBadRequest},
		{"path cleaning into api", http.MethodGet, "marotte.example.com", "", "/x/../api/version", "", http.StatusBadRequest},
		{"encoded dots into api", http.MethodGet, "marotte.example.com", "", "/%2e%2e/api/version", "", http.StatusBadRequest},
		{"cross-origin write", http.MethodPost, "marotte.example.com", "https://evil.example", "/api/workspace/kiro-docs/new", "{}", http.StatusForbidden},
		{"host refused", http.MethodGet, "evil.example", "", "/api/version", "", http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "http://"+tc.host+tc.path, strings.NewReader(tc.body))
			req.RemoteAddr = lanPeer
			if tc.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("%s %s = %d, want %d (body %q)", tc.method, tc.path, rec.Code, tc.want, rec.Body.String())
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("%s %s Cache-Control = %q, want no-store", tc.method, tc.path, got)
			}
		})
	}
}

// /healthz/x sets no policy of its own, so it fails if no-store leaks past the /api scope.
func TestNonAPIAnswersKeepTheirCachePolicy(t *testing.T) {
	h := noStoreStack(t)
	cases := []struct {
		name, path string
		code       int
		want       string
	}{
		{"static asset", "/app.css", http.StatusOK, revalidateAsset},
		{"shell", "/", http.StatusOK, noStoreHTML},
		{"client route", "/some/route", http.StatusOK, noStoreHTML},
		{"unknown healthz", "/healthz/x", http.StatusNotFound, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := probe(h, http.MethodGet, lanPeer, "marotte.example.com", tc.path)
			if rec.Code != tc.code {
				t.Fatalf("GET %s = %d, want %d", tc.path, rec.Code, tc.code)
			}
			if got := rec.Header().Get("Cache-Control"); got != tc.want {
				t.Errorf("GET %s Cache-Control = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}
