package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
)

// setStopTiming shortens the stop's window and backoff for one test.
func setStopTiming(t *testing.T, window, first time.Duration) {
	t.Helper()
	w, f, m := runStopWindow, runStopFirstRetry, runStopMaxRetry
	runStopWindow, runStopFirstRetry, runStopMaxRetry = window, first, first
	t.Cleanup(func() { runStopWindow, runStopFirstRetry, runStopMaxRetry = w, f, m })
}

// newStopRig is a hub whose chat c1 holds sess_owner and launched wf_1, running, leased by its run_start. Inspect answers wf_1 running until the test changes it. No chat has a tab. The hub shuts down before
// setStopTiming's restore, so no stop step reads the timing vars as they are put back.
func newStopRig(t *testing.T) (*Runtime, *fakeBridge) {
	t.Helper()
	h, cs, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	h.coord.chatHasTab = func(marotte.ChatID) bool { return false }
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowList: kasRuns(t, map[string]any{
			"workflowId": "wf_1", "name": "r", "status": "running", "parentSessionId": "sess_owner",
		}),
		methodKiroWorkflowCancel:  json.RawMessage(`{}`),
		methodKiroWorkflowDelete:  json.RawMessage(`{}`),
		methodKiroWorkflowInspect: inspectReply(t, "wf_1", marotte.RunStatusRunning, ""),
	}
	cs.seed(t, "c1", func(c *marotte.Chat) { c.RecordSession("sess_owner") })
	h.insertBridgeNow("c1", testBridge(br, bridgeReady))
	h.runs.observeStart(t.Context(), "", runNotif(methodWFRunStart, map[string]any{
		"workflowId": "wf_1", "workflowName": "r", "parentSessionId": "sess_owner",
	}))
	if l, _ := h.runs.lease("wf_1"); l.ChatID != "c1" {
		t.Fatalf("Setup: the run's start leased it to %q, want c1", l.ChatID)
	}
	return h, br
}

// TestStopChatRuns_ReadsTheRunInventoryOnce pins one `workflow/list` for a tab close, not N+1. The bridge is inserted
// so openBridge's rehydrate hook does not read the inventory.
func TestStopChatRuns_ReadsTheRunInventoryOnce(t *testing.T) {
	setStopTiming(t, time.Hour, time.Hour)
	h, cs, br := newTestHub(t)
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowList: kasRuns(t,
			map[string]any{"workflowId": "wf_1", "name": "publish", "status": "running", "parentSessionId": "sess_owner"},
			map[string]any{"workflowId": "wf_2", "name": "publish", "status": "paused", "parentSessionId": "sess_owner"},
		),
		methodKiroWorkflowCancel:  json.RawMessage(`{}`),
		methodKiroWorkflowInspect: inspectReply(t, "wf_other", "running", ""),
	}
	cs.seed(t, "c1", func(c *marotte.Chat) { c.RecordSession("sess_owner") })
	h.insertBridgeNow("c1", testBridge(br, bridgeReady))
	leased(t, h.runs, "wf_1")
	leased(t, h.runs, "wf_2")

	h.runs.stopChatRuns(t.Context(), "c1")

	if got := br.callCount(methodKiroWorkflowCancel); got != 2 {
		t.Errorf("the cancel went out %d times for 2 live runs, want 2", got)
	}
	if got := br.callCount(methodKiroWorkflowList); got != 1 {
		t.Errorf("`workflow/list` went out %d times to stop 2 runs, want 1", got)
	}
}

func TestStopChatRuns_AnotherChatsRunGoesOn(t *testing.T) {
	setStopTiming(t, time.Hour, time.Hour)
	h, br := newStopRig(t)
	h.chatStore.(*testChatStore).seed(t, "c2", func(c *marotte.Chat) { c.RecordSession("sess_other") })

	h.runs.stopChatRuns(t.Context(), "c2")

	if n := br.callCount(methodKiroWorkflowCancel); n != 0 {
		t.Errorf("closing c2 sent %d cancels, want none for the run c1 launched", n)
	}
}

