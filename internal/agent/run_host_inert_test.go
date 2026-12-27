package agent

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
)

// assertInertHostDoor fails unless opts opens the session on one client agent that is its own mode and declares no
// tool, MCP config, powers or permission, so a turn KAS starts on the host can do nothing but answer.
func assertInertHostDoor(t *testing.T, door string, opts *marotte.SessionOpts) {
	t.Helper()
	if opts == nil || opts.Role != marotte.SessionRoleHost {
		t.Fatalf("%s = %+v, want a host door", door, opts)
	}
	if len(opts.CustomAgents) != 1 || opts.Mode == "" || opts.CustomAgents[0].ID != opts.Mode {
		t.Fatalf("%s: mode %q, custom agents %+v, want the session on its one client agent", door, opts.Mode, opts.CustomAgents)
	}
	a := opts.CustomAgents[0]
	if a.Prompt == "" || a.IncludeMCPJSON || a.IncludePowers || len(a.Permissions.Rules) != 0 || len(a.ExcludedTools) != 0 {
		t.Errorf("%s: the host agent = %+v, want a prompt and no MCP config, powers or permission rules", door, a)
	}
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatalf("encode the host agent: %v", err)
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("decode the host agent: %v", err)
	}
	// KAS reads an absent list as no tools and refuses any value but "*" or an array.
	if tools, sent := wire["tools"]; sent && string(tools) != "[]" {
		t.Errorf("%s: the host agent declares tools %s, want none", door, tools)
	}
}

// A parentless launch opens its host on the tool-less agent, and pins the cheapest served model only after
// workflow/new, which takes the parent's model as the default of every step that names none.
func TestLaunchRun_OpensTheHostOnTheInertAgentAndPinsTheCheapestModel(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowListRecipes: json.RawMessage(`{"recipes":[{"name":"publish","source":"bundled://publish","builtIn":true}]}`),
		methodKiroWorkflowList:        json.RawMessage(`{"runs":[]}`),
		methodKiroWorkflowNew:         json.RawMessage(`{"workflowId":"wf_9"}`),
		methodKiroWorkflowInvoke:      json.RawMessage(`{}`),
	}
	br.mu.Lock()
	br.models = []marotte.SessionModel{
		{ID: marotte.ModelAuto, RateMultiplier: 1},
		{ID: "unrated"},
		{ID: "cheap", RateMultiplier: 0.05},
		{ID: "dear", RateMultiplier: 2},
	}
	br.mu.Unlock()

	if _, _, _, err := h.runs.launch(t.Context(), "bundled://publish", nil, marotte.RunDefaults{}, "", nil); err != nil {
		t.Fatalf("Launch: %v", err)
	}

	assertInertHostDoor(t, "the launch door", br.lastSessionOpts())
	if got := br.ModelID(); got != "cheap" {
		t.Errorf("the host's model = %q, want the cheapest rated one", got)
	}
	calls := br.callLog()
	newAt := slices.Index(calls, methodKiroWorkflowNew)
	setAt := slices.Index(calls, "session/set_config_option")
	if newAt < 0 || setAt < newAt || setAt > slices.Index(calls, methodKiroWorkflowInvoke) {
		t.Errorf("calls = %v, want the model set between workflow/new and invoke", calls)
	}
}

// A host reloaded after a restart keeps the tool-less agent: KAS rebuilds a session's client agents from each door.
func TestEnsureResident_ReloadsTheHostOnTheInertAgent(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	leaseParentless(t, h, "wf_1", "preset-at-launch")
	br.setCallResult(methodKiroWorkflowInspect, inspectPaused(t, "wf_1", ""))

	if err := h.runs.resume(t.Context(), "wf_1", callerPage); err != nil {
		t.Fatalf("Resume on a non-resident parentless run = %v, want nil", err)
	}
	opts := br.lastSessionOpts()
	if opts == nil || opts.SessionID != testLaunchSession {
		t.Fatalf("the door was %+v, want a load of the launching session", opts)
	}
	assertInertHostDoor(t, "the reload door", opts)
}

