package translate

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
	"github.com/cplieger/marotte/internal/turnlog"
)

// childLogs is the sub-agent logs over the double's turns: each child's turns live under the log key "sub:<chat>/<session>".
type childLogs struct {
	tl      *turnLogs
	open    map[string]*turnlog.Turn
	staged  map[string]*marotte.EntryPrompt
	prompts map[string][]string
	records map[string]chat.SubagentChild
	// accepted is each child's user message ids kiro-cli assigned to a redirect.
	accepted  map[string][]string
	recordErr error
}

func newChildLogs(tl *turnLogs) *childLogs {
	return &childLogs{
		tl: tl, open: map[string]*turnlog.Turn{}, staged: map[string]*marotte.EntryPrompt{},
		prompts: map[string][]string{}, records: map[string]chat.SubagentChild{}, accepted: map[string][]string{},
	}
}

var _ SubagentAppender = (*childLogs)(nil)

func childKey(chatID marotte.ChatID, session string) string { return string(chatID) + "/" + session }

// SubagentRecord merges child over the held record as the chat store does: an empty field keeps its held value.
func (c *childLogs) SubagentRecord(_ context.Context, chatID marotte.ChatID, child *chat.SubagentChild) error {
	if c.recordErr != nil {
		return c.recordErr
	}
	k := childKey(chatID, child.Session)
	held := c.records[k]
	c.records[k] = chat.SubagentChild{
		Session: child.Session, Agent: cmp.Or(child.Agent, held.Agent), Card: cmp.Or(child.Card, held.Card),
		Description: cmp.Or(child.Description, held.Description), State: cmp.Or(child.State, held.State),
	}
	return nil
}

func (c *childLogs) openTurn(k string, p *marotte.EntryPrompt) *turnlog.Turn {
	t := c.tl.open("sub:" + k)
	c.open[k] = t
	text := ""
	if p != nil {
		text = p.Text
	}
	c.prompts[k] = append(c.prompts[k], text)
	return t
}

func (c *childLogs) SubagentFoldTarget(_ context.Context, chatID marotte.ChatID, session string) (*turnlog.Turn, bool) {
	k := childKey(chatID, session)
	if t, ok := c.SubagentOpenTurn(chatID, session); ok {
		return t, true
	}
	p := c.staged[k]
	delete(c.staged, k)
	return c.openTurn(k, p), true
}

func (c *childLogs) SubagentOpenTurn(chatID marotte.ChatID, session string) (*turnlog.Turn, bool) {
	t := c.open[childKey(chatID, session)]
	return t, t != nil && !c.tl.closed(t)
}

func (c *childLogs) SubagentPrompt(_ context.Context, chatID marotte.ChatID, session string, p *marotte.EntryPrompt) {
	if _, ok := c.SubagentOpenTurn(chatID, session); ok {
		c.staged[childKey(chatID, session)] = p
		return
	}
	c.openTurn(childKey(chatID, session), p)
}

func (c *childLogs) SubagentAccepted(_ context.Context, chatID marotte.ChatID, session, messageID string) {
	c.accepted[childKey(chatID, session)] = append(c.accepted[childKey(chatID, session)], messageID)
}

func (c *childLogs) SubagentTurnEnd(ctx context.Context, chatID marotte.ChatID, session string, conc marotte.TurnConclusion) {
	t, ok := c.SubagentOpenTurn(chatID, session)
	if !ok {
		return
	}
	_, _ = t.Close(ctx, conc)
}

func (c *childLogs) SubagentAppendLate(_ context.Context, chatID marotte.ChatID, session string, late *chat.LateResult) error {
	c.tl.appendLate("sub:"+childKey(chatID, session), late)
	return nil
}

// entries is every entry the child's turns sealed, oldest turn first.
func (c *childLogs) entries(chatID marotte.ChatID, session string) []marotte.Entry {
	var out []marotte.Entry
	for _, id := range c.tl.logTurns["sub:"+childKey(chatID, session)] {
		out = append(out, c.tl.sealed[id]...)
	}
	return out
}

func kinds(entries []marotte.Entry) []marotte.EntryKind {
	out := make([]marotte.EntryKind, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Kind)
	}
	return out
}

func subagentJobMsg(t *testing.T, issuer, child, status string) *marotte.RPCResponse {
	t.Helper()
	p := map[string]any{
		"sessionId": issuer, "id": child, "kind": "subagent", "description": "Sub-agent: reviewer",
		"status": status, "startedAt": jobStarted,
	}
	return &marotte.RPCResponse{Method: "_kiro/job/update", Params: mustJSON(t, p)}
}

