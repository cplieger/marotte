package agent

import (
	"encoding/json"
	"slices"
	"strings"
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

// raceAWakeWithAnOpeningPrompt places a wake while the user's prompt is written but kiro-cli has not started its turn,
// with grelotPromptHook's trigger listed or not, and answers the turn's log, the wake's steer id and the count of
// session/steer calls made before turn_start.
func raceAWakeWithAnOpeningPrompt(t *testing.T, listed bool) (entries []marotte.Entry, steerID string, early int) {
	t.Helper()
	s, cs, br := steerOpsHub(t)
	h := s.h
	h.hookTriggers.mu.Lock()
	if listed {
		h.hookTriggers.listed[grelotPromptHook] = "UserPromptSubmit"
	}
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
	turn, _ := h.stagePromptTurn(t, "c1")

	if _, err := h.dispatcher.Notify(t.Context(), "c1", raceWake,
		&marotte.Caller{Kind: marotte.CallerKindMarotte, Label: "marotte"}, command.NotifyOptions{}); err != nil {
		t.Fatalf("Setup: the wake = %v, want accepted", err)
	}
	joinInflight(h)
	early = countCalls(br, marotte.MethodSessionSteer)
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
	fold(injectedMsg(held[0], raceWake+"\n\n<HOOK_INSTRUCTION>\ngrelot: 0 unread\n\n</HOOK_INSTRUCTION>"))
	fold(newTurnEndMsg("end_turn"))
	h.coord.releaseTurn("c1", turn)
	if got := k.steered(); !slices.Equal(got, []string{raceWake}) {
		t.Errorf("steers sent = %q, want the wake once", got)
	}
	return logOf(t, cs, "c1"), held[0], early
}

const raceWake = "[marotte] marotte (automated, not the user): 1 of your workflow runs needs attention."

// wakeRaceOrder is the log as kind:id, for a failure message.
func wakeRaceOrder(entries []marotte.Entry) []string {
	order := make([]string, 0, len(entries))
	for _, e := range entries {
		order = append(order, string(e.Kind)+":"+e.ID)
	}
	return order
}

// kiro-cli runs its UserPromptSubmit hooks on an opening prompt and on a steer sent before its turn_start at once, so
// the turn would open on two identical Hook fired cards with nothing to say the second ran on the wake. The wake goes
// to kiro-cli once, after its turn started, and its card is filed with the wake's steer.
func TestWake_RacingAnOpeningPromptFilesItsHookCardWithItsSteer(t *testing.T) {
	t.Parallel()
	entries, steerID, early := raceAWakeWithAnOpeningPrompt(t, true)

	if early != 0 {
		t.Errorf("session/steer calls before kiro-cli started the turn = %d, want 0: the wake's hooks raced the prompt's",
			early)
	}
	at := func(id string, kind marotte.EntryKind) int {
		return slices.IndexFunc(entries, func(e marotte.Entry) bool { return e.ID == id && e.Kind == kind })
	}
	card, steer := at("hook-op-steer", marotte.EntryKindToolCall), at(steerID, marotte.EntryKindSteer)
	prompt := at("hook-op-prompt", marotte.EntryKindToolCall)
	if card < 0 || steer < 0 || prompt < 0 {
		t.Fatalf("log holds the prompt's card at %d, the wake's card at %d and its steer at %d, want all three",
			prompt, card, steer)
	}
	if card != steer-1 {
		t.Errorf("the wake's hook card is entry %d and its steer %d, want the card directly before its steer; log = %v",
			card, steer, wakeRaceOrder(entries))
	}
}

// A hook card whose trigger no list names is filed where it lands, even while a steer is in flight: it could be a
// tool's hook, and holding it for the steer would move it past the tool calls that follow.
func TestWake_AHookCardOfAnUnlistedTriggerIsFiledWhereItLands(t *testing.T) {
	t.Parallel()
	entries, steerID, _ := raceAWakeWithAnOpeningPrompt(t, false)

	card := slices.IndexFunc(entries, func(e marotte.Entry) bool { return e.ID == "hook-op-steer" })
	tool := slices.IndexFunc(entries, func(e marotte.Entry) bool {
		return e.Kind == marotte.EntryKindToolCall && strings.HasPrefix(e.ID, "press-tc-")
	})
	steer := slices.IndexFunc(entries, func(e marotte.Entry) bool { return e.ID == steerID && e.Kind == marotte.EntryKindSteer })
	if card < 0 || tool < 0 || steer < 0 {
		t.Fatalf("log holds the card at %d, the agent's tool call at %d and the steer at %d, want all three; log = %v",
			card, tool, steer, wakeRaceOrder(entries))
	}
	if card > tool {
		t.Errorf("the unlisted hook card is entry %d, after the tool call that followed it at %d; log = %v",
			card, tool, wakeRaceOrder(entries))
	}
}
