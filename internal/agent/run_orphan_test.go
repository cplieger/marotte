package agent

// The unacceptable failure is cancelling a live run, so most cases assert a refusal.

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/marotte/internal/launchrule"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/schedule"
)

// kasRuns builds a workflow/list reply, defaulting `workflowName` to `name` as the wire always carries both.
func kasRuns(t *testing.T, rows ...map[string]any) json.RawMessage {
	t.Helper()
	if rows == nil {
		rows = []map[string]any{}
	}
	for _, row := range rows {
		if _, ok := row["workflowName"]; !ok {
			row["workflowName"] = row["name"]
		}
	}
	raw, err := json.Marshal(map[string]any{"runs": rows})
	if err != nil {
		t.Fatalf("marshal runs: %v", err)
	}
	return raw
}

// inspectReply builds a KAS inspect reply. It takes the workflow id: the predicate refuses a reply naming another run.
// inspectOfRow is KAS's inspect reply for a run whose state carries row's fields, as its list row shows them.
func inspectOfRow(t *testing.T, row map[string]any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"workflowId": row["workflowId"], "state": row})
	if err != nil {
		t.Fatalf("Setup: marshal inspect: %v", err)
	}
	return raw
}

func inspectReply(t *testing.T, workflowID string, status marotte.RunStatus, reason string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"workflowId": workflowID,
		"state":      map[string]any{"status": status, "pauseReason": reason},
	})
	if err != nil {
		t.Fatalf("marshal inspect: %v", err)
	}
	return raw
}

// inspectLaunched is inspectReply for a run of recipe launched from parent, the origin a run verb hosts it from.
func inspectLaunched(t *testing.T, workflowID string, status marotte.RunStatus, parent, recipe string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"workflowId": workflowID,
		"state":      map[string]any{"status": status, "parentSessionId": parent, "workflowName": recipe},
	})
	if err != nil {
		t.Fatalf("marshal inspect: %v", err)
	}
	return raw
}

// fromParent is an inspect reply raw with its state naming parent as the run's launching session.
func fromParent(t *testing.T, raw json.RawMessage, parent string) json.RawMessage {
	t.Helper()
	var reply map[string]any
	if err := json.Unmarshal(raw, &reply); err != nil {
		t.Fatalf("Setup: unmarshal inspect: %v", err)
	}
	state, _ := reply["state"].(map[string]any)
	if state == nil {
		t.Fatal("Setup: the inspect reply has no state")
	}
	state["parentSessionId"] = parent
	out, err := json.Marshal(reply)
	if err != nil {
		t.Fatalf("Setup: marshal inspect: %v", err)
	}
	return out
}

// launchedHead is the gate's head for a run of recipe launched from parent.
func launchedHead(status marotte.RunStatus, parent, recipe string) *runHead {
	return &runHead{Status: string(status), ParentSessionID: parent, WorkflowName: recipe}
}

// inspectPaused is the ordinary positive shape: this run, paused, for this reason.
func inspectPaused(t *testing.T, workflowID, reason string) json.RawMessage {
	t.Helper()
	return inspectReply(t, workflowID, marotte.RunStatusPaused, reason)
}

// reason and detail are separate since they can disagree. `occurredAt` is written because KAS sends
// it.
func inspectPausedWithDetail(t *testing.T, workflowID, reason string, d pauseDetail) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"workflowId": workflowID,
		"state": map[string]any{
			"status":      marotte.RunStatusPaused,
			"pauseReason": reason,
			"pauseDetail": map[string]any{
				"class": d.Class, "code": d.Code,
				"occurredAt": "2026-09-04T12:03:43.000Z",
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal inspect: %v", err)
	}
	return raw
}

// A parallel branch's pause, verbatim from a real run (KAS 2.21.0): the sentence matches no reason arm and
// the detail equals a plain step's.
const branchWrapperReason = "Parallel 'phase1' is waiting on branch 'live-verify' " +
	"(branch paused on transient error EAI_AGAIN)."

// branchWaitReason is the same wrapper with no cause, which interruptions, failures and need-input parks all produce.
const branchWaitReason = "Parallel 'phase1' is waiting on branch 'live-verify'."

// KAS's pauseVerdict reasons verbatim (kiro-cli 2.32.0 unless suffixed), never derived from the production
// prefixes, so a reword shows here.
const (
	interruptedReason      = "Step interrupted (agent shutdown or connection reset); resuming the run retries the step."
	modelServiceReason     = "Model service error (service 5xx or throttling); resuming the run retries the step."
	stallReason            = "Model stream stalled (no data received from the model); the run is paused and can be resumed."
	permanentReason        = "Step paused after a transient error; resuming the run retries the step."
	interruptedReason2311  = "Step interrupted (agent shutdown or connection reset); will resume."
	modelServiceReason2311 = "Transient model service error (service 5xx/throttling); will resume."
	permanentReason2311    = "Step paused after a transient error; will resume."
)

func transientDetail() pauseDetail {
	return pauseDetail{
		Class: transientErrorClass,
		Code:  "EAI_AGAIN",
	}
}

// TestRestartPaused_AcceptsOnlyKASsOwnRestartLiteral pins that many KAS sites set a pause reason and only one means
// the owner died; cancelling any other `paused` run destroys work.
func TestRestartPaused_AcceptsOnlyKASsOwnRestartLiteral(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		reason string
		want   bool
	}{
		"KAS's restart literal":         {stalePauseReason, true},
		"a deliberate pause":            {"Paused by user request", false},
		"a policy stop":                 {"Maximum iterations reached", false},
		"a step waiting for input":      {"Waiting for user input", false},
		"a torn plan":                   {"Plan was modified during execution", false},
		"no reason at all":              {"", false},
		"a prefix of the literal":       {"Interrupted by agent restart;", false},
		"the literal with a suffix":     {stalePauseReason + " (retry 2)", false},
		"the literal in different case": {"interrupted by agent restart; the previously running step was paused for resume.", false},
	} {
		t.Run(name, func(t *testing.T) {
			h, _, br := newTestHub()
			br.callResults = map[string]json.RawMessage{
				methodKiroWorkflowInspect: inspectPaused(t, "wf_1", tc.reason),
			}
			if got := h.runs.restartPaused(t.Context(), "wf_1"); got != tc.want {
				t.Errorf("restartPaused(%q) = %v, want %v", tc.reason, got, tc.want)
			}
		})
	}

	t.Run("a failed inspect leaves the run alone", func(t *testing.T) {
		h, _, br := newTestHub()
		br.callErrs = map[string]error{methodKiroWorkflowInspect: errHoldFault}
		if h.runs.restartPaused(t.Context(), "wf_1") {
			t.Error("an unreadable pause reason was treated as a dead process; at boot the " +
				"likeliest cause is that kiro-cli is still installing")
		}
	})

	t.Run("an undecodable inspect reply leaves the run alone", func(t *testing.T) {
		h, _, br := newTestHub()
		br.callResults = map[string]json.RawMessage{
			methodKiroWorkflowInspect: json.RawMessage(`{"state":`),
		}
		if h.runs.restartPaused(t.Context(), "wf_1") {
			t.Error("a malformed inspect reply was treated as a dead process")
		}
	})

	// The reply must name this run and still say paused, or a lease's id could be cancelled on another run's state.
	t.Run("the reply must be about this run and still say paused", func(t *testing.T) {
		for name, reply := range map[string]json.RawMessage{
			"a reply naming a DIFFERENT run": inspectPaused(t, "wf_other", stalePauseReason),
			"a reply naming an empty run":    inspectPaused(t, "", stalePauseReason),
			"a reply naming no run at all": json.RawMessage(
				`{"state":{"status":"paused","pauseReason":"` + stalePauseReason + `"}}`,
			),
			"a run KAS says is running":   inspectReply(t, "wf_1", "running", stalePauseReason),
			"a run KAS says completed":    inspectReply(t, "wf_1", "completed", stalePauseReason),
			"a reply carrying no status":  inspectReply(t, "wf_1", "", stalePauseReason),
			"a status in different case":  inspectReply(t, "wf_1", "Paused", stalePauseReason),
			"nothing but the pause state": json.RawMessage(`{"state":{"pauseReason":"x"}}`),
		} {
			t.Run(name, func(t *testing.T) {
				h, _, br := newTestHub()
				br.callResults = map[string]json.RawMessage{methodKiroWorkflowInspect: reply}
				if h.runs.restartPaused(t.Context(), "wf_1") {
					t.Errorf("reply %s was accepted as proof that wf_1's process died", reply)
				}
			})
		}
	})

	// An empty id would match a reply with no workflowId.
	t.Run("an empty workflow id is never asked about", func(t *testing.T) {
		h, _, br := newTestHub()
		br.callResults = map[string]json.RawMessage{
			methodKiroWorkflowInspect: json.RawMessage(
				`{"state":{"status":"paused","pauseReason":"` + stalePauseReason + `"}}`,
			),
		}
		if h.runs.restartPaused(t.Context(), "") {
			t.Error("the empty workflow id read as a dead process")
		}
		if len(br.callLog()) != 0 {
			t.Errorf("the empty workflow id was put on the wire: %v", br.callLog())
		}
	})
}

