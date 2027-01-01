package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// consentCard is a live mount of call-1's view in c1, whose session is open on the returned bridge.
func consentCard(t *testing.T) (*Runtime, *testChatStore, *fakeBridge, *mcpAppMount) {
	t.Helper()
	h, cs, br := mcpAppHub(t, true)
	turn := seedAppTurnIn(t, cs, "", "call-1", chartApp())
	br.setCallResult(getResource, viewResource("<p>chart</p>"))
	got, rec := mountApp(t, h, turn, "call-1")
	m := mountOf(h, got.Mount)
	if m == nil {
		t.Fatalf("mount = %d %s, want a live mount", rec.Code, rec.Body.String())
	}
	return h, cs, br, m
}

func explainReply(effect string, explicit bool) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{
		"capability": "mcp", "resource": "srv/refresh", "effect": effect, "isExplicitAsk": explicit,
	})
	return raw
}

func TestMcpAppConsent_FollowsTheChatSessionsVerdictForTheServersTool(t *testing.T) {
	cases := []struct {
		name     string
		effect   string
		explicit bool
		want     appCallVerdict
	}{
		{"allow", "allow", false, appCallAllow},
		{"deny", "deny", false, appCallDeny},
		{"ask", "ask", false, appCallAsk},
		{"an explicit ask over allow", "allow", true, appCallAsk},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, _, fb, m := consentCard(t)
			fb.setCallResult(methodV3PermissionsExplain, explainReply(tc.effect, tc.explicit))

			got, by, err := h.mcpAppConsent(t.Context(), m, "refresh")
			if err != nil {
				t.Fatalf("mcpAppConsent: %v", err)
			}
			if got != tc.want || by != marotte.AppCallByPolicy {
				t.Errorf("consent = %v by %q, want %v by policy", got, by, tc.want)
			}
			p := fb.paramsFor(methodV3PermissionsExplain)
			if p[marotte.KeySessionID] == nil || p[marotte.KeySessionID] == marotte.SessionID("") ||
				p["capability"] != "mcp" || p["resource"] != "srv/refresh" || len(p) != 3 {
				t.Errorf("explain params = %+v, want the chat's session, capability mcp, resource srv/refresh", p)
			}
		})
	}
}

func TestMcpAppConsent_ABotChatIsDeniedWithoutAnExplain(t *testing.T) {
	h, cs, fb, m := consentCard(t)
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Bot = &marotte.Bot{Goal: "Watch the build.", StartedAt: 1}
		return true
	}); err != nil {
		t.Fatalf("Setup: make c1 a Bot: %v", err)
	}
	fb.setCallResult(methodV3PermissionsExplain, explainReply("allow", false))

	got, by, err := h.mcpAppConsent(t.Context(), m, "refresh")
	if err != nil || got != appCallDeny || by != marotte.AppCallByBotFloor {
		t.Errorf("consent = %v by %q (%v), want deny by bot-floor", got, by, err)
	}
	if p := fb.paramsFor(methodV3PermissionsExplain); p != nil {
		t.Errorf("a Bot chat's app call sent explain %+v", p)
	}
}

func TestMcpAppConsent_AnExplainFailureIsAnError(t *testing.T) {
	h, _, fb, m := consentCard(t)
	fb.setCallResult(methodV3PermissionsExplain, json.RawMessage(`not json`))
	if _, _, err := h.mcpAppConsent(t.Context(), m, "refresh"); err == nil {
		t.Error("an unparsable explain reply should be an error, never a verdict")
	}
}

const (
	callTool       = "_kiro/mcp/callTool"
	cancelCallTool = "_kiro/mcp/cancelCallTool"
)

// appCallRequest serves one request to the MCP App routes on ctx, which the test may end as a client abort does.
func appCallRequest(ctx context.Context, h *Runtime, method, target, body string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	h.registerMcpAppRoutes(mux)
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec, req)
	return rec
}

// callLines is a view call's NDJSON answer.
func callLines(t *testing.T, rec *httptest.ResponseRecorder) []marotte.McpAppCallLine {
	t.Helper()
	var out []marotte.McpAppCallLine
	for line := range strings.Lines(rec.Body.String()) {
		var l marotte.McpAppCallLine
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			t.Fatalf("decode line %q: %v", line, err)
		}
		out = append(out, l)
	}
	return out
}

