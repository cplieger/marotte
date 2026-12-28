package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
)

// throttleCode is the pauseDetail.code KAS stamps on a per-user rate-limit throttle (ClientThrottleError).
const throttleCode = "ClientThrottleError"

// throttleRig is an agent-launched run KAS keeps pausing on a throttle, with the pause and resume verbs
// marotte writes of it recorded.
type throttleRig struct {
	h      *Runtime
	br     *fakeBridge
	pauses []map[string]any
	// steers are the `_session/steer` calls marotte wrote, on any session.
	steers []map[string]any
	// resumes counts a resume once the run reads running again, so a later throttle cannot be overwritten by it.
	resumes atomic.Int32
	// answers counts, as resumes does, the prompts marotte wrote to the review step's session.
	answers atomic.Int32
	// inspects counts the run reads marotte made.
	inspects atomic.Int32
	mu       sync.Mutex
}

func newThrottleRig(t *testing.T, leases *runlease.Store, opts ...Option) *throttleRig {
	t.Helper()
	h, br := agentRunOnChat(t, gateRunID, append([]Option{withHealBaseDelay(time.Millisecond)}, opts...)...)
	t.Cleanup(func() { shutdownHub(t, h) })
	if leases != nil {
		h.runs.leases = leases
	}
	if _, held := h.runs.lease(gateRunID); !held {
		h.runs.grantLease(t.Context(), gateRunID, "publish", agentLaunch(), hostSec())
		h.runs.recordParentSession(t.Context(), gateRunID, parkSession)
	}
	g := &throttleRig{h: h, br: br}
	running := inspectReply(t, gateRunID, marotte.RunStatusRunning, "")
	br.mu.Lock()
	defer br.mu.Unlock()
	br.onCall = func(method string, params map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		switch method {
		case methodKiroWorkflowInspect:
			g.inspects.Add(1)
		case methodKiroWorkflowPause:
			g.mu.Lock()
			g.pauses = append(g.pauses, params)
			g.mu.Unlock()
			return json.RawMessage(`{"paused":true}`), nil, true
		case methodKiroWorkflowResume:
			br.setCallResult(methodKiroWorkflowInspect, running)
			g.resumes.Add(1)
			return json.RawMessage(`{}`), nil, true
		case marotte.MethodSessionSteer:
			g.mu.Lock()
			g.steers = append(g.steers, params)
			g.mu.Unlock()
			return json.RawMessage(`{"queued":true}`), nil, true
		case marotte.MethodPrompt:
			if params[marotte.KeySessionID] == "step-session-a" {
				br.setCallResult(methodKiroWorkflowInspect, running)
				g.answers.Add(1)
			}
		}
		return nil, nil, false
	}
	return g
}

// throttled is KAS pausing the run on a throttle: the run reads paused and the paused frame reaches the heal.
func (g *throttleRig) throttled(t *testing.T) {
	t.Helper()
	g.br.setCallResult(methodKiroWorkflowInspect, inspectPausedWithDetail(t, gateRunID, modelServiceReason,
		pauseDetail{Class: transientErrorClass, Code: throttleCode}))
	heal := g.h.runs.healPaused(func(context.Context, marotte.ChatID, *marotte.RPCResponse) {})
	heal(t.Context(), parkChat, runNotif(methodWFPaused, map[string]any{
		"workflowId": gateRunID, "pauseReason": modelServiceReason,
		"pauseDetail": map[string]any{"class": transientErrorClass, "code": throttleCode},
	}))
}

