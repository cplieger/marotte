package agent

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
)

// grelotPromptHook is the workspace's one UserPromptSubmit hook, as kiro-cli names it in a hook_update frame.
const grelotPromptHook = "/config/home/.kiro/hooks/grelot.json#hook-1"

// promptHookFrame is the hook_update kiro-cli 3.10.1 sends as one UserPromptSubmit run of grelotPromptHook ends.
func promptHookFrame(operationID string) *marotte.RPCResponse {
	return newSessionInfoMsg(map[string]any{
		"kind": "hook_update",
		"hook": map[string]any{
			"hookId": grelotPromptHook, "operationId": operationID, "name": "grelot unread mail",
			"status": "completed", "actionType": "runCommand",
			"output": map[string]any{
				"command": "grelot hook kiro-cli prompt",
				"result":  map[string]any{"output": "grelot: 0 unread\n", "exitCode": 0},
			},
		},
	})
}

// A wake placed while the user's prompt is written but kiro-cli has not started its turn: kiro-cli runs its
// UserPromptSubmit hooks on the prompt and on the steer at once, so the turn opens on two identical Hook fired cards
// with nothing to say the second ran on the wake. The wake goes to kiro-cli once, after its turn started, and its
// card is filed with the wake's steer.
func TestWake_RacingAnOpeningPromptFilesItsHookCardWithItsSteer(t *testing.T) {
	t.Parallel()
	s, cs, br := steerOpsHub(t)
	h := s.h
	h.hookTriggers.mu.Lock()
	h.hookTriggers.listed[grelotPromptHook] = "UserPromptSubmit"
	h.hookTriggers.fresh = true
	h.hookTriggers.mu.Unlock()
	fold := func(m *marotte.RPCResponse) { h.translateACPEvent("c1", h.originOf("c1"), m) }
	k := kas320On(h, "c1", br)
	// handleSessionSteer runs the UserPromptSubmit hooks on a steer's words before it buffers them.
	br.mu.Lock()
	buffer := br.onCall
	br.onCall = func(method string, p map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		if method == marotte.MethodSessionSteer {
			fold(promptHookFrame("op-steer"))
		}
		return buffer(method, p)
	}
	br.mu.Unlock()
	const wake = "[marotte] marotte (automated, not the user): 1 of your workflow runs needs attention."
	const withHook = wake + "\n\n<HOOK_INSTRUCTION>\ngrelot: 0 unread\n\n</HOOK_INSTRUCTION>"
	turn, _ := h.stagePromptTurn(t, "c1")

	if _, err := h.dispatcher.Notify(t.Context(), "c1", wake,
		&marotte.Caller{Kind: marotte.CallerKindMarotte, Label: "marotte"}, command.NotifyOptions{}); err != nil {
		t.Fatalf("Setup: the wake = %v, want accepted", err)
	}
	joinInflight(h)
	early := countCalls(br, marotte.MethodSessionSteer)
	fold(promptHookFrame("op-prompt"))
	fold(newPromptTurnStartMsg(turn))
	waitForCall(t, br, marotte.MethodSessionSteer)
	joinInflight(h)
	held := k.holds()
	if len(held) != 1 {
		t.Fatalf("Setup: kiro-cli holds %v, want the wake's one steer", held)
	}
	// The agent opens a tool call before its next model call reads the steer, as a live turn does.
	fold(agentToolCallMsg())
	fold(injectedMsg(held[0], withHook))
	fold(newTurnEndMsg("end_turn"))
	h.coord.releaseTurn("c1", turn)

	if early != 0 {
		t.Errorf("session/steer calls before kiro-cli started the turn = %d, want 0: the wake's hooks raced the prompt's",
			early)
	}
	if got := k.steered(); !slices.Equal(got, []string{wake}) {
		t.Errorf("steers sent = %q, want the wake once", got)
	}
	entries := logOf(t, cs, "c1")
	at := func(id string, kind marotte.EntryKind) int {
		return slices.IndexFunc(entries, func(e marotte.Entry) bool { return e.ID == id && e.Kind == kind })
	}
	card, steer := at("hook-op-steer", marotte.EntryKindToolCall), at(held[0], marotte.EntryKindSteer)
	prompt := at("hook-op-prompt", marotte.EntryKindToolCall)
	if card < 0 || steer < 0 || prompt < 0 {
		t.Fatalf("log holds the prompt's card at %d, the wake's card at %d and its steer at %d, want all three",
			prompt, card, steer)
	}
	if card != steer-1 {
		var order []string
		for _, e := range entries {
			order = append(order, string(e.Kind)+":"+e.ID)
		}
		t.Errorf("the wake's hook card is entry %d and its steer %d, want the card directly before its steer; log = %v",
			card, steer, order)
	}
}
