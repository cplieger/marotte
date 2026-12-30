package chat

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/testsupport"
)

type logFixture struct {
	t      *testing.T
	log    *EntryLog
	rows   *store.Log
	header EntryHeader
	dir    string
}

const fixtureChat = "c-abcdef01"

// newLogFixture opens the log of a chat with a bare record, so the header's session, closer model and counters are
// observable.
func newLogFixture(t *testing.T) *logFixture {
	t.Helper()
	dir := t.TempDir()
	db := testsupport.ChatDB(t, dir)
	f := &logFixture{
		t: t, dir: dir, header: NewEntryHeader(db, fixtureChat),
		rows: db.Log(store.LogKey{Kind: store.ChatLog, Owner: fixtureChat}),
	}
	if err := f.header.write(t.Context(), &marotte.Chat{ID: fixtureChat}); err != nil {
		t.Fatalf("write header: %v", err)
	}
	f.reopen()
	return f
}

// reopen is what a new process does: it builds the log's picture anew.
func (f *logFixture) reopen() {
	f.t.Helper()
	lg, err := OpenEntryLog(f.t.Context(), f.rows, f.header)
	if err != nil {
		f.t.Fatalf("open entry log: %v", err)
	}
	f.log = lg
}

// saved is the log's lines as they are saved.
func (f *logFixture) saved() []string { return testsupport.ChatLines(f.t, f.dir, fixtureChat) }

func (f *logFixture) openTurn(spec *TurnSpec) string {
	f.t.Helper()
	e, err := f.log.OpenTurn(f.t.Context(), spec)
	if err != nil {
		f.t.Fatalf("open turn: %v", err)
	}
	return e.Turn
}

func (f *logFixture) prompt(text string) string {
	f.t.Helper()
	return f.openTurn(&TurnSpec{
		Source: marotte.TurnOpenNamePrompt,
		Prompt: &marotte.EntryPrompt{ID: "m-" + text, Text: text},
	})
}

func (f *logFixture) append(turn, lane, id string, kind marotte.EntryKind, payload any) {
	f.t.Helper()
	if err := f.log.Append(f.t.Context(), entryOf(turn, lane, id, kind, payload)); err != nil {
		f.t.Fatalf("append %s: %v", kind, err)
	}
}

func (f *logFixture) closeTurn(turn string, outcome marotte.TurnOutcome) {
	f.t.Helper()
	f.append(turn, "", turn+":close", marotte.EntryKindTurnClose, marotte.EntryTurnClose{Outcome: outcome})
}

func (f *logFixture) readHeader() *marotte.Chat {
	f.t.Helper()
	c, err := f.header.Read(f.t.Context())
	if err != nil {
		f.t.Fatalf("read header: %v", err)
	}
	return c
}

// The store assigns seq and ts.
func entryOf(turn, lane, id string, kind marotte.EntryKind, payload any) *marotte.Entry {
	raw, err := json.Marshal(payload)
	if err != nil {
		panic("entryOf: " + err.Error())
	}
	return &marotte.Entry{ID: id, Turn: turn, Lane: lane, Kind: kind, Payload: raw}
}

// shapes renders each entry as "<seq>:<lane>/<kind>".
func shapes(entries []marotte.Entry) []string {
	out := make([]string, 0, len(entries))
	for i := range entries {
		out = append(out, fmt.Sprintf("%d:%s/%s", entries[i].Seq, entries[i].Lane, entries[i].Kind))
	}
	return out
}

func wantShapes(t *testing.T, got []marotte.Entry, want []string, what string) {
	t.Helper()
	if strings.Join(shapes(got), ",") != strings.Join(want, ",") {
		t.Errorf("%s holds %v, want %v", what, shapes(got), want)
	}
}

// A chat nothing was said in is fresh: reads are empty, and the first turn opens the log.
func TestEntryLog_AMissingLogIsAChatOfZeroTurns(t *testing.T) {
	f := newLogFixture(t)
	window, err := readWindow(f.log, 20, "", noByteBound)
	if err != nil {
		t.Fatalf("window: %v", err)
	}
	count, last := counters(f.log)
	switch {
	case len(window.Entries) != 0 || window.HasMore:
		t.Errorf("window is %+v, want empty with has_more false", window)
	case len(f.log.RailRows()) != 0:
		t.Errorf("rail index is %+v, want empty", f.log.RailRows())
	case count != 0 || last != "":
		t.Errorf("counters are (%d, %q), want (0, \"\")", count, last)
	}
	if there, err := f.rows.Exists(t.Context()); err != nil || there {
		t.Errorf("the log exists = %v, %v; want none until the first append", there, err)
	}

	turn := f.prompt("first")
	if there, err := f.rows.Exists(t.Context()); err != nil || !there {
		t.Errorf("after the first turn the log exists = %v, %v", there, err)
	}
	if got, _ := counters(f.log); got != 1 {
		t.Errorf("turn_count after one open is %d, want 1", got)
	}
	if rows := f.log.RailRows(); len(rows) != 1 || rows[0].ID != turn || rows[0].N != 1 {
		t.Errorf("rail rows are %+v, want one row for turn 1", rows)
	}
}

// seq is contiguous from 0 per turn, and the header's caches follow the log.
func TestEntryLog_SeqIsContiguousAndTheHeaderCachesFollow(t *testing.T) {
	f := newLogFixture(t)
	turn := f.prompt("hello")
	f.append(turn, "", "say-1", marotte.EntryKindText, marotte.EntryText{Text: "hi"})
	f.append(turn, "", "call-1", marotte.EntryKindToolCall, marotte.EntryToolCall{ID: "call-1"})
	f.closeTurn(turn, marotte.TurnOutcomeCompleted)

	entries, err := turnRange(f.log, turn, 0)
	if err != nil {
		t.Fatalf("turn range: %v", err)
	}
	wantShapes(t, entries, []string{"0:/turn_open", "1:/text", "2:/tool_call", "3:/turn_close"}, "one turn")

	if err := f.log.writeCounters(t.Context()); err != nil {
		t.Fatalf("write counters: %v", err)
	}
	h := f.readHeader()
	if h.TurnCount != 1 || h.LastTurnOutcome != marotte.TurnOutcomeCompleted {
		t.Errorf("header caches are (%d, %q), want (1, completed)", h.TurnCount, h.LastTurnOutcome)
	}
}

// last_turn_outcome is the newest finished turn's, so a running turn does not blank it.
func TestEntryLog_LastOutcomeIsTheNewestFinishedTurn(t *testing.T) {
	f := newLogFixture(t)
	first := f.prompt("one")
	f.closeTurn(first, marotte.TurnOutcomeFailed)
	second := f.prompt("two")
	f.closeTurn(second, marotte.TurnOutcomeCompleted)
	f.prompt("three")

	count, last := counters(f.log)
	if count != 3 || last != marotte.TurnOutcomeCompleted {
		t.Errorf("counters are (%d, %q), want (3, completed)", count, last)
	}
}