// A close whose run list goes unanswered still stops the runs the chat launched that the run state KAS keeps on disk
// shows live, not only the runs marotte leases: an unanswered list is not a chat that launched nothing.
func TestStopChatRuns_AnUnansweredRunListStopsTheLiveRunsKASKeepsOnDisk(t *testing.T) {
	setStopTiming(t, time.Hour, time.Hour)
	sessionsDir := testSessionsDir(t)
	writeKASRunState(t, sessionsDir, "wf_disk", marotte.RunStatusRunning, "sess_owner")
	writeKASRunState(t, sessionsDir, "wf_done", marotte.RunStatusCompleted, "sess_owner")
	writeKASRunState(t, sessionsDir, "wf_foreign", marotte.RunStatusRunning, "sess_x")
	h, cs, br := newTestHub(t, WithSessionReaper(diskReaper(t, sessionsDir, testReaperWorkDir)))
	t.Cleanup(func() { shutdownHub(t, h) })
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowCancel:  json.RawMessage(`{}`),
		methodKiroWorkflowInspect: inspectReply(t, "wf_other", "running", ""),
	}
	br.callErrs = map[string]error{methodKiroWorkflowList: errListUnanswered}
	cs.seed(t, "c1", func(c *marotte.Chat) { c.RecordSession("sess_owner") })
	h.insertBridgeNow("c1", testBridge(br, bridgeReady))

	h.runs.stopChatRuns(t.Context(), "c1")

	if got := br.callCount(methodKiroWorkflowCancel); got != 1 {
		t.Fatalf("the cancel went out %d times, want once, for the one live run the chat launched", got)
	}
	if got := br.paramsFor(methodKiroWorkflowCancel)[keyWorkflowID]; got != "wf_disk" {
		t.Errorf("the cancel named %v, want wf_disk", got)
	}
}

// The first cancel rides the launching chat's resident session, before the close tears it down, so the run's
// lifecycle frames land on the lane they are routed to.
func TestStopChatRuns_TheFirstCancelRidesTheChatsResidentSession(t *testing.T) {
	setStopTiming(t, time.Hour, time.Hour)
	rec := &doorRecorder{results: map[string]json.RawMessage{
		methodKiroWorkflowList:    agentRunList(t, "running"),
		methodKiroWorkflowCancel:  json.RawMessage(`{}`),
		methodKiroWorkflowInspect: inspectReply(t, "wf_other", "running", ""),
	}}
	cs := newTestChatStore(t)
	lane, _ := rec.factory().(*fakeBridge)
	h := newRuntimeOn(t.Context(), "/tmp/work", fakeEngineOf(rec.factory, lane), cs)
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })
	owner, ok := rec.factory().(*fakeBridge)
	if !ok {
		t.Fatal("Setup: the recorder handed back something other than a fake")
	}
	owner.sessionID = "sess_owner"
	cs.seed(t, "c1", func(c *marotte.Chat) { c.RecordSession("sess_owner") })
	h.insertBridgeNow("c1", testBridge(owner, bridgeReady))
	leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1", ChatID: "c1", ParentSessionID: "sess_owner"})

	h.runs.stopChatRuns(t.Context(), "c1")

	if !slices.Contains(owner.callLog(), methodKiroWorkflowCancel) {
		t.Error("the cancel did not ride the launching chat's resident session")
	}
	if fakes, calls := rec.sawCall(methodKiroWorkflowCancel); fakes != 1 || calls != 1 {
		t.Errorf("the cancel reached %d lane(s) in %d call(s), want exactly 1 and 1", fakes, calls)
	}
}

// A cancel the run reads back terminal is the stop confirmed: nothing is deleted.
func TestStopChatRuns_ACancelReadBackTerminalEndsTheStop(t *testing.T) {
	setStopTiming(t, time.Hour, 10*time.Millisecond)
	logs := captureLogs(t)
	h, br := newStopRig(t)

	h.runs.stopChatRuns(t.Context(), "c1")

	if br.callCount(methodKiroWorkflowCancel) == 0 {
		t.Fatal("no cancel went out for the closed chat's run")
	}
	br.setCallResult(methodKiroWorkflowInspect, inspectReply(t, "wf_1", marotte.RunStatusCancelled, ""))
	waitUntil(t, "the confirmed stop", func() bool { return strings.Contains(logs.String(), "close: stopped a run the closed chat launched") })
	if br.callCount(methodKiroWorkflowDelete) != 0 {
		t.Error("a run whose cancel was confirmed was deleted")
	}
}

