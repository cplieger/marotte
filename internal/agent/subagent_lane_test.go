package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
)

const recChildB = "sess_00000000-0000-4000-8000-0000000000b2"

func subagentRequest(t *testing.T, h *Runtime, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	h.registerSubagentRoutes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body)))
	return rec
}

func subagentJob(t *testing.T, parent, child string, status marotte.BackgroundJobState) *marotte.RPCResponse {
	t.Helper()
	return &marotte.RPCResponse{Method: methodKiroJobUpdate, Params: mustJSON(t, map[string]any{
		"sessionId": parent, "id": child, "kind": jobKindSubagent, "description": "general-task-execution: look",
		"status": status, "startedAt": "2026-12-08T11:53:41.627Z",
	})}
}

func childInfo(t *testing.T, child string, kiro map[string]any) *marotte.RPCResponse {
	t.Helper()
	return &marotte.RPCResponse{Method: marotte.MethodSessionUpdate, Params: mustJSON(t, map[string]any{
		"sessionId": child, "update": map[string]any{"sessionUpdate": "session_info_update", "_meta": map[string]any{"kiro": kiro}},
	})}
}

func childChunk(t *testing.T, child, text string) *marotte.RPCResponse {
	t.Helper()
	return &marotte.RPCResponse{Method: marotte.MethodSessionUpdate, Params: mustJSON(t, map[string]any{
		"sessionId": child, "update": map[string]any{
			"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": text},
		},
	})}
}

func childTurnEnd(t *testing.T, child string) *marotte.RPCResponse {
	t.Helper()
	return childInfo(t, child, map[string]any{"kind": "turn_end", "turnEnd": map[string]any{"stopReason": "end_turn"}})
}

// childRunning is chat c1, open, with the recorded sub-agent and recChildB running under its session.
func childRunning(t *testing.T) (*Runtime, *testChatStore, *fakeBridge, string) {
	t.Helper()
	_, recChild := recordedSubagent(t)
	h, cs, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	openChat(t, h, "c1")
	parent := h.coord.ParentACPSession("c1")
	for _, child := range []string{string(recChild), recChildB} {
		h.translateACPEvent("c1", h.originOf("c1"), subagentJob(t, parent, child, marotte.BackgroundJobRunning))
	}
	return h, cs, br, parent
}

func childEntries(t *testing.T, cs *testChatStore, child string) []marotte.Entry {
	t.Helper()
	entries, err := cs.SubagentEntries(t.Context(), "c1", child)
	if err != nil {
		t.Fatalf("SubagentEntries(%s): %v", child, err)
	}
	return entries
}

