package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

func enabledConfig(names ...string) *fakeMCPConfig {
	return &fakeMCPConfig{enabled: nameSet(names...), configured: nameSet(names...)}
}

func nameSet(names ...string) map[string]struct{} {
	set := make(map[string]struct{}, len(names))
	for _, n := range names {
		set[n] = struct{}{}
	}
	return set
}

func TestHandleMCPReconnect_MethodNotAllowed(t *testing.T) {
	t.Parallel()
	h := newHubWithMCPConfig(t, enabledConfig("everything"))
	req := httptest.NewRequest(http.MethodGet, "/api/mcp/reconnect", nil)
	rec := httptest.NewRecorder()
	h.mcpRegistry.handleReconnect(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("code = %d, want 405", rec.Code)
	}
}

func TestHandleMCPReconnect_UnknownServer(t *testing.T) {
	t.Parallel()
	h := newHubWithMCPConfig(t, enabledConfig("everything"))
	rec := postJSON(h.mcpRegistry.handleReconnect, "/api/mcp/reconnect", `{"server":"nope"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404", rec.Code)
	}
}

// The reset addresses the oldest live session that binds the server, never every session holding the name.
func TestMCPReconnect_SendsTheBindingSessionID(t *testing.T) {
	t.Parallel()
	h := newHubWithMCPConfig(t, enabledConfig("everything"))
	reportMCP(t, h, "sess_a", connectedMCP("other", marotte.MCPSource{}))
	reportStarted(t, h, "sess_b", failedMCP("everything", marotte.MCPSource{}, "boom"))
	reportStarted(t, h, "sess_c", failedMCP("everything", marotte.MCPSource{}, "boom"))

	rec := postJSON(h.mcpRegistry.handleReconnect, "/api/mcp/reconnect", `{"server":"everything"}`)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("code = %d, want 204 (%s)", rec.Code, rec.Body.String())
	}
	lane := fakeSourceOf(t, h).lane
	if n := countCalls(lane, methodV3MCPResetServer); n != 1 {
		t.Errorf("resets sent = %d, want 1 on the engine", n)
	}
	got := lane.paramsFor(methodV3MCPResetServer)
	if got[marotte.KeySessionID] != marotte.SessionID("sess_b") || got[keyServerName] != "everything" {
		t.Errorf("reset params = %v, want {sessionId: sess_b, serverName: everything}", got)
	}
}

// A server no live session binds has no instance to reset: the next session that binds it connects it.
func TestHandleMCPReconnect_AServerNoSessionBindsIsAConflict(t *testing.T) {
	t.Parallel()
	for name, stage := range map[string]func(t *testing.T, h *Runtime){
		"no view lists it": func(*testing.T, *Runtime) {},
		"KAS says the session does not declare it": func(t *testing.T, h *Runtime) {
			reportMCP(t, h, "sess_a", failedMCP("everything", marotte.MCPSource{}, "boom"))
			fakeSourceOf(t, h).lane.setCallRPCErr(methodV3MCPResetServer, &marotte.RPCError{
				Code: -32602, Message: "not declared",
				Data: json.RawMessage(`{"errorType":"McpServerNotDeclaredError","sessionId":"sess_a","serverName":"everything"}`),
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHubWithMCPConfig(t, enabledConfig("everything"))
			stage(t, h)

			rec := postJSON(h.mcpRegistry.handleReconnect, "/api/mcp/reconnect", `{"server":"everything"}`)

			if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "No open chat uses this server yet") {
				t.Errorf("reconnect = %d %s, want 409 naming why", rec.Code, rec.Body.String())
			}
		})
	}
}

// A reset the engine refuses is a failed reconnect, never a success.
func TestHandleMCPReconnect_ARefusedResetIsABadGateway(t *testing.T) {
	t.Parallel()
	h := newHubWithMCPConfig(t, enabledConfig("everything"))
	reportMCP(t, h, "sess_a", failedMCP("everything", marotte.MCPSource{}, "boom"))
	fakeSourceOf(t, h).lane.setCallRPCErr(methodV3MCPResetServer, &marotte.RPCError{Code: -32603, Message: "no such server"})
	rec := postJSON(h.mcpRegistry.handleReconnect, "/api/mcp/reconnect", `{"server":"everything"}`)
	var body struct {
		Error string `json:"error"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil || rec.Code != http.StatusBadGateway || body.Error == "" {
		t.Errorf("a refused reset = %d %+v (%v), want 502 with an error", rec.Code, body, err)
	}
}

// With no engine running nothing can take the reset: the reconnect answers 503 and sends nothing.
func TestHandleMCPReconnect_WithNoEngineIsUnavailable(t *testing.T) {
	t.Parallel()
	src := fakeEngineOf(func() engineSession { return newFakeBridge() }, nil)
	src.startGate = make(chan struct{})
	cs := newTestChatStore()
	h := newRuntimeUnbooted(context.Background(), "/tmp/work", src, cs, WithMCPConfig(enabledConfig("everything")))
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })
	reportMCP(t, h, "sess_a", failedMCP("everything", marotte.MCPSource{}, "boom"))

	rec := postJSON(h.mcpRegistry.handleReconnect, "/api/mcp/reconnect", `{"server":"everything"}`)

	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("code = %d, want 503 (%s)", rec.Code, rec.Body.String())
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Code != "engine_down" {
		t.Errorf("body = %s (%v), want code engine_down", rec.Body.String(), err)
	}
	if n := countCalls(src.lane, methodV3MCPResetServer); n != 0 {
		t.Errorf("resets sent = %d, want none", n)
	}
}