// throttledAsk is KAS pausing the run on the review step's stale question after a throttle failed the step's new
// turn (when failed), else after the turn ended end_turn, and the question's paused frame, with no pauseDetail,
// reaching the heal.
func (g *throttleRig) throttledAsk(t *testing.T, a askTurn) {
	t.Helper()
	// A step's next turn starts only after an earlier answer landed, which settles that answer's delivery.
	waitUntil(t, "an earlier answer's delivery settled", func() bool {
		c := g.h.runs.cellFor(gateRunID)
		if c == nil {
			return true
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.pending == nil
	})
	if !g.h.runs.RunTurnStart(gateRunID, gateReviewPath) {
		t.Fatal("Setup: the turn_start found no open turn")
	}
	stop := marotte.StopReasonEndTurn
	if a.failed {
		stop = marotte.StopReasonError
	}
	g.br.setCallResult(methodKiroWorkflowInspect, throttledAskInspect(t))
	reviewAsks(t, g.h, a.answered)
	heal := g.h.runs.healPaused(func(context.Context, marotte.ChatID, *marotte.RPCResponse) {})
	pause := func() {
		heal(t.Context(), parkChat, runNotif(methodWFPaused, map[string]any{
			"workflowId": gateRunID, "pauseReason": stepQuestionReason,
		}))
	}
	if a.pauseFirst {
		before := g.inspects.Load()
		pause()
		// The turn end lands only once a heal that reads the run on the frame alone has read it.
		for deadline := time.Now().Add(pauseFirstWindow); g.inspects.Load() == before && time.Now().Before(deadline); {
			time.Sleep(time.Millisecond)
		}
	}
	reviewTurnEnds(t, g.h, clientThrottle, stop)
	if !a.pauseFirst {
		pause()
	}
}

// pauseFirstWindow is how long throttledAsk holds the step's turn end back after a pause frame that leads it.
const pauseFirstWindow = 100 * time.Millisecond

// askTurn is one turn of the review step that sent a warning: whether the parent answered it while the turn ran,
// whether a throttle then failed the turn, and whether the parent session's pause frame beat the step's turn end.
type askTurn struct {
	answered, failed, pauseFirst bool
}

// throttledAnsweredAsk is the observed turn: an answered warning, then a throttle.
var throttledAnsweredAsk = askTurn{answered: true, failed: true}

// stepFrame is a frame of the run's step session reaching the chat, as KAS streams it.
func (g *throttleRig) stepFrame(t *testing.T, update map[string]any) {
	t.Helper()
	update["_meta"] = map[string]any{"kiro": map[string]any{"workflow": map[string]any{
		"workflowId": gateRunID, "nodeId": "review", "nodePath": []string{gateRunID, "review"},
	}}}
	g.h.handleSessionUpdate(t.Context(), parkChat, stepUpdate(t, "step-session-a", update))
}

// streamed is the step producing model output again after a resume.
func (g *throttleRig) streamed(t *testing.T) {
	t.Helper()
	g.stepFrame(t, map[string]any{
		"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "working"},
	})
}

// toolCalled is the step starting a tool call, model output as a message chunk is.
func (g *throttleRig) toolCalled(t *testing.T) {
	t.Helper()
	g.stepFrame(t, map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "tc-1", "title": "Reading a file", "kind": "read", "status": "pending",
	})
}

// hooked is a hook's run on the step session, a session_info_update that carries no model output.
func (g *throttleRig) hooked(t *testing.T) {
	t.Helper()
	g.h.handleSessionUpdate(t.Context(), parkChat, stepUpdate(t, "step-session-a", map[string]any{
		"sessionUpdate": "session_info_update",
		"_meta": map[string]any{"kiro": map[string]any{
			"kind": "hook_update",
			"hook": map[string]any{"hookId": "h1", "operationId": "op-1", "name": "lint", "status": "completed"},
			"workflow": map[string]any{
				"workflowId": gateRunID, "nodeId": "review", "nodePath": []string{gateRunID, "review"},
			},
		}},
	}))
}

// workedFor is the step streaming from its first output frame until d later, on clock.
func (g *throttleRig) workedFor(t *testing.T, clock *fakeClock, d time.Duration) {
	t.Helper()
	g.streamed(t)
	clock.advance(d)
	g.streamed(t)
}

// resumedAgain throttles the run once more and waits out the resume it is due, the nth.
func (g *throttleRig) resumedAgain(t *testing.T, n int32) {
	t.Helper()
	g.throttled(t)
	waitUntil(t, "the automatic resume", func() bool { return g.resumes.Load() == n })
}

// metered is the step session's usage frame, which carries no model output.
func (g *throttleRig) metered(t *testing.T) {
	t.Helper()
	g.stepFrame(t, map[string]any{"sessionUpdate": "usage_update", "used": 10, "size": 1000})
}

func (g *throttleRig) steerParams() []map[string]any {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]map[string]any(nil), g.steers...)
}

