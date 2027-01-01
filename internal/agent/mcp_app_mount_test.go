package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
)

const getResource = "_kiro/mcp/getResource"

// mcpAppHub is a hub with chat c1, its session open on br when open is set.
func mcpAppHub(t *testing.T, open bool) (*Runtime, *testChatStore, *fakeBridge) {
	t.Helper()
	h, cs, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	seedChat(t, cs, "c1")
	if open {
		if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
			t.Fatalf("Setup: OpenBridge: %v", err)
		}
	}
	return h, cs, br
}

// seedAppTurn writes one closed turn in c1 holding the call callID with app's view, and answers the turn id.
func seedAppTurn(t *testing.T, cs *testChatStore, callID string, app *marotte.ToolMcpApp) string {
	t.Helper()
	return seedAppTurnIn(t, cs, "", callID, app)
}

// seedAppTurnIn is seedAppTurn with the call in lane, the turn bound to c1's current session as a prompt's is.
func seedAppTurnIn(t *testing.T, cs *testChatStore, lane, callID string, app *marotte.ToolMcpApp) string {
	t.Helper()
	c, _, err := cs.Lookup(t.Context(), "c1")
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	session := ""
	if c != nil {
		session = c.ACPSessionID
	}
	return seedAppTurnWith(t, cs, lane, callID, app, session)
}

// seedAppTurnWith is seedAppTurnIn with the turn bound to session when it is set, else naming none.
func seedAppTurnWith(t *testing.T, cs *testChatStore, lane, callID string, app *marotte.ToolMcpApp, session string) string {
	t.Helper()
	return seedAppTurnOpenedOn(t, cs, lane, callID, app, "", session)
}

// seedAppTurnOpenedOn writes the turn with openSession on its turn_open, as a replayed or wire turn's is, and a
// turn_bind naming bindSession when it is set.
func seedAppTurnOpenedOn(t *testing.T, cs *testChatStore, lane, callID string, app *marotte.ToolMcpApp, openSession, session string) string {
	t.Helper()
	ctx := t.Context()
	opened, err := cs.OpenTurn(ctx, "c1", &chat.TurnSpec{
		Source:    marotte.TurnSourcePrompt.Name(),
		Prompt:    &marotte.EntryPrompt{ID: ids.NewMessageID(), Text: "chart it"},
		SessionID: openSession,
	}, nil)
	if err != nil {
		t.Fatalf("OpenTurn: %v", err)
	}
	entries := appCallEntries(t, opened.Turn, lane, callID,
		marotte.EntryToolCall{Input: json.RawMessage(`{"q":1}`)}, marotte.EntryToolResult{McpApp: app})
	if session != "" {
		entries = append([]marotte.Entry{{
			ID: opened.Turn + ":bind", Turn: opened.Turn, Kind: marotte.EntryKindTurnBind,
			Payload: mustJSON(t, marotte.EntryTurnBind{KASMessageID: "kas-1", SessionID: session}),
		}}, entries...)
	}
	entries = append(entries, marotte.Entry{
		ID: opened.Turn + ":close", Turn: opened.Turn, Kind: marotte.EntryKindTurnClose,
		Payload: mustJSON(t, marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	})
	for i := range entries {
		if err := cs.Append(ctx, "c1", &entries[i]); err != nil {
			t.Fatalf("append %s: %v", entries[i].Kind, err)
		}
	}
	return opened.Turn
}

func mcpAppRequest(t *testing.T, h *Runtime, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	h.registerMcpAppRoutes(mux)
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec, req)
	return rec
}

func mountApp(t *testing.T, h *Runtime, turn, callID string) (marotte.McpAppMount, *httptest.ResponseRecorder) {
	t.Helper()
	rec := mcpAppRequest(t, h, http.MethodPost, "/api/chats/c1/mcp-apps",
		`{"turn":"`+turn+`","tool_call_id":"`+callID+`"}`)
	var out marotte.McpAppMount
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %s: %v", rec.Body.String(), err)
		}
	}
	return out, rec
}

func viewResource(html string) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{"contents": []any{
		map[string]any{"uri": "ui://srv/chart", "mimeType": "text/plain", "text": "not the view"},
		map[string]any{"uri": "ui://srv/chart", "mimeType": "text/html;profile=mcp-app", "text": html},
	}})
	return raw
}

// mountOf is the live mount id names, nil when the table holds none.
func mountOf(h *Runtime, id string) *mcpAppMount {
	h.mcpApps.mu.Lock()
	defer h.mcpApps.mu.Unlock()
	return h.mcpApps.byID[id]
}