// Two open turns interleave in the file with each seq contiguous; n is the prompt's plus one.
func TestEntryLog_TwoOpenTurnsInterleave(t *testing.T) {
	f := newLogFixture(t)
	promptTurn := f.prompt("do it")
	agentTurn := f.openTurn(&TurnSpec{Source: marotte.TurnOpenNameWireTurnStart})

	f.append(promptTurn, "", "hook-1", marotte.EntryKindToolCall, marotte.EntryToolCall{ID: "hook-1"})
	f.append(agentTurn, "", "say-a", marotte.EntryKindText, marotte.EntryText{Text: "agent"})
	f.append(promptTurn, "", "say-p", marotte.EntryKindText, marotte.EntryText{Text: "prompt"})
	f.closeTurn(agentTurn, marotte.TurnOutcomeCompleted)
	f.closeTurn(promptTurn, marotte.TurnOutcomeCompleted)

	wantShapes(t, mustRange(t, f, promptTurn),
		[]string{"0:/turn_open", "1:/tool_call", "2:/text", "3:/turn_close"}, "the prompt's turn")
	wantShapes(t, mustRange(t, f, agentTurn),
		[]string{"0:/turn_open", "1:/text", "2:/turn_close"}, "the agent's turn")

	rows := f.log.RailRows()
	if len(rows) != 2 || rows[0].N != 1 || rows[1].N != 2 {
		t.Fatalf("rail rows are %+v, want n 1 then 2", rows)
	}
	if !rows[1].AgentInitiated {
		t.Error("the wire_turn_start turn is not marked agent_initiated")
	}
}

// No save writes a row that does not decode, so somebody else changed the file: the log does not open, and nothing of it
// is changed or dropped.
func TestEntryLog_ARowThatDoesNotDecodeFailsTheOpen(t *testing.T) {
	f := newLogFixture(t)
	turn := f.prompt("hello")
	f.append(turn, "", "say-1", marotte.EntryKindText, marotte.EntryText{Text: "one"})
	f.closeTurn(turn, marotte.TurnOutcomeCompleted)
	// Up to the row the log is whole, so an open that stopped reading there would find nothing amiss.
	next := f.prompt("again")
	f.append(next, "", "say-2", marotte.EntryKindText, marotte.EntryText{Text: "two"})
	testsupport.SpoilChatLines(t, f.dir, fixtureChat, func(e *marotte.Entry) bool { return e.Turn == next && e.Seq == 0 })
	before, head := f.saved(), testsupport.ChatHead(t, f.dir, fixtureChat)

	if _, err := OpenEntryLog(t.Context(), f.rows, f.header); err == nil {
		t.Error("the log opened over a row that does not decode")
	}
	if got := f.saved(); !slices.Equal(got, before) {
		t.Errorf("the failed open changed the log to %v", got)
	}
	if got := testsupport.ChatHead(t, f.dir, fixtureChat); got != head {
		t.Errorf("the failed open changed the chat's record to %s, want %s", got, head)
	}
}

// The store-open closer closes every open turn as interrupted/unterminated, aborts unsettled calls in their lanes, and
// seq continues.
func TestEntryLog_StoreOpenCloserClosesEveryOrphanedTurn(t *testing.T) {
	f := newLogFixture(t)
	if err := f.header.write(t.Context(), &marotte.Chat{ID: "c-abcdef01", Model: "model-a"}); err != nil {
		t.Fatalf("write header: %v", err)
	}
	first := f.prompt("one")
	f.append(first, "d1", "call-1", marotte.EntryKindToolCall, marotte.EntryToolCall{ID: "call-1"})
	f.append(first, "", "call-2", marotte.EntryKindToolCall, marotte.EntryToolCall{ID: "call-2"})
	f.append(first, "", marotte.ToolResultID("call-2"), marotte.EntryKindToolResult,
		marotte.EntryToolResult{Status: marotte.ToolCompleted})
	second := f.openTurn(&TurnSpec{Source: marotte.TurnOpenNameWireTurnStart})

	f.reopen()

	// The synthesized closer is the reconcile signal, read off the log.
	if !f.log.NeedsReconcile() {
		t.Error("NeedsReconcile() is false after the closer synthesized an unterminated turn_close")
	}
	entries := mustRange(t, f, first)
	wantShapes(t, entries, []string{
		"0:/turn_open", "1:d1/tool_call", "2:/tool_call", "3:/tool_result",
		"4:d1/tool_result", "5:/turn_close",
	}, "the re-closed turn")
	var aborted marotte.EntryToolResult
	if err := json.Unmarshal(entries[4].Payload, &aborted); err != nil {
		t.Fatalf("parse the aborted result: %v", err)
	}
	if aborted.Status != marotte.ToolAborted {
		t.Errorf("the unsettled call settled as %q, want aborted", aborted.Status)
	}
	var footer marotte.EntryTurnClose
	if err := json.Unmarshal(entries[5].Payload, &footer); err != nil {
		t.Fatalf("parse the synthesized closer: %v", err)
	}
	switch {
	case footer.Outcome != marotte.TurnOutcomeInterrupted:
		t.Errorf("outcome is %q, want interrupted", footer.Outcome)
	case footer.StopReasonRaw != string(marotte.StopReasonUnterminated):
		t.Errorf("stop_reason_raw is %q, want unterminated", footer.StopReasonRaw)
	case footer.Model != "model-a":
		t.Errorf("model is %q, want the header's", footer.Model)
	case footer.Credits != 0:
		t.Errorf("credits are %v, want absent: nothing metered them", footer.Credits)
	}
	if got := mustRange(t, f, second); len(got) != 2 || got[1].Kind != marotte.EntryKindTurnClose {
		t.Errorf("the second open turn is %v, want its own synthesized closer", shapes(got))
	}

	f.append(second, "", "later", marotte.EntryKindSteer, marotte.EntrySteer{Text: "after"})
	if got := mustRange(t, f, second); got[len(got)-1].Seq != 2 {
		t.Errorf("the append after the closer took seq %d, want 2", got[len(got)-1].Seq)
	}
}

// A tool_call appended already settled (a hook's card) keeps its outcome through the store-open closer: only the call
// still in flight gets an aborted result.
func TestEntryLog_StoreOpenCloserLeavesSettledCallsAlone(t *testing.T) {
	f := newLogFixture(t)
	turn := f.prompt("one")
	f.append(turn, "", "hook-1", marotte.EntryKindToolCall,
		marotte.EntryToolCall{ID: "hook-1", Kind: marotte.ToolKindHook, Status: marotte.ToolCompleted})
	f.append(turn, "", "cmd-1", marotte.EntryKindToolCall,
		marotte.EntryToolCall{ID: "cmd-1", Status: marotte.ToolInProgress})

	f.reopen()

	entries := mustRange(t, f, turn)
	wantShapes(t, entries, []string{
		"0:/turn_open", "1:/tool_call", "2:/tool_call", "3:/tool_result", "4:/turn_close",
	}, "the re-closed turn")
	if got, want := entries[3].ID, marotte.ToolResultID("cmd-1"); got != want {
		t.Errorf("the closer aborted %q, want only %q", got, want)
	}
}

// The header's counters are caches recomputed from the log at open.
func TestEntryLog_HeaderCountersAreRecomputedOnOpen(t *testing.T) {
	f := newLogFixture(t)
	turn := f.prompt("one")
	f.closeTurn(turn, marotte.TurnOutcomeCompleted)
	second := f.prompt("two")
	f.closeTurn(second, marotte.TurnOutcomeFailed)

	if _, err := f.header.Update(t.Context(), func(c *marotte.Chat) bool {
		c.TurnCount = 1
		c.LastTurnOutcome = marotte.TurnOutcomeCompleted
		return true
	}); err != nil {
		t.Fatalf("plant a stale header: %v", err)
	}

	f.reopen()
	h := f.readHeader()
	if h.TurnCount != 2 || h.LastTurnOutcome != marotte.TurnOutcomeFailed {
		t.Errorf("header caches are (%d, %q) after open, want the log's (2, failed)",
			h.TurnCount, h.LastTurnOutcome)
	}
}

