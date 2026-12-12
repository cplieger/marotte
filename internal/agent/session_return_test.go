package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/filemode/filemodetest"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
)

// KAS lets only a run's launching session drive it, so a chat that left that session while the run was still going
// goes back to it once its current session launched nothing still going.

const (
	launchedSession = "sess_launched"
	currentSession  = "sess_now"
)

// returnChat is a chat on currentSession, with a turn the chat shows from it, that earlier ran launchedSession.
func returnChat(t *testing.T, opts ...Option) (*Runtime, *testChatStore, *fakeBridge) {
	t.Helper()
	h, cs, br := newTestHub(opts...)
	t.Cleanup(func() { shutdownHub(t, h) })
	onSession(t, cs, "c1", launchedSession)
	onSession(t, cs, "c1", currentSession)
	boundTurn(t, cs, "c1", currentSession)
	return h, cs, br
}

// returnHub is returnChat with a run launched from launchedSession that a restart paused.
func returnHub(t *testing.T, opts ...Option) (*Runtime, *testChatStore, *fakeBridge) {
	t.Helper()
	h, cs, br := returnChat(t, opts...)
	leaseLaunched(t, h, "wf_1", launchedSession)
	return h, cs, br
}

func leaseLaunched(t *testing.T, h *Runtime, workflowID, session string) {
	t.Helper()
	leaseRun(t, h, runlease.Lease{
		WorkflowID: workflowID, ChatID: "c1", ParentSessionID: session, Origin: runlease.OriginAgent,
	})
}

// wantChatOn fails t unless c1's record runs session with prior as its chain.
func wantChatOn(t *testing.T, cs *testChatStore, session string, prior ...string) {
	t.Helper()
	rec := chatRecord(t, cs, "c1")
	if rec.ACPSessionID != session || !slices.Equal(rec.PriorACPSessionIDs, prior) {
		t.Errorf("chat runs %q with prior chain %v, want %q with %v",
			rec.ACPSessionID, rec.PriorACPSessionIDs, session, prior)
	}
}

func TestEnsureResident_ARunFromTheChatsEarlierSessionReturnsTheChatToIt(t *testing.T) {
	t.Parallel()
	h, cs, br := returnHub(t)
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowInspect: inspectLaunched(t, "wf_1", marotte.RunStatusPaused, launchedSession, "publish"),
		methodKiroWorkflowResume:  json.RawMessage(`{}`),
	}

	if err := h.runs.resume(t.Context(), "wf_1", callerPage); err != nil {
		t.Fatalf("resume = %v, want the run driven from its launching session", err)
	}

	if opts := br.lastSessionOpts(); opts == nil || opts.SessionID != launchedSession || opts.Role != marotte.SessionRoleChat {
		t.Errorf("the door was %+v, want the launching session loaded through its chat", opts)
	}
	if !slices.Contains(br.callLog(), methodKiroWorkflowResume) {
		t.Errorf("the resume never reached KAS; calls were %v", br.callLog())
	}
	wantChatOn(t, cs, launchedSession, currentSession)
	if got := contextResets(t, cs, "c1"); !slices.Equal(got, []marotte.ContextResetCause{marotte.ContextResetLaunchingSession}) {
		t.Errorf("context resets = %v, want exactly [launching_session]", got)
	}
	if holds, err := cs.HoldsTurnsOf(t.Context(), "c1", currentSession); err != nil || !holds {
		t.Errorf("HoldsTurnsOf(%s) = %v, %v; want the turns the chat showed from the session it left kept", currentSession, holds, err)
	}
}

