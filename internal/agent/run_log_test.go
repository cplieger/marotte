package agent

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/testsupport"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/turnlog"
	"github.com/cplieger/marotte/internal/workflow"
)

func runLogEntries(t *testing.T, r *runLog, workflowID string) []marotte.Entry {
	t.Helper()
	rows, err := r.rows(workflowID)
	if err != nil {
		t.Fatal(err)
	}
	var out []marotte.Entry
	if _, err := rows.Scan(t.Context(), func(row store.Row) error {
		var e marotte.Entry
		err := json.Unmarshal(row.JSON, &e)
		out = append(out, e)
		return err
	}); err != nil {
		t.Fatalf("read the run log: %v", err)
	}
	return out
}

func closeEntryOf(t *testing.T, e marotte.Entry) marotte.EntryTurnClose {
	t.Helper()
	var c marotte.EntryTurnClose
	if err := json.Unmarshal(e.Payload, &c); err != nil {
		t.Fatalf("decode turn_close: %v", err)
	}
	return c
}

func openOf(t *testing.T, e marotte.Entry) marotte.EntryTurnOpen {
	t.Helper()
	var o marotte.EntryTurnOpen
	if err := json.Unmarshal(e.Payload, &o); err != nil {
		t.Fatalf("decode turn_open: %v", err)
	}
	return o
}

func kinds(entries []marotte.Entry) []marotte.EntryKind {
	out := make([]marotte.EntryKind, len(entries))
	for i, e := range entries {
		out[i] = e.Kind
	}
	return out
}

func TestRunLog_ANodeStartOpensOneTurnPerStepInstance(t *testing.T) {
	t.Parallel()
	r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
	ctx := t.Context()
	turn, opened, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: "root/step", SessionID: "sess-a"}, "c-1")
	if err != nil || turn == nil || opened == nil {
		t.Fatalf("Open(first) = %v, %v, %v; want a turn and its turn_open", turn, opened, err)
	}
	o := openOf(t, *opened)
	if o.Source != marotte.TurnOpenNameWorkflowStep || o.Run != "wf1" || o.NodePath != "root/step" || o.SessionID != "sess-a" || o.N != 1 {
		t.Fatalf("turn_open payload = %+v, want workflow_step/wf1/root/step/sess-a/n=1", o)
	}
	again, reopened, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: "root/step", SessionID: "sess-a"}, "c-1")
	if err != nil || reopened != nil || again != turn {
		t.Fatalf("Open(second) = %v, %v, %v; want the same turn and no second turn_open", again == turn, reopened, err)
	}
	if got := r.turn("wf1", "root/step"); got != turn {
		t.Fatalf("Turn() = %v, want the open turn", got)
	}
	if hostOf(r, "wf1") != "c-1" {
		t.Fatal("the run's host is not the chat the frame arrived on")
	}
	if got := r.openSeqs("wf1"); len(got) != 1 {
		t.Fatalf("OpenSeqs() = %v, want the one open turn", got)
	} else if _, ok := got[turn.ID()]; !ok {
		t.Fatalf("OpenSeqs() = %v, want it keyed by %s", got, turn.ID())
	}
}

// KAS sends node_start twice per step and only the second names the session; it continues the open turn.
func TestRunLog_ASecondNodeStartContinuesTheOpenTurn(t *testing.T) {
	t.Parallel()
	r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
	step := &translate.RunStep{RunID: "wf1", NodePath: workflow.PathKey([]string{"wf1", "a"})}
	first, _, err := r.open(t.Context(), step, "c-1")
	if err != nil {
		t.Fatalf("Open(no session): %v", err)
	}
	step.SessionID = "step-session-a"
	again, reopened, err := r.open(t.Context(), step, "c-1")
	if err != nil || reopened != nil || again != first {
		t.Fatalf("Open(with session) = %p, %v, %v; want the open turn %p and no second turn_open", again, reopened, err, first)
	}
}

func TestRunLog_TheHostIsRecordedByTheFirstOpenAndNeverMoved(t *testing.T) {
	t.Parallel()
	r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
	ctx := t.Context()
	if _, _, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: "a"}, "c-1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: "b"}, "c-2"); err != nil {
		t.Fatal(err)
	}
	if hostOf(r, "wf1") != "c-1" {
		t.Fatal("the host moved to the second opener's chat")
	}
}

func TestRunLog_NodeCompleteMapsKASStatusOntoTheOutcome(t *testing.T) {
	t.Parallel()
	cases := []struct {
		status  string
		outcome marotte.TurnOutcome
		raw     marotte.StopReason
	}{
		{"completed", marotte.TurnOutcomeCompleted, "completed"},
		{"failed", marotte.TurnOutcomeFailed, "failed"},
		{"cancelled", marotte.TurnOutcomeCancelled, "cancelled"},
		{"aborted", marotte.TurnOutcomeUnknown, "aborted"},
		{"skipped", marotte.TurnOutcomeUnknown, "skipped"},
	}
	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
			ctx := t.Context()
			if _, _, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: "s"}, "c-1"); err != nil {
				t.Fatal(err)
			}
			sealed, closed, err := r.closeNode(ctx, "wf1", "s", tc.status, "why", nil)
			if err != nil || !closed {
				t.Fatalf("CloseNode(%q) = %v, %v, %v", tc.status, len(sealed), closed, err)
			}
			entries := runLogEntries(t, r, "wf1")
			c := closeEntryOf(t, entries[len(entries)-1])
			if c.Outcome != tc.outcome || c.StopReasonRaw != string(tc.raw) || c.FailureReason != "why" {
				t.Fatalf("turn_close = {%s %s %q}, want {%s %s why}", c.Outcome, c.StopReasonRaw, c.FailureReason, tc.outcome, tc.raw)
			}
			if r.turn("wf1", "s") != nil {
				t.Fatal("the path is still open after its node_complete")
			}
		})
	}
}

