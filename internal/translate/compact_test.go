package translate

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// compactionUpdateFrame is KAS's compaction_update for compaction id (its compactionUpdate builder): a non-empty
// summary rides as one text block.
func compactionUpdateFrame(t *testing.T, id, status, summary string) json.RawMessage {
	t.Helper()
	update := map[string]any{"sessionUpdate": "compaction_update", "compactionId": id, "status": status}
	if summary != "" {
		update["summary"] = []map[string]any{{"type": "text", "text": summary}}
	}
	return mustJSON(t, update)
}

func entriesOfKind(entries []marotte.Entry, kind marotte.EntryKind) []marotte.Entry {
	var got []marotte.Entry
	for _, e := range entries {
		if e.Kind == kind {
			got = append(got, e)
		}
	}
	return got
}

func compactionsOf(t *testing.T, entries []marotte.Entry) []marotte.EntryCompaction {
	t.Helper()
	var out []marotte.EntryCompaction
	for _, e := range entriesOfKind(entries, marotte.EntryKindCompaction) {
		var p marotte.EntryCompaction
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			t.Fatalf("decode compaction %q: %v", e.ID, err)
		}
		out = append(out, p)
	}
	return out
}

func compactionFailuresOf(t *testing.T, entries []marotte.Entry) []marotte.EntryCompactionFailed {
	t.Helper()
	var out []marotte.EntryCompactionFailed
	for _, e := range entriesOfKind(entries, marotte.EntryKindCompactionFailed) {
		var p marotte.EntryCompactionFailed
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			t.Fatalf("decode compaction_failed %q: %v", e.ID, err)
		}
		out = append(out, p)
	}
	return out
}

// entryKinds is the entries' kinds in seal order: the shape a mid-turn compaction is
// judged on, since where the summary sits is log position and nothing else.
func entryKinds(entries []marotte.Entry) []marotte.EntryKind {
	kinds := make([]marotte.EntryKind, 0, len(entries))
	for _, e := range entries {
		kinds = append(kinds, e.Kind)
	}
	return kinds
}

func errorPayloads(t *testing.T, events *[]marotte.ServerEvent) []marotte.ErrorPayload {
	t.Helper()
	var got []marotte.ErrorPayload
	for _, e := range *events {
		if e.Type != marotte.EventError {
			continue
		}
		p, ok := e.Payload.(marotte.ErrorPayload)
		if !ok {
			t.Fatalf("EventError payload type = %T, want marotte.ErrorPayload", e.Payload)
		}
		got = append(got, p)
	}
	return got
}

func countCompactionStarted(events *[]marotte.ServerEvent) int {
	n := 0
	for _, e := range *events {
		if e.Type == marotte.EventCompactionStarted {
			n++
		}
	}
	return n
}

// A cancelled compaction is a quiet no-op: no entry, no row, no toast, nothing on the wire.
func TestCompactionUpdate_CancelledIsBenign(t *testing.T) {
	deps, events, store := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))

	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "cancelled", ""), FrameAttribution{})

	if got := deps.between["c1"]; len(got) != 0 {
		t.Errorf("between-turns entries = %v, want none (cancel is benign)", entryKinds(got))
	}
	if got := deps.chatEntries("c1"); len(got) != 0 {
		t.Errorf("turn entries = %v, want none (cancel is benign)", entryKinds(got))
	}
	if len(deps.compactionFailures) != 0 {
		t.Errorf("CompactionFailed calls = %+v, want none", deps.compactionFailures)
	}
	if len(*events) != 0 {
		t.Errorf("broadcasts = %d, want 0 (cancel is a silent no-op)", len(*events))
	}
	if c, _, _ := store.Lookup(t.Context(), "c1"); c.CompactionWatermark != "" {
		t.Errorf("CompactionWatermark = %q, want empty (no compaction occurred)", c.CompactionWatermark)
	}
}

// A completed update with no start heard lands the entry after the newest turn's close, the watermark names it, and
// the host hears it once the entry was written.
func TestCompactionUpdate_ACompletedUpdateWithNoStartLandsTheEntry(t *testing.T) {
	deps, events, store := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))

	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "completed", "history summary"), FrameAttribution{})

	between := deps.between["c1"]
	if got := entryKinds(between); len(got) != 1 || got[0] != marotte.EntryKindCompaction {
		t.Fatalf("between-turns entries = %v, want just the compaction", got)
	}
	if got := compactionsOf(t, between); got[0].Summary != "history summary" {
		t.Errorf("compaction summary = %q, want %q", got[0].Summary, "history summary")
	}
	wantID := marotte.CompactionEntryID([]byte("history summary"), 1)
	if between[0].ID != wantID {
		t.Errorf("compaction entry id = %q, want the summary-derived %q", between[0].ID, wantID)
	}
	if c, _, _ := store.Lookup(t.Context(), "c1"); c.CompactionWatermark != wantID {
		t.Errorf("CompactionWatermark = %q, want the compaction entry's id %q", c.CompactionWatermark, wantID)
	}
	if !hasEntryAppended(events, marotte.EntryKindCompaction) {
		t.Errorf("no entry_appended{compaction} on the wire; events = %d", len(*events))
	}
	if !slices.Equal(deps.compactionsAtObserve, []int{1}) {
		t.Errorf("compaction entries at each ObserveCompactionCompleted = %v, want one call that found the entry written", deps.compactionsAtObserve)
	}
	if p := errorPayloads(t, events); len(p) != 0 {
		t.Errorf("EventError broadcasts = %+v, want none on success", p)
	}
}