func (g *throttleRig) pauseParams() []map[string]any {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]map[string]any(nil), g.pauses...)
}

// spend throttles the run past its budget with no output between the pauses, waiting out each resume.
func (g *throttleRig) spend(t *testing.T) {
	t.Helper()
	for i := range int32(maxAutoHeals) {
		g.throttled(t)
		waitUntil(t, "the automatic resume", func() bool { return g.resumes.Load() == i+1 })
	}
	g.throttled(t)
	waitUntil(t, "the run's stop recorded", func() bool { return autoResumeStoppedAt(t, g.h) != "" })
}

// stoppedRead is GET /api/runs/{id}'s `auto_resume_stopped_at`, "" when absent, and its offered verbs.
type stoppedRead struct {
	AutoResumeStoppedAt string `json:"auto_resume_stopped_at"`
	Controls            struct {
		Verbs []string `json:"verbs"`
	} `json:"controls"`
}

func readStopped(t *testing.T, h *Runtime) stoppedRead {
	t.Helper()
	rec := httptest.NewRecorder()
	h.runRoutes.handleRun(rec, runReq(gateRunID))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/runs/%s = %d: %s", gateRunID, rec.Code, rec.Body.String())
	}
	var out stoppedRead
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decoding the run reply: %v", err)
	}
	return out
}

func autoResumeStoppedAt(t *testing.T, h *Runtime) string {
	t.Helper()
	return readStopped(t, h).AutoResumeStoppedAt
}

// A long step that keeps making progress between throttles is resumed after every one of them.
func TestHealBudget_ProgressBetweenThrottlesResumesEveryOne(t *testing.T) {
	t.Parallel()
	clock := &fakeClock{t: time.Unix(1_000_000, 0)}
	g := newThrottleRig(t, nil, withHealClock(clock.now))
	for i := range int32(maxAutoHeals + 1) {
		g.throttled(t)
		waitUntil(t, "the automatic resume", func() bool { return g.resumes.Load() >= i+1 })
		g.workedFor(t, clock, healHeadwayWindow)
	}
	awaitResumes(t, &g.resumes, maxAutoHeals+1)
	if p := g.pauseParams(); len(p) != 0 {
		t.Errorf("marotte wrote pauses %v of a run it resumes; KAS records each as the user's", p)
	}
}

