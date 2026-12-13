package agent

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
)

// pausedBotHub is chainHub with c1 a paused Bot.
func pausedBotHub(t *testing.T) (*Runtime, *testChatStore, *fakeBridge) {
	t.Helper()
	h, cs, br := chainHub(t)
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Bot = &marotte.Bot{Goal: "keep the docs tidy", Paused: true, PauseHold: &marotte.BotPauseHold{}}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	h.coord.HoldInjected("c1", true)
	return h, cs, br
}

func pauseHoldOf(t *testing.T, cs *testChatStore) marotte.BotPauseHold {
	t.Helper()
	c, ok, err := cs.Lookup(t.Context(), "c1")
	if err != nil || !ok || c.Bot == nil || c.Bot.PauseHold == nil {
		t.Fatalf("c1's record = %v %v %v, want a paused Bot with a pause hold", c, ok, err)
	}
	return *c.Bot.PauseHold
}

func wantPausedStop(t *testing.T, h *Runtime, cs *testChatStore, br *fakeBridge) {
	t.Helper()
	waitFor(t, func() bool { return len(br.notified(marotte.MethodCancel)) == 1 })
	waitFor(t, func() bool { return pauseHoldOf(t, cs).CarryOn != "" })
	endWake(t, h, "cancelled")
	if c := lastClose(t, cs); c.Outcome != marotte.TurnOutcomeInterrupted || c.FailureReason != pausedStopReason {
		t.Errorf("close = %s %q, want interrupted %q", c.Outcome, c.FailureReason, pausedStopReason)
	}
}

func TestPausedBot_AWakeTurnIsStoppedAsItOpens(t *testing.T) {
	t.Parallel()
	h, cs, br := pausedBotHub(t)
	wakeAfterRun(t, h, 1)
	wantPausedStop(t, h, cs, br)
}

// kiro-cli's own turn with no wake held, as another chat's message opens, is stopped the same way.
func TestPausedBot_AWireTurnWithNoWakeIsStoppedAsItOpens(t *testing.T) {
	t.Parallel()
	h, cs, br := pausedBotHub(t)
	h.translateACPEvent("c1", h.originOf("c1"), newTurnStartMsg())
	waitFor(t, func() bool { return h.turnLive("c1") })
	wantPausedStop(t, h, cs, br)
}

func TestPausedBot_TheUsersOwnMessageRuns(t *testing.T) {
	t.Parallel()
	h, cs, br := pausedBotHub(t)
	id, _ := h.stagePromptTurn(t, "c1")
	h.translateACPEvent("c1", h.originOf("c1"), newPromptTurnStartMsg(id))
	closeDepthTurn(t, h, id)
	if got := br.notified(marotte.MethodCancel); len(got) != 0 {
		t.Errorf("the user's turn was cancelled: %v", got)
	}
	if c := lastClose(t, cs); c.Outcome == marotte.TurnOutcomeInterrupted || c.FailureReason != "" {
		t.Errorf("the user's turn closed %s %q, want an ordinary end", c.Outcome, c.FailureReason)
	}
}

// kiro-cli's continuation of the user's own prompt, opened before that prompt's session/prompt answered, runs.
func TestPausedBot_ContinuationOfTheUsersMessageRuns(t *testing.T) {
	t.Parallel()
	h, cs, br := pausedBotHub(t)
	id, _ := h.stagePromptTurn(t, "c1")
	h.translateACPEvent("c1", h.originOf("c1"), newPromptTurnStartMsg(id))
	closeDepthTurn(t, h, id)
	h.translateACPEvent("c1", h.originOf("c1"), newTurnStartMsg())
	waitFor(t, func() bool { return h.turnLive("c1") })
	lc, _ := h.coord.turns.lookup("c1")
	lc.mu.Lock()
	stop := lc.own.openStop
	lc.mu.Unlock()
	if stop != "" {
		t.Errorf("the continuation was stopped at open: %q", stop)
	}
	endWake(t, h, "end_turn")
	if got := br.notified(marotte.MethodCancel); len(got) != 0 {
		t.Errorf("the continuation was cancelled: %v", got)
	}
	if pauseHoldOf(t, cs).CarryOn != "" {
		t.Error("pause_hold.carry_on is set, so Resume would send a carry-on nobody needs")
	}
}

// A notify message to a paused Bot is placed and stored held, outlives the chat's life, and opens its turn only once
// the Bot resumes.
func TestPausedBot_ANotifyMessageIsHeldAcrossANewLifeAndGoesOnResume(t *testing.T) {
	t.Parallel()
	h, cs, br := pausedBotHub(t)
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		b := *c.Bot
		b.StartedAt = 1
		c.Bot = &b
		return true
	}); err != nil {
		t.Fatal(err)
	}
	const text = "1 new; run grelot inbox"
	r, err := h.dispatcher.Notify(t.Context(), "c1", text, &marotte.Caller{Label: "grelot"}, command.NotifyOptions{})
	if err != nil || r.MessageID == "" {
		t.Fatalf("Notify = %+v %v, want it placed", r, err)
	}
	wantStoredHeld := func(when string) {
		t.Helper()
		c, _, err := cs.Lookup(t.Context(), "c1")
		if err != nil || len(c.Run) != 1 || c.Run[0].State != marotte.RunHeld || !c.Run[0].BotHeld {
			t.Fatalf("%s: stored run list = %+v %v, want the message held for the Bot", when, c.Run, err)
		}
	}
	wantStoredHeld("placed")
	if h.turnLive("c1") || len(br.paramsFor(marotte.MethodPrompt)) != 0 {
		t.Fatal("the held message opened a turn")
	}
	h.coord.turns.forget("c1")
	wantStoredHeld("the life ended")
	if _, err := h.coord.turns.lifecycleAt(t.Context(), "c1", h.coord.LifeStamp()); err != nil {
		t.Fatalf("a new life: %v", err)
	}
	if v := h.coord.RunView(t.Context(), "c1"); len(v.Entries) != 1 || !v.Entries[0].BotHeld {
		t.Fatalf("the new life's list = %+v, want the message held", v.Entries)
	}
	h.coord.HoldInjected("c1", false)
	waitForCall(t, br, marotte.MethodPrompt)
	if got, _ := json.Marshal(br.paramsFor(marotte.MethodPrompt)); !strings.Contains(string(got), text) {
		t.Errorf("the released message's prompt = %s, want %q sent", got, text)
	}
}