func infoUpdate(t *testing.T, kiro map[string]any) json.RawMessage {
	t.Helper()
	return mustJSON(t, map[string]any{"sessionUpdate": "session_info_update", "_meta": map[string]any{"kiro": kiro}})
}

// newChildFixture is chat c1 on session sess-parent with child-1 learned from its running job.
func newChildFixture(t *testing.T) (*Translator, *baseDeps, *[]marotte.ServerEvent) {
	t.Helper()
	deps, events := newEventCaptureDeps()
	deps.parent = "sess-parent"
	tr := New(rolesOf(deps))
	tr.HandleJobUpdate(t.Context(), "c1", subagentJobMsg(t, "sess-parent", "child-1", "running"))
	return tr, deps, events
}

func childAttr(session string) FrameAttribution {
	return FrameAttribution{SessionID: session, Subagent: true}
}

// A sub-agent job names its child, recorded before the index names it, and the child stays the chat's after the job
// ends: a redirected turn runs after it.
func TestSubagent_LearnedFromItsJobAndKeptPastTheJobEnd(t *testing.T) {
	tr, deps, _ := newChildFixture(t)
	children := deps.children

	attr := tr.Attribute("c1", "child-1", nil)
	if !attr.Subagent || attr.Step || attr.ChatOwned() || attr.SessionID != "child-1" {
		t.Errorf("Attribute(child-1) = %+v, want the chat's sub-agent", attr)
	}
	if got := children.records["c1/child-1"].State; got != marotte.BackgroundJobRunning {
		t.Errorf("record state = %q, want running", got)
	}
	if !tr.foreignSession("c1", "child-1") {
		t.Error("foreignSession(child-1) = false: the chat's dedup guards would take the child's frames")
	}
	if other := tr.Attribute("c2", "child-1", nil); other.Subagent {
		t.Errorf("Attribute on another chat = %+v, want not its sub-agent", other)
	}

	tr.HandleJobUpdate(t.Context(), "c1", subagentJobMsg(t, "sess-parent", "child-1", "cancelled"))
	if !tr.Attribute("c1", "child-1", nil).Subagent {
		t.Error("child-1 is no longer the chat's after its job ended")
	}
	if got := children.records["c1/child-1"].State; got != marotte.BackgroundJobCancelled {
		t.Errorf("record state after the end = %q, want cancelled", got)
	}

	tr.HandleJobUpdate(t.Context(), "c1", jobUpdateMsg(t, "sess-parent", "shell-1", "running"))
	if tr.Attribute("c1", "shell-1", nil).Subagent {
		t.Error("a shell job was learned as a child session")
	}

	tr.ForgetChatJobs("c1")
	if !tr.Attribute("c1", "child-1", nil).Subagent {
		t.Error("a close forgot child-1, whose frames KAS can still send")
	}
	tr.ForgetSubagents("c1")
	if tr.Attribute("c1", "child-1", nil).Subagent {
		t.Error("child-1 is still the chat's after the chat was deleted")
	}
}

// A record the store refuses names no child, so nothing is filed for it.
func TestSubagent_ARefusedRecordLearnsNoChild(t *testing.T) {
	deps, _ := newEventCaptureDeps()
	deps.parent = "sess-parent"
	deps.SubagentLogs()
	deps.children.recordErr = chat.ErrTombstoned
	tr := New(rolesOf(deps))
	tr.HandleJobUpdate(t.Context(), "c1", subagentJobMsg(t, "sess-parent", "child-1", "running"))
	if tr.Attribute("c1", "child-1", nil).Subagent {
		t.Error("a child whose record was refused is attributed as the chat's sub-agent")
	}
}

// No job of a child's joins the chat's job list.
func TestSubagent_AChildsJobIsNotOnTheChatsJobList(t *testing.T) {
	tr, _, events := newChildFixture(t)
	before := len(*events)
	tr.HandleJobUpdate(t.Context(), "c1", jobUpdateMsg(t, "child-1", "shell-of-child", "running"))
	for _, e := range (*events)[before:] {
		if e.Type == marotte.EventJobUpdate {
			t.Errorf("a child's job reached the chat's job list: %+v", e.Payload)
		}
	}
}

