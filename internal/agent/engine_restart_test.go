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
	"testing/synctest"
	"time"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/marotte/internal/bridge"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/secretstore"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/testsupport"
)

// quietWindow is how long a test watches for a restart that must not happen.
const quietWindow = 50 * time.Millisecond

// restartFixture is a runtime whose engine is ready and whose boot work drained.
func restartFixture(t *testing.T) (*Runtime, *settings.Store, *fakeEngineSource) {
	t.Helper()
	h, set := reopenFixture(t, WithStore(testsupport.SetupDB(t, secretstore.Part)))
	awaitBoot(h)
	return h, set, fakeSourceOf(t, h)
}

// pendRestart moves an engine-door setting, so a restart is pending.
func pendRestart(t *testing.T, h *Runtime, set *settings.Store, heapMiB int) {
	t.Helper()
	writeSetting(t, set, settings.KeyEngineHeapMiB, heapMiB)
	h.ReconcileSessionSettings(t.Context())
}

// assertNoRestart checks the engine stays on generation 1 for the quiet window.
func assertNoRestart(t *testing.T, src *fakeEngineSource, why string) {
	t.Helper()
	time.Sleep(quietWindow)
	if n := src.generations(); n != 1 {
		t.Fatalf("generations = %d while %s, want 1: an automatic restart fired", n, why)
	}
}

// assertOneRestart waits for exactly one restart.
func assertOneRestart(t *testing.T, h *Runtime, src *fakeEngineSource) {
	t.Helper()
	waitGenerations(t, src, 2)
	waitReady(t, h.engine, 2)
	time.Sleep(quietWindow)
	if n := src.generations(); n != 2 {
		t.Errorf("generations = %d, want exactly one restart", n)
	}
}

func executingLease(t *testing.T, h *Runtime, wf string) {
	t.Helper()
	leaseRun(t, h, runlease.Lease{WorkflowID: wf, Deadline: time.Now().Add(time.Hour)})
}

// KAS reads its log level only from the spawn environment, so a Debug logs move reaches it at the next engine.
func TestSettings_DebugLogsMoveIsAnEngineRestartReason(t *testing.T) {
	t.Parallel()
	h, set, src := restartFixture(t)
	if off := h.resolveEngine(t.Context(), "/fake/kiro-cli").opts; off.DebugLogs {
		t.Fatal("EngineOpts.DebugLogs = true with no debug_logs saved, want false")
	}
	executingLease(t, h, "wf_1")
	writeSetting(t, set, settings.KeyDebugLogs, true)
	h.ReconcileSessionSettings(t.Context())
	if st := h.engine.status(); !st.Restart.Pending || !slices.Equal(st.Restart.Reasons, []marotte.EngineReason{"debug_logs"}) {
		t.Errorf("status = %+v, want a restart pending for debug_logs", st.Restart)
	}
	on := h.resolveEngine(t.Context(), "/fake/kiro-cli").opts
	if !on.DebugLogs {
		t.Error("EngineOpts.DebugLogs = false after debug_logs was saved true")
	}
	if got := engineInterruptCause(&restartCause{Reasons: []marotte.EngineReason{"debug_logs"}}); got != "The agent engine restarted to apply: Debug logs" {
		t.Errorf("interrupt cause = %q, want it to name the Debug logs row", got)
	}
	assertNoRestart(t, src, "a run executes")
}