// awaitChildEntries polls the child's log until done holds, failing after five seconds.
func awaitChildEntries(t *testing.T, cs *testChatStore, child string, done func([]marotte.Entry) bool) []marotte.Entry {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		entries := childEntries(t, cs, child)
		if done(entries) || time.Now().After(deadline) {
			return entries
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func entriesHold(entries []marotte.Entry, text string) bool {
	return slices.ContainsFunc(entries, func(e marotte.Entry) bool { return strings.Contains(string(e.Payload), text) })
}

func failedCloses(t *testing.T, entries []marotte.Entry) int {
	t.Helper()
	n := 0
	for _, e := range entries {
		var c marotte.EntryTurnClose
		if e.Kind == marotte.EntryKindTurnClose && json.Unmarshal(e.Payload, &c) == nil && c.Outcome == marotte.TurnOutcomeFailed {
			n++
		}
	}
	return n
}

func TestSubagentRead_ServesTheChildsLog(t *testing.T) {
	t.Parallel()
	_, recChild := recordedSubagent(t)
	h, _, _, _ := childRunning(t)
	origin := h.originOf("c1")
	h.translateACPEvent("c1", origin, childChunk(t, string(recChild), "child words"))
	h.translateACPEvent("c1", origin, childTurnEnd(t, string(recChild)))

	rec := subagentRequest(t, h, http.MethodGet, "/api/chats/c1/subagents/"+string(recChild), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d %s, want 200", rec.Code, rec.Body)
	}
	var got marotte.SubagentTranscript
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Session != string(recChild) || !entriesHold(got.Entries, "child words") {
		t.Errorf("transcript = %+v, want the child's words", got)
	}
	if !got.Working {
		t.Error("the transcript of a child whose job runs does not read working")
	}
	before := len(payloadsOfType[marotte.SubagentLogPayload](t, bufferedSince(h, 0), marotte.EventSubagentLog))
	h.translateACPEvent("c1", origin, subagentJob(t, h.coord.ParentACPSession("c1"), string(recChild), marotte.BackgroundJobCompleted))
	if after := len(payloadsOfType[marotte.SubagentLogPayload](t, bufferedSince(h, 0), marotte.EventSubagentLog)); after == before {
		t.Error("the child's job end announced no subagent_log, so a shown page keeps reading it working")
	}
	rec = subagentRequest(t, h, http.MethodGet, "/api/chats/c1/subagents/"+string(recChild), "")
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Working {
		t.Error("the transcript of a child whose job and turn ended reads working")
	}
}

// A child's tool entries are served with their card title, as the chat's are.
func TestSubagentRead_ServesTheCardTitle(t *testing.T) {
	t.Parallel()
	_, recChild := recordedSubagent(t)
	h, _, _, _ := childRunning(t)
	origin := h.originOf("c1")
	for _, update := range []map[string]any{
		{
			"sessionUpdate": "tool_call", "toolCallId": "tc-1", "title": "Tool Load", "kind": "other", "status": "pending",
			"rawInput": map[string]any{"id": "skill::land"},
		},
		{"sessionUpdate": "tool_call_update", "toolCallId": "tc-1", "status": "completed"},
	} {
		h.translateACPEvent("c1", origin, childUpdateOf(t, string(recChild), update))
	}
	h.translateACPEvent("c1", origin, childTurnEnd(t, string(recChild)))

	rec := subagentRequest(t, h, http.MethodGet, "/api/chats/c1/subagents/"+string(recChild), "")
	var got marotte.SubagentTranscript
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("GET = %d %s: %v", rec.Code, rec.Body, err)
	}
	checkLandCard(t, got.Entries, marotte.EntryKindToolCall)
	checkLandCard(t, got.Entries, marotte.EntryKindToolResult)
}

func childUpdateOf(t *testing.T, child string, update map[string]any) *marotte.RPCResponse {
	t.Helper()
	return &marotte.RPCResponse{Method: marotte.MethodSessionUpdate, Params: mustJSON(t, map[string]any{"sessionId": child, "update": update})}
}

func TestSubagentRead_404ForUnknownChild(t *testing.T) {
	t.Parallel()
	_, recChild := recordedSubagent(t)
	h, _, _, _ := childRunning(t)
	for _, target := range []string{"/api/chats/c1/subagents/sess_nobody", "/api/chats/c9/subagents/" + string(recChild)} {
		if rec := subagentRequest(t, h, http.MethodGet, target, ""); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", target, rec.Code)
		}
	}
	if rec := subagentRequest(t, h, http.MethodGet, "/api/chats/c1/subagents/a..b", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("GET of a path-shaped id = %d, want 400", rec.Code)
	}
}