// A resume succeeds only once its steps still produce output healHeadwayWindow after their first output frame, with
// no pause between, so a throttle that pauses the run again inside the window spends a heal and keeps the doubling spacing.
func TestHealBudget_AResumeSucceedsOnlyOnOutputLastingTheWindow(t *testing.T) {
	t.Parallel()
	start := time.Unix(1_000_000, 0)
	t.Run("one tool call, then a throttle inside the window, spends a heal", func(t *testing.T) {
		t.Parallel()
		clock := &fakeClock{t: start}
		g := newThrottleRig(t, nil, withHealClock(clock.now))
		g.resumedAgain(t, 1)
		g.toolCalled(t)
		clock.advance(healHeadwayWindow - time.Second)
		g.streamed(t)
		g.resumedAgain(t, 2)
		if n := g.h.runs.healsSpent(gateRunID); n != 2 {
			t.Errorf("heals spent = %d, want 2: a resume that paused again %v after its first output succeeded",
				n, healHeadwayWindow-time.Second)
		}
	})
	t.Run("a sustained throttle with a tool call after each resume stops after the budget", func(t *testing.T) {
		t.Parallel()
		clock := &fakeClock{t: start}
		g := newThrottleRig(t, nil, withHealClock(clock.now))
		for i := range int32(maxAutoHeals) {
			g.resumedAgain(t, i+1)
			g.toolCalled(t)
			clock.advance(time.Second)
			g.streamed(t)
		}
		g.throttled(t)
		waitUntil(t, "the run's stop recorded", func() bool { return autoResumeStoppedAt(t, g.h) != "" })
		awaitResumes(t, &g.resumes, maxAutoHeals)
	})
	t.Run("output for the whole window, then a throttle, refunds the heal", func(t *testing.T) {
		t.Parallel()
		clock := &fakeClock{t: start}
		g := newThrottleRig(t, nil, withHealClock(clock.now))
		g.resumedAgain(t, 1)
		g.workedFor(t, clock, healHeadwayWindow)
		if n := g.h.runs.healsSpent(gateRunID); n != 0 {
			t.Errorf("heals spent after %v of output = %d, want 0", healHeadwayWindow, n)
		}
		g.resumedAgain(t, 2)
		if n := g.h.runs.healsSpent(gateRunID); n != 1 {
			t.Errorf("heals spent = %d, want 1: the resume that worked for %v was not refunded", n, healHeadwayWindow)
		}
	})
	t.Run("a frame trailing a pause inside the window does not refund it", func(t *testing.T) {
		t.Parallel()
		clock := &fakeClock{t: start}
		g := newThrottleRig(t, nil, withHealClock(clock.now))
		g.resumedAgain(t, 1)
		// Holds the next claim back, so the trailing frame lands before it.
		g.h.runs.healBaseDelay = time.Hour
		g.toolCalled(t)
		clock.advance(time.Second)
		g.throttled(t)
		clock.advance(healHeadwayWindow)
		g.streamed(t)
		if n := g.h.runs.healsSpent(gateRunID); n != 1 {
			t.Errorf("heals spent = %d, want 1: a frame after the pause refunded the resume that paused", n)
		}
	})
	t.Run("a resume whose write failed leaves the window shut", func(t *testing.T) {
		t.Parallel()
		clock := &fakeClock{t: start}
		g := newThrottleRig(t, nil, withHealClock(clock.now))
		g.resumedAgain(t, 1)
		g.h.runs.healBaseDelay = time.Hour
		g.throttled(t)
		if _, ok := g.h.runs.claimHeal(gateRunID); !ok {
			t.Fatal("Setup: the second heal was not claimed")
		}
		g.h.runs.refundHeal(gateRunID)
		g.toolCalled(t)
		clock.advance(healHeadwayWindow)
		g.streamed(t)
		if n := g.h.runs.healsSpent(gateRunID); n != 1 {
			t.Errorf("heals spent = %d, want 1: a frame after a failed resume write refunded the resume that paused", n)
		}
	})
	t.Run("a node completing refunds at once", func(t *testing.T) {
		t.Parallel()
		clock := &fakeClock{t: start}
		g := newThrottleRig(t, nil, withHealClock(clock.now))
		g.resumedAgain(t, 1)
		g.toolCalled(t)
		progress := g.h.runs.healProgress(func(context.Context, marotte.ChatID, *marotte.RPCResponse) {})
		progress(t.Context(), parkChat, pausedFrame(t, gateRunID, ""))
		if n := g.h.runs.healsSpent(gateRunID); n != 0 {
			t.Errorf("heals spent after a node completed = %d, want 0", n)
		}
	})
	t.Run("a hook frame neither starts the window", func(t *testing.T) {
		t.Parallel()
		clock := &fakeClock{t: start}
		g := newThrottleRig(t, nil, withHealClock(clock.now))
		g.resumedAgain(t, 1)
		g.hooked(t)
		clock.advance(healHeadwayWindow)
		g.streamed(t)
		g.resumedAgain(t, 2)
		if n := g.h.runs.healsSpent(gateRunID); n != 2 {
			t.Errorf("heals spent = %d, want 2: a hook frame opened the resume's window", n)
		}
	})
	t.Run("nor extends it", func(t *testing.T) {
		t.Parallel()
		clock := &fakeClock{t: start}
		g := newThrottleRig(t, nil, withHealClock(clock.now))
		g.resumedAgain(t, 1)
		g.streamed(t)
		clock.advance(healHeadwayWindow)
		g.hooked(t)
		g.resumedAgain(t, 2)
		if n := g.h.runs.healsSpent(gateRunID); n != 2 {
			t.Errorf("heals spent = %d, want 2: a hook frame closed the resume's window", n)
		}
	})
	t.Run("each resume opens its own window", func(t *testing.T) {
		t.Parallel()
		clock := &fakeClock{t: start}
		g := newThrottleRig(t, nil, withHealClock(clock.now))
		g.resumedAgain(t, 1)
		g.streamed(t)
		clock.advance(time.Second)
		g.resumedAgain(t, 2)
		clock.advance(healHeadwayWindow - time.Second)
		g.streamed(t)
		if n := g.h.runs.healsSpent(gateRunID); n != 2 {
			t.Errorf("heals spent = %d, want 2: the second resume's output was dated from the first's", n)
		}
	})
}

