package agent

import (
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

// assertStableMerge merges first's transcript again and fails when the second merge moves anything.
func assertStableMerge(t *testing.T, first []mergedTurn, projected []translate.ProjectedTurn) {
	t.Helper()
	again, changed := mergeEntries(mergedAsRecord(first), projected, "sid-1")
	if changed || dumpMerged(again) != dumpMerged(first) {
		t.Errorf("a second merge changed the transcript:\nfirst:\n%s\nsecond:\n%s", dumpMerged(first), dumpMerged(again))
	}
}

// TestMergeEntries_ALostEntryStaysInsideItsTurnsCloser pins that a twin filed after the record's closer (a job end
// that outlived the turn) never drags a lost entry the replay holds before its own closer past the record's closer.
func TestMergeEntries_ALostEntryStaysInsideItsTurnsCloser(t *testing.T) {
	t.Parallel()
	end := marotte.EntryJobEnded{JobID: "7", End: marotte.BackgroundJobEnd{Status: marotte.BackgroundJobCompleted}}
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, &marotte.EntryPrompt{ID: "m-1", Text: "go"}),
		bindRow("T1:e1", "kas-1", "sid-1"),
		textRow("A", "", "first"),
		liveClose("T1:e2", marotte.TurnOutcomeCompleted, "end_turn"),
		entryRow{kind: marotte.EntryKindJobEnded, id: marotte.JobEndedID("7"), payload: end},
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, &marotte.EntryPrompt{ID: "kas-1", Text: "go"}),
		entryRow{kind: marotte.EntryKindJobEnded, id: marotte.JobEndedID("7"), payload: end},
		textRow("A", "", "first"),
		textRow("X", "", "lost"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, _ := mergeEntries(record, projected, "sid-1")
	if len(merged) != 1 {
		t.Fatalf("merged %d turns, want 1:\n%s", len(merged), dumpMerged(merged))
	}
	want := []string{"T1", "T1:e1", "A", "X", "T1:e2", marotte.JobEndedID("7")}
	if got := idsOf(merged[0]); !slices.Equal(got, want) {
		t.Errorf("merged order = %q, want %q:\n%s", got, want, dumpMerged(merged))
	}
	assertStableMerge(t, merged, projected)
}

// TestMergeEntries_ATwinPastTheCloserLeavesALostEntryBetweenItsNeighbours pins that a twin the record filed after
// its closer never moves a lost entry past a twin KAS replayed after it inside the turn.
func TestMergeEntries_ATwinPastTheCloserLeavesALostEntryBetweenItsNeighbours(t *testing.T) {
	t.Parallel()
	end := marotte.EntryJobEnded{JobID: "7", End: marotte.BackgroundJobEnd{Status: marotte.BackgroundJobCompleted}}
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, &marotte.EntryPrompt{ID: "m-1", Text: "go"}),
		bindRow("T1:e1", "kas-1", "sid-1"),
		textRow("A", "", "first"),
		textRow("B", "", "second"),
		liveClose("T1:e2", marotte.TurnOutcomeCompleted, "end_turn"),
		entryRow{kind: marotte.EntryKindJobEnded, id: marotte.JobEndedID("7"), payload: end},
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, &marotte.EntryPrompt{ID: "kas-1", Text: "go"}),
		entryRow{kind: marotte.EntryKindJobEnded, id: marotte.JobEndedID("7"), payload: end},
		textRow("A", "", "first"),
		textRow("X", "", "lost"),
		textRow("B", "", "second"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, _ := mergeEntries(record, projected, "sid-1")
	if len(merged) != 1 {
		t.Fatalf("merged %d turns, want 1:\n%s", len(merged), dumpMerged(merged))
	}
	want := []string{"T1", "T1:e1", "A", "X", "B", "T1:e2", marotte.JobEndedID("7")}
	if got := idsOf(merged[0]); !slices.Equal(got, want) {
		t.Errorf("merged order = %q, want %q:\n%s", got, want, dumpMerged(merged))
	}
	assertStableMerge(t, merged, projected)
}