// TestSweepOrphanedRuns_NeverTouchesARunItDoesNotOwn pins that each case is live or not marotte's, and each would be
// cancelled by one plausible widening. Bridge presence is unused: after a restart no run has one.
func TestSweepOrphanedRuns_NeverTouchesARunItDoesNotOwn(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		lease  *runlease.Lease
		status marotte.RunStatus
		reason string
	}{
		"a TUI-launched run, which has no lease": {
			lease: nil, status: marotte.RunStatusPaused, reason: stalePauseReason,
		},
		"an agent-launched run, which its chat resumes": {
			lease:  &runlease.Lease{WorkflowID: "wf_1", Recipe: "publish", Origin: runlease.OriginAgent},
			status: marotte.RunStatusPaused, reason: stalePauseReason,
		},
		"a run paused by a policy stop": {
			lease:  &runlease.Lease{WorkflowID: "wf_1", Recipe: "publish", Origin: runlease.OriginManual},
			status: marotte.RunStatusPaused, reason: "Maximum iterations reached",
		},
		"a run paused by a person on purpose": {
			lease:  &runlease.Lease{WorkflowID: "wf_1", Recipe: "publish", Origin: runlease.OriginScheduled},
			status: marotte.RunStatusPaused, reason: "Paused by user request",
		},
		"a run that is still running": {
			lease:  &runlease.Lease{WorkflowID: "wf_1", Recipe: "publish", Origin: runlease.OriginScheduled},
			status: "running", reason: "",
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, _, br := newTestHub()
			br.callResults = map[string]json.RawMessage{
				methodKiroWorkflowList: kasRuns(t, map[string]any{
					"workflowId": "wf_1", "name": "publish", "status": tc.status,
				}),
				methodKiroWorkflowInspect: inspectPaused(t, "wf_1", tc.reason),
				methodKiroWorkflowCancel:  json.RawMessage(`{}`),
			}
			if tc.lease != nil {
				if err := h.runs.leaseStore().Put(t.Context(), tc.lease); err != nil {
					t.Fatalf("Put: %v", err)
				}
			}
			// No live bridge in any case, as after a restart.
			if h.bridge.mgr.get(marotte.RunHostChatID("wf_1")) != nil {
				t.Fatal("the fixture registered a bridge; the sweep must be wrong-by-default without one")
			}

			h.runs.sweepOrphaned(t.Context())

			if got := h.runs.endReason("wf_1"); got != "" {
				t.Errorf("the sweep recorded %q against a run it does not own", got)
			}
			for _, m := range br.callLog() {
				if m == methodKiroWorkflowCancel {
					t.Fatal("the sweep CANCELLED a live run; this is the failure the predicate " +
						"is narrow to prevent")
				}
			}
			if tc.lease != nil {
				if _, held := h.runs.lease("wf_1"); !held {
					t.Error("the sweep released the lease of a run it must leave alone")
				}
			}
		})
	}
}

// TestSweepOrphanedRuns_ClearsTheRunARestartOrphaned pins that otherwise the `paused` orphan blocks every later slot.
func TestSweepOrphanedRuns_ClearsTheRunARestartOrphaned(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowList: kasRuns(t, map[string]any{
			"workflowId": "wf_1", "name": "nightly", "status": marotte.RunStatusPaused,
		}),
		methodKiroWorkflowInspect: inspectPaused(t, "wf_1", stalePauseReason),
		methodKiroWorkflowCancel:  json.RawMessage(`{}`),
	}
	if err := h.runs.leaseStore().Put(t.Context(), &runlease.Lease{
		WorkflowID: "wf_1", Recipe: "nightly", Origin: runlease.OriginScheduled,
		ScheduleID: "sched-1", Unattended: true,
	}); err != nil {
		t.Fatalf("Put: %v", err)
	}

	h.runs.sweepOrphaned(t.Context())

	var cancelled bool
	for _, m := range br.callLog() {
		if m == methodKiroWorkflowCancel {
			cancelled = true
		}
	}
	if !cancelled {
		t.Errorf("no cancel went out for the orphan: %v", br.callLog())
	}
	wantStopParams(t, "sweep cancel", br.paramsFor(methodKiroWorkflowCancel), false, "")
	// Its own reason: the row names which of four stops it was.
	if got := h.runs.endReason("wf_1"); got != runEndOrphaned {
		t.Errorf("the orphan recorded %q, want %q", got, runEndOrphaned)
	}
	if _, held := h.runs.lease("wf_1"); held {
		t.Error("the cleared orphan kept its lease, so the recipe still reads as marotte's own")
	}
	// A cancelled paused run sends no run_complete, so the sweep itself must drop the claim.
	if !h.runs.claimTermination("wf_1") {
		t.Error("the cleared orphan's termination claim outlived it")
	}
}

// TestSweepOrphanedRuns_RecordsTheSweepOnTheSchedulesRow pins that the schedule must stop reading "started".
func TestSweepOrphanedRuns_RecordsTheSweepOnTheSchedulesRow(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowList: kasRuns(t, map[string]any{
			"workflowId": "wf_1", "name": "nightly", "status": marotte.RunStatusPaused,
		}),
		methodKiroWorkflowInspect: inspectPaused(t, "wf_1", stalePauseReason),
		methodKiroWorkflowCancel:  json.RawMessage(`{}`),
	}
	st, _, err := launchrule.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("launchrule.NewStore: %v", err)
	}
	entry := putClockRule(t, st, "bundled://nightly", launchrule.Spec{Freq: launchrule.FreqDaily, Hour: 2}, true)
	// The fire's grant: the row tracks wf_1, the only run whose outcome lands on it.
	if err := st.RecordStart(t.Context(), launchrule.Run{ScheduleID: entry.ID, WorkflowID: "wf_1"}); err != nil {
		t.Fatalf("RecordStart: %v", err)
	}
	h.runs.launchRules = st
	if err := h.runs.leaseStore().Put(t.Context(), &runlease.Lease{
		WorkflowID: "wf_1", Recipe: "nightly", Origin: runlease.OriginScheduled,
		ScheduleID: entry.ID, Unattended: true,
	}); err != nil {
		t.Fatalf("Put lease: %v", err)
	}

	h.runs.sweepOrphaned(t.Context())

	rows := st.Clocks()
	if len(rows) != 1 {
		t.Fatalf("schedule rows = %d, want 1", len(rows))
	}
	if rows[0].LastStatus != launchrule.StatusFailed || rows[0].LastReason != reasonOrphaned {
		t.Errorf("schedule outcome = (%q, %q), want (%q, %q)",
			rows[0].LastStatus, rows[0].LastReason, launchrule.StatusFailed, reasonOrphaned)
	}
}