// A compaction that started with no turn of the chat open files after the turn newest at its start, where KAS stores
// its summary and a reload replays the separator, though a turn kiro-cli opened is running when it commits.
func TestCompactionUpdate_AnAtRestCompactionFilesAfterItsStartingTurn(t *testing.T) {
	deps, events, store := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))
	first := deps.turns.chatTurn("c1")
	closeChatTurn(t, deps, "c1")

	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "in_progress", ""), FrameAttribution{})
	advancing := deps.turns.chatTurn("c1")
	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "completed", "history summary"), FrameAttribution{})

	wantID := marotte.CompactionEntryID([]byte("history summary"), 1)
	filed := entriesOfKind(deps.turns.entriesOf(first), marotte.EntryKindCompaction)
	if len(filed) != 1 || filed[0].ID != wantID {
		t.Fatalf("compactions filed in the starting turn %s = %v, want one with id %q", first.ID(), filed, wantID)
	}
	if got := entriesOfKind(deps.turns.entriesOf(advancing), marotte.EntryKindCompaction); len(got) != 0 {
		t.Errorf("the advancing turn %s holds %d compactions, want none", advancing.ID(), len(got))
	}
	var announced []string
	for _, e := range *events {
		if p, ok := e.Payload.(marotte.EntryAppendedPayload); ok && p.Entry.Kind == marotte.EntryKindCompaction {
			announced = append(announced, p.Entry.Turn)
		}
	}
	if !slices.Equal(announced, []string{first.ID()}) {
		t.Errorf("entry_appended{compaction} turns = %v, want [%s]", announced, first.ID())
	}
	if c, _, _ := store.Lookup(t.Context(), "c1"); c.CompactionWatermark != wantID {
		t.Errorf("CompactionWatermark = %q, want %q", c.CompactionWatermark, wantID)
	}
	if deps.completionsObserved != 1 {
		t.Errorf("ObserveCompactionCompleted calls = %d, want 1", deps.completionsObserved)
	}
}

// A terminal for another compaction id leaves an at-rest compaction's anchor in place.
func TestCompactionUpdate_AStrayTerminalKeepsTheAtRestAnchor(t *testing.T) {
	deps, _, _ := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))
	first := deps.turns.chatTurn("c1")
	closeChatTurn(t, deps, "c1")

	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "in_progress", ""), FrameAttribution{})
	deps.turns.chatTurn("c1")
	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-9", "cancelled", ""), FrameAttribution{})
	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "completed", "history summary"), FrameAttribution{})

	if got := entriesOfKind(deps.turns.entriesOf(first), marotte.EntryKindCompaction); len(got) != 1 {
		t.Errorf("compactions filed in the starting turn %s = %d, want 1", first.ID(), len(got))
	}
}

// A compaction that started inside the chat's own turn seals that turn's lanes and sits in it.
func TestCompactionUpdate_AnInTurnCompactionStaysInItsTurn(t *testing.T) {
	inTurn := func(t *testing.T, deps *baseDeps, tr *Translator) {
		t.Helper()
		turn := deps.turns.chatTurn("c1")
		if _, err := turn.TextDelta(t.Context(), "", "say-1", "before the compaction"); err != nil {
			t.Fatalf("stage the open text: %v", err)
		}
		tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "in_progress", ""), FrameAttribution{})
		tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "completed", "history summary"), FrameAttribution{})
		want := []marotte.EntryKind{marotte.EntryKindText, marotte.EntryKindCompaction}
		if got := entryKinds(deps.turns.entriesOf(turn)); !slices.Equal(got, want) {
			t.Errorf("turn %s holds %v, want %v (the open text sealed ahead of the summary)", turn.ID(), got, want)
		}
	}
	t.Run("alone", func(t *testing.T) {
		deps, _, _ := depsWithStore(t, "c1")
		inTurn(t, deps, New(rolesOf(deps)))
	})
	t.Run("after an at-rest start", func(t *testing.T) {
		deps, _, _ := depsWithStore(t, "c1")
		tr := New(rolesOf(deps))
		first := deps.turns.chatTurn("c1")
		closeChatTurn(t, deps, "c1")
		tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-0", "in_progress", ""), FrameAttribution{})
		inTurn(t, deps, tr)
		if got := entriesOfKind(deps.turns.entriesOf(first), marotte.EntryKindCompaction); len(got) != 0 {
			t.Errorf("the earlier at-rest start's turn %s took %d compactions, want none", first.ID(), len(got))
		}
	})
}