// hostFrame is a session/update on the host session itself, as KAS sends a turn it starts there: no workflow meta.
func hostFrame(t *testing.T, session string, update map[string]any) *marotte.RPCResponse {
	t.Helper()
	return &marotte.RPCResponse{Method: marotte.MethodSessionUpdate, Params: mustJSON(t, map[string]any{
		"sessionId": session, "update": mustJSON(t, update),
	})}
}

// A turn KAS starts on a parentless run's host (a step's network note or the run's completion waking its parent) is
// not a step's: it files no run turn, refills no heal budget and stamps no silence clock. marotte prompts the host
// never.
func TestRunHost_AWakeTurnOnTheHostIsNoStepTurn(t *testing.T) {
	t.Parallel()
	h, br, _ := askCoreHub(t, "wf_1", nil)
	h.runs.useLog(newRunLog(t.TempDir()))
	host := string(br.SessionID())
	door := marotte.RunHostChatID("wf_1")
	sentinel := time.Now().Add(-time.Hour)
	h.runs.mu.Lock()
	h.runs.bounds.heals = map[string]int{"wf_1": 2}
	h.runs.bounds.lastFrame = map[string]time.Time{"wf_1": sentinel}
	h.runs.mu.Unlock()
	before := h.bus.fanout.Position().Head
	wake := map[string]any{"kiro": map[string]any{"agentInitiated": true, "agentInitiatedReason": "send-message-wake"}}

	for _, msg := range []*marotte.RPCResponse{
		hostFrame(t, host, map[string]any{"sessionUpdate": "session_info_update", "_meta": map[string]any{"kiro": map[string]any{
			"kind": "hook_update", "hook": map[string]any{
				"hookId": "h1", "operationId": "op1", "name": "grelot unread mail", "status": "completed", "actionType": "command",
			},
		}}}),
		hostFrame(t, host, map[string]any{"sessionUpdate": "session_info_update", "_meta": map[string]any{"kiro": map[string]any{
			"kind": "turn_start", "turnStart": true,
		}}}),
		hostFrame(t, host, map[string]any{
			"sessionUpdate": "agent_message_chunk", "_meta": wake,
			"content": map[string]any{"type": "text", "text": "I supervise this run."},
		}),
		hostFrame(t, host, map[string]any{
			"sessionUpdate": "tool_call", "_meta": wake,
			"toolCallId": "tc1", "title": "Register session with grelot", "kind": "execute", "status": "pending",
		}),
		hostFrame(t, host, map[string]any{"sessionUpdate": "session_info_update", "_meta": map[string]any{"kiro": map[string]any{
			"kind": "turn_end", "turnEnd": map[string]any{"stopReason": "end_turn"},
		}}}),
	} {
		h.translateACPEvent(door, h.originOf(door), msg)
	}
	joinInflight(h)

	for _, e := range bufferedEventsSince(h, before) {
		switch marotte.EventType(e.Type) {
		case marotte.EventTurnOpened, marotte.EventEntryOpened, marotte.EventTurnClosed:
			t.Errorf("the host's own turn reached the run tab as %s: %s", e.Type, e.Payload)
		}
	}
	if turn := h.runs.log.turn("wf_1", ""); turn != nil {
		t.Errorf("the host's own turn was filed as a run turn: %+v", turn)
	}
	h.runs.mu.Lock()
	heals, last := h.runs.bounds.heals["wf_1"], h.runs.bounds.lastFrame["wf_1"]
	h.runs.mu.Unlock()
	if heals != 2 {
		t.Errorf("the heal count = %d, want 2: the host's turn refilled the budget as a step's output", heals)
	}
	if !last.Equal(sentinel) {
		t.Errorf("the silence clock moved to %v: the host's turn stamped it as a step's frame", last)
	}
	if slices.Contains(br.callLog(), marotte.MethodPrompt) {
		t.Errorf("calls = %v, want no session/prompt on the host", br.callLog())
	}
}

