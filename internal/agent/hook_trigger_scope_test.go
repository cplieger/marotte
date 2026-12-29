package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

const guardHook = "/w/.kiro/hooks/guard.json#hook-0"

func liveTrigger(c *hookTriggers, sessionID, hookID, operationID string) (string, bool) {
	return c.HookTrigger(translate.HookOperation{SessionID: sessionID, HookID: hookID, OperationID: operationID})
}

func projectionOf(t *testing.T, sessionID string, hooks ...kasHook) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"sessionId": sessionID, "hooks": hooks})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return raw
}

// replayedTriggers reloads a chat whose replay holds one card per operation of hookID and answers each card's trigger.
func replayedTriggers(t *testing.T, c *hookTriggers, hookID string, ops ...string) map[string]string {
	t.Helper()
	const chatID marotte.ChatID = "c1"
	rp := &replay{chats: noChats{}, projections: map[marotte.ChatID]*loadProjection{}, hookTriggers: c}
	rp.OpenReplayProjection(t.Context(), chatID, "s1", nil)
	frames := []json.RawMessage{
		replayUpdate(t, "user_message_chunk", "ONE", ""),
		replayUpdate(t, marotte.ACPUpdateSessionInfo, "", "turn_start"),
	}
	for _, op := range ops {
		hook, err := json.Marshal(map[string]any{
			"sessionUpdate": string(marotte.ACPUpdateSessionInfo),
			"_meta": map[string]any{"kiro": map[string]any{"replay": true, "kind": "hook_update", "hook": map[string]any{
				"hookId": hookID, "operationId": op, "name": "guard", "status": "completed", "actionType": "runCommand",
			}}},
		})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		frames = append(frames, hook)
	}
	frames = append(frames, replayUpdate(t, marotte.ACPUpdateSessionInfo, "", "turn_end"))
	for i, raw := range frames {
		kind := marotte.ACPUpdateSessionInfo
		if i == 0 {
			kind = "user_message_chunk"
		}
		if !rp.ingestReplayFrame(chatID, "s1", kind, raw) {
			t.Fatalf("frame %d was not consumed by a projection", i)
		}
	}
	rp.projMu.Lock()
	turns := rp.projections[chatID].proj.Turns()
	rp.projMu.Unlock()
	got := map[string]string{}
	for _, turn := range turns {
		for _, e := range turn.Entries {
			if e.Kind == marotte.EntryKindToolCall {
				var call marotte.EntryToolCall
				decodePayload(t, e, &call)
				got[call.ID] = call.HookTrigger
			}
		}
	}
	if len(got) != len(ops) {
		t.Fatalf("replayed hook cards = %v, want one per operation %v", got, ops)
	}
	return got
}

// A hook slot redefined after an operation ran: the replayed card keeps the trigger the operation ran under, and the
// slot's new definition names only the operations that ran under it.
func TestHookTriggers_AReplayedCardKeepsTheTriggerItsOperationRanUnder(t *testing.T) {
	t.Parallel()
	f := &fakeHookList{hooks: []kasHook{listedHook(guardHook, "PreToolUse")}}
	c := newInlineHookTriggers(f)
	c.changed(projectionOf(t, "s1", listedHook(guardHook, "PreToolUse")))
	if got, ok := liveTrigger(c, "s1", guardHook, "op-1"); !ok || got != "PreToolUse" {
		t.Fatalf("live op-1 trigger = (%q, %v), want PreToolUse", got, ok)
	}
	f.set([]kasHook{listedHook(guardHook, "Stop")}, nil)
	c.newGeneration()
	c.changed(projectionOf(t, "s1", listedHook(guardHook, "Stop")))
	if got, ok := liveTrigger(c, "s1", guardHook, "op-2"); !ok || got != "Stop" {
		t.Fatalf("live op-2 trigger = (%q, %v), want Stop", got, ok)
	}
	got := replayedTriggers(t, c, guardHook, "op-1", "op-2")
	if got["hook-op-1"] != "PreToolUse" || got["hook-op-2"] != "Stop" {
		t.Errorf("replayed triggers = %v, want hook-op-1 PreToolUse and hook-op-2 Stop", got)
	}
}

// An operation this process never named, a restored card after a restart, keeps an unknown trigger however warm the
// current definitions are: the slot may have been redefined since it ran.
func TestHookTriggers_AReplayedCardNoLiveFrameNamedStaysUnknown(t *testing.T) {
	t.Parallel()
	c := newInlineHookTriggers(&fakeHookList{hooks: []kasHook{listedHook(guardHook, "Stop")}})
	c.refresh()
	c.changed(projectionOf(t, "s1", listedHook(guardHook, "Stop")))
	got := replayedTriggers(t, c, guardHook, "op-before-restart")
	if trigger := got["hook-op-before-restart"]; trigger != "" {
		t.Errorf("replayed trigger = %q, want unknown", trigger)
	}
}

// Two sessions defining one agent-profile slot differently: each live operation takes its own session's definition.
func TestHookTriggers_EachSessionNamesItsOwnProfileSlot(t *testing.T) {
	t.Parallel()
	const slot = "kiro_default#hook-1"
	c := newInlineHookTriggers(&fakeHookList{})
	c.changed(projectionOf(t, "s1", listedHook(slot, "PreToolUse")))
	c.changed(projectionOf(t, "s2", listedHook(slot, "Stop")))
	for _, tc := range []struct{ session, want string }{{"s1", "PreToolUse"}, {"s2", "Stop"}} {
		op := fmt.Sprintf("op-%s", tc.session)
		if got, ok := liveTrigger(c, tc.session, slot, op); !ok || got != tc.want {
			t.Errorf("session %s trigger = (%q, %v), want %q", tc.session, got, ok, tc.want)
		}
	}
}

// A new engine generation carries none of the previous one's session projections: its sessions send their own.
func TestHookTriggers_ANewGenerationDropsTheSessionProjections(t *testing.T) {
	t.Parallel()
	const slot = "kiro_default#hook-1"
	c := newInlineHookTriggers(&fakeHookList{})
	c.changed(projectionOf(t, "s1", listedHook(slot, "PreToolUse")))
	c.newGeneration()
	if got, ok := liveTrigger(c, "s1", slot, "op-1"); ok {
		t.Errorf("trigger after a new generation = %q, want a miss", got)
	}
}

// An engine restart starts the next generation with no session projection.
func TestEngineRestart_StartsTheGenerationWithNoSessionProjection(t *testing.T) {
	t.Parallel()
	const slot = "kiro_default#hook-1"
	h, _, _ := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	src := fakeSourceOf(t, h)
	h.hookTriggers.changed(projectionOf(t, "s1", listedHook(slot, "PreToolUse")))
	rec := httptest.NewRecorder()
	h.handleEngineRestart(rec, httptest.NewRequest(http.MethodPost, "/api/engine/restart", nil))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("restart = %d, want 202", rec.Code)
	}
	waitGenerations(t, src, 2)
	waitReady(t, h.engine, 2)
	if got, ok := liveTrigger(h.hookTriggers, "s1", slot, "op-1"); ok {
		t.Errorf("trigger after the restart = %q, want a miss", got)
	}
}