// viewCall posts one tools/call of m's view and answers its NDJSON lines.
func viewCall(ctx context.Context, t *testing.T, h *Runtime, m *mcpAppMount, body string) []marotte.McpAppCallLine {
	t.Helper()
	rec := appCallRequest(ctx, h, http.MethodPost, "/api/mcp-apps/"+m.id+"/calls", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("call = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/x-ndjson" {
		t.Errorf("Content-Type = %q, want application/x-ndjson", ct)
	}
	return callLines(t, rec)
}

// onlyAppCall is c1's one view call as its rows end it: a single row, or a started row and its end row.
func onlyAppCall(t *testing.T, cs *testChatStore) marotte.EntryAppCall {
	t.Helper()
	calls, counters := appCallsOf(t, cs)
	if len(counters) != 0 || len(calls) == 0 || len(calls) > 2 {
		t.Fatalf("app_call entries = %d rows, %d counters, want one call", len(calls), len(counters))
	}
	var first, last marotte.EntryAppCall
	decodePayload(t, calls[0], &first)
	decodePayload(t, calls[len(calls)-1], &last)
	if len(calls) == 2 && (first.Status != marotte.AppCallStarted || first.CallID != last.CallID ||
		calls[0].ID != marotte.AppCallID(first.CallID) || calls[1].ID != marotte.AppCallEndID(first.CallID)) {
		t.Fatalf("app_call rows = %+v then %+v, want a started row and its end row", first, last)
	}
	return last
}

// moveChatOn makes a liveness decision for c1, as a turn opening or closing does.
func moveChatOn(t *testing.T, h *Runtime) {
	t.Helper()
	lc, err := h.coord.turns.lifecycleAt(t.Context(), "c1", 0)
	if err != nil {
		t.Fatalf("lifecycleAt: %v", err)
	}
	lc.mu.Lock()
	lc.setLiveLocked(lc.own, lc.pending, lc.reserved)
	lc.mu.Unlock()
}

// appCallStates is every app_call_state the hub broadcast, in order.
func appCallStates(t *testing.T, h *Runtime) []marotte.AppCallStatePayload {
	t.Helper()
	var out []marotte.AppCallStatePayload
	for _, e := range bufferedSince(h, 0) {
		var msg struct {
			Payload marotte.AppCallStatePayload `json:"payload"`
			Type    marotte.EventType           `json:"type"`
			ChatID  marotte.ChatID              `json:"chat_id"`
		}
		if json.Unmarshal(e.Event.Data, &msg) != nil || msg.Type != marotte.EventAppCallState {
			continue
		}
		if msg.ChatID != "c1" {
			t.Errorf("app_call_state chat = %q, want c1", msg.ChatID)
		}
		out = append(out, msg.Payload)
	}
	return out
}

// awaitAppCallState waits for the first app_call_state with status.
func awaitAppCallState(t *testing.T, h *Runtime, status marotte.AppCallStatus) marotte.AppCallStatePayload {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, s := range appCallStates(t, h) {
			if s.Status == status {
				return s
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no app_call_state %s", status)
	return marotte.AppCallStatePayload{}
}

func isErrorResult(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var r struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(raw, &r); err != nil || !r.IsError || len(r.Content) != 1 {
		t.Fatalf("result = %s, want one text with isError", raw)
	}
	return r.Content[0].Text
}

func TestMcpAppCall_AnAllowedCallRunsOnTheMountsSessionServerAndCard(t *testing.T) {
	h, cs, fb, m := consentCard(t)
	fb.setCallResult(methodV3PermissionsExplain, explainReply("allow", false))
	result := `{"content":[{"type":"text","text":"7"}]}`
	fb.setCallResult(callTool, json.RawMessage(result))

	lines := viewCall(t.Context(), t, h, m, `{"name":"refresh","arguments":{"x":1}}`)

	if len(lines) != 1 || string(lines[0].Result) != result || lines[0].Error != nil {
		t.Fatalf("lines = %+v, want the tool's result passed through", lines)
	}
	p := fb.paramsFor(callTool)
	callID, _ := p["callId"].(string)
	args, _ := json.Marshal(p["arguments"])
	if p[marotte.KeySessionID] == nil || p["serverName"] != "srv" || p["toolName"] != "refresh" ||
		p["appToolCallId"] != "call-1" || callID == "" || string(args) != `{"x":1}` || len(p) != 6 {
		t.Errorf("callTool params = %+v, want the mount's session, server and call with a fresh callId", p)
	}
	rec := onlyAppCall(t, cs)
	if rec.CallID != callID || rec.Tool != "refresh" || rec.DecidedBy != marotte.AppCallByPolicy ||
		rec.Status != marotte.AppCallDone || string(rec.ArgumentsPreview) != `{"x":1}` ||
		rec.ResultBytes != len(result) || rec.CancelSent {
		t.Errorf("app_call = %+v, want done by policy with its call id, arguments and result size", rec)
	}
	state := marotte.AppCallStatePayload{Turn: m.turn, ToolCallID: "call-1", CallID: callID, Tool: "refresh"}
	running, done := state, state
	running.Status, done.Status = marotte.AppCallRunning, marotte.AppCallDone
	if states := appCallStates(t, h); len(states) != 2 || states[0] != running || states[1] != done {
		t.Errorf("app_call_state = %+v, want running then done for the call", states)
	}
}

func TestMcpAppCall_AMountFromAnotherSessionNeverReachesTheEngine(t *testing.T) {
	h, cs, fb, m := consentCard(t)
	fb.setCallResult(methodV3PermissionsExplain, explainReply("allow", false))
	fb.setCallResult(callTool, json.RawMessage(`{"content":[]}`))
	h.mcpApps.mu.Lock()
	m.session = "retired-session"
	h.mcpApps.mu.Unlock()

	lines := viewCall(t.Context(), t, h, m, `{"name":"refresh","arguments":{}}`)

	if len(lines) != 1 || lines[0].Error == nil {
		t.Fatalf("lines = %+v, want an error", lines)
	}
	if fb.called(callTool) {
		t.Error("a call from another session's mount reached callTool")
	}
	if rec := onlyAppCall(t, cs); rec.Status != marotte.AppCallError {
		t.Errorf("app_call = %+v, want an error", rec)
	}
}

func TestMcpAppCall_AnOmittedArgumentsIsAnEmptyObject(t *testing.T) {
	h, _, fb, m := consentCard(t)
	fb.setCallResult(methodV3PermissionsExplain, explainReply("allow", false))
	fb.setCallResult(callTool, json.RawMessage(`{"content":[]}`))

	viewCall(t.Context(), t, h, m, `{"name":"refresh"}`)

	if args, _ := json.Marshal(fb.paramsFor(callTool)["arguments"]); string(args) != `{}` {
		t.Errorf("arguments = %s, want {}", args)
	}
}

func TestMcpAppCall_ADeniedCallNeverReachesTheEngine(t *testing.T) {
	h, cs, fb, m := consentCard(t)
	fb.setCallResult(methodV3PermissionsExplain, explainReply("deny", false))

	lines := viewCall(t.Context(), t, h, m, `{"name":"refresh","arguments":{}}`)

	if len(lines) != 1 || isErrorResult(t, lines[0].Result) != "Denied by the chat's permission policy." {
		t.Errorf("lines = %+v, want a denied isError result", lines)
	}
	if fb.called(callTool) {
		t.Error("a denied call reached callTool")
	}
	if rec := onlyAppCall(t, cs); rec.Status != marotte.AppCallDenied || rec.DecidedBy != marotte.AppCallByPolicy {
		t.Errorf("app_call = %+v, want denied by policy", rec)
	}
	if states := appCallStates(t, h); len(states) != 1 || states[0].Status != marotte.AppCallDenied {
		t.Errorf("a denied call broadcast %+v, want only its denied end", states)
	}
}

func TestMcpAppCall_AnUnreadablePolicyIsAnErrorWithoutACall(t *testing.T) {
	h, cs, fb, m := consentCard(t)
	fb.setCallResult(methodV3PermissionsExplain, json.RawMessage(`not json`))

	lines := viewCall(t.Context(), t, h, m, `{"name":"refresh"}`)

	if len(lines) != 1 || lines[0].Error == nil || lines[0].Error.Code != marotte.RPCCodeInternal {
		t.Errorf("lines = %+v, want an internal error", lines)
	}
	if fb.called(callTool) {
		t.Error("a call with no verdict reached callTool")
	}
	if rec := onlyAppCall(t, cs); rec.Status != marotte.AppCallError {
		t.Errorf("app_call = %+v, want error", rec)
	}
}

func TestMcpAppCall_AnEngineRefusalReachesTheViewWithItsCode(t *testing.T) {
	h, cs, fb, m := consentCard(t)
	fb.setCallResult(methodV3PermissionsExplain, explainReply("allow", false))
	data := json.RawMessage(`{"errorType":"McpAppCallRefusedError","gate":"not-app-visible"}`)
	fb.setCallRPCErr(callTool, &marotte.RPCError{Code: -32602, Message: "Invalid params: not visible to the app", Data: data})

	lines := viewCall(t.Context(), t, h, m, `{"name":"refresh"}`)

	want := marotte.McpAppCallError{Code: -32602, Message: "Invalid params: not visible to the app", Data: data}
	if len(lines) != 1 || lines[0].Error == nil || lines[0].Error.Code != want.Code ||
		lines[0].Error.Message != want.Message || string(lines[0].Error.Data) != string(data) {
		t.Errorf("lines = %+v, want the engine's error %+v", lines, want)
	}
	if rec := onlyAppCall(t, cs); rec.Status != marotte.AppCallRefused {
		t.Errorf("app_call = %+v, want refused", rec)
	}
}

// The tool ran, so its card says how large the result was and what the limit is, not that the call was refused. The
// error is the one kiro-cli 3.14.0 answers a result over 8 MiB with.
func TestMcpAppCall_AResultTheEngineFindsTooLargeIsFiledWithItsSize(t *testing.T) {
	h, cs, fb, m := consentCard(t)
	fb.setCallResult(methodV3PermissionsExplain, explainReply("allow", false))
	fb.setCallRPCErr(callTool, tooLargeForAnApp(9437184, 8388608))

	lines := viewCall(t.Context(), t, h, m, `{"name":"refresh"}`)

	if len(lines) != 1 || lines[0].Error == nil || !strings.Contains(lines[0].Error.Message, "9437184 bytes, over the 8388608-byte limit") {
		t.Errorf("lines = %+v, want the engine's error for the view", lines)
	}
	if rec := onlyAppCall(t, cs); rec.Status != marotte.AppCallError || rec.ResultBytes != 9437184 || rec.LimitBytes != 8388608 {
		t.Errorf("app_call = %+v, want an error with the size and the limit", rec)
	}
}

// tooLargeForAnApp is kiro-cli 3.14.0's McpAppResponseTooLargeError.
func tooLargeForAnApp(size, limit int) *marotte.RPCError {
	return &marotte.RPCError{
		Code:    -32000,
		Message: fmt.Sprintf("The response is %d bytes, over the %d-byte limit for an MCP App.", size, limit),
		Data: json.RawMessage(fmt.Sprintf(
			`{"errorType":"McpAppResponseTooLargeError","reason":"too_large","bytes":%d,"limitBytes":%d}`, size, limit)),
	}
}

func TestMcpAppCall_AToolErrorIsFiledAsAnError(t *testing.T) {
	h, cs, fb, m := consentCard(t)
	fb.setCallResult(methodV3PermissionsExplain, explainReply("allow", false))
	fb.setCallResult(callTool, json.RawMessage(`{"content":[{"type":"text","text":"boom"}],"isError":true}`))

	viewCall(t.Context(), t, h, m, `{"name":"refresh"}`)

	if rec := onlyAppCall(t, cs); rec.Status != marotte.AppCallError {
		t.Errorf("app_call = %+v, want error", rec)
	}
}

func TestMcpAppCall_AResultPastTheEnginesCapIsAnError(t *testing.T) {
	cases := []struct {
		name string
		size int
		ok   bool
	}{
		{"8 MiB passes through", 8 << 20, true},
		{"past 8 MiB and an envelope is refused", 8<<20 + 128<<10, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, cs, fb, m := consentCard(t)
			fb.setCallResult(methodV3PermissionsExplain, explainReply("allow", false))
			pad := strings.Repeat("x", tc.size-len(`{"content":[{"type":"text","text":""}]}`))
			result := `{"content":[{"type":"text","text":"` + pad + `"}]}`
			fb.setCallResult(callTool, json.RawMessage(result))

			lines := viewCall(t.Context(), t, h, m, `{"name":"refresh"}`)

			rec := onlyAppCall(t, cs)
			if tc.ok {
				if len(lines) != 1 || len(lines[0].Result) != len(result) || rec.Status != marotte.AppCallDone {
					t.Errorf("an 8 MiB result: %d lines, status %s", len(lines), rec.Status)
				}
				return
			}
			if len(lines) != 1 || lines[0].Error == nil || lines[0].Result != nil || rec.Status != marotte.AppCallError {
				t.Errorf("an oversize result: lines %+v, status %s, want an error", lines, rec.Status)
			}
			if rec.ResultBytes != len(result) || rec.LimitBytes != 8<<20 {
				t.Errorf("an oversize result is filed as %d bytes over %d, want %d over 8 MiB", rec.ResultBytes, rec.LimitBytes, len(result))
			}
		})
	}
}

// cancelOnCallTool holds callTool until cancelCallTool arrives, then answers it with answer.
func cancelOnCallTool(fb *fakeBridge, answer func() (json.RawMessage, error)) {
	cancelled := make(chan struct{})
	var once sync.Once
	fb.mu.Lock()
	fb.onCallFails = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
		switch method {
		case cancelCallTool:
			once.Do(func() { close(cancelled) })
			return json.RawMessage(`{}`), nil, true, nil
		case callTool:
			<-cancelled
			res, err := answer()
			return res, nil, err == nil, err
		}
		return nil, nil, false, nil
	}
	fb.mu.Unlock()
}

func errRequestCancelled() (json.RawMessage, error) {
	rpc := &marotte.RPCError{Code: -32800, Message: "Request cancelled"}
	return nil, fmt.Errorf("ACP error %d: %w", rpc.Code, rpc)
}

func TestMcpAppCall_EndingTheCallSendsItsCancelAndSettlesOnTheEnginesAnswer(t *testing.T) {
	cases := []struct {
		name   string
		end    func(h *Runtime, m *mcpAppMount, abort context.CancelFunc)
		answer func() (json.RawMessage, error)
		want   marotte.AppCallStatus
	}{
		{
			name:   "a client abort",
			end:    func(_ *Runtime, _ *mcpAppMount, abort context.CancelFunc) { abort() },
			answer: errRequestCancelled, want: marotte.AppCallCancelled,
		},
		{
			name:   "a mount dispose",
			end:    func(h *Runtime, m *mcpAppMount, _ context.CancelFunc) { h.mcpApps.dispose(m.id) },
			answer: errRequestCancelled, want: marotte.AppCallCancelled,
		},
		{
			name:   "a result that follows the cancel",
			end:    func(_ *Runtime, _ *mcpAppMount, abort context.CancelFunc) { abort() },
			answer: func() (json.RawMessage, error) { return json.RawMessage(`{"content":[]}`), nil },
			want:   marotte.AppCallDone,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, cs, fb, m := consentCard(t)
			fb.setCallResult(methodV3PermissionsExplain, explainReply("allow", false))
			cancelOnCallTool(fb, tc.answer)
			ctx, abort := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() {
				defer close(done)
				appCallRequest(ctx, h, http.MethodPost, "/api/mcp-apps/"+m.id+"/calls", `{"name":"refresh"}`)
			}()
			waitForCall(t, fb, callTool)

			tc.end(h, m, abort)
			<-done

			callID := fb.paramsFor(callTool)["callId"]
			if p := fb.paramsFor(cancelCallTool); p == nil || p["callId"] != callID ||
				p[marotte.KeySessionID] == nil || len(p) != 2 {
				t.Errorf("cancelCallTool params = %+v, want the call's callId %v", p, callID)
			}
			if rec := onlyAppCall(t, cs); rec.Status != tc.want || !rec.CancelSent {
				t.Errorf("app_call = %+v, want %s with cancel_sent", rec, tc.want)
			}
		})
	}
}

func TestMcpAppCall_RefusesABadRequestOrAGoneMount(t *testing.T) {
	h, cs, fb, m := consentCard(t)
	fb.setCallResult(methodV3PermissionsExplain, explainReply("allow", false))
	for _, body := range []string{
		`{"name":""}`, `{"name":"a b"}`, `{"name":"` + strings.Repeat("a", 129) + `"}`, `{"name":"x/y"}`,
		`{"name":"refresh","arguments":[1]}`, `{"name":"refresh","arguments":"x"}`, `{"name":"refresh","arguments":null}`,
	} {
		rec := appCallRequest(t.Context(), h, http.MethodPost, "/api/mcp-apps/"+m.id+"/calls", body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", body, rec.Code)
		}
	}
	rec := appCallRequest(t.Context(), h, http.MethodPost, "/api/mcp-apps/nope/calls", `{"name":"refresh"}`)
	if !goneCode(t, rec) {
		t.Errorf("an unknown mount = %d %s, want 410 mount-gone", rec.Code, rec.Body.String())
	}
	if fb.called(callTool) {
		t.Error("a refused request reached callTool")
	}
	if calls, _ := appCallsOf(t, cs); len(calls) != 0 {
		t.Errorf("a refused request filed %d app_call entries", len(calls))
	}
}

// askedCall starts one view call whose policy asks, and answers its ask's call id once it is held.
func askedCall(t *testing.T, h *Runtime, fb *fakeBridge, m *mcpAppMount) (string, <-chan []marotte.McpAppCallLine) {
	t.Helper()
	fb.setCallResult(methodV3PermissionsExplain, explainReply("ask", false))
	fb.setCallResult(callTool, json.RawMessage(`{"content":[]}`))
	out := make(chan []marotte.McpAppCallLine, 1)
	go func() {
		rec := appCallRequest(t.Context(), h, http.MethodPost, "/api/mcp-apps/"+m.id+"/calls", `{"name":"refresh"}`)
		var lines []marotte.McpAppCallLine
		for line := range strings.Lines(rec.Body.String()) {
			var l marotte.McpAppCallLine
			_ = json.Unmarshal([]byte(line), &l)
			lines = append(lines, l)
		}
		out <- lines
	}()
	return awaitAppCallState(t, h, marotte.AppCallAsking).CallID, out
}

func answerAsk(t *testing.T, h *Runtime, mount, callID, body string) int {
	t.Helper()
	rec := appCallRequest(t.Context(), h, http.MethodPost, "/api/mcp-apps/"+mount+"/asks/"+callID, body)
	if rec.Code != http.StatusNoContent && !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Errorf("answer %d has no JSON error body: %q", rec.Code, rec.Body.String())
	}
	return rec.Code
}

