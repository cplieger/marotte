package marotte

import (
	"reflect"
	"testing"
)

// Rows that go out in one prompt are one turn: a row behind them waits for one, its arrow stops that turn, and each of
// them is shown with the wait of the entry it goes with.
func TestRunViewOf_JoinedRowsAreOneTurn(t *testing.T) {
	row := func(id string, state RunEntryState) RunEntry {
		return RunEntry{ID: id, Kind: RunKindRow, State: state, Origin: RunFromPrompt, Row: &QueuedPrompt{ID: id, Text: id}}
	}
	second := row("m-2", RunStarting)
	second.Joined = true
	joined := RunViewOf([]RunEntry{row("m-1", RunStarting), second, row("m-3", RunPending)}, 7)
	alone := RunViewOf([]RunEntry{row("m-1", RunStarting), row("m-3", RunPending)}, 7)

	if len(joined.Entries) != 3 || joined.Entries[1].ID != "m-2" || joined.Entries[1].Wait != alone.Entries[0].Wait {
		t.Fatalf("entries = %+v, want m-2 behind m-1 with its wait", joined.Entries)
	}
	joined.Entries = append(joined.Entries[:1], joined.Entries[2:]...)
	if !reflect.DeepEqual(joined, alone) {
		t.Errorf("with a joined row the view is\n%+v\nwant, but for that row,\n%+v", joined, alone)
	}
}