func TestRehydrate_AReturnToTheLaunchingSessionResumesItsPausedRuns(t *testing.T) {
	t.Parallel()
	h, cs, br := returnHub(t)
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowList: kasRuns(t, map[string]any{
			"workflowId": "wf_1", "status": "paused", "parentSessionId": launchedSession,
		}),
		methodKiroWorkflowInspect: fromParent(t, inspectPaused(t, "wf_1", stalePauseReason), launchedSession),
		methodKiroWorkflowResume:  json.RawMessage(`{}`),
	}

	sb, err := h.coord.openReleased(t.Context(), "c1", "")
	if err != nil {
		t.Fatalf("openBridge: %v", err)
	}

	if sb.SessionID() != launchedSession {
		t.Errorf("the chat opened on %q, want its runs' launching session %q", sb.SessionID(), launchedSession)
	}
	if rec := chatRecord(t, cs, "c1"); rec.ACPSessionID != launchedSession {
		t.Errorf("chat runs %q, want %q", rec.ACPSessionID, launchedSession)
	}
	for deadline := time.Now().Add(5 * time.Second); !slices.Contains(br.callLog(), methodKiroWorkflowResume); {
		if time.Now().After(deadline) {
			t.Fatalf("the paused run was never resumed; calls were %v", br.callLog())
		}
		time.Sleep(time.Millisecond)
	}
}

// A refusal of the launching session's load leaves the chat on its own session in the same door; a failure that says
// nothing about the session fails the door, so the next one tries the return again.
func TestSessionLoad_ALaunchingSessionThatDoesNotLoad(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		loadErr   error
		wantOpen  bool
		wantDoors int32
	}{
		"KAS refuses it, so the chat opens on its own session": {
			loadErr:  fmt.Errorf("session/load: %w", &marotte.RPCError{Code: -32603, Message: "Internal error"}),
			wantOpen: true, wantDoors: 2,
		},
		"the engine is not available, so the door fails": {
			loadErr:   &marotte.TransportError{Err: errors.New("kiro-cli is not available yet"), Retryable: true},
			wantDoors: 1,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, cs, br := returnHub(t)
			var doors atomic.Int32
			br.loadErr = tc.loadErr
			br.onStart = func() {
				if doors.Add(1) == 2 {
					br.mu.Lock()
					br.loadErr = nil
					br.mu.Unlock()
				}
			}

			sb, err := h.coord.openReleased(t.Context(), "c1", "")

			switch {
			case tc.wantOpen && err != nil:
				t.Fatalf("openBridge = %v, want the chat opened on its own session", err)
			case tc.wantOpen && sb.SessionID() != currentSession:
				t.Errorf("the chat opened on %q, want its own session %q", sb.SessionID(), currentSession)
			case !tc.wantOpen && !errors.Is(err, tc.loadErr):
				t.Errorf("openBridge = %v, want the load's error %v", err, tc.loadErr)
			}
			if got := doors.Load(); got != tc.wantDoors {
				t.Errorf("%d doors ran, want %d", got, tc.wantDoors)
			}
			wantChatOn(t, cs, currentSession, launchedSession)
			if got := contextResets(t, cs, "c1"); len(got) != 0 {
				t.Errorf("context resets = %v, want none", got)
			}
		})
	}
}

// The chat's current session launched a run still going, so the chat stays on it and the verb says why.
func TestEnsureResident_AChatWhoseCurrentSessionLaunchedALiveRunStaysOnIt(t *testing.T) {
	t.Parallel()
	h, cs, br := returnHub(t)
	leaseLaunched(t, h, "wf_2", currentSession)
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowInspect: inspectLaunched(t, "wf_1", marotte.RunStatusPaused, launchedSession, "publish"),
		methodKiroWorkflowResume:  json.RawMessage(`{}`),
	}

	req := httptest.NewRequest(http.MethodPost, "/api/runs/wf_1/resume", nil)
	req.SetPathValue("id", "wf_1")
	rec := httptest.NewRecorder()
	h.runRoutes.handleResume(rec, req)

	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "earlier session of its chat") {
		t.Errorf("resume = %d %s, want 409 naming the chat's earlier session", rec.Code, rec.Body)
	}
	if opts := br.lastSessionOpts(); opts == nil || opts.SessionID != currentSession || br.startCount() != 1 {
		t.Errorf("the doors were %d, the last %+v, want the chat's own session loaded once", br.startCount(), opts)
	}
	wantChatOn(t, cs, currentSession, launchedSession)
	if slices.Contains(br.callLog(), methodKiroWorkflowResume) {
		t.Error("the resume was sent on a session the run was not launched from")
	}
}