// Workspace trust is a spawn flag, so the running engine keeps its trust while the move waits and takes the new one only
// at the restart.
func TestSettings_WorkspaceTrustMoveAppliesOnlyAtTheRestart(t *testing.T) {
	t.Parallel()
	h, set, src := restartFixture(t)
	if h.resolveEngine(t.Context(), "/fake/kiro-cli").opts.Untrusted || h.engine.untrustedNow() {
		t.Fatal("untrusted with no workspace_trust saved, want trusted")
	}
	executingLease(t, h, "wf_1")
	writeSetting(t, set, settings.KeyWorkspaceTrust, settings.WorkspaceTrustUntrusted)
	h.ReconcileSessionSettings(t.Context())
	st := h.engine.status()
	if !slices.Equal(st.Restart.Reasons, []marotte.EngineReason{"workspace_trust"}) {
		t.Errorf("reasons = %v, want [workspace_trust]", st.Restart.Reasons)
	}
	if !h.resolveEngine(t.Context(), "/fake/kiro-cli").opts.Untrusted {
		t.Error("EngineOpts.Untrusted = false after workspace_trust was saved untrusted")
	}
	assertNoRestart(t, src, "a run executes")
	if st.Untrusted || h.engine.untrustedNow() {
		t.Error("the running engine reads untrusted before the restart that applies it")
	}
	if got := engineInterruptCause(&restartCause{Reasons: st.Restart.Reasons}); got != "The agent engine restarted to apply: Workspace trust" {
		t.Errorf("interrupt cause = %q, want it to name the Workspace trust row", got)
	}
	if err := h.engine.confirmRestart(); err != nil {
		t.Fatalf("confirmRestart: %v", err)
	}
	waitGenerations(t, src, 2)
	waitReady(t, h.engine, 2)
	if !h.engine.untrustedNow() || !h.engine.status().Untrusted {
		t.Error("the engine spawned after the restart reads trusted, want untrusted")
	}
}

func TestEngineInterruptCause_NamesKiroReviewer(t *testing.T) {
	t.Parallel()
	if got := engineInterruptCause(&restartCause{Reasons: []marotte.EngineReason{reasonCodeReview}}); got != "The agent engine restarted to apply: Kiro reviewer" {
		t.Errorf("interrupt cause = %q, want it to name the Kiro reviewer row", got)
	}
}

func TestEngineRestart_FiresAtQuiescence(t *testing.T) {
	t.Parallel()
	h, set, src := restartFixture(t)
	pendRestart(t, h, set, 1024)
	assertOneRestart(t, h, src)
	if h.engine.restartPending() {
		t.Error("restart still pending on the engine spawned with the new value")
	}
}

// An automatic restart that comes due while a chat's session opens waits for the open, on a load and on a new
// session alike: the opening session survives to its ready, and the restart applies once the open is done.
func TestEngineRestart_WaitsForASessionOpenToFinish(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, recorded string }{{"load", "sess-recorded"}, {"new", ""}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var (
				h            *Runtime
				set          *settings.Store
				due          sync.Once
				openAfterDue atomic.Bool
			)
			h, set = reopenFixtureWith(t, func(b *fakeBridge) {
				// The open's last reads before ready: the restart comes due inside the generation, past its door RPC.
				b.onTitle = func() {
					due.Do(func() {
						writeSetting(t, set, settings.KeyEngineHeapMiB, 1024)
						h.engine.reconcile(t.Context())
						// restartMu is held by an admitted restart until its engine has ended.
						h.engine.restartMu.Lock()
						openAfterDue.Store(b.Open())
						h.engine.restartMu.Unlock()
					})
				}
			})
			if tc.recorded != "" {
				if _, err := h.coord.chatStore.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
					c.RecordSession(tc.recorded)
					return true
				}); err != nil {
					t.Fatalf("record session: %v", err)
				}
			}

			if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
				t.Fatalf("an open the restart came due during = %v, want it to open", err)
			}
			if !openAfterDue.Load() {
				t.Error("the restart ended the session the open was readying")
			}
			waitGenerations(t, fakeSourceOf(t, h), 2)
		})
	}
}