// A reset in flight is a door: a restart requested meanwhile stops the engine only after the reset answered.
func TestHandleMCPReconnect_ARestartWaitsForAResetInFlight(t *testing.T) {
	t.Parallel()
	h := newHubWithMCPConfig(t, enabledConfig("everything"))
	reportStarted(t, h, "sess_a", failedMCP("everything", marotte.MCPSource{}, "boom"))
	src := fakeSourceOf(t, h)
	inReset := make(chan struct{})
	answer := make(chan struct{})
	stopped := make(chan struct{})
	var stopOnce sync.Once
	src.mu.Lock()
	src.callGate = func(_ context.Context, method string, resp *marotte.RPCResponse, err error) (*marotte.RPCResponse, error) {
		if method == methodV3MCPResetServer {
			close(inReset)
			<-answer
		}
		return resp, err
	}
	src.stopHook = func() { stopOnce.Do(func() { close(stopped) }) }
	src.mu.Unlock()
	codes := make(chan int, 1)
	go func() {
		codes <- postJSON(h.mcpRegistry.handleReconnect, "/api/mcp/reconnect", `{"server":"everything"}`).Code
	}()
	<-inReset

	if !h.engine.requestRestart(restartCause{Kind: restartConfirmed}) {
		t.Fatal("the confirmed restart was refused")
	}
	select {
	case <-stopped:
		t.Fatal("the restart stopped the engine under a reset still in flight")
	case <-time.After(quietWindow):
	}
	close(answer)

	if code := <-codes; code != http.StatusNoContent {
		t.Errorf("the reset in flight = %d, want 204", code)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Error("the restart never stopped the engine after the reset answered")
	}
}