// A summary in several text blocks lands as their concatenation.
func TestCompactionUpdate_JoinsTheSummarysTextBlocks(t *testing.T) {
	deps, _, _ := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))
	frame := mustJSON(t, map[string]any{
		"sessionUpdate": "compaction_update", "compactionId": "cmp-1", "status": "completed",
		"summary": []map[string]any{{"type": "text", "text": "first "}, {"type": "text", "text": "second"}},
	})

	tr.HandleCompactionUpdate(t.Context(), "c1", frame, FrameAttribution{})

	if got := compactionsOf(t, deps.between["c1"]); len(got) != 1 || got[0].Summary != "first second" {
		t.Errorf("compactions = %+v, want one summarized %q", got, "first second")
	}
}

// A landed summary sets the watermark and leaves the usage alone: KAS's next published figure replaces it.
func TestCompactionUpdate_ALandedCompactionLeavesTheFigureToKAS(t *testing.T) {
	deps, _, store := depsWithStore(t, "c1")
	if _, err := store.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Usage = marotte.Usage{ContextPct: new(93.0), ContextSize: 200000, Credits: 1.5}
		return true
	}); err != nil {
		t.Fatalf("seed usage: %v", err)
	}
	tr := New(rolesOf(deps))

	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "completed", "history summary"), FrameAttribution{})

	c, _, _ := store.Lookup(t.Context(), "c1")
	if u := c.Usage; contextPctOf(u) != 93 || u.ContextSize != 200000 || u.Credits != 1.5 {
		t.Errorf("usage after the summary = %+v, want {pct 93, size 200000, credits 1.5} kept", u)
	}
	if c.CompactionWatermark == "" {
		t.Error("CompactionWatermark is empty after a landed summary, want it set")
	}
}

// A mid-turn compaction seals every lane first, so it sits where it happened.
func TestCompactionUpdate_SealsTheLanesBeforeTheEntry(t *testing.T) {
	deps, events, store := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))
	turn := deps.turns.chatTurn("c1")
	if _, err := turn.TextDelta(t.Context(), "", "say-1", "before the compaction"); err != nil {
		t.Fatalf("stage the open text: %v", err)
	}

	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "completed", "history summary"), FrameAttribution{})

	sealed := deps.chatEntries("c1")
	want := []marotte.EntryKind{marotte.EntryKindText, marotte.EntryKindCompaction}
	if got := entryKinds(sealed); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("sealed entries = %v, want %v (the open text seals ahead of the summary)", got, want)
	}
	var text marotte.EntryText
	if err := json.Unmarshal(sealed[0].Payload, &text); err != nil || text.Text != "before the compaction" {
		t.Errorf("sealed text = %q (%v), want the pre-compaction prose", text.Text, err)
	}
	if deps.turns.closed(turn) {
		t.Error("the turn closed on a compaction; only the turn end closes it")
	}
	if open := turn.OpenEntries(); len(open) != 0 {
		t.Errorf("open entries after the seal = %d, want 0", len(open))
	}
	c, _, _ := store.Lookup(t.Context(), "c1")
	if c.CompactionWatermark != sealed[1].ID {
		t.Errorf("CompactionWatermark = %q, want the compaction entry's id %q", c.CompactionWatermark, sealed[1].ID)
	}
	if got := deps.between["c1"]; len(got) != 0 {
		t.Errorf("between-turns entries = %v, want none while a turn is open", entryKinds(got))
	}
	if !hasEntryAppended(events, marotte.EntryKindCompaction) {
		t.Errorf("no entry_appended{compaction} on the wire; events = %d", len(*events))
	}

	// The rest of the turn opens a fresh entry rather than re-extending the sealed one.
	if _, err := turn.TextDelta(t.Context(), "", "say-1", "after"); err != nil {
		t.Fatalf("stage the follow-on text: %v", err)
	}
	if open := turn.OpenEntries(); len(open) != 1 || open[0].Text != "after" {
		t.Errorf("open entries after the follow-on delta = %+v, want one holding %q", open, "after")
	}
	if got := deps.chatEntries("c1"); len(got) != 2 {
		t.Errorf("sealed entries after the follow-on delta = %d, want still 2", len(got))
	}
}