// An automatic restart that comes due while a run launches, after its seat opened and before its invoke, waits for
// the launch, on a chat's session the launch opens and on its resident session alike.
func TestEngineRestart_WaitsForARunLaunchToFinish(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		resident bool
	}{{"opened by the launch", false}, {"resident", true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var (
				h           *Runtime
				set         *settings.Store
				due         sync.Once
				newAfterDue atomic.Bool
				runSession  atomic.Pointer[fakeBridge]
			)
			h, set = reopenFixtureWith(t, func(b *fakeBridge) {
				b.onCall = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
					switch method {
					case methodKiroWorkflowNew:
						due.Do(func() {
							writeSetting(t, set, settings.KeyEngineHeapMiB, 1024)
							h.engine.reconcile(t.Context())
							// restartMu is held by an admitted restart until its engine has ended.
							h.engine.restartMu.Lock()
							newAfterDue.Store(b.Open())
							h.engine.restartMu.Unlock()
							runSession.Store(b)
						})
						return json.RawMessage(`{"workflowId":"wf_1"}`), nil, true
					case methodKiroWorkflowInvoke:
						return json.RawMessage(`{}`), nil, true
					}
					return nil, nil, false
				}
			})
			src := fakeSourceOf(t, h)
			launchableRecipe(src.lane, "wf_1")
			if tc.resident {
				if _, err := h.coord.openReleased(t.Context(), attachChat, ""); err != nil {
					t.Fatalf("Setup: OpenBridge: %v", err)
				}
			}

			if _, _, _, err := h.runs.launch(t.Context(), "bundled://publish", nil, marotte.RunDefaults{}, attachChat, nil); err != nil {
				t.Fatalf("a launch the restart came due during = %v, want it launched", err)
			}
			if !newAfterDue.Load() {
				t.Error("the restart ended the session the launch was creating its run on")
			}
			// A later frame for the run on its session's lane settles the invoke, so only the lease still holds the restart.
			runSession.Load().deliver(runNotif(methodWFNodeStart, map[string]any{
				keyWorkflowID: "wf_1", "nodeId": "review", "nodePath": []string{"wf_1", "review"}, "type": stepNodeType,
			}))
			h.runs.releaseLease(t.Context(), "wf_1")
			waitGenerations(t, src, 2)
		})
	}
}

func TestEngineRestart_DoesNotFireWhileARunExecutes(t *testing.T) {
	t.Parallel()
	h, set, src := restartFixture(t)
	executingLease(t, h, "wf_1")
	pendRestart(t, h, set, 1024)
	assertNoRestart(t, src, "a run executes")
	st := h.engine.status()
	if !st.Restart.Pending || !slices.ContainsFunc(st.Busy.Runs, func(r marotte.EngineBusyRun) bool { return r.WorkflowID == "wf_1" }) {
		t.Errorf("status = %+v, want a pending restart naming the executing run as busy", st)
	}
	h.runs.disarmDeadline(t.Context(), "wf_1")
	assertOneRestart(t, h, src)
}

func TestEngineRestart_PendingClearsWhenTheSettingIsChangedBack(t *testing.T) {
	t.Parallel()
	h, set, src := restartFixture(t)
	executingLease(t, h, "wf_1")
	pendRestart(t, h, set, 1024)
	if !h.engine.restartPending() {
		t.Fatal("Setup: no restart pending after an engine-door move")
	}
	pendRestart(t, h, set, 0)
	if h.engine.restartPending() {
		t.Errorf("restart pending after the setting moved back, reasons %v", h.engine.status().Restart.Reasons)
	}
	h.runs.disarmDeadline(t.Context(), "wf_1")
	assertNoRestart(t, src, "nothing is pending any more")
}

// Every quiescence term holds an automatic restart off, and its own closing edge fires exactly one.
func TestEngineRestart_AutoNeverFiresWhileAnyQuiescenceTermHolds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		hold func(t *testing.T, h *Runtime) (release func())
	}{
		{name: "an admitted prompt", hold: func(t *testing.T, h *Runtime) func() {
			if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
				t.Fatalf("Setup: OpenBridge: %v", err)
			}
			if !h.coord.tryReserveNow("c1", marotte.TurnSourcePrompt) {
				t.Fatal("Setup: the reservation was refused")
			}
			return func() { h.coord.releaseHeld("c1") }
		}},
		{name: "an executing run", hold: func(t *testing.T, h *Runtime) func() {
			executingLease(t, h, "wf_1")
			return func() { h.runs.disarmDeadline(t.Context(), "wf_1") }
		}},
		{name: "an unsettled run mutation", hold: func(_ *testing.T, h *Runtime) func() {
			m := h.runs.mutations.enter("wf_1", mutationDrive, 1)
			return m.unwritten
		}},
		{name: "a session door or engine call in flight", hold: func(t *testing.T, h *Runtime) func() {
			_, _, release, err := h.engine.acquire(t.Context())
			if err != nil {
				t.Fatalf("Setup: acquire: %v", err)
			}
			return release
		}},
		{name: "a released run", hold: func(t *testing.T, h *Runtime) func() {
			executingLease(t, h, "wf_1")
			return func() { h.runs.releaseLease(t.Context(), "wf_1") }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, set, src := restartFixture(t)
			release := tc.hold(t, h)
			pendRestart(t, h, set, 1024)
			assertNoRestart(t, src, tc.name+" holds")
			release()
			assertOneRestart(t, h, src)
		})
	}
}