// Throttles with no model output between them stop the automatic resumes after the budget, with no pause written:
// a pause marotte writes reads as the user's. A usage frame is not output.
func TestHealBudget_ThrottlesWithNoProgressStopAutoResumeWithNoPause(t *testing.T) {
	t.Parallel()
	g := newThrottleRig(t, nil)
	for i := range int32(maxAutoHeals) {
		g.throttled(t)
		waitUntil(t, "the automatic resume", func() bool { return g.resumes.Load() == i+1 })
		g.metered(t)
	}
	g.throttled(t)
	g.throttled(t)
	// The read past the budget records the stop off the frame's path.
	waitUntil(t, "the run's stop recorded", func() bool { return autoResumeStoppedAt(t, g.h) != "" })
	awaitResumes(t, &g.resumes, maxAutoHeals)
	if p := g.pauseParams(); len(p) != 0 {
		t.Errorf("stopping the automatic resumes wrote pauses %v; KAS records each as the user's", p)
	}
	read := readStopped(t, g.h)
	if read.AutoResumeStoppedAt == "" {
		t.Error("the run read carries no auto_resume_stopped_at, so the run view cannot say marotte stopped resuming it")
	}
	if !slices.Contains(read.Controls.Verbs, runVerbResume.name) {
		t.Errorf("the stopped run offers verbs %v, want %q among them", read.Controls.Verbs, runVerbResume.name)
	}
}

// joinAfterHealRead is joinInflight once the heal timer has re-read the run (inspects past before): the timer's body
// Adds to inflight, and a Wait beside that Add races.
func (g *throttleRig) joinAfterHealRead(t *testing.T, before int32) {
	t.Helper()
	waitUntil(t, "the heal's re-read of the run", func() bool { return g.inspects.Load() > before })
	joinInflight(g.h)
}

// awaitStepAnswers is awaitResumes for the rig's answers to the review step.
func awaitStepAnswers(t *testing.T, g *throttleRig, want int32) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); g.answers.Load() < want && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(quietWindow)
	if got := g.answers.Load(); got != want {
		t.Errorf("answers written to the review step = %d, want %d", got, want)
	}
}

// KAS's frame of a throttled turn's stale question names only the question (KAS 3.1.0), so the heal is scheduled
// from the run log's record that the step's turn failed on the throttle, and answers the question.
func TestHealPaused_AThrottleReportedAsAQuestionIsResumed(t *testing.T) {
	t.Parallel()
	t.Run("after a throttled turn", func(t *testing.T) {
		g := newThrottleRig(t, nil)
		g.throttledAsk(t, throttledAnsweredAsk)
		waitUntil(t, "the automatic answer", func() bool { return g.answers.Load() == 1 })
		awaitResumes(t, &g.resumes, 0)
		if n := g.answers.Load(); n != 1 {
			t.Errorf("answers written = %d, want 1", n)
		}
	})
	t.Run("after a turn that ended asking", func(t *testing.T) {
		g := newThrottleRig(t, nil)
		before := g.inspects.Load()
		g.throttledAsk(t, askTurn{answered: true})
		g.joinAfterHealRead(t, before)
		awaitStepAnswers(t, g, 0)
		if n := g.h.runs.healsSpent(gateRunID); n != 0 {
			t.Errorf("heals spent = %d, want none for an open question", n)
		}
	})
	t.Run("after a throttled turn whose question nobody answered", func(t *testing.T) {
		g := newThrottleRig(t, nil)
		before := g.inspects.Load()
		g.throttledAsk(t, askTurn{failed: true})
		g.joinAfterHealRead(t, before)
		awaitStepAnswers(t, g, 0)
		awaitResumes(t, &g.resumes, 0)
		if n := g.h.runs.healsSpent(gateRunID); n != 0 {
			t.Errorf("heals spent = %d, want none for an unanswered question", n)
		}
	})
	// The step's frames and the parent's pause frame travel on different sessions, so either can land first.
	t.Run("a pause frame ahead of the throttled turn's end", func(t *testing.T) {
		g := newThrottleRig(t, nil)
		g.throttledAsk(t, askTurn{answered: true, failed: true, pauseFirst: true})
		waitUntil(t, "the automatic answer", func() bool { return g.answers.Load() == 1 })
		awaitResumes(t, &g.resumes, 0)
	})
	t.Run("a pause frame ahead of a turn that ended asking", func(t *testing.T) {
		g := newThrottleRig(t, nil, withHealBaseDelay(50*time.Millisecond))
		before := g.inspects.Load()
		g.throttledAsk(t, askTurn{answered: true, pauseFirst: true})
		g.joinAfterHealRead(t, before)
		awaitStepAnswers(t, g, 0)
		if n := g.h.runs.healsSpent(gateRunID); n != 0 {
			t.Errorf("heals spent = %d, want none for an open question", n)
		}
	})
}

