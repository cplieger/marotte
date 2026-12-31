package chat

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
)

// A run list a previous process left is settled at the log's first open in this one: a row a turn already opened is
// pruned, every other row is held.
func TestQueue_OpenPrunesSentAndHoldsRest(t *testing.T) {
	dir := t.TempDir()
	first, err := openStore(t, dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	openPromptTurn(t, first, "c1", "m-sent")
	if _, err := first.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Run = []marotte.RunEntry{rowEntry("m-sent", marotte.RunPending), rowEntry("m-wait", marotte.RunPaused)}
		return true
	}); err != nil {
		t.Fatalf("seed queue: %v", err)
	}
	// Opened in this process, so the rows the same process queued stay sendable.
	if c, _, _ := first.Lookup(t.Context(), "c1"); len(c.Run) != 2 || c.Run[1].State == marotte.RunHeld {
		t.Fatalf("queue in the writing process = %+v, want both rows, none held", c.Run)
	}

	second, err := openStore(t, dir)
	if err != nil {
		t.Fatalf("NewStore (restart): %v", err)
	}
	if _, err := second.All(t.Context(), "c1"); err != nil {
		t.Fatalf("All: %v", err)
	}

	c, _, _ := second.Lookup(t.Context(), "c1")
	if len(c.Run) != 1 || c.Run[0].ID != "m-wait" || c.Run[0].State != marotte.RunHeld {
		t.Errorf("queue after a restart = %+v, want only m-wait, held", c.Run)
	}
}

// Rows that went out as one prompt are pruned together when marotte stopped before the list could forget them, and all are
// held when it stopped before their turn opened.
func TestQueue_OpenSettlesEveryRowOfAJoinedPrompt(t *testing.T) {
	for name, opened := range map[string]bool{"its turn opened": true, "its turn never opened": false} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			first, err := openStore(t, dir)
			if err != nil {
				t.Fatalf("NewStore: %v", err)
			}
			openPromptTurn(t, first, "c1", "m-before")
			if opened {
				if _, err := first.OpenTurn(t.Context(), "c1", &TurnSpec{
					Source: marotte.TurnOpenNamePrompt,
					Prompt: &marotte.EntryPrompt{ID: "m-both", Text: "one, two", Parts: []marotte.PromptPart{{ID: "m-1", Text: "one"}, {ID: "m-2", Text: "two"}}},
				}, nil); err != nil {
					t.Fatalf("OpenTurn: %v", err)
				}
			}
			if _, err := first.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
				c.Run = []marotte.RunEntry{rowEntry("m-1", marotte.RunStarting), rowEntry("m-2", marotte.RunPending)}
				return true
			}); err != nil {
				t.Fatalf("seed queue: %v", err)
			}

			second, err := openStore(t, dir)
			if err != nil {
				t.Fatalf("NewStore (restart): %v", err)
			}
			if _, err := second.All(t.Context(), "c1"); err != nil {
				t.Fatalf("All: %v", err)
			}
			c, _, _ := second.Lookup(t.Context(), "c1")
			if want := map[bool]int{true: 0, false: 2}[opened]; len(c.Run) != want {
				t.Errorf("queue after a restart = %+v, want %d rows", c.Run, want)
			}
		})
	}
}

// A revert a previous process listed and its Compact call's running mark have no process to run them, so the first
// open drops both, and the writing process keeps its own.
func TestQueue_OpenDropsAPreviousProcesssRevertAndCompactCall(t *testing.T) {
	dir := t.TempDir()
	first, err := openStore(t, dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	openPromptTurn(t, first, "c1", "m-sent")
	if _, err := first.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Run = []marotte.RunEntry{{ID: "revert-1", Kind: marotte.RunKindRevert, State: marotte.RunRunning}}
		c.Compacting = true
		return true
	}); err != nil {
		t.Fatalf("seed the revert and the call: %v", err)
	}
	if c, _, _ := first.Lookup(t.Context(), "c1"); len(c.Run) != 1 || !c.Compacting {
		t.Fatal("the writing process lost its own revert or call")
	}

	second, err := openStore(t, dir)
	if err != nil {
		t.Fatalf("NewStore (restart): %v", err)
	}
	if _, err := second.All(t.Context(), "c1"); err != nil {
		t.Fatalf("All: %v", err)
	}
	c, _, _ := second.Lookup(t.Context(), "c1")
	if len(c.Run) != 0 {
		t.Errorf("run list after a restart = %+v, want no revert", c.Run)
	}
	if c.Compacting || c.Header().Compacting {
		t.Error("the header still says a compaction runs after a restart, which no call ever ends")
	}
}

// Only a Compact call's running mark left by a previous process is cleared at the first open, so the header stops
// showing a compaction nothing runs.
func TestQueue_OpenClearsAPreviousProcesssCompactCallAlone(t *testing.T) {
	dir := t.TempDir()
	first, err := openStore(t, dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	openPromptTurn(t, first, "c1", "m-sent")
	if _, err := first.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Run, c.Compacting = nil, true
		return true
	}); err != nil {
		t.Fatalf("seed the call: %v", err)
	}

	second, err := openStore(t, dir)
	if err != nil {
		t.Fatalf("NewStore (restart): %v", err)
	}
	if _, err := second.All(t.Context(), "c1"); err != nil {
		t.Fatalf("All: %v", err)
	}
	if c, _, _ := second.Lookup(t.Context(), "c1"); c.Compacting {
		t.Error("the running mark outlived the process that ran the call")
	}
}

