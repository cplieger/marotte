package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/marotte"
)

// enotdirErr is a kiro-cli verb error on a run whose state is no longer a folder.
func enotdirErr() *marotte.RPCError {
	return &marotte.RPCError{Code: -32603, Message: "ENOTDIR: not a directory, open '.../workflows/wf_1/workflow-state.json'"}
}

// shortDeleteWindow makes d's person's delete wait window for kiro-cli to let a run go, retrying every 20 ms.
func (d *diskRig) shortDeleteWindow(window time.Duration) {
	d.h.runs.deleteStopWindow, d.h.runs.deleteRetryBase = window, 20*time.Millisecond
}

// A finished run kiro-cli let go of is removed on disk at once, with no engine call and no settle wait: a failed
// run's cleanup stays pending for good, a completed one's settled.
func TestDeleteHeld_RemovesAFinishedRunOnDiskWithNoEngineCall(t *testing.T) {
	t.Parallel()
	for _, r := range []diskRun{
		{status: "failed", cleanup: "pending"},
		{status: "completed", cleanup: "settled", cleanupAfter: 50 * time.Millisecond},
	} {
		t.Run(r.status, func(t *testing.T) {
			t.Parallel()
			d := newDiskRig(t)
			r.id, r.parent, r.ended, r.steps = "wf_1", "sess_host", time.Now().Add(-time.Second), []string{"sess_s1"}
			d.write(t, r)
			start := time.Now()

			if err := d.h.runs.delete(t.Context(), "wf_1"); err != nil {
				t.Fatalf("delete = %v", err)
			}

			if !d.runRemoved(t, "wf_1") || d.stepExists(t, "sess_s1") {
				t.Error("the run or its step is still on disk")
			}
			if n := len(d.rig.of(methodKiroWorkflowDelete)) + len(d.rig.of(methodKiroWorkflowCancel)); n != 0 {
				t.Errorf("the delete sent %d engine stops, want none", n)
			}
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("the delete took %v, want no settle wait", took)
			}
		})
	}
}

// A run marotte already removed answers its delete with success and no engine call, though kiro-cli may still answer
// it from memory or with an error.
func TestDelete_ARemovedRunTearsDownWithNoEngineCall(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(8)})
	if _, err := d.h.sessionReaper.RemoveFinishedRun("wf_1", kirosession.AnyEnd, kirosession.RemoveOptions{ScanComplete: true}); err != nil {
		t.Fatalf("Setup: RemoveFinishedRun = %v", err)
	}
	d.rig.setAnswer(func(method string, _ map[string]any) (json.RawMessage, bool, error) {
		if method == methodKiroWorkflowDelete {
			return nil, true, enotdirErr()
		}
		return nil, false, nil
	})

	if err := d.h.runs.delete(t.Context(), "wf_1"); err != nil {
		t.Errorf("delete of a removed run = %v, want nil", err)
	}
	if n := len(d.rig.of(methodKiroWorkflowDelete)); n != 0 {
		t.Errorf("the delete sent %d workflow deletes, want none", n)
	}
}

// A run with no state on disk (moved away by hand) goes to kiro-cli's delete, which answers a gone run with success.
func TestDelete_ARunAbsentOnDiskSendsTheVerbAndTearsDown(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.h.runs.useLog(newRunLog(reaperConfig(d.sessions)))
	dir, err := d.h.runs.log.dir("wf_1")
	if err != nil {
		t.Fatal(err)
	}
	mkdirAll(t, dir)

	if err := d.h.runs.delete(t.Context(), "wf_1"); err != nil {
		t.Errorf("delete = %v, want nil", err)
	}
	if n := len(d.rig.of(methodKiroWorkflowDelete)); n != 1 {
		t.Errorf("the delete sent %d workflow deletes, want 1", n)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the run's log directory: stat = %v, want it torn down", err)
	}
}

// While the removal record names the run, an inspect error from kiro-cli reads as gone: the run's GET and its
// controls answer the 404 the page shows as deleted.
func TestRunGet_ARemovedRunAnswers404(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(8)})
	if _, err := d.h.sessionReaper.RemoveFinishedRun("wf_1", kirosession.AnyEnd, kirosession.RemoveOptions{ScanComplete: true}); err != nil {
		t.Fatalf("Setup: RemoveFinishedRun = %v", err)
	}
	d.rig.setAnswer(func(method string, _ map[string]any) (json.RawMessage, bool, error) {
		if method == methodKiroWorkflowInspect {
			return nil, true, enotdirErr()
		}
		return nil, false, nil
	})

	rec := httptest.NewRecorder()
	d.h.runRoutes.handleRun(rec, runReq("wf_1"))
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /api/runs/wf_1 = %d, want 404", rec.Code)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/runs/wf_1/controls", nil)
	req.SetPathValue("id", "wf_1")
	rec = httptest.NewRecorder()
	d.h.runRoutes.handleControls(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /api/runs/wf_1/controls = %d, want 404", rec.Code)
	}
}