// A chat resident on its own session, which launched nothing still going, goes back to the run's at the run's verb.
func TestEnsureResident_AResidentChatReturnsAtTheRunsVerb(t *testing.T) {
	t.Parallel()
	h, cs, br := returnChat(t)
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowInspect: inspectLaunched(t, "wf_1", marotte.RunStatusPaused, launchedSession, "publish"),
		methodKiroWorkflowResume:  json.RawMessage(`{}`),
	}
	if sb, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil || sb.SessionID() != currentSession {
		t.Fatalf("Setup: opening the chat = (%v, %v), want it resident on %s", sb, err, currentSession)
	}
	leaseLaunched(t, h, "wf_1", launchedSession)

	if err := h.runs.resume(t.Context(), "wf_1", callerPage); err != nil {
		t.Fatalf("resume = %v, want the run driven from its launching session", err)
	}

	if opts := br.lastSessionOpts(); opts == nil || opts.SessionID != launchedSession {
		t.Errorf("the last door was %+v, want the launching session loaded", opts)
	}
	wantChatOn(t, cs, launchedSession, currentSession)
	if !slices.Contains(br.callLog(), methodKiroWorkflowResume) {
		t.Errorf("the resume never reached KAS; calls were %v", br.callLog())
	}
	if got := contextResets(t, cs, "c1"); !slices.Equal(got, []marotte.ContextResetCause{marotte.ContextResetLaunchingSession}) {
		t.Errorf("context resets = %v, want exactly [launching_session]", got)
	}
}

// Once the last run of the chat's current session ends, the chat's next door goes back to the earlier runs' session.
func TestRunComplete_TheLastRunOfTheCurrentSessionSendsTheChatBack(t *testing.T) {
	t.Parallel()
	h, cs, _ := returnHub(t)
	leaseLaunched(t, h, "wf_2", currentSession)
	if sb, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil || sb.SessionID() != currentSession {
		t.Fatalf("Setup: opening the chat = (%v, %v), want it resident on %s", sb, err, currentSession)
	}

	h.runs.releaseLease(t.Context(), "wf_2")
	sb, err := h.coord.openReleased(t.Context(), "c1", "")

	if err != nil || sb.SessionID() != launchedSession {
		t.Errorf("the next open = (%v, %v), want the chat on its runs' launching session %s", sb, err, launchedSession)
	}
	wantChatOn(t, cs, launchedSession, currentSession)
}

// sweepsDone counts h's rehydrate sweeps that returned, wrapping the wired one. Call it before the chat's first open.
func sweepsDone(h *Runtime) *atomic.Int32 {
	var n atomic.Int32
	sweep := h.coord.onSessionRehydrated
	h.coord.onSessionRehydrated = func(ctx context.Context, lc *chatLifecycle, chatID marotte.ChatID) {
		sweep(ctx, lc, chatID)
		n.Add(1)
	}
	return &n
}

func awaitSweeps(t *testing.T, n *atomic.Int32, want int32) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); n.Load() < want; {
		if time.Now().After(deadline) {
			t.Fatalf("Setup: %d rehydrate sweeps returned, want %d", n.Load(), want)
		}
		time.Sleep(time.Millisecond)
	}
}

// sweptPausedRun scripts KAS to list and inspect wf_1 paused by a restart, launched from launchedSession.
func sweptPausedRun(t *testing.T, br *fakeBridge) {
	t.Helper()
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowList: kasRuns(t, map[string]any{
			"workflowId": "wf_1", "status": "paused", "parentSessionId": launchedSession,
		}),
		methodKiroWorkflowInspect: fromParent(t, inspectPaused(t, "wf_1", stalePauseReason), launchedSession),
		methodKiroWorkflowResume:  json.RawMessage(`{}`),
	}
}