// A cancel that never takes falls back to the delete once the window is spent.
func TestStopChatRuns_ARefusedCancelFallsBackToDeleteAfterTheWindow(t *testing.T) {
	const window = 150 * time.Millisecond
	setStopTiming(t, window, 20*time.Millisecond)
	h, br := newStopRig(t)
	br.setCallErr(methodKiroWorkflowCancel, errors.New("owner pid 979344 is live"))

	start := time.Now()
	h.runs.stopChatRuns(t.Context(), "c1")

	waitForCall(t, br, methodKiroWorkflowDelete)
	if waited := time.Since(start); waited < window {
		t.Errorf("the delete went out %v after the close, before the %v window", waited, window)
	}
	if n := br.callCount(methodKiroWorkflowCancel); n < 2 {
		t.Errorf("the cancel went out %d times in the window, want it retried", n)
	}
}

// A close no person made (an API caller's) stops nothing: the runs go on.
func TestCloseChatState_WithoutAPersonStopsNothing(t *testing.T) {
	setStopTiming(t, time.Hour, time.Hour)
	h, br := newStopRig(t)

	h.CloseChatState(t.Context(), "c1", false)

	if n := br.callCount(methodKiroWorkflowCancel) + br.callCount(methodKiroWorkflowDelete); n != 0 {
		t.Errorf("a close no person made sent %d run stops, want 0", n)
	}
}

// A person's verb on a run none of whose launching chats has an open tab is refused: a person's close stopped it.
func TestReportingChat_RefusesARunWhoseLaunchingChatIsClosed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		launcher string
		reason   string
	}{
		{name: "closed_launcher", launcher: "c-closed", reason: "run_chat_closed"},
		{name: "open_launcher", launcher: "c-open"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, _, _ := newTestHub(t)
			h.coord.chatHasTab = func(id marotte.ChatID) bool { return id == "c-open" }
			leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1", ChatID: tc.launcher})

			err := h.runs.reportingChat(t.Context(), "wf_1", func() (string, error) { return "", nil })

			if _, reason, _ := command.StatusOf(err); reason != tc.reason {
				t.Errorf("reportingChat = %v reason %q, want reason %q", err, reason, tc.reason)
			}
		})
	}
}

// A leased run KAS already lists as terminal is not stopped: no cancel, no delete. A list
// that cannot be read, and a status that is not terminal (empty, or one KAS's enum lacks), still stop it.
func TestStopChatRuns_ALeasedRunListedFinishedIsNotStopped(t *testing.T) {
	cases := []struct {
		name    string
		list    func(t *testing.T, br *fakeBridge)
		stopped bool
	}{
		{name: "listed_completed", list: func(t *testing.T, br *fakeBridge) {
			br.setCallResult(methodKiroWorkflowList, kasRuns(t, map[string]any{
				"workflowId": "wf_1", "name": "r", "status": "completed", "parentSessionId": "sess_owner",
			}))
		}},
		{name: "list_unreadable", stopped: true, list: func(t *testing.T, br *fakeBridge) {
			br.setCallErr(methodKiroWorkflowList, errors.New("kas gone"))
		}},
		{name: "listed_status_empty", stopped: true, list: func(t *testing.T, br *fakeBridge) {
			br.setCallResult(methodKiroWorkflowList, kasRuns(t, map[string]any{
				"workflowId": "wf_1", "name": "r", "status": "", "parentSessionId": "sess_owner",
			}))
		}},
		{name: "listed_status_unknown", stopped: true, list: func(t *testing.T, br *fakeBridge) {
			br.setCallResult(methodKiroWorkflowList, kasRuns(t, map[string]any{
				"workflowId": "wf_1", "name": "r", "status": "queued", "parentSessionId": "sess_owner",
			}))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const window = 80 * time.Millisecond
			setStopTiming(t, window, 10*time.Millisecond)
			synctest.Test(t, func(t *testing.T) {
				h, br := newStopRig(t)
				tc.list(t, br)

				h.runs.stopChatRuns(t.Context(), "c1")
				time.Sleep(2 * window)
				synctest.Wait()

				stops := br.callCount(methodKiroWorkflowCancel) + br.callCount(methodKiroWorkflowDelete)
				if tc.stopped {
					if br.callCount(methodKiroWorkflowDelete) == 0 {
						t.Errorf("the leased run got no delete fallback after the %v window", window)
					}
					return
				}
				if stops != 0 {
					t.Errorf("a leased run KAS lists as completed got %d stops, want 0", stops)
				}
			})
		})
	}
}