// Throttled questions with no progress between them spend the heal budget like any throttle, and the stop's notice
// and the run's next move say the run kept pausing on model throttling.
// The step's frames and the parent's pause frame travel on different sessions, so the last one's turn end can land
// after its pause frame.
func TestHealBudget_ThrottledAsksWithNoProgressStopWithTheThrottleRecord(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		last askTurn
	}{
		{name: "the last turn end ahead of its pause frame", last: throttledAnsweredAsk},
		{name: "the last pause frame ahead of its turn end", last: askTurn{answered: true, failed: true, pauseFirst: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Room for every question's push beside the stop's.
			fp := &runOutcomePush{sent: make(chan runPushSent, 64)}
			g := newThrottleRig(t, nil, WithPush(fp))
			for i := range int32(maxAutoHeals) {
				g.throttledAsk(t, throttledAnsweredAsk)
				waitUntil(t, "the automatic answer", func() bool { return g.answers.Load() == i+1 })
			}
			g.throttledAsk(t, tc.last)
			waitUntil(t, "the run's stop recorded", func() bool { return autoResumeStoppedAt(t, g.h) != "" })
			g.stopRead(t)
			awaitStepAnswers(t, g, maxAutoHeals)
			joinInflight(g.h)
			if p := runOutcomePushes(fp); len(p) != 1 || !strings.Contains(p[0].body, "model throttling") {
				t.Errorf("the stop pushed %+v, want one notice saying the run kept pausing for model throttling", p)
			}
			if next := healthRow(t, g.h, gateRunID).Next; !strings.Contains(next, "for model throttling") {
				t.Errorf("the run's next move %q does not say the run kept pausing for model throttling", next)
			}
			if p := g.pauseParams(); len(p) != 0 {
				t.Errorf("stopping the automatic answers wrote pauses %v", p)
			}
		})
	}
}

// A question pause whose step's turn end never arrives is still read once healRecheckWait passes.
func TestHealPaused_AQuestionPauseWithNoTurnEndIsReadAfterTheWait(t *testing.T) {
	g := newThrottleRig(t, nil)
	prev := healRecheckWait
	healRecheckWait = 20 * time.Millisecond
	t.Cleanup(func() { healRecheckWait = prev })
	if !g.h.runs.RunTurnStart(gateRunID, gateReviewPath) {
		t.Fatal("Setup: the turn_start found no open turn")
	}
	g.br.setCallResult(methodKiroWorkflowInspect, throttledAskInspect(t))
	reviewAsks(t, g.h, true)
	before := g.inspects.Load()
	heal := g.h.runs.healPaused(func(context.Context, marotte.ChatID, *marotte.RPCResponse) {})
	heal(t.Context(), parkChat, runNotif(methodWFPaused, map[string]any{
		"workflowId": gateRunID, "pauseReason": stepQuestionReason,
	}))
	waitUntil(t, "the run read after the wait", func() bool { return g.inspects.Load() > before })
	joinInflight(g.h)
	awaitStepAnswers(t, g, 0)
}