// refuseReturns makes kiro-cli refuse each load refused(door) names, door counting from 1.
func refuseReturns(br *fakeBridge, refused func(door int32) bool) *atomic.Int32 {
	var doors atomic.Int32
	refusal := fmt.Errorf("session/load: %w", &marotte.RPCError{Code: -32603, Message: "Internal error"})
	br.onStart = func() {
		br.mu.Lock()
		defer br.mu.Unlock()
		br.loadErr = nil
		if refused(doors.Add(1)) {
			br.loadErr = refusal
		}
	}
	return &doors
}

// A return whose load kiro-cli refused leaves the chat on its own session. The run sweep that door starts must not
// reload the chat back to the session that just failed, or no later open of the chat ever answers; a person's verb on
// the run tries the return once more.
func TestRehydrate_AReturnThatDidNotLoadLeavesTheChatOpenable(t *testing.T) {
	t.Parallel()
	h, cs, br := returnHub(t)
	sweptPausedRun(t, br)
	sweeps := sweepsDone(h)
	doors := refuseReturns(br, func(door int32) bool { return door%2 == 1 })
	if sb, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil || sb.SessionID() != currentSession {
		t.Fatalf("Setup: opening the chat = (%v, %v), want it on its own session %s", sb, err, currentSession)
	}
	awaitSweeps(t, sweeps, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	err := h.runs.resume(ctx, "wf_1", callerPage)
	sb, openErr := h.coord.openReleased(ctx, "c1", "")

	if !errors.Is(err, errLaunchedFromEarlierSession) {
		t.Errorf("resume = %v, want errLaunchedFromEarlierSession", err)
	}
	if openErr != nil || sb.SessionID() != currentSession {
		t.Errorf("a later open = (%v, %v), want the chat on %s", sb, openErr, currentSession)
	}
	if n := doors.Load(); n != 4 {
		t.Errorf("%d doors ran, want 4: a refused return and the chat's own session, at the open and at the resume", n)
	}
	if slices.Contains(br.callLog(), methodKiroWorkflowResume) {
		t.Error("the resume was sent on a session the run was not launched from")
	}
	wantChatOn(t, cs, currentSession, launchedSession)
}

// The later sweeps a refused return's door schedules carry its failed return too, so none of them reloads the chat
// back to the session that just failed.
func TestRehydrate_TheSweepsAfterARefusedReturnDoNotReloadTheChat(t *testing.T) {
	t.Parallel()
	h, cs, br := returnHub(t, withOrphanResumeDelay(30*time.Millisecond))
	sweptPausedRun(t, br)
	doors := refuseReturns(br, func(door int32) bool { return door%2 == 1 })
	if sb, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil || sb.SessionID() != currentSession {
		t.Fatalf("Setup: opening the chat = (%v, %v), want it on its own session %s", sb, err, currentSession)
	}

	for deadline := time.Now().Add(5 * time.Second); countCalls(br, methodKiroWorkflowList) < maxResweeps; {
		if time.Now().After(deadline) {
			t.Fatalf("Setup: %d run sweeps ran, want %d", countCalls(br, methodKiroWorkflowList), maxResweeps)
		}
		time.Sleep(time.Millisecond)
	}

	if n := doors.Load(); n != 2 {
		t.Errorf("%d doors ran, want 2: the refused return and the chat's own session", n)
	}
	if slices.Contains(br.callLog(), methodKiroWorkflowResume) {
		t.Error("a sweep sent the resume on a session the run was not launched from")
	}
	wantChatOn(t, cs, currentSession, launchedSession)
}

// A return kiro-cli refused once is tried again at a person's verb on the run, which then drives it.
func TestEnsureResident_AReturnRefusedOnceLoadsAtTheRunsVerb(t *testing.T) {
	t.Parallel()
	h, cs, br := returnHub(t)
	sweptPausedRun(t, br)
	sweeps := sweepsDone(h)
	doors := refuseReturns(br, func(door int32) bool { return door == 1 })
	if sb, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil || sb.SessionID() != currentSession {
		t.Fatalf("Setup: opening the chat = (%v, %v), want it on its own session %s", sb, err, currentSession)
	}
	awaitSweeps(t, sweeps, 1)
	br.forgetCalls()

	if err := h.runs.resume(t.Context(), "wf_1", callerPage); err != nil {
		t.Fatalf("resume = %v, want the run driven from its launching session", err)
	}

	if opts := br.lastSessionOpts(); opts == nil || opts.SessionID != launchedSession || doors.Load() != 3 {
		t.Errorf("%d doors ran, the last %+v, want a third that loads the launching session", doors.Load(), opts)
	}
	if !slices.Contains(br.callLog(), methodKiroWorkflowResume) {
		t.Errorf("the resume never reached KAS; calls were %v", br.callLog())
	}
	wantChatOn(t, cs, launchedSession, currentSession)
}

// A return kiro-cli refused does not stop the end of the current session's last run from sending the chat back.
func TestRunComplete_AFailedReturnStillSendsTheChatBackAtTheLastRunsEnd(t *testing.T) {
	t.Parallel()
	h, cs, br := returnHub(t)
	sweptPausedRun(t, br)
	sweeps := sweepsDone(h)
	refuseReturns(br, func(door int32) bool { return door == 1 })
	if sb, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil || sb.SessionID() != currentSession {
		t.Fatalf("Setup: opening the chat = (%v, %v), want it on its own session %s", sb, err, currentSession)
	}
	awaitSweeps(t, sweeps, 1)
	leaseLaunched(t, h, "wf_2", currentSession)

	h.runs.releaseLease(t.Context(), "wf_2")
	sb, err := h.coord.openReleased(t.Context(), "c1", "")

	if err != nil || sb.SessionID() != launchedSession {
		t.Errorf("the next open = (%v, %v), want the chat on its runs' launching session %s", sb, err, launchedSession)
	}
	wantChatOn(t, cs, launchedSession, currentSession)
}

// The boot pass reads each of the chat's runs launched from the session kiro-cli refuses to return to: marotte's own
// verbs try that return once more for all of them together, so a chat with many such runs is not reloaded per run.
func TestRehydrate_TheBootPassTriesARefusedReturnOnceMoreForAllTheChatsRuns(t *testing.T) {
	t.Parallel()
	h, _, br := returnHub(t)
	for _, id := range []string{"wf_2", "wf_3", "wf_4"} {
		leaseLaunched(t, h, id, launchedSession)
	}
	sweptPausedRun(t, br)
	sweeps := sweepsDone(h)
	doors := refuseReturns(br, func(door int32) bool { return door%2 == 1 })

	h.runs.askBootPass(t.Context())
	awaitSweeps(t, sweeps, 2)
	time.Sleep(quietWindow)

	if n := doors.Load(); n != 4 {
		t.Errorf("%d doors ran for 4 leases, want 4: a refused return and the chat's own session, at the first "+
			"lease's open and at its one retry", n)
	}
	if slices.Contains(br.callLog(), methodKiroWorkflowResume) {
		t.Error("the resume was sent on a session the run was not launched from")
	}
}

// marotte's own verb retries a refused return once even when a hold defers the reload its retry marked: the door
// that mark opens later, whoever opens it, is the retry's own, so its failure grants no second retry.
func TestEnsureResident_ARetryWhoseReloadAHoldDefersStillSpendsIt(t *testing.T) {
	t.Parallel()
	h, _, br := returnHub(t)
	sweptPausedRun(t, br)
	sweeps := sweepsDone(h)
	doors := refuseReturns(br, func(door int32) bool { return door%2 == 1 })
	sb, hold, err := h.coord.openBridge(t.Context(), "c1", "")
	if err != nil || sb.SessionID() != currentSession {
		hold()
		t.Fatalf("Setup: opening the chat = (%v, %v), want it on its own session %s", sb, err, currentSession)
	}
	awaitSweeps(t, sweeps, 1)
	verb := asAutomaticVerb(t.Context())

	_, err = h.runs.residentReleased(verb, "wf_1")
	if !errors.Is(err, errLaunchedFromEarlierSession) || doors.Load() != 2 {
		hold()
		t.Fatalf("Setup: the retry under a hold = %v after %d doors, want errLaunchedFromEarlierSession after 2: "+
			"the hold defers the reload it marked", err, doors.Load())
	}
	hold()
	if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
		t.Fatalf("Setup: the open that runs the retry's marked door = %v", err)
	}
	awaitSweeps(t, sweeps, 2)
	_, err = h.runs.residentReleased(verb, "wf_1")
	time.Sleep(quietWindow)

	if !errors.Is(err, errLaunchedFromEarlierSession) {
		t.Errorf("a verb after the retry's door failed = %v, want errLaunchedFromEarlierSession", err)
	}
	if n := doors.Load(); n != 4 {
		t.Errorf("%d doors ran, want 4: a refused return and the chat's own session at the open and at the door "+
			"the retry's mark opens", n)
	}
}