func TestRuns_HoldRunSkipsARunWaitingOnSomeone(t *testing.T) {
	t.Parallel()
	t.Run("published asks", func(t *testing.T) {
		h, br := pausedRunOnChat(t)
		c := h.runs.cellFor(gateRunID)
		c.mu.Lock()
		h.runs.publishLocked(t.Context(), c, []marotte.RunAsk{{
			AskID: "a1", NodeID: "ask", NodePath: []string{gateRunID, "ask"}, StepSessionID: "sess_step",
			Text: "which branch?", TextSource: marotte.RunAskTextAsked,
		}}, true)
		c.mu.Unlock()
		held, err := h.runs.HoldRun(t.Context(), gateRunID)
		if held || err != nil {
			t.Errorf("HoldRun = %v %v, want false and nil", held, err)
		}
		if got := br.paramsFor(methodKiroWorkflowPause); got != nil {
			t.Errorf("a pause was sent: %v", got)
		}
	})
	t.Run("paused on a step's question", func(t *testing.T) {
		h, br := pausedRunOnChat(t)
		br.setCallResult(methodKiroWorkflowInspect, askPausedInspect(t, "Step requested user input via send_message."))
		if held, err := h.runs.HoldRun(t.Context(), gateRunID); held || err != nil {
			t.Errorf("HoldRun = %v %v, want false and nil", held, err)
		}
	})
	t.Run("running", func(t *testing.T) {
		h, br := pausedRunOnChat(t)
		br.setCallResult(methodKiroWorkflowPause, json.RawMessage(`{"paused":true}`))
		br.setCallResult(methodKiroWorkflowInspect, inspectReply(t, gateRunID, marotte.RunStatusRunning, ""))
		if held, err := h.runs.HoldRun(t.Context(), gateRunID); !held || err != nil {
			t.Errorf("HoldRun = %v %v, want true and nil", held, err)
		}
	})
}

func TestRuns_ResumeHeldRunLeavesWhatIsNotPersonPaused(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		set     func(t *testing.T, br *fakeBridge)
		name    string
		wantErr bool
	}{
		{name: "already running", set: inspectAs(func(t *testing.T) json.RawMessage {
			return inspectReply(t, gateRunID, marotte.RunStatusRunning, "")
		})},
		{name: "gone", set: func(_ *testing.T, br *fakeBridge) {
			br.setCallRPCErr(methodKiroWorkflowInspect, workflowNotFoundErr())
		}},
		{name: "unreadable", wantErr: true, set: func(_ *testing.T, br *fakeBridge) {
			br.setCallRPCErr(methodKiroWorkflowInspect, &marotte.RPCError{Code: -32603, Message: "Internal error"})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, br := pausedRunOnChat(t)
			tc.set(t, br)
			resumed, err := h.runs.ResumeHeldRun(t.Context(), gateRunID)
			if resumed || (err != nil) != tc.wantErr {
				t.Errorf("ResumeHeldRun = %v %v, want false and error %v", resumed, err, tc.wantErr)
			}
		})
	}
}

// A run the Bot's pause paused and the person then resumed on its tab is theirs again: it leaves pause_hold.runs, so
// Resume Bot does not resume it after the person pauses it once more.
func TestRuns_APersonsResumeTakesTheRunOffTheBotsPause(t *testing.T) {
	t.Parallel()
	h, _ := pausedRunOnChat(t)
	cs := h.coord.chatStore
	if _, err := cs.Mutate(t.Context(), parkChat, func(c *marotte.Chat, _ bool) bool {
		c.Bot = &marotte.Bot{
			Goal: "keep the docs tidy", StartedAt: 1, Paused: true,
			PauseHold: &marotte.BotPauseHold{CarryOn: "m-carry", Runs: []string{"wf_other", gateRunID}},
		}
		return true
	}); err != nil {
		t.Fatal(err)
	}

	if err := h.runs.resume(t.Context(), gateRunID, callerPage); err != nil {
		t.Fatalf("the person's resume = %v, want it to land", err)
	}

	c, _, err := cs.Lookup(t.Context(), parkChat)
	if err != nil || c.Bot == nil || c.Bot.PauseHold == nil {
		t.Fatalf("the Bot's record = %+v %v, want its pause hold kept", c, err)
	}
	if h := c.Bot.PauseHold; h.CarryOn != "m-carry" || !slices.Equal(h.Runs, []string{"wf_other"}) {
		t.Errorf("pause_hold = %+v, want the stopped turn and wf_other only", h)
	}
}