// A budget spent by marotte's own failed resume writes, not by the run pausing again, stops the resumes with an
// ERROR naming those writes. Serial: it captures the process's logs.
func TestHealBudget_FailedResumeWritesStopAutoResumeLoudly(t *testing.T) {
	logs := captureLogs(t)
	g := newThrottleRig(t, nil)
	g.br.setCallErr(methodKiroWorkflowResume, errors.New("the engine did not answer"))
	for range maxAutoHeals + 1 {
		g.throttled(t)
	}
	waitUntil(t, "the run's stop recorded", func() bool { return autoResumeStoppedAt(t, g.h) != "" })

	var stops []string
	for line := range strings.Lines(logs.String()) {
		var rec struct{ Level, Msg string }
		if json.Unmarshal([]byte(line), &rec) == nil && strings.Contains(rec.Msg, "stopped resuming it") {
			stops = append(stops, rec.Level+" "+rec.Msg)
		}
	}
	if want := "ERROR " + healWritesSpentLog; !slices.Contains(stops, want) {
		t.Errorf("the stop logged %q, want %q", stops, want)
	}
	if p := g.pauseParams(); len(p) != 0 {
		t.Errorf("stopping the automatic resumes wrote pauses %v", p)
	}
}

// The stop is marotte's own record, so a marotte restart, which forgets the in-memory heal count, neither resumes
// the run nor forgets why it waits.
func TestHealBudget_TheStopSurvivesARestart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	before, err := runlease.NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	newThrottleRig(t, before).spend(t)

	reopened, err := runlease.NewStore(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	g := newThrottleRig(t, reopened)
	g.br.setCallResult(methodKiroWorkflowInspect, inspectPausedWithDetail(t, gateRunID, modelServiceReason,
		pauseDetail{Class: transientErrorClass, Code: throttleCode}))
	g.h.runs.resumeIfInterrupted(t.Context(), parkChat, gateRunID)
	awaitResumes(t, &g.resumes, 0)
	if autoResumeStoppedAt(t, g.h) == "" {
		t.Error("after a restart the run read carries no auto_resume_stopped_at")
	}
	if p := g.pauseParams(); len(p) != 0 {
		t.Errorf("the restarted process wrote pauses %v", p)
	}
}

// stopFrame is a run-level `paused` frame the run's chat got, with whether the run read stopped as it was sent.
type stopFrame struct {
	chat    marotte.ChatID
	stopped bool
}

// stopFrames records the run-level `paused` frames marotte sends of gateRunID, then passes every event on.
type stopFrames struct {
	next   runBroadcaster
	rs     *Runs
	frames []stopFrame
	mu     sync.Mutex
}

func (b *stopFrames) Broadcast(ctx context.Context, evt marotte.ServerEvent) {
	if p, ok := evt.Payload.(marotte.RunProgressPayload); ok && evt.Type == marotte.EventRunProgress &&
		p.WorkflowID == gateRunID && p.Kind == marotte.RunProgressPaused && p.NodeID == "" {
		b.mu.Lock()
		b.frames = append(b.frames, stopFrame{chat: evt.ChatID, stopped: b.rs.autoResumeStopped(gateRunID)})
		b.mu.Unlock()
	}
	b.next.Broadcast(ctx, evt)
}

func (b *stopFrames) sent() []stopFrame {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.frames)
}

func watchStopFrames(g *throttleRig) *stopFrames {
	b := &stopFrames{next: g.h.runs.bus, rs: g.h.runs}
	g.h.runs.bus = b
	return b
}

// The stop lands after KAS's pause frame, so the run's chat gets a run-level `paused` frame once it is recorded: the
// run view reads the run again on it and shows marotte's stop instead of KAS's wording.
func TestHealBudget_TheStopIsAnnouncedOnceRecorded(t *testing.T) {
	t.Parallel()
	g := newThrottleRig(t, nil)
	frames := watchStopFrames(g)
	g.spend(t)
	waitUntil(t, "the stop's frame", func() bool { return len(frames.sent()) > 0 })
	if got, want := frames.sent(), []stopFrame{{chat: parkChat, stopped: true}}; !slices.Equal(got, want) {
		t.Errorf("paused frames = %+v, want %+v", got, want)
	}
}