func TestRunLog_ARecordedRefusalOutranksTheNodeCompleteStatus(t *testing.T) {
	t.Parallel()
	// The close is the only durable carrier of a refusal's metadata.
	refused := &marotte.RefusalInfo{
		Category:         "policy",
		Explanation:      "I will not continue with this request.",
		RecommendedModel: "model-b-5",
	}
	cases := []struct {
		desc    string
		status  string
		raw     marotte.StopReason
		refusal *marotte.RefusalInfo
		outcome marotte.TurnOutcome
	}{
		// KAS reports a refused step as run; only the turn_end says it declined.
		{"a refused step KAS reports as completed", "completed", marotte.StopReasonRefusal, refused, marotte.TurnOutcomeRefused},
		{"a content filter is the same refusal", "completed", marotte.StopReasonContentFiltered, refused, marotte.TurnOutcomeRefused},
		// Refused names why rather than relabelling a failure.
		{"a refusal on a failed step still reads refused", "failed", marotte.StopReasonRefusal, refused, marotte.TurnOutcomeRefused},
		// Every metadata field is optional.
		{"a refusal with no metadata still reads refused", "completed", marotte.StopReasonRefusal, nil, marotte.TurnOutcomeRefused},
		{"a completed step with no refusal is unchanged", "completed", marotte.StopReasonEndTurn, nil, marotte.TurnOutcomeCompleted},
		{"a failed step with no refusal is unchanged", "failed", marotte.StopReasonError, nil, marotte.TurnOutcomeFailed},
		{"a cancelled step with no refusal is unchanged", "cancelled", marotte.StopReasonCancelled, nil, marotte.TurnOutcomeCancelled},
		{"a step with no turn_end at all is unchanged", "completed", "", nil, marotte.TurnOutcomeCompleted},
	}
	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
			ctx := t.Context()
			turn, _, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: "s"}, "c-1")
			if err != nil {
				t.Fatal(err)
			}
			if tc.refusal != nil {
				turn.SetRefusal(tc.refusal)
			}
			if tc.raw != "" && !r.stopReason("wf1", "s", tc.raw) {
				t.Fatalf("%s: StopReason(%q) refused on an open turn", tc.desc, tc.raw)
			}
			if _, closed, err := r.closeNode(ctx, "wf1", "s", tc.status, "why", nil); err != nil || !closed {
				t.Fatalf("%s: CloseNode(%q) = %v, %v", tc.desc, tc.status, closed, err)
			}
			entries := runLogEntries(t, r, "wf1")
			c := closeEntryOf(t, entries[len(entries)-1])
			wantRaw := string(tc.raw)
			if wantRaw == "" {
				wantRaw = tc.status
			}
			if c.Outcome != tc.outcome || c.StopReasonRaw != wantRaw || c.FailureReason != "why" {
				t.Errorf("%s: CloseNode(%q) with turn_end %q wrote turn_close {%s %s %q}, want {%s %s why}",
					tc.desc, tc.status, tc.raw, c.Outcome, c.StopReasonRaw, c.FailureReason, tc.outcome, wantRaw)
			}
			switch {
			case tc.refusal == nil && c.Refusal != nil:
				t.Errorf("%s: turn_close carries refusal %+v, want none", tc.desc, c.Refusal)
			case tc.refusal != nil && c.Refusal == nil:
				t.Errorf("%s: turn_close dropped the recorded refusal %+v", tc.desc, tc.refusal)
			case tc.refusal != nil && *c.Refusal != *tc.refusal:
				t.Errorf("%s: turn_close carries refusal %+v, want %+v", tc.desc, *c.Refusal, *tc.refusal)
			}
		})
	}
}

// TestRunLog_ACloseKeepsKASsStatusOverAToolUseStop pins that a tool_use stop alone never fails a step at its close:
// kiro-cli ends a turn on tool_use both at its model-call limit and after a tool that ends the turn, and only KAS's
// node record, read later, tells the two apart.
func TestRunLog_ACloseKeepsKASsStatusOverAToolUseStop(t *testing.T) {
	t.Parallel()
	cases := []struct {
		desc    string
		status  string
		reason  string
		outcome marotte.TurnOutcome
		want    string
	}{
		{"a step KAS reports as completed", "completed", "", marotte.TurnOutcomeCompleted, ""},
		{"KAS's own failure keeps its account", "failed", "boom", marotte.TurnOutcomeFailed, "boom"},
		{"a cancel keeps its account", "cancelled", "", marotte.TurnOutcomeCancelled, ""},
	}
	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
			ctx := t.Context()
			if _, _, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: "s"}, "c-1"); err != nil {
				t.Fatal(err)
			}
			if !r.stopReason("wf1", "s", marotte.StopReasonToolUse) {
				t.Fatal("StopReason(tool_use) refused on an open turn")
			}
			if _, closed, err := r.closeNode(ctx, "wf1", "s", tc.status, tc.reason, nil); err != nil || !closed {
				t.Fatalf("CloseNode(%q) = %v, %v", tc.status, closed, err)
			}
			entries := runLogEntries(t, r, "wf1")
			c := closeEntryOf(t, entries[len(entries)-1])
			if c.Outcome != tc.outcome || c.FailureKind != "" || c.FailureReason != tc.want || c.StopReasonRaw != "tool_use" {
				t.Errorf("CloseNode(%q, %q) after turn_end tool_use wrote turn_close {%s %q %q %s}, want {%s \"\" %q tool_use}",
					tc.status, tc.reason, c.Outcome, c.FailureKind, c.FailureReason, c.StopReasonRaw, tc.outcome, tc.want)
			}
		})
	}
}

// closeStep runs one step turn through its turn_end and node_complete.
func closeStep(t *testing.T, r *runLog, path string, raw marotte.StopReason, status string) {
	t.Helper()
	step := &translate.RunStep{RunID: "wf1", NodePath: path}
	if _, _, err := r.open(t.Context(), step, "c-1"); err != nil {
		t.Fatal(err)
	}
	answerStep(t, r, step)
	if !r.stopReason("wf1", path, raw) {
		t.Fatalf("StopReason(%q) refused on the open turn %s", raw, path)
	}
	if _, closed, err := r.closeNode(t.Context(), "wf1", path, status, "", nil); err != nil || !closed {
		t.Fatalf("CloseNode(%s, %q) = %v, %v", path, status, closed, err)
	}
}

