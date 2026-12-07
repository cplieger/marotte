package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// mcpAppHub opens chat c1's session and files tool call tc-1's result carrying app.
func mcpAppHub(t *testing.T, app *marotte.ToolMcpApp) (*Runtime, *fakeBridge) {
	t.Helper()
	h, cs, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	seedChat(t, cs, "c1")
	if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
		t.Fatalf("Setup: OpenBridge: %v", err)
	}
	for _, e := range []marotte.Entry{
		entryOf(t, "t1", 0, marotte.EntryKindTurnOpen, "t1", "", marotte.EntryTurnOpen{}),
		entryOf(t, "t1", 1, marotte.EntryKindToolResult, marotte.ToolResultID("tc-1"), "",
			marotte.EntryToolResult{Status: marotte.ToolCompleted, McpApp: app}),
	} {
		if err := cs.Append(t.Context(), "c1", &e); err != nil {
			t.Fatalf("Setup: append %s: %v", e.Kind, err)
		}
	}
	return h, br
}

func mcpAppRequest(t *testing.T, h *Runtime, target string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	h.registerMcpAppRoutes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, http.NoBody))
	return rec
}

// The route reads the server and resource KAS stored on the call, in the chat's own session, and serves the view
// under a CSP built from the server's declared domains.
func TestMcpAppRouteReadsAnnouncedResource(t *testing.T) {
	h, br := mcpAppHub(t, &marotte.ToolMcpApp{Server: "charts", Tool: "plot", ResourceURI: "ui://charts/plot"})
	br.setCallResult(marotte.MethodMCPGetResource, json.RawMessage(`{"contents":[
		{"uri":"ui://charts/plot","mimeType":"text/plain","text":"not the view"},
		{"uri":"ui://charts/plot","mimeType":"text/html;profile=mcp-app","text":"<p>view</p>",
		 "_meta":{"ui":{"csp":{"connectDomains":["https://api.example.com","'unsafe-eval'","https://x.example; script-src *"]}}}}]}`))

	rec := mcpAppRequest(t, h, "/api/chats/c1/tools/tc-1/app?server=evil&uri=ui://evil")

	if rec.Code != http.StatusOK || rec.Body.String() != "<p>view</p>" {
		t.Fatalf("answer = %d %q, want 200 with the mcp-app content", rec.Code, rec.Body.String())
	}
	p := br.paramsFor(marotte.MethodMCPGetResource)
	if p["serverName"] != "charts" || p["uri"] != "ui://charts/plot" || p[marotte.KeySessionID] != br.SessionID() {
		t.Errorf("getResource params = %v, want charts ui://charts/plot on session %q", p, br.SessionID())
	}
	csp := rec.Header().Get("Content-Security-Policy")
	for _, want := range []string{"sandbox allow-scripts;", "connect-src https://api.example.com;", "frame-src 'none'", "frame-ancestors 'self'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP = %q, want it to hold %q", csp, want)
		}
	}
	if strings.Contains(csp, "allow-same-origin") || strings.Contains(csp, "unsafe-eval") || strings.Contains(csp, "x.example") {
		t.Errorf("CSP = %q, want no same-origin and no source that is not a plain host", csp)
	}
}

// A call with no app view never reaches the MCP server.
func TestMcpAppRouteNoAppIs404(t *testing.T) {
	h, br := mcpAppHub(t, nil)

	for _, target := range []string{"/api/chats/c1/tools/tc-1/app", "/api/chats/c1/tools/tc-unknown/app"} {
		rec := mcpAppRequest(t, h, target)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", target, rec.Code)
		}
	}
	if slices.Contains(br.callLog(), marotte.MethodMCPGetResource) {
		t.Errorf("calls = %v, want no getResource", br.callLog())
	}
}