// TestSweepOrphanedRuns_ReleasesTerminalLeasesImmediately pins that bookkeeping for both origins; an agent lease
// outliving its run keeps its chat exempt from eviction.
func TestSweepOrphanedRuns_ReleasesTerminalLeasesImmediately(t *testing.T) {
	t.Parallel()
	for name, origin := range map[string]runlease.Origin{
		"manual": runlease.OriginManual,
		"agent":  runlease.OriginAgent,
	} {
		t.Run(name, func(t *testing.T) {
			h, _, br := newTestHub()
			br.callResults = map[string]json.RawMessage{
				methodKiroWorkflowList: kasRuns(t, map[string]any{
					"workflowId": "wf_1", "name": "publish", "status": "completed",
				}),
			}
			if err := h.runs.leaseStore().Put(t.Context(), &runlease.Lease{
				WorkflowID: "wf_1", Recipe: "publish", ChatID: "c-live", Origin: origin,
			}); err != nil {
				t.Fatalf("Put: %v", err)
			}

			h.runs.sweepOrphaned(t.Context())

			if _, held := h.runs.lease("wf_1"); held {
				t.Error("a terminal run kept its lease")
			}
			if slices.Contains(br.callLog(), methodKiroWorkflowCancel) {
				t.Fatal("the bookkeeping arm cancelled a run KAS already reported terminal")
			}
			if got := h.runs.endReason("wf_1"); got != "" {
				t.Errorf("a terminal run was recorded as %q; nothing was cancelled", got)
			}
		})
	}
}

// TestSweepOrphanedRuns_AbsenceStartsAClockWithoutReleasing pins the first miss.
func TestSweepOrphanedRuns_AbsenceStartsAClockWithoutReleasing(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	br.callResults = map[string]json.RawMessage{methodKiroWorkflowList: kasRuns(t)}
	br.callErrs = map[string]error{methodKiroWorkflowInspect: errHoldFault}
	if err := h.runs.leaseStore().Put(t.Context(), &runlease.Lease{
		WorkflowID: "wf_1", Recipe: "publish", Origin: runlease.OriginManual,
	}); err != nil {
		t.Fatalf("Put: %v", err)
	}

	h.runs.sweepOrphaned(t.Context())

	got, held := h.runs.lease("wf_1")
	if !held {
		t.Fatal("an absent run lost its lease without terminal evidence")
	}
	if got.FirstAbsentAt.IsZero() {
		t.Error("an absent run did not start its continuous-absence clock")
	}
	if slices.Contains(br.callLog(), methodKiroWorkflowCancel) {
		t.Fatal("absence caused a cancel; the backstop is bookkeeping-only")
	}
}

// TestRecipeIdle_ReappearanceClearsTheAbsenceClock pins continuity.
func TestRecipeIdle_ReappearanceClearsTheAbsenceClock(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowList: kasRuns(t, map[string]any{
			"workflowId": "wf_1", "name": "publish", "status": "running",
		}),
	}
	if err := h.runs.leaseStore().Put(t.Context(), &runlease.Lease{
		WorkflowID: "wf_1", Recipe: "publish", Origin: runlease.OriginManual,
		FirstAbsentAt: time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatalf("Put: %v", err)
	}

	if err := h.runs.recipeIdle(t.Context(), "another-recipe", ""); err != nil {
		t.Fatalf("recipeIdle(another-recipe): %v", err)
	}
	got, held := h.runs.lease("wf_1")
	if !held {
		t.Fatal("a listed live run lost its lease")
	}
	if !got.FirstAbsentAt.IsZero() {
		t.Errorf("FirstAbsentAt = %v after reappearance, want zero", got.FirstAbsentAt)
	}
}

// TestSweepOrphanedRuns_ContinuousAbsenceBackstopReleasesAndRecordsOutcome pins the six-hour backstop; absence never cancels.
func TestSweepOrphanedRuns_ContinuousAbsenceBackstopReleasesAndRecordsOutcome(t *testing.T) {
	logs := captureLogs(t)
	h, _, br := newTestHub()
	br.callResults = map[string]json.RawMessage{methodKiroWorkflowList: kasRuns(t)}
	br.callErrs = map[string]error{methodKiroWorkflowInspect: errHoldFault}

	st, _, err := launchrule.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("launchrule.NewStore: %v", err)
	}
	entry := putClockRule(t, st, "bundled://publish", launchrule.Spec{Freq: launchrule.FreqDaily, Hour: 2}, true)
	// The fire's grant: the row tracks wf_1, the only run whose outcome lands on it.
	if err := st.RecordStart(t.Context(), launchrule.Run{ScheduleID: entry.ID, WorkflowID: "wf_1"}); err != nil {
		t.Fatalf("RecordStart: %v", err)
	}
	h.runs.launchRules = st
	if err := h.runs.leaseStore().Put(t.Context(), &runlease.Lease{
		WorkflowID: "wf_1", Recipe: "publish", Origin: runlease.OriginScheduled,
		ScheduleID: entry.ID, FirstAbsentAt: time.Now().Add(-6 * time.Hour),
	}); err != nil {
		t.Fatalf("Put lease: %v", err)
	}

	h.runs.sweepOrphaned(t.Context())

	if _, held := h.runs.lease("wf_1"); held {
		t.Error("a lease continuously absent past the budget was not released")
	}
	if slices.Contains(br.callLog(), methodKiroWorkflowCancel) {
		t.Fatal("the absence backstop cancelled the run")
	}
	if out := logs.String(); !strings.Contains(out, `"level":"WARN"`) ||
		!strings.Contains(out, "no terminal signal was ever seen") {
		t.Errorf("absence backstop log = %s, want WARN stating no terminal signal was seen", out)
	}
	rows := st.Clocks()
	if len(rows) != 1 {
		t.Fatalf("schedule rows = %d, want 1", len(rows))
	}
	const wantReason = "no terminal signal was seen and the run stayed absent for 6 hours"
	if rows[0].LastStatus != launchrule.StatusUnknown || rows[0].LastReason != wantReason {
		t.Errorf("schedule outcome = (%q, %q), want (%q, %q)",
			rows[0].LastStatus, rows[0].LastReason, launchrule.StatusUnknown, wantReason)
	}
}

// TestSweepOrphanedRuns_InspectUnknownReleasesImmediately pins the definitive
// per-run answer KAS gives after its stale-run reconciliation.
func TestSweepOrphanedRuns_InspectUnknownReleasesImmediately(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	br.callResults = map[string]json.RawMessage{methodKiroWorkflowList: kasRuns(t)}
	br.callRPCErrs = map[string]*marotte.RPCError{
		methodKiroWorkflowInspect: workflowNotFoundErr(),
	}
	if err := h.runs.leaseStore().Put(t.Context(), &runlease.Lease{
		WorkflowID: "wf_1", Recipe: "publish", Origin: runlease.OriginManual,
	}); err != nil {
		t.Fatalf("Put: %v", err)
	}

	h.runs.sweepOrphaned(t.Context())

	if _, held := h.runs.lease("wf_1"); held {
		t.Error("inspect confirmed an unknown workflow, but its lease survived")
	}
}

// scheduleAfterAFailedSlot is a daily schedule whose previous slot failed and whose current slot's run, wf_1, is
// started under a scheduled lease, wired as the hub's launch-rule store.
func scheduleAfterAFailedSlot(t *testing.T, h *Runtime) (*launchrule.Store, string) {
	t.Helper()
	st, _, err := launchrule.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("launchrule.NewStore: %v", err)
	}
	entry := putClockRule(t, st, "bundled://publish", launchrule.Spec{Freq: launchrule.FreqDaily, Hour: 2}, true)
	prev := launchrule.Run{ScheduleID: entry.ID, WorkflowID: "wf_0"}
	if err := st.RecordStart(t.Context(), prev); err != nil {
		t.Fatalf("RecordStart(wf_0): %v", err)
	}
	if err := st.RecordOutcome(t.Context(), prev, launchrule.Outcome{Status: launchrule.StatusFailed, Reason: "x"}); err != nil {
		t.Fatalf("RecordOutcome(wf_0): %v", err)
	}
	if err := st.RecordStart(t.Context(), launchrule.Run{ScheduleID: entry.ID, WorkflowID: "wf_1"}); err != nil {
		t.Fatalf("RecordStart(wf_1): %v", err)
	}
	h.runs.launchRules = st
	if err := h.runs.leaseStore().Put(t.Context(), &runlease.Lease{
		WorkflowID: "wf_1", Recipe: "publish", Origin: runlease.OriginScheduled, ScheduleID: entry.ID,
	}); err != nil {
		t.Fatalf("Put lease: %v", err)
	}
	return st, entry.ID
}