func TestMcpAppCall_AnAskIsHeldOnTheMountAndAnAllowRunsIt(t *testing.T) {
	h, cs, fb, m := consentCard(t)
	callID, out := askedCall(t, h, fb, m)
	if fb.called(callTool) {
		t.Fatal("an asked call ran before its answer")
	}
	if snap, _ := h.pendingSnapshotStamped(); len(snap.Items) != 0 {
		t.Errorf("an app call's ask entered the pending snapshot: %s", snap.Items)
	}

	if code := answerAsk(t, h, m.id, callID, `{"allow":true}`); code != http.StatusNoContent {
		t.Fatalf("answer = %d, want 204", code)
	}
	lines := <-out

	if len(lines) != 2 || lines[0].Ask != callID || lines[1].Result == nil {
		t.Errorf("lines = %+v, want the ask then the result", lines)
	}
	if fb.paramsFor(callTool)["callId"] != callID {
		t.Errorf("callTool callId = %v, want the asked call's %s", fb.paramsFor(callTool)["callId"], callID)
	}
	if rec := onlyAppCall(t, cs); rec.Status != marotte.AppCallDone || rec.DecidedBy != marotte.AppCallByUser {
		t.Errorf("app_call = %+v, want done by user", rec)
	}
	if code := answerAsk(t, h, m.id, callID, `{"allow":true}`); code != http.StatusNotFound {
		t.Errorf("a second answer = %d, want 404", code)
	}
}