func mountEnded(m *mcpAppMount) bool {
	select {
	case <-m.ctx.Done():
		return true
	default:
		return false
	}
}

func TestMcpAppMount_ReadsTheViewOfTheExactCallThroughItsAppToolCallID(t *testing.T) {
	h, cs, br := mcpAppHub(t, true)
	turn := seedAppTurn(t, cs, "call-1", chartApp())
	br.setCallResult(getResource, viewResource("<p>chart</p>"))

	got, rec := mountApp(t, h, turn, "call-1")

	if rec.Code != http.StatusOK || got.Fallback != "" {
		t.Fatalf("answer = %d %s, want a mount", rec.Code, rec.Body.String())
	}
	p := br.paramsFor(getResource)
	if fmt.Sprint(p["sessionId"]) != string(br.SessionID()) || p["serverName"] != "srv" || p["uri"] != "ui://srv/chart" ||
		p["appToolCallId"] != "call-1" || len(p) != 4 {
		t.Errorf("getResource params = %v, want the chat's session, server srv, its uri and appToolCallId call-1", p)
	}
	if got.Mount == "" || got.Token == "" || got.Nonce == "" || got.Token == got.Nonce || got.Mount == got.Token {
		t.Errorf("mount %q token %q nonce %q, want three distinct values", got.Mount, got.Token, got.Nonce)
	}
	for name, v := range map[string]string{"token": got.Token, "nonce": got.Nonce} {
		if b, err := base64.RawURLEncoding.DecodeString(v); err != nil || len(b) != 32 {
			t.Errorf("%s %q, want 32 random bytes in base64url", name, v)
		}
	}
	if got.Tool != "chart" || got.Server != "srv" || got.Payload == nil ||
		string(got.Payload.Arguments) != `{"q":1}` || string(got.Payload.Result) != `{"content":[{"type":"text","text":"ok"}]}` {
		t.Errorf("reply = %+v, want tool chart on srv with the call's arguments and result", got)
	}
	if got.Unattended {
		t.Errorf("a person's chat mounted unattended, want its view free to suggest a message")
	}
	m := mountOf(h, got.Mount)
	if m == nil || string(m.html) != "<p>chart</p>" || m.chat != "c1" || m.turn != turn || m.callID != "call-1" ||
		m.server != "srv" || m.tool != "chart" || m.token != got.Token || m.nonce != got.Nonce {
		t.Errorf("mount record = %+v, want the call's view and binding", m)
	}
}

func TestMcpAppMount_ARecurringCallIDFallsBackWithoutAResourceRead(t *testing.T) {
	h, cs, br := mcpAppHub(t, true)
	other := chartApp()
	other.ServerName = "other"
	first := seedAppTurn(t, cs, "call-1", chartApp())
	second := seedAppTurn(t, cs, "call-1", other)
	br.setCallResult(getResource, viewResource("<p>chart</p>"))

	for _, turn := range []string{first, second} {
		got, rec := mountApp(t, h, turn, "call-1")
		if rec.Code != http.StatusOK || got.Fallback != "ambiguous-call" || got.Reason == "" ||
			got.Mount != "" || got.Token != "" || got.Payload != nil {
			t.Errorf("turn %s: answer = %d %s, want only the ambiguous-call fallback", turn, rec.Code, rec.Body.String())
		}
	}
	if slices.Contains(br.callLog(), getResource) {
		t.Errorf("calls %v, want no getResource", br.callLog())
	}
}