// A tool call still in flight does not hold the compaction back: its result is an
// entry of its own and lands in the turn after the summary.
func TestCompactionUpdate_AToolCallInFlightStillLandsAfterTheEntry(t *testing.T) {
	deps, _, _ := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))
	turn := deps.turns.chatTurn("c1")
	if _, err := turn.ToolCall(t.Context(), "", &marotte.EntryToolCall{ID: "t-1", Status: marotte.ToolInProgress}); err != nil {
		t.Fatalf("stage the tool call: %v", err)
	}

	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "completed", "history summary"), FrameAttribution{})
	if _, err := turn.ToolResult(t.Context(), "", "t-1", &marotte.EntryToolResult{Status: marotte.ToolCompleted}); err != nil {
		t.Fatalf("settle the tool call: %v", err)
	}

	want := []marotte.EntryKind{marotte.EntryKindToolCall, marotte.EntryKindCompaction, marotte.EntryKindToolResult}
	got := entryKinds(deps.chatEntries("c1"))
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Errorf("sealed entries = %v, want %v", got, want)
	}
}

// A failed compaction inside a turn is an entry of that turn, with no watermark move, and the host hears it for the
// turn it landed in.
func TestCompactionUpdate_FailureLandsInTheTurnWithoutAWatermark(t *testing.T) {
	deps, events, store := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))
	turn := deps.turns.chatTurn("c1")
	if _, err := turn.TextDelta(t.Context(), "", "say-1", "mid-reply"); err != nil {
		t.Fatalf("stage the open text: %v", err)
	}

	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "in_progress", ""), FrameAttribution{})
	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "failed", ""), FrameAttribution{})

	want := []marotte.EntryKind{marotte.EntryKindText, marotte.EntryKindCompactionFailed}
	sealed := deps.chatEntries("c1")
	if got := entryKinds(sealed); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("sealed entries = %v, want %v", got, want)
	}
	if deps.turns.closed(turn) {
		t.Error("the turn closed on a failed compaction; only the turn end closes it")
	}
	if c, _, _ := store.Lookup(t.Context(), "c1"); c.CompactionWatermark != "" {
		t.Errorf("CompactionWatermark = %q, want empty (nothing was compacted)", c.CompactionWatermark)
	}
	if !hasEntryAppended(events, marotte.EntryKindCompactionFailed) {
		t.Errorf("no entry_appended{compaction_failed} on the wire; events = %d", len(*events))
	}
	if want := (compactionFailure{chatID: "c1", turnID: turn.ID(), detail: "compaction failed"}); len(deps.compactionFailures) != 1 || deps.compactionFailures[0] != want {
		t.Errorf("CompactionFailed calls = %+v, want one naming the turn it landed in, %+v", deps.compactionFailures, want)
	}
}

// A compaction that started at rest and failed after a newer turn opened (a workflow's wake during a press) files
// its row after the turn it started from, seals nothing of the newer turn, and bounds no turn.
func TestCompactionUpdate_AnAtRestFailureStaysWithItsStartingTurn(t *testing.T) {
	deps, events, _ := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))
	first := deps.turns.chatTurn("c1")
	closeChatTurn(t, deps, "c1")

	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "in_progress", ""), FrameAttribution{})
	wake := deps.turns.chatTurn("c1")
	if _, err := wake.TextDelta(t.Context(), "", "say-1", "mid-reply"); err != nil {
		t.Fatalf("stage the wake's open text: %v", err)
	}
	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "failed", ""), FrameAttribution{})

	if got := compactionFailuresOf(t, deps.turns.entriesOf(first)); len(got) != 1 {
		t.Fatalf("compaction_failed rows in the starting turn %s = %d, want 1", first.ID(), len(got))
	}
	if got := deps.turns.entriesOf(wake); len(got) != 0 {
		t.Errorf("the wake turn %s sealed %v, want nothing: its open text stays open", wake.ID(), entryKinds(got))
	}
	if len(deps.compactionFailures) != 0 {
		t.Errorf("CompactionFailed calls = %+v, want none: the wake turn is not the compaction's", deps.compactionFailures)
	}
	if p := errorPayloads(t, events); len(p) != 1 || !p[0].TurnScoped {
		t.Errorf("toasts = %+v, want one turn-scoped", p)
	}
}

// A compaction that started in a turn and ended after that turn closed and another opened files its outcome in the
// turn it started in, seals nothing of the newer turn, and bounds no turn.
func TestCompactionUpdate_AnOutcomeAfterItsTurnClosedStaysWithThatTurn(t *testing.T) {
	for _, status := range []string{"completed", "failed"} {
		t.Run(status, func(t *testing.T) {
			deps, _, _ := depsWithStore(t, "c1")
			tr := New(rolesOf(deps))
			started := deps.turns.chatTurn("c1")
			tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "in_progress", ""), FrameAttribution{})
			closeChatTurn(t, deps, "c1")
			next := deps.turns.chatTurn("c1")
			if _, err := next.TextDelta(t.Context(), "", "say-1", "mid-reply"); err != nil {
				t.Fatalf("stage the next turn's open text: %v", err)
			}

			tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", status, "history summary"), FrameAttribution{})

			kinds := entryKinds(deps.turns.entriesOf(started))
			if want := map[string]marotte.EntryKind{"completed": marotte.EntryKindCompaction, "failed": marotte.EntryKindCompactionFailed}[status]; !slices.Contains(kinds, want) {
				t.Errorf("the starting turn %s holds %v, want a %s", started.ID(), kinds, want)
			}
			if got := deps.turns.entriesOf(next); len(got) != 0 {
				t.Errorf("the next turn %s sealed %v, want nothing", next.ID(), entryKinds(got))
			}
			if len(deps.compactionFailures) != 0 {
				t.Errorf("CompactionFailed calls = %+v, want none: the open turn is not the compaction's", deps.compactionFailures)
			}
		})
	}
}