// A run the boot list omits but inspect reads as over writes its slot's ending before its lease goes, so the
// schedule's failed-slot count follows that slot.
func TestSweepOrphanedRuns_AnAbsentRunInspectReadsOverRecordsItsSlot(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		inspect     func(br *fakeBridge)
		wantStatus  launchrule.OutcomeStatus
		wantFailed  int
		description string
	}{
		"completed": {
			inspect: func(br *fakeBridge) {
				br.callResults[methodKiroWorkflowInspect] = inspectReply(t, "wf_1", marotte.RunStatusCompleted, "")
			},
			wantStatus: launchrule.StatusCompleted, wantFailed: 0,
			description: "a completed slot sets the count to 0",
		},
		"not found": {
			inspect: func(br *fakeBridge) {
				br.callRPCErrs = map[string]*marotte.RPCError{methodKiroWorkflowInspect: workflowNotFoundErr()}
			},
			wantStatus: launchrule.StatusUnknown, wantFailed: 2,
			description: "a slot whose run nobody knows any more adds one",
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, _, br := newTestHub()
			br.callResults = map[string]json.RawMessage{methodKiroWorkflowList: kasRuns(t)}
			tc.inspect(br)
			st, id := scheduleAfterAFailedSlot(t, h)

			h.runs.sweepOrphaned(t.Context())

			if _, held := h.runs.lease("wf_1"); held {
				t.Error("inspect confirmed the run is over, but its lease survived")
			}
			row, ok := st.Clock(id)
			if !ok {
				t.Fatalf("Clock(%s) missing", id)
			}
			if row.LastStatus != tc.wantStatus || row.FailedSlots != tc.wantFailed {
				t.Errorf("row = (%q, failed slots %d), want (%q, %d): %s",
					row.LastStatus, row.FailedSlots, tc.wantStatus, tc.wantFailed, tc.description)
			}
		})
	}
}

// TestSweepOrphanedRuns_InspectFailureStartsTheClock pins the fail-safe branch.
func TestSweepOrphanedRuns_InspectFailureStartsTheClock(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	br.callResults = map[string]json.RawMessage{methodKiroWorkflowList: kasRuns(t)}
	br.callErrs = map[string]error{methodKiroWorkflowInspect: errHoldFault}
	if err := h.runs.leaseStore().Put(t.Context(), &runlease.Lease{
		WorkflowID: "wf_1", Recipe: "publish", Origin: runlease.OriginAgent,
	}); err != nil {
		t.Fatalf("Put: %v", err)
	}

	h.runs.sweepOrphaned(t.Context())

	got, held := h.runs.lease("wf_1")
	if !held || got.FirstAbsentAt.IsZero() {
		t.Errorf("lease after inspect failure = %+v, held=%v; want held with absence clock", got, held)
	}
}

// TestSweepOrphanedRuns_EmptySuccessfulListReleasesNothing pins that one short reply must not drop every lease.
func TestSweepOrphanedRuns_EmptySuccessfulListReleasesNothing(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	br.callResults = map[string]json.RawMessage{methodKiroWorkflowList: kasRuns(t)}
	br.callErrs = map[string]error{methodKiroWorkflowInspect: errHoldFault}
	for _, id := range []string{"wf_1", "wf_2", "wf_3"} {
		if err := h.runs.leaseStore().Put(t.Context(), &runlease.Lease{
			WorkflowID: id, Recipe: "publish", Origin: runlease.OriginManual,
		}); err != nil {
			t.Fatalf("Put(%s): %v", id, err)
		}
	}

	h.runs.sweepOrphaned(t.Context())

	if got := len(h.runs.leaseStore().List()); got != 3 {
		t.Errorf("leases after empty successful list = %d, want 3", got)
	}
}

// TestSweepOrphanedRuns_LeavesEveryLeaseAloneWhenTheListFails pins that at boot kiro-cli may still be installing.
func TestSweepOrphanedRuns_LeavesEveryLeaseAloneWhenTheListFails(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	br.callErrs = map[string]error{methodKiroWorkflowList: errHoldFault}
	if err := h.runs.leaseStore().Put(t.Context(), &runlease.Lease{
		WorkflowID: "wf_1", Recipe: "publish", Origin: runlease.OriginScheduled,
	}); err != nil {
		t.Fatalf("Put: %v", err)
	}

	h.runs.sweepOrphaned(t.Context())

	if _, held := h.runs.lease("wf_1"); !held {
		t.Error("an unreadable run list released a lease, so a live run's envelope is gone")
	}
	for _, m := range br.callLog() {
		if m == methodKiroWorkflowCancel {
			t.Fatal("the sweep cancelled a run it could not see the status of")
		}
	}
}

// TestSweepOrphanedRuns_KeepsTheLeaseWhenTheCancelFails pins that the kept lease lets the next launch retry, and the
// row must not announce an ending that did not happen.
func TestSweepOrphanedRuns_KeepsTheLeaseWhenTheCancelFails(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowList: kasRuns(t, map[string]any{
			"workflowId": "wf_1", "name": "publish", "status": marotte.RunStatusPaused,
		}),
		methodKiroWorkflowInspect: inspectPaused(t, "wf_1", stalePauseReason),
	}
	br.callErrs = map[string]error{methodKiroWorkflowCancel: errHoldFault}
	if err := h.runs.leaseStore().Put(t.Context(), &runlease.Lease{
		WorkflowID: "wf_1", Recipe: "publish", Origin: runlease.OriginManual,
	}); err != nil {
		t.Fatalf("Put: %v", err)
	}

	h.runs.sweepOrphaned(t.Context())

	if _, held := h.runs.lease("wf_1"); !held {
		t.Error("a failed cancel released the lease, stranding a paused KAS row with nothing " +
			"left to explain it")
	}
	if got := h.runs.endReason("wf_1"); got != "" {
		t.Errorf("the row reads %q after a cancel that never landed; the run is still paused "+
			"in KAS and the next admission attempt retries the clear, so History must not "+
			"already say it was stopped", got)
	}
	// The claim is back for that retry.
	if !h.runs.claimTermination("wf_1") {
		t.Error("the failed cancel kept the termination claim, so nothing can clear the orphan")
	}
}

// TestClearOrphanedRun_RefusesWhenTheRunNoLongerReadsAsAnOrphan pins that re-asking just before the cancel narrows
// the window to one round trip (KAS has no compare-and-cancel); nothing marotte owns can resume such a run.
func TestClearOrphanedRun_RefusesWhenTheRunNoLongerReadsAsAnOrphan(t *testing.T) {
	t.Parallel()
	for name, reply := range map[string]json.RawMessage{
		"it is executing again":       inspectReply(t, "wf_1", "running", stalePauseReason),
		"it was paused on purpose":    inspectPaused(t, "wf_1", "Paused by user request"),
		"the reply names another run": inspectPaused(t, "wf_other", stalePauseReason),
	} {
		t.Run(name, func(t *testing.T) {
			h, _, br := newTestHub()
			br.callResults = map[string]json.RawMessage{
				methodKiroWorkflowInspect: reply,
				methodKiroWorkflowCancel:  json.RawMessage(`{}`),
			}
			l := runlease.Lease{WorkflowID: "wf_1", Recipe: "publish", Origin: runlease.OriginManual}
			if err := h.runs.leaseStore().Put(t.Context(), &l); err != nil {
				t.Fatalf("Put: %v", err)
			}

			if h.runs.clearOrphaned(t.Context(), &l) {
				t.Error("a run that no longer reads as an orphan was cleared")
			}
			if slices.Contains(br.callLog(), methodKiroWorkflowCancel) {
				t.Errorf("a cancel went out for a run that is not an orphan: %v", br.callLog())
			}
			if got := h.runs.endReason("wf_1"); got != "" {
				t.Errorf("the row reads %q for a run nothing ended", got)
			}
			if _, held := h.runs.lease("wf_1"); !held {
				t.Error("the lease of a run that was left alone was released")
			}
			// The claim goes back.
			if !h.runs.claimTermination("wf_1") {
				t.Error("the refusal kept the termination claim, so no bound and no Cancel " +
					"button can ever act on this run")
			}
		})
	}
}