// An open turn, not only an admission, holds an automatic restart, and its close is the edge that fires it.
func TestEngineRestart_WaitsForOpenTurns(t *testing.T) {
	t.Parallel()
	h, set, src := restartFixture(t)
	if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
		t.Fatalf("Setup: OpenBridge: %v", err)
	}
	turn := openTestTurn(t, h.coord.turns, "c1")
	pendRestart(t, h, set, 1024)
	assertNoRestart(t, src, "a chat's turn is open")

	h.coord.turns.finish(turn, &marotte.TurnResult{})

	assertOneRestart(t, h, src)
}

func TestEngineRestart_NewTurnsWaitOnTheGateOnlyDuringTheRestart(t *testing.T) {
	t.Parallel()
	h, _, src := restartFixture(t)
	stopped := make(chan struct{})
	release := make(chan struct{})
	src.mu.Lock()
	src.stopHook = func() { close(stopped); <-release }
	src.mu.Unlock()
	if !h.engine.requestRestart(restartCause{Kind: restartConfirmed}) {
		t.Fatal("the confirmed restart was refused")
	}
	<-stopped
	ctx, cancel := context.WithTimeout(t.Context(), quietWindow)
	defer cancel()
	if _, _, _, err := h.engine.acquire(ctx); err == nil {
		t.Error("a door was admitted while the engine restarts, want it to wait on the gate")
	}
	src.mu.Lock()
	src.stopHook = nil
	src.mu.Unlock()
	close(release)
	waitReady(t, h.engine, 2)
	if _, _, rel, err := h.engine.acquire(t.Context()); err != nil {
		t.Errorf("a door after the restart = %v, want it admitted at once", err)
	} else {
		rel()
	}
}

func TestEngineRestart_IdleChatsKeepRecordsAndLoadLazily(t *testing.T) {
	t.Parallel()
	h, _, src := restartFixture(t)
	first, err := h.coord.openReleased(t.Context(), "c1", "")
	if err != nil {
		t.Fatalf("OpenBridge: %v", err)
	}
	recorded := string(first.SessionID())
	h.engine.requestRestart(restartCause{Kind: restartConfirmed})
	waitReady(t, h.engine, 2)
	if sb := h.bridge.mgr.get("c1"); sb != nil && sb.startedPastOpen() && sb.session().Open() {
		t.Error("the idle chat holds an open session on the new engine before anything asked for one")
	}
	again, err := h.coord.openReleased(t.Context(), "c1", "")
	if err != nil {
		t.Fatalf("OpenBridge after the restart: %v", err)
	}
	if so := fakeOf(again).sessionOpts; so == nil || so.SessionID != recorded {
		t.Errorf("the reopen's door = %+v, want a load of the recorded session %q", so, recorded)
	}
	if n := src.generations(); n != 2 {
		t.Errorf("generations = %d, want 2", n)
	}
}

func TestEngineRestart_ConfirmedSnapshotsFirstAndWritesNoCancel(t *testing.T) {
	t.Parallel()
	h, cs, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	seedChat(t, cs, "c1")
	if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
		t.Fatalf("OpenBridge: %v", err)
	}
	if !h.coord.tryReserveNow("c1", marotte.TurnSourcePrompt) {
		t.Fatal("Setup: the reservation was refused")
	}
	var cancels []string
	src := fakeSourceOf(t, h)
	src.mu.Lock()
	src.stopHook = func() { cancels = br.notified(marotte.MethodCancel) }
	src.mu.Unlock()

	h.engine.requestRestart(restartCause{Kind: restartConfirmed, Reasons: []marotte.EngineReason{reasonHeap}})
	waitReady(t, h.engine, 2)
	h.coord.releaseHeld("c1")
	if len(cancels) != 0 {
		t.Errorf("session/cancel frames written before the reap = %v, want none", cancels)
	}
	if got := engineInterruptCause(&restartCause{Reasons: []marotte.EngineReason{reasonHeap}}); got != "The agent engine restarted to apply: Agent engine memory limit" {
		t.Errorf("restart cause = %q", got)
	}
}

