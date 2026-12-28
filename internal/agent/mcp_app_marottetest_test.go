//go:build marotte_test

package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

func TestMintMcpApp_ServesTheDocumentOnce(t *testing.T) {
	rt, _, _ := newTestHub(t)
	mux := http.NewServeMux()
	rt.registerMcpAppRoutes(mux)
	got := rt.MintMcpApp("c1", "<!doctype html><p>view</p>", marotte.McpAppData{
		Arguments: json.RawMessage(`{"q":1}`), Result: json.RawMessage(`{"content":[]}`),
	})
	token, nonce := got.Token, got.Nonce
	if token == "" || nonce == "" || got.Mount == "" || got.Payload == nil || string(got.Payload.Arguments) != `{"q":1}` {
		t.Fatalf("MintMcpApp = %+v; want a mount, a token, a nonce and the seeded call", got)
	}
	if m := mountOf(rt, got.Mount); m == nil || m.chat != "c1" {
		t.Fatalf("the minted mount is not live in c1")
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/mcp-app/"+token, http.NoBody))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `"`+nonce+`"`) || !strings.HasSuffix(body, "<p>view</p>") {
		t.Errorf("GET = %d %q, want 200 with the nonce's bootstrap before the view", rec.Code, body)
	}
	if got := rec.Header().Get("Content-Security-Policy"); !strings.Contains(got, "connect-src 'none'") {
		t.Errorf("CSP = %q, want the default policy", got)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/mcp-app/"+token, http.NoBody))
	if rec.Code != http.StatusNotFound {
		t.Errorf("second GET = %d, want 404", rec.Code)
	}
}
