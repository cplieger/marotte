package agent

// The idle window measures liveness: any live step frame refills it, an open step turn holds it, and it
// fires only on a true stall.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/launchrule"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/workflow"
)

// noRetry is the retry of a stop whose cancel the test answers.
func noRetry(context.Context) error { return nil }

func stagedExpiry(t *testing.T, rs *Runs, id string, launch launchOrigin) time.Time {
	t.Helper()
	rs.grantLease(t.Context(), id, "publish", launch, hostSec())
	rs.armDeadline(t.Context(), id)
	deadline := time.Now().Add(-time.Second)
	if err := rs.leaseStore().SetDeadline(t.Context(), id, deadline); err != nil {
		t.Fatalf("stage an expired deadline: %v", err)
	}
	return deadline
}

// KAS says the run is running, yet no step of it is open and its host lives: that is the stall.
func TestCancelExpired_NoOpenStepTurnIsAStall(t *testing.T) {
	for name, arrange := range map[string]func(t *testing.T, h *Runtime){
		"no step ever opened": func(*testing.T, *Runtime) {},
		"every step closed": func(t *testing.T, h *Runtime) {
			openStep(t, h, "wf_1", []string{"root", "a"}, "step-session-a")
			if _, _, err := h.runs.log.closeNode(t.Context(), "wf_1", workflow.PathKey([]string{"root", "a"}), "completed", "", nil); err != nil {
				t.Fatalf("close the step: %v", err)
			}
		},
		"only a container open": func(t *testing.T, h *Runtime) {
			r := runTree{t: t, h: h, id: "wf_1"}
			r.start("repeat", "loop")
			r.start(stepNodeType, "loop", "iter-0", "a")
			r.complete("loop", "iter-0", "a")
		},
	} {
		t.Run(name, func(t *testing.T) {
			logs := captureLogs(t)
			const id = "wf_1"
			h, br := stepFixture(t, id)
			br.callResults[methodKiroWorkflowInspect] = inspectReply(t, id, marotte.RunStatusRunning, "")
			arrange(t, h)
			deadline := stagedExpiry(t, h.runs, id, manualLaunch())

			h.runs.cancelExpired(id, deadline)

			if got := h.runs.endReason(id); got != runEndStalled {
				t.Errorf("endReason = %q, want %q", got, runEndStalled)
			}
			if !slices.Contains(br.callLog(), methodKiroWorkflowCancel) {
				t.Errorf("no cancel went out for the stalled run: %v", br.callLog())
			}
			if out := logs.String(); !strings.Contains(out, logMsgRunStalled) {
				t.Errorf("the stall was not logged as one: %s", out)
			}
		})
	}
}

// An unreadable run keeps the stall verdict: the bound is never lifted by a failed read.
func TestCancelExpired_AnUnreadableRunWithNoOpenStepIsAStall(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	const id = "wf_1"
	br.callResults = map[string]json.RawMessage{methodKiroWorkflowCancel: json.RawMessage(`{}`)}
	br.callErrs = map[string]error{methodKiroWorkflowInspect: errors.New("engine unavailable")}
	h.insertBridgeNow(marotte.RunHostChatID(id), testBridge(br, bridgeReady))
	deadline := stagedExpiry(t, h.runs, id, manualLaunch())

	h.runs.cancelExpired(id, deadline)

	if got := h.runs.endReason(id); got != runEndStalled {
		t.Errorf("endReason = %q, want %q", got, runEndStalled)
	}
	if !slices.Contains(br.callLog(), methodKiroWorkflowCancel) {
		t.Errorf("no cancel went out for the stalled run: %v", br.callLog())
	}
}

// A manual run's next slot outranks an open step.
func TestCancelExpired_ASlotOutranksAnOpenStep(t *testing.T) {
	t.Parallel()
	const id = "wf_1"
	h, br := stepFixture(t, id)
	openStep(t, h, id, []string{"root", "a"}, "step-session-a")
	deadline := stagedExpiry(t, h.runs, id, scheduledLaunch(launchrule.Row{ID: "sched-1"}, time.Now().Add(-2*time.Second)))

	h.runs.cancelExpired(id, deadline)

	if got := h.runs.endReason(id); got != runEndOverran {
		t.Errorf("endReason = %q, want %q: the slot outranks an open step", got, runEndOverran)
	}
	if !slices.Contains(br.callLog(), methodKiroWorkflowCancel) {
		t.Errorf("no cancel went out at the slot: %v", br.callLog())
	}
}