// A lane-less entry with no open turn joins the newest turn after its turn_close; on an empty log it mints a closed
// turn_open{source: event} to carry it.
func TestEntryLog_BetweenTurnsAppend(t *testing.T) {
	ctx := t.Context()
	t.Run("an empty log mints a closed event turn", func(t *testing.T) {
		f := newLogFixture(t)
		e := entryOf("", "", "switch-1", marotte.EntryKindModelSwitched,
			marotte.EntryModelSwitched{From: "a", To: "b"})
		if _, err := f.log.appendBetweenTurns(ctx, e); err != nil {
			t.Fatalf("between-turns append: %v", err)
		}
		rows := f.log.RailRows()
		if len(rows) != 1 || !rows[0].AgentInitiated || rows[0].N != 1 || rows[0].Outcome != marotte.TurnOutcomeCompleted {
			t.Fatalf("rail rows are %+v, want one completed agent-initiated row at n 1", rows)
		}
		entries := mustRange(t, f, e.Turn)
		wantShapes(t, entries, []string{"0:/turn_open", "1:/turn_close", "2:/model_switched"}, "the event turn")
		var open marotte.EntryTurnOpen
		if err := json.Unmarshal(entries[0].Payload, &open); err != nil {
			t.Fatalf("parse turn_open: %v", err)
		}
		if open.Source != marotte.TurnOpenNameEvent {
			t.Errorf("source is %q, want event", open.Source)
		}
		var closer marotte.EntryTurnClose
		if err := json.Unmarshal(entries[1].Payload, &closer); err != nil {
			t.Fatalf("parse turn_close: %v", err)
		}
		if !closer.Carrier {
			t.Errorf("turn_close is %+v, want carrier set: no agent ran this turn", closer)
		}

		// A carrier left open would be closed unterminated here, raising a reconcile no session can answer.
		f.reopen()
		wantShapes(t, mustRange(t, f, e.Turn), []string{"0:/turn_open", "1:/turn_close", "2:/model_switched"},
			"the event turn after a reopen")
		if f.log.NeedsReconcile() {
			t.Error("NeedsReconcile() = true after a reopen, want false: the carrier was closed when it was minted")
		}
		// The hollow ring: a chat whose only turn is a carrier has initiated nothing.
		if count, last := counters(f.log); last != "" {
			t.Errorf("Counters() after a reopen = (%d, %q), want last_turn_outcome \"\"", count, last)
		}
	})

	t.Run("a closed newest turn takes the entry after its close", func(t *testing.T) {
		f := newLogFixture(t)
		turn := f.prompt("one")
		f.closeTurn(turn, marotte.TurnOutcomeCompleted)
		e := entryOf("", "", "compaction-x", marotte.EntryKindCompaction,
			marotte.EntryCompaction{Summary: "s"})
		if _, err := f.log.appendBetweenTurns(ctx, e); err != nil {
			t.Fatalf("between-turns append: %v", err)
		}
		if e.Turn != turn {
			t.Errorf("the entry landed in turn %q, want the newest turn %q", e.Turn, turn)
		}
		wantShapes(t, mustRange(t, f, turn),
			[]string{"0:/turn_open", "1:/turn_close", "2:/compaction"}, "the newest turn")
		if got, _ := counters(f.log); got != 1 {
			t.Errorf("turn_count is %d, want 1: a between-turns entry opens no turn", got)
		}
	})
}

// An entry filed after a named turn lands there at that turn's next seq, though a newer turn is open.
func TestEntryLog_AppendAfterTurnFilesInTheNamedTurn(t *testing.T) {
	f := newLogFixture(t)
	first := f.prompt("one")
	f.closeTurn(first, marotte.TurnOutcomeCompleted)
	if got, ok := f.log.newestTurn(); !ok || got != first {
		t.Errorf("NewestTurn() = (%q, %v), want (%q, true)", got, ok, first)
	}
	second := f.prompt("two")
	e := entryOf("", "", "compaction-x", marotte.EntryKindCompaction, marotte.EntryCompaction{Summary: "s"})

	if err := f.log.appendAfterTurn(t.Context(), first, e); err != nil {
		t.Fatalf("append after turn: %v", err)
	}

	if e.Turn != first {
		t.Errorf("the entry landed in turn %q, want the named turn %q", e.Turn, first)
	}
	wantShapes(t, mustRange(t, f, first), []string{"0:/turn_open", "1:/turn_close", "2:/compaction"}, "the named turn")
	wantShapes(t, mustRange(t, f, second), []string{"0:/turn_open"}, "the open newer turn")
}

// A turn a revert took or the log never held is refused, never redirected to the newest turn.
func TestEntryLog_AppendAfterTurnRefusesARevertedOrUnknownTurn(t *testing.T) {
	t.Run("reverted", func(t *testing.T) {
		f := newLogFixture(t)
		kept := f.prompt("one")
		f.closeTurn(kept, marotte.TurnOutcomeCompleted)
		gone := f.prompt("two")
		f.closeTurn(gone, marotte.TurnOutcomeCompleted)
		if _, _, err := f.log.Revert(t.Context(), gone, marotte.TurnRevertCauseRewind, ""); err != nil {
			t.Fatalf("revert: %v", err)
		}
		e := entryOf("", "", "compaction-x", marotte.EntryKindCompaction, marotte.EntryCompaction{Summary: "s"})
		if err := f.log.appendAfterTurn(t.Context(), gone, e); err == nil {
			t.Errorf("append after the reverted turn %q succeeded into %q, want a refusal", gone, e.Turn)
		}
		for _, got := range mustRange(t, f, kept) {
			if got.Kind == marotte.EntryKindCompaction {
				t.Errorf("the surviving turn %q took the compaction, want it refused rather than redirected", kept)
			}
		}
	})
	t.Run("unknown", func(t *testing.T) {
		f := newLogFixture(t)
		kept := f.prompt("one")
		f.closeTurn(kept, marotte.TurnOutcomeCompleted)
		e := entryOf("", "", "compaction-x", marotte.EntryKindCompaction, marotte.EntryCompaction{Summary: "s"})
		if err := f.log.appendAfterTurn(t.Context(), "t-missing", e); err == nil {
			t.Errorf("append after an unknown turn succeeded into %q, want a refusal", e.Turn)
		}
		wantShapes(t, mustRange(t, f, kept), []string{"0:/turn_open", "1:/turn_close"}, "the newest turn")
	})
}

// A window is a set of turns in file order; lines of other turns in the range are skipped.
func TestEntryLog_WindowPagesByTurn(t *testing.T) {
	f := newLogFixture(t)
	var turns []string
	for i := range 4 {
		turn := f.prompt(fmt.Sprintf("p%d", i))
		f.append(turn, "", fmt.Sprintf("say-%d", i), marotte.EntryKindText, marotte.EntryText{Text: "x"})
		f.closeTurn(turn, marotte.TurnOutcomeCompleted)
		turns = append(turns, turn)
	}

	newest, err := readWindow(f.log, 2, "", noByteBound)
	if err != nil {
		t.Fatalf("window: %v", err)
	}
	if !newest.HasMore {
		t.Error("has_more is false with two older turns on disk")
	}
	if got := turnsOf(newest.Entries); strings.Join(got, ",") != turns[2]+","+turns[3] {
		t.Errorf("the newest page holds turns %v, want the last two", got)
	}

	older, err := readWindow(f.log, 2, turns[2], noByteBound)
	if err != nil {
		t.Fatalf("window before: %v", err)
	}
	if older.HasMore {
		t.Error("has_more is true with nothing older than the first turn")
	}
	if got := turnsOf(older.Entries); strings.Join(got, ",") != turns[0]+","+turns[1] {
		t.Errorf("the ?before page holds turns %v, want the first two", got)
	}

	if _, err := readWindow(f.log, 2, "t-nosuchturn", noByteBound); err == nil {
		t.Error("a window before an unknown turn reported success")
	}
}