func TestRunLog_StepEndsGradesEachPathsNewestCloseUnderKAS(t *testing.T) {
	t.Parallel()
	var (
		capped  = workflow.PathKey([]string{"wf1", "capped"})
		handoff = workflow.PathKey([]string{"wf1", "handoff"})
		clean   = workflow.PathKey([]string{"wf1", "clean"})
		rerun   = workflow.PathKey([]string{"wf1", "rerun"})
	)
	// KAS's record: every step completed, and only the handoff signalled success.
	kas := map[string]workflow.StepRecord{
		capped:  {Status: "completed"},
		handoff: {Status: "completed", CompletionSignal: "success"},
		clean:   {Status: "completed"},
		rerun:   {Status: "completed"},
	}
	limit := marotte.RunStepEnd{
		Outcome:       marotte.TurnOutcomeFailed,
		FailureReason: marotte.ModelCallLimitStepReason,
		FailureKind:   marotte.FailureKindModelCallLimit,
	}
	t.Run("a fresh registry reads them off the log on disk", func(t *testing.T) {
		dir := t.TempDir()
		w := newRunLog(testsupport.ChatDB(t, dir))
		closeStep(t, w, capped, marotte.StopReasonToolUse, "completed")
		closeStep(t, w, handoff, marotte.StopReasonToolUse, "completed")
		closeStep(t, w, clean, marotte.StopReasonEndTurn, "completed")
		// A rerun of a path that once stopped early: its newest turn is what the step says now.
		closeStep(t, w, rerun, marotte.StopReasonToolUse, "completed")
		closeStep(t, w, rerun, marotte.StopReasonEndTurn, "completed")

		got, _, err := newRunLog(testsupport.ChatDB(t, dir)).stepEnds(t.Context(), "wf1", kas)
		if err != nil {
			t.Fatalf("StepEnds: %v", err)
		}
		// KAS completed the handoff on its success signal, so its recorded grade reads completed.
		want := map[string]marotte.RunStepEnd{capped: limit, handoff: {Outcome: marotte.TurnOutcomeCompleted}}
		if !maps.Equal(got, want) {
			t.Errorf("StepEnds = %+v, want %+v", got, want)
		}
		again, _, err := newRunLog(testsupport.ChatDB(t, dir)).stepEnds(t.Context(), "wf1", nil)
		if err != nil {
			t.Fatalf("StepEnds after a restart: %v", err)
		}
		if !maps.Equal(again, want) {
			t.Errorf("StepEnds after a restart with KAS's record unread = %+v, want the recorded %+v", again, want)
		}
	})
	t.Run("a close after the first read keeps the answer current", func(t *testing.T) {
		r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
		closeStep(t, r, clean, marotte.StopReasonEndTurn, "completed")
		if got, _, err := r.stepEnds(t.Context(), "wf1", kas); err != nil || len(got) != 0 {
			t.Fatalf("StepEnds before any broken close = %+v, %v, want none", got, err)
		}
		closeStep(t, r, capped, marotte.StopReasonToolUse, "completed")

		got, _, err := r.stepEnds(t.Context(), "wf1", kas)
		if err != nil {
			t.Fatalf("StepEnds: %v", err)
		}
		if want := map[string]marotte.RunStepEnd{capped: limit}; !maps.Equal(got, want) {
			t.Errorf("StepEnds after the capped close = %+v, want %+v", got, want)
		}
	})
	t.Run("with KAS's record unread a tool_use stop names nothing", func(t *testing.T) {
		r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
		closeStep(t, r, capped, marotte.StopReasonToolUse, "completed")
		if got, _, err := r.stepEnds(t.Context(), "wf1", nil); err != nil || len(got) != 0 {
			t.Errorf("StepEnds with no KAS record = %+v, %v, want none", got, err)
		}
	})
	t.Run("a run with no log answers nothing", func(t *testing.T) {
		got, _, err := newRunLog(testsupport.ChatDB(t, t.TempDir())).stepEnds(t.Context(), "wf1", kas)
		if err != nil || got != nil {
			t.Errorf("StepEnds with no log = %+v, %v, want nil, nil", got, err)
		}
	})
}

// TestRunLog_StepEndsReadsAnEngineEndAsInterruptedAndItsResume pins the grade of a step turn an engine end closed:
// interrupted, never failed, and resumed once the run's log holds a later turn on the step or KAS finished it.
func TestRunLog_StepEndsReadsAnEngineEndAsInterruptedAndItsResume(t *testing.T) {
	t.Parallel()
	step := workflow.PathKey([]string{"wf1", "build"})
	lost := marotte.DefaultFailureReason(marotte.TurnOutcomeInterrupted)
	interrupt := func(t *testing.T, r *runLog) {
		t.Helper()
		openStepTurn(t, r, step)
		c := marotte.ConcludeStopReason(marotte.StopReasonInterrupted)
		c.Reason = lost
		if _, err := r.closeHost(t.Context(), "c-1", c); err != nil {
			t.Fatal(err)
		}
	}
	ends := func(t *testing.T, r *runLog, kas map[string]workflow.StepRecord) map[string]marotte.RunStepEnd {
		t.Helper()
		got, _, err := r.stepEnds(t.Context(), "wf1", kas)
		if err != nil {
			t.Fatalf("StepEnds: %v", err)
		}
		return got
	}
	cases := []struct {
		desc    string
		resume  bool
		kas     map[string]workflow.StepRecord
		resumed bool
	}{
		{"nothing resumed the step", false, map[string]workflow.StepRecord{step: {Status: "paused"}}, false},
		{"KAS's record unread", false, nil, false},
		{"a later turn opened on the step", true, map[string]workflow.StepRecord{step: {Status: "running"}}, true},
		{"KAS completed the step after it", false, map[string]workflow.StepRecord{step: {Status: "completed"}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
			interrupt(t, r)
			if tc.resume {
				openStepTurn(t, r, step)
			}
			want := map[string]marotte.RunStepEnd{
				step: {Outcome: marotte.TurnOutcomeInterrupted, FailureReason: lost, Resumed: tc.resumed},
			}
			if got := ends(t, r, tc.kas); !maps.Equal(got, want) {
				t.Errorf("StepEnds = %+v, want %+v", got, want)
			}
		})
	}
	t.Run("a fresh registry reads the resume off the log on disk", func(t *testing.T) {
		dir := t.TempDir()
		w := newRunLog(testsupport.ChatDB(t, dir))
		interrupt(t, w)
		openStepTurn(t, w, step)
		answerStep(t, w, &translate.RunStep{RunID: "wf1", NodePath: step})
		w.stopReason("wf1", step, marotte.StopReasonEndTurn)
		if _, _, err := w.closeNode(t.Context(), "wf1", step, "completed", "", nil); err != nil {
			t.Fatal(err)
		}
		if got := ends(t, newRunLog(testsupport.ChatDB(t, dir)), map[string]workflow.StepRecord{step: {Status: "completed"}}); len(got) != 0 {
			t.Errorf("StepEnds after the resumed turn completed = %+v, want none", got)
		}
	})
}