// TestRecipeIdle_ClearsABlockingOrphanAndProceeds pins that a run can be orphaned without a restart.
func TestRecipeIdle_ClearsABlockingOrphanAndProceeds(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowList: kasRuns(t, map[string]any{
			"workflowId": "wf_old", "name": "publish", "status": marotte.RunStatusPaused,
		}),
		methodKiroWorkflowInspect: inspectPaused(t, "wf_old", stalePauseReason),
		methodKiroWorkflowCancel:  json.RawMessage(`{}`),
	}
	if err := h.runs.leaseStore().Put(t.Context(), &runlease.Lease{
		WorkflowID: "wf_old", Recipe: "publish", Origin: runlease.OriginScheduled,
		ScheduleID: "sched-1", Unattended: true,
	}); err != nil {
		t.Fatalf("Put: %v", err)
	}

	if err := h.runs.recipeIdle(t.Context(), "publish", ""); err != nil {
		t.Fatalf("admission refused a launch over an orphan it owns: %v", err)
	}
	if got := h.runs.endReason("wf_old"); got != runEndOrphaned {
		t.Errorf("the cleared orphan recorded %q, want %q", got, runEndOrphaned)
	}
	if _, held := h.runs.lease("wf_old"); held {
		t.Error("the cleared orphan kept its lease")
	}
}

// TestRecipeIdle_RefusesALabelledRunOfTheSameRecipe pins that `name` is `runLabel ?? workflowName`, so matching on it failed open.
func TestRecipeIdle_RefusesALabelledRunOfTheSameRecipe(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowList: kasRuns(t, map[string]any{
			"workflowId": "wf_live", "status": "running",
			// KAS's watch stamp made the name `<recipe>-<targetId>`.
			"name": "publish-pr-4127", "workflowName": "publish",
		}),
	}

	if err := h.runs.recipeIdle(t.Context(), "publish", ""); err == nil {
		t.Fatal("admission allowed a second live run of a recipe whose live run wears a label")
	}
}

// TestRecipeIdle_StillRefusesEveryBlockingRowItCannotExplain pins that only KAS's list sees agent and TUI runs.
func TestRecipeIdle_StillRefusesEveryBlockingRowItCannotExplain(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		lease  *runlease.Lease
		status marotte.RunStatus
		reason string
	}{
		"a TUI-launched run, unleased": {
			lease: nil, status: marotte.RunStatusPaused, reason: stalePauseReason,
		},
		"an agent-launched run": {
			lease:  &runlease.Lease{WorkflowID: "wf_old", Recipe: "publish", Origin: runlease.OriginAgent},
			status: marotte.RunStatusPaused, reason: stalePauseReason,
		},
		"a leased run that is still running": {
			lease:  &runlease.Lease{WorkflowID: "wf_old", Recipe: "publish", Origin: runlease.OriginManual},
			status: "running", reason: "",
		},
		"a leased run paused on purpose": {
			lease:  &runlease.Lease{WorkflowID: "wf_old", Recipe: "publish", Origin: runlease.OriginManual},
			status: marotte.RunStatusPaused, reason: "Paused by user request",
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, _, br := newTestHub()
			br.callResults = map[string]json.RawMessage{
				methodKiroWorkflowList: kasRuns(t, map[string]any{
					"workflowId": "wf_old", "name": "publish", "status": tc.status,
				}),
				methodKiroWorkflowInspect: inspectPaused(t, "wf_old", tc.reason),
				methodKiroWorkflowCancel:  json.RawMessage(`{}`),
			}
			if tc.lease != nil {
				if err := h.runs.leaseStore().Put(t.Context(), tc.lease); err != nil {
					t.Fatalf("Put: %v", err)
				}
			}

			if err := h.runs.recipeIdle(t.Context(), "publish", ""); err == nil {
				t.Fatal("admission allowed a second live run of one recipe")
			}
			for _, m := range br.callLog() {
				if m == methodKiroWorkflowCancel {
					t.Fatal("admission cancelled a run it cannot explain")
				}
			}
		})
	}
}

// TestOrphanSweepBudget_ExceedsThePerCallTimeout pins that the sequential inspects need a budget above one call.
func TestOrphanSweepBudget_ExceedsThePerCallTimeout(t *testing.T) {
	t.Parallel()
	if orphanSweepBudget <= sessionListTimeout {
		t.Errorf("orphanSweepBudget = %v, not longer than one call's %v, so the sweep would "+
			"time out before its first inspect could answer", orphanSweepBudget, sessionListTimeout)
	}
	if orphanSweepBudget > 5*time.Minute {
		t.Errorf("orphanSweepBudget = %v; a boot goroutine holding the engine that long "+
			"is a stall, not a sweep", orphanSweepBudget)
	}
}

// TestResumablePause_CoversEveryInvoluntaryPauseAndNothingElse pins that of KAS's pause causes (involuntary, waiting
// on a human, policy) only the first may resume unasked; the negatives include what a loose prefix swallows.
func TestResumablePause_CoversEveryInvoluntaryPauseAndNothingElse(t *testing.T) {
	t.Parallel()
	transient := transientDetail()

	for name, tc := range map[string]struct {
		detail *pauseDetail
		reason string
		want   bool
	}{
		// The reason arm, no detail. Involuntary.
		"the reconcile's restart literal": {nil, stalePauseReason, true},
		"an interrupted step":             {nil, interruptedReason, true},
		"a transient model 5xx":           {nil, modelServiceReason, true},
		"a transient network code":        {nil, "Transient connection error (EAI_AGAIN); the run is paused and can be resumed.", true},
		"a different network code":        {nil, "Transient connection error (ECONNRESET); the run is paused and can be resumed.", true},
		// A run paused before the upgrade keeps the older wording on disk.
		"an interrupted step, 2.31.1 wording":   {nil, interruptedReason2311, true},
		"a transient model 5xx, 2.31.1 wording": {&transient, modelServiceReason2311, true},
		"a stalled stream":                      {&transient, stallReason, true},

		// KAS's permanent arm: a resume retries the step, but nobody chose it as transient.
		"a permanent fault":                 {nil, permanentReason, false},
		"a permanent fault, 2.31.1 wording": {nil, permanentReason2311, false},

		// Waiting on a human.
		"a step that asked for input":   {nil, "Step requested user input via send_message.", false},
		"a step awaiting the next turn": {nil, "Step 'review' is waiting for the next user message.", false},
		"a step awaiting user input":    {nil, "Step 'design' is waiting for user input.", false},

		// Policy or over.
		"a repeat at maxIterations":   {nil, "Repeat 'implement' reached maxIterations.", false},
		"a repeat aborted at the cap": {nil, "Repeat 'implement' aborted at maxIterations.", false},
		"a recorded failure":          {nil, "Run failed: the reviewer never approved", false},
		"a deliberate pause":          {nil, "Paused by user request", false},

		// Shapes a careless prefix would swallow, detail-less so the prefix stays tested.
		"no reason at all":                           {nil, "", false},
		"the network phrase mid-sentence":            {nil, "Step failed: Transient connection error (EAI_AGAIN)", false},
		"the network phrase without its parenthesis": {nil, "Transient connection error EAI_AGAIN", false},
		"a permanent connection failure":             {nil, "Permanent connection error (ENOTFOUND); the run failed.", false},
		"the interruption literal truncated":         {nil, "Step interrupted (agent shutdown or connection reset)", false},
		"the restart literal in different case":      {nil, "interrupted by agent restart; the previously running step was paused for resume.", false},

		// The detail arm, with no accepted reason: executeParallel's wrapper matches nothing.
		"a transient fault inside a parallel branch": {&transient, branchWrapperReason, true},
		// Unseen prose: the class still decides.
		"a classified fault under prose no arm knows": {&transient, "Something upstream re-worded this.", true},
		// No prose at all: the class is still a verdict.
		"a classified fault with no reason at all": {&transient, "", true},

		// A class match, not presence.
		"a permanent fault carrying a detail": {
			&pauseDetail{Class: "permanent", Code: "ENOTFOUND"},
			branchWaitReason, false,
		},
		"a detail with an empty class": {
			&pauseDetail{Code: "EAI_AGAIN"},
			branchWaitReason, false,
		},
		"a detail whose class is a prefix of the transient one": {
			&pauseDetail{Class: "transient", Code: "EAI_AGAIN"},
			branchWaitReason, false,
		},
		// A parallel need-input park: the wrapper without detail stays false (run_ask.go's signal handles it).
		"a need-input park inside a parallel branch": {nil, branchWaitReason, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := resumablePause(tc.reason, tc.detail); got != tc.want {
				t.Errorf("resumablePause(%q, %+v) = %v, want %v",
					tc.reason, tc.detail, got, tc.want)
			}
		})
	}
}