// An interleaved foreign turn inside the range is skipped.
func TestEntryLog_WindowSkipsAForeignTurnInsideItsRange(t *testing.T) {
	f := newLogFixture(t)
	first := f.prompt("one")
	f.closeTurn(first, marotte.TurnOutcomeCompleted)
	second := f.prompt("two")
	third := f.openTurn(&TurnSpec{Source: marotte.TurnOpenNameWireTurnStart})
	f.append(second, "", "say-2", marotte.EntryKindText, marotte.EntryText{Text: "p"})
	f.closeTurn(third, marotte.TurnOutcomeCompleted)
	f.closeTurn(second, marotte.TurnOutcomeCompleted)

	window, err := readWindow(f.log, 1, third, noByteBound)
	if err != nil {
		t.Fatalf("window: %v", err)
	}
	for _, id := range turnsOf(window.Entries) {
		if id != second {
			t.Fatalf("the window returned an entry of turn %q, want only %q", id, second)
		}
	}
	wantShapes(t, window.Entries,
		[]string{"0:/turn_open", "1:/text", "2:/turn_close"}, "the interleaved turn's window")
}

// Only drawn turns get rail rows, from the first drawing append; an undrawn turn keeps its n, so numbering skips.
func TestEntryLog_RailRowsHoldOnlyDrawnTurns(t *testing.T) {
	f := newLogFixture(t)
	prompt := f.prompt("ask something\nsecond line")
	f.closeTurn(prompt, marotte.TurnOutcomeCompleted)

	bindOnly := f.openTurn(&TurnSpec{Source: marotte.TurnOpenNameWireTurnStart})
	f.append(bindOnly, "", "bind-1", marotte.EntryKindTurnBind, marotte.EntryTurnBind{KASMessageID: "k"})
	f.closeTurn(bindOnly, marotte.TurnOutcomeUnknown)

	delegateOnly := f.openTurn(&TurnSpec{Source: marotte.TurnOpenNameWireTurnStart})
	f.append(delegateOnly, "d1", "say-d", marotte.EntryKindText, marotte.EntryText{Text: "delegate"})
	f.closeTurn(delegateOnly, marotte.TurnOutcomeCompleted)

	invocation := f.openTurn(&TurnSpec{Source: marotte.TurnOpenNameWireTurnStart})
	f.append(invocation, "", "act-1", marotte.EntryKindToolCall,
		marotte.EntryToolCall{ID: "act-1", AgentSubtaskID: "d1"})
	f.closeTurn(invocation, marotte.TurnOutcomeCompleted)

	f.openTurn(&TurnSpec{
		Source: marotte.TurnOpenNameEmptyRetry,
		Prompt: &marotte.EntryPrompt{ID: "m-retry", Text: "ask something"},
	})

	rows := f.log.RailRows()
	var got []string
	for _, r := range rows {
		got = append(got, fmt.Sprintf("%d:%s", r.N, r.Outcome))
	}
	// Turns 2 and 3 are never drawn: a turn_bind renders nowhere, and a delegate lane's non-invocation entries are dropped.
	want := []string{"1:completed", "4:completed", "5:running"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("rail rows are %v, want %v", got, want)
	}
	if rows[0].FirstLine != "ask something" {
		t.Errorf("first_line is %q, want the prompt's first line alone", rows[0].FirstLine)
	}
	if rows[2].AgentInitiated {
		t.Error("the empty_retry turn is marked agent_initiated, and it carries the prompt")
	}
	if count, _ := counters(f.log); count != 5 {
		t.Errorf("turn_count is %d, want 5: it counts turns drawn or not", count)
	}
}

func TestEntryLog_RailRowsCarryTheCloseDuration(t *testing.T) {
	f := newLogFixture(t)
	closed := f.prompt("first")
	f.append(closed, "", closed+":close", marotte.EntryKindTurnClose,
		marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, ElapsedMs: 1234})
	f.prompt("second")

	rows := f.log.RailRows()
	if len(rows) != 2 {
		t.Fatalf("rail rows are %+v, want two", rows)
	}
	if rows[0].ElapsedMs != 1234 {
		t.Errorf("closed turn's elapsed_ms is %v, want 1234 from its turn_close", rows[0].ElapsedMs)
	}
	if rows[1].ElapsedMs != 0 {
		t.Errorf("running turn's elapsed_ms is %v, want 0", rows[1].ElapsedMs)
	}
	raw, err := json.Marshal(rows[1])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "elapsed_ms") {
		t.Errorf("running row is %s, want no elapsed_ms key", raw)
	}
}