// A Compact press's compaction belongs to the turn newest when the press called, even when a workflow's wake opened a
// turn before its start was heard: its failure files after that turn, seals nothing of the wake and bounds no turn,
// and both its start and its outcome are named the press's.
func TestCompactionUpdate_APressFailureStaysWithThePressTurnPastAnEarlyWake(t *testing.T) {
	deps, _, _ := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))
	first := deps.turns.chatTurn("c1")
	closeChatTurn(t, deps, "c1")

	press, end := tr.BeginPressCompaction(t.Context(), "c1")
	wake := deps.turns.chatTurn("c1")
	if _, err := wake.TextDelta(t.Context(), "", "say-1", "mid-reply"); err != nil {
		t.Fatalf("stage the wake's open text: %v", err)
	}
	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-p", "in_progress", ""), FrameAttribution{})
	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-p", "failed", ""), FrameAttribution{})
	end()

	if got := compactionFailuresOf(t, deps.turns.entriesOf(first)); len(got) != 1 {
		t.Fatalf("compaction_failed rows after the press's turn %s = %d, want 1", first.ID(), len(got))
	}
	if got := deps.turns.entriesOf(wake); len(got) != 0 {
		t.Errorf("the wake turn %s sealed %v, want nothing", wake.ID(), entryKinds(got))
	}
	if len(deps.compactionFailures) != 0 {
		t.Errorf("CompactionFailed calls = %+v, want none: the wake is not the compaction's", deps.compactionFailures)
	}
	if !slices.Equal(deps.pressCompactions, []string{"cmp-p"}) {
		t.Errorf("starts named the press's = %v, want [cmp-p]", deps.pressCompactions)
	}
	if want := (endedCompaction{id: "cmp-p", outcome: CompactionOutcomeFailed, press: press}); press == 0 || len(deps.compactionsEnded) != 1 || deps.compactionsEnded[0] != want {
		t.Errorf("ObserveCompactionEnded = %+v, want %+v", deps.compactionsEnded, want)
	}
}

// Once the press's call returned, a compaction that starts is not the press's.
func TestCompactionUpdate_AStartAfterThePressEndedIsNotThePresss(t *testing.T) {
	deps, _, _ := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))
	deps.turns.chatTurn("c1")
	closeChatTurn(t, deps, "c1")

	_, end := tr.BeginPressCompaction(t.Context(), "c1")
	end()
	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-w", "in_progress", ""), FrameAttribution{})

	if len(deps.pressCompactions) != 0 {
		t.Errorf("starts named the press's = %v, want none after the press ended", deps.pressCompactions)
	}
}

// A press's late outcome, heard while a later press runs, still carries the first press's number, so the later press
// never takes it.
func TestCompactionUpdate_ALateOutcomeKeepsItsOwnPress(t *testing.T) {
	deps, _, _ := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))
	deps.turns.chatTurn("c1")
	closeChatTurn(t, deps, "c1")

	first, end := tr.BeginPressCompaction(t.Context(), "c1")
	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "in_progress", ""), FrameAttribution{})
	end()
	second, end := tr.BeginPressCompaction(t.Context(), "c1")
	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "failed", ""), FrameAttribution{})
	end()

	if first == second {
		t.Fatalf("both presses numbered %d", first)
	}
	if want := (endedCompaction{id: "cmp-1", outcome: CompactionOutcomeFailed, press: first}); len(deps.compactionsEnded) != 1 || deps.compactionsEnded[0] != want {
		t.Errorf("ObserveCompactionEnded = %+v, want %+v", deps.compactionsEnded, want)
	}
}

// Forwarded starts never push the running press's own start out of the bound: its outcome is still named the press's.
func TestCompactionUpdate_ForwardedStartsKeepThePresssStart(t *testing.T) {
	deps, _, _ := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))
	deps.turns.chatTurn("c1")
	closeChatTurn(t, deps, "c1")

	press, end := tr.BeginPressCompaction(t.Context(), "c1")
	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-p", "in_progress", ""), FrameAttribution{})
	for i := range maxOpenCompactions {
		tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-sub"+strconv.Itoa(i), "in_progress", ""), FrameAttribution{})
	}
	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-p", "completed", "the summary"), FrameAttribution{})
	end()

	if want := (endedCompaction{id: "cmp-p", outcome: CompactionOutcomeCompleted, press: press}); len(deps.compactionsEnded) != 1 || deps.compactionsEnded[0] != want {
		t.Errorf("ObserveCompactionEnded = %+v, want %+v", deps.compactionsEnded, want)
	}
}