// Once the chat's delete committed in the store, a child's log is refused though the runtime still holds its open
// turn: the runtime's cleanup has not run.
func TestSubagentRead_404AfterDeleteBeforeTeardown(t *testing.T) {
	t.Parallel()
	_, recChild := recordedSubagent(t)
	h, cs, _, _ := childRunning(t)
	h.translateACPEvent("c1", h.originOf("c1"), childChunk(t, string(recChild), "still open"))
	if len(h.subagents.openEntries("c1", string(recChild))) == 0 {
		t.Fatal("Setup: the child has no open turn")
	}
	c, _, err := cs.Lookup(t.Context(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cs.Delete(t.Context(), "c1", c.Record); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	rec := subagentRequest(t, h, http.MethodGet, "/api/chats/c1/subagents/"+string(recChild), "")
	if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "still open") {
		t.Errorf("GET after the delete = %d %s, want 404 with none of the child's text", rec.Code, rec.Body)
	}
}

// A redirect writes exactly one session/prompt, to the child, with the reader's words; kiro-cli takes it with the
// child's user_message_id_assigned, whose turn opens on those words.
func TestSubagentPrompt_RedirectsAChild(t *testing.T) {
	t.Parallel()
	_, recChild := recordedSubagent(t)
	h, cs, br, parent := childRunning(t)
	br.forgetCalls()
	br.mu.Lock()
	br.onCall = func(method string, params map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		if method != marotte.MethodPrompt {
			return nil, nil, false
		}
		h.translateACPEvent("c1", h.originOf("c1"), childInfo(t, string(recChild),
			map[string]any{"kind": "user_message_id_assigned", "userMessageId": "um-1"}))
		return nil, nil, false
	}
	br.mu.Unlock()

	rec := subagentRequest(t, h, http.MethodPost, "/api/chats/c1/subagents/"+string(recChild)+"/prompt", `{"text":"look at b.go instead"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST = %d %s, want 202", rec.Code, rec.Body)
	}
	prompts := 0
	for _, m := range br.callLog() {
		if m == marotte.MethodPrompt {
			prompts++
		}
	}
	p := br.paramsFor(marotte.MethodPrompt)
	const words = `[{"text":"look at b.go instead","type":"text"}]`
	if prompts != 1 || p[marotte.KeySessionID] != string(recChild) || mustString(t, p["prompt"]) != words {
		t.Errorf("%d prompts, the last %v; want one to %s with the words", prompts, p, recChild)
	}
	if p[marotte.KeySessionID] == parent {
		t.Error("the redirect prompted the chat's own session")
	}
	if !entriesHold(childEntries(t, cs, string(recChild)), "look at b.go instead") {
		t.Error("the child's log holds no prompt on the redirect's words")
	}
	if entriesHold(logOf(t, cs, "c1"), "look at b.go instead") {
		t.Error("the redirect's words reached the chat's own log")
	}
}

// kiro-cli's answer to a redirect skips the lane its acceptance rides: an answer read while the chat's lane still
// holds the acceptance waits for it, so the words kiro-cli took reach the child's log and their turn closes failed.
func TestSubagentPrompt_TheAnswerWaitsForTheAcceptanceOnTheLane(t *testing.T) {
	t.Parallel()
	_, recChild := recordedSubagent(t)
	h, cs, br, parent := childRunning(t)
	release := make(chan struct{})
	park := func(child chat.SubagentChild) {
		if child.Session == recChildB && child.State == marotte.BackgroundJobCompleted {
			<-release
		}
	}
	cs.onRecordSubagent.Store(&park)
	br.deliver(subagentJob(t, parent, recChildB, marotte.BackgroundJobCompleted))
	br.mu.Lock()
	br.onCallFails = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
		if method != marotte.MethodPrompt {
			return nil, nil, false, nil
		}
		br.deliver(childInfo(t, string(recChild), map[string]any{"kind": "user_message_id_assigned", "userMessageId": "um-lane"}))
		time.AfterFunc(100*time.Millisecond, func() { close(release) })
		return nil, nil, false, errors.New("the model failed")
	}
	br.mu.Unlock()

	subagentRequest(t, h, http.MethodPost, "/api/chats/c1/subagents/"+string(recChild)+"/prompt", `{"text":"words kiro-cli took"}`)
	a := awaitChildEntries(t, cs, string(recChild), func(a []marotte.Entry) bool { return failedCloses(t, a) > 0 })
	if !entriesHold(a, "words kiro-cli took") || failedCloses(t, a) != 1 {
		t.Errorf("the child's log = %v, want the taken words' turn closed failed", a)
	}
}

func mustString(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// kiro-cli refusing the redirect answers its sentence and leaves the child's log as it was, so no later turn of the
// child opens on the refused words.
func TestSubagentPrompt_RefusalLeavesNoPrompt(t *testing.T) {
	t.Parallel()
	_, recChild := recordedSubagent(t)
	h, cs, br, _ := childRunning(t)
	br.mu.Lock()
	br.callRPCErrs = map[string]*marotte.RPCError{marotte.MethodPrompt: {
		Code:    -32000,
		Message: "Session runs the subagent 'reviewer', which is not available in it, so it cannot run a turn.",
		Data:    json.RawMessage(`{"errorType":"SubagentSessionAgentNotFoundError"}`),
	}}
	br.mu.Unlock()

	rec := subagentRequest(t, h, http.MethodPost, "/api/chats/c1/subagents/"+string(recChild)+"/prompt", `{"text":"refused words"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "not available") {
		t.Fatalf("POST = %d %s, want 409 with kiro-cli's sentence", rec.Code, rec.Body)
	}
	origin := h.originOf("c1")
	h.translateACPEvent("c1", origin, childInfo(t, string(recChild), map[string]any{"kind": "user_message_id_assigned", "userMessageId": "um-2"}))
	h.translateACPEvent("c1", origin, childInfo(t, string(recChild), map[string]any{"kind": "turn_start", "turnStart": true}))
	h.translateACPEvent("c1", origin, childTurnEnd(t, string(recChild)))
	if entriesHold(childEntries(t, cs, string(recChild)), "refused words") {
		t.Error("the refused words reached the child's log")
	}
}

// A failure after kiro-cli took the redirect lands on that child's log, never on another child's or the chat's.
func TestSubagentPrompt_LateFailureLandsOnItsChild(t *testing.T) {
	t.Parallel()
	_, recChild := recordedSubagent(t)
	h, cs, br, _ := childRunning(t)
	release := make(chan struct{})
	br.mu.Lock()
	br.onCallFails = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
		if method != marotte.MethodPrompt {
			return nil, nil, false, nil
		}
		h.translateACPEvent("c1", h.originOf("c1"), childInfo(t, string(recChild),
			map[string]any{"kind": "user_message_id_assigned", "userMessageId": "um-3"}))
		<-release
		return nil, nil, false, errors.New("the pipe closed")
	}
	br.mu.Unlock()

	rec := subagentRequest(t, h, http.MethodPost, "/api/chats/c1/subagents/"+string(recChild)+"/prompt", `{"text":"redirected words"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST = %d %s, want 202 once kiro-cli took the words", rec.Code, rec.Body)
	}
	close(release)
	a := awaitChildEntries(t, cs, string(recChild), func(a []marotte.Entry) bool { return failedCloses(t, a) > 0 })
	if !entriesHold(a, "redirected words") || failedCloses(t, a) != 1 {
		t.Errorf("child A's log = %v, want the redirect's turn closed failed", a)
	}
	if b := childEntries(t, cs, recChildB); len(b) != 0 {
		t.Errorf("child B's log = %v, want empty", b)
	}
	if failedCloses(t, logOf(t, cs, "c1")) != 0 {
		t.Error("the failure closed a turn in the chat's own log")
	}
}

func TestSubagentPrompt_EndedOrUnknownChildIsRefused(t *testing.T) {
	t.Parallel()
	h, _, br, parent := childRunning(t)
	h.translateACPEvent("c1", h.originOf("c1"), subagentJob(t, parent, recChildB, marotte.BackgroundJobCompleted))
	br.forgetCalls()
	if rec := subagentRequest(t, h, http.MethodPost, "/api/chats/c1/subagents/"+recChildB+"/prompt", `{"text":"x"}`); rec.Code != http.StatusConflict {
		t.Errorf("POST to an ended child = %d, want 409", rec.Code)
	}
	if rec := subagentRequest(t, h, http.MethodPost, "/api/chats/c1/subagents/sess_nobody/prompt", `{"text":"x"}`); rec.Code != http.StatusNotFound {
		t.Errorf("POST to an unknown child = %d, want 404", rec.Code)
	}
	if slices.Contains(br.callLog(), marotte.MethodPrompt) {
		t.Error("a refused redirect wrote a prompt")
	}
}

// The redirect's mark lets a prompt through to the one child it names, and to no other session.
func TestSubagentPrompt_GuardRefusesAnotherSession(t *testing.T) {
	t.Parallel()
	recParent, recChild := recordedSubagent(t)
	ctx := withSubagentRedirect(t.Context(), recChild)
	if err := guardRunWork(ctx, recParent, marotte.MethodPrompt, map[string]any{marotte.KeySessionID: string(recChild)}); err != nil {
		t.Errorf("a prompt to the marked child = %v, want let through", err)
	}
	for _, other := range []string{recChildB, "sess_step"} {
		if err := guardRunWork(ctx, recParent, marotte.MethodPrompt, map[string]any{marotte.KeySessionID: other}); !errors.Is(err, errRunWorkUnadmitted) {
			t.Errorf("a prompt to %s under the child's mark = %v, want refused", other, err)
		}
	}
	if err := guardRunWork(ctx, recParent, methodKiroWorkflowInvoke, map[string]any{}); !errors.Is(err, errRunWorkUnadmitted) {
		t.Errorf("run work under the child's mark = %v, want refused", err)
	}
}

// An otherwise idle chat whose sub-agent works has something a close stops; a child ended with no open turn is not.
func TestCloseImpact_CountsARunningChild(t *testing.T) {
	t.Parallel()
	_, recChild := recordedSubagent(t)
	h, _, _, parent := childRunning(t)
	h.translateACPEvent("c1", h.originOf("c1"), subagentJob(t, parent, recChildB, marotte.BackgroundJobCompleted))
	w := h.CloseImpact(t.Context(), []marotte.ChatID{"c1"})["c1"]
	if !slices.Equal(w.Children, []string{string(recChild)}) || len(w.Jobs) != 0 {
		t.Errorf("Children = %v, Jobs = %v; want the running child only, and only as a child", w.Children, w.Jobs)
	}
	h.translateACPEvent("c1", h.originOf("c1"), childChunk(t, recChildB, "a redirected turn after the job"))
	w = h.CloseImpact(t.Context(), []marotte.ChatID{"c1"})["c1"]
	if !slices.Contains(w.Children, recChildB) {
		t.Errorf("Children = %v, want the ended child whose turn is open", w.Children)
	}
}

func closeOutcomes(t *testing.T, entries []marotte.Entry) []marotte.TurnOutcome {
	t.Helper()
	var out []marotte.TurnOutcome
	for _, e := range entries {
		var c marotte.EntryTurnClose
		if e.Kind == marotte.EntryKindTurnClose && json.Unmarshal(e.Payload, &c) == nil {
			out = append(out, c.Outcome)
		}
	}
	return out
}

// parentCloseFrames is subagent_parent_close.jsonl's inbound notifications split at the chat's session/close, up to
// the capture's reload, the recorded parent's id rewritten to parent.
func parentCloseFrames(t *testing.T, parent string) (before, after []*marotte.RPCResponse) {
	t.Helper()
	recordedParent, _ := recordedDelegation(t, "subagent_parent_close")
	closed := false
	for _, l := range loadKASCorpusFile(t, "subagent_parent_close").Live {
		f := l.frame(t)
		if l.Dir == "out" && f.Method == marotte.MethodSessionClose {
			closed = true
		}
		if l.Dir != "in" || f.ID != nil || f.Method == "" {
			continue
		}
		var msg marotte.RPCResponse
		if err := json.Unmarshal(bytes.ReplaceAll(l.Frame, []byte(recordedParent), []byte(parent)), &msg); err != nil {
			t.Fatal(err)
		}
		if closed {
			after = append(after, &msg)
		} else {
			before = append(before, &msg)
		}
	}
	return before, after
}

// childToolCall is the id of the one tool call child opens among frames.
func childToolCall(t *testing.T, frames []*marotte.RPCResponse, child string) string {
	t.Helper()
	var ids []string
	for _, msg := range frames {
		var p struct {
			SessionID string `json:"sessionId"`
			Update    struct {
				Kind       string `json:"sessionUpdate"`
				ToolCallID string `json:"toolCallId"`
			} `json:"update"`
		}
		if msg.Method == marotte.MethodSessionUpdate && json.Unmarshal(msg.Params, &p) == nil &&
			p.SessionID == child && p.Update.Kind == string(marotte.ACPUpdateToolCall) {
			ids = append(ids, p.Update.ToolCallID)
		}
	}
	if len(ids) != 1 {
		t.Fatalf("the recorded child opens tool calls %q, want one", ids)
	}
	return ids[0]
}

// Closing a chat stops its working sub-agent (the recorded close): the child's last frames, which KAS sends once the
// chat's lane is gone, reach the child's log from the engine lane, an ask it sends then is answered cancelled there,
// and the chat stays closed.
func TestChildFrames_ParentClosed_ReachTheChildLog(t *testing.T) {
	t.Parallel()
	_, recorded := recordedDelegation(t, "subagent_parent_close")
	child := string(recorded)
	h, cs, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	openChat(t, h, "c1")
	parent := h.coord.ParentACPSession("c1")
	before, after := parentCloseFrames(t, parent)
	origin := h.originOf("c1")
	for _, msg := range before {
		h.translateACPEvent("c1", origin, msg)
	}
	if !h.subagents.working("c1", child) {
		t.Fatal("Setup: the recorded child is not working before the close")
	}
	h.coord.closeBridge(t.Context(), "c1", marotte.TurnOutcomeInterrupted)
	door := br.lastSessionOpts()

	src := fakeSourceOf(t, h)
	for _, msg := range after {
		src.current().deliver(msg)
	}
	ask := int64(91)
	src.current().deliver(&marotte.RPCResponse{Method: marotte.MethodRequestPermission, ID: &ask, Params: mustJSON(t, map[string]any{
		"sessionId": child, "toolCall": map[string]any{"toolCallId": "t-after-close"},
		"options": []map[string]any{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}},
	})})
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, answered := src.lane.responseTo(ask)
		if answered && h.subagents.workingChildren("c1") == nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	entries := childEntries(t, cs, child)
	if got := closeOutcomes(t, entries); !slices.Equal(got, []marotte.TurnOutcome{marotte.TurnOutcomeCancelled}) {
		t.Errorf("the child's turn closes = %v, want its one turn closed cancelled", got)
	}
	// The recorded close fails the child's running command before its turn end.
	failedCall := childToolCall(t, before, child)
	if !slices.ContainsFunc(entries, func(e marotte.Entry) bool {
		var r marotte.EntryToolResult
		return e.Kind == marotte.EntryKindToolResult && json.Unmarshal(e.Payload, &r) == nil &&
			e.ID == marotte.ToolResultID(failedCall) && r.Status == marotte.ToolFailed && e.Turn == entries[0].Turn
	}) {
		t.Errorf("the child's log lacks the failed result of %s in its turn: %v", failedCall, entries)
	}
	if entriesHold(logOf(t, cs, "c1"), failedCall) {
		t.Error("the child's command reached the chat's own log")
	}
	if h.subagents.working("c1", child) {
		t.Error("the child still works after its job ended cancelled")
	}
	if r, answered := src.lane.responseTo(ask); !answered || !isCancelledOutcome(r.result) {
		t.Errorf("the child's ask after the close = %+v (answered %v), want answered cancelled", r, answered)
	}
	if br.lastSessionOpts() != door || h.bridge.mgr.get("c1") != nil {
		t.Error("the closed chat's session was opened again")
	}
}

// A finishing child's last output lands in its log whichever comes first on the chat's lane, its last frames or the
// job update ending it, and none of it reaches the chat's own log.
func TestChildFrames_LastOutputBeforeAndAfterJobEnd(t *testing.T) {
	t.Parallel()
	_, recChild := recordedSubagent(t)
	for name, jobFirst := range map[string]bool{"frames then job end": false, "job end then frames": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, cs, br, parent := childRunning(t)
			child := string(recChild)
			end := subagentJob(t, parent, child, marotte.BackgroundJobCompleted)
			frames := []*marotte.RPCResponse{childChunk(t, child, "first words "), childChunk(t, child, "last words"), childTurnEnd(t, child)}
			if jobFirst {
				frames = append([]*marotte.RPCResponse{frames[0], end}, frames[1:]...)
			} else {
				frames = append(frames, end)
			}
			for _, msg := range frames {
				br.deliver(msg)
			}
			got := awaitChildEntries(t, cs, child, func(e []marotte.Entry) bool {
				return entriesHold(e, "last words") && !h.subagents.working("c1", child)
			})
			for _, want := range []string{"first words", "last words"} {
				if !entriesHold(got, want) {
					t.Errorf("the child's log lacks %q: %v", want, got)
				}
			}
			if h.subagents.working("c1", child) {
				t.Error("the child still has a turn open after its turn end and its job's end")
			}
			if entriesHold(logOf(t, cs, "c1"), "words") {
				t.Error("the child's words reached the chat's own log")
			}
		})
	}
}

func TestListedConversation_RefusesASubagentRow(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	br.setCallResult(marotte.MethodSessionList, json.RawMessage(`{"sessions":[
		{"sessionId":"sess_tangent","title":"A tangent","_meta":{"kiro":{"parentSessionId":"sess_parent"}}},
		{"sessionId":"sess_child","title":"Subagent · reviewer","_meta":{"kiro":{
			"serverSession":{"role":"subagent","ownerSessionId":"sess_parent"}}}}]}`))
	if listed, err := h.ListedConversation(t.Context(), "sess_child"); err != nil || listed {
		t.Errorf("ListedConversation(sub-agent) = %v, %v; want unlisted", listed, err)
	}
	if listed, err := h.ListedConversation(t.Context(), "sess_tangent"); err != nil || !listed {
		t.Errorf("ListedConversation(tangent) = %v, %v; want listed", listed, err)
	}
}

func TestSessionList_HidesSubagentRows(t *testing.T) {
	t.Parallel()
	h := ownedBy(t, map[string][]string{"c1": {"sess_a", "sess_child"}})
	child := row("sess_child", "Subagent · reviewer", "2026-08-02T12:00:00.000Z", false)
	child.Meta.Kiro.ServerSession.Role = "subagent"
	got := toResumable(claimedSessionsOf(t, h), []kasSessionRow{row("sess_a", "Chat", "2026-08-02T10:00:00.000Z", false), child})
	if len(got) != 1 || got[0].SessionID != "sess_a" {
		t.Errorf("toResumable = %+v, want the chat's row only", got)
	}
}

// With kiro-cli refusing the deletes, the chat's delete still removes its child's session from disk.
func TestDeleteChat_ReapsChildSessionsWithKiroDown(t *testing.T) {
	t.Parallel()
	sessionsDir := testSessionsDir(t)
	var dirs []string
	for _, id := range []string{"sess_child", "sess_cur"} {
		dir := filepath.Join(sessionsDir, "hash01", id)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		writeSessionRecord(t, dir, testReaperWorkDir)
		dirs = append(dirs, dir)
	}
	rig := &deleteRig{
		results: map[string]json.RawMessage{methodKiroWorkflowList: noRuns(t)},
		rpcErrs: map[string]*marotte.RPCError{marotte.MethodSessionDelete: {Code: -32000, Message: "engine unavailable"}},
	}
	cs := newTestChatStore(t)
	h := newRuntimeOn(t.Context(), testReaperWorkDir, fakeEngineOf(rig.factory, nil), cs,
		WithSessionReaper(diskReaper(t, sessionsDir, testReaperWorkDir)))
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })

	h.DeleteChatStateByChain(t.Context(), "c1", []string{"sess_child", "sess_cur"}, command.RunStopChatDeleted)

	for _, dir := range dirs {
		if _, err := os.Stat(dir); err == nil {
			t.Errorf("%s is still on disk after the delete", filepath.Base(dir))
		}
	}
}

// A restart while a child streams keeps the words already shown: the shutdown seals the child's open turn and its
// record no longer reads running.
func TestShutdown_SealsAStreamingChildsTurn(t *testing.T) {
	t.Parallel()
	_, recChild := recordedSubagent(t)
	h, cs, br, _ := childRunning(t)
	child := string(recChild)
	br.deliver(childChunk(t, child, "words shown before the restart"))
	deadline := time.Now().Add(5 * time.Second)
	for len(h.subagents.openEntries("c1", child)) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(h.subagents.openEntries("c1", child)) == 0 {
		t.Fatal("Setup: the child's words never reached its open turn")
	}
	shutdownHub(t, h)
	entries := childEntries(t, cs, child)
	if !entriesHold(entries, "words shown before the restart") {
		t.Errorf("the child's log after the shutdown lacks the streamed words: %v", entries)
	}
	if got := closeOutcomes(t, entries); !slices.Equal(got, []marotte.TurnOutcome{marotte.TurnOutcomeInterrupted}) {
		t.Errorf("the child's turn closes = %v, want one closed interrupted", got)
	}
	rec, err := cs.RecordSubagent(t.Context(), "c1", &chat.SubagentChild{Session: child})
	if err != nil {
		t.Fatalf("read the child's record: %v", err)
	}
	if rec.State == marotte.BackgroundJobRunning {
		t.Error("the child's record still reads running after the shutdown")
	}
}

// In the recorded redirect kiro-cli ends the child's job cancelled while the child runs the redirected turn
// (subagent_session.jsonl), so the child's own Stop cancels its session's turn: its asks are answered cancelled
// first, as ACP asks of a cancelling client, then session/cancel names the child, never the chat's session.
func TestSubagentCancel_StopsAChildPastItsJobEnd(t *testing.T) {
	t.Parallel()
	_, recChild := recordedSubagent(t)
	h, _, br, parent := childRunning(t)
	child := string(recChild)
	br.deliver(subagentJob(t, parent, child, marotte.BackgroundJobCancelled))
	br.deliver(childInfo(t, child, map[string]any{"kind": "turn_start", "turnStart": true}))
	childAsk, chatAsk := int64(61), int64(62)
	askOf := func(id *int64, session, call string) *marotte.RPCResponse {
		return &marotte.RPCResponse{Method: marotte.MethodRequestPermission, ID: id, Params: mustJSON(t, map[string]any{
			"sessionId": session, "toolCall": map[string]any{"toolCallId": call},
			"options": []map[string]any{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}},
		})}
	}
	br.deliver(askOf(&childAsk, child, "t-child"))
	br.deliver(askOf(&chatAsk, parent, "t-chat"))
	deadline := time.Now().Add(5 * time.Second)
	for len(h.bus.pendingPerms.askRefs("c1", command.ScopeChatSession)) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !h.subagents.working("c1", child) {
		t.Fatal("Setup: the child's redirected turn is not open")
	}
	br.forgetCalls()

	rec := subagentRequest(t, h, http.MethodPost, "/api/chats/c1/subagents/"+child+"/cancel", "")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST cancel = %d %s, want 202", rec.Code, rec.Body)
	}
	br.mu.Lock()
	notifies, params := slices.Clone(br.notifies), slices.Clone(br.notifyParams)
	br.mu.Unlock()
	if i := slices.Index(notifies, marotte.MethodCancel); i < 0 || !strings.Contains(params[i], `"sessionId":"`+child+`"`) || len(notifies) != 1 {
		t.Errorf("notifications = %v %v, want one session/cancel naming the child", notifies, params)
	}
	if r, answered := br.responseTo(childAsk); !answered || !isCancelledOutcome(r.result) {
		t.Errorf("the child's ask = %+v (answered %v), want answered cancelled", r, answered)
	}
	if _, answered := br.responseTo(chatAsk); answered {
		t.Error("the chat's own ask was answered by the child's Stop")
	}

	other := subagentRequest(t, h, http.MethodPost, "/api/chats/c1/subagents/sess_unknown/cancel", "")
	if other.Code != http.StatusNotFound {
		t.Errorf("POST cancel for a child the chat does not record = %d, want 404", other.Code)
	}
}

// A redirect kiro-cli has not taken yet keeps its child working between the end of its turn and the redirected one.
func TestSubagentLogs_APendingRedirectKeepsTheChildWorking(t *testing.T) {
	t.Parallel()
	h, _, _, _ := childRunning(t)
	k := subagentKey{"c1", recChildB}
	h.subagents.mu.Lock()
	delete(h.subagents.running, k)
	h.subagents.mu.Unlock()
	if _, ok := h.subagents.beginRedirect("c1", recChildB, "next"); !ok {
		t.Fatal("Setup: the redirect did not begin")
	}
	if !h.subagents.working("c1", recChildB) || !slices.Contains(h.subagents.workingChildren("c1"), recChildB) {
		t.Error("a child with a redirect being sent does not count as working")
	}
}