// TestHandleMCPReconnect_ReachesAServerKASReportsLive pins Reconnect for a live-reported workspace
// server, and not for one KAS reports disabled.
func TestHandleMCPReconnect_ReachesAServerKASReportsLive(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		report translate.MCPServerReport
		want   int
	}{
		"a workspace server reported connected": {
			report: connectedMCP("theirs", marotte.MCPSource{Origin: "workspace", Root: "/w"}),
			want:   http.StatusNoContent,
		},
		"a power's server reported failed": {
			report: failedMCP("theirs", marotte.MCPSource{Origin: "power", Power: "p"}, "boom"),
			want:   http.StatusNoContent,
		},
		"a workspace server reported disabled": {
			report: disabledMCP("theirs", marotte.MCPSource{Origin: "workspace", Root: "/w"}),
			want:   http.StatusNotFound,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHubWithMCPConfig(t, enabledConfig("mine"))
			reportMCP(t, h, "sess_a", tc.report)
			rec := postJSON(h.mcpRegistry.handleReconnect, "/api/mcp/reconnect", `{"server":"theirs"}`)
			if rec.Code != tc.want {
				t.Errorf("handleReconnect(theirs) code = %d, want %d (%s)", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

// TestMCPRegistry_AConnectedFrameStoresDiscovery pins connect-time prompts, resources and templates in /api/mcp/status.
func TestMCPRegistry_AConnectedFrameStoresDiscovery(t *testing.T) {
	t.Parallel()
	h := newHubWithMCPConfig(t, nil)
	prompts := []marotte.MCPPromptInfo{{Name: "Simple Prompt", Description: "no args"}}
	resources := []marotte.MCPResourceInfo{{Name: "doc", URI: "demo://doc", MimeType: "text/markdown"}}
	templates := []marotte.MCPResourceTemplateInfo{{Name: "issue", URITemplate: "gh://issues/{number}"}}
	r := connectedMCP("everything", marotte.MCPSource{})
	r.Prompts, r.Resources, r.ResourceTemplates = prompts, resources, templates
	reportMCP(t, h, "s1", r)

	snap := h.mcpRegistry.snapshot()
	if len(snap) != 1 {
		t.Fatalf("snapshot = %+v", snap)
	}
	if len(snap[0].Prompts) != 1 || snap[0].Prompts[0].Name != "Simple Prompt" {
		t.Errorf("prompts = %+v", snap[0].Prompts)
	}
	if len(snap[0].Resources) != 1 || snap[0].Resources[0].URI != "demo://doc" {
		t.Errorf("resources = %+v", snap[0].Resources)
	}
	if len(snap[0].ResourceTemplates) != 1 || snap[0].ResourceTemplates[0].URITemplate != "gh://issues/{number}" {
		t.Errorf("resource templates = %+v", snap[0].ResourceTemplates)
	}
}

// reportStarted records sid's servers connecting, then its frame: a failure the session saw start is its own, which no
// automatic reset retries (autoResetFirstFailedLocked).
func reportStarted(t testing.TB, h *Runtime, sid marotte.SessionID, servers ...translate.MCPServerReport) {
	t.Helper()
	starting := make([]translate.MCPServerReport, len(servers))
	for i, s := range servers {
		starting[i] = translate.MCPServerReport{Name: s.Name, State: translate.MCPReportConnecting}
	}
	reportMCP(t, h, sid, starting...)
	reportMCP(t, h, sid, servers...)
}

func postJSON(handler http.HandlerFunc, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

// Reconnect addresses the session the row shows: with one session connected and another waiting or failed, the row is
// the other one's, so its reset goes there and the connected session keeps its connection.
func TestReconnect_ResetsTheSessionTheRowShows(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		older, newer translate.MCPServerReport
		want         marotte.SessionID
	}{
		"the newer session waits": {
			older: connectedMCP("linear", marotte.MCPSource{}), newer: oauthMCP("linear"),
			want: "sess-newer",
		},
		"the newer session failed": {
			older: connectedMCP("linear", marotte.MCPSource{}), newer: failedMCP("linear", marotte.MCPSource{}, "boom"),
			want: "sess-newer",
		},
		"both connected": {
			older: connectedMCP("linear", marotte.MCPSource{}), newer: connectedMCP("linear", marotte.MCPSource{}),
			want: "sess-older",
		},
		"only the newer session lists it": {
			newer: failedMCP("linear", marotte.MCPSource{}, "boom"), want: "sess-newer",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHubWithMCPConfig(t, enabledConfig("linear"))
			lane := fakeSourceOf(t, h).lane
			if tc.older.Name != "" {
				reportStarted(t, h, "sess-older", tc.older)
			} else {
				reportMCP(t, h, "sess-older")
			}
			reportStarted(t, h, "sess-newer", tc.newer)

			if rec := postJSON(h.mcpRegistry.handleReconnect, "/api/mcp/reconnect", `{"server":"linear"}`); rec.Code != http.StatusNoContent {
				t.Fatalf("reconnect = %d %s, want 204", rec.Code, rec.Body.String())
			}

			if p := lane.paramsFor(methodV3MCPResetServer); p[marotte.KeySessionID] != tc.want {
				t.Errorf("reset session = %v, want %s", p[marotte.KeySessionID], tc.want)
			}
		})
	}
}

func needsOrgSignInMCP(name string) translate.MCPServerReport {
	return translate.MCPServerReport{
		Name: name, State: translate.MCPReportNeedsOrgSignIn, Error: "Sign in to your organization to use this server.",
		Enterprise: &marotte.MCPEnterpriseAuth{Reason: "idp-sign-in-required"},
	}
}

// A server waiting on the organization sign-in is not failed: a reset cannot sign it in, so a scheduled launch
// leaves it alone and resets only the failed one.
func TestResetFailedForLaunch_SkipsNeedsOrgSignIn(t *testing.T) {
	h := newHubWithMCPConfig(t, enabledConfig("corp", "broken"))
	lane := fakeSourceOf(t, h).lane
	reportStarted(t, h, "s1", needsOrgSignInMCP("corp"), failedMCP("broken", marotte.MCPSource{}, "spawn ENOENT"))

	h.mcpRegistry.resetFailedForLaunch(t.Context())

	if n := countCalls(lane, methodV3MCPResetServer); n != 1 {
		t.Fatalf("resets = %d, want 1", n)
	}
	if p := lane.paramsFor(methodV3MCPResetServer); p[keyServerName] != "broken" {
		t.Errorf("reset params = %v, want the failed server only", p)
	}
}

// The row of a server waiting on the organization sign-in says so with kiro-cli's sentence, and its own Sign in is
// refused: a startOAuth reset would discard its credentials and sign nothing in.
func TestClaimSignIn_RefusesNeedsOrgSignIn(t *testing.T) {
	h := newHubWithMCPConfig(t, enabledConfig("corp"))
	lane := fakeSourceOf(t, h).lane
	reportMCP(t, h, "s1", needsOrgSignInMCP("corp"))

	if row := rowOf(t, h, "corp"); row.State != "needs_org_sign_in" || row.Error != "Sign in to your organization to use this server." {
		t.Errorf("row = %+v, want needs_org_sign_in with kiro-cli's sentence", row)
	}
	rec := postJSON(h.mcpRegistry.handleSignIn, "/api/mcp/sign-in", `{"server":"corp"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "organization sign-in") {
		t.Errorf("sign-in = %d %s, want 409 pointing at the organization sign-in", rec.Code, rec.Body.String())
	}
	joinInflight(h)
	if n := countCalls(lane, methodV3MCPResetServer); n != 0 {
		t.Errorf("resets = %d, want none", n)
	}
}

// noteDisconnected is a call to srv in sid failing as not connected, waited for until its reset answered.
func noteDisconnected(h *Runtime, sid marotte.SessionID) {
	h.mcpRegistry.NoteMCPCallDisconnected(context.Background(), "", sid, "srv")
	joinInflight(h)
}

// holdResets makes the engine hold every resetServer answer until the returned release; entered receives once per
// reset that reached it.
func holdResets(t *testing.T, h *Runtime) (entered <-chan struct{}, release func()) {
	t.Helper()
	src := fakeSourceOf(t, h)
	in := make(chan struct{}, 8)
	answer := make(chan struct{})
	src.mu.Lock()
	src.callGate = func(ctx context.Context, method string, resp *marotte.RPCResponse, err error) (*marotte.RPCResponse, error) {
		if method == methodV3MCPResetServer {
			in <- struct{}{}
			select {
			case <-answer:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return resp, err
	}
	src.mu.Unlock()
	var once sync.Once
	release = func() { once.Do(func() { close(answer) }) }
	t.Cleanup(release)
	return in, release
}

// The reset goes to the session whose call failed, not to the session the row shows.
func TestMCPCallNotConnected_ResetsTheCallsSession(t *testing.T) {
	t.Parallel()
	h := newHubWithMCPConfig(t, enabledConfig("srv"))
	lane := fakeSourceOf(t, h).lane
	reportMCP(t, h, "s0", oauthMCP("srv"))
	reportMCP(t, h, "s1", connectedMCP("srv", marotte.MCPSource{}))

	noteDisconnected(h, "s1")

	if n := countCalls(lane, methodV3MCPResetServer); n != 1 {
		t.Fatalf("resets sent = %d, want 1", n)
	}
	p := lane.paramsFor(methodV3MCPResetServer)
	if p[marotte.KeySessionID] != marotte.SessionID("s1") || p[keyServerName] != "srv" {
		t.Errorf("reset params = %v, want {sessionId: s1, serverName: srv}", p)
	}
	if _, has := p[keyStartOAuth]; has {
		t.Errorf("reset params = %v, want no startOAuth", p)
	}
}

// A reset that reconnects the server still counts, so a server dropping on every call is reset three times a session.
func TestMCPCallNotConnected_BoundedPerSession(t *testing.T) {
	t.Parallel()
	h := newHubWithMCPConfig(t, enabledConfig("srv"))
	lane := fakeSourceOf(t, h).lane
	reportMCP(t, h, "s1", connectedMCP("srv", marotte.MCPSource{}))

	for range 4 {
		noteDisconnected(h, "s1")
		reportMCP(t, h, "s1", connectedMCP("srv", marotte.MCPSource{}))
	}

	if n := countCalls(lane, methodV3MCPResetServer); n != maxSessionAutoResets {
		t.Errorf("resets sent = %d, want %d", n, maxSessionAutoResets)
	}
}

// A second note while the first reset is unanswered sends nothing and spends nothing.
func TestMCPCallNotConnected_OneResetInFlight(t *testing.T) {
	t.Parallel()
	h := newHubWithMCPConfig(t, enabledConfig("srv"))
	lane := fakeSourceOf(t, h).lane
	reportMCP(t, h, "s1", connectedMCP("srv", marotte.MCPSource{}))
	entered, release := holdResets(t, h)

	h.mcpRegistry.NoteMCPCallDisconnected(t.Context(), "", "s1", "srv")
	<-entered
	h.mcpRegistry.NoteMCPCallDisconnected(t.Context(), "", "s1", "srv")
	release()
	joinInflight(h)
	if n := countCalls(lane, methodV3MCPResetServer); n != 1 {
		t.Fatalf("resets sent with one in flight = %d, want 1", n)
	}
	for range 3 {
		reportMCP(t, h, "s1", connectedMCP("srv", marotte.MCPSource{}))
		noteDisconnected(h, "s1")
	}

	if n := countCalls(lane, methodV3MCPResetServer); n != maxSessionAutoResets {
		t.Errorf("resets sent = %d, want %d: the skipped note spent an attempt", n, maxSessionAutoResets)
	}
}

// A server the view does not report connected has its own remedy: its row's Reconnect or Sign in.
func TestMCPCallNotConnected_SkipsAServerNotConnected(t *testing.T) {
	t.Parallel()
	for name, report := range map[string]translate.MCPServerReport{
		"failed":            failedMCP("srv", marotte.MCPSource{}, "boom"),
		"needs_auth":        oauthMCP("srv"),
		"needs_org_sign_in": needsOrgSignInMCP("srv"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHubWithMCPConfig(t, enabledConfig("srv"))
			lane := fakeSourceOf(t, h).lane
			reportMCP(t, h, "s1", connectedMCP("srv", marotte.MCPSource{}))
			reportMCP(t, h, "s1", report)

			noteDisconnected(h, "s1")

			if n := countCalls(lane, methodV3MCPResetServer); n != 0 {
				t.Errorf("resets sent = %d, want none", n)
			}
		})
	}
}

// A new session handed a failed binding retries it once; the session's later failures are shown, not retried.
func TestFirstStatusFailed_ResetsOnce(t *testing.T) {
	t.Parallel()
	h := newHubWithMCPConfig(t, enabledConfig("srv"))
	lane := fakeSourceOf(t, h).lane

	reportMCP(t, h, "s1", failedMCP("srv", marotte.MCPSource{}, "boom"))
	joinInflight(h)
	reportMCP(t, h, "s1", failedMCP("srv", marotte.MCPSource{}, "boom"))
	joinInflight(h)

	if n := countCalls(lane, methodV3MCPResetServer); n != 1 {
		t.Fatalf("resets sent = %d, want 1", n)
	}
	if p := lane.paramsFor(methodV3MCPResetServer); p[marotte.KeySessionID] != marotte.SessionID("s1") || p[keyServerName] != "srv" {
		t.Errorf("reset params = %v, want {sessionId: s1, serverName: srv}", p)
	}
}

// A reset re-mints the authorization URL under a paste in progress, so a sign-in wait is never reset.
func TestFirstStatusFailed_SkipsSignInStates(t *testing.T) {
	t.Parallel()
	for name, report := range map[string]translate.MCPServerReport{
		"needs_auth":        oauthMCP("srv"),
		"needs_org_sign_in": needsOrgSignInMCP("srv"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHubWithMCPConfig(t, enabledConfig("srv"))
			reportMCP(t, h, "s1", report)
			joinInflight(h)

			if n := countCalls(fakeSourceOf(t, h).lane, methodV3MCPResetServer); n != 0 {
				t.Errorf("resets sent = %d, want none", n)
			}
		})
	}
}

// A server the session itself started and saw fail is that session's own failure, not an inherited one.
func TestFirstStatusFailed_ConnectingThenFailedIsNotReset(t *testing.T) {
	t.Parallel()
	h := newHubWithMCPConfig(t, enabledConfig("srv"))
	reportMCP(t, h, "s1", translate.MCPServerReport{Name: "srv", State: translate.MCPReportConnecting})
	reportMCP(t, h, "s1", failedMCP("srv", marotte.MCPSource{}, "boom"))
	joinInflight(h)

	if n := countCalls(fakeSourceOf(t, h).lane, methodV3MCPResetServer); n != 0 {
		t.Errorf("resets sent = %d, want none", n)
	}
}

// A person's Reconnect gives the server a fresh automatic budget in every session.
func TestHandleMCPReconnect_ClearsSessionResetCounts(t *testing.T) {
	t.Parallel()
	h := newHubWithMCPConfig(t, enabledConfig("srv"))
	lane := fakeSourceOf(t, h).lane
	reportMCP(t, h, "s1", connectedMCP("srv", marotte.MCPSource{}))
	for range maxSessionAutoResets {
		noteDisconnected(h, "s1")
		reportMCP(t, h, "s1", connectedMCP("srv", marotte.MCPSource{}))
	}

	if rec := postJSON(h.mcpRegistry.handleReconnect, "/api/mcp/reconnect", `{"server":"srv"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("reconnect = %d %s, want 204", rec.Code, rec.Body.String())
	}
	noteDisconnected(h, "s1")

	if n := countCalls(lane, methodV3MCPResetServer); n != maxSessionAutoResets+2 {
		t.Errorf("resets sent = %d, want %d automatic, the person's and one more", n, maxSessionAutoResets+2)
	}
}

// KAS runs one instance's resets one at a time, so the launch leaves a server being reset alone and spends nothing.
func TestResetFailedForLaunch_SkipsAServerInFlight(t *testing.T) {
	shortenLaunchResetBound(t, 100*time.Millisecond)
	h := newHubWithMCPConfig(t, enabledConfig("srv"))
	lane := fakeSourceOf(t, h).lane
	reportMCP(t, h, "s1", connectedMCP("srv", marotte.MCPSource{}))
	entered, release := holdResets(t, h)
	h.mcpRegistry.NoteMCPCallDisconnected(t.Context(), "", "s1", "srv")
	<-entered
	reportMCP(t, h, "s2", failedMCP("srv", marotte.MCPSource{}, "boom"))

	h.mcpRegistry.resetFailedForLaunch(t.Context())

	release()
	joinInflight(h)
	if n := countCalls(lane, methodV3MCPResetServer); n != 1 {
		t.Errorf("resets sent = %d, want only the one in flight", n)
	}
	h.mcpRegistry.mu.RLock()
	spent := h.mcpRegistry.launchResets["srv"]
	h.mcpRegistry.mu.RUnlock()
	if spent != 0 {
		t.Errorf("launch resets counted = %d, want 0", spent)
	}
}