// A step's question on a parentless run still opens its ask, which the Runs section draws and the push announces, when
// the host's own wake turn arrives around it.
func TestRunHost_AStepQuestionStillReachesTheRunsSectionAroundAHostWake(t *testing.T) {
	t.Parallel()
	h, br, push := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
	host := string(br.SessionID())
	door := marotte.RunHostChatID("wf_1")
	send := func(msg *marotte.RPCResponse) { h.translateACPEvent(door, h.originOf(door), msg) }
	_ = readNow(t, h, "wf_1")

	send(stepTurnStart(t, "sess_step"))
	send(runNotif(methodKiroSessionNotify, map[string]any{
		"sessionId": host, "callerSessionId": "sess_step", "message": "Which branch?",
		"severity": "warning", "sender": "step", "workflowId": "wf_1",
	}))
	send(hostFrame(t, host, map[string]any{"sessionUpdate": "session_info_update", "_meta": map[string]any{"kiro": map[string]any{
		"kind": "turn_start", "turnStart": true,
	}}}))
	send(hostFrame(t, host, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"_meta":         map[string]any{"kiro": map[string]any{"agentInitiated": true, "agentInitiatedReason": "send-message-wake"}},
		"content":       map[string]any{"type": "text", "text": "ok"},
	}))
	send(stepTurnEnd(t, "sess_step"))
	joinInflight(h)

	waitFor(t, func() bool { p := lastAsksOf(t, h, "wf_1"); return p.Reachable && len(p.Asks) == 1 })
	if a := readNow(t, h, "wf_1").asks[0]; a.Text != "Which branch?" || a.TextSource != marotte.RunAskTextAsked {
		t.Errorf("ask text = %q (%s), want the step's warning", a.Text, a.TextSource)
	}
	got, body := getRun(t, h, "wf_1")
	if len(got.OpenAsks) != 1 {
		t.Errorf("open_asks = %+v, want the step's question: %s", got.OpenAsks, body)
	}
	waitFor(t, func() bool {
		push.mu.Lock()
		defer push.mu.Unlock()
		return len(push.sent) > 0
	})
}

// A chat-parented run's parent is the chat: the wake KAS starts there is the chat's own turn, whatever run the chat
// launched.
func TestRunHost_AChatParentedRunStillWakesItsChat(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	h.runs.useLog(newRunLog(t.TempDir()))
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.RecordSession("sess_parent")
		return true
	}); err != nil {
		t.Fatalf("Setup: seeding the chat: %s", err)
	}
	chat := newFakeBridge()
	chat.sessionID = "sess_parent"
	h.insertBridgeNow("c1", testBridge(chat, bridgeReady))
	leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1", ChatID: "c1", ParentSessionID: "sess_parent", Origin: runlease.OriginAgent})

	h.translateACPEvent("c1", h.originOf("c1"), hostFrame(t, "sess_parent", map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"_meta":         map[string]any{"kiro": map[string]any{"agentInitiated": true, "agentInitiatedReason": "workflow-complete-wake"}},
		"content":       map[string]any{"type": "text", "text": "The run finished."},
	}))
	joinInflight(h)

	if h.liveTurn("c1") == nil {
		t.Error("the run's completion wake opened no turn on its launching chat")
	}
	if turn := h.runs.log.turn("wf_1", ""); turn != nil {
		t.Errorf("the chat's wake was filed on the run: %+v", turn)
	}
}

// An attached launch's parent is the chat's own session, which keeps its own agent and model: only a host session is
// made inert.
func TestLaunchAttached_LeavesTheChatsAgentAndModel(t *testing.T) {
	t.Parallel()
	h, _, br := attachHub(t)
	openAttachChat(t, h)
	br.mu.Lock()
	br.modelID = "chat-model"
	br.models = []marotte.SessionModel{{ID: "chat-model", RateMultiplier: 1}, {ID: "cheap", RateMultiplier: 0.05}}
	br.mu.Unlock()
	doors := br.startCount()

	if rec := postLaunch(t, h, `{"source":"bundled://publish","chat_id":"c1"}`); rec.Code != http.StatusOK {
		t.Fatalf("POST /api/runs = %d %s, want 200", rec.Code, rec.Body.String())
	}

	if got := br.startCount() - doors; got != 0 {
		t.Errorf("the launch opened %d sessions, want none", got)
	}
	if slices.Contains(br.callLog(), "session/set_config_option") || br.ModelID() != "chat-model" {
		t.Errorf("the chat's model = %q (calls %v), want it untouched", br.ModelID(), br.callLog())
	}
}