// answerStep writes an answer into the step's open turn, so its close is not an empty answer.
func answerStep(t *testing.T, r *runLog, step *translate.RunStep) {
	t.Helper()
	turn := r.turn(step.RunID, step.NodePath)
	if turn == nil {
		t.Fatalf("Setup: %s has no open turn", step.NodePath)
	}
	if _, err := turn.TextDelta(t.Context(), "", "say-answer", "Done."); err != nil {
		t.Fatalf("Setup: answer: %v", err)
	}
}

// openStepTurn opens the step's turn and answers its turn_open, which must be a new one.
func openStepTurn(t *testing.T, r *runLog, path string) *marotte.Entry {
	t.Helper()
	_, opened, err := r.open(t.Context(), &translate.RunStep{RunID: "wf1", NodePath: path}, "c-1")
	if err != nil || opened == nil {
		t.Fatalf("Open(%s) = %v, %v; want a new turn_open", path, opened, err)
	}
	return opened
}

// startOf is the RunStepStart a turn_open names.
func startOf(e *marotte.Entry, ended bool) marotte.RunStepStart {
	return marotte.RunStepStart{StartedAt: time.UnixMilli(e.Ts).UTC().Format(time.RFC3339Nano), Ended: ended}
}

// assertStarts checks the registry's attempt (its start and whether it ended) against want.
func assertStarts(t *testing.T, r *runLog, path string, want marotte.RunStepStart) {
	t.Helper()
	got, err := r.stepStarts(t.Context(), "wf1")
	if err != nil {
		t.Fatalf("StepStarts: %v", err)
	}
	row := got[path]
	if row.StartedAt != want.StartedAt || row.Ended != want.Ended || len(got) != 1 {
		t.Errorf("StepStarts = %+v, want only %s = %+v", got, path, want)
	}
}

// assertScannedStarts checks that a fresh registry's scan of the log agrees with want. Last in a case: opening the
// log closes the live registry's open turns as unterminated.
func assertScannedStarts(t *testing.T, r *runLog, path string, want marotte.RunStepStart) {
	t.Helper()
	assertStarts(t, newRunLog(r.db), path, want)
}

// TestRunLog_StepStartsKeepsAnAttemptAcrossAResume pins that a node's attempt starts at its first turn_open: KAS
// restamps startedAt when it resumes a node, and a reader's clock would restart from that.
func TestRunLog_StepStartsKeepsAnAttemptAcrossAResume(t *testing.T) {
	t.Parallel()
	step := workflow.PathKey([]string{"wf1", "build"})
	t.Run("a resume's node_start on the open turn keeps its start", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
			first := openStepTurn(t, r, step)
			assertStarts(t, r, step, startOf(first, false))
			time.Sleep(time.Minute)
			if _, opened, err := r.open(t.Context(), &translate.RunStep{RunID: "wf1", NodePath: step}, "c-1"); err != nil || opened != nil {
				t.Fatalf("the resume's Open = %v, %v; want the open turn reused", opened, err)
			}
			assertStarts(t, r, step, startOf(first, false))
			assertScannedStarts(t, r, step, startOf(first, false))
		})
	})
	t.Run("the turn after an interruption continues the attempt", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
			first := openStepTurn(t, r, step)
			assertStarts(t, r, step, startOf(first, false))
			time.Sleep(time.Minute)
			if _, err := r.closeHost(t.Context(), "c-1", marotte.ConcludeStopReason(marotte.StopReasonInterrupted)); err != nil {
				t.Fatal(err)
			}
			assertStarts(t, r, step, startOf(first, false))
			time.Sleep(time.Minute)
			openStepTurn(t, r, step)
			assertStarts(t, r, step, startOf(first, false))
			assertScannedStarts(t, r, step, startOf(first, false))
		})
	})
	t.Run("a restart's unterminated turn is continued by the resume's turn", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			dir := t.TempDir()
			first := openStepTurn(t, newRunLog(testsupport.ChatDB(t, dir)), step)
			time.Sleep(time.Minute)
			restarted := newRunLog(testsupport.ChatDB(t, dir))
			openStepTurn(t, restarted, step)
			assertStarts(t, restarted, step, startOf(first, false))
		})
	})
	t.Run("a turn after an ended one starts a new attempt", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
			first := openStepTurn(t, r, step)
			assertStarts(t, r, step, startOf(first, false))
			if _, _, err := r.closeNode(t.Context(), "wf1", step, "failed", "", nil); err != nil {
				t.Fatal(err)
			}
			assertStarts(t, r, step, startOf(first, true))
			time.Sleep(time.Minute)
			retry := openStepTurn(t, r, step)
			assertStarts(t, r, step, startOf(retry, false))
			if _, _, err := r.closeNode(t.Context(), "wf1", step, "completed", "", nil); err != nil {
				t.Fatal(err)
			}
			assertStarts(t, r, step, startOf(retry, true))
			assertScannedStarts(t, r, step, startOf(retry, true))
		})
	})
	t.Run("a fresh registry's step-ends read scans the starts too", func(t *testing.T) {
		dir := t.TempDir()
		w := newRunLog(testsupport.ChatDB(t, dir))
		first := openStepTurn(t, w, step)
		if _, _, err := w.closeNode(t.Context(), "wf1", step, "completed", "", nil); err != nil {
			t.Fatal(err)
		}
		r := newRunLog(testsupport.ChatDB(t, dir))
		if _, _, err := r.stepEnds(t.Context(), "wf1", nil); err != nil {
			t.Fatalf("StepEnds: %v", err)
		}
		assertStarts(t, r, step, startOf(first, true))
	})
	t.Run("a run with no log answers nothing", func(t *testing.T) {
		got, err := newRunLog(testsupport.ChatDB(t, t.TempDir())).stepStarts(t.Context(), "wf1")
		if err != nil || got != nil {
			t.Errorf("StepStarts with no log = %+v, %v, want nil, nil", got, err)
		}
	})
}

func TestRunLog_ANodeCompleteForAClosedPathClosesNothing(t *testing.T) {
	t.Parallel()
	r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
	ctx := t.Context()
	if _, _, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: "s"}, "c-1"); err != nil {
		t.Fatal(err)
	}
	if _, closed, err := r.closeNode(ctx, "wf1", "s", "completed", "", nil); err != nil || !closed {
		t.Fatal(err)
	}
	before := len(runLogEntries(t, r, "wf1"))
	sealed, closed, err := r.closeNode(ctx, "wf1", "s", "completed", "", nil)
	if err != nil || closed || len(sealed) != 0 {
		t.Fatalf("second CloseNode = %v, %v, %v; want nothing closed", len(sealed), closed, err)
	}
	if _, closed, _ := r.closeNode(ctx, "wf-unknown", "s", "completed", "", nil); closed {
		t.Fatal("an unknown run closed a turn")
	}
	if after := len(runLogEntries(t, r, "wf1")); after != before {
		t.Fatalf("the log grew from %d to %d on a no-op close", before, after)
	}
}