// TestResumablePause_IsStrictlyWiderThanTheCancelPredicate pins that the cancel predicate fires only for a dead owner,
// the resume one for any involuntary stop. Widening cancel destroys work; narrowing resume stranded runs.
func TestResumablePause_IsStrictlyWiderThanTheCancelPredicate(t *testing.T) {
	t.Parallel()
	// Both predicates over the same fixture.
	both := func(t *testing.T, reply json.RawMessage) (cancel, resume bool) {
		t.Helper()
		h, _, br := newTestHub()
		br.callResults = map[string]json.RawMessage{methodKiroWorkflowInspect: reply}
		resume, _ = autoResumable(t, h.runs, "wf_1")
		return h.runs.restartPaused(t.Context(), "wf_1"), resume
	}

	t.Run("everything the cancel side accepts, the resume side accepts too", func(t *testing.T) {
		// Otherwise a restart-paused run would be cancellable but never resumable.
		cancel, resume := both(t, inspectPaused(t, "wf_1", stalePauseReason))
		if !cancel || !resume {
			t.Errorf("restartPaused = %v, an automatic resume = %v for KAS's restart literal; want both true",
				cancel, resume)
		}
	})

	for name, reason := range map[string]string{
		"an interrupted step":      interruptedReason,
		"a transient model 5xx":    modelServiceReason,
		"a transient network code": "Transient connection error (EAI_AGAIN); the run is paused and can be resumed.",
	} {
		t.Run(name+" is resumable but never cancellable", func(t *testing.T) {
			cancel, resume := both(t, inspectPaused(t, "wf_1", reason))
			if cancel {
				t.Errorf("restartPaused = true for %q; widening the CANCEL side destroys work "+
					"a resume would have saved (see clearOrphaned)", reason)
			}
			if !resume {
				t.Errorf("an automatic resume = false for %q; this is the class that stranded "+
					"six live runs", reason)
			}
		})
	}

	// The detail licenses a resume, never a cancel; restartPaused takes no detail by construction.
	t.Run("a classified transient fault is resumable and never cancellable", func(t *testing.T) {
		cancel, resume := both(t, inspectPausedWithDetail(t, "wf_1", branchWrapperReason, transientDetail()))
		if cancel {
			t.Error("restartPaused = true for a pause carrying only a transient-error DETAIL; " +
				"the cancel side reads KAS's restart literal and nothing else, and widening it " +
				"cancels work a resume would have saved")
		}
		if !resume {
			t.Error("an automatic resume = false for a transient fault inside a parallel branch; " +
				"this is the run the whole detail arm exists for")
		}
	})

	// The detail-less wrapper: neither predicate may touch it.
	t.Run("the branch wrapper with no detail is neither resumable nor cancellable", func(t *testing.T) {
		cancel, resume := both(t, inspectPaused(t, "wf_1", branchWaitReason))
		if cancel || resume {
			t.Errorf("restartPaused = %v, an automatic resume = %v for a detail-less parallel "+
				"wrapper; want both false, because that one sentence covers a need-input park, "+
				"an interruption and a permanent failure alike", cancel, resume)
		}
	})
}

// TestAutomaticResume_KeepsItsSiblingsThreeConditions pins that only the reason predicate is wider; status is
// re-read since a reason outlives its pause.
func TestAutomaticResume_KeepsItsSiblingsThreeConditions(t *testing.T) {
	t.Parallel()
	transient := "Transient connection error (EAI_AGAIN); the run is paused and can be resumed."

	t.Run("an involuntary pause on this paused run is resumable", func(t *testing.T) {
		h, _, br := newTestHub()
		br.callResults = map[string]json.RawMessage{
			methodKiroWorkflowInspect: inspectPaused(t, "wf_1", transient),
		}
		if resume, _ := autoResumable(t, h.runs, "wf_1"); !resume {
			t.Error("an automatic resume = false for a transient-network pause on this very run")
		}
	})

	for name, reply := range map[string]json.RawMessage{
		"a run KAS says is running":  inspectReply(t, "wf_1", "running", transient),
		"a run KAS says completed":   inspectReply(t, "wf_1", "completed", transient),
		"a reply carrying no status": inspectReply(t, "wf_1", "", transient),
	} {
		t.Run(name+" is not resumable", func(t *testing.T) {
			h, _, br := newTestHub()
			br.callResults = map[string]json.RawMessage{methodKiroWorkflowInspect: reply}
			if resume, read := autoResumable(t, h.runs, "wf_1"); resume || !read {
				t.Errorf("an automatic resume = %v, read %v for %s, want false on a read reply", resume, read, name)
			}
		})
	}

	t.Run("a failed inspect leaves the run paused", func(t *testing.T) {
		h, _, br := newTestHub()
		br.callErrs = map[string]error{methodKiroWorkflowInspect: errHoldFault}
		if resume, read := autoResumable(t, h.runs, "wf_1"); resume || read {
			t.Errorf("an automatic resume = %v, read %v for a failed inspect, want neither", resume, read)
		}
	})

	t.Run("a reply naming a different run leaves the run paused, unread", func(t *testing.T) {
		h, _, br := newTestHub()
		br.callResults = map[string]json.RawMessage{methodKiroWorkflowInspect: inspectPaused(t, "wf_other", transient)}
		if resume, read := autoResumable(t, h.runs, "wf_1"); resume || read {
			t.Errorf("an automatic resume = %v, read %v for another run's reply, want neither", resume, read)
		}
	})

	t.Run("an empty workflow id is not resumable", func(t *testing.T) {
		h, _, _ := newTestHub()
		if resume, _ := autoResumable(t, h.runs, ""); resume {
			t.Error("an automatic resume(\"\") = true")
		}
	})
}

// TestReleaseIfOver_ReleasesTheLeaseOfARunThatStoppedWithoutAFrame pins that a cancel of a run with no in-flight node
// sends no `run_complete`; a real run stayed on /api/runs/live 27 hours after reaching `aborted`.
func TestReleaseIfOver_ReleasesTheLeaseOfARunThatStoppedWithoutAFrame(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowInspect: inspectReply(t, "wf_1", "aborted", ""),
	}
	leased(t, h.runs, "wf_1")

	h.runs.releaseIfOver(t.Context(), "wf_1")

	if _, held := h.runs.lease("wf_1"); held {
		t.Error("the lease outlived a run KAS reports as aborted, so /api/runs/live " +
			"keeps advertising it and its chat can never be evicted")
	}
}