// A turn that closed after the look for the open one takes its compaction's outcome after its close, and bounds no
// turn.
func TestCompactionUpdate_AnOutcomeRacingItsTurnsCloseLandsAfterIt(t *testing.T) {
	deps, _, _ := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))
	turn := deps.turns.chatTurn("c1")
	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "in_progress", ""), FrameAttribution{})
	closeChatTurn(t, deps, "c1")
	deps.staleOwnTurn = turn

	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "failed", ""), FrameAttribution{})

	if got := compactionFailuresOf(t, deps.turns.entriesOf(turn)); len(got) != 1 {
		t.Errorf("compaction_failed rows in the closed turn %s = %d, want 1 after its close", turn.ID(), len(got))
	}
	if len(deps.compactionFailures) != 0 {
		t.Errorf("CompactionFailed calls = %+v, want none for a closed turn", deps.compactionFailures)
	}
}

// A forwarded sub-agent start (kirodotdev/Kiro#11899) heard while the chat's own compaction runs keeps that
// compaction's origin: its failure still bounds the turn it started in.
func TestCompactionUpdate_AForwardedStartKeepsTheChatsOrigin(t *testing.T) {
	deps, _, _ := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))
	turn := deps.turns.chatTurn("c1")

	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-a", "in_progress", ""), FrameAttribution{})
	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-sub", "in_progress", ""), FrameAttribution{})
	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-a", "failed", ""), FrameAttribution{})

	if len(deps.compactionFailures) != 1 || deps.compactionFailures[0].turnID != turn.ID() {
		t.Errorf("CompactionFailed calls = %+v, want one bounding %s", deps.compactionFailures, turn.ID())
	}
}

// A failure whose start was never heard still files its row through the open turn, but bounds no turn: nothing says
// the compaction was that turn's.
func TestCompactionUpdate_AFailureWithNoStartHeardBoundsNoTurn(t *testing.T) {
	deps, _, _ := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))
	deps.turns.chatTurn("c1")

	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "failed", ""), FrameAttribution{})

	if got := compactionFailuresOf(t, deps.chatEntries("c1")); len(got) != 1 {
		t.Errorf("compaction_failed rows in the open turn = %d, want 1", len(got))
	}
	if len(deps.compactionFailures) != 0 {
		t.Errorf("CompactionFailed calls = %+v, want none for a compaction with no start heard", deps.compactionFailures)
	}
}

// A failed compaction between turns files one "compaction failed" row and one turn-scoped toast, a second failure
// before a summary lands repeats neither, and no turn is bounded.
func TestCompactionUpdate_FailedLandsTheRowOnce(t *testing.T) {
	deps, events, _ := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))

	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "failed", ""), FrameAttribution{})
	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-2", "failed", ""), FrameAttribution{})

	failed := compactionFailuresOf(t, deps.between["c1"])
	if len(failed) != 1 || failed[0].Reason != "compaction failed" {
		t.Errorf("compaction_failed entries = %+v, want one reading %q", failed, "compaction failed")
	}
	p := errorPayloads(t, events)
	if len(p) != 1 {
		t.Fatalf("EventError broadcasts = %d, want 1", len(p))
	}
	if p[0].Code != marotte.ErrCodeCompactionFailed || p[0].Message != "compaction failed" || !p[0].TurnScoped {
		t.Errorf("toast = %+v, want a turn-scoped %s reading %q", p[0], marotte.ErrCodeCompactionFailed, "compaction failed")
	}
	if len(deps.compactionFailures) != 0 {
		t.Errorf("CompactionFailed calls = %+v, want none with no turn open", deps.compactionFailures)
	}
	if deps.completionsObserved != 0 {
		t.Errorf("ObserveCompactionCompleted calls = %d, want 0 for a failed summary", deps.completionsObserved)
	}
}

// in_progress marks the compaction and broadcasts compaction_started, filing nothing; each terminal status ends that
// compaction with its outcome.
func TestCompactionUpdate_InProgressMarksAndCompletedClears(t *testing.T) {
	for status, want := range map[string]CompactionOutcome{
		"completed": CompactionOutcomeCompleted, "failed": CompactionOutcomeFailed, "cancelled": CompactionOutcomeCancelled,
	} {
		t.Run(status, func(t *testing.T) {
			deps, events, _ := depsWithStore(t, "c1")
			tr := New(rolesOf(deps))

			tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "in_progress", ""), FrameAttribution{})
			if !slices.Equal(deps.compactionsRunning, []string{"cmp-1"}) || len(deps.compactionsEnded) != 0 {
				t.Errorf("after in_progress: running %v, ended %+v; want running [cmp-1] and none ended", deps.compactionsRunning, deps.compactionsEnded)
			}
			if n := countCompactionStarted(events); n != 1 {
				t.Errorf("compaction_started broadcasts = %d, want 1", n)
			}
			if got := deps.between["c1"]; len(got) != 0 {
				t.Errorf("between-turns entries = %v, want none while running", entryKinds(got))
			}

			tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", status, "the summary"), FrameAttribution{})
			if got := deps.compactionsEnded; len(got) != 1 || got[0] != (endedCompaction{id: "cmp-1", outcome: want}) {
				t.Errorf("ObserveCompactionEnded = %+v, want one for cmp-1 with outcome %q", got, want)
			}
		})
	}
}

