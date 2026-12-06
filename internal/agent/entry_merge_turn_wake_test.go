package agent

import (
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

// The record's turn_wake names what this process saw before the wake, which a replay that only says the turn was
// agent-initiated cannot, so the merge keeps the record's, in its place at the head of the wake turn.
func TestMergeEntries_AWakeTurnKeepsItsTurnWake(t *testing.T) {
	t.Parallel()
	wake := marotte.EntryTurnWake{
		Reason: marotte.WakeReasonRunFinished, Run: "wf_7c3a9e1f0b2d4a58", RunName: "nightly-report",
		RunStatus: marotte.RunStatusCompleted,
	}
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, nil),
		entryRow{kind: marotte.EntryKindTurnWake, id: "T1:e1", payload: wake},
		textRow("S", "", "The nightly report run finished; reading its results."),
		placeholderClose("T1:e3"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		textRow("S", "", "The nightly report run finished; reading its results. All green."),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, _ := mergeEntries(record, projected, "sid-1")
	if len(merged) != 1 {
		t.Fatalf("merged %d turns, want the one wake turn:\n%s", len(merged), dumpMerged(merged))
	}
	if n := countKind(merged[0], marotte.EntryKindTurnWake); n != 1 {
		t.Fatalf("the merged turn holds %d turn_wake entries, want 1:\n%s", n, dumpMerged(merged))
	}
	if e := merged[0].Entries[1]; e.Kind != marotte.EntryKindTurnWake {
		t.Errorf("entry 1 is %s, want the turn_wake right after the turn_open:\n%s", e.Kind, dumpMerged(merged))
	}
	var got marotte.EntryTurnWake
	decodePayload(t, entryIn(t, merged[0], marotte.EntryKindTurnWake), &got)
	if got.Run != wake.Run || got.RunStatus != wake.RunStatus || got.RunName != wake.RunName {
		t.Errorf("turn_wake = %+v, want the record's %+v", got, wake)
	}
}

func TestMergeEntries_ARunNamedSurvivesTheReplayMerge(t *testing.T) {
	t.Parallel()
	named := marotte.EntryRunNamed{Run: "wf_7c3a9e1f0b2d4a58", Name: "nightly-report"}
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, nil),
		entryRow{kind: marotte.EntryKindTurnWake, id: "T1:e1", payload: marotte.EntryTurnWake{
			Reason: marotte.WakeReasonRunFinished, Run: named.Run, RunStatus: marotte.RunStatusCompleted,
		}},
		textRow("S", "", "Reading the results."),
		entryRow{kind: marotte.EntryKindRunNamed, id: "T1:e3", payload: named},
		placeholderClose("T1:e4"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		textRow("S", "", "Reading the results."),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, _ := mergeEntries(record, projected, "sid-1")
	if len(merged) != 1 || countKind(merged[0], marotte.EntryKindRunNamed) != 1 {
		t.Fatalf("merged turns hold no single run_named, want the record's:\n%s", dumpMerged(merged))
	}
	var got marotte.EntryRunNamed
	decodePayload(t, entryIn(t, merged[0], marotte.EntryKindRunNamed), &got)
	if got != named {
		t.Errorf("run_named = %+v, want the record's %+v", got, named)
	}
}

// A replayed wake pairs with the live one, so the turn holds one; the replay's check-in names a wake the live path
// took for a job's end, as it does when the check-in row reached the chat before this process started.
func TestMergeEntries_AReplayedWakePairsWithTheLiveOne(t *testing.T) {
	t.Parallel()
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, nil),
		entryRow{kind: marotte.EntryKindTurnWake, id: "T1:e1", payload: marotte.EntryTurnWake{Reason: marotte.WakeReasonJobEnded}},
		textRow("S", "", "The build is still running; leaving it."),
		placeholderClose("T1:e3"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		entryRow{kind: marotte.EntryKindTurnWake, id: "P1:e1", payload: marotte.EntryTurnWake{Reason: marotte.WakeReasonJobCheckIn}},
		textRow("S", "", "The build is still running; leaving it."),
		closeRow("P1:e2", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, _ := mergeEntries(record, projected, "sid-1")
	if len(merged) != 1 || countKind(merged[0], marotte.EntryKindTurnWake) != 1 {
		t.Fatalf("merged turns hold no single turn_wake, want one:\n%s", dumpMerged(merged))
	}
	var got marotte.EntryTurnWake
	decodePayload(t, entryIn(t, merged[0], marotte.EntryKindTurnWake), &got)
	if got.Reason != marotte.WakeReasonJobCheckIn {
		t.Errorf("turn_wake reason = %q, want job_check_in", got.Reason)
	}
}

// With no local record of the wake turn, the replay's wake is the only account of why it ran.
func TestMergeEntries_AReplayedWakeFillsAnEmptyRecord(t *testing.T) {
	t.Parallel()
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, nil),
		entryRow{kind: marotte.EntryKindTurnWake, id: "P1:e1", payload: marotte.EntryTurnWake{Reason: marotte.WakeReasonJobCheckIn}},
		textRow("S", "", "The build is still running; leaving it."),
		closeRow("P1:e2", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, _ := mergeEntries(nil, projected, "sid-1")
	if len(merged) != 1 || countKind(merged[0], marotte.EntryKindTurnWake) != 1 {
		t.Fatalf("merged turns hold no single turn_wake, want the replay's:\n%s", dumpMerged(merged))
	}
	again, changed := mergeEntries(mergedAsRecord(merged), projected, "sid-1")
	if changed || countKind(again[0], marotte.EntryKindTurnWake) != 1 {
		t.Errorf("a second merge changed=%v, want an unchanged turn with one turn_wake:\n%s", changed, dumpMerged(again))
	}
}