func TestRunLog_MeteringFoldsIntoTheOpenTurnAndDropsOtherwise(t *testing.T) {
	t.Parallel()
	r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
	ctx := t.Context()
	if r.meter("wf1", "s", 1, 1) || r.stopReason("wf1", "s", "end_turn") {
		t.Fatal("metering landed on a run with no open turn")
	}
	if _, _, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: "s"}, "c-1"); err != nil {
		t.Fatal(err)
	}
	// Two KAS turns in one step: credits and elapsed sum, the last stop reason wins.
	if !r.meter("wf1", "s", 0.25, 100) || !r.meter("wf1", "s", 0.5, 200) {
		t.Fatal("metering refused on an open turn")
	}
	if !r.stopReason("wf1", "s", "max_tokens") || !r.stopReason("wf1", "s", "end_turn") {
		t.Fatal("stop reason refused on an open turn")
	}
	if _, _, err := r.closeNode(ctx, "wf1", "s", "completed", "", nil); err != nil {
		t.Fatal(err)
	}
	entries := runLogEntries(t, r, "wf1")
	c := closeEntryOf(t, entries[len(entries)-1])
	if c.Credits != 0.75 || c.ElapsedMs != 300 {
		t.Fatalf("aggregate = %v credits, %v ms; want 0.75, 300", c.Credits, c.ElapsedMs)
	}
	if c.Outcome != marotte.TurnOutcomeCompleted || c.StopReasonRaw != string(marotte.StopReasonEndTurn) {
		t.Fatalf("turn_close = {%s %s}; want completed with the last turn_end's stop reason", c.Outcome, c.StopReasonRaw)
	}
	if r.meter("wf1", "s", 1, 1) {
		t.Fatal("a metering frame after node_complete found an aggregate to join")
	}
}

// TestRunLog_ATurnThatFailsOnAThrottleIsRemembered pins the step turn fact the throttled-ask heal reads: the KAS turn
// ended `error` after a transient model error, and nothing has started a new turn since. KAS's node_paused follows
// the failing turn_end, so it must not erase the fact.
func TestRunLog_ATurnThatFailsOnAThrottleIsRemembered(t *testing.T) {
	t.Parallel()
	throttle := marotte.EngineError{Message: "You're sending requests faster than your rate limit allows", ErrorType: "ClientThrottleError", RetryErrorType: "THROTTLING"}
	displayError := func(e marotte.EngineError) func(*runLog) {
		return func(r *runLog) { r.stepError("wf1", "s", e) }
	}
	stop := func(raw marotte.StopReason) func(*runLog) {
		return func(r *runLog) { r.stopReason("wf1", "s", raw) }
	}
	turnStart := func(r *runLog) { r.turnStarted("wf1", "s") }
	nodePaused := func(r *runLog) { r.paused("wf1", "s") }
	cases := []struct {
		name   string
		frames []func(*runLog)
		want   string
	}{
		{"throttle then error stop", []func(*runLog){displayError(throttle), stop(marotte.StopReasonError)}, "ClientThrottleError"},
		{"throttle then node_paused keeps it", []func(*runLog){displayError(throttle), stop(marotte.StopReasonError), nodePaused}, "ClientThrottleError"},
		{"turn_start clears it", []func(*runLog){displayError(throttle), stop(marotte.StopReasonError), nodePaused, turnStart}, ""},
		{"error stop with no display error", []func(*runLog){stop(marotte.StopReasonError)}, ""},
		{"end_turn after a throttle display error", []func(*runLog){displayError(throttle), stop(marotte.StopReasonEndTurn)}, ""},
		{"a throttle in an earlier turn", []func(*runLog){displayError(throttle), turnStart, stop(marotte.StopReasonError)}, ""},
		{"auth error", []func(*runLog){displayError(marotte.EngineError{ErrorType: "TokenExpiredError", RetryErrorType: "CLIENT_ERROR"}), stop(marotte.StopReasonError)}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
			if _, _, err := r.open(t.Context(), &translate.RunStep{RunID: "wf1", NodePath: "s"}, "c-1"); err != nil {
				t.Fatal(err)
			}
			for _, f := range tc.frames {
				f(r)
			}
			code, ok := r.transientFailure("wf1", "s")
			if code != tc.want || ok != (tc.want != "") {
				t.Errorf("transientFailure() = (%q, %v), want (%q, %v)", code, ok, tc.want, tc.want != "")
			}
		})
	}
	t.Run("no open turn", func(t *testing.T) {
		r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
		if r.stepError("wf1", "s", throttle) {
			t.Error("stepError() landed on a run with no open turn")
		}
		if code, ok := r.transientFailure("wf1", "s"); ok {
			t.Errorf("transientFailure() = (%q, true) with no open turn, want not ok", code)
		}
	})
}

func TestRunLog_AnUnmappedStatusKeepsTheStatusAsTheRawStop(t *testing.T) {
	t.Parallel()
	r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
	ctx := t.Context()
	if _, _, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: "s"}, "c-1"); err != nil {
		t.Fatal(err)
	}
	r.stopReason("wf1", "s", "end_turn")
	if _, _, err := r.closeNode(ctx, "wf1", "s", "aborted", "", nil); err != nil {
		t.Fatal(err)
	}
	entries := runLogEntries(t, r, "wf1")
	if c := closeEntryOf(t, entries[len(entries)-1]); c.StopReasonRaw != "aborted" {
		t.Fatalf("stop_reason_raw = %q, want the unmapped status itself", c.StopReasonRaw)
	}
}

