package agent

import (
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/ruleengine"
)

const wantChainStop = "Stopped: 3 automatic turns in a row led here, so marotte did not wake this Bot. Send a message to carry on."

// chainHub is depthHub with the chat store and the bridge in reach.
func chainHub(t *testing.T) (*Runtime, *testChatStore, *fakeBridge) {
	t.Helper()
	h, cs, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	seedChat(t, cs, "c1")
	h.insertBridgeNow("c1", testBridge(br, bridgeReady))
	h.SetRuleEngine(ruleengine.New(&ruleengine.Deps{WakeHold: wakeHoldBound}))
	return h, cs, br
}

// wakeAfterRun ends a run launched from a rule's turn at depth and opens the wake turn KAS starts for it.
func wakeAfterRun(t *testing.T, h *Runtime, depth int) {
	t.Helper()
	closeDepthTurn(t, h, openRuleTurn(t, h, depth))
	startDepthRun(t, h, "wf_chain")
	endRunAndWake(t, h, "wf_chain")
}

// endWake ends c1's open turn on the wire with stop and waits for its close.
func endWake(t *testing.T, h *Runtime, stop string) {
	t.Helper()
	h.translateACPEvent("c1", h.originOf("c1"), newTurnEndMsg(stop))
	waitFor(t, func() bool { return !h.turnLive("c1") })
}

func lastClose(t *testing.T, cs *testChatStore) marotte.EntryTurnClose {
	t.Helper()
	closes := closesOf(t, logOf(t, cs, "c1"))
	if len(closes) == 0 {
		t.Fatal("no turn closed")
	}
	return closes[len(closes)-1]
}

// A run launched at depth 3 would wake the Bot into a fourth automatic turn: its wake is cancelled at open, and the
// turn's card says why.
func TestWakeChain_AWakePastTheCapIsStoppedAtOpen(t *testing.T) {
	t.Parallel()
	h, cs, br := chainHub(t)
	wakeAfterRun(t, h, 3)
	waitFor(t, func() bool { return len(br.notified(marotte.MethodCancel)) == 1 })
	endWake(t, h, "cancelled")
	c := lastClose(t, cs)
	if c.Outcome != marotte.TurnOutcomeInterrupted || c.FailureReason != wantChainStop {
		t.Errorf("close = %s %q, want interrupted %q", c.Outcome, c.FailureReason, wantChainStop)
	}
}

// The chain stop is the stopped turn's own: the queued rows behind it are not paused, so a person's next message runs.
func TestWakeChain_APersonsMessageAfterTheStopRuns(t *testing.T) {
	t.Parallel()
	h, cs, br := chainHub(t)
	wakeAfterRun(t, h, 3)
	waitFor(t, func() bool { return len(br.notified(marotte.MethodCancel)) == 1 })
	endWake(t, h, "cancelled")
	id, _ := h.stagePromptTurn(t, "c1")
	h.translateACPEvent("c1", h.originOf("c1"), newPromptTurnStartMsg(id))
	closeDepthTurn(t, h, id)
	if got := len(br.notified(marotte.MethodCancel)); got != 1 {
		t.Errorf("session/cancel sent %d times, want only the chain stop's", got)
	}
	if c := lastClose(t, cs); c.Outcome == marotte.TurnOutcomeInterrupted || c.FailureReason != "" {
		t.Errorf("the person's turn closed %s %q, want an ordinary end", c.Outcome, c.FailureReason)
	}
}

func TestWakeChain_AWakeWithinTheCapRuns(t *testing.T) {
	t.Parallel()
	h, cs, br := chainHub(t)
	wakeAfterRun(t, h, 2)
	endWake(t, h, "end_turn")
	if got := br.notified(marotte.MethodCancel); len(got) != 0 {
		t.Errorf("a wake into the third automatic turn was cancelled: %v", got)
	}
	if c := lastClose(t, cs); c.Outcome == marotte.TurnOutcomeInterrupted || c.FailureReason != "" {
		t.Errorf("wake turn closed %s %q, want an ordinary end", c.Outcome, c.FailureReason)
	}
}

// A rule's prompt at the cap opens its turn: the cap stops only the wake past it.
func TestWakeChain_ARulesPromptAtTheCapRuns(t *testing.T) {
	t.Parallel()
	h, _, br := chainHub(t)
	closeDepthTurn(t, h, openRuleTurn(t, h, 3))
	if got := br.notified(marotte.MethodCancel); len(got) != 0 {
		t.Errorf("a rule's prompt at depth 3 was cancelled: %v", got)
	}
}

// A run a person launched starts no chain, so its wake runs however deep the chat's last rule prompt was.
func TestWakeChain_TheWakeAfterAPersonsRunRuns(t *testing.T) {
	t.Parallel()
	h, cs, br := chainHub(t)
	closeDepthTurn(t, h, openRuleTurn(t, h, 3))
	id, _ := h.stagePromptTurn(t, "c1")
	h.translateACPEvent("c1", h.originOf("c1"), newPromptTurnStartMsg(id))
	startDepthRun(t, h, "wf_user")
	closeDepthTurn(t, h, id)
	endRunAndWake(t, h, "wf_user")
	endWake(t, h, "end_turn")
	if got := br.notified(marotte.MethodCancel); len(got) != 0 {
		t.Errorf("the wake after a person's run was cancelled: %v", got)
	}
	if c := lastClose(t, cs); c.Outcome == marotte.TurnOutcomeInterrupted || c.FailureReason != "" {
		t.Errorf("wake turn closed %s %q, want an ordinary end", c.Outcome, c.FailureReason)
	}
}

// KAS never answering the chain stop's cancel: the grace closes the turn with the same account.
func TestWakeChain_TheCancelGraceClosesTheStoppedWakeWithItsReason(t *testing.T) {
	t.Parallel()
	h, cs, br := chainHub(t)
	wakeAfterRun(t, h, 3)
	waitFor(t, func() bool { return len(br.notified(marotte.MethodCancel)) == 1 })
	open := h.coord.turns.openTurnIDs("c1")
	if len(open) != 1 {
		t.Fatalf("open turns = %d, want the wake", len(open))
	}
	if !h.coord.finalizeTurn(t.Context(), "c1", &turnClose{Closer: closerCancelGrace, Stop: marotte.StopReasonCancelled, Turn: open[0].ID}) {
		t.Fatal("the grace closed nothing")
	}
	c := lastClose(t, cs)
	if c.Outcome != marotte.TurnOutcomeInterrupted || c.FailureReason != wantChainStop {
		t.Errorf("close = %s %q, want interrupted %q", c.Outcome, c.FailureReason, wantChainStop)
	}
}

// The chain stop's close is no broken end: a row queued behind the stopped wake opens on its own.
func TestWakeChain_ARowQueuedBehindTheStopRuns(t *testing.T) {
	t.Parallel()
	h, cs, br := chainHub(t)
	wakeAfterRun(t, h, 3)
	waitFor(t, func() bool { return len(br.notified(marotte.MethodCancel)) == 1 })
	queueTextDuring(t, h, "m-q1", "carry on")
	endWake(t, h, "cancelled")
	waitFor(t, func() bool { return slices.Contains(promptIDs(t, cs, "c1"), "m-q1") })
}