// The sign-in gate's release of two held runs launched from the session kiro-cli refuses to return to tries that
// return once more after the sign-in's own door, for both runs and every one of their tries together.
func TestSignInGate_TheReleaseOfHeldRunsTriesARefusedReturnOnceMore(t *testing.T) {
	t.Parallel()
	b := newGateBackend()
	vault := openVault(t, filemodetest.NewDisk(), b)
	h, _, br := returnHub(t, WithSignIn(vault, gateBackendID), fastGateRetries())
	leaseLaunched(t, h, "wf_2", launchedSession)
	br.setCallResult(methodKiroWorkflowList, kasRuns(t,
		map[string]any{"workflowId": "wf_1", "status": "paused", "parentSessionId": launchedSession},
		map[string]any{"workflowId": "wf_2", "status": "paused", "parentSessionId": launchedSession},
	))
	var resumes atomic.Int32
	br.mu.Lock()
	br.onCall = func(method string, params map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		switch method {
		case methodKiroWorkflowInspect:
			id, _ := params[keyWorkflowID].(string)
			return fromParent(t, inspectPaused(t, id, stalePauseReason), launchedSession), nil, true
		case methodKiroWorkflowResume:
			resumes.Add(1)
			return json.RawMessage(`{}`), nil, true
		}
		return nil, nil, false
	}
	br.mu.Unlock()
	sweeps := sweepsDone(h)
	doors := refuseReturns(br, func(door int32) bool { return door%2 == 1 })
	if sb, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil || sb.SessionID() != currentSession {
		t.Fatalf("Setup: opening the chat = (%v, %v), want it on its own session %s", sb, err, currentSession)
	}
	awaitSweeps(t, sweeps, 1)
	var tries atomic.Int32
	onReleaseTry(t, h, func(resumeOutcome) { tries.Add(1) })

	(&gateRun{h: h, br: br, vault: vault, b: b}).signIn(t)
	waitUntil(t, "every try of both releases", func() bool { return tries.Load() >= 2*maxReleaseAttempts })
	time.Sleep(quietWindow)

	if n := doors.Load(); n != 6 {
		t.Errorf("%d doors ran, want 6: a refused return and the chat's own session at the open, at the door the "+
			"sign-in's reload mark opens and at the releases' one retry", n)
	}
	if n := resumes.Load(); n != 0 {
		t.Errorf("_kiro/workflow/resume written %d times on a session the runs were not launched from, want 0", n)
	}
}

