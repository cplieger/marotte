package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
	"github.com/cplieger/marotte/internal/translate"
)

// enotdirErr is a kiro-cli verb error on a run whose state is no longer a folder.
func enotdirErr() *marotte.RPCError {
	return &marotte.RPCError{Code: -32603, Message: "ENOTDIR: not a directory, open '.../workflows/wf_1/workflow-state.json'"}
}

// shortDeleteWindow makes d's person's delete wait window for kiro-cli to let a run go, retrying every 20 ms.
func (d *diskRig) shortDeleteWindow(window time.Duration) {
	d.h.runs.deleteStopWindow, d.h.runs.deleteRetryBase = window, 20*time.Millisecond
}

// A finished run kiro-cli let go of is removed on disk at once, with no engine call.
func TestDeleteHeld_RemovesAFinishedRunOnDiskWithNoEngineCall(t *testing.T) {
	t.Parallel()
	for _, r := range []diskRun{{status: "failed"}, {status: "completed"}} {
		t.Run(r.status, func(t *testing.T) {
			t.Parallel()
			d := newDiskRig(t)
			r.id, r.parent, r.ended, r.steps = "wf_1", "sess_host", time.Now().Add(-3*time.Second), []string{"sess_s1"}
			d.write(t, r)
			start := time.Now()

			if err := d.h.runs.delete(t.Context(), "wf_1"); err != nil {
				t.Fatalf("delete = %v", err)
			}

			d.laterPass(t)
			if !d.runRemoved(t, "wf_1") || d.stepExists(t, "sess_s1") {
				t.Error("the run or its step is still on disk")
			}
			if n := len(d.rig.of(methodKiroWorkflowDelete)) + len(d.rig.of(methodKiroWorkflowCancel)); n != 0 {
				t.Errorf("the delete sent %d engine stops, want none", n)
			}
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("the delete took %v, want no wait", took)
			}
		})
	}
}

// A run with no state on disk (moved away by hand) goes to kiro-cli's delete, which answers a gone run with success.
func TestDelete_ARunAbsentOnDiskSendsTheVerbAndTearsDown(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	db := testsupport.ChatDB(t, t.TempDir())
	d.h.runs.useLog(newRunLog(db))
	plantOldRunLog(t, db, "wf_1", daysAgo(1).UnixMilli())

	if err := d.h.runs.delete(t.Context(), "wf_1"); err != nil {
		t.Errorf("delete = %v, want nil", err)
	}
	if n := len(d.rig.of(methodKiroWorkflowDelete)); n != 1 {
		t.Errorf("the delete sent %d workflow deletes, want 1", n)
	}
	if logs := runLogIDs(t, db); len(logs) != 0 {
		t.Errorf("run logs after the delete = %v, want none", logs)
	}
}