func TestRunLog_ABetweenTurnsAppendLandsAfterThePathsNewestClosedTurn(t *testing.T) {
	t.Parallel()
	r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
	ctx := t.Context()
	late := &marotte.Entry{ID: "call-1:result", Kind: marotte.EntryKindToolResult, Payload: json.RawMessage(`{"status":"completed"}`)}
	if ok, err := r.appendAfterClosed(ctx, "wf1", "a", late); ok || err != nil {
		t.Fatalf("AppendAfterClosed on an unknown run = %v, %v; want false", ok, err)
	}
	turnA, _, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: "a"}, "c-1")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := r.appendAfterClosed(ctx, "wf1", "a", late); ok || err != nil {
		t.Fatalf("AppendAfterClosed while the path is open = %v, %v; want false", ok, err)
	}
	if _, _, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: "b"}, "c-1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.closeNode(ctx, "wf1", "a", "completed", "", nil); err != nil {
		t.Fatal(err)
	}
	// The late frame for path a lands after a's close, not the open b's.
	if ok, err := r.appendAfterClosed(ctx, "wf1", "a", late); !ok || err != nil {
		t.Fatalf("AppendAfterClosed after the close = %v, %v; want true", ok, err)
	}
	entries := runLogEntries(t, r, "wf1")
	last := entries[len(entries)-1]
	if last.Turn != turnA.ID() || last.Kind != marotte.EntryKindToolResult {
		t.Fatalf("late entry landed in turn %q as %s; want %q", last.Turn, last.Kind, turnA.ID())
	}
	var closeSeq uint64
	for _, e := range entries {
		if e.Turn == turnA.ID() && e.Kind == marotte.EntryKindTurnClose {
			closeSeq = e.Seq
		}
	}
	if last.Seq != closeSeq+1 {
		t.Fatalf("late entry seq = %d, want the close's %d plus one", last.Seq, closeSeq)
	}
}

func TestRunLog_CloseRunClosesEveryOpenTurnAndDropsHostWhenTerminal(t *testing.T) {
	t.Parallel()
	r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
	ctx := t.Context()
	for _, p := range []string{"par/b1", "par/b2"} {
		if _, _, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: p}, "c-1"); err != nil {
			t.Fatal(err)
		}
	}
	c := runOutcome("failed")
	sealed, err := r.closeRunTurns(ctx, "wf1", c, false)
	if err != nil || len(sealed) != 2 {
		t.Fatalf("CloseRun(non-terminal) = %d sealed, %v; want the two closers", len(sealed), err)
	}
	if _, _, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: "par/b3"}, "c-9"); err != nil {
		t.Fatal(err)
	}
	if hostOf(r, "wf1") != "c-1" {
		t.Fatal("a non-terminal run_complete dropped the host")
	}
	if _, err := r.closeRunTurns(ctx, "wf1", c, true); err != nil {
		t.Fatal(err)
	}
	if open := r.openSeqs("wf1"); open != nil {
		t.Fatalf("after the terminal close open=%v; want none", open)
	}
	if _, _, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: "par/b4"}, "c-9"); err != nil {
		t.Fatal(err)
	}
	if hostOf(r, "wf1") != "c-9" {
		t.Fatal("the terminal close kept the host; a re-entered step must record its own")
	}
	for _, e := range runLogEntries(t, r, "wf1") {
		if e.Kind == marotte.EntryKindTurnClose && closeEntryOf(t, e).Outcome != marotte.TurnOutcomeFailed {
			t.Fatalf("closer %s carries %s, want failed", e.Turn, closeEntryOf(t, e).Outcome)
		}
	}
	if _, err := r.closeRunTurns(ctx, "wf-unknown", c, true); err != nil {
		t.Fatalf("CloseRun on an unknown run = %v, want nil", err)
	}
}

func TestRunLog_TheDeathArmClosesTheDeadHostsRunsOnly(t *testing.T) {
	t.Parallel()
	r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
	ctx := t.Context()
	if _, _, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: "s"}, "c-1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.open(ctx, &translate.RunStep{RunID: "wf2", NodePath: "s"}, "c-2"); err != nil {
		t.Fatal(err)
	}
	c := marotte.ConcludeStopReason(marotte.StopReasonInterrupted)
	out, err := r.closeHost(ctx, "c-1", c)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || len(out["wf1"]) != 1 {
		t.Fatalf("CloseHost = %v, want wf1's one closer", out)
	}
	if r.turn("wf1", "s") != nil || r.turn("wf2", "s") == nil {
		t.Fatal("the death arm closed the wrong run's turn")
	}
	if c := closeEntryOf(t, runLogEntries(t, r, "wf1")[1]); c.Outcome != marotte.TurnOutcomeInterrupted {
		t.Fatalf("outcome = %s, want interrupted", c.Outcome)
	}
	if _, _, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: "s2"}, "c-9"); err != nil {
		t.Fatal(err)
	}
	if hostOf(r, "wf1") != "c-1" {
		t.Fatal("the death arm dropped the host; a re-entered step must find it")
	}
}

func TestRunLog_DeleteClosesCancelledTombstonesAndRemovesLast(t *testing.T) {
	t.Parallel()
	r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
	ctx := t.Context()
	turn, _, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: "s"}, "c-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := turn.TextDelta(ctx, "", "say-1", "hello"); err != nil {
		t.Fatal(err)
	}
	sealed, err := r.delete(ctx, "wf1")
	if err != nil {
		t.Fatal(err)
	}
	if got := kinds(sealedEntries(sealed)); len(got) != 2 || got[0] != marotte.EntryKindText || got[1] != marotte.EntryKindTurnClose {
		t.Fatalf("Delete sealed %v, want the held text then the closer", got)
	}
	entries := runLogEntries(t, r, "wf1")
	if c := closeEntryOf(t, entries[len(entries)-1]); c.Outcome != marotte.TurnOutcomeCancelled {
		t.Fatalf("outcome = %s, want cancelled", c.Outcome)
	}
	if open := r.openSeqs("wf1"); open != nil {
		t.Fatalf("Delete left the maps populated: %v", open)
	}
	// A frame after the cancel meets the tombstone.
	if _, _, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: "s2"}, "c-1"); !errors.Is(err, errRunLogRemoved) {
		t.Fatalf("Open after Delete = %v, want errRunLogRemoved", err)
	}
	if _, err := r.appendAfterClosed(ctx, "wf1", "s", &marotte.Entry{Kind: marotte.EntryKindToolResult, Payload: json.RawMessage(`{}`)}); !errors.Is(err, errRunLogRemoved) {
		t.Fatalf("AppendAfterClosed after Delete = %v, want errRunLogRemoved", err)
	}
	if l, err := r.log(ctx, "wf1"); l != nil || err != nil {
		t.Fatalf("Log after Delete = %v, %v; want nil", l, err)
	}
}