func TestMcpAppMount_FallsBackWhenTheViewCannotBeRead(t *testing.T) {
	big := strings.Repeat("x", 2<<20+1)
	for name, tc := range map[string]struct {
		resource json.RawMessage
		refusal  *marotte.RPCError
		want     string
		reason   string
	}{
		"refused": {refusal: &marotte.RPCError{Code: -32602, Message: "other-server"}, want: "resource-refused", reason: "other-server"},
		"over the engine's limit": {
			refusal: tooLargeForAnApp(17825792, 16711680), want: "resource-refused",
			reason: "17825792 bytes, over the 16711680-byte limit",
		},
		"no app mime":   {resource: json.RawMessage(`{"contents":[{"uri":"ui://srv/chart","mimeType":"text/html","text":"<p>x</p>"}]}`), want: "no-view"},
		"no contents":   {resource: json.RawMessage(`{"contents":[]}`), want: "no-view"},
		"bad blob":      {resource: json.RawMessage(`{"contents":[{"mimeType":"text/html;profile=mcp-app","blob":"%%%"}]}`), want: "no-view"},
		"over 2 MiB":    {resource: viewResource(big), want: "too-large"},
		"not an object": {resource: json.RawMessage(`[1]`), want: "resource-failed"},
	} {
		t.Run(name, func(t *testing.T) {
			h, cs, br := mcpAppHub(t, true)
			turn := seedAppTurn(t, cs, "call-1", chartApp())
			if tc.refusal != nil {
				br.mu.Lock()
				br.callRPCErrs = map[string]*marotte.RPCError{getResource: tc.refusal}
				br.mu.Unlock()
			} else {
				br.setCallResult(getResource, tc.resource)
			}

			got, rec := mountApp(t, h, turn, "call-1")

			if rec.Code != http.StatusOK || got.Fallback != tc.want || got.Reason == "" || got.Mount != "" {
				t.Fatalf("answer = %d %s, want fallback %s", rec.Code, rec.Body.String(), tc.want)
			}
			if tc.reason != "" && !strings.Contains(got.Reason, tc.reason) {
				t.Errorf("reason %q, want kiro-cli's message %q", got.Reason, tc.reason)
			}
			h.mcpApps.mu.Lock()
			n := len(h.mcpApps.byID)
			h.mcpApps.mu.Unlock()
			if n != 0 {
				t.Errorf("%d mounts held, want none", n)
			}
		})
	}
}

func TestMcpAppMount_ABlobViewIsDecoded(t *testing.T) {
	h, cs, br := mcpAppHub(t, true)
	turn := seedAppTurn(t, cs, "call-1", chartApp())
	br.setCallResult(getResource, json.RawMessage(`{"contents":[{"mimeType":"text/html;profile=mcp-app","blob":"`+
		base64.StdEncoding.EncodeToString([]byte("<p>blob</p>"))+`"}]}`))

	got, rec := mountApp(t, h, turn, "call-1")

	if rec.Code != http.StatusOK || got.Mount == "" {
		t.Fatalf("answer = %d %s, want a mount", rec.Code, rec.Body.String())
	}
	if m := mountOf(h, got.Mount); m == nil || string(m.html) != "<p>blob</p>" {
		t.Errorf("mount html = %q, want the decoded blob", m.html)
	}
}

func TestMcpAppMount_AChatWithNoOpenSessionFallsBack(t *testing.T) {
	h, cs, br := mcpAppHub(t, false)
	turn := seedAppTurn(t, cs, "call-1", chartApp())

	got, rec := mountApp(t, h, turn, "call-1")

	if rec.Code != http.StatusOK || got.Fallback != "no-session" || got.Reason == "" {
		t.Fatalf("answer = %d %s, want the no-session fallback", rec.Code, rec.Body.String())
	}
	if slices.Contains(br.callLog(), getResource) {
		t.Errorf("calls %v, want no getResource", br.callLog())
	}
}

func TestMcpAppMount_ATurnOnTheCurrentSessionMounts(t *testing.T) {
	h, cs, br := mcpAppHub(t, true)
	turn := seedAppTurnWith(t, cs, "", "call-1", chartApp(), string(br.SessionID()))
	br.setCallResult(getResource, viewResource("<p>chart</p>"))

	got, rec := mountApp(t, h, turn, "call-1")

	if rec.Code != http.StatusOK || got.Fallback != "" || got.Mount == "" {
		t.Fatalf("answer = %d %s, want a mount", rec.Code, rec.Body.String())
	}
}

func TestMcpAppMount_ATurnOnAnEarlierSessionFallsBackWithoutAResourceRead(t *testing.T) {
	h, cs, br := mcpAppHub(t, true)
	turn := seedAppTurnWith(t, cs, "", "call-1", chartApp(), "replaced-session")
	br.setCallResult(getResource, viewResource("<p>chart</p>"))

	got, rec := mountApp(t, h, turn, "call-1")

	if rec.Code != http.StatusOK || got.Fallback != "session-replaced" || got.Reason == "" {
		t.Fatalf("answer = %d %s, want the session-replaced fallback", rec.Code, rec.Body.String())
	}
	if slices.Contains(br.callLog(), getResource) {
		t.Errorf("calls %v, want no getResource", br.callLog())
	}
}