// TestReleaseIfOver_RefusesEveryReplyThatDoesNotSayTheRunIsOver pins that releasing a live run's lease unbounds it,
// silences the unattended floor and strands its blocking row.
func TestReleaseIfOver_RefusesEveryReplyThatDoesNotSayTheRunIsOver(t *testing.T) {
	t.Parallel()
	for name, reply := range map[string]json.RawMessage{
		"a reply naming a DIFFERENT run": inspectReply(t, "wf_other", "aborted", ""),
		"a run KAS says is running":      inspectReply(t, "wf_1", "running", ""),
		"a run KAS says is paused":       inspectPaused(t, "wf_1", stalePauseReason),
		"a reply carrying no status":     inspectReply(t, "wf_1", "", ""),
	} {
		t.Run(name+" keeps the lease", func(t *testing.T) {
			h, _, br := newTestHub()
			br.callResults = map[string]json.RawMessage{methodKiroWorkflowInspect: reply}
			leased(t, h.runs, "wf_1")

			h.runs.releaseIfOver(t.Context(), "wf_1")

			if _, held := h.runs.lease("wf_1"); !held {
				t.Errorf("the lease was released for %s", name)
			}
		})
	}
}

// TestReleaseIfOver_LeavesARunItCouldNotReadAlone pins that inspect reports an unknown run as an error like a dead
// bridge's, so it keeps the lease, the cheaper mistake.
func TestReleaseIfOver_LeavesARunItCouldNotReadAlone(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	br.callErrs = map[string]error{methodKiroWorkflowInspect: errHoldFault}
	leased(t, h.runs, "wf_1")

	h.runs.releaseIfOver(t.Context(), "wf_1")

	if _, held := h.runs.lease("wf_1"); !held {
		t.Error("an unreadable inspect released the lease; a failed RPC must never " +
			"be read as a terminal run")
	}
}

// TestReleaseIfOver_AsksNothingWhenThereIsNoLeaseToRelease pins that the early return before the RPC.
func TestReleaseIfOver_AsksNothingWhenThereIsNoLeaseToRelease(t *testing.T) {
	t.Parallel()
	for name, id := range map[string]string{
		"a run whose lease is already gone": "wf_1",
		"an empty workflow id":              "",
	} {
		t.Run(name, func(t *testing.T) {
			h, _, br := newTestHub()
			br.callResults = map[string]json.RawMessage{
				methodKiroWorkflowInspect: inspectReply(t, id, "aborted", ""),
			}

			h.runs.releaseIfOver(t.Context(), id)

			if slices.Contains(br.callLog(), methodKiroWorkflowInspect) {
				t.Errorf("%s put an inspect on the wire; the reconcile costs one RPC per "+
					"DELIBERATE stop and none on any other path", name)
			}
		})
	}
}

// TestSweepOrphaned_ReportsWhetherItReachedKAS so the composition root can retry when kiro-cli was still
// installing. An empty store reports reached: a retry finds the same.
func TestSweepOrphaned_ReportsWhetherItReachedKAS(t *testing.T) {
	t.Parallel()
	t.Run("a run list that answered", func(t *testing.T) {
		h, _, br := newTestHub()
		br.callResults = map[string]json.RawMessage{
			methodKiroWorkflowList: kasRuns(t, map[string]any{
				"workflowId": "wf_1", "name": "nightly", "status": "running",
			}),
		}
		leased(t, h.runs, "wf_1")

		if !h.runs.sweepOrphaned(t.Context()) {
			t.Error("a sweep that read the run list reported unreached, so the caller " +
				"pays for a retry it does not need")
		}
	})

	t.Run("a run list the engine could not serve", func(t *testing.T) {
		h, _, br := newTestHub()
		br.callErrs = map[string]error{
			methodKiroWorkflowList: errors.New("engine start: kiro-cli is not available yet"),
		}
		leased(t, h.runs, "wf_1")

		if h.runs.sweepOrphaned(t.Context()) {
			t.Error("a sweep that never read the run list reported reached; this is the " +
				"one failure the caller retries, and it would be silently dropped")
		}
		if _, held := h.runs.lease("wf_1"); !held {
			t.Error("the sweep touched a lease without reading the run list")
		}
	})

	t.Run("no leases at all", func(t *testing.T) {
		h, _, _ := newTestHub()
		if !h.runs.sweepOrphaned(t.Context()) {
			t.Error("an empty lease store reported unreached, so every boot with no runs " +
				"parks a goroutine waiting for an install it has no use for")
		}
	})
}

// autoResumable reports whether an automatic resume takes the run, and whether the run was read.
func autoResumable(t *testing.T, rs *Runs, workflowID string) (resume, read bool) {
	t.Helper()
	r := rs.readPauseState(t.Context(), workflowID)
	return runTransitions[healResume][r.seen] == actHeal, r.seen != seenUnreadable
}

// orphanHub is a hub whose KAS lists every given run paused by a dead process, answers each inspect for the run it
// names and records which runs were cancelled; each run holds a triggered lease of rule-1.
func orphanHub(t *testing.T, fc *fakeConfirmer, ids ...string) (h *Runtime, br *fakeBridge, cancelled func() []string) {
	t.Helper()
	h, _, br = newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	h.runs.confirmer = fc
	rows := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, map[string]any{"workflowId": id, "name": "triage", "status": marotte.RunStatusPaused})
		if err := h.runs.leaseStore().Put(t.Context(), &runlease.Lease{
			WorkflowID: id, Recipe: "triage", Origin: runlease.OriginTriggered, Unattended: true,
			RuleID: "rule-1", EventKey: "github.com/o/r/issue/1/opened",
		}); err != nil {
			t.Fatalf("Put %s: %v", id, err)
		}
	}
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowList:   kasRuns(t, rows...),
		methodKiroWorkflowCancel: json.RawMessage(`{}`),
	}
	var mu sync.Mutex
	var gone []string
	br.setOnCall(func(method string, p map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		id, _ := p["workflowId"].(string)
		switch method {
		case methodKiroWorkflowInspect:
			return inspectPaused(t, id, stalePauseReason), nil, true
		case methodKiroWorkflowCancel:
			mu.Lock()
			gone = append(gone, id)
			mu.Unlock()
		}
		return nil, nil, false
	})
	return h, br, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(gone)
	}
}