// A status KAS adds is reported once by the census and read as a failure.
func TestCompactionUpdate_AnUnknownStatusIsAFailure(t *testing.T) {
	resetCensus(t)
	var logs bytes.Buffer
	captureSlog(t, &logs)
	deps, _, _ := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))

	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "paused", ""), FrameAttribution{})
	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-2", "paused", ""), FrameAttribution{})

	if n := strings.Count(logs.String(), "wire census: UNKNOWN compaction_update status"); n != 1 {
		t.Errorf("census lines = %d, want 1:\n%s", n, logs.String())
	}
	if got := compactionFailuresOf(t, deps.between["c1"]); len(got) != 1 {
		t.Errorf("compaction_failed entries = %d, want the streak's one", len(got))
	}
	want := []endedCompaction{{id: "cmp-1", outcome: CompactionOutcomeFailed}, {id: "cmp-2", outcome: CompactionOutcomeFailed}}
	if !slices.Equal(deps.compactionsEnded, want) {
		t.Errorf("ObserveCompactionEnded = %+v, want %+v", deps.compactionsEnded, want)
	}
}

// A workflow step's compaction is the step's: it reaches neither the chat's log nor its mark.
func TestCompactionUpdate_AStepFrameIsNotTheChats(t *testing.T) {
	deps, events, store := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))
	step := FrameAttribution{SessionID: "s-step", RunID: "r1", NodePath: "n1", Step: true}

	for _, status := range []string{"in_progress", "completed", "failed"} {
		tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", status, "the step's summary"), step)
	}

	if got := deps.between["c1"]; len(got) != 0 {
		t.Errorf("between-turns entries = %v, want none for a step's compaction", entryKinds(got))
	}
	if len(*events) != 0 {
		t.Errorf("broadcasts = %d, want none for a step's compaction", len(*events))
	}
	if len(deps.compactionsRunning) != 0 || len(deps.compactionsEnded) != 0 {
		t.Errorf("observer heard running %v, ended %+v; want nothing for a step's compaction", deps.compactionsRunning, deps.compactionsEnded)
	}
	if c, _, _ := store.Lookup(t.Context(), "c1"); c.CompactionWatermark != "" {
		t.Errorf("CompactionWatermark = %q, want empty", c.CompactionWatermark)
	}
}

// The summarization_* frames KAS sends beside compaction_update drive nothing, so an in-turn compaction lands once,
// and their summarization member is no census finding.
func TestSessionInfo_SummarizationFramesNoLongerDriveTheLifecycle(t *testing.T) {
	resetCensus(t)
	var logs bytes.Buffer
	captureSlog(t, &logs)
	deps, events, _ := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))

	for _, kiro := range []map[string]any{
		{"kind": "summarization_started", "summarization": map[string]any{"status": "running"}},
		{"kind": "summarization_completed", "summarization": map[string]any{
			"status": "success", "summary": map[string]any{"conversationSummary": "history summary", "truncated": false},
		}},
		{"kind": "summarization_failed", "summarization": map[string]any{"status": "error"}},
	} {
		tr.HandleSessionInfoUpdate(t.Context(), "c1", mustJSON(t, map[string]any{"_meta": map[string]any{"kiro": kiro}}), FrameAttribution{})
	}

	if got := deps.between["c1"]; len(got) != 0 {
		t.Errorf("between-turns entries = %v, want none from the summarization frames", entryKinds(got))
	}
	if len(*events) != 0 {
		t.Errorf("broadcasts = %d, want none from the summarization frames", len(*events))
	}
	if len(deps.compactionsRunning) != 0 || len(deps.compactionsEnded) != 0 || deps.completionsObserved != 0 {
		t.Errorf("observer heard running %v, ended %+v, completed %d; want nothing", deps.compactionsRunning, deps.compactionsEnded, deps.completionsObserved)
	}
	if got := logs.String(); strings.Contains(got, "wire census") {
		t.Errorf("the summarization frames tripped the census:\n%s", got)
	}
}