func TestMcpAppCall_ADenyOnTheCardDeniesTheCall(t *testing.T) {
	h, cs, fb, m := consentCard(t)
	callID, out := askedCall(t, h, fb, m)

	if code := answerAsk(t, h, m.id, callID, `{"allow":false}`); code != http.StatusNoContent {
		t.Fatalf("answer = %d, want 204", code)
	}
	lines := <-out

	if len(lines) != 2 || isErrorResult(t, lines[1].Result) != "Denied on the app's card." {
		t.Errorf("lines = %+v, want the ask then a denied result", lines)
	}
	if fb.called(callTool) {
		t.Error("a denied call reached callTool")
	}
	if rec := onlyAppCall(t, cs); rec.Status != marotte.AppCallDenied || rec.DecidedBy != marotte.AppCallByUser {
		t.Errorf("app_call = %+v, want denied by user", rec)
	}
}

func TestMcpAppCall_DisposingTheMountCancelsAHeldAsk(t *testing.T) {
	h, cs, fb, m := consentCard(t)
	callID, out := askedCall(t, h, fb, m)

	h.mcpApps.dispose(m.id)
	<-out

	if fb.called(callTool) {
		t.Error("a cancelled ask reached callTool")
	}
	if rec := onlyAppCall(t, cs); rec.Status != marotte.AppCallCancelled || rec.CallID != callID {
		t.Errorf("app_call = %+v, want cancelled", rec)
	}
	if code := answerAsk(t, h, m.id, callID, `{"allow":true}`); code != http.StatusGone {
		t.Errorf("an answer on a gone mount = %d, want 410", code)
	}
}

