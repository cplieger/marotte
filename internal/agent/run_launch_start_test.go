package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// A run whose workflow/new answers after the launch's budget is spent is still started: the engine refuses a call on
// a done ctx before writing it, so an invoke left only that budget's remainder would never reach KAS, and the run
// would read running with its first step never started.
func TestLaunch_AWorkflowNewPastTheLaunchBudgetStillStartsTheRun(t *testing.T) {
	saved := launchTimeout
	launchTimeout = 300 * time.Millisecond
	t.Cleanup(func() { launchTimeout = saved })
	synctest.Test(t, func(t *testing.T) {
		h, _, br := attachHub(t)
		openAttachChat(t, h)
		br.mu.Lock()
		br.refuseCancelled = true
		br.onCallFails = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
			if method == methodKiroWorkflowNew {
				time.Sleep(2 * launchTimeout)
			}
			return nil, nil, false, nil
		}
		br.mu.Unlock()

		rec := postLaunch(t, h, attachLaunchBody)

		if rec.Code != http.StatusOK {
			t.Errorf("POST /api/runs = %d %s, want %d", rec.Code, strings.TrimSpace(rec.Body.String()), http.StatusOK)
		}
		if !br.called(methodKiroWorkflowInvoke) {
			t.Errorf("wire = %v: workflow/new created wf_1 and its invoke was never written", br.wireLog())
		}
		if _, held := h.runs.lease("wf_1"); !held {
			t.Error("the started run holds no lease")
		}
		if !h.runs.bounded("wf_1") {
			t.Error("the started run's deadline was not armed")
		}
	})
}

// An invoke the engine refused before writing it never started the run, so the run is deleted and the launch answers
// engine_slow, never "start sent, answer lost" with the run kept under a deadline.
func TestLaunch_AnInvokeRefusedUnwrittenRemovesTheRun(t *testing.T) {
	logs := captureLogs(t)
	h, _, br := attachHub(t)
	openAttachChat(t, h)
	br.setCallErr(methodKiroWorkflowInvoke, fmt.Errorf("%w: %w", marotte.ErrNotWritten, context.DeadlineExceeded))

	rec := postLaunch(t, h, attachLaunchBody)

	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), engineSlowCode) {
		t.Errorf("POST /api/runs = %d %s, want %d %s", rec.Code, strings.TrimSpace(rec.Body.String()),
			http.StatusServiceUnavailable, engineSlowCode)
	}
	if got := br.paramsFor(methodKiroWorkflowDelete)[keyWorkflowID]; got != "wf_1" {
		t.Errorf("workflow/delete named %v, want wf_1 removed", got)
	}
	if _, held := h.runs.lease("wf_1"); held {
		t.Error("the never-started run still holds its lease")
	}
	if strings.Contains(logs.String(), "kept as launched") {
		t.Error("the never-started run was logged as a start whose answer was lost")
	}
}

// A workflow/new the launch stopped waiting for can still create the run; the run KAS names in its late answer is
// deleted, since nothing leases or starts it and KAS would list it running for good.
func TestLaunch_ARunCreatedAfterTheLaunchGaveUpIsDeleted(t *testing.T) {
	t.Parallel()
	h, _, br := attachHub(t)
	openAttachChat(t, h)
	br.setCallErr(methodKiroWorkflowNew, context.DeadlineExceeded)
	br.mu.Lock()
	br.lateAnswers = map[string]json.RawMessage{methodKiroWorkflowNew: json.RawMessage(`{"workflowId":"wf_1"}`)}
	br.mu.Unlock()

	rec := postLaunch(t, h, attachLaunchBody)

	if rec.Code != http.StatusBadGateway {
		t.Errorf("POST /api/runs = %d %s, want %d (whether a run exists is unknown when it answers)",
			rec.Code, strings.TrimSpace(rec.Body.String()), http.StatusBadGateway)
	}
	awaitBridge(t, br, "the late run's delete never named wf_1", func(r callRecord) bool {
		return r.last(methodKiroWorkflowDelete).params[keyWorkflowID] == "wf_1"
	})
	if br.called(methodKiroWorkflowInvoke) {
		t.Error("the run created after the launch gave up was invoked")
	}
}

// A workflow/new the engine refused before writing it created nothing, so the launch answers engine_slow, never "a
// run may have been created".
func TestLaunch_AWorkflowNewNeverWrittenIsEngineSlow(t *testing.T) {
	t.Parallel()
	h, _, br := attachHub(t)
	openAttachChat(t, h)
	br.setCallErr(methodKiroWorkflowNew, fmt.Errorf("%w: %w", marotte.ErrNotWritten, context.DeadlineExceeded))

	rec := postLaunch(t, h, attachLaunchBody)

	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), engineSlowCode) {
		t.Errorf("POST /api/runs = %d %s, want %d %s", rec.Code, strings.TrimSpace(rec.Body.String()),
			http.StatusServiceUnavailable, engineSlowCode)
	}
	if br.called(methodKiroWorkflowInvoke) || br.called(methodKiroWorkflowDelete) {
		t.Errorf("wire = %v, want nothing sent after the unwritten workflow/new", br.wireLog())
	}
}

// A late run whose first delete fails is deleted all the same: it holds no lease, so nothing else would clear it from
// its recipe.
func TestLaunch_ALateRunWhoseDeleteFailsIsDeletedOnALaterTry(t *testing.T) {
	saved := lateRunRetry
	lateRunRetry = 10 * time.Millisecond
	t.Cleanup(func() { lateRunRetry = saved })
	h, _, br := attachHub(t)
	openAttachChat(t, h)
	br.setCallErr(methodKiroWorkflowNew, context.DeadlineExceeded)
	var deletes atomic.Int32
	br.mu.Lock()
	br.lateAnswers = map[string]json.RawMessage{methodKiroWorkflowNew: json.RawMessage(`{"workflowId":"wf_1"}`)}
	br.onCallFails = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
		if method == methodKiroWorkflowDelete && deletes.Add(1) == 1 {
			return nil, nil, false, &marotte.TransportError{Err: marotte.ErrBridgeExited, Retryable: true}
		}
		return nil, nil, false, nil
	}
	br.mu.Unlock()

	postLaunch(t, h, attachLaunchBody)

	waitUntil(t, "a second delete of the late run", func() bool { return deletes.Load() >= 2 })
	if got := br.paramsFor(methodKiroWorkflowDelete)[keyWorkflowID]; got != "wf_1" {
		t.Errorf("workflow/delete named %v, want wf_1", got)
	}
}

// A late answer to workflow/new that could not be read may hide a created run, so it is logged; KAS's refusal created
// nothing and is not.
func TestDeleteLateRun_AnUnreadAnswerIsLogged(t *testing.T) {
	logs := captureLogs(t)
	h, _, br := attachHub(t)

	h.runs.deleteLateRun(nil, &marotte.TransportError{Err: marotte.ErrFrameTooLarge})
	h.runs.deleteLateRun(nil, &marotte.RPCError{Code: -32602, Message: "invalid inputs"})

	if n := strings.Count(logs.String(), "a run may exist that nothing started"); n != 1 {
		t.Errorf("logged %d warnings, want 1, for the unread answer alone: %s", n, logs.String())
	}
	if br.called(methodKiroWorkflowDelete) {
		t.Error("a delete was sent for an answer that named no run")
	}
}