func TestMcpAppMount_AReplayedTurnFromARetiredSessionFallsBackWithoutAResourceRead(t *testing.T) {
	h, cs, br := mcpAppHub(t, true)
	turn := seedAppTurnOpenedOn(t, cs, "", "call-1", chartApp(), "retired-session", "")
	br.setCallResult(getResource, viewResource("<p>chart</p>"))

	got, rec := mountApp(t, h, turn, "call-1")

	if rec.Code != http.StatusOK || got.Fallback != "session-replaced" {
		t.Fatalf("answer = %d %s, want the session-replaced fallback", rec.Code, rec.Body.String())
	}
	if slices.Contains(br.callLog(), getResource) {
		t.Errorf("calls %v, want no getResource", br.callLog())
	}
}

func TestMcpAppMount_AReplayedTurnOnTheCurrentSessionMounts(t *testing.T) {
	h, cs, br := mcpAppHub(t, true)
	turn := seedAppTurnOpenedOn(t, cs, "", "call-1", chartApp(), string(br.SessionID()), "")
	br.setCallResult(getResource, viewResource("<p>chart</p>"))

	got, rec := mountApp(t, h, turn, "call-1")

	if rec.Code != http.StatusOK || got.Fallback != "" || got.Mount == "" {
		t.Fatalf("answer = %d %s, want a mount", rec.Code, rec.Body.String())
	}
}

func TestMcpAppMount_ATurnNamingNoSessionFallsBackWithoutAResourceRead(t *testing.T) {
	h, cs, br := mcpAppHub(t, true)
	turn := seedAppTurnWith(t, cs, "", "call-1", chartApp(), "")
	br.setCallResult(getResource, viewResource("<p>chart</p>"))

	got, rec := mountApp(t, h, turn, "call-1")

	if rec.Code != http.StatusOK || got.Fallback != "session-replaced" {
		t.Fatalf("answer = %d %s, want the session-replaced fallback", rec.Code, rec.Body.String())
	}
	if slices.Contains(br.callLog(), getResource) {
		t.Errorf("calls %v, want no getResource", br.callLog())
	}
}

func TestMcpAppMount_RetiringTheSessionEndsTheChatsMounts(t *testing.T) {
	h, cs, br := mcpAppHub(t, true)
	turn := seedAppTurn(t, cs, "call-1", chartApp())
	br.setCallResult(getResource, viewResource("<p>chart</p>"))
	got, rec := mountApp(t, h, turn, "call-1")
	m := mountOf(h, got.Mount)
	if rec.Code != http.StatusOK || m == nil {
		t.Fatalf("answer = %d %s, want a mount", rec.Code, rec.Body.String())
	}

	c, _, err := cs.Lookup(t.Context(), "c1")
	if err != nil || c == nil || c.ACPSessionID == "" {
		t.Fatalf("Setup: Lookup = %v, %v, want c1 on a session", c, err)
	}
	if err := h.coord.retireSession(t.Context(), "c1", c.ACPSessionID, marotte.ContextResetLoadFailed, false, nil); err != nil {
		t.Fatalf("retireSession: %v", err)
	}

	if mountOf(h, got.Mount) != nil || !mountEnded(m) {
		t.Error("the mount outlived its session's retirement, want it ended")
	}
}

func TestMcpAppMount_ABotChatsViewIsMountedUnattended(t *testing.T) {
	h, cs, br := mcpAppHub(t, true)
	turn := seedAppTurn(t, cs, "call-1", chartApp())
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Bot = &marotte.Bot{Goal: "Watch the build.", StartedAt: 1}
		return true
	}); err != nil {
		t.Fatalf("Setup: make c1 a Bot: %v", err)
	}
	br.setCallResult(getResource, viewResource("<p>chart</p>"))

	got, rec := mountApp(t, h, turn, "call-1")

	if rec.Code != http.StatusOK || got.Mount == "" || !got.Unattended {
		t.Errorf("answer = %d %s, want a mount marked unattended", rec.Code, rec.Body.String())
	}
}