// first_line must equal the client's own line for a resident turn (static-src/rail-merge.ts), or a
// turn's preview changes as it pages in and out of the store's window.
// TestEntryLog_RailRowFirstLineContract holds the index's first_line to testdata/first_line.json,
// which rail-merge.node.test.ts holds the client's twin to.
func TestEntryLog_RailRowFirstLineContract(t *testing.T) {
	raw, err := os.ReadFile("testdata/first_line.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fx struct {
		Cases []struct {
			Name      string `json:"name"`
			Prompt    string `json:"prompt"`
			FirstLine string `json:"first_line"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	for _, c := range fx.Cases {
		t.Run(strings.ReplaceAll(c.Name, " ", "_"), func(t *testing.T) {
			f := newLogFixture(t)
			f.prompt(c.Prompt)
			rows := f.log.RailRows()
			if len(rows) != 1 {
				t.Fatalf("rail rows for prompt %q are %+v, want one", c.Prompt, rows)
			}
			if rows[0].FirstLine != c.FirstLine {
				t.Errorf("first_line of %q = %q, want %q", c.Prompt, rows[0].FirstLine, c.FirstLine)
			}
		})
	}
}

// A steer_ack renders at its own position, so an ack-only turn draws a card and needs its rail row.
func TestEntryLog_AnAckOnlyTurnIsDrawn(t *testing.T) {
	f := newLogFixture(t)
	turn := f.openTurn(&TurnSpec{Source: marotte.TurnOpenNameWireTurnStart})
	f.append(turn, "", "bind-1", marotte.EntryKindTurnBind, marotte.EntryTurnBind{KASMessageID: "k"})
	if rows := f.log.RailRows(); len(rows) != 0 {
		t.Fatalf("rail rows are %+v, want none yet: a turn_bind renders at no position of its own", rows)
	}

	f.append(turn, "", "steer-1:ack", marotte.EntryKindSteerAck,
		marotte.EntrySteerAck{SteerID: "steer-1", Text: "reading your note"})

	rows := f.log.RailRows()
	if len(rows) != 1 || rows[0].ID != turn {
		t.Fatalf("rail rows are %+v, want the one turn the ack drew", rows)
	}
	if !rows[0].AgentInitiated {
		t.Error("the ack-drawn turn is not agent_initiated, and it carries no prompt")
	}
}

// A between-turns entry can draw the newest turn, adding its rail row then.
func TestEntryLog_ABetweenTurnsEntryCanDrawTheNewestTurn(t *testing.T) {
	f := newLogFixture(t)
	turn := f.openTurn(&TurnSpec{Source: marotte.TurnOpenNameWireTurnStart})
	f.closeTurn(turn, marotte.TurnOutcomeCompleted)
	if len(f.log.RailRows()) != 0 {
		t.Fatalf("rail rows are %+v, want none for a turn of two lines", f.log.RailRows())
	}
	e := entryOf("", "", "compaction-y", marotte.EntryKindCompaction, marotte.EntryCompaction{Summary: "s"})
	if _, err := f.log.appendBetweenTurns(t.Context(), e); err != nil {
		t.Fatalf("between-turns append: %v", err)
	}
	if rows := f.log.RailRows(); len(rows) != 1 || rows[0].ID != turn {
		t.Errorf("rail rows are %+v, want the turn the compaction drew", rows)
	}
}

// A save that fails changes nothing: no seq is used up, and the same entry goes in when the disk takes it again.
func TestEntryLog_ASaveThatFailsCanBeTriedAgain(t *testing.T) {
	f := newLogFixture(t)
	turn := f.prompt("hello")
	f.append(turn, "", "say-1", marotte.EntryKindText, marotte.EntryText{Text: "one"})
	before := f.saved()
	undo := refuseLines(t, f.dir, len(before))

	e := entryOf(turn, "", "say-2", marotte.EntryKindText, marotte.EntryText{Text: "two"})
	if err := f.log.Append(t.Context(), e); err == nil {
		t.Fatal("an append the store refused reported success")
	}
	if got := f.saved(); !slices.Equal(got, before) {
		t.Errorf("the refused append changed the log to %v", got)
	}

	undo()
	if err := f.log.Append(t.Context(), e); err != nil || e.Seq != 2 {
		t.Errorf("the second try = %v with seq %d, want seq 2", err, e.Seq)
	}
	f.reopen()
	wantShapes(t, mustRange(t, f, turn), []string{"0:/turn_open", "1:/text", "2:/text", "3:/turn_close"}, "the log after both tries")
}

// A line over the per-entry cap is refused before any write.
func TestEntryLog_ALineOverThePerEntryCapIsRefused(t *testing.T) {
	f := newLogFixture(t)
	turn := f.prompt("hello")
	before := f.saved()

	oversize := entryOf(turn, "", "say-huge", marotte.EntryKindText,
		marotte.EntryText{Text: strings.Repeat("x", maxEntryLineBytes+1)})
	if err := f.log.Append(t.Context(), oversize); !errors.Is(err, errEntryLineTooLong) {
		t.Fatalf("an oversize line answered %v, want the per-entry cap refusal", err)
	}
	if got := f.saved(); !slices.Equal(got, before) {
		t.Error("the refused line changed the log")
	}
	f.append(turn, "", "say-1", marotte.EntryKindText, marotte.EntryText{Text: "ordinary"})
	if got := mustRange(t, f, turn); got[len(got)-1].Seq != 1 {
		t.Errorf("the next append took seq %d, want 1: a size refusal uses up no seq",
			got[len(got)-1].Seq)
	}
}

// The whole-log cap refuses a crossing write before it happens; the cap is whatever the store passes.
func TestEntryLog_TheWholeLogCapRefusesBeforeTheWrite(t *testing.T) {
	ctx := t.Context()
	lg := openRunLog(t, t.TempDir(), "wf_1", withLogCap(400))

	opened, err := lg.OpenTurn(ctx, &TurnSpec{
		Source: marotte.TurnOpenNamePrompt,
		Prompt: &marotte.EntryPrompt{ID: "m-1", Text: "ask"},
	})
	if err != nil {
		t.Fatalf("open turn: %v", err)
	}
	filler := entryOf(opened.Turn, "", "say-1", marotte.EntryKindText,
		marotte.EntryText{Text: strings.Repeat("y", 400)})
	if err := lg.Append(ctx, filler); !errors.Is(err, errLogTooLarge) {
		t.Fatalf("a write past the cap answered %v, want errLogTooLarge", err)
	}
	entries, err := turnRange(lg, opened.Turn, 0)
	if err != nil {
		t.Fatalf("read the turn: %v", err)
	}
	wantShapes(t, entries, []string{"0:/turn_open"}, "the capped log")
}

// Remove refuses later appends, so a folding turn in a removed chat gets a clear answer.
func TestEntryLog_RemoveRefusesLaterAppends(t *testing.T) {
	f := newLogFixture(t)
	turn := f.prompt("hello")
	f.log.Remove()
	if err := f.log.Append(t.Context(), entryOf(turn, "", "late", marotte.EntryKindText,
		marotte.EntryText{Text: "x"})); !errors.Is(err, ErrTombstoned) {
		t.Errorf("an append after Remove answered %v, want ErrTombstoned", err)
	}
	if _, _, err := f.log.Revert(t.Context(), turn, marotte.TurnRevertCauseRewind, ""); !errors.Is(err, ErrTombstoned) {
		t.Errorf("a revert after Remove answered %v, want ErrTombstoned", err)
	}
}

// The repair read is TurnRange from an inclusive bound: `?after=1` is from 2.
func TestEntryLog_TurnRangeAnswersTheTailFromItsBound(t *testing.T) {
	f := newLogFixture(t)
	turn := f.prompt("hello")
	f.append(turn, "", "say-1", marotte.EntryKindText, marotte.EntryText{Text: "one"})
	f.append(turn, "", "say-2", marotte.EntryKindText, marotte.EntryText{Text: "two"})
	f.closeTurn(turn, marotte.TurnOutcomeCompleted)

	tail, err := turnRange(f.log, turn, 2)
	if err != nil {
		t.Fatalf("turn range: %v", err)
	}
	wantShapes(t, tail, []string{"2:/text", "3:/turn_close"}, "the tail from seq 2")
	if _, err := turnRange(f.log, "t-nosuchturn", 0); err == nil {
		t.Error("a range read of an unknown turn reported success")
	}
}

// A missing turn is the one caller-caused failure, so only it carries errTurnNotInLog; read and decode faults must
// reach the 500 arm, not tell the client a real turn does not exist.
func TestEntryLog_AMissingTurnCarriesTheSentinel(t *testing.T) {
	f := newLogFixture(t)
	turn := f.prompt("hello")
	f.closeTurn(turn, marotte.TurnOutcomeCompleted)

	if _, err := turnRange(f.log, "t-nosuchturn", 0); !errors.Is(err, errTurnNotInLog) {
		t.Errorf("TurnRange(unknown, 0) = %v, want errTurnNotInLog", err)
	}
	if _, err := turnRange(f.log, "t-nosuchturn", 3); !errors.Is(err, errTurnNotInLog) {
		t.Errorf("TurnRange(unknown, from 3) = %v, want errTurnNotInLog", err)
	}
	if _, _, err := turnPage(f.log, "t-nosuchturn", 0); !errors.Is(err, errTurnNotInLog) {
		t.Errorf("TurnPage(unknown) = %v, want errTurnNotInLog", err)
	}
	// The other direction, so a sentinel on every read fails.
	if _, err := turnRange(f.log, turn, 0); err != nil {
		t.Errorf("TurnRange(%q) = %v, want the turn's entries and no error", turn, err)
	}
}

// A malformed rewrite is refused with the log unchanged: the log could not be opened again.
func TestEntryLog_ARewriteMissingATurnOpenIsRefused(t *testing.T) {
	f := newLogFixture(t)
	if err := f.header.write(t.Context(), &marotte.Chat{ID: "c-abcdef01"}); err != nil {
		t.Fatalf("write header: %v", err)
	}
	turn := f.prompt("one")
	f.append(turn, "", "say-1", marotte.EntryKindText, marotte.EntryText{Text: "p"})
	f.closeTurn(turn, marotte.TurnOutcomeCompleted)
	merged, err := readWindow(f.log, 10, "", noByteBound)
	if err != nil {
		t.Fatalf("read the whole log: %v", err)
	}
	before := f.saved()
	// The counters are all a rewrite writes on the header.
	turnCount := f.readHeader().TurnCount

	malformed := slices.DeleteFunc(merged.Entries, func(e marotte.Entry) bool {
		return e.Kind == marotte.EntryKindTurnOpen
	})
	if err := f.log.Rewrite(t.Context(), malformed); err == nil {
		t.Fatal("a rewrite of a turn whose turn_open is missing reported success")
	}
	if got := f.saved(); !slices.Equal(got, before) {
		t.Error("the refused rewrite changed the log")
	}
	if got := f.readHeader().TurnCount; got != turnCount {
		t.Errorf("turn_count is %d after a refused rewrite, want %d unmoved", got, turnCount)
	}
	wantShapes(t, mustRange(t, f, turn),
		[]string{"0:/turn_open", "1:/text", "2:/turn_close"}, "the log after a refused rewrite")

	f.append(turn, "", "say-2", marotte.EntryKindText, marotte.EntryText{Text: "after"})
	if got := mustRange(t, f, turn); got[len(got)-1].Seq != 3 {
		t.Errorf("the append after a refused rewrite took seq %d, want 3", got[len(got)-1].Seq)
	}
}

// A rewrite saves only from the first turn that changed on. A line that stands behind a later turn's changed nothing.
func TestEntryLog_ARewriteLeavesTheTurnsBeforeTheFirstChange(t *testing.T) {
	f := newLogFixture(t)
	if err := f.header.write(t.Context(), &marotte.Chat{ID: "c-abcdef01"}); err != nil {
		t.Fatalf("write header: %v", err)
	}
	first := f.prompt("one")
	f.closeTurn(first, marotte.TurnOutcomeCompleted)
	second := f.prompt("two")
	f.append(first, "", "late", marotte.EntryKindText, marotte.EntryText{Text: "a result that came late"})
	f.closeTurn(second, marotte.TurnOutcomeCompleted)
	third := f.prompt("three")
	f.closeTurn(third, marotte.TurnOutcomeCompleted)
	ids := func() []string {
		return testsupport.ChatText(t, f.dir, `select turn || ':' || seq || ':' || id from entries order by turn, seq`)
	}
	entries, _, err := f.log.AllWithReverted(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	before := ids()

	if err := f.log.Rewrite(t.Context(), entries); err != nil {
		t.Fatalf("rewrite with the same entries: %v", err)
	}
	if got := ids(); !slices.Equal(got, before) {
		t.Errorf("rows = %v, want none of them saved again: %v", got, before)
	}

	for i := range entries {
		if entries[i].Turn == second && entries[i].Kind == marotte.EntryKindTurnClose {
			entries[i].Ts++
		}
	}
	if err := f.log.Rewrite(t.Context(), entries); err != nil {
		t.Fatalf("rewrite with a changed second turn: %v", err)
	}
	of := func(rows []string, turn string) []string {
		return slices.DeleteFunc(slices.Clone(rows), func(r string) bool { return !strings.HasPrefix(r, turn+":") })
	}
	after := ids()
	if !slices.Equal(of(after, first), of(before, first)) {
		t.Errorf("the first turn's rows = %v, want them as they were: %v", of(after, first), of(before, first))
	}
	for _, turn := range []string{second, third} {
		if slices.Equal(of(after, turn), of(before, turn)) {
			t.Errorf("turn %s was not saved again, so the log is out of order", turn)
		}
	}
	if got := len(mustRange(t, f, first)); got != 3 {
		t.Errorf("the first turn holds %d entries, want 3 with its late one", got)
	}
}

// The turns a rewrite saves stand whole in n order with seq renumbered, and it stamps only the counters.
func TestEntryLog_RewriteMakesTurnsContiguous(t *testing.T) {
	f := newLogFixture(t)
	if err := f.header.write(t.Context(), &marotte.Chat{ID: "c-abcdef01"}); err != nil {
		t.Fatalf("write header: %v", err)
	}
	first := f.prompt("one")
	second := f.openTurn(&TurnSpec{Source: marotte.TurnOpenNameWireTurnStart})
	f.append(first, "", "say-p", marotte.EntryKindText, marotte.EntryText{Text: "p"})
	f.append(second, "", "say-a", marotte.EntryKindText, marotte.EntryText{Text: "a"})
	f.closeTurn(second, marotte.TurnOutcomeCompleted)
	f.closeTurn(first, marotte.TurnOutcomeCompleted)

	merged, err := readWindow(f.log, 10, "", noByteBound)
	if err != nil {
		t.Fatalf("read the whole log: %v", err)
	}
	merged.Entries[0].Ts++
	if err := f.log.Rewrite(t.Context(), merged.Entries); err != nil {
		t.Fatalf("rewrite: %v", err)
	}

	after, err := readWindow(f.log, 10, "", noByteBound)
	if err != nil {
		t.Fatalf("read the rewritten log: %v", err)
	}
	if got := turnsOf(after.Entries); strings.Join(got, ",") != first+","+second {
		t.Errorf("the rewritten log holds turn groups %v, want each contiguous in n order (%s then %s)",
			got, first, second)
	}
	wantShapes(t, mustRange(t, f, first),
		[]string{"0:/turn_open", "1:/text", "2:/turn_close"}, "the first turn after a rewrite")
	// No provenance stamp: only counters re-cached from the merged log.
	if h := f.readHeader(); h.TurnCount != 2 {
		t.Errorf("turn_count is %d after the rewrite, want the 2 turns the merged log holds", h.TurnCount)
	}
	if id, held := f.log.NewestRevert(); held {
		t.Errorf("the rewritten log reports newest revert %q, want none", id)
	}
	if len(after.Entries) != len(merged.Entries) {
		t.Errorf("the rewrite holds %d entries, want the %d it was handed", len(after.Entries), len(merged.Entries))
	}
}

// A workflow's log has no header; the log's own rules hold for both.
func TestEntryLog_ARunRootNeedsNoHeader(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	lg := openRunLog(t, dir, "wf_1")

	step, err := lg.OpenTurn(ctx, &TurnSpec{
		Source: marotte.TurnOpenNameWorkflowStep, Run: "wf_1",
		NodePath: "build", SessionID: "sess_1",
	})
	if err != nil {
		t.Fatalf("open step turn: %v", err)
	}
	if err := lg.Append(ctx, entryOf(step.Turn, "", "say-1", marotte.EntryKindText,
		marotte.EntryText{Text: "building"})); err != nil {
		t.Fatalf("append: %v", err)
	}

	reopened := openRunLog(t, dir, "wf_1")
	entries, err := turnRange(reopened, step.Turn, 0)
	if err != nil {
		t.Fatalf("read the step turn: %v", err)
	}
	wantShapes(t, entries,
		[]string{"0:/turn_open", "1:/text", "2:/turn_close"}, "the reopened step turn")
	var footer marotte.EntryTurnClose
	if err := json.Unmarshal(entries[2].Payload, &footer); err != nil {
		t.Fatalf("parse the synthesized closer: %v", err)
	}
	if footer.Model != "" {
		t.Errorf("the closer stamped model %q, want none: a run root has no header to read", footer.Model)
	}
	if head := testsupport.ChatHead(t, dir, "wf_1"); head != "" {
		t.Errorf("the workflow has the record %s, want none", head)
	}
}

func mustRange(t *testing.T, f *logFixture, turn string) []marotte.Entry {
	t.Helper()
	entries, err := turnRange(f.log, turn, 0)
	if err != nil {
		t.Fatalf("turn range %q: %v", turn, err)
	}
	return entries
}

func turnsOf(entries []marotte.Entry) []string {
	var out []string
	var prev string
	for i := range entries {
		if entries[i].Turn != prev {
			out = append(out, entries[i].Turn)
			prev = entries[i].Turn
		}
	}
	return out
}

// toolResultsOf is every tool_result the log holds for call id, in file order.
func (f *logFixture) toolResultsOf(id string) []marotte.EntryToolResult {
	f.t.Helper()
	all, err := f.log.All(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	var out []marotte.EntryToolResult
	for i := range all {
		if all[i].Kind == marotte.EntryKindToolResult && all[i].ID == marotte.ToolResultID(id) {
			var r marotte.EntryToolResult
			if err := json.Unmarshal(all[i].Payload, &r); err != nil {
				f.t.Fatal(err)
			}
			out = append(out, r)
		}
	}
	return out
}

// A reopened log rebuilds its settlement from its lines: a crash's abort of an open call is provisional, so a late
// engine result replaces it once, and a refusal after a completion files nothing.
func TestEntryLog_AReopenedLogSettlesALateResultOnce(t *testing.T) {
	f := newLogFixture(t)
	turn := f.prompt("go")
	f.append(turn, "", "call-1", marotte.EntryKindToolCall, marotte.EntryToolCall{ID: "call-1", Status: marotte.ToolInProgress})
	f.reopen()
	if got := f.toolResultsOf("call-1"); len(got) != 1 || !got[0].Provisional {
		t.Fatalf("results after the reopen = %+v, want the recovery's provisional abort", got)
	}
	late := func(r marotte.EntryToolResult) {
		t.Helper()
		e := entryOf("", "", marotte.ToolResultID("call-1"), marotte.EntryKindToolResult, r)
		if _, err := f.log.AppendLate(t.Context(), nil, "", &LateResult{Result: e}); err != nil {
			t.Fatal(err)
		}
	}
	late(marotte.EntryToolResult{Status: marotte.ToolCompleted, Output: "done"})
	late(marotte.EntryToolResult{Status: marotte.ToolFailed, HookRefusal: &marotte.HookRefusal{Hook: "g"}})
	got := f.toolResultsOf("call-1")
	if len(got) != 2 || got[1].Status != marotte.ToolCompleted {
		t.Errorf("results = %+v, want the abort and one completion", got)
	}
	f.reopen()
	late(marotte.EntryToolResult{Status: marotte.ToolCompleted, Output: "again"})
	if got := f.toolResultsOf("call-1"); len(got) != 2 {
		t.Errorf("a reopened log filed %d results, want the completion final across the reopen", len(got))
	}
}

// A duplicate create of a call the turn holds files nothing; an append of it answers marotte.ErrSettled.
func TestEntryLog_ADuplicateCreateIsSettled(t *testing.T) {
	f := newLogFixture(t)
	turn := f.prompt("go")
	call := marotte.EntryToolCall{ID: "call-1", Status: marotte.ToolInProgress}
	f.append(turn, "", "call-1", marotte.EntryKindToolCall, call)
	if err := f.log.Append(t.Context(), entryOf(turn, "", "call-1", marotte.EntryKindToolCall, call)); !errors.Is(err, marotte.ErrSettled) {
		t.Errorf("duplicate create = %v, want ErrSettled", err)
	}
}

// resultsIn is turn's tool_result payloads for call id, in file order.
func (f *logFixture) resultsIn(turn, id string) []marotte.EntryToolResult {
	f.t.Helper()
	all, err := f.log.All(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	var out []marotte.EntryToolResult
	for i := range all {
		if all[i].Turn == turn && all[i].Kind == marotte.EntryKindToolResult && all[i].ID == marotte.ToolResultID(id) {
			var r marotte.EntryToolResult
			if err := json.Unmarshal(all[i].Payload, &r); err != nil {
				f.t.Fatal(err)
			}
			out = append(out, r)
		}
	}
	return out
}

// A late engine result for a reused call id belongs to the newest turn holding it: an open call there takes it, a
// final one makes it a repeat that files nothing, and the older turn's card keeps its close's abort either way.
func TestEntryLog_ALateResultOfAReusedIDBelongsToTheNewestTurn(t *testing.T) {
	for _, tc := range []struct {
		name      string
		newer     []marotte.EntryToolResult
		wantNewer []string
	}{
		{name: "a repeat after the newer turn's completion", newer: []marotte.EntryToolResult{{Status: marotte.ToolCompleted, Output: "two"}}, wantNewer: []string{"two"}},
		{name: "the older completion while the newer call runs", wantNewer: []string{"late"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLogFixture(t)
			call := marotte.EntryToolCall{ID: "call-1", Status: marotte.ToolInProgress}
			older := f.prompt("one")
			f.append(older, "", "call-1", marotte.EntryKindToolCall, call)
			f.append(older, "", marotte.ToolResultID("call-1"), marotte.EntryKindToolResult, marotte.ClosedResult(&marotte.ToolCall{}))
			f.closeTurn(older, marotte.TurnOutcomeCompleted)
			newer := f.prompt("two")
			f.append(newer, "", "call-1", marotte.EntryKindToolCall, call)
			for _, r := range tc.newer {
				f.append(newer, "", marotte.ToolResultID("call-1"), marotte.EntryKindToolResult, r)
			}
			late := entryOf("", "", marotte.ToolResultID("call-1"), marotte.EntryKindToolResult,
				marotte.EntryToolResult{Status: marotte.ToolCompleted, Output: "late"})
			if _, err := f.log.AppendLate(t.Context(), nil, "", &LateResult{Result: late}); err != nil {
				t.Fatal(err)
			}
			if got := f.resultsIn(older, "call-1"); len(got) != 1 || !got[0].Provisional {
				t.Errorf("older turn's results = %+v, want only the close's abort", got)
			}
			got := f.resultsIn(newer, "call-1")
			outputs := make([]string, 0, len(got))
			for i := range got {
				outputs = append(outputs, got[i].Output)
			}
			if !slices.Equal(outputs, tc.wantNewer) {
				t.Errorf("newer turn's outputs = %q, want %q", outputs, tc.wantNewer)
			}
			if owner, final, ok := f.log.Owner("call-1"); !ok || !final || owner != newer {
				t.Errorf("Owner = %q, %v, %v, want the newer turn, final", owner, final, ok)
			}
		})
	}
}

// Execution evidence is a line, so a reopened log still knows the call ran and files a late intercept as an
// ordinary failure.
func TestEntryLog_AReopenedLogKeepsACallsRanEvidence(t *testing.T) {
	f := newLogFixture(t)
	turn := f.prompt("go")
	f.append(turn, "", "call-1", marotte.EntryKindToolCall,
		marotte.EntryToolCall{ID: "call-1", ToolID: "execute_bash", ToolName: "execute_bash", Status: marotte.ToolInProgress})
	ran, err := f.log.NoteRan(t.Context(), turn, "call-1", "T")
	if err != nil || ran == nil || ran.Kind != marotte.EntryKindToolRan {
		t.Fatalf("NoteRan = %+v, %v, want a filed tool_ran", ran, err)
	}
	if again, err := f.log.NoteRan(t.Context(), turn, "call-1", "T"); again != nil || err != nil {
		t.Errorf("a second NoteRan = %+v, %v, want nothing filed", again, err)
	}
	f.reopen()
	if !f.log.Ran(turn, "call-1") {
		t.Fatal("Ran = false after the reopen")
	}
	refused := marotte.EntryToolResult{
		Status:      marotte.ToolFailed,
		Output:      "Tool \"execute_bash\" was intercepted by PreToolUse hooks before execution.\n",
		HookRefusal: &marotte.HookRefusal{Hook: "guard"},
	}
	late := entryOf("", "", marotte.ToolResultID("call-1"), marotte.EntryKindToolResult, refused)
	if _, err := f.log.AppendLate(t.Context(), nil, "", &LateResult{Result: late}); err != nil {
		t.Fatal(err)
	}
	got := f.resultsIn(turn, "call-1")
	if len(got) != 2 || got[1].Status != marotte.ToolFailed || got[1].HookRefusal != nil {
		t.Errorf("results = %+v, want the recovery abort and a failure with no hook refusal", got)
	}
}

// Two turns each announced call-1 and closed with it in flight: a late result naming no turn cannot say which
// issuance it settles, so it files nothing and both cards keep their close's abort.
func TestEntryLog_ALateResultOfAReissuedIDWithNoOpenCallFilesNothing(t *testing.T) {
	f := newLogFixture(t)
	call := marotte.EntryToolCall{ID: "call-1", Status: marotte.ToolInProgress}
	var turns []string
	for _, prompt := range []string{"one", "two"} {
		turn := f.prompt(prompt)
		f.append(turn, "", "call-1", marotte.EntryKindToolCall, call)
		f.append(turn, "", marotte.ToolResultID("call-1"), marotte.EntryKindToolResult, marotte.ClosedResult(&marotte.ToolCall{}))
		f.closeTurn(turn, marotte.TurnOutcomeCompleted)
		turns = append(turns, turn)
	}
	for _, out := range []string{"one-done", "two"} {
		late := entryOf("", "", marotte.ToolResultID("call-1"), marotte.EntryKindToolResult,
			marotte.EntryToolResult{Status: marotte.ToolCompleted, Output: out})
		if _, err := f.log.AppendLate(t.Context(), nil, "", &LateResult{Result: late}); err != nil {
			t.Fatal(err)
		}
	}
	for _, turn := range turns {
		if got := f.resultsIn(turn, "call-1"); len(got) != 1 || !got[0].Provisional {
			t.Errorf("turn %s's results = %+v, want only the close's abort", turn, got)
		}
	}
	if ran, err := f.log.NoteRan(t.Context(), turns[1], "call-1", "T"); err != nil || ran == nil {
		t.Fatalf("premise: NoteRan = %+v, %v", ran, err)
	}
	if _, final, ok := f.log.Owner("call-1"); !ok || !final {
		t.Errorf("Owner = final %v, ok %v, want a frame for the reissued id to file nothing", final, ok)
	}
}

// A late result for a call its turn knows only by execution evidence files nothing: with no create the persisted
// result would have no card, and the call's own delayed create still files.
func TestEntryLog_ALateResultWithNoCreateFilesNothing(t *testing.T) {
	f := newLogFixture(t)
	turn := f.prompt("go")
	if ran, err := f.log.NoteRan(t.Context(), turn, "call-1", "T"); err != nil || ran == nil {
		t.Fatalf("premise: NoteRan = %+v, %v", ran, err)
	}
	late := entryOf("", "", marotte.ToolResultID("call-1"), marotte.EntryKindToolResult,
		marotte.EntryToolResult{Status: marotte.ToolCompleted, Output: "ok"})
	filed, err := f.log.AppendLate(t.Context(), nil, "", &LateResult{Result: late})
	if err != nil || len(filed) != 0 {
		t.Errorf("AppendLate filed %d entries (%v), want none", len(filed), err)
	}
	f.append(turn, "", "call-1", marotte.EntryKindToolCall, marotte.EntryToolCall{ID: "call-1", Status: marotte.ToolInProgress})
}

// A refused call no turn knows files in the turn that read its frame, not the newest one.
func TestStoreAppendLate_AnUnannouncedRefusalFilesInTheTurnThatReadIt(t *testing.T) {
	s, _ := newTestStore(t)
	const id = marotte.ChatID("c1")
	var turns []string
	for _, prompt := range []string{"one", "two"} {
		opened, err := s.OpenTurn(t.Context(), id, &TurnSpec{
			Source: marotte.TurnOpenNamePrompt, Prompt: &marotte.EntryPrompt{ID: "m-" + prompt, Text: prompt},
		}, func(c *marotte.Chat) { c.Name = "Late" })
		if err != nil {
			t.Fatal(err)
		}
		turns = append(turns, opened.Turn)
		if prompt == "one" {
			closeTurn(t, s, id, opened.Turn, marotte.TurnOutcomeCompleted)
		}
	}
	call := entryOf("", "", "call-1", marotte.EntryKindToolCall, marotte.EntryToolCall{ID: "call-1", Status: marotte.ToolFailed})
	res := entryOf("", "", marotte.ToolResultID("call-1"), marotte.EntryKindToolResult, marotte.EntryToolResult{Status: marotte.ToolFailed})
	filed, err := s.AppendLate(t.Context(), id, &LateResult{Call: call, Result: res, Turn: turns[0]})
	if err != nil || len(filed) != 2 {
		t.Fatalf("AppendLate filed %d entries (%v), want the call and its result", len(filed), err)
	}
	for _, e := range filed {
		if e.Turn != turns[0] {
			t.Errorf("%s filed in %s, want the turn that read the frame %s", e.Kind, e.Turn, turns[0])
		}
	}
}

// A late refused call filed in the issuer lane follows the issuer rule: a batched delegate's first text does not take
// the issuer from the chat lane, nor does its steering box or hook card, and a delegate that has filed a call issues.
func TestEntryLog_ALateRefusalInTheIssuerLaneSkipsABatchedDelegatesFirstText(t *testing.T) {
	for _, tc := range []struct {
		name  string
		filed *marotte.EntryToolCall
		want  string
	}{
		{name: "a batched delegate's first text", want: ""},
		{
			name:  "a delegate whose lane holds only its steering box",
			filed: &marotte.EntryToolCall{ID: marotte.SteeringCallIDPrefix + "1", Kind: marotte.ToolKindSteering, Status: marotte.ToolCompleted},
			want:  "",
		},
		{
			name:  "a delegate whose lane holds only a hook card",
			filed: &marotte.EntryToolCall{ID: "hook-op-1", Kind: marotte.ToolKindHook, Status: marotte.ToolCompleted},
			want:  "",
		},
		{name: "a delegate that filed a call", filed: &marotte.EntryToolCall{ID: "read-1", Status: marotte.ToolInProgress}, want: "d-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLogFixture(t)
			turn := f.prompt("go")
			f.append(turn, "", "s1", marotte.EntryKindText, marotte.EntryText{Text: "two delegates"})
			f.append(turn, "", "call-1", marotte.EntryKindToolCall,
				marotte.EntryToolCall{ID: "call-1", AgentSubtaskID: "d-1", Status: marotte.ToolInProgress})
			if tc.filed != nil {
				f.append(turn, "d-1", tc.filed.ID, marotte.EntryKindToolCall, *tc.filed)
			}
			f.append(turn, "d-1", "d1-s1", marotte.EntryKindThinking, marotte.EntryThinking{Text: "starting"})
			call := entryOf("", "", "call-2", marotte.EntryKindToolCall, marotte.EntryToolCall{ID: "call-2", Status: marotte.ToolFailed})
			res := entryOf("", "", marotte.ToolResultID("call-2"), marotte.EntryKindToolResult, marotte.EntryToolResult{Status: marotte.ToolFailed})
			filed, err := f.log.AppendLate(t.Context(), nil, turn, &LateResult{Call: call, Result: res, InIssuerLane: true})
			if err != nil || len(filed) != 2 {
				t.Fatalf("AppendLate filed %d entries (%v), want the call and its result", len(filed), err)
			}
			for _, e := range filed {
				if e.Lane != tc.want {
					t.Errorf("%s filed in lane %q, want %q", e.Kind, e.Lane, tc.want)
				}
			}
		})
	}
}
