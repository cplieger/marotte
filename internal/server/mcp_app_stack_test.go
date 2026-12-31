package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/marotte"
)

func TestMcpAppStack_AccessLogOmitsTheDocumentToken(t *testing.T) {
	buf := captureLogs(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp-app/{token}", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("view")) })
	idem := newIdempotencyCache(idempotencyTTL)
	t.Cleanup(idem.stop)
	h := httpserver.Chain(mux, (&Server{agent: &fakeEngine{}}).middlewareStack(baseCSPPolicy, idem)...)
	const tok = "dGhlLWRvY3VtZW50LXRva2VuLWZvci10aGUtdGVzdA"

	rec := serveStack(h, http.MethodGet, "/mcp-app/"+tok, "")

	if rec.Code != http.StatusOK || !strings.Contains(buf.String(), "msg=httpserver.request.answered") {
		t.Fatalf("GET = %d, log %s, want 200 and an access-log line", rec.Code, buf)
	}
	if strings.Contains(buf.String(), tok) {
		t.Errorf("access log carries the app view token: %s", buf)
	}
}

func TestMcpAppStack_LogsNeverCarryAMountID(t *testing.T) {
	buf := captureLogs(t)
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+marotte.McpAppMountPathPrefix+"{mount}/calls", func(w http.ResponseWriter, r *http.Request) {
		var v map[string]any
		_ = httpreply.DecodeJSON(w, r, &v)
	})
	mux.HandleFunc("PUT "+marotte.McpAppMountPathPrefix+"{mount}", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	idem := newIdempotencyCache(idempotencyTTL)
	t.Cleanup(idem.stop)
	h := httpserver.Chain(mux, (&Server{agent: &fakeEngine{}}).middlewareStack(baseCSPPolicy, idem)...)
	const mount = "bW91bnQtaWQtdGhhdC1tdXN0LW5ldmVyLWJlLWxvZ2dlZA"
	big := `{"a":"` + strings.Repeat("x", int(httpserver.MaxJSONBody)) + `"}`

	keep := serveStack(h, http.MethodPut, "/api/mcp-apps/"+mount, "", "Sec-Fetch-Site", "same-origin")
	call := serveStack(h, http.MethodPost, "/api/mcp-apps/"+mount+"/calls", big,
		"Content-Type", "application/json", "Sec-Fetch-Site", "same-origin")

	if keep.Code != http.StatusNoContent || call.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("keep-alive = %d, oversize call = %d, want 204 and 413 (log %s)", keep.Code, call.Code, buf)
	}
	if !strings.Contains(buf.String(), "decode body too large") {
		t.Fatalf("no decode warning in %s", buf)
	}
	if strings.Contains(buf.String(), mount) {
		t.Errorf("a log line carries the mount id: %s", buf)
	}
}