func TestMcpAppAsk_AnUnknownAskIsNotFound(t *testing.T) {
	h, _, _, m := consentCard(t)
	if code := answerAsk(t, h, m.id, "nope", `{"allow":true}`); code != http.StatusNotFound {
		t.Errorf("an unknown ask = %d, want 404", code)
	}
}

func TestMcpAppConsent_AnUnreadableChatRecordIsUnattended(t *testing.T) {
	h, cs, fb, m := consentCard(t)
	fault := errors.New("disk read failed")
	cs.lookupFault.Store(&fault)
	fb.setCallResult(methodV3PermissionsExplain, explainReply("allow", false))

	got, by, err := h.mcpAppConsent(t.Context(), m, "refresh")
	if err != nil || got != appCallDeny || by != marotte.AppCallByBotFloor {
		t.Errorf("consent = %v by %q (%v), want deny by bot-floor", got, by, err)
	}
	if p := fb.paramsFor(methodV3PermissionsExplain); p != nil {
		t.Errorf("an unreadable chat's app call sent explain %+v", p)
	}
}

func TestMcpAppCall_AnAllowOnceIsJudgedAgainByThePolicy(t *testing.T) {
	h, cs, fb, m := consentCard(t)
	callID, out := askedCall(t, h, fb, m)
	fb.setCallResult(methodV3PermissionsExplain, explainReply("deny", false))

	if code := answerAsk(t, h, m.id, callID, `{"allow":true}`); code != http.StatusNoContent {
		t.Fatalf("answer = %d, want 204", code)
	}
	lines := <-out

	if fb.called(callTool) {
		t.Error("an Allow once ran a call the policy now denies")
	}
	if len(lines) != 2 || isErrorResult(t, lines[1].Result) == "" {
		t.Errorf("lines = %+v, want the ask then an isError denial", lines)
	}
	if rec := onlyAppCall(t, cs); rec.Status != marotte.AppCallDenied || rec.DecidedBy != marotte.AppCallByPolicy {
		t.Errorf("app_call = %+v, want denied by policy", rec)
	}
}