// A permission ask arrives as its own request, so it reports progress through its own door, by session id.
func TestRequestPermission_AStepsAskRefillsTheWindow(t *testing.T) {
	t.Parallel()
	const (
		chatID  = marotte.ChatID("chat-step")
		stepSID = "step-session-1"
		id      = "wf_1"
	)
	h, _, _ := newTestHub()
	defer shutdownHub(t, h)
	registerParentSession(t, h, chatID, "parent-A")
	h.translator.RecordStepSession(stepSID, id, "build", id+"/build")
	leased(t, h.runs, id)
	h.runs.armDeadline(t.Context(), id)
	if err := h.runs.leaseStore().SetDeadline(t.Context(), id, time.Now().Add(time.Minute)); err != nil {
		t.Fatalf("stage a near-expiry deadline: %v", err)
	}

	reqID := int64(7)
	params := mustJSON(t, map[string]any{
		"sessionId": stepSID,
		"toolCall":  map[string]any{"toolCallId": "tc-1", "title": "Run tests", "kind": "execute"},
		"options":   []map[string]any{{"optionId": "allow", "kind": "allow_once"}},
	})
	h.askHandlers[marotte.MethodRequestPermission](t.Context(), chatID, h.originOf(chatID), &marotte.RPCResponse{
		ID: &reqID, Method: marotte.MethodRequestPermission, Params: params,
	})

	l, _ := h.runs.lease(id)
	if budget := time.Until(l.Deadline); budget < runIdleWindow-time.Second {
		t.Errorf("a step's permission ask left %v of budget, want a full idle window %v",
			budget.Round(time.Second), runIdleWindow)
	}
}

// A step's ask names its run through its requester, so it refills the run's window with the step registry cold
// (no node_start seen, as after a restart).
func TestAskReportsStepProgress_ColdRegistryRefreshesTheRequestersRun(t *testing.T) {
	const (
		chatID  = marotte.ChatID("c1")
		stepSID = "step-session-1"
		id      = "wf_1"
	)
	h, _, _ := newTestHub()
	defer shutdownHub(t, h)
	registerParentSession(t, h, chatID, "parent-A")
	leased(t, h.runs, id)
	h.runs.armDeadline(t.Context(), id)
	if err := h.runs.leaseStore().SetDeadline(t.Context(), id, time.Now().Add(time.Minute)); err != nil {
		t.Fatalf("stage a near-expiry deadline: %v", err)
	}

	reqID := int64(7)
	params := mustJSON(t, map[string]any{
		"sessionId": stepSID,
		"toolCall":  map[string]any{"toolCallId": "tc-1", "title": "Run tests", "kind": "execute"},
		"options":   []map[string]any{{"optionId": "allow", "kind": "allow_once"}},
		"_meta": map[string]any{"kiro": map[string]any{
			"askId": "pr-1", "askKind": "tool_call_approval",
			"requester": map[string]any{
				"sessionId": stepSID,
				"workflow":  map[string]any{"workflowId": id, "nodeId": "build", "nodePath": []string{"build"}},
			},
		}},
	})
	h.askHandlers[marotte.MethodRequestPermission](t.Context(), chatID, h.originOf(chatID), &marotte.RPCResponse{
		ID: &reqID, Method: marotte.MethodRequestPermission, Params: params,
	})

	l, _ := h.runs.lease(id)
	if budget := time.Until(l.Deadline); budget < runIdleWindow-time.Second {
		t.Errorf("a step's permission ask left %v of budget, want a full idle window %v",
			budget.Round(time.Second), runIdleWindow)
	}
}