func TestEngineRestart_ARunPausedOnAPersonIsNotResumed(t *testing.T) {
	t.Parallel()
	h, _, _ := restartFixture(t)
	leaseRun(t, h, runlease.Lease{WorkflowID: "wf_waiting"})
	if set := h.snapshotInterrupted(1, nil); slices.Contains(set.runs, "wf_waiting") {
		t.Errorf("snapshot = %v, want a paused run waiting on a person left out", set.runs)
	}
}

// countResumes answers every resume on br and flips its inspect reply to running, as KAS's run does once resumed.
func countResumes(t *testing.T, br *fakeBridge, id string) *atomic.Int32 {
	t.Helper()
	var resumes atomic.Int32
	running := inspectReply(t, id, marotte.RunStatusRunning, "")
	br.mu.Lock()
	defer br.mu.Unlock()
	br.onCall = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		if method != methodKiroWorkflowResume {
			return nil, nil, false
		}
		resumes.Add(1)
		br.setCallResult(methodKiroWorkflowInspect, running)
		return json.RawMessage(`{}`), nil, true
	}
	return &resumes
}

// awaitResumes waits up to 5 s for want resumes (none: the quiet window), then checks no more follow.
func awaitResumes(t *testing.T, resumes *atomic.Int32, want int32) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); resumes.Load() < want && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(quietWindow)
	if got := resumes.Load(); got != want {
		t.Errorf("_kiro/workflow/resume written %d times, want %d", got, want)
	}
}

// A resume that keeps failing is tried maxResweeps times in all, the caller's first included, and reported spent with
// that count.
func TestRetryResumeLater_TriesMaxResweepsTimesInAll(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t, withResumeSweepDelay(time.Millisecond))
	t.Cleanup(func() { shutdownHub(t, h) })
	var later atomic.Int32
	spent := make(chan int, 1)
	h.runs.retryResumeLater(h.runs.runtimeSweep, func(context.Context) bool {
		later.Add(1)
		return true
	}, func(tries int) { spent <- tries })
	select {
	case tries := <-spent:
		if tries != maxResweeps {
			t.Errorf("spent reports %d tries, want %d", tries, maxResweeps)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the failing resume was never reported spent")
	}
	if got := later.Load() + 1; got != maxResweeps {
		t.Errorf("tries in all = %d, want %d", got, maxResweeps)
	}
}

// A try falling due once the runtime has begun to stop is not made.
func TestRetryResumeLater_AStoppedRuntimeTriesNothing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, _, _ := newTestHub(t)
		var tries atomic.Int32
		h.runs.retryResumeLater(h.runs.runtimeSweep, func(context.Context) bool {
			tries.Add(1)
			return true
		}, func(int) {})
		shutdownHub(t, h)
		// The bubble's clock passes every try's due time, and Wait lets anything a due timer started finish.
		time.Sleep(maxResweeps * h.runs.resumeSweepDelay)
		synctest.Wait()
		if n := tries.Load(); n != 0 {
			t.Errorf("a stopped runtime made %d tries, want 0", n)
		}
	})
}

// After a restart the chat's return (the rehydrate sweep) and the restart pause's own heal both reach the run; the
// transition's read under the run's resume lock (Runs.transition) lets only the first write a resume.
func TestEngineRestart_ChatParentedRunGetsExactlyOneResume(t *testing.T) {
	t.Parallel()
	const id = "wf_1"
	h, br := agentRunOnChat(t, id, withHealBaseDelay(time.Millisecond))
	t.Cleanup(func() { shutdownHub(t, h) })
	h.runs.grantLease(t.Context(), id, "publish", parkChat)
	h.runs.recordParentSession(t.Context(), id, parkSession)
	br.mu.Lock()
	br.callResults[methodKiroWorkflowList] = kasRuns(t, map[string]any{"workflowId": id, "status": "paused", "parentSessionId": parkSession})
	br.mu.Unlock()
	br.setCallResult(methodKiroWorkflowInspect, inspectPaused(t, id, stalePauseReason))
	resumes := countResumes(t, br, id)

	heal := h.runs.healPaused(func(context.Context, marotte.ChatID, *marotte.RPCResponse) {})
	heal(t.Context(), parkChat, runNotif(methodWFPaused, map[string]any{"workflowId": id, "pauseReason": stalePauseReason}))
	h.runs.resumeInterruptedRuns(t.Context(), h.coord.turns.testLifecycle(parkChat), parkChat)

	awaitResumes(t, resumes, 1)
}

