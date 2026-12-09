package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/cplieger/go/httpserver"
)

// headersStack is the production route table and middleware stack with one allowed host and a static
// bundle holding one asset beside the shell, and the server whose engine names the epoch.
func headersStack(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	policy, invalid := httpserver.ParseHostList([]string{"marotte.example.com"},
		httpserver.WithHostAllowlistError("", "host not allowed"))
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
	return s, httpserver.Chain(s.routes(), s.middlewareStack(baseCSPPolicy, idem)...)
}

// assertAPIHeaders fails unless rec carries no-store and the engine's epoch.
func assertAPIHeaders(t *testing.T, s *Server, rec *httptest.ResponseRecorder, what string) {
	t.Helper()
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("%s Cache-Control = %q, want no-store", what, got)
	}
	if got, want := rec.Header().Get(epochHeader), s.agent.Epoch(); got != want {
		t.Errorf("%s %s = %q, want the engine's epoch %q", what, epochHeader, got, want)
	}
}

func TestAPIAnswersCarryNoStoreAndTheEpoch(t *testing.T) {
	s, h := headersStack(t)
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
			assertAPIHeaders(t, s, rec, tc.method+" "+tc.path)
		})
	}
}

// A panic's 500, a replayed write and the event stream's head are answered by layers inside the
// headers middleware, so each must still carry both headers.
func TestAPIAnswersFromInnerLayersCarryTheEpoch(t *testing.T) {
	s := docServer(t.TempDir())
	write, calls := idemHandler(http.StatusOK, "application/json", `{"ok":true}`)
	mux := http.NewServeMux()
	mux.Handle("POST /api/command", write)
	mux.HandleFunc("GET /api/boom", func(http.ResponseWriter, *http.Request) { panic("boom") })
	mux.HandleFunc("GET /api/events", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
	})
	idem := newIdempotencyCache(idempotencyTTL)
	t.Cleanup(idem.stop)
	h := httpserver.Chain(mux, s.middlewareStack(baseCSPPolicy, idem)...)
	serve := func(method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://example.com"+path, strings.NewReader(`{"type":"create_chat","chat_id":"c1"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://example.com")
		req.Header.Set(idempotencyHeader, "r-epoch")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	if rec := serve(http.MethodGet, "/api/boom"); rec.Code != http.StatusInternalServerError {
		t.Errorf("panicking handler = %d, want 500", rec.Code)
	} else {
		assertAPIHeaders(t, s, rec, "recovered 500")
	}
	serve(http.MethodPost, "/api/command")
	if rec := serve(http.MethodPost, "/api/command"); calls.Load() != 1 {
		t.Errorf("handler calls = %d, want 1: the second POST is the replay", calls.Load())
	} else {
		assertAPIHeaders(t, s, rec, "replayed POST")
	}
	if rec := serve(http.MethodGet, "/api/events"); rec.Header().Get("Content-Type") != "text/event-stream" {
		t.Errorf("event stream head Content-Type = %q", rec.Header().Get("Content-Type"))
	} else {
		assertAPIHeaders(t, s, rec, "event stream head")
	}
}

// /healthz/x sets no policy of its own, so it fails if either header leaks past the /api scope.
func TestNonAPIAnswersKeepTheirCachePolicyAndCarryNoEpoch(t *testing.T) {
	_, h := headersStack(t)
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
			if got := rec.Header().Get(epochHeader); got != "" {
				t.Errorf("GET %s %s = %q, want none outside /api", tc.path, epochHeader, got)
			}
		})
	}
}
