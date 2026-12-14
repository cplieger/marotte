package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/sse/v2"
	"github.com/cplieger/go/sse/v2/ssetest"
	"github.com/cplieger/marotte/internal/httpreply"
)

// headersStack is the production route table and middleware stack with one allowed host and a static
// bundle holding one asset beside the shell, and the server whose engine names the epoch.
func headersStack(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	policy, invalid := httpserver.ParseHostSetting("ALLOWED_HOSTS", []string{"marotte.example.com"},
		httpserver.WithHostResponder(httpreply.RefuseHost))
	if len(invalid.Setting) > 0 {
		t.Fatalf("test allowlist has invalid entries: %v", invalid.Setting)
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

// epochOnWire is the header the client reads, spelled as the client spells it.
const epochOnWire = "Marotte-Epoch"

// assertAPIHeaders fails unless the answer as sent carries no-store and the engine's epoch.
func assertAPIHeaders(t *testing.T, s *Server, rec *httptest.ResponseRecorder, what string) {
	t.Helper()
	sent := rec.Result().Header
	if got := sent.Get("Cache-Control"); got != "no-store" {
		t.Errorf("%s Cache-Control = %q, want no-store", what, got)
	}
	if got, want := sent.Get(epochOnWire), s.agent.Epoch(); got == "" || got != want {
		t.Errorf("%s %s = %q, want the engine's epoch %q", what, epochOnWire, got, want)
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

// A panic's 500 and a replayed write are answered by layers inside the headers middleware, so each
// must still carry both headers.
func TestAPIAnswersFromInnerLayersCarryTheEpoch(t *testing.T) {
	s := docServer(t.TempDir())
	write, calls := idemHandler(http.StatusOK, "application/json", `{"ok":true}`)
	mux := http.NewServeMux()
	mux.Handle("POST /api/command", write)
	mux.HandleFunc("GET /api/boom", func(http.ResponseWriter, *http.Request) { panic("boom") })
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
	first := serve(http.MethodPost, "/api/command")
	replay := serve(http.MethodPost, "/api/command")
	if calls.Load() != 1 {
		t.Fatalf("handler calls = %d, want 1: the second POST is the replay", calls.Load())
	}
	if replay.Code != first.Code || replay.Body.String() != first.Body.String() {
		t.Errorf("replay = %d %q, want the first answer %d %q", replay.Code, replay.Body.String(), first.Code, first.Body.String())
	}
	assertAPIHeaders(t, s, replay, "replayed POST")
}

// The event stream's head is committed by the agent's own SSE handler, which sets its own
// Cache-Control (apiHeaders lets it win), so the production route is served and the epoch read off
// the wire must be the hello's.
func TestEventStreamHeadCarriesTheHellosEpoch(t *testing.T) {
	srv := scopeStack(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/events", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("SSE-Wire", "1")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("GET /api/events: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	frames, err := ssetest.NewFrameReader(resp.Body).Read(2)
	if err != nil || frames[1].Event != "sse:hello" {
		t.Fatalf("GET /api/events = %d, frames %+v (%v), want the retry field then the hello", resp.StatusCode, frames, err)
	}
	var hello sse.Hello
	if err := json.Unmarshal([]byte(frames[1].Data), &hello); err != nil || hello.Epoch == "" {
		t.Fatalf("hello %q names no epoch: %v", frames[1].Data, err)
	}
	if got := resp.Header.Get(epochOnWire); got != hello.Epoch {
		t.Errorf("event stream head %s = %q, want the hello's epoch %q", epochOnWire, got, hello.Epoch)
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
			if got := rec.Result().Header.Get(epochOnWire); got != "" {
				t.Errorf("GET %s %s = %q, want none outside /api", tc.path, epochOnWire, got)
			}
		})
	}
}