// mutationWindow holds a driving verb's write unsettled, as a held invoke or answer reply does.
func mutationWindow(t *testing.T, h *Runtime) *runMutation {
	t.Helper()
	leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1"})
	_, gen := h.engine.current()
	return h.runs.mutations.enter("wf_1", mutationDrive, gen)
}

func assertWindowHeld(t *testing.T, h *Runtime) {
	t.Helper()
	if h.engine.quiescent() {
		t.Error("quiescent with a driving write unsettled")
	}
	_, gen := h.engine.current()
	if set := h.snapshotInterrupted(gen, nil); !slices.Contains(set.runs, "wf_1") {
		t.Errorf("snapshot = %v, want the run whose write is unsettled", set.runs)
	}
	if st := h.engine.status(); !slices.ContainsFunc(st.Busy.Runs, func(r marotte.EngineBusyRun) bool { return r.WorkflowID == "wf_1" }) {
		t.Errorf("busy runs = %+v, want the run whose write is unsettled", st.Busy.Runs)
	}
}

func TestEngineRestart_InvokeReadBeforeRunStartBlocksQuiescenceAndIsResumed(t *testing.T) {
	t.Parallel()
	h, _, _ := restartFixture(t)
	m := mutationWindow(t, h)
	m.replied(&marotte.RPCResponse{}, nil, laneRef{session: newFakeBridge()}, 3)
	assertWindowHeld(t, h)
}

func TestEngineRestart_AnswerReadBeforeTurnStartBlocksQuiescenceAndIsResumed(t *testing.T) {
	t.Parallel()
	h, _, _ := restartFixture(t)
	mutationWindow(t, h)
	assertWindowHeld(t, h)
}

func TestEngineCrash_MutationWindowsAreInTheSnapshot(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	br.setCallResult(methodKiroWorkflowInspect, inspectPaused(t, "wf_1", stalePauseReason))
	br.setCallResult(methodKiroWorkflowList, pausedRunList("wf_1"))
	resumes := countResumes(t, br, "wf_1")
	leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1"})
	_, gen := h.engine.current()
	h.runs.mutations.enter("wf_1", mutationDrive, gen)
	fakeSourceOf(t, h).current().crash()
	waitReady(t, h.engine, 2)
	// The respawn resumes the snapshotted run once, and that resume claims one heal.
	awaitResumes(t, resumes, 1)
	if n := healsOf(h, "wf_1"); n != 1 {
		t.Fatalf("heals after one crash = %d, want exactly one resume", n)
	}
	for range maxAutoHeals - 1 {
		if _, ok := h.runs.claimHeal("wf_1"); !ok {
			t.Fatal("a heal inside the budget was refused")
		}
	}
	if _, ok := h.runs.claimHeal("wf_1"); ok {
		t.Error("a heal past the budget was granted: a run that dies in the same window would resume forever")
	}
}

func healsOf(h *Runtime, wf string) int {
	h.runs.mu.Lock()
	defer h.runs.mu.Unlock()
	return h.runs.bounds.heals[wf]
}

func TestEngineRestart_AnUnsettledPauseIsNotResumed(t *testing.T) {
	t.Parallel()
	h, _, _ := restartFixture(t)
	executingLease(t, h, "wf_1")
	_, gen := h.engine.current()
	h.runs.mutations.enter("wf_1", mutationStop, gen)
	if set := h.snapshotInterrupted(gen, nil); slices.Contains(set.runs, "wf_1") {
		t.Errorf("snapshot = %v, want a run with an unsettled pause left out", set.runs)
	}
}

// The exit hook snapshots on the read loop before any late frame is consumed.
func TestEngineExit_SnapshotIsTakenBeforeLateFrames(t *testing.T) {
	t.Parallel()
	h, _, _ := restartFixture(t)
	_, gen := h.engine.current()
	r := genRouter{r: h.router, gen: gen}
	r.Route(&bridge.FrameHead{Method: methodWFRunStart, WorkflowID: "wf_1"})
	h.engine.onExit(gen)
	r.Route(&bridge.FrameHead{Method: methodWFPaused, WorkflowID: "wf_1"})
	h.engine.mu.Lock()
	set := h.engine.pending[gen]
	h.engine.mu.Unlock()
	if !slices.Contains(set.runs, "wf_1") {
		t.Errorf("resume set = %v, want the run started before the exit", set.runs)
	}
}

