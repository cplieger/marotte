package agent

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"

	"github.com/cplieger/go/sse/v3"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
)

// childFixtureFrames is subagent_session.jsonl's live notifications that a chat's lane takes for its sub-agent: the
// job updates and every frame of the child session, the recorded parent's id rewritten to parent.
func childFixtureFrames(t *testing.T, parent string) []*marotte.RPCResponse {
	t.Helper()
	recParent, recChild := recordedSubagent(t)
	var out []*marotte.RPCResponse
	for _, l := range loadKASCorpusFile(t, "subagent_session").Live {
		f := l.frame(t)
		if l.Dir != "in" || f.ID != nil || f.Method == "" {
			continue
		}
		if f.Method != methodKiroJobUpdate && sessionIDOfParams(f.Params) != recChild {
			continue
		}
		raw := bytes.ReplaceAll(l.Frame, []byte(recParent), []byte(parent))
		var msg marotte.RPCResponse
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		out = append(out, &msg)
	}
	return out
}

// delegatedTask is the prompt capture name's first sub-agent call hands its child.
func delegatedTask(t *testing.T, name string) string {
	t.Helper()
	for _, l := range loadKASCorpusFile(t, name).Live {
		f := l.frame(t)
		var p struct {
			Update struct {
				Kind     string `json:"sessionUpdate"`
				RawInput struct {
					Prompt string `json:"prompt"`
				} `json:"rawInput"`
				Meta struct {
					Kiro struct {
						ToolID string `json:"toolId"`
					} `json:"kiro"`
				} `json:"_meta"`
			} `json:"update"`
		}
		if l.Dir == "in" && f.Method == marotte.MethodSessionUpdate && json.Unmarshal(f.Params, &p) == nil &&
			p.Update.Kind == string(marotte.ACPUpdateToolCall) && p.Update.Meta.Kiro.ToolID == "run_subagent_session" {
			return p.Update.RawInput.Prompt
		}
	}
	t.Fatalf("%s holds no sub-agent call", name)
	return ""
}

func childUpdate(t *testing.T, update map[string]any) *marotte.RPCResponse {
	t.Helper()
	_, recChild := recordedSubagent(t)
	return &marotte.RPCResponse{Method: marotte.MethodSessionUpdate, Params: mustJSON(t, map[string]any{
		"sessionId": string(recChild), "update": update,
	})}
}

// chatState is a chat record without what a child's frames may move: its credits, billed to the chat.
func chatState(t *testing.T, h *Runtime, chatID marotte.ChatID) marotte.Chat {
	t.Helper()
	c, ok, err := h.chatStore.Lookup(t.Context(), chatID)
	if err != nil || !ok {
		t.Fatalf("Lookup(%s) = %v, %v", chatID, ok, err)
	}
	out := *c
	out.Usage.Credits, out.Usage.MeteringItems, out.CreditOffset, out.SessionCredits, out.UpdatedAt = 0, nil, 0, 0, 0
	return out
}