func TestMcpAppMount_RefusesARequestNamingNoAppView(t *testing.T) {
	h, cs, _ := mcpAppHub(t, true)
	turn := seedAppTurn(t, cs, "call-1", chartApp())
	for name, tc := range map[string]struct {
		target, body string
		want         int
	}{
		"another call": {"/api/chats/c1/mcp-apps", `{"turn":"` + turn + `","tool_call_id":"call-2"}`, http.StatusNotFound},
		"another turn": {"/api/chats/c1/mcp-apps", `{"turn":"t-9","tool_call_id":"call-1"}`, http.StatusNotFound},
		"unknown chat": {"/api/chats/c9/mcp-apps", `{"turn":"` + turn + `","tool_call_id":"call-1"}`, http.StatusNotFound},
		"bad chat":     {"/api/chats/c%20x/mcp-apps", `{"turn":"` + turn + `","tool_call_id":"call-1"}`, http.StatusBadRequest},
		"no turn":      {"/api/chats/c1/mcp-apps", `{"tool_call_id":"call-1"}`, http.StatusBadRequest},
		"bad call id":  {"/api/chats/c1/mcp-apps", `{"turn":"` + turn + `","tool_call_id":" call-1"}`, http.StatusBadRequest},
		"not json":     {"/api/chats/c1/mcp-apps", `{`, http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			rec := mcpAppRequest(t, h, http.MethodPost, tc.target, tc.body)
			if rec.Code != tc.want {
				t.Errorf("answer = %d %s, want %d", rec.Code, rec.Body.String(), tc.want)
			}
		})
	}
}

func goneCode(t *testing.T, rec *httptest.ResponseRecorder) bool {
	t.Helper()
	var body map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code == 410 && body["code"] == "mount-gone" && body["error"] != ""
}

func TestMcpAppMount_KeepAliveAndDispose(t *testing.T) {
	h, cs, br := mcpAppHub(t, true)
	turn := seedAppTurn(t, cs, "call-1", chartApp())
	br.setCallResult(getResource, viewResource("<p>chart</p>"))
	got, _ := mountApp(t, h, turn, "call-1")
	m := mountOf(h, got.Mount)

	if rec := mcpAppRequest(t, h, http.MethodPut, "/api/mcp-apps/"+got.Mount, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("keep-alive = %d %s, want 204", rec.Code, rec.Body.String())
	}
	if rec := mcpAppRequest(t, h, http.MethodDelete, "/api/mcp-apps/"+got.Mount, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("dispose = %d %s, want 204", rec.Code, rec.Body.String())
	}
	if !mountEnded(m) || mountOf(h, got.Mount) != nil {
		t.Errorf("after dispose the mount is held or its calls run on")
	}
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		if rec := mcpAppRequest(t, h, method, "/api/mcp-apps/"+got.Mount, ""); !goneCode(t, rec) {
			t.Errorf("%s after dispose = %d %s, want 410 mount-gone", method, rec.Code, rec.Body.String())
		}
	}
	if rec := mcpAppRequest(t, h, http.MethodPut, "/api/mcp-apps/never", ""); !goneCode(t, rec) {
		t.Errorf("unknown mount = %d %s, want 410 mount-gone", rec.Code, rec.Body.String())
	}
}

func TestMcpAppMount_AnIdleMountExpiresAndAKeepAliveHoldsIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, cs, br := mcpAppHub(t, true)
		h.mcpApps.idle = 150 * time.Millisecond
		turn := seedAppTurn(t, cs, "call-1", chartApp())
		br.setCallResult(getResource, viewResource("<p>chart</p>"))
		kept, _ := mountApp(t, h, turn, "call-1")
		idle, _ := mountApp(t, h, turn, "call-1")
		idleMount := mountOf(h, idle.Mount)

		deadline := time.Now().Add(400 * time.Millisecond)
		for time.Now().Before(deadline) {
			if rec := mcpAppRequest(t, h, http.MethodPut, "/api/mcp-apps/"+kept.Mount, ""); rec.Code != http.StatusNoContent {
				t.Fatalf("keep-alive = %d, want 204 while it is kept alive", rec.Code)
			}
			time.Sleep(40 * time.Millisecond)
		}

		synctest.Wait()
		if !mountEnded(idleMount) || mountOf(h, idle.Mount) != nil {
			t.Errorf("the idle mount is still held after its idle time")
		}
		if rec := mcpAppRequest(t, h, http.MethodPut, "/api/mcp-apps/"+idle.Mount, ""); !goneCode(t, rec) {
			t.Errorf("expired mount = %d %s, want 410 mount-gone", rec.Code, rec.Body.String())
		}
		if m := mountOf(h, kept.Mount); m == nil || mountEnded(m) {
			t.Errorf("the kept-alive mount expired")
		}
	})
}

// ageMount moves the live mount id's last touch d into the past.
func ageMount(h *Runtime, id string, d time.Duration) {
	h.mcpApps.mu.Lock()
	defer h.mcpApps.mu.Unlock()
	m := h.mcpApps.byID[id]
	m.last = m.last.Add(-d)
}

