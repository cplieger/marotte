package agent

import (
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

func hookRow(id string, status marotte.ToolStatus) entryRow {
	return entryRow{
		kind:    marotte.EntryKindToolCall,
		id:      id,
		payload: marotte.EntryToolCall{ID: id, Title: "Hook fired: gate", Kind: marotte.ToolKindHook, Status: status},
	}
}

// TestMergeEntries_ATrailingLostAttemptsHookGoesToACarrierAfterTheTurn pins a blocked attempt after the last turn
// that the record lost: KAS replays its hook after that turn closed, and with no recorded attempt to own it the card
// goes into a closed carrier after the turn, never into the turn it followed. A second merge changes nothing.
func TestMergeEntries_ATrailingLostAttemptsHookGoesToACarrierAfterTheTurn(t *testing.T) {
	t.Parallel()
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, &marotte.EntryPrompt{ID: "m-1", Text: "go"}),
		bindRow("T1:e1", "kas-1", "sid-1"),
		textRow("S", "", "answer"),
		liveClose("T1:e2", marotte.TurnOutcomeCompleted, "end_turn"),
	)}
	proj := projTurn(t, "P1",
		openRow("P1", 0, &marotte.EntryPrompt{ID: "kas-1", Text: "go"}),
		textRow("S", "", "answer"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
		hookRow("hook-late", marotte.ToolFailed),
	)
	proj.HooksAfter = []translate.ReplayedHook{{CardID: "hook-late", HookID: "/w/.kiro/hooks/gate.json#hook-0"}}
	projected := []translate.ProjectedTurn{proj}

	merged, _ := mergeEntries(record, projected, "sid-1")
	if len(merged) != 2 {
		t.Fatalf("merged %d turns, want the turn and a carrier after it:\n%s", len(merged), dumpMerged(merged))
	}
	if got := idsOfKind(merged[0].Entries, marotte.EntryKindToolCall); len(got) != 0 {
		t.Errorf("the turn holds cards %q, want none", got)
	}
	if c := closesOf(t, merged[1].Entries); len(c) != 1 || !c[0].Carrier {
		t.Errorf("the second turn's close = %+v, want one carrier close", c)
	}
	if got := idsOfKind(merged[1].Entries, marotte.EntryKindToolCall); !slices.Equal(got, []string{"hook-late"}) {
		t.Errorf("the carrier holds cards %q, want the late hook", got)
	}
	again, changed := mergeEntries(mergedAsRecord(merged), projected, "sid-1")
	if changed {
		t.Errorf("a second merge changed the transcript:\nfirst:\n%s\nsecond:\n%s", dumpMerged(merged), dumpMerged(again))
	}
}