func TestMcpAppCall_AnAskTheChatMovedOnFromIsWithdrawn(t *testing.T) {
	h, cs, fb, m := consentCard(t)
	callID, out := askedCall(t, h, fb, m)
	moveChatOn(t, h)

	if code := answerAsk(t, h, m.id, callID, `{"allow":true}`); code != http.StatusNoContent {
		t.Fatalf("answer = %d, want 204", code)
	}
	lines := <-out

	if fb.called(callTool) {
		t.Error("an ask answered after the chat moved on ran its call")
	}
	if len(lines) != 2 || lines[1].Error == nil || lines[1].Error.Code != -32800 {
		t.Errorf("lines = %+v, want the ask then a cancellation", lines)
	}
	if rec := onlyAppCall(t, cs); rec.Status != marotte.AppCallCancelled {
		t.Errorf("app_call = %+v, want cancelled", rec)
	}
}

func TestMcpAppCall_ACallOfACardARewindCutNeverReachesTheEngine(t *testing.T) {
	h, cs, fb, m := consentCard(t)
	fb.setCallResult(methodV3PermissionsExplain, explainReply("allow", false))
	fb.setCallResult(callTool, json.RawMessage(`{"content":[]}`))
	if _, _, err := cs.Revert(t.Context(), "c1", m.turn, ""); err != nil {
		t.Fatalf("Setup: revert: %v", err)
	}

	lines := viewCall(t.Context(), t, h, m, `{"name":"refresh"}`)

	if fb.called(callTool) {
		t.Error("a rewound card's view ran a tool")
	}
	if len(lines) != 1 || lines[0].Error == nil || !strings.Contains(lines[0].Error.Message, "rewound") {
		t.Errorf("lines = %+v, want one error naming the rewind", lines)
	}
}