// The moved card names its child, the second source beside the job update, and names it as the card's delegate.
func TestSubagent_TheMovedCardNamesItsChildAsTheDelegate(t *testing.T) {
	deps, events := newEventCaptureDeps()
	deps.parent = "sess-parent"
	tr := New(rolesOf(deps))
	ctx := t.Context()
	tr.HandleToolCall(ctx, "c1", mustJSON(t, map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "tc-sub", "title": "Sub-agent: reviewer", "kind": "other",
		"status": "pending", "_meta": map[string]any{"kiro": map[string]any{"toolId": "run_subagent_session"}},
	}), FrameAttribution{SessionID: "sess-parent"})
	tr.HandleToolCallUpdate(ctx, "c1", mustJSON(t, map[string]any{
		"sessionUpdate": "tool_call_update", "toolCallId": "tc-sub", "status": "in_progress",
		"_meta": map[string]any{"kiro": map[string]any{"job": map[string]any{"id": "child-1", "kind": "subagent"}}},
	}), FrameAttribution{SessionID: "sess-parent"})

	if !tr.Attribute("c1", "child-1", nil).Subagent {
		t.Error("the moved card did not name its child")
	}
	var named bool
	for _, e := range *events {
		if p, ok := e.Payload.(marotte.ToolProgressPayload); ok && e.Type == marotte.EventToolProgress && p.ToolCallID == "tc-sub" {
			named = named || p.AgentSubtaskID == "child-1"
		}
	}
	if !named {
		t.Error("no tool_progress named child-1 as the card's delegate")
	}
}

// The recorded delegation, its job update before its move as KAS sends them, records the child with the agent its
// call names and the card that delegated, beside the job's task and state.
func TestSubagent_TheRecordNamesTheAgentAndTheCard(t *testing.T) {
	lines := loadKASLines(t, "subagent_session")
	rec := testsupport.KASJobUpdates(t, "subagent_session", "subagent")[0]
	parent, child := rec.SessionID, rec.ID
	card := delegatingCall(t, lines, parent)
	if named := jobCard(t, lines, child); named != card {
		t.Fatalf("the capture's job meta names card %s, want the delegating call %s", named, card)
	}
	deps, _ := newEventCaptureDeps()
	deps.parent = parent
	tr := New(rolesOf(deps))
	ctx := t.Context()
	attr := FrameAttribution{SessionID: parent}
	moved := false
	for _, l := range lines {
		if l.Dir != "in" || moved {
			continue
		}
		switch l.Frame.Method {
		case "_kiro/job/update":
			tr.HandleJobUpdate(ctx, "c1", &marotte.RPCResponse{Method: l.Frame.Method, Params: l.Frame.Params})
		case marotte.MethodSessionUpdate:
			env, base, ok := DecodeSessionUpdate(l.Frame.Params)
			if !ok || env.SessionID != parent {
				continue
			}
			switch base.Kind {
			case marotte.ACPUpdateToolCall:
				tr.HandleToolCall(ctx, "c1", env.Update, attr)
			case marotte.ACPUpdateToolUpdate:
				tr.HandleToolCallUpdate(ctx, "c1", env.Update, attr)
				moved = true
			case marotte.ACPUpdateAgentChunk, marotte.ACPUpdateThoughtChunk, marotte.ACPUpdatePlan,
				marotte.ACPUpdateModeChange, marotte.ACPUpdateSessionInfo, marotte.ACPUpdateAvailableCommands,
				marotte.ACPUpdateConfigOption, marotte.ACPUpdateUsage:
			}
		}
	}
	got := deps.children.records["c1/"+child]
	if got.Agent != "general-task-execution" || got.Card != card {
		t.Errorf("record = %+v, want agent general-task-execution and card %s", got, card)
	}
	if got.State != marotte.BackgroundJobRunning || !strings.HasPrefix(got.Description, "general-task-execution") {
		t.Errorf("record = %+v, want the running job's task", got)
	}
}

// delegatingCall is the id of the first sub-agent tool call lines' session parent opens.
func delegatingCall(t *testing.T, lines []kasLine, parent string) string {
	t.Helper()
	for _, l := range lines {
		var p struct {
			SessionID string `json:"sessionId"`
			Update    struct {
				Kind       string `json:"sessionUpdate"`
				ToolCallID string `json:"toolCallId"`
				Meta       struct {
					Kiro struct {
						ToolID string `json:"toolId"`
					} `json:"kiro"`
				} `json:"_meta"`
			} `json:"update"`
		}
		if l.Dir == "in" && l.Frame.Method == marotte.MethodSessionUpdate && json.Unmarshal(l.Frame.Params, &p) == nil &&
			p.SessionID == parent && p.Update.Kind == string(marotte.ACPUpdateToolCall) && p.Update.Meta.Kiro.ToolID == "run_subagent_session" {
			return p.Update.ToolCallID
		}
	}
	t.Fatalf("session %s opens no recorded sub-agent call", parent)
	return ""
}