func TestRunLog_AReadOpensAnEarlierProcesssLogAndMakesNone(t *testing.T) {
	t.Parallel()
	r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
	ctx := t.Context()
	if l, err := r.log(ctx, "wf-none"); l != nil || err != nil {
		t.Fatalf("Log(unknown) = %v, %v; want nil, nil", l, err)
	}
	if logs := runLogIDs(t, r.db); len(logs) != 0 {
		t.Fatalf("a read made the logs %v", logs)
	}
	turn, _, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: "s"}, "c-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.closeNode(ctx, "wf1", "s", "completed", "", nil); err != nil {
		t.Fatal(err)
	}
	// A second registry over the same store, as the next process.
	fresh := newRunLog(r.db)
	l, err := fresh.log(ctx, "wf1")
	if err != nil || l == nil {
		t.Fatalf("Log(existing) = %v, %v; want the log", l, err)
	}
	if rows := l.RailRows(); len(rows) != 0 {
		t.Fatalf("RailRows = %d rows, want 0: a turn with no content is undrawn", len(rows))
	}
	entries, err := l.SnapshotTurns([]string{turn.ID()}, 0).Entries(ctx)
	if err != nil || len(entries) == 0 {
		t.Fatalf("the step's turn = %v, %v; want the reopened log to hold it", entries, err)
	}
}

func TestRunLog_OpenSeqsTracksTheNewestSealedSeq(t *testing.T) {
	t.Parallel()
	r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
	ctx := t.Context()
	turn, _, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: "s"}, "c-1")
	if err != nil {
		t.Fatal(err)
	}
	if got := r.openSeqs("wf1"); got[turn.ID()] != 0 {
		t.Fatalf("OpenSeqs before any seal = %v, want 0", got)
	}
	if _, err := turn.TextDelta(ctx, "", "say-1", "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := turn.ToolCall(ctx, "", &marotte.EntryToolCall{ID: "call-1"}); err != nil {
		t.Fatal(err)
	}
	// Text sealed at seq 1, the tool_call at 2.
	if got := r.openSeqs("wf1"); got[turn.ID()] != 2 {
		t.Fatalf("OpenSeqs after two seals = %v, want 2", got)
	}
}

func sealedEntries(s []turnlog.Sealed) []marotte.Entry {
	out := make([]marotte.Entry, len(s))
	for i, x := range s {
		out[i] = *x.Entry
	}
	return out
}

// The counter advances outside the lock, so a stamp read from it can run ahead of the served entries.
func TestRunLog_StepTurnsStampCertifiesTheServedEntries(t *testing.T) {
	t.Parallel()
	r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
	ctx := t.Context()
	turn, _, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: "root/step", SessionID: "sess-a"}, "c-1")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := turn.ModelSwitched(ctx, &marotte.EntryModelSwitched{From: "m-old", To: "m-new"}); err != nil {
		t.Fatalf("ModelSwitched: %v", err)
	}
	// A seal after the read: the counter moves, the page does not.
	rec := r.runs["wf1"].open["root/step"]
	served := rec.seq.Load()
	rec.seq.Store(served + 1)

	entries, open, stamps, found, err := r.stepTurns(ctx, "wf1", "root/step")
	if err != nil || !found {
		t.Fatalf("stepTurns = found %v, err %v; want the path's turn", found, err)
	}
	if got := kinds(entries); len(got) != 2 || got[1] != marotte.EntryKindModelSwitched {
		t.Fatalf("entries = %v, want [turn_open model_switched]", got)
	}
	if len(open) != 0 {
		t.Fatalf("open = %v, want none (every lane sealed)", open)
	}
	if len(stamps) != 1 {
		t.Fatalf("stamps = %v, want the one run_turn stamp", stamps)
	}
	want := turnVersion(turn.ID(), entries[len(entries)-1].Seq)
	if stamps[0].Version != want {
		t.Fatalf("run_turn stamp version = %q, want %q (the newest served seq, %d), not the record's counter %d",
			stamps[0].Version, want, served, served+1)
	}
}

// A non-plain workflow id names no log.
func TestRunLog_RefusesAWorkflowIDThatIsNotAPlainName(t *testing.T) {
	t.Parallel()
	r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
	for _, id := range []string{"../chats", "wf/1", "wf 1", "."} {
		if _, err := r.log(t.Context(), id); !errors.Is(err, errRunIDInvalid) {
			t.Errorf("Log(%q) err = %v, want errRunIDInvalid", id, err)
		}
		if _, _, err := r.open(t.Context(), &translate.RunStep{RunID: id, NodePath: "step", SessionID: "sess"}, "c1"); !errors.Is(err, errRunIDInvalid) {
			t.Errorf("Open(%q) err = %v, want errRunIDInvalid", id, err)
		}
	}
	if logs := runLogIDs(t, r.db); len(logs) != 0 {
		t.Errorf("the refusals made the logs %v, want none", logs)
	}
}