// A restart-paused triggered run is swept like a scheduled one, with the trigger's own row reason and log fields; a
// boot-held one is left to its launch bound by the sweep and the admission backstop alike.
func TestOrphanSweepCancelsTriggeredRunWithTriggerReason(t *testing.T) {
	t.Run("confirmed, not boot-held: cancelled", func(t *testing.T) {
		rec := capture.Default(t)
		fc := &fakeConfirmer{}
		h, _, cancelled := orphanHub(t, fc, "wf_1")
		before := failureCounts(t)

		h.runs.sweepOrphaned(t.Context())

		wantFailureDeltas(t, before, map[string]float64{"triggered/orphaned": 1})

		if got := cancelled(); !slices.Equal(got, []string{"wf_1"}) {
			t.Fatalf("cancelled %q, want [wf_1]", got)
		}
		want := "RecordOutcome rule-1 wf_1 failed " + reasonOrphanedTriggered
		if got := fc.count(want); got != 1 {
			t.Errorf("confirmer calls %q, want one %q", fc.recorded(), want)
		}
		if got, _ := rec.AttrValueExact(logMsgRunOrphaned, "rule_id"); got != "rule-1" {
			t.Errorf("orphan line rule_id = %q, want rule-1", got)
		}
		if got, _ := rec.AttrValueExact(logMsgRunOrphaned, "origin"); got != "triggered" {
			t.Errorf("orphan line origin = %q, want triggered", got)
		}
		if _, held := h.runs.lease("wf_1"); held {
			t.Error("the swept run kept its lease")
		}
	})
	t.Run("boot-held: left alone by the sweep and the backstop", func(t *testing.T) {
		fc := &fakeConfirmer{bootHeld: map[string]bool{"wf_1": true}}
		h, _, cancelled := orphanHub(t, fc, "wf_1")

		h.runs.sweepOrphaned(t.Context())
		if h.runs.clearBlockingOrphan(t.Context(), "wf_1", marotte.RunStatusPaused) {
			t.Error("clearBlockingOrphan cleared a boot-held run")
		}

		if got := cancelled(); len(got) != 0 {
			t.Errorf("cancelled %q, want none: the launch bound decides a boot-held run", got)
		}
		if _, held := h.runs.lease("wf_1"); !held {
			t.Error("the boot-held run lost its lease")
		}
	})
	t.Run("confirmed during the bound, later restart-paused: the backstop clears it", func(t *testing.T) {
		fc := &fakeConfirmer{bootHeld: map[string]bool{"wf_1": true}}
		h, _, cancelled := orphanHub(t, fc, "wf_1")
		h.runs.sweepOrphaned(t.Context())
		fc.mu.Lock()
		delete(fc.bootHeld, "wf_1")
		fc.mu.Unlock()

		if !h.runs.clearBlockingOrphan(t.Context(), "wf_1", marotte.RunStatusPaused) {
			t.Error("clearBlockingOrphan left a run that is no longer boot-held")
		}
		if got := cancelled(); !slices.Equal(got, []string{"wf_1"}) {
			t.Errorf("cancelled %q, want [wf_1]", got)
		}
	})
	t.Run("a pass that read the set while the id was held still skips it", func(t *testing.T) {
		fc := &fakeConfirmer{bootHeld: map[string]bool{"wf_b": true}}
		h, br, cancelled := orphanHub(t, fc, "wf_a", "wf_b")
		inner := br.onCall
		// wf_b's resume confirms while the pass reads wf_a, so it leaves the set mid-pass.
		br.setOnCall(func(method string, p map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
			if method == methodKiroWorkflowInspect && p["workflowId"] == "wf_a" {
				fc.mu.Lock()
				delete(fc.bootHeld, "wf_b")
				fc.mu.Unlock()
			}
			return inner(method, p)
		})

		h.runs.sweepOrphaned(t.Context())

		if got := cancelled(); !slices.Equal(got, []string{"wf_a"}) {
			t.Errorf("cancelled %q, want [wf_a]: wf_b was boot-held when the pass began", got)
		}
	})
}

// An attempt the rule abandoned at its bound whose cancel was refused leaves its run restart-paused under the
// triggered lease; once the confirmer drops it from the boot-held set, the next launch of the recipe clears it.
func TestBootHeldReleasedOnAbandonClearedByBackstop(t *testing.T) {
	t.Parallel()
	fc := &fakeConfirmer{bootHeld: map[string]bool{"wf_old": true}}
	h, _, cancelled := orphanHub(t, fc, "wf_old")
	if err := h.runs.recipeIdle(t.Context(), "triage", ""); !errors.As(err, new(*schedule.BusyError)) {
		t.Fatalf("a manual launch over a boot-held run = %v, want BusyError", err)
	}
	fc.mu.Lock()
	delete(fc.bootHeld, "wf_old")
	fc.mu.Unlock()

	if err := h.runs.recipeIdle(t.Context(), "triage", ""); err != nil {
		t.Fatalf("a manual launch over the abandoned run's orphan = %v, want it to proceed", err)
	}
	if got := cancelled(); !slices.Equal(got, []string{"wf_old"}) {
		t.Errorf("cancelled %q, want [wf_old]", got)
	}
	if _, held := h.runs.lease("wf_old"); held {
		t.Error("the cleared run kept its triggered lease")
	}
}

// Only a reply about the run seeds its step sessions; any other is still answered, with its bytes and why it did
// not decode.
func TestRawInspect_SeedsOnlyAReplyAboutTheRun(t *testing.T) {
	t.Parallel()
	about := func(id string) string {
		return `{"workflowId":"` + id + `","state":{"workflowId":"` + id + `","status":"running","root":{"nodeId":"` + id +
			`","type":"sequence","children":[{"nodeId":"build","type":"step","sessionId":"sess_build"}]}}}`
	}
	for name, c := range map[string]struct {
		reply string
		seeds bool
	}{
		"about the run":     {about("wf_1"), true},
		"about another run": {about("wf_2"), false},
		"not JSON":          {`{`, false},
		"null":              {`null`, false},
		"an array":          {`[]`, false},
		"a string":          {`"a string"`, false},
		"no state":          {`{"workflowId":"wf_1","state":null}`, false},
		"a state naming no run": {`{"workflowId":"wf_1","state":{"status":"running","root":{"nodeId":"wf_1",` +
			`"type":"sequence","children":[{"nodeId":"build","type":"step","sessionId":"sess_build"}]}}}`, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, _, br := newTestHub()
			t.Cleanup(func() { shutdownHub(t, h) })
			br.setCallResult(methodKiroWorkflowInspect, json.RawMessage(c.reply))

			r, err := h.runs.rawInspect(t.Context(), "wf_1")
			if err != nil {
				t.Fatalf("rawInspect = %v, want the reply answered", err)
			}
			if string(r.raw) != c.reply || (r.undecoded == nil) != c.seeds || r.in.OK != c.seeds {
				t.Errorf("rawInspect = %s ok=%v undecoded=%v, want %s decoded=%v", r.raw, r.in.OK, r.undecoded, c.reply, c.seeds)
			}
			if _, routed := h.runs.router.StepRun("sess_build"); routed != c.seeds {
				t.Errorf("the router places sess_build = %v, want %v", routed, c.seeds)
			}
			if placed := h.translator.StepAttribution("wf_1", "sess_build", nil).NodePath != ""; placed != c.seeds {
				t.Errorf("the translator places sess_build = %v, want %v", placed, c.seeds)
			}
		})
	}
}

// A reply whose top-level id is the run but whose state names another run is not about the run: no reader takes that
// run's ending or pause as this one's.
func TestInspectReaders_AStateNamingAnotherRunIsNotTheRun(t *testing.T) {
	t.Parallel()
	split := func(status string) json.RawMessage {
		return json.RawMessage(`{"workflowId":"wf_1","state":{"workflowId":"wf_other","status":"` + status + `"}}`)
	}
	hub := func(t *testing.T, reply json.RawMessage) *Runtime {
		t.Helper()
		h, _, br := newTestHub()
		t.Cleanup(func() { shutdownHub(t, h) })
		br.setCallResult(methodKiroWorkflowInspect, reply)
		return h
	}
	t.Run("readEnding", func(t *testing.T) {
		t.Parallel()
		h := hub(t, split("completed"))
		_, _, over, err := h.runs.readEnding(t.Context(), "wf_1")
		if over || !errors.Is(err, errInspectUndecoded) {
			t.Errorf("readEnding = over %v, %v; want not over, errInspectUndecoded", over, err)
		}
	})
	t.Run("readsTerminal", func(t *testing.T) {
		t.Parallel()
		h := hub(t, split("completed"))
		if h.runs.readsTerminal(t.Context(), "wf_1") {
			t.Error("readsTerminal = true, want false")
		}
	})
	t.Run("kasPaused", func(t *testing.T) {
		t.Parallel()
		h := hub(t, split("paused"))
		if paused, err := h.runs.kasPaused(t.Context(), "wf_1"); paused || err != nil {
			t.Errorf("kasPaused = %v, %v; want false, nil", paused, err)
		}
	})
	t.Run("releaseIfOver", func(t *testing.T) {
		t.Parallel()
		h := hub(t, split("completed"))
		leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1", ParentSessionID: testLaunchSession})
		h.runs.releaseIfOver(t.Context(), "wf_1")
		if _, held := h.runs.lease("wf_1"); !held {
			t.Error("releaseIfOver released the lease")
		}
	})
}