// kiro-cli answers inspect from memory for a run it loaded before the removal, so a removed run reads as gone even
// when the engine still answers it.
func TestRunGet_ARemovedRunTheEngineStillHoldsAnswers404(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(8)})
	if _, err := d.h.sessionReaper.RemoveFinishedRun("wf_1", kirosession.AnyEnd, kirosession.RemoveOptions{ScanComplete: true}); err != nil {
		t.Fatalf("Setup: RemoveFinishedRun = %v", err)
	}
	d.rig.setAnswer(func(method string, _ map[string]any) (json.RawMessage, bool, error) {
		if method == methodKiroWorkflowInspect {
			return inspectOf("wf_1", marotte.RunStatusCompleted, daysAgo(8)), true, nil
		}
		return nil, false, nil
	})

	rec := httptest.NewRecorder()
	d.h.runRoutes.handleRun(rec, runReq("wf_1"))

	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /api/runs/wf_1 = %d, want 404", rec.Code)
	}
}

// A live run is cancelled, then removed once kiro-cli settles its checkpoint cleanup; the engine's delete is never
// sent.
func TestDeleteHeld_CancelsALiveRunThenRemovesIt(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.shortDeleteWindow(5 * time.Second)
	d.write(t, diskRun{id: "wf_1", status: "running", parent: "sess_host", ended: time.Now(), steps: []string{"sess_s1"}})
	var settledAt atomic.Int64
	var cancels atomic.Int32
	d.rig.setOnCall(func(method string, _ map[string]any) {
		if method != methodKiroWorkflowCancel || cancels.Add(1) > 1 {
			return
		}
		// kiro-cli's cancel: the terminal write, the pending cleanup, then its settlement 300 ms later.
		d.write(t, diskRun{
			id: "wf_1", status: "aborted", stopInitiator: "user", parent: "sess_host", ended: time.Now(),
			steps: []string{"sess_s1"}, cleanup: "pending",
		})
		time.AfterFunc(300*time.Millisecond, func() {
			p := filepath.Join(d.runDir("wf_1"), "checkpoint-cleanup.json")
			_ = os.WriteFile(p, []byte(`{"version":1,"workflowId":"wf_1","cleanup":{"phase":"settled"}}`), 0o600)
			settledAt.Store(time.Now().UnixNano())
		})
	})

	err := d.h.runs.delete(t.Context(), "wf_1")
	done := time.Now()

	if err != nil {
		t.Fatalf("delete = %v", err)
	}
	if !d.runRemoved(t, "wf_1") || d.stepExists(t, "sess_s1") {
		t.Error("the run or its step is still on disk")
	}
	if at := settledAt.Load(); at == 0 || done.UnixNano() < at {
		t.Error("the delete returned before kiro-cli settled the run's cleanup")
	}
	if cancels.Load() == 0 {
		t.Error("no cancel was sent")
	}
	if n := len(d.rig.of(methodKiroWorkflowDelete)); n != 0 {
		t.Errorf("%d workflow deletes sent, want none", n)
	}
}

// A completed run whose cleanup never settles is removed at the stop window's end, with the INFO that says so, and
// no engine delete. Serial: it captures the process log.
func TestDeleteHeld_RemovesAnUnsettledRunAtTheWindowsEnd(t *testing.T) {
	rec := capture.Default(t)
	d := newDiskRig(t)
	d.shortDeleteWindow(200 * time.Millisecond)
	d.write(t, diskRun{
		id: "wf_1", status: "completed", parent: "sess_host", ended: time.Now().Add(-time.Second),
		steps: []string{"sess_s1"}, cleanup: "pending",
	})
	start := time.Now()

	if err := d.h.runs.delete(t.Context(), "wf_1"); err != nil {
		t.Fatalf("delete = %v", err)
	}

	if !d.runRemoved(t, "wf_1") || d.stepExists(t, "sess_s1") {
		t.Error("the run or its step is still on disk")
	}
	if took := time.Since(start); took < 200*time.Millisecond {
		t.Errorf("removed after %v, before the 200ms window", took)
	}
	if !rec.Contains("run delete: the engine never settled this run's checkpoint cleanup") {
		t.Errorf("no INFO naming the unsettled cleanup; messages: %v", rec.Messages())
	}
	if n := len(d.rig.of(methodKiroWorkflowDelete)); n != 0 {
		t.Errorf("%d workflow deletes sent, want none", n)
	}
}

