package translate

import (
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

func subagentJobMsg(t *testing.T, parent, child, status string) *marotte.RPCResponse {
	t.Helper()
	p := map[string]any{
		"sessionId": parent, "id": child, "kind": "subagent", "description": "Sub-agent: reviewer",
		"status": status, "startedAt": jobStarted,
	}
	return &marotte.RPCResponse{Method: "_kiro/job/update", Params: mustJSON(t, p)}
}

// The parent's job/update of kind subagent names the child session (its id is the job's) until the job ends.
func TestSubagentSessionRegistry_LearnsFromJobUpdate(t *testing.T) {
	deps, _ := newEventCaptureDeps()
	deps.parent = "sess-parent"
	tr := New(rolesOf(deps))

	tr.HandleJobUpdate(t.Context(), "c1", subagentJobMsg(t, "sess-parent", "child-1", "running"))
	c, ok := tr.SubagentChildOf("child-1")
	if !ok || c.Chat != "c1" || c.Description != "Sub-agent: reviewer" {
		t.Fatalf("SubagentChildOf(child-1) = %+v, %v; want c1's running child", c, ok)
	}
	tr.HandleJobUpdate(t.Context(), "c1", jobUpdateMsg(t, "sess-parent", "shell-1", "running"))
	if _, ok := tr.SubagentChildOf("shell-1"); ok {
		t.Error("a shell job registered as a child session")
	}
	tr.HandleJobUpdate(t.Context(), "c1", subagentJobMsg(t, "sess-parent", "child-1", "completed"))
	if _, ok := tr.SubagentChildOf("child-1"); ok {
		t.Error("child-1 still registered after its job ended")
	}
}

// A registered child's frame is the chat's sub-agent, never a step with an empty run nor the chat's own.
func TestAttribute_SubagentSessionFrameIsTheDelegatesLane(t *testing.T) {
	deps, _ := newEventCaptureDeps()
	deps.parent = "sess-parent"
	tr := New(rolesOf(deps))
	tr.HandleJobUpdate(t.Context(), "c1", subagentJobMsg(t, "sess-parent", "child-1", "running"))

	attr := tr.Attribute("c1", "child-1", nil)
	if !attr.Subagent || attr.Step || attr.ChatOwned() || attr.SessionID != "child-1" {
		t.Errorf("Attribute(child-1) = %+v, want the sub-agent's, not chat-owned", attr)
	}
	if other := tr.Attribute("c2", "child-1", nil); other.Subagent {
		t.Errorf("Attribute on another chat = %+v, want not that chat's sub-agent", other)
	}
	if !tr.foreignSession("c1", "child-1") {
		t.Error("foreignSession(child-1) = false: the chat's dedup guards would take the child's frames")
	}
}

// The run_subagent_session card names its child by the job KAS moved it into, so its replay settles as the delegate
// invocation of that child, as the live fold does.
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
		}
	}
	if created == nil || res == nil {
		t.Fatalf("entries:\n%s\nwant the card and its result", dumpTurns(turns))
	}
	settled := marotte.SettledToolCall(created, res)
	if settled.AgentSubtaskID != "child-1" || res.Status != marotte.ToolCompleted || res.Job == nil {
		t.Errorf("settled card = {subtask %q, status %s, job %+v}, want child-1's delegate, completed with its job",
			settled.AgentSubtaskID, res.Status, res.Job)
	}
}