// TestMergeEntries_AnInTurnTwinOutOfOrderLeavesALostEntryBetweenItsNeighbours pins that a twin KAS replayed out of
// record order inside the turn never moves a lost entry past the surviving neighbours it sits between.
func TestMergeEntries_AnInTurnTwinOutOfOrderLeavesALostEntryBetweenItsNeighbours(t *testing.T) {
	t.Parallel()
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, &marotte.EntryPrompt{ID: "m-1", Text: "go"}),
		bindRow("T1:e1", "kas-1", "sid-1"),
		textRow("A", "", "first"),
		textRow("B", "", "second"),
		textRow("C", "", "third"),
		liveClose("T1:e2", marotte.TurnOutcomeCompleted, "end_turn"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, &marotte.EntryPrompt{ID: "kas-1", Text: "go"}),
		textRow("C", "", "third"),
		textRow("A", "", "first"),
		textRow("X", "", "lost"),
		textRow("B", "", "second"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, _ := mergeEntries(record, projected, "sid-1")
	if len(merged) != 1 {
		t.Fatalf("merged %d turns, want 1:\n%s", len(merged), dumpMerged(merged))
	}
	want := []string{"T1", "T1:e1", "A", "X", "B", "C", "T1:e2"}
	if got := idsOf(merged[0]); !slices.Equal(got, want) {
		t.Errorf("merged order = %q, want %q:\n%s", got, want, dumpMerged(merged))
	}
	assertStableMerge(t, merged, projected)
}