// Restart now on a down engine wakes its respawn.
func TestEngineRestart_WakesADownEngine(t *testing.T) {
	t.Parallel()
	h, set, src := restartFixture(t)
	executingLease(t, h, "wf_1")
	pendRestart(t, h, set, 1024)
	h.ReconcileSessionSettings(t.Context())
	slept, woke := make(chan struct{}, 1), make(chan struct{}, 1)
	h.engine.sleep = func(ctx context.Context, _ time.Duration) bool {
		slept <- struct{}{}
		<-ctx.Done()
		woke <- struct{}{}
		return false
	}
	src.mu.Lock()
	src.startErr = errors.New("initialize failed")
	src.mu.Unlock()
	src.current().crash()
	select {
	case <-slept:
	case <-time.After(5 * time.Second):
		t.Fatal("Setup: the supervisor never backed off after the failed Start")
	}
	if !h.engine.restartPending() {
		t.Fatal("Setup: no reason is queued on the down engine")
	}

	rec := httptest.NewRecorder()
	h.handleEngineRestart(rec, httptest.NewRequest(http.MethodPost, "/api/engine/restart", nil))
	if rec.Code != http.StatusAccepted {
		t.Errorf("Restart now on a down engine = %d, want 202", rec.Code)
	}
	select {
	case <-woke:
	case <-time.After(5 * time.Second):
		t.Error("Restart now did not wake the backoff")
	}
	src.mu.Lock()
	src.startErr = nil
	src.mu.Unlock()
}

// The trust hook runs before each spawn with the trust that spawn applies, so environment.md is rendered for it before
// any session on it opens.
func TestEngineTrustHook_RunsBeforeEachSpawnWithItsTrust(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var calls []bool
	h, set := reopenFixture(t, WithEngineTrustHook(func(_ context.Context, untrusted bool) error {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, untrusted)
		return nil
	}))
	src := fakeSourceOf(t, h)
	writeSetting(t, set, settings.KeyWorkspaceTrust, settings.WorkspaceTrustUntrusted)
	// Nothing is busy, so the restart fires at once.
	h.ReconcileSessionSettings(t.Context())
	waitGenerations(t, src, 2)
	waitReady(t, h.engine, 2)
	mu.Lock()
	defer mu.Unlock()
	if want := []bool{false, true}; !slices.Equal(calls, want) {
		t.Errorf("trust hook calls = %v, want %v", calls, want)
	}
}

// A trust hook that fails (environment.md was not rendered for the spawn's trust) fails that start: no process starts
// on the old routing table, and the backoff respawn runs the hook again.
func TestEngineTrustHook_AFailureFailsTheStart(t *testing.T) {
	t.Parallel()
	var failing atomic.Bool
	failing.Store(true)
	renderFailed := errors.New("steering: write environment.md: no space left on device")
	h, set := reopenFixture(t, WithEngineTrustHook(func(_ context.Context, untrusted bool) error {
		if untrusted && failing.Load() {
			return renderFailed
		}
		return nil
	}))
	src := fakeSourceOf(t, h)
	writeSetting(t, set, settings.KeyWorkspaceTrust, settings.WorkspaceTrustUntrusted)
	h.ReconcileSessionSettings(t.Context())
	deadline := time.Now().Add(5 * time.Second)
	for h.engine.status().State != marotte.EngineDown {
		if time.Now().After(deadline) {
			t.Fatalf("engine state = %s, want down after the trust hook failed", h.engine.status().State)
		}
		time.Sleep(time.Millisecond)
	}
	if n := src.generations(); n != 1 {
		t.Errorf("generations = %d after the trust hook failed, want 1 (no process on the old file)", n)
	}
	h.engine.mu.Lock()
	startErr := h.engine.startErr
	h.engine.mu.Unlock()
	if !errors.Is(startErr, renderFailed) {
		t.Errorf("start error = %v, want the trust hook's", startErr)
	}
	failing.Store(false)
	waitGenerations(t, src, 2)
	waitReady(t, h.engine, 3)
}