// Every kind a sub-agent session sends folds into the child's own log or nowhere: the chat's record, its log, the
// model catalog and its content events stay as they were, and the child's log holds both of its turns.
func TestChildFrames_EveryKindLeavesTheParent(t *testing.T) {
	t.Parallel()
	_, recChild := recordedSubagent(t)
	h, cs, _ := newTestHub(t)
	openChat(t, h, "c1")
	_, _ = cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.CurrentModeID = "code"; return true })
	parent := h.coord.ParentACPSession("c1")
	if parent == "" {
		t.Fatal("Setup: c1 has no session")
	}
	origin := h.originOf("c1")
	frames := childFixtureFrames(t, parent)
	if len(frames) < 2 || frames[0].Method != methodKiroJobUpdate {
		t.Fatalf("Setup: %d frames, want the job update first", len(frames))
	}
	h.translateACPEvent("c1", origin, frames[0])

	recordBefore := chatState(t, h, "c1")
	logBefore := len(logOf(t, cs, "c1"))
	_, modelsBefore, _, _ := h.catalog.liveStamped()
	head := h.bus.fanout.Position(sse.All()).Head

	for _, f := range frames[1:] {
		h.translateACPEvent("c1", origin, f)
	}
	for _, u := range []map[string]any{
		{"sessionUpdate": "current_mode_update", "currentModeId": "chat"},
		{"sessionUpdate": "usage_update", "used": 50, "size": 100},
	} {
		h.translateACPEvent("c1", origin, childUpdate(t, u))
	}

	if got := chatState(t, h, "c1"); !sameJSON(mustJSON(t, got), mustJSON(t, recordBefore)) {
		t.Errorf("the chat's record moved:\n got  %s\n want %s", mustJSON(t, got), mustJSON(t, recordBefore))
	}
	if n := len(logOf(t, cs, "c1")); n != logBefore {
		t.Errorf("the chat's log grew from %d to %d entries", logBefore, n)
	}
	if _, models, _, _ := h.catalog.liveStamped(); !sameJSON(mustJSON(t, models), mustJSON(t, modelsBefore)) {
		t.Error("the child's config option moved the model catalog")
	}
	for _, e := range h.bus.fanout.Snapshot(sse.All()) {
		if e.Offset <= head {
			continue
		}
		var msg marotte.ServerEvent
		if json.Unmarshal(e.Event.Data, &msg) != nil || msg.ChatID != "c1" {
			continue
		}
		switch msg.Type {
		case marotte.EventModeChanged, marotte.EventWorkingLabel, marotte.EventToolProgress, marotte.EventTurnOpened,
			marotte.EventTurnClosed, marotte.EventEntryAppended, marotte.EventEntryOpened, marotte.EventEntrySealed,
			marotte.EventEntryDelta:
			t.Errorf("a child frame announced %s on the chat", msg.Type)
		default:
		}
	}

	entries, err := cs.SubagentEntries(t.Context(), "c1", string(recChild))
	if err != nil {
		t.Fatalf("SubagentEntries: %v", err)
	}
	var opens []marotte.EntryTurnOpen
	var kinds []marotte.EntryKind
	for i := range entries {
		kinds = append(kinds, entries[i].Kind)
		if entries[i].Kind == marotte.EntryKindTurnOpen {
			var o marotte.EntryTurnOpen
			if err := json.Unmarshal(entries[i].Payload, &o); err != nil {
				t.Fatal(err)
			}
			opens = append(opens, o)
		}
	}
	if len(opens) != 2 {
		t.Fatalf("child log has %d turns, want the task's and the redirect's: %v", len(opens), kinds)
	}
	if task := delegatedTask(t, "subagent_session"); opens[0].Prompt == nil || opens[0].Prompt.Text != task {
		t.Errorf("first child turn's prompt = %+v, want the echoed task %q", opens[0].Prompt, task)
	}
	for _, k := range []marotte.EntryKind{marotte.EntryKindText, marotte.EntryKindToolResult} {
		if !slices.Contains(kinds, k) {
			t.Errorf("child log %v holds no %s", kinds, k)
		}
	}
	if !slices.Contains(kinds, marotte.EntryKindTurnClose) {
		t.Errorf("child log %v holds no turn close", kinds)
	}
}

// A notification a sub-agent session sends about its own session reaches no workspace handler; the chat's own does.
func TestChildSessionNotice_IsDropped(t *testing.T) {
	t.Parallel()
	_, recChild := recordedSubagent(t)
	h, _, _ := newTestHub(t)
	openChat(t, h, "c1")
	parent := h.coord.ParentACPSession("c1")
	origin := h.originOf("c1")
	h.translateACPEvent("c1", origin, childFixtureFrames(t, parent)[0])
	docsChanged := func(session string) bool {
		head := h.bus.fanout.Position(sse.All()).Head
		h.translateACPEvent("c1", origin, &marotte.RPCResponse{
			Method: methodV3ProgressiveContext, Params: mustJSON(t, map[string]any{"sessionId": session}),
		})
		for _, e := range h.bus.fanout.Snapshot(sse.All()) {
			var msg marotte.ServerEvent
			if e.Offset > head && json.Unmarshal(e.Event.Data, &msg) == nil && msg.Type == marotte.EventKiroDocsChanged {
				return true
			}
		}
		return false
	}
	if docsChanged(string(recChild)) {
		t.Error("the child's progressive-context notice reached the workspace handler")
	}
	if !docsChanged(parent) {
		t.Error("Setup: the chat's own progressive-context notice reached no handler")
	}
}

// A close keeps the chat's children, whose frames KAS can still send; its delete forgets them.
func TestChildren_KeptByACloseForgottenByADelete(t *testing.T) {
	t.Parallel()
	_, recChild := recordedSubagent(t)
	h, _, _ := newTestHub(t)
	openChat(t, h, "c1")
	parent := h.coord.ParentACPSession("c1")
	h.translateACPEvent("c1", h.originOf("c1"), childFixtureFrames(t, parent)[0])
	if !h.translator.IsSubagent("c1", string(recChild)) {
		t.Fatal("Setup: the job update named no child")
	}
	h.CloseChatState(t.Context(), "c1", false)
	if !h.translator.IsSubagent("c1", string(recChild)) {
		t.Error("the close forgot the child")
	}
	h.DeleteChatStateByChain(t.Context(), "c1", []string{parent}, command.RunStopChatDeleted)
	if h.translator.IsSubagent("c1", string(recChild)) {
		t.Error("the delete kept the child")
	}
}