// TestMergeEntries_ALostWakeLandsAheadOfTheSettlementItCaused pins the opening prefix: a lost turn_wake goes right
// after the turn's opening metadata, ahead of the live-only steer_delivered its wake settled, as the live path files it.
func TestMergeEntries_ALostWakeLandsAheadOfTheSettlementItCaused(t *testing.T) {
	t.Parallel()
	delivered := marotte.SteerDeliveredID(marotte.WorkflowMessageIDPrefix + "1")
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, nil),
		entryRow{
			kind: marotte.EntryKindSteerDelivered, id: delivered,
			payload: marotte.EntrySteerDelivered{SteerID: marotte.WorkflowMessageIDPrefix + "1"},
		},
		textRow("S", "", "Reading the step's report."),
		placeholderClose("T1:e2"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		entryRow{kind: marotte.EntryKindTurnWake, id: "P1:e1", payload: marotte.EntryTurnWake{Reason: marotte.WakeReasonStepMessage}},
		textRow("S", "", "Reading the step's report."),
		closeRow("P1:e2", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, _ := mergeEntries(record, projected, "sid-1")
	if len(merged) != 1 {
		t.Fatalf("merged %d turns, want 1:\n%s", len(merged), dumpMerged(merged))
	}
	if e := merged[0].Entries[1]; e.Kind != marotte.EntryKindTurnWake {
		t.Errorf("entry 1 is %s %s, want the lost turn_wake ahead of the settlement:\n%s", e.Kind, e.ID, dumpMerged(merged))
	}
	assertStableMerge(t, merged, projected)
}

// TestMergeEntries_ALostFirstHookLandsAheadOfTheSurvivingSecond pins a partial hook run: the blocked attempt's
// lost first card is restored before the surviving second, in the order KAS ran them.
func TestMergeEntries_ALostFirstHookLandsAheadOfTheSurvivingSecond(t *testing.T) {
	t.Parallel()
	record := []recordTurn{
		recTurn(t, "T0",
			openRow("T0", 1, &marotte.EntryPrompt{ID: "m-0", Text: "blocked"}),
			hookRow("hook-1", marotte.ToolFailed),
			closeRow("T0:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeFailed, FailureKind: marotte.FailureKindPromptBlocked}),
		),
		recTurn(t, "T1",
			openRow("T1", 2, &marotte.EntryPrompt{ID: "m-1", Text: "go"}),
			bindRow("T1:e1", "kas-1", "sid-1"),
			hookRow("hook-2", marotte.ToolCompleted),
			hookRow("hook-3", marotte.ToolCompleted),
			textRow("S", "", "answer"),
			liveClose("T1:e2", marotte.TurnOutcomeCompleted, "end_turn"),
		),
	}
	proj := projTurn(t, "P1",
		hookRow("hook-0", marotte.ToolCompleted),
		hookRow("hook-1", marotte.ToolFailed),
		hookRow("hook-2", marotte.ToolCompleted),
		hookRow("hook-3", marotte.ToolCompleted),
		openRow("P1", 0, &marotte.EntryPrompt{ID: "kas-1", Text: "go"}),
		textRow("S", "", "answer"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)
	const lint, gate = "/w/.kiro/hooks/lint.json#hook-0", "/w/.kiro/hooks/gate.json#hook-0"
	proj.HooksBefore = []translate.ReplayedHook{
		{CardID: "hook-0", HookID: lint},
		{CardID: "hook-1", HookID: gate, CouldHalt: true},
		{CardID: "hook-2", HookID: lint},
		{CardID: "hook-3", HookID: gate},
	}
	projected := []translate.ProjectedTurn{proj}

	merged, _ := mergeEntries(record, projected, "sid-1")
	if len(merged) != 2 {
		t.Fatalf("merged %d turns, want the attempt and the turn:\n%s", len(merged), dumpMerged(merged))
	}
	if got := idsOfKind(merged[0].Entries, marotte.EntryKindToolCall); !slices.Equal(got, []string{"hook-0", "hook-1"}) {
		t.Errorf("the blocked attempt holds cards %q, want hook-0 then hook-1:\n%s", got, dumpMerged(merged))
	}
	if got := idsOfKind(merged[1].Entries, marotte.EntryKindToolCall); !slices.Equal(got, []string{"hook-2", "hook-3"}) {
		t.Errorf("the accepted turn holds cards %q, want its own two:\n%s", got, dumpMerged(merged))
	}
	assertStableMerge(t, merged, projected)
}

// TestMergeEntries_ALostHookStaysInsideItsAttemptsCloser pins that a surviving card the record filed after the
// attempt's closer never draws a restored card past that closer: it goes ahead of the closer, as the live path files it.
func TestMergeEntries_ALostHookStaysInsideItsAttemptsCloser(t *testing.T) {
	t.Parallel()
	record := []recordTurn{
		recTurn(t, "T0",
			openRow("T0", 1, &marotte.EntryPrompt{ID: "m-0", Text: "blocked"}),
			closeRow("T0:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeFailed, FailureKind: marotte.FailureKindPromptBlocked}),
			hookRow("hook-1", marotte.ToolFailed),
		),
		recTurn(t, "T1",
			openRow("T1", 2, &marotte.EntryPrompt{ID: "m-1", Text: "go"}),
			bindRow("T1:e1", "kas-1", "sid-1"),
			hookRow("hook-2", marotte.ToolCompleted),
			hookRow("hook-3", marotte.ToolCompleted),
			textRow("S", "", "answer"),
			liveClose("T1:e2", marotte.TurnOutcomeCompleted, "end_turn"),
		),
	}
	proj := projTurn(t, "P1",
		hookRow("hook-0", marotte.ToolCompleted),
		hookRow("hook-1", marotte.ToolFailed),
		hookRow("hook-2", marotte.ToolCompleted),
		hookRow("hook-3", marotte.ToolCompleted),
		openRow("P1", 0, &marotte.EntryPrompt{ID: "kas-1", Text: "go"}),
		textRow("S", "", "answer"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)
	const lint, gate = "/w/.kiro/hooks/lint.json#hook-0", "/w/.kiro/hooks/gate.json#hook-0"
	proj.HooksBefore = []translate.ReplayedHook{
		{CardID: "hook-0", HookID: lint},
		{CardID: "hook-1", HookID: gate, CouldHalt: true},
		{CardID: "hook-2", HookID: lint},
		{CardID: "hook-3", HookID: gate},
	}
	projected := []translate.ProjectedTurn{proj}

	merged, _ := mergeEntries(record, projected, "sid-1")
	if len(merged) != 2 {
		t.Fatalf("merged %d turns, want the attempt and the turn:\n%s", len(merged), dumpMerged(merged))
	}
	if got, want := idsOf(merged[0]), []string{"T0", "hook-0", "T0:e1", "hook-1"}; !slices.Equal(got, want) {
		t.Errorf("the blocked attempt is %q, want %q:\n%s", got, want, dumpMerged(merged))
	}
	assertStableMerge(t, merged, projected)
}