// mountMany mounts the call n times and answers the mount ids, oldest first.
func mountMany(t *testing.T, h *Runtime, turn string, n int) []string {
	t.Helper()
	var mounts []string
	for range n {
		got, rec := mountApp(t, h, turn, "call-1")
		if got.Mount == "" {
			t.Fatalf("mount = %d %s", rec.Code, rec.Body.String())
		}
		mounts = append(mounts, got.Mount)
	}
	return mounts
}

func TestMcpAppMount_ANinthMountEvictsTheLeastRecentlyTouchedOffScreenMount(t *testing.T) {
	h, cs, br := mcpAppHub(t, true)
	turn := seedAppTurn(t, cs, "call-1", chartApp())
	br.setCallResult(getResource, viewResource("<p>chart</p>"))
	mounts := mountMany(t, h, turn, 8)
	ageMount(h, mounts[0], mcpAppLive)
	ageMount(h, mounts[1], mcpAppLive+time.Minute)

	mountMany(t, h, turn, 1)

	if mountOf(h, mounts[1]) != nil {
		t.Error("the least recently touched mount is still held after a ninth")
	}
	if rec := mcpAppRequest(t, h, http.MethodPut, "/api/mcp-apps/"+mounts[1], ""); !goneCode(t, rec) {
		t.Errorf("evicted mount = %d, want 410 mount-gone", rec.Code)
	}
	for _, id := range append([]string{mounts[0]}, mounts[2:]...) {
		if m := mountOf(h, id); m == nil || mountEnded(m) {
			t.Errorf("mount %s was evicted, want only the least recently touched", id)
		}
	}
}

func TestMcpAppMount_ANinthMountKeepsEveryMountOnScreen(t *testing.T) {
	h, cs, br := mcpAppHub(t, true)
	turn := seedAppTurn(t, cs, "call-1", chartApp())
	br.setCallResult(getResource, viewResource("<p>chart</p>"))

	mounts := mountMany(t, h, turn, 9)

	for _, id := range mounts {
		if m := mountOf(h, id); m == nil || mountEnded(m) {
			t.Errorf("mount %s was evicted while on screen", id)
		}
	}
}

func TestMcpAppMount_PastTheCapTheLeastRecentlyTouchedGoes(t *testing.T) {
	h, cs, br := mcpAppHub(t, true)
	turn := seedAppTurn(t, cs, "call-1", chartApp())
	br.setCallResult(getResource, viewResource("<p>chart</p>"))
	mounts := mountMany(t, h, turn, mcpAppMountsCap)
	if rec := mcpAppRequest(t, h, http.MethodPut, "/api/mcp-apps/"+mounts[0], ""); rec.Code != http.StatusNoContent {
		t.Fatalf("keep-alive = %d, want 204", rec.Code)
	}

	mountMany(t, h, turn, 1)

	if mountOf(h, mounts[0]) == nil {
		t.Error("the kept-alive first mount was evicted")
	}
	if mountOf(h, mounts[1]) != nil {
		t.Error("the least recently touched mount is still held past the cap")
	}
}

func TestOpenWireTurn_NamesTheChatsSessionOnItsTurnOpen(t *testing.T) {
	h, cs, _ := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	cs.seed(t, "c1", func(c *marotte.Chat) { c.Name = "A"; c.RecordSession("s-live") })
	h.coord.turns.testLifecycle("c1")

	turn := h.coord.openWireTurn(t.Context(), "c1", "k-1", true)
	if turn == nil {
		t.Fatal("openWireTurn refused the turn")
	}

	if got := turnSession(logOf(t, cs, "c1"), turn.ID); got != "s-live" {
		t.Errorf("wire turn's session = %q, want s-live", got)
	}
}

func TestMcpAppMount_ARewindWhileTheViewIsReadFallsBack(t *testing.T) {
	h, cs, br := mcpAppHub(t, true)
	turn := seedAppTurn(t, cs, "call-1", chartApp())
	br.mu.Lock()
	br.onCallFails = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
		if method != getResource {
			return nil, nil, false, nil
		}
		if _, _, err := cs.Revert(context.Background(), "c1", turn, ""); err != nil {
			t.Errorf("Setup: revert: %v", err)
		}
		return viewResource("<p>chart</p>"), nil, true, nil
	}
	br.mu.Unlock()

	got, rec := mountApp(t, h, turn, "call-1")

	if got.Fallback != mcpAppReplaced || got.Mount != "" {
		t.Errorf("mount = %d %s, want the session-replaced fallback", rec.Code, rec.Body.String())
	}
}