// TestHandleSessionUpdate_AStepsThinkingChunkRefillsTheWindow pins the report at the frame's door: a
// step that only reasons is not a stall.
func TestHandleSessionUpdate_AStepsThinkingChunkRefillsTheWindow(t *testing.T) {
	t.Parallel()
	const (
		chatID  = marotte.ChatID("chat-step")
		stepSID = "step-session-1"
		id      = "wf_1"
	)
	h, _, _ := newTestHub()
	defer shutdownHub(t, h)
	registerParentSession(t, h, chatID, "parent-A")
	h.translator.RecordStepSession(stepSID, id, "build", id+"/build")
	leased(t, h.runs, id)
	h.runs.armDeadline(t.Context(), id)
	if err := h.runs.leaseStore().SetDeadline(t.Context(), id, time.Now().Add(time.Minute)); err != nil {
		t.Fatalf("stage a near-expiry deadline: %v", err)
	}

	update := mustJSON(t, map[string]any{
		"sessionUpdate": string(marotte.ACPUpdateThoughtChunk),
		"content":       map[string]any{"type": "text", "text": "weighing the options"},
	})
	params := mustJSON(t, map[string]any{"sessionId": stepSID, "update": update})
	h.handleSessionUpdate(t.Context(), chatID, &marotte.RPCResponse{Params: params})

	l, _ := h.runs.lease(id)
	if budget := time.Until(l.Deadline); budget < runIdleWindow-time.Second {
		t.Errorf("a step's thinking chunk left %v of budget, want a full idle window %v",
			budget.Round(time.Second), runIdleWindow)
	}
}

// A replayed frame is stored history, not progress.
func TestHandleSessionUpdate_AReplayedStepFrameIsNotProgress(t *testing.T) {
	t.Parallel()
	const (
		chatID  = marotte.ChatID("chat-step")
		stepSID = "step-session-1"
		id      = "wf_1"
	)
	h, _, _ := newTestHub()
	defer shutdownHub(t, h)
	registerParentSession(t, h, chatID, "parent-A")
	h.translator.RecordStepSession(stepSID, id, "build", id+"/build")
	leased(t, h.runs, id)
	h.runs.armDeadline(t.Context(), id)
	staged := time.Now().Add(time.Minute)
	if err := h.runs.leaseStore().SetDeadline(t.Context(), id, staged); err != nil {
		t.Fatalf("stage a near-expiry deadline: %v", err)
	}

	update := mustJSON(t, map[string]any{
		"sessionUpdate": string(marotte.ACPUpdateThoughtChunk),
		"content":       map[string]any{"type": "text", "text": "weighing the options"},
		"_meta":         map[string]any{"kiro": map[string]any{"replay": true}},
	})
	params := mustJSON(t, map[string]any{"sessionId": stepSID, "update": update})
	h.handleSessionUpdate(t.Context(), chatID, &marotte.RPCResponse{Params: params})

	l, _ := h.runs.lease(id)
	if !l.Deadline.Equal(staged) {
		t.Errorf("a replayed frame moved the deadline to %v from %v", l.Deadline, staged)
	}
}