// A landed compaction logs nothing at Warn or above (the refusal's Warn is pinned in tombstone_drop_test.go).
func TestCompactionUpdate_ALandedCompactionIsSilent(t *testing.T) {
	var logs bytes.Buffer
	captureSlog(t, &logs)
	deps, _, _ := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))

	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "in_progress", ""), FrameAttribution{})
	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "completed", "history summary"), FrameAttribution{})

	if got := logs.String(); strings.Contains(got, "level=WARN") || strings.Contains(got, "level=ERROR") {
		t.Errorf("a landed compaction logged:\n%s", got)
	}
}

// A failed compaction logs one WARN.
func TestCompactionUpdate_AFailedSummaryLogsOneWarn(t *testing.T) {
	var logs bytes.Buffer
	captureSlog(t, &logs)
	deps, _, _ := depsWithStore(t, "c1")
	tr := New(rolesOf(deps))

	tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-1", "failed", ""), FrameAttribution{})

	got := logs.String()
	if n := strings.Count(got, "level=WARN"); n != 1 || !strings.Contains(got, `msg="kiro-cli reported the summary failed"`) {
		t.Errorf("log = %q, want the one failure WARN", got)
	}
}

// kiro-cli tries its summary again at each response after a failed one, until one lands, across turns: the streak's
// first failure is its one Compaction failed entry and toast, and every failure still reaches the host's reap for the
// turn it started in.
func TestHandleCompactionFailed_OneEntryAndToastUntilASummaryLands(t *testing.T) {
	attempt := 0
	// KAS mints a fresh id for each summary attempt.
	fail := func(tr *Translator) {
		attempt++
		id := "cmp-f" + strconv.Itoa(attempt)
		tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, id, "in_progress", ""), FrameAttribution{})
		tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, id, "failed", ""), FrameAttribution{})
	}
	closeTurn := func(t *testing.T, deps *baseDeps) {
		t.Helper()
		if _, err := deps.turns.chatTurn("c1").Close(t.Context(), marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}); err != nil {
			t.Fatalf("close the turn: %v", err)
		}
	}
	t.Run("two failures in one turn", func(t *testing.T) {
		deps, events, _ := depsWithStore(t, "c1")
		tr := New(rolesOf(deps))
		deps.turns.chatTurn("c1")
		fail(tr)
		fail(tr)
		if got := compactionFailuresOf(t, deps.chatEntries("c1")); len(got) != 1 {
			t.Errorf("compaction_failed entries = %d, want 1", len(got))
		}
		if got := errorPayloads(t, events); len(got) != 1 {
			t.Errorf("toasts = %d, want 1", len(got))
		}
		if len(deps.compactionFailures) != 2 {
			t.Errorf("CompactionFailed host calls = %d, want 2, so each failure re-arms the turn's reap", len(deps.compactionFailures))
		}
	})
	t.Run("two failures in two turns", func(t *testing.T) {
		deps, events, _ := depsWithStore(t, "c1")
		tr := New(rolesOf(deps))
		deps.turns.chatTurn("c1")
		fail(tr)
		closeTurn(t, deps)
		second := deps.turns.chatTurn("c1")
		fail(tr)
		if got := compactionFailuresOf(t, deps.turns.chatLog["c1"]); len(got) != 1 {
			t.Errorf("compaction_failed entries = %d, want 1 for the streak", len(got))
		}
		if got := errorPayloads(t, events); len(got) != 1 {
			t.Errorf("toasts = %d, want 1 for the streak", len(got))
		}
		if n := len(deps.compactionFailures); n != 2 || deps.compactionFailures[1].turnID != second.ID() {
			t.Errorf("CompactionFailed host calls = %+v, want 2, the second naming turn %q", deps.compactionFailures, second.ID())
		}
	})
	t.Run("a failure after a landed summary", func(t *testing.T) {
		deps, events, _ := depsWithStore(t, "c1")
		tr := New(rolesOf(deps))
		deps.turns.chatTurn("c1")
		fail(tr)
		tr.HandleCompactionUpdate(t.Context(), "c1", compactionUpdateFrame(t, "cmp-ok", "completed", "the summary"), FrameAttribution{})
		fail(tr)
		if got := compactionFailuresOf(t, deps.chatEntries("c1")); len(got) != 2 {
			t.Errorf("compaction_failed entries = %d, want 2: a landed summary ends the streak", len(got))
		}
		if got := errorPayloads(t, events); len(got) != 2 {
			t.Errorf("toasts = %d, want 2", len(got))
		}
	})
	t.Run("a failure after the streak was ended", func(t *testing.T) {
		deps, events, _ := depsWithStore(t, "c1")
		tr := New(rolesOf(deps))
		deps.turns.chatTurn("c1")
		fail(tr)
		tr.EndSummaryStreak("c1")
		fail(tr)
		if got := compactionFailuresOf(t, deps.chatEntries("c1")); len(got) != 2 {
			t.Errorf("compaction_failed entries = %d, want 2: an ended streak shows its next failure", len(got))
		}
		if got := errorPayloads(t, events); len(got) != 2 {
			t.Errorf("toasts = %d, want 2", len(got))
		}
	})
}
