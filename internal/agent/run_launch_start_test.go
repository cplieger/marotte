package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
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
	h, _, br := attachHub(t)
	openAttachChat(t, h)
	br.mu.Lock()
	br.refuseCancelled = true
	br.onCallFails = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
		if method == methodKiroWorkflowNew {
			time.Sleep(2 * launchTimeout) // KAS's slow answer on a loaded host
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
	if got := br.lastParamsFor(methodKiroWorkflowDelete)[keyWorkflowID]; got != "wf_1" {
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
	waitUntil(t, "the late run's delete", func() bool {
		return br.lastParamsFor(methodKiroWorkflowDelete)[keyWorkflowID] == "wf_1"
	})
	if br.called(methodKiroWorkflowInvoke) {
		t.Error("the run created after the launch gave up was invoked")
	}
}
