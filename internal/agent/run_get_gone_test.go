package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/marotte"
)

// hangInspect makes every inspect on d's engine wait 5 s before it answers, as an engine that does not answer: the
// fake ignores the call's context, so a longer wait would only slow a red run.
func hangInspect(d *diskRig) {
	d.rig.setAnswer(func(method string, _ map[string]any) (json.RawMessage, bool, error) {
		if method == methodKiroWorkflowInspect {
			time.Sleep(5 * time.Second)
		}
		return nil, false, nil
	})
}

// A run absent from disk, or one marotte removed, answers its GET and its controls with 404 at once and sends the
// engine no inspect, so a stale History row never waits out an engine that does not answer.
func TestRunGet_AnAbsentOrRemovedRunAnswers404WithNoEngineCall(t *testing.T) {
	t.Parallel()
	for _, removed := range []bool{false, true} {
		name := "absent"
		if removed {
			name = "removed"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDiskRig(t)
			if removed {
				d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(8)})
				if _, err := d.h.sessionReaper.Remove("wf_1", kirosession.RemoveOptions{Held: func() map[string]struct{} { return map[string]struct{}{} }}); err != nil {
					t.Fatalf("Setup: Remove = %v", err)
				}
			}
			hangInspect(d)
			views := []struct {
				serve  func(http.ResponseWriter, *http.Request)
				target string
			}{
				{d.h.runRoutes.handleRun, "/api/runs/wf_1"},
				{d.h.runRoutes.handleRun, "/api/runs/wf_1?view=header"},
				{d.h.runRoutes.handleControls, "/api/runs/wf_1/controls"},
			}
			for _, v := range views {
				req := httptest.NewRequest(http.MethodGet, v.target, nil)
				req.SetPathValue("id", "wf_1")
				rec := httptest.NewRecorder()
				start := time.Now()

				v.serve(rec, req)

				if rec.Code != http.StatusNotFound {
					t.Errorf("GET %s = %d, want 404", v.target, rec.Code)
				}
				if took := time.Since(start); took > 2*time.Second {
					t.Errorf("GET %s took %v, want an answer with no engine wait", v.target, took)
				}
			}
			if n := len(d.rig.of(methodKiroWorkflowInspect)); n != 0 {
				t.Errorf("the reads sent %d inspects, want none", n)
			}
		})
	}
}

// A run written again at a removed run's name as a new execution is real, and its GET is served from inspect.
func TestRunGet_ARealCopyIsServed(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(8)})
	if _, err := d.h.sessionReaper.Remove("wf_1", kirosession.RemoveOptions{Held: func() map[string]struct{} { return map[string]struct{}{} }}); err != nil {
		t.Fatalf("Setup: Remove = %v", err)
	}
	d.write(t, diskRun{id: "wf_1", status: "paused", parent: "sess_host", ended: daysAgo(1)})
	d.rig.setAnswer(func(method string, _ map[string]any) (json.RawMessage, bool, error) {
		if method == methodKiroWorkflowInspect {
			return inspectOf("wf_1", marotte.RunStatusPaused, time.Time{}), true, nil
		}
		return nil, false, nil
	})

	rec := httptest.NewRecorder()
	d.h.runRoutes.handleRun(rec, runReq("wf_1"))

	if rec.Code != http.StatusOK {
		t.Errorf("GET /api/runs/wf_1 = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if n := len(d.rig.of(methodKiroWorkflowInspect)); n == 0 {
		t.Error("the read sent no inspect, want the run served from the engine")
	}
}

// kiro-cli answers a removed run from memory for a while. A finished run with no state on disk reads as gone; a live one,
// whose state may not be written yet, is served.
func TestRawInspect_ARunWithNoStateOnDisk(t *testing.T) {
	t.Parallel()
	for status, gone := range map[marotte.RunStatus]bool{
		marotte.RunStatusCompleted: true, marotte.RunStatusFailed: true,
		marotte.RunStatusRunning: false, marotte.RunStatusPaused: false,
	} {
		t.Run(string(status), func(t *testing.T) {
			t.Parallel()
			d := newDiskRig(t)
			d.rig.setAnswer(func(method string, _ map[string]any) (json.RawMessage, bool, error) {
				return inspectOf("wf_1", status, time.Time{}), method == methodKiroWorkflowInspect, nil
			})

			_, err := d.h.runs.rawInspect(t.Context(), "wf_1")

			if workflowNotFound(err) != gone || !gone && err != nil {
				t.Errorf("rawInspect of a %s run = %v, want it read as gone: %v", status, err, gone)
			}
		})
	}
}