// Once marotte removed the run, an inspect error from kiro-cli reads as gone: the run's GET and its controls answer the
// 404 the page shows as deleted.
func TestRunGet_ARemovedRunAnswers404(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(8)})
	if _, err := d.h.sessionReaper.Remove("wf_1", kirosession.RemoveOptions{}); err != nil {
		t.Fatalf("Setup: Remove = %v", err)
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
	if _, err := d.h.sessionReaper.Remove("wf_1", kirosession.RemoveOptions{}); err != nil {
		t.Fatalf("Setup: Remove = %v", err)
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

// A live run is cancelled, then removed once kiro-cli had its two seconds after the end (kirosession's justEnded); the
// engine's delete is never sent.
func TestDeleteHeld_CancelsALiveRunThenRemovesIt(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.shortDeleteWindow(5 * time.Second)
	d.write(t, diskRun{id: "wf_1", status: "running", parent: "sess_host", ended: time.Now(), steps: []string{"sess_s1"}})
	var ended atomic.Int64
	var cancels atomic.Int32
	d.rig.setOnCall(func(method string, _ map[string]any) {
		if method != methodKiroWorkflowCancel || cancels.Add(1) > 1 {
			return
		}
		at := time.Now()
		d.write(t, diskRun{id: "wf_1", status: "aborted", parent: "sess_host", ended: at, steps: []string{"sess_s1"}})
		ended.Store(at.UnixNano())
	})

	err := d.h.runs.delete(t.Context(), "wf_1")
	done := time.Now()

	if err != nil {
		t.Fatalf("delete = %v", err)
	}
	d.laterPass(t)
	if !d.runRemoved(t, "wf_1") || d.stepExists(t, "sess_s1") {
		t.Error("the run or its step is still on disk")
	}
	if at := ended.Load(); at == 0 || time.Duration(done.UnixNano()-at) < 2*time.Second {
		t.Errorf("the run went %v after its end, want kiro-cli left alone with it for two seconds", time.Duration(done.UnixNano()-at))
	}
	if cancels.Load() == 0 {
		t.Error("no cancel was sent")
	}
	if n := len(d.rig.of(methodKiroWorkflowDelete)); n != 0 {
		t.Errorf("%d workflow deletes sent, want none", n)
	}
}

// The chat that holds step sess_s1 is unreadable during the delete: the run is removed and its steps wait. A retention
// pass with that chat still unread takes nothing; once it reads, sess_s1 survives and the other step goes.
func TestDeleteHeld_IncompleteOwnerScanLeavesTheSteps(t *testing.T) {
	t.Parallel()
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
	d.laterPass(t)
	if !d.stepExists(t, "sess_s1") || !d.stepExists(t, "sess_s2") {
		t.Fatal("a pass that could not read every chat took a step")
	}

	cs.ownerScan = nil
	d.laterPass(t)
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

// kiro-cli has not shown yet that it took marotte's retry, and would write the run back after a removal on disk. So the
// delete is kiro-cli's own.
func TestDelete_ARunWhoseRetryIsUnansweredGoesToTheEngine(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.write(t, diskRun{id: "wf_1", status: "failed", parent: "sess_host", ended: daysAgo(1)})
	d.h.runs.retries.mark("wf_1", time.Now())

	if err := d.h.runs.delete(t.Context(), "wf_1"); err != nil {
		t.Errorf("delete = %v", err)
	}

	if n := len(d.rig.of(methodKiroWorkflowDelete)); n != 1 {
		t.Errorf("%d workflow deletes sent, want 1", n)
	}
	if d.runRemoved(t, "wf_1") {
		t.Error("the run was moved on disk while kiro-cli may be loading it")
	}
}

// Another program's retry holds the finished run when the delete looks first, and runs it a moment later: then it is
// cancelled, once.
func TestDelete_ARunThatIsRetriedMeanwhileIsCancelled(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.shortDeleteWindow(5 * time.Second)
	d.write(t, diskRun{id: "wf_1", status: "failed", parent: "sess_host", ended: daysAgo(1)})
	claim := filepath.Join(d.runDir("wf_1"), "run.claim")
	writeTestFile(t, claim, "{}")
	looks := 0
	d.hook(func(string, *kirosession.RemoveOptions) {
		if looks++; looks == 2 {
			d.write(t, diskRun{id: "wf_1", status: "running", parent: "sess_host", ended: time.Now()})
			_ = os.Remove(claim)
		}
	})
	d.rig.setOnCall(func(method string, _ map[string]any) {
		if method == methodKiroWorkflowCancel {
			d.write(t, diskRun{id: "wf_1", status: "aborted", parent: "sess_host", ended: time.Now().Add(-3 * time.Second)})
		}
	})

	if err := d.h.runs.delete(t.Context(), "wf_1"); err != nil || !d.runRemoved(t, "wf_1") {
		t.Errorf("delete = %v, run gone %v; want it cancelled and gone", err, d.runRemoved(t, "wf_1"))
	}
	if n := len(d.rig.of(methodKiroWorkflowCancel)); n != 1 {
		t.Errorf("%d cancels sent, want 1", n)
	}
}

// marotte's own record of a removed run stays as long as its steps: kiro-cli may write the run back until then.
func TestDelete_TheRunsLogGoesWithItsSteps(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	db := testsupport.ChatDB(t, t.TempDir())
	d.h.runs.useLog(newRunLog(db))
	d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(1), steps: []string{"sess_s1"}})
	plantOldRunLog(t, db, "wf_1", daysAgo(1).UnixMilli())

	if err := d.h.runs.delete(t.Context(), "wf_1"); err != nil {
		t.Fatalf("delete = %v", err)
	}
	d.h.SweepOrphanRunLogs(t.Context(), RunRetention{Enabled: true})
	if logs := runLogIDs(t, db); !slices.Equal(logs, []string{"wf_1"}) {
		t.Errorf("run logs after the delete = %v, want wf_1's there while the steps rest", logs)
	}

	d.laterPass(t)
	if logs := runLogIDs(t, db); len(logs) != 0 {
		t.Errorf("run logs after the rest = %v, want wf_1's gone with the steps", logs)
	}
}

// kiro-cli was just loading the run for a retry and writes it back after the removal: its record goes on where it was.
func TestPurgeFinishedRuns_ARunWrittenBackGoesOnInItsLog(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.h.runs.useLog(newRunLog(testsupport.ChatDB(t, t.TempDir())))
	run := diskRun{id: "wf_1", status: "failed", parent: "sess_host", ended: daysAgo(8), steps: []string{"sess_s1"}}
	d.write(t, run)
	log := d.h.runs.log
	if _, _, err := log.open(t.Context(), &translate.RunStep{RunID: "wf_1", NodePath: "s1"}, ""); err != nil {
		t.Fatalf("Setup: open = %v", err)
	}
	if res := d.h.PurgeFinishedRuns(t.Context(), sevenDayRetention); res.Purged != 1 {
		t.Fatalf("Setup: the pass = %+v, want the run gone", res)
	}
	run.status, run.ended = "running", time.Now()
	d.write(t, run)

	if _, _, err := log.open(t.Context(), &translate.RunStep{RunID: "wf_1", NodePath: "s2"}, ""); err != nil {
		t.Errorf("a turn after the run came back = %v, want it written", err)
	}
	d.laterPass(t)
	for _, step := range []string{"s1", "s2"} {
		if entries, _, _, found, err := log.stepTurns(t.Context(), "wf_1", step); err != nil || !found || len(entries) == 0 {
			t.Errorf("step %s has %d entries, found %v, %v; want its turn there", step, len(entries), found, err)
		}
	}
	if !d.stepExists(t, "sess_s1") {
		t.Error("the step of the run that came back is gone")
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