// A close whose chat record cannot be read stops the runs whose leases name the chat: here the ctx of a nested
// close whose budget is spent, so the first cancel fails and the lifetime's retry sends it.
func TestStopChatRuns_AnUnreadableRecordStopsTheLeasedRuns(t *testing.T) {
	setStopTiming(t, time.Hour, 10*time.Millisecond)
	logs := captureLogs(t)
	h, br := newStopRig(t)
	leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1", ChatID: "c1"})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	h.runs.stopChatRuns(ctx, "c1")

	waitForCall(t, br, methodKiroWorkflowCancel)
	if want := "close: the chat could not be read; stopping only the runs its leases name"; !strings.Contains(logs.String(), want) {
		t.Errorf("the unreadable record was not reported; want %q in %s", want, logs.String())
	}
}

// A chat reopened inside the stop window drops the stop: no further cancel and no delete.
// In a bubble, so the reopen lands before the first retry however late the test goroutine runs.
func TestStopChatRuns_AReopenedChatDropsTheStop(t *testing.T) {
	const window = 150 * time.Millisecond
	setStopTiming(t, window, 40*time.Millisecond)
	logs := captureLogs(t)
	synctest.Test(t, func(t *testing.T) {
		h, br := newStopRig(t)
		var reopened atomic.Bool
		h.coord.chatHasTab = func(marotte.ChatID) bool { return reopened.Load() }
		br.setCallErr(methodKiroWorkflowCancel, errors.New("owner pid 979344 is live"))

		h.runs.stopChatRuns(t.Context(), "c1")
		reopened.Store(true)
		time.Sleep(2 * window)
		synctest.Wait()

		if !strings.Contains(logs.String(), "its run's stop is dropped") {
			t.Errorf("no dropped stop for the reopened chat\nlogs: %s", logs.String())
		}
		if n := br.callCount(methodKiroWorkflowDelete); n != 0 {
			t.Errorf("a reopened chat's run was deleted %d times", n)
		}
		if n := br.callCount(methodKiroWorkflowCancel); n != 1 {
			t.Errorf("the cancel went out %d times after the chat was reopened, want only the close's first", n)
		}
	})
}

// An inspect whose pauseDetail drifted in type still reads a terminal status as the stop confirmed.
func TestRunReadTerminal_KeepsTheStatusWhenAFieldDrifts(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	const drifted = `{"workflowId":"wf_1","state":{"workflowId":"wf_1","pauseDetail":"transient-error","status":"cancelled"}}`
	br.setCallResult(methodKiroWorkflowInspect, json.RawMessage(drifted))

	if !h.runs.runReadTerminal(t.Context(), "wf_1") {
		t.Error("a cancelled run whose pauseDetail is a string was read as not terminal")
	}
}

// A leased run KAS's complete search no longer finds is stopped: no delete and no ERROR.
func TestStopChatRuns_ALeasedRunKASNoLongerKnowsIsStopped(t *testing.T) {
	const window = 80 * time.Millisecond
	setStopTiming(t, window, 10*time.Millisecond)
	logs := captureLogs(t)
	synctest.Test(t, func(t *testing.T) {
		h, br := newStopRig(t)
		br.setCallResult(methodKiroWorkflowList, kasRuns(t))
		br.setCallErr(methodKiroWorkflowInspect, workflowNotFoundErr())

		h.runs.stopChatRuns(t.Context(), "c1")
		time.Sleep(2 * window)
		synctest.Wait()

		if n := br.callCount(methodKiroWorkflowDelete); n != 0 {
			t.Errorf("a run KAS no longer knows was deleted %d times", n)
		}
		if strings.Contains(logs.String(), "could not be stopped") {
			t.Errorf("a run KAS no longer knows was reported unstoppable: %s", logs.String())
		}
	})
}