// A stop whose write to disk fails is still held in memory, and the run read shows it, so it is announced too.
// Serial: it captures the process's logs.
func TestHealBudget_AStopTheDiskRefusedIsStillAnnounced(t *testing.T) {
	logs := captureLogs(t)
	g := newThrottleRig(t, undurableLeaseStore(t))
	frames := watchStopFrames(g)
	g.spend(t)
	waitUntil(t, "the stop's frame", func() bool { return len(frames.sent()) > 0 })
	if got, want := frames.sent(), []stopFrame{{chat: parkChat, stopped: true}}; !slices.Equal(got, want) {
		t.Errorf("paused frames = %+v, want %+v", got, want)
	}
	// The stop's frame goes out inside the failed write, before its warning is logged.
	waitUntil(t, "the failed stop write's warning", func() bool {
		return strings.Contains(logs.String(), "a run marotte stopped resuming could not be recorded as such")
	})
}

// A person's pause of a stopped run keeps it paused, and KAS's frame for it can precede the cleared stop, so the
// clear is announced too. Called below the page's route, whose status gate refuses a pause of a run it reads paused:
// this is the pause whose gate read the run running just before the stop.
func TestHealBudget_APauseByHandOfAStoppedRunIsAnnouncedOnceCleared(t *testing.T) {
	t.Parallel()
	g := newThrottleRig(t, nil)
	frames := watchStopFrames(g)
	g.spend(t)
	waitUntil(t, "the stop's frame", func() bool { return len(frames.sent()) > 0 })

	if err := g.h.runs.pause(t.Context(), gateRunID, callerPage); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if p := g.pauseParams(); len(p) != 1 {
		t.Fatalf("the person's pause wrote pauses %v, want one", p)
	}
	want := []stopFrame{{chat: parkChat, stopped: true}, {chat: parkChat, stopped: false}}
	if got := frames.sent(); !slices.Equal(got, want) {
		t.Errorf("paused frames = %+v, want %+v", got, want)
	}
}

// A person's resume ends the stop: the run read drops it, and the next throttle is resumed automatically again.
func TestHealBudget_AResumeByHandClearsTheStop(t *testing.T) {
	t.Parallel()
	g := newThrottleRig(t, nil)
	g.spend(t)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/runs/"+gateRunID+"/resume", nil)
	req.SetPathValue("id", gateRunID)
	g.h.runRoutes.handleResume(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST resume = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if got := autoResumeStoppedAt(t, g.h); got != "" {
		t.Errorf("after a resume by hand auto_resume_stopped_at = %q, want absent", got)
	}

	g.throttled(t)
	awaitResumes(t, &g.resumes, maxAutoHeals+2)
	if p := g.pauseParams(); len(p) != 0 {
		t.Errorf("marotte wrote pauses %v", p)
	}
}

// A heal's resume whose answer could not be read may have re-driven the run: it is bounded as a resume that took,
// and the write is not counted among marotte's failed ones.
func TestHealBudget_AResumeWhoseAnswerWasUnreadBoundsTheRun(t *testing.T) {
	t.Parallel()
	g := newThrottleRig(t, nil)
	g.br.setCallErr(methodKiroWorkflowResume, undecodedReply())

	g.throttled(t)

	waitUntil(t, "the run bounded after its unread resume", func() bool { return g.h.runs.bounded(gateRunID) })
	if g.h.runs.healWritesFailed(gateRunID) {
		t.Error("an unread resume was counted as a failed write, so a budget it spends is blamed on marotte")
	}
}

// TestParentlessRun_AFaultPauseIsResumedOnItsFrame pins that a parentless run's paused frame, which arrives with no
// chat id, still reaches the heal: otherwise nothing resumes a transient fault.
func TestParentlessRun_AFaultPauseIsResumedOnItsFrame(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(withHealBaseDelay(time.Millisecond))
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowInspect: inspectPaused(t, gateRunID, interruptedReason),
		methodKiroWorkflowResume:  json.RawMessage(`{}`),
	}
	h.insertBridgeNow(marotte.RunHostChatID(gateRunID), testBridge(br, bridgeReady))
	h.runs.grantLease(t.Context(), gateRunID, "nightly", manualLaunch(), hostSec())

	heal := h.runs.healPaused(func(context.Context, marotte.ChatID, *marotte.RPCResponse) {})
	heal(t.Context(), "", pausedFrame(t, gateRunID, interruptedReason))

	waitForCall(t, br, methodKiroWorkflowResume)
}