// An open whose settling fails publishes no log, so the next open settles the
// queue instead of finding a cached log and leaving the rows sendable.
func TestQueue_AFailedSettleIsRetriedAtTheNextOpen(t *testing.T) {
	dir := t.TempDir()
	first, err := openStore(t, dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	openPromptTurn(t, first, "c1", "m-sent")
	if _, err := first.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Run = []marotte.RunEntry{rowEntry("m-wait", marotte.RunPaused)}
		return true
	}); err != nil {
		t.Fatalf("seed queue: %v", err)
	}
	second, err := openStore(t, dir)
	if err != nil {
		t.Fatalf("NewStore (restart): %v", err)
	}
	orig := readRows
	t.Cleanup(func() { readRows = orig })
	readRows = func(*store.Log, context.Context, *store.Range) ([]store.Row, error) {
		return nil, errors.New("planted")
	}
	if _, err := second.All(t.Context(), "c1"); err == nil {
		t.Fatal("All with the log unreadable = nil error, want the settle failure")
	}
	readRows = orig
	if _, err := second.All(t.Context(), "c1"); err != nil {
		t.Fatalf("All after the log is readable again: %v", err)
	}

	c, _, _ := second.Lookup(t.Context(), "c1")
	if len(c.Run) != 1 || c.Run[0].State != marotte.RunHeld {
		t.Errorf("queue after a failed then a good open = %+v, want m-wait held", c.Run)
	}
}

// rowEntry is a queued row on a run list.
func rowEntry(id string, state marotte.RunEntryState) marotte.RunEntry {
	return marotte.RunEntry{ID: id, Kind: marotte.RunKindRow, State: state, Row: &marotte.QueuedPrompt{ID: id, Text: id}}
}

// A steer handed to kiro-cli when the process ended abruptly, before the transcript's read entry or the orderly
// shutdown note, keeps its id, words, sender and typed record: the next process's first open writes its dropped entry
// before the run list forgets the row, so recall still finds the words the reader typed. A row a batch read entry
// already names in its Resends was read, so it gets no dropped entry.
func TestQueue_OpenKeepsAnAbruptlyLostSteersRecord(t *testing.T) {
	dir := t.TempDir()
	first, err := openStore(t, dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	turn := openPromptTurn(t, first, "c1", "m-sent")
	readBatch, err := json.Marshal(marotte.EntrySteer{
		Text: "batched", Origin: marotte.SteerOriginUser, State: marotte.SteerStateRead,
		Resends: []string{marotte.SteerIDFor("m-batched")}, Typed: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Append(t.Context(), "c1", &marotte.Entry{
		ID: "steer-probe-1", Turn: turn, Kind: marotte.EntryKindSteer, Payload: readBatch,
	}); err != nil {
		t.Fatalf("append the batch read entry: %v", err)
	}
	batched := marotte.RunEntry{
		ID: "m-batched", Kind: marotte.RunKindRow, State: marotte.RunInKAS, Origin: marotte.RunFromPrompt,
		Row: &marotte.QueuedPrompt{ID: "m-batched", Text: "batched", Typed: true},
	}
	typed := marotte.RunEntry{
		ID: "m-steer", Kind: marotte.RunKindRow, State: marotte.RunInKAS, Origin: marotte.RunFromPrompt,
		Row: &marotte.QueuedPrompt{ID: "m-steer", Text: "and this", Typed: true},
	}
	offered := marotte.RunEntry{
		ID: "m-api", Kind: marotte.RunKindRow, State: marotte.RunOffered, Origin: marotte.RunFromPrompt,
		Row: &marotte.QueuedPrompt{ID: "m-api", Text: "from grelot", Caller: &marotte.Caller{Label: "grelot"}},
	}
	if _, err := first.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Run = []marotte.RunEntry{typed, offered, batched}
		return true
	}); err != nil {
		t.Fatalf("seed the run list: %v", err)
	}

	second, err := openStore(t, dir)
	if err != nil {
		t.Fatalf("NewStore (restart): %v", err)
	}
	entries, err := second.All(t.Context(), "c1")
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	got := map[string]marotte.EntrySteer{}
	for i := range entries {
		var s marotte.EntrySteer
		if entries[i].Kind == marotte.EntryKindSteer && json.Unmarshal(entries[i].Payload, &s) == nil {
			got[entries[i].ID] = s
		}
	}
	if s, ok := got[marotte.SteerIDFor("m-steer")]; !ok || !s.Typed || s.Text != "and this" || s.Origin != marotte.SteerOriginUser {
		t.Errorf("typed steer after an abrupt restart = %+v (found %v), want the user's typed words", s, ok)
	}
	if s, ok := got[marotte.SteerIDFor("m-api")]; !ok || s.Typed || s.Caller == nil || s.Caller.Label != "grelot" {
		t.Errorf("API steer after an abrupt restart = %+v (found %v), want its caller and no typed record", s, ok)
	}
	if s, ok := got[marotte.SteerIDFor("m-batched")]; ok {
		t.Errorf("a row the batch read entry names got a dropped entry %+v, want none: it was read", s)
	}
	c, found, err := second.Lookup(t.Context(), "c1")
	if err != nil || !found {
		t.Fatalf("Lookup after the restart = found %v, err %v; want the chat", found, err)
	}
	if len(c.Run) != 0 {
		t.Errorf("run list after the restart = %+v, want the handed steers gone", c.Run)
	}

	// A later open of the same log writes nothing twice.
	third, err := openStore(t, dir)
	if err != nil {
		t.Fatalf("NewStore (second restart): %v", err)
	}
	again, _ := third.All(t.Context(), "c1")
	if len(again) != len(entries) {
		t.Errorf("a second restart wrote %d entries, want none", len(again)-len(entries))
	}
}