// kiro-cli holds no record of the launching session: the chat stays on its own, no later door of this process tries
// that session again, and a verb on the run says the session cannot be opened instead of promising a return. The
// record keeps no loss, so a new process tries the session once more.
func TestSessionLoad_ALaunchingSessionKiroCLILostIsNotTriedAgain(t *testing.T) {
	t.Parallel()
	h, cs, br := returnHub(t)
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowInspect: inspectLaunched(t, "wf_1", marotte.RunStatusPaused, launchedSession, "publish"),
		methodKiroWorkflowResume:  json.RawMessage(`{}`),
	}
	var doors atomic.Int32
	br.onStart = func() {
		br.mu.Lock()
		defer br.mu.Unlock()
		br.loadErr = nil
		if doors.Add(1) == 1 {
			br.loadErr = strictRefusal(launchedSession)
		}
	}
	if sb, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil || sb.SessionID() != currentSession {
		t.Fatalf("Setup: opening the chat = (%v, %v), want it on its own session %s", sb, err, currentSession)
	}

	h.coord.markChatReload("c1")
	sb, err := h.coord.openReleased(t.Context(), "c1", "")
	req := httptest.NewRequest(http.MethodPost, "/api/runs/wf_1/resume", nil)
	req.SetPathValue("id", "wf_1")
	rec := httptest.NewRecorder()
	h.runRoutes.handleResume(rec, req)

	if err != nil || sb.SessionID() != currentSession {
		t.Errorf("the next door = (%v, %v), want the chat's own session %s", sb, err, currentSession)
	}
	if n := doors.Load(); n != 3 {
		t.Errorf("%d doors ran, want 3: the lost return, then the chat's own session twice", n)
	}
	wantChatOn(t, cs, currentSession, launchedSession)
	if body := rec.Body.String(); rec.Code != http.StatusConflict || !strings.Contains(body, launchSessionUnavailableText) {
		t.Errorf("resume = %d %s, want 409 saying the launching session cannot be opened", rec.Code, body)
	}
	if got := contextResets(t, cs, "c1"); len(got) != 0 {
		t.Errorf("context resets = %v, want none", got)
	}

	shutdownHub(t, h)
	next := newFakeBridge()
	next.callResults = br.callResults
	restarted := newRuntimeOn(context.Background(), "/tmp/work", fakeEngineOf(func() engineSession { return next }, next), cs)
	cs.wire(restarted)
	t.Cleanup(func() { shutdownHub(t, restarted) })
	awaitBoot(restarted)
	leaseLaunched(t, restarted, "wf_1", launchedSession)
	if sb, err := restarted.coord.openReleased(t.Context(), "c1", ""); err != nil || sb.SessionID() != launchedSession {
		t.Errorf("a new process's door = (%v, %v), want the launching session %s tried again", sb, err, launchedSession)
	}
}