// jobCard is the tool call whose updates name child's job.
func jobCard(t *testing.T, lines []kasLine, child string) string {
	t.Helper()
	for _, l := range lines {
		var p struct {
			Update struct {
				ToolCallID string `json:"toolCallId"`
				Meta       struct {
					Kiro struct {
						Job struct {
							ID string `json:"id"`
						} `json:"job"`
					} `json:"kiro"`
				} `json:"_meta"`
			} `json:"update"`
		}
		if l.Dir == "in" && l.Frame.Method == marotte.MethodSessionUpdate && json.Unmarshal(l.Frame.Params, &p) == nil &&
			p.Update.Meta.Kiro.Job.ID == child {
			return p.Update.ToolCallID
		}
	}
	t.Fatalf("no recorded tool call names job %s", child)
	return ""
}

// The child's first task, echoed on its session, is the prompt its first turn opens with (a notification row is
// not); its turn_start joins that turn, its content folds into it, and the parent hears only subagent_log.
func TestSubagentPrompt_TheEchoedTaskOpensTheChildTurn(t *testing.T) {
	tr, deps, events := newChildFixture(t)
	ctx := t.Context()
	attr := childAttr("child-1")
	before := len(*events)

	tr.HandleSubagentPrompt(ctx, "c1", mustJSON(t, map[string]any{
		"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "[JOB NOTIFICATION]"},
		"_meta": map[string]any{"kiro": map[string]any{"notification": map[string]any{"kind": "system-notification"}}},
	}), attr)
	tr.HandleSubagentPrompt(ctx, "c1", mustJSON(t, map[string]any{
		"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "review the diff"},
	}), attr)
	tr.HandleSubagentInfoUpdate(ctx, "c1", infoUpdate(t, map[string]any{"kind": "turn_start", "turnStart": true}), attr)
	tr.HandleAssistantChunk(ctx, "c1", mustJSON(t, map[string]any{
		"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "looks fine"},
	}), false, attr)
	tr.HandleToolCall(ctx, "c1", mustJSON(t, map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "tc-read", "title": "Read main.go", "kind": "read", "status": "pending",
	}), attr)
	tr.HandleSubagentInfoUpdate(ctx, "c1", infoUpdate(t, map[string]any{
		"kind": "turn_end", "turnEnd": map[string]any{"stopReason": "end_turn"},
	}), attr)

	if got := deps.children.prompts["c1/child-1"]; !slices.Equal(got, []string{"review the diff"}) {
		t.Errorf("child turns opened with prompts %q, want one turn on the echoed task", got)
	}
	got := kinds(deps.children.entries("c1", "child-1"))
	if !slices.Contains(got, marotte.EntryKindText) || !slices.Contains(got, marotte.EntryKindToolCall) ||
		!slices.Contains(got, marotte.EntryKindTurnClose) {
		t.Errorf("child log = %v, want the text, the tool call and the turn's close", got)
	}
	if n := len(deps.turns.chatLog["c1"]); n != 0 {
		t.Errorf("the parent's log holds %d entries, want none", n)
	}
	for _, e := range (*events)[before:] {
		if e.Type != marotte.EventSubagentLog {
			t.Errorf("a child frame announced %s on the parent, want only subagent_log", e.Type)
		}
	}
}