// A stored value that is neither trusted nor untrusted, and settings nobody could read, say nothing of the person's
// choice, so no engine starts on the guess (errTrustUnknown).
func TestResolveEngine_MarksAnUnknownTrust(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		set  *settings.Store
		want bool
	}{
		"never chosen": {set: testsupport.Settings(t, `{}`)},
		"untrusted":    {set: testsupport.Settings(t, `{"workspace_trust":"untrusted"}`)},
		"neither":      {set: storedSecurity(t, map[string]any{settings.KeyWorkspaceTrust: "maybe"}), want: true},
		"not read":     {set: testsupport.UnreadSettings(t), want: true},
		"not confirmed": {
			set:  settings.Open(t.Context(), openFile{storetest.DB(t, settings.Parts...)}, settings.AgentDirs{}, settings.Past{HasData: true}),
			want: true,
		},
	} {
		h := reopenFixtureIn(t, tc.set, nil)
		if got := h.resolveEngine(t.Context(), "/fake/kiro-cli").trustUnknown; got != tc.want {
			t.Errorf("%s: trustUnknown = %v, want %v", name, got, tc.want)
		}
		if n := fakeSourceOf(t, h).generations(); (n == 0) != tc.want {
			t.Errorf("%s: %d engines started", name, n)
		}
	}
}

func TestEngine_StartsOnceThePersonConfirmed(t *testing.T) {
	t.Parallel()
	set := settings.Open(t.Context(), openFile{storetest.DB(t, settings.Parts...)}, settings.AgentDirs{}, settings.Past{HasData: true})
	h := reopenFixtureIn(t, set, nil)
	testsupport.Set(t, set, `{"workspace_trust":"untrusted"}`)
	h.SettingsWritten(t.Context(), []string{settings.KeyWorkspaceTrust})
	settleInflight(h.lifecycle)
	if n := fakeSourceOf(t, h).generations(); n != 0 || h.contentCollection(t.Context()).Enabled {
		t.Fatalf("before the confirmation: %d engines, content collection %v; want none and off", n, h.contentCollection(t.Context()).Enabled)
	}
	testsupport.Confirm(t, set)
	waitReady(t, h.engine, 1)
	h.engine.mu.Lock()
	untrusted := h.engine.untrusted
	h.engine.mu.Unlock()
	if !untrusted || !h.contentCollection(t.Context()).Enabled {
		t.Errorf("after it: untrusted %v, content collection %v; want what is set", untrusted, h.contentCollection(t.Context()).Enabled)
	}
	_, file := testsupport.CallSettings(t, set, true, http.MethodGet, "export", "", "")
	body := strings.Replace(string(mustJSON(t, file)), `"workspace_trust":"untrusted"`, `"workspace_trust":"trusted"`, 1)
	if status, answer := testsupport.CallSettings(t, set, true, http.MethodPost, "import", "", body); status != http.StatusOK || h.coord.turnsBlocked() != "nobody has confirmed the settings yet" {
		t.Errorf("import = %d %v; then a Bot is held by %q, want by the missing confirmation", status, answer, h.coord.turnsBlocked())
	}
	if !h.resolveEngine(t.Context(), "/fake/kiro-cli").trustUnknown {
		t.Error("an engine starts by the trust of the file before a person confirmed it")
	}
	testsupport.Confirm(t, set)
	if why := h.coord.turnsBlocked(); why == "nobody has confirmed the settings yet" {
		t.Errorf("after the second confirmation a Bot is held by %q", why)
	}
}

// openFile is a marotte.db that is open.
type openFile struct{ db *sqlitestore.DB }

func (f openFile) Read(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error {
	return f.db.Read(ctx, fn)
}

func (f openFile) Save(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error {
	return f.db.Save(ctx, fn)
}

func (openFile) Err() error { return nil }

func (f openFile) DB() (*sqlitestore.DB, error) { return f.db, nil }

// storedSecurity is a store that finds values in marotte.db which a PATCH would refuse now.
func storedSecurity(t *testing.T, values map[string]any) *settings.Store {
	t.Helper()
	db := storetest.DB(t, settings.Parts...)
	if err := db.Save(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `insert into settings_sections values('security', ?, 'tag', '', '', 'x', 1, null)`, string(mustJSON(t, values)))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return settings.Open(t.Context(), openFile{db}, settings.AgentDirs{}, settings.Past{})
}