// The returned session's load replays its whole credit total before the return is recorded; that total is the
// spend the chat already counted when it left the session, so it counts once.
func TestSessionLoad_AReturnCountsTheReturnedSessionsCreditsOnce(t *testing.T) {
	t.Parallel()
	h, cs, br := returnHub(t)
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.ACPSessionID, c.PriorACPSessionIDs = "", nil
		c.RecordSession(launchedSession)
		c.SetSessionCredits(launchedSession, 10, false)
		c.RecordSession(currentSession)
		c.SetSessionCredits(currentSession, 5, false)
		return true
	}); err != nil {
		t.Fatalf("Setup: seed the spend: %v", err)
	}
	br.notifsOnStart = []*marotte.RPCResponse{sessionUsageFrame(t, launchedSession, 10, true)}

	sb, err := h.coord.openReleased(t.Context(), "c1", "")
	if err != nil || sb.SessionID() != launchedSession {
		t.Fatalf("opening the chat = (%v, %v), want it back on %s", sb, err, launchedSession)
	}
	h.handleSessionUpdate(t.Context(), "c1", sessionUsageFrame(t, launchedSession, 12, false))

	if got := chatRecord(t, cs, "c1").Usage.Credits; got != 17 {
		t.Errorf("Usage.Credits = %v, want 17: the launching session's 12 and the left session's 5", got)
	}
}