// A child's tool result that arrives after its turn closed lands in the child's log, never the parent's.
func TestLateChildToolResult_GoesToTheChildLog(t *testing.T) {
	tr, deps, _ := newChildFixture(t)
	ctx := t.Context()
	attr := childAttr("child-1")
	tr.HandleSubagentInfoUpdate(ctx, "c1", infoUpdate(t, map[string]any{"kind": "turn_start", "turnStart": true}), attr)
	tr.HandleToolCall(ctx, "c1", mustJSON(t, map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "tc-read", "title": "Read main.go", "kind": "read", "status": "pending",
	}), attr)
	tr.HandleSubagentInfoUpdate(ctx, "c1", infoUpdate(t, map[string]any{
		"kind": "turn_end", "turnEnd": map[string]any{"stopReason": "cancelled"},
	}), attr)
	parentBefore := slices.Clone(deps.turns.chatLog["c1"])

	tr.HandleToolCallUpdate(ctx, "c1", mustJSON(t, map[string]any{
		"sessionUpdate": "tool_call_update", "toolCallId": "tc-read", "status": "completed",
		"content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "package main"}}},
	}), attr)

	var late bool
	for _, e := range deps.children.entries("c1", "child-1") {
		if e.Kind == marotte.EntryKindToolResult && e.ID == marotte.ToolResultID("tc-read") {
			r := decodePayload[marotte.EntryToolResult](t, &e)
			late = late || r.Status == marotte.ToolCompleted
		}
	}
	if !late {
		t.Errorf("child log = %v, want the late completed result", kinds(deps.children.entries("c1", "child-1")))
	}
	if got := deps.turns.chatLog["c1"]; !slices.EqualFunc(got, parentBefore, func(a, b marotte.Entry) bool { return a.ID == b.ID }) {
		t.Errorf("the parent's log moved: %v", kinds(got))
	}
}

// A child's withdrawn ask retires by its own ask id, whatever its outcome; a sibling's ask stays.
func TestChildAsk_WithdrawnOnCancelSiblingSurvives(t *testing.T) {
	tr, deps, _ := newChildFixture(t)
	ctx := t.Context()
	tr.HandleJobUpdate(ctx, "c1", subagentJobMsg(t, "sess-parent", "child-2", "running"))
	resolved := func(outcome, askID string) json.RawMessage {
		return infoUpdate(t, map[string]any{"kind": "interaction_resolved", "interactionResolved": map[string]any{
			"toolCallId": "tc-x", "outcome": outcome, "_meta": map[string]any{"kiro": map[string]any{"askId": askID}},
		}})
	}
	tr.HandleSubagentInfoUpdate(ctx, "c1", resolved("cancelled", "ask-a"), childAttr("child-1"))
	tr.HandleSubagentInfoUpdate(ctx, "c1", resolved("selected", "ask-b"), childAttr("child-2"))
	tr.HandleSubagentInfoUpdate(ctx, "c1", resolved("rule_decided", "ask-c"), childAttr("child-2"))

	if want := []string{"c1/ask-a", "c1/ask-c"}; !slices.Equal(deps.withdrawn, want) {
		t.Errorf("withdrawn = %q, want %q", deps.withdrawn, want)
	}
}

// A terminal job update closes the child's open turn from the job's outcome; with no open turn it closes nothing.
func TestSubagentJobEnd_ClosesTheChildsOpenTurn(t *testing.T) {
	tr, deps, _ := newChildFixture(t)
	ctx := t.Context()
	attr := childAttr("child-1")
	tr.HandleSubagentInfoUpdate(ctx, "c1", infoUpdate(t, map[string]any{"kind": "turn_start", "turnStart": true}), attr)
	tr.HandleJobUpdate(ctx, "c1", subagentJobMsg(t, "sess-parent", "child-1", "cancelled"))
	if _, open := deps.children.SubagentOpenTurn("c1", "child-1"); open {
		t.Fatal("the child's turn is still open after its job ended")
	}
	var closes int
	for _, e := range deps.children.entries("c1", "child-1") {
		if e.Kind == marotte.EntryKindTurnClose {
			closes++
			if c := decodePayload[marotte.EntryTurnClose](t, &e); c.Outcome != marotte.ConcludeStopReason(marotte.StopReasonCancelled).Outcome {
				t.Errorf("turn closed %q, want the cancelled outcome", c.Outcome)
			}
		}
	}
	tr.HandleJobUpdate(ctx, "c1", subagentJobMsg(t, "sess-parent", "child-1", "cancelled"))
	if closes != 1 || len(deps.children.prompts["c1/child-1"]) != 1 {
		t.Errorf("closes = %d, turns = %d; want one turn closed once", closes, len(deps.children.prompts["c1/child-1"]))
	}
}

// kiro-cli echoes no redirect: the user_message_id_assigned it sends on the child's session is its taking the
// redirect, which the child's log is told under the assigned id, and nothing else in the frame is read.
func TestSubagentRedirect_TakenOnItsUserMessageID(t *testing.T) {
	tr, deps, _ := newChildFixture(t)
	tr.HandleSubagentInfoUpdate(t.Context(), "c1",
		infoUpdate(t, map[string]any{"kind": "user_message_id_assigned", "userMessageId": "um-7"}), childAttr("child-1"))
	if got := deps.children.accepted["c1/child-1"]; !slices.Equal(got, []string{"um-7"}) {
		t.Errorf("accepted = %v, want the assigned id um-7", got)
	}
	if got := deps.children.prompts["c1/child-1"]; len(got) != 0 {
		t.Errorf("the frame opened turns %v, want none", got)
	}
}