// The chat that holds step sess_s1 is unreadable during the delete: the run is removed and no step moves. A Settle
// with that chat still unread moves nothing; once it reads, sess_s1 survives and the other step goes.
// Serial: it captures the process log.
func TestDeleteHeld_IncompleteOwnerScanLeavesTheSteps(t *testing.T) {
	rec := capture.Default(t)
	d := newDiskRig(t)
	d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(1), steps: []string{"sess_s1", "sess_s2"}})
	cs := d.h.chatStore.(*testChatStore)
	cs.seed(t, "c-held", func(c *marotte.Chat) { c.RecordSession("sess_s1") })
	cs.ownerScan = func(_ context.Context, s chat.OwnerScan) chat.OwnerScan {
		delete(s.Owners, "sess_s1")
		delete(s.Read, "c-held")
		s.Skipped, s.Complete = append(s.Skipped, "c-held"), false
		return s
	}

	if err := d.h.runs.delete(t.Context(), "wf_1"); err != nil {
		t.Fatalf("delete = %v", err)
	}

	if !d.runRemoved(t, "wf_1") || !d.stepExists(t, "sess_s1") || !d.stepExists(t, "sess_s2") {
		t.Fatalf("run removed %v, sess_s1 %v, sess_s2 %v: want the run gone and both steps kept",
			d.runRemoved(t, "wf_1"), d.stepExists(t, "sess_s1"), d.stepExists(t, "sess_s2"))
	}
	if !rec.Contains("run delete: the chat list could not all be read; the run is removed and its step logs wait for a complete read") {
		t.Errorf("no WARN naming the deferred steps; messages: %v", rec.Messages())
	}
	if _, err := d.h.runs.store.Settle(); err != nil {
		t.Fatalf("Settle() with the chat unread = %v", err)
	}
	if !d.stepExists(t, "sess_s1") || !d.stepExists(t, "sess_s2") {
		t.Fatal("a Settle that could not read every chat moved a step")
	}

	cs.ownerScan = nil
	if _, err := d.h.runs.store.Settle(); err != nil {
		t.Fatalf("Settle() with every chat read = %v", err)
	}
	if !d.stepExists(t, "sess_s1") || d.stepExists(t, "sess_s2") {
		t.Errorf("sess_s1 %v, sess_s2 %v: want the held step kept and the other removed",
			d.stepExists(t, "sess_s1"), d.stepExists(t, "sess_s2"))
	}
}

// A run whose cancel does not end it within the stop window gets the engine's delete, once.
func TestDeleteHeld_SendsTheVerbOnlyWhenTheCancelDoesNotEndTheRun(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.shortDeleteWindow(200 * time.Millisecond)
	d.write(t, diskRun{id: "wf_1", status: "running", parent: "sess_host", ended: time.Now()})
	start := time.Now()
	var verbAt time.Time
	d.rig.setOnCall(func(method string, _ map[string]any) {
		if method == methodKiroWorkflowDelete {
			verbAt = time.Now()
		}
	})

	if err := d.h.runs.delete(t.Context(), "wf_1"); err != nil {
		t.Fatalf("delete = %v", err)
	}

	if n := len(d.rig.of(methodKiroWorkflowDelete)); n != 1 {
		t.Fatalf("%d workflow deletes sent, want 1", n)
	}
	if verbAt.Sub(start) < 200*time.Millisecond {
		t.Errorf("the engine's delete went out %v after the delete began, before the window", verbAt.Sub(start))
	}
	if len(d.rig.of(methodKiroWorkflowCancel)) == 0 {
		t.Error("no cancel went out before the engine's delete")
	}
}

// A tab close's stop has already spent its window's cancels, so its delete of a still-live run goes straight to the
// engine's delete.
func TestDeleteStoppedRun_GoesStraightToTheVerb(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.write(t, diskRun{id: "wf_1", status: "running", parent: "sess_host", ended: time.Now()})

	d.h.runs.deleteStoppedRun(t.Context(), &runStopJob{workflowID: "wf_1", hold: &stopHold{left: 1}, chatID: "c1"})

	if n := len(d.rig.of(methodKiroWorkflowDelete)); n != 1 {
		t.Errorf("%d workflow deletes sent, want 1", n)
	}
	if n := len(d.rig.of(methodKiroWorkflowCancel)); n != 0 {
		t.Errorf("%d cancels sent, want none", n)
	}
}

// While retention removes a run, a retry is refused and sends no verb.
func TestPurgeFinishedRuns_ARetryDuringTheRemovalIsRefused(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.write(t, diskRun{id: "wf_1", status: "failed", parent: "sess_host", ended: daysAgo(8)})
	var retryErr error
	d.hook(func(id string, _ *kirosession.RemoveOptions) {
		_, retryErr = d.h.runs.retry(t.Context(), id, failedAffordance(d.h, id), d.h.runs.retrySends.at(id))
	})

	d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention)

	if code, _, _ := command.StatusOf(retryErr); code != http.StatusConflict {
		t.Errorf("retry during the removal = %v, want a 409 refusal", retryErr)
	}
	if n := len(d.rig.of(methodKiroWorkflowRetry)); n != 0 {
		t.Errorf("%d retry verbs sent, want none", n)
	}
	if !d.runRemoved(t, "wf_1") {
		t.Error("the run was kept, want it removed")
	}
}