// TestFinishTermination_TellsTheLaunchingChatWhy pins that KAS's cancel carries no reason, so the bound leaves an agent-origin note.
func TestFinishTermination_TellsTheLaunchingChatWhy(t *testing.T) {
	t.Parallel()
	h, cs, br := newTestHub()
	defer shutdownHub(t, h)
	const (
		id     = "wf_1"
		chatID = marotte.ChatID("c1")
	)
	if _, err := cs.Mutate(t.Context(), chatID, func(c *marotte.Chat, _ bool) bool {
		c.Name = "A"
		return true
	}); err != nil {
		t.Fatalf("seed the chat: %v", err)
	}
	br.callResults = map[string]json.RawMessage{methodKiroWorkflowCancel: json.RawMessage(`{}`)}
	host := testBridge(br, bridgeReady)
	h.insertBridgeNow(chatID, host)
	h.runs.grantLease(t.Context(), id, "nightly", launchOrigin{origin: runlease.OriginAgent, chatID: string(chatID)}, hostSec())
	before := time.Now().UnixMilli()

	if err := h.runs.finishTermination(t.Context(), id, runEndStalled, runStop{}, noRetry); err != nil {
		t.Fatalf("finishTermination: %v", err)
	}

	entries, err := cs.All(t.Context(), chatID)
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	i := slices.IndexFunc(entries, func(e marotte.Entry) bool { return e.Kind == marotte.EntryKindSteer })
	if i < 0 {
		t.Fatalf("no steer entry reached the launching chat; entries: %+v", entries)
	}
	var steer marotte.EntrySteer
	if err := json.Unmarshal(entries[i].Payload, &steer); err != nil {
		t.Fatalf("decode the steer: %v", err)
	}
	if want := runEndNoteID(id, int64(steer.ProducedTs)); entries[i].ID != want {
		t.Errorf("note id = %q, want %q (the stop's own instant, so a retried run's second stop is a second note)", entries[i].ID, want)
	}
	if steer.Origin != marotte.SteerOriginAgent || steer.State != marotte.SteerStateRead {
		t.Errorf("note origin/state = %q/%q, want agent/read", steer.Origin, steer.State)
	}
	if !strings.Contains(steer.Text, "nightly") || !strings.Contains(steer.Text, "no activity and no live shell for 15 minutes") {
		t.Errorf("note text = %q, want the recipe and the stall reason in minutes", steer.Text)
	}
	if steer.OriginRun != id || int64(steer.ProducedTs) < before {
		t.Errorf("note provenance = run %q at %d, want run %q at or after %d", steer.OriginRun, steer.ProducedTs, id, before)
	}
}

// KAS can answer the cancel after the run's terminal frame, whose forgetBounds has already released the
// lease; the note still reaches the launching chat.
func TestFinishTermination_NotesTheStopWhenTheTerminalFrameWinsTheRace(t *testing.T) {
	t.Parallel()
	h, cs, br := newTestHub()
	defer shutdownHub(t, h)
	const (
		id     = "wf_1"
		chatID = marotte.ChatID("c1")
	)
	if _, err := cs.Mutate(t.Context(), chatID, func(c *marotte.Chat, _ bool) bool {
		c.Name = "A"
		return true
	}); err != nil {
		t.Fatalf("seed the chat: %v", err)
	}
	br.onCall = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		if method != methodKiroWorkflowCancel {
			return nil, nil, false
		}
		h.runs.forgetBounds(t.Context(), id)
		return json.RawMessage(`{}`), nil, true
	}
	host := testBridge(br, bridgeReady)
	h.insertBridgeNow(chatID, host)
	h.runs.grantLease(t.Context(), id, "nightly", launchOrigin{origin: runlease.OriginAgent, chatID: string(chatID)}, hostSec())

	if err := h.runs.finishTermination(t.Context(), id, runEndStalled, runStop{}, noRetry); err != nil {
		t.Fatalf("finishTermination: %v", err)
	}

	entries, err := cs.All(t.Context(), chatID)
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	if !slices.ContainsFunc(entries, func(e marotte.Entry) bool {
		return e.Kind == marotte.EntryKindSteer && strings.HasPrefix(e.ID, "notify-"+id+":stopped:")
	}) {
		t.Errorf("no stop note reached the launching chat once the terminal frame released the lease first; entries: %+v", entries)
	}
}

// A parentless run has no chat to tell; its row carries the reason.
func TestFinishTermination_AParentlessRunLeavesNoNote(t *testing.T) {
	t.Parallel()
	h, cs, br := newTestHub()
	defer shutdownHub(t, h)
	const id = "wf_1"
	br.callResults = map[string]json.RawMessage{methodKiroWorkflowCancel: json.RawMessage(`{}`)}
	host := testBridge(br, bridgeReady)
	h.insertBridgeNow(marotte.RunHostChatID(id), host)
	leased(t, h.runs, id)

	if err := h.runs.finishTermination(t.Context(), id, runEndStalled, runStop{}, noRetry); err != nil {
		t.Fatalf("finishTermination: %v", err)
	}
	if got := h.runs.endReason(id); got != runEndStalled {
		t.Errorf("endReason = %q, want %q", got, runEndStalled)
	}
	if chats, err := cs.List(t.Context()); err != nil || len(chats) != 0 {
		t.Errorf("a parentless run's note created a chat: %+v (err %v)", chats, err)
	}
}