// The replayed run_subagent_session card names its child by the job KAS moved it into, as the live fold does.
func TestProjection_RunSubagentSessionCardIsADelegate(t *testing.T) {
	call := pair(marotte.ACPUpdateToolCall, mustJSON(t, map[string]any{
		"sessionUpdate": string(marotte.ACPUpdateToolCall), "toolCallId": "tc-sub", "title": "Sub-agent: reviewer",
		"kind": "other", "status": "in_progress",
		"_meta": map[string]any{"kiro": map[string]any{
			"replay": true, "toolId": "run_subagent_session", "messageId": "tc-sub-call", "timestamp": "2026-12-07T10:00:00.000Z",
		}},
	}))
	moved := pair(marotte.ACPUpdateToolUpdate, mustJSON(t, map[string]any{
		"sessionUpdate": string(marotte.ACPUpdateToolUpdate), "toolCallId": "tc-sub", "status": "in_progress",
		"_meta": map[string]any{"kiro": map[string]any{
			"replay": true, "job": map[string]any{"id": "child-1", "kind": "subagent"},
		}},
	}))
	turns := chatProject([][2]any{turnStartFrame(t), call, moved, turnEndFrame(t, "end_turn")})
	if len(turns) != 1 {
		t.Fatalf("projected %d turns, want 1:\n%s", len(turns), dumpTurns(turns))
	}
	var created *marotte.EntryToolCall
	var res *marotte.EntryToolResult
	for i := range turns[0].Entries {
		switch e := &turns[0].Entries[i]; e.Kind {
		case marotte.EntryKindToolCall:
			c := decodePayload[marotte.EntryToolCall](t, e)
			created = &c
		case marotte.EntryKindToolResult:
			r := decodePayload[marotte.EntryToolResult](t, e)
			res = &r
		default:
		}
	}
	if created == nil || res == nil {
		t.Fatalf("entries:\n%s\nwant the card and its result", dumpTurns(turns))
	}
	if settled := marotte.SettledToolCall(created, res); settled.AgentSubtaskID != "child-1" {
		t.Errorf("settled card's delegate = %q, want child-1", settled.AgentSubtaskID)
	}
}

// A sub-agent session's fallback reaches its own log, and the chat's turn in the child's lane, where its card reads it.
func TestHandleSubagentInfoUpdate_ModelFallbackReachesTheChildsLogAndItsCard(t *testing.T) {
	h, tr := newElicitationHarness()
	h.deps.parent = "sess-parent"
	ctx := t.Context()
	tr.HandleAssistantChunk(ctx, "c1", mustJSON(t, map[string]any{
		"content": map[string]any{"type": "text", "text": "delegating"},
	}), false, FrameAttribution{})
	tr.HandleJobUpdate(ctx, "c1", subagentJobMsg(t, "sess-parent", "child-1", "running"))
	child := childAttr("child-1")
	tr.HandleSubagentInfoUpdate(ctx, "c1", infoUpdate(t, map[string]any{"kind": "turn_start", "turnStart": true}), child)
	tr.HandleSubagentInfoUpdate(ctx, "c1", infoUpdate(t, map[string]any{
		"kind": "model_fallback", "from": "a", "to": "b", "scope": "session", "trigger": "refusal",
	}), child)

	childTurn, open := tr.subagentLogs.SubagentOpenTurn("c1", "child-1")
	if !open {
		t.Fatal("the child has no open turn")
	}
	want := []marotte.EntryModelFallback{{From: "a", To: "b", Scope: "session", Trigger: "refusal"}}
	for lane, entries := range map[string][]marotte.Entry{
		"": h.deps.turns.entriesOf(childTurn), "child-1": h.deps.chatEntries("c1"),
	} {
		got := slices.DeleteFunc(slices.Clone(entries), func(e marotte.Entry) bool { return e.Kind != marotte.EntryKindModelFallback })
		if !slices.Equal(modelFallbacksOf(t, got), want) || got[0].Lane != lane {
			t.Errorf("model_fallback = %+v, want the one in lane %q", got, lane)
		}
	}
}