func TestMcpAppCall_ItsStartedRowIsFiledBeforeTheEngineRunsIt(t *testing.T) {
	h, cs, fb, m := consentCard(t)
	fb.setCallResult(methodV3PermissionsExplain, explainReply("allow", false))
	var atCall []marotte.Entry
	fb.mu.Lock()
	fb.onCallFails = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
		if method != callTool {
			return nil, nil, false, nil
		}
		atCall, _ = appCallsOf(t, cs)
		return json.RawMessage(`{"content":[]}`), nil, true, nil
	}
	fb.mu.Unlock()

	viewCall(t.Context(), t, h, m, `{"name":"refresh"}`)

	if len(atCall) != 1 {
		t.Fatalf("app_call rows when the engine ran the call = %d, want the started row", len(atCall))
	}
	var p marotte.EntryAppCall
	decodePayload(t, atCall[0], &p)
	if p.Status != marotte.AppCallStarted || p.Tool != "refresh" || p.DecidedBy != marotte.AppCallByPolicy {
		t.Errorf("row at the call = %+v, want started by policy", p)
	}
	if rec := onlyAppCall(t, cs); rec.Status != marotte.AppCallDone {
		t.Errorf("app_call = %+v, want done", rec)
	}
}

func TestMcpAppCall_ACallWhoseStartCannotBeFiledNeverRuns(t *testing.T) {
	h, cs, fb, m := consentCard(t)
	fb.setCallResult(callTool, json.RawMessage(`{"content":[]}`))
	// The chat goes after consent read its record and before the started row: that append fails.
	fb.mu.Lock()
	fb.onCallFails = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
		if method != methodV3PermissionsExplain {
			return nil, nil, false, nil
		}
		c, _, err := cs.Lookup(context.Background(), "c1")
		if err != nil {
			t.Errorf("Setup: lookup: %v", err)
		} else if _, err := cs.Delete(context.Background(), "c1", c.Record); err != nil {
			t.Errorf("Setup: delete: %v", err)
		}
		return explainReply("allow", false), nil, true, nil
	}
	fb.mu.Unlock()

	lines := viewCall(t.Context(), t, h, m, `{"name":"refresh"}`)

	if fb.called(callTool) {
		t.Error("a call with no started row reached the engine")
	}
	if len(lines) != 1 || lines[0].Error == nil {
		t.Errorf("lines = %+v, want one error", lines)
	}
}

func TestMcpAppCall_ACancelTheEngineNeverAnswersIsAnUnknownOutcome(t *testing.T) {
	h, cs, fb, m := consentCard(t)
	h.mcpApps.cancelGrace = 50 * time.Millisecond
	fb.setCallResult(methodV3PermissionsExplain, explainReply("allow", false))
	fb.mu.Lock()
	fb.onCallFails = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
		switch method {
		case cancelCallTool:
			return json.RawMessage(`{}`), nil, true, nil
		case callTool:
			// Past the grace: the engine said nothing about the cancelled call in time.
			time.Sleep(300 * time.Millisecond)
			return nil, nil, false, context.Canceled
		}
		return nil, nil, false, nil
	}
	fb.mu.Unlock()
	ctx, abort := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		appCallRequest(ctx, h, http.MethodPost, "/api/mcp-apps/"+m.id+"/calls", `{"name":"refresh"}`)
	}()
	waitForCall(t, fb, callTool)

	abort()
	<-done

	if rec := onlyAppCall(t, cs); rec.Status != marotte.AppCallUnknown || !rec.CancelSent {
		t.Errorf("app_call = %+v, want unknown with cancel_sent", rec)
	}
}