// A step's last words with no send_message call are its trailing prose run: KAS continues a refused reply on the
// fallback model, so an applied fallback sits inside the run, and a decline, a tool call or a delegate's entry ends it.
func TestLastWords_TakesTheTrailingProseRunAcrossAnAppliedFallback(t *testing.T) {
	t.Parallel()
	text := func(s string) entryRow {
		return entryRow{kind: marotte.EntryKindText, payload: marotte.EntryText{Text: s}}
	}
	applied := entryRow{kind: marotte.EntryKindModelFallback, payload: marotte.EntryModelFallback{
		From: "model-a-5", To: "model-b-5", Scope: marotte.ModelFallbackScopeSession, Trigger: "refusal",
	}}
	declined := entryRow{kind: marotte.EntryKindModelFallback, payload: marotte.EntryModelFallback{
		From: "model-a-5", Trigger: "availability", Reason: "noServedTarget",
	}}
	targetless := entryRow{kind: marotte.EntryKindModelFallback, payload: marotte.EntryModelFallback{From: "model-a-5", Trigger: "refusal"}}
	declinedTarget := entryRow{kind: marotte.EntryKindModelFallback, payload: marotte.EntryModelFallback{
		From: "model-a-5", To: "model-b-5", Trigger: "refusal", Reason: "noServedTarget",
	}}
	subagent := entryRow{kind: marotte.EntryKindModelFallback, payload: marotte.EntryModelFallback{
		From: "model-a-5", Trigger: "availability", Reason: "noServedTarget", Subagent: true,
	}}
	call := entryRow{kind: marotte.EntryKindToolCall, payload: marotte.EntryToolCall{ID: "c1", Title: "Read", Kind: marotte.ToolKindRead}}
	result := entryRow{kind: marotte.EntryKindToolResult, payload: marotte.EntryToolResult{Status: marotte.ToolCompleted}}
	delegate := entryRow{kind: marotte.EntryKindText, lane: "sub-1", payload: marotte.EntryText{Text: "A delegate's report."}}
	sent := entryRow{kind: marotte.EntryKindToolCall, payload: marotte.EntryToolCall{
		ID: "c2", Title: "Send Message", Kind: marotte.ToolKindOther,
		Input: json.RawMessage(`{"message":"Which branch?","severity":"warning"}`),
	}}
	cases := []struct {
		name string
		rows []entryRow
		want string
	}{
		{
			"an applied fallback joins the refused text to its continuation",
			[]entryRow{call, result, text("Here is the first half"), applied, text(" and the second half.")},
			"Here is the first half\n\nand the second half.",
		},
		{"a decline ends the run", []entryRow{text("a"), declined, text("b")}, "b"},
		{"a fallback with neither target nor reason ends the run", []entryRow{text("a"), targetless, text("b")}, "b"},
		{"a decline naming a target ends the run", []entryRow{text("a"), declinedTarget, text("b")}, "b"},
		{"a sub-agent's fallback stays inside the run", []entryRow{text("a"), subagent, text("b")}, "a\n\nb"},
		{"a tool call before the fallback ends the run", []entryRow{text("a"), call, result, applied, text("b")}, "b"},
		{"a delegate's text is not the step's", []entryRow{text("a"), call, delegate, result}, "a"},
		{"a delegate's entry ends the run", []entryRow{text("a"), delegate, text("b")}, "b"},
		{"blank text neither joins nor ends the run", []entryRow{text("a"), text("  "), applied, text("b")}, "a\n\nb"},
		{"a send_message call outranks any prose", []entryRow{text("a"), sent, text("b"), applied, text("c")}, "Which branch?"},
		{"no prose", []entryRow{call, result}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			turn := []marotte.Entry{entryOf(t, "t1", 0, marotte.EntryKindTurnOpen, "t1:open", "", marotte.EntryTurnOpen{})}
			for i, r := range c.rows {
				turn = append(turn, entryOf(t, "t1", uint64(i+1), r.kind, r.id, r.lane, r.payload))
			}
			if got := lastWords(turn); got != c.want {
				t.Errorf("lastWords = %q, want %q", got, c.want)
			}
		})
	}
}

// A step's hook_update on a run's chat session lands in entries.jsonl as the chat's
// hook card, and survives the step's turn closing.
func TestRunLog_RecordsAStepsHook(t *testing.T) {
	t.Parallel()
	h, _ := messageHub(t, marotte.RunStatusRunning, marotte.RunNodeStatusRunning)
	update, _ := json.Marshal(map[string]any{
		"sessionUpdate": "session_info_update",
		"_meta": map[string]any{"kiro": map[string]any{
			"kind": "hook_update",
			"hook": map[string]any{
				"hookId": "h1", "operationId": "op-1", "name": "lint", "status": "completed",
				"output": map[string]any{"result": map[string]any{"output": "2 errors\n", "exitCode": 1}},
			},
			"workflow": map[string]any{
				"workflowId": "wf_1", "nodeId": "review", "nodePath": []any{"root", "review"}, "type": "step",
			},
		}},
	})
	params, _ := json.Marshal(map[string]any{"sessionId": "sess_step", "update": json.RawMessage(update)})
	h.handleRunStepFrame(t.Context(), "wf_1", &marotte.RPCResponse{Method: marotte.MethodSessionUpdate, Params: params})
	h.runs.RunNodeComplete(t.Context(), "wf_1", reviewSegments, "completed", "")

	var hooks []marotte.EntryToolCall
	for _, e := range runLogEntries(t, h.runs.log, "wf_1") {
		if e.Kind != marotte.EntryKindToolCall {
			continue
		}
		var c marotte.EntryToolCall
		if err := json.Unmarshal(e.Payload, &c); err != nil {
			t.Fatalf("decode tool_call %s: %v", e.Payload, err)
		}
		hooks = append(hooks, c)
	}
	if len(hooks) != 1 {
		t.Fatalf("run log tool_call entries = %+v, want the step's one hook card", hooks)
	}
	got := hooks[0]
	if got.ID != "hook-op-1" || got.Kind != marotte.ToolKindHook || got.Title != "Hook fired: lint" ||
		got.Status != marotte.ToolFailed || got.Output != "2 errors\n" {
		t.Errorf("run log hook card = %+v, want hook-op-1, kind hook, Hook fired: lint, failed, its output", got)
	}
	kinds, _ := runTurnsAt(t, h, reviewPath)
	if len(kinds) != 1 || !slices.Contains(kinds[0], marotte.EntryKindToolCall) {
		t.Errorf("review step turns = %v, want the hook card inside its one turn", kinds)
	}
}

// hostOf is the chat workflowID's run records as its host, "" for none.
func hostOf(r *runLog, workflowID string) marotte.ChatID {
	r.mu.Lock()
	defer r.mu.Unlock()
	if rec := r.runs[workflowID]; rec != nil {
		return rec.host
	}
	return ""
}

// A step's displayed model error reaches its persisted close: the class, and the gateway source when the
// organization's gateway answered the failed call.
func TestRunLog_AStepsGatewayErrorReachesItsClose(t *testing.T) {
	t.Parallel()
	r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
	step := &translate.RunStep{RunID: "wf1", NodePath: "root/step", SessionID: "sess-a"}
	if _, _, err := r.open(t.Context(), step, "c-1"); err != nil {
		t.Fatal(err)
	}
	e := marotte.EngineError{ErrorType: "GatewayKeyRejectedError", RetryErrorType: "CLIENT_ERROR", Source: marotte.EngineSourceGateway}
	if !r.stepError("wf1", "root/step", e) || !r.stopReason("wf1", "root/step", marotte.StopReasonError) {
		t.Fatal("Setup: the step's error found no open turn")
	}
	if _, closed, err := r.closeNode(t.Context(), "wf1", "root/step", string(marotte.RunStatusFailed), "", nil); !closed || err != nil {
		t.Fatalf("closeNode = %v, %v; want the step closed", closed, err)
	}
	var c marotte.EntryTurnClose
	for _, entry := range runLogEntries(t, r, "wf1") {
		if entry.Kind == marotte.EntryKindTurnClose {
			c = closeEntryOf(t, entry)
		}
	}
	if c.EngineErrorSource != marotte.EngineSourceGateway || c.EngineErrorClass == "" {
		t.Errorf("turn_close = %+v, want the gateway source and the engine error class", c)
	}
}
