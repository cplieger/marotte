package turnlog

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/wirenum"
)

// recorder is a Sink that assigns seq per turn and keeps every line, so a test can read
// back the seal order.
// recorder is the sink a test turn files into, with a log's settlement (marotte.Settlement).
type recorder struct {
	t       *testing.T
	seq     map[string]uint64
	settle  *marotte.Settlement
	fail    error
	entries []marotte.Entry
}

func (r *recorder) NoteRan(ctx context.Context, turn, callID, terminalID string) (*marotte.Entry, error) {
	e := &marotte.Entry{
		ID: marotte.ToolRanID(callID), Turn: turn, Kind: marotte.EntryKindToolRan,
		Payload: json.RawMessage(`{"terminal_id":"` + terminalID + `"}`),
	}
	if err := r.Append(ctx, e); err != nil {
		if errors.Is(err, marotte.ErrSettled) {
			return nil, nil
		}
		return nil, err
	}
	return e, nil
}

func (r *recorder) Ran(turn, callID string) bool { return r.settle.Ran(turn, callID) }

func (r *recorder) Owner(callID string) (turn string, final, ok bool) {
	var turns []string
	for _, e := range r.entries {
		if !slices.Contains(turns, e.Turn) {
			turns = append(turns, e.Turn)
		}
	}
	return r.settle.Owner(callID, turns)
}

// seal fails the test on an operation error and answers what it sealed; a method because
// Go cannot spread two return values into a call that also passes t.
func (r *recorder) seal(sealed []Sealed, err error) []Sealed {
	r.t.Helper()
	if err != nil {
		r.t.Fatalf("accumulator operation: %v", err)
	}
	return sealed
}

func (r *recorder) Append(_ context.Context, e *marotte.Entry) error {
	if r.fail != nil {
		return r.fail
	}
	commit, ok := r.settle.Settle(e)
	if !ok {
		return marotte.ErrSettled
	}
	commit()
	e.Seq = wirenum.CounterOf(r.seq[e.Turn])
	r.seq[e.Turn]++
	e.Ts = wirenum.Int64(len(r.entries) + 1)
	r.entries = append(r.entries, *e)
	return nil
}

// shape is one entry as "<lane>/<kind>", the two envelope fields every sealing rule
// is about.
func (r *recorder) shape() []string {
	out := make([]string, 0, len(r.entries))
	for _, e := range r.entries {
		out = append(out, e.Lane+"/"+string(e.Kind))
	}
	return out
}

func (r *recorder) ids() []string {
	out := make([]string, 0, len(r.entries))
	for _, e := range r.entries {
		out = append(out, e.ID)
	}
	return out
}

func (r *recorder) text(k int) string {
	var payload marotte.EntryText
	if err := json.Unmarshal(r.entries[k].Payload, &payload); err != nil {
		return "<unparseable: " + err.Error() + ">"
	}
	return payload.Text
}

func open(t *testing.T) (*Turn, *recorder) {
	t.Helper()
	r := &recorder{t: t, seq: make(map[string]uint64), settle: marotte.NewSettlement()}
	return Open("t-1", r), r
}

func equalShape(t *testing.T, got, want []string, what string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("%s sealed %v, want %v", what, got, want)
	}
}

// The sealing table, one case per row, asserting WHICH entries sealed in what order: when
// any entry takes a seq, no earlier entry in the same lane is still open.
func TestSealingTable(t *testing.T) {
	ctx := t.Context()

	t.Run("a text delta with the same say id extends the open entry", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "Hel"))
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "lo"))
		if len(rec.entries) != 0 {
			t.Fatalf("an extended entry sealed %v, want nothing", rec.shape())
		}
		if got := turn.OpenEntries(); len(got) != 1 || got[0].Text != "Hello" || got[0].N != 2 {
			t.Errorf("open entry is %+v, want Hello over 2 deltas", got)
		}
	})

	t.Run("a text delta with a NEW say id seals the open entry", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "first"))
		rec.seal(turn.TextDelta(ctx, "", "s2-say", "second"))
		equalShape(t, rec.shape(), []string{"/text"}, "a new say id")
		if got := rec.ids(); got[0] != "s1-say" {
			t.Errorf("sealed entry id %q, want the say id s1-say", got[0])
		}
	})

	t.Run("a thinking delta seals a text entry in the same lane", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "prose"))
		rec.seal(turn.ThinkingDelta(ctx, "", "r1-say", "thought"))
		equalShape(t, rec.shape(), []string{"/text"}, "a kind switch")
		if got := turn.OpenEntries(); got[0].Kind != marotte.EntryKindThinking {
			t.Errorf("open entry kind %q, want thinking", got[0].Kind)
		}
	})

	t.Run("a tool_call seals its own lane only", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "parent"))
		rec.seal(turn.TextDelta(ctx, "d1", "s2-say", "delegate"))
		rec.seal(turn.ToolCall(ctx, "", &marotte.EntryToolCall{ID: "call-1"}))
		equalShape(t, rec.shape(), []string{"/text", "/tool_call"}, "a laned append")
		if got := turn.OpenEntries(); len(got) != 1 || got[0].Lane != "d1" {
			t.Errorf("open entries are %+v, want the delegate's alone", got)
		}
	})

	t.Run("a hook card is a tool_call in lane \"\"", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "prose"))
		rec.seal(turn.ToolCall(ctx, "", &marotte.EntryToolCall{ID: "hook-1", Kind: marotte.ToolKindHook}))
		equalShape(t, rec.shape(), []string{"/text", "/tool_call"}, "a hook card")
	})

	t.Run("an invocation is filed in the ISSUER's lane with the delegate uuid", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "before"))
		rec.seal(turn.Invocation(ctx, "", "delegate-uuid", &marotte.EntryToolCall{ID: "act-1"}))
		rec.seal(turn.TextDelta(ctx, "", "s2-say", "after"))
		equalShape(t, rec.shape(), []string{"/text", "/tool_call"}, "an invocation")
		var call marotte.EntryToolCall
		if err := json.Unmarshal(rec.entries[1].Payload, &call); err != nil {
			t.Fatalf("parse invocation payload: %v", err)
		}
		if call.AgentSubtaskID != "delegate-uuid" {
			t.Errorf("agent_subtask_id is %q, want the delegate uuid", call.AgentSubtaskID)
		}
		if rec.entries[1].Lane != "" {
			t.Errorf("invocation lane is %q, want the issuer's \"\"", rec.entries[1].Lane)
		}
	})

	t.Run("a batched sibling invocation stays in the issuer's lane after the first delegate's delta", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "two delegates"))
		rec.seal(turn.Invocation(ctx, turn.IssuerLane(), "d1", &marotte.EntryToolCall{ID: "act-1"}))
		rec.seal(turn.ThinkingDelta(ctx, "d1", "d1-think", "starting"))
		rec.seal(turn.Invocation(ctx, turn.IssuerLane(), "d2", &marotte.EntryToolCall{ID: "act-2"}))
		equalShape(t, rec.shape(), []string{"/text", "/tool_call", "/tool_call"}, "a batch of two invocations")
	})

	t.Run("a hook card in a batched delegate's lane leaves the issuer with the batch", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "two delegates"))
		rec.seal(turn.Invocation(ctx, turn.IssuerLane(), "d1", &marotte.EntryToolCall{ID: "act-1"}))
		rec.seal(turn.ToolCall(ctx, "d1", &marotte.EntryToolCall{ID: "hook-op-1", Kind: marotte.ToolKindHook}))
		rec.seal(turn.ThinkingDelta(ctx, "d1", "d1-think", "starting"))
		rec.seal(turn.Invocation(ctx, turn.IssuerLane(), "d2", &marotte.EntryToolCall{ID: "act-2"}))
		equalShape(t, rec.shape(), []string{"/text", "/tool_call", "d1/tool_call", "/tool_call"}, "a batch whose delegate fired a hook")
	})

	t.Run("a delegate that has filed a call issues its own invocation", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.Invocation(ctx, "", "d1", &marotte.EntryToolCall{ID: "act-1"}))
		rec.seal(turn.ToolCall(ctx, "d1", &marotte.EntryToolCall{ID: "read-1"}))
		rec.seal(turn.TextDelta(ctx, "d1", "d1-say", "delegating"))
		if got := turn.IssuerLane(); got != "d1" {
			t.Fatalf("IssuerLane() is %q, want the working delegate d1", got)
		}
		rec.seal(turn.Invocation(ctx, turn.IssuerLane(), "d1-child", &marotte.EntryToolCall{ID: "act-2"}))
		equalShape(t, rec.shape(), []string{"/tool_call", "d1/tool_call", "d1/text", "d1/tool_call"}, "a nested invocation")
	})

	t.Run("a tool_result lands in its CALL's lane, not the update's", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.ToolCall(ctx, "d1", &marotte.EntryToolCall{ID: "call-1"}))
		rec.seal(turn.ToolResult(ctx, "", "call-1", &marotte.EntryToolResult{Status: marotte.ToolCompleted}))
		equalShape(t, rec.shape(), []string{"d1/tool_call", "d1/tool_result"}, "a disagreeing update")
		if got := rec.ids()[1]; got != "call-1:result" {
			t.Errorf("result entry id %q, want call-1:result", got)
		}
	})

	t.Run("a steer_ack lands in the chunk's own lane", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "d1", "s1-say", "prose"))
		rec.seal(turn.SteerAck(ctx, "d1", "steer-7", "did it"))
		equalShape(t, rec.shape(), []string{"d1/text", "d1/steer_ack"}, "an ack")
		if got := rec.ids()[1]; got != "steer-7:ack" {
			t.Errorf("ack entry id %q, want steer-7:ack", got)
		}
	})

	t.Run("a steer seals NO lane", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "parent"))
		rec.seal(turn.TextDelta(ctx, "d1", "s2-say", "delegate"))
		rec.seal(turn.Steer(ctx, "steer-1", &marotte.EntrySteer{Text: "also do X"}))
		equalShape(t, rec.shape(), []string{"/steer"}, "a steer")
		if got := turn.OpenEntries(); len(got) != 2 {
			t.Errorf("open entries after a steer are %+v, want both lanes still open", got)
		}
	})

	t.Run("a turn_bind follows the lane-less rule with no exception", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "d1", "s1-say", "delegate"))
		rec.seal(turn.TurnBind(ctx, marotte.EntryTurnBind{KASMessageID: "kas-1"}))
		equalShape(t, rec.shape(), []string{"d1/text", "/turn_bind"}, "a turn_bind")
	})

	t.Run("a plan equal to the newest plan seals nothing", func(t *testing.T) {
		turn, rec := open(t)
		plan := marotte.EntryPlan{Entries: []marotte.PlanEntry{{Content: "step"}}}
		rec.seal(turn.Plan(ctx, plan))
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "prose"))
		rec.seal(turn.Plan(ctx, plan))
		equalShape(t, rec.shape(), []string{"/plan"}, "a duplicate plan")
		if got := turn.OpenEntries(); len(got) != 1 {
			t.Errorf("a dropped plan sealed the open entry: %+v", got)
		}
	})

	t.Run("a plan whose entries differ seals every lane", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.Plan(ctx, marotte.EntryPlan{Entries: []marotte.PlanEntry{{Content: "a"}}}))
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "prose"))
		rec.seal(turn.Plan(ctx, marotte.EntryPlan{Entries: []marotte.PlanEntry{{Content: "b"}}}))
		equalShape(t, rec.shape(), []string{"/plan", "/text", "/plan"}, "a changed plan")
	})

	t.Run("a compaction, a failure and a safety block each seal every lane", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "a"))
		rec.seal(turn.Compaction(ctx, "summary", 0))
		rec.seal(turn.TextDelta(ctx, "", "s2-say", "b"))
		rec.seal(turn.CompactionFailed(ctx, "too big"))
		rec.seal(turn.TextDelta(ctx, "", "s3-say", "c"))
		rec.seal(turn.SafetyBlocked(ctx, []string{"p1"}))
		rec.seal(turn.TextDelta(ctx, "", "s4-say", "d"))
		rec.seal(turn.ModelSwitched(ctx, &marotte.EntryModelSwitched{From: "old", To: "new"}))
		equalShape(t, rec.shape(), []string{
			"/text", "/compaction", "/text", "/compaction_failed",
			"/text", "/safety_blocked", "/text", "/model_switched",
		}, "the lane-less kinds")
	})

	t.Run("a delegate's text is not sealed by another lane's card", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "d1", "s1-say", "one "))
		rec.seal(turn.ToolCall(ctx, "", &marotte.EntryToolCall{ID: "call-1"}))
		rec.seal(turn.TextDelta(ctx, "d1", "s1-say", "two"))
		equalShape(t, rec.shape(), []string{"/tool_call"}, "a foreign lane's card")
		if got := turn.OpenEntries(); got[0].Text != "one two" {
			t.Errorf("delegate text is %q, want the whole paragraph", got[0].Text)
		}
	})
}

// A compaction id is derived from the summary bytes, so the live entry and its
// replayed twin carry one id.
func TestCompactionEntryIDIsDerivedFromTheSummary(t *testing.T) {
	turn, rec := open(t)
	rec.seal(turn.Compaction(t.Context(), "the summary", 0))
	want := marotte.CompactionEntryID([]byte("the summary"), 0)
	if got := rec.ids()[0]; got != want {
		t.Errorf("compaction entry id %q, want %q", got, want)
	}
}

// A say a seal split gives its later segments <say>#k, so the two sides of the merge
// agree on the segment ids.
func TestASplitSayTakesASegmentSuffix(t *testing.T) {
	ctx := t.Context()
	turn, rec := open(t)
	rec.seal(turn.TextDelta(ctx, "", "s1-say", "before "))
	rec.seal(turn.Plan(ctx, marotte.EntryPlan{Entries: []marotte.PlanEntry{{Content: "a"}}}))
	rec.seal(turn.TextDelta(ctx, "", "s1-say", "after"))
	rec.seal(turn.Close(ctx, marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))
	want := []string{"s1-say", "s1-say#2"}
	got := []string{rec.ids()[0], rec.ids()[2]}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("split say ids are %v, want %v", got, want)
	}
	if marotte.SayIDOf("s1-say#2") != "s1-say" {
		t.Error("SayIDOf does not invert the segment suffix this rule mints")
	}
}

func TestSteerCarryIsSettledAtTheSeal(t *testing.T) {
	ctx := t.Context()

	t.Run("a prefix-bearing carry is dropped before the card", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "done. "))
		turn.SetCarry("", "s1-say", SteerAckPrefix+"7: partial")
		rec.seal(turn.ToolCall(ctx, "", &marotte.EntryToolCall{ID: "call-1"}))
		equalShape(t, rec.shape(), []string{"/text", "/tool_call"}, "a dropped carry")
		if got := rec.text(0); got != "done. " {
			t.Errorf("sealed text is %q, want the unclosed marker dropped", got)
		}
		if rec.entries[0].Seq >= rec.entries[1].Seq {
			t.Error("the text entry did not seal before the card")
		}
	})

	t.Run("a prefix-bearing carry holding a bracket is shown", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "see "))
		turn.SetCarry("", "s1-say", SteerAckPrefix+"abc].")
		rec.seal(turn.ToolCall(ctx, "", &marotte.EntryToolCall{ID: "call-1"}))
		if got := rec.text(0); got != "see "+SteerAckPrefix+"abc]." {
			t.Errorf("sealed text is %q, want the carry appended", got)
		}
	})

	t.Run("a prose carry becomes the sealed entry's last delta", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "see "))
		turn.SetCarry("", "s1-say", "[note")
		sealed := rec.seal(turn.ToolCall(ctx, "", &marotte.EntryToolCall{ID: "call-1"}))
		if got := rec.text(0); got != "see [note" {
			t.Errorf("sealed text is %q, want the released carry appended", got)
		}
		if sealed[0].Delta != "[note" {
			t.Errorf("released delta is %q, want the carry, so entry_delta can precede entry_sealed", sealed[0].Delta)
		}
	})

	t.Run("a released carry with nothing open opens an entry and seals it", func(t *testing.T) {
		turn, rec := open(t)
		turn.SetCarry("d1", "s9-say", "[tail")
		rec.seal(turn.ToolCall(ctx, "d1", &marotte.EntryToolCall{ID: "call-1"}))
		equalShape(t, rec.shape(), []string{"d1/text", "d1/tool_call"}, "a carry with nothing open")
		if got := rec.text(0); got != "[tail" {
			t.Errorf("opened-and-sealed text is %q, want the carry", got)
		}
		if got := rec.ids()[0]; got != "s9-say" {
			t.Errorf("entry id %q, want the say the carry came from", got)
		}
	})

	t.Run("the carry is handed back once so the filter can re-join it", func(t *testing.T) {
		turn, _ := open(t)
		turn.SetCarry("", "s1-say", "[STE")
		if got, _, sealed, err := turn.TakeCarry(ctx, "", "s1-say"); got != "[STE" || len(sealed) != 0 || err != nil {
			t.Errorf("TakeCarry is %q, %d sealed, %v; want the withheld text and no seal", got, len(sealed), err)
		}
		if got, _, _, _ := turn.TakeCarry(ctx, "", "s1-say"); got != "" {
			t.Errorf("a second TakeCarry is %q, want empty", got)
		}
	})

	t.Run("another message's delta settles the carry into its own say", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "see "))
		turn.SetCarry("", "", "[note")
		got, _, sealed, err := turn.TakeCarry(ctx, "", "s2-say")
		rec.seal(sealed, err)
		if got != "" {
			t.Errorf("TakeCarry handed over %q, want nothing across a message boundary", got)
		}
		equalShape(t, rec.shape(), []string{"/text"}, "a carry settled at a message boundary")
		if text := rec.text(0); text != "see [note" {
			t.Errorf("sealed text is %q, want the carry back in its say", text)
		}
	})

	t.Run("an id-less carry belongs to the say a steer ack interrupted", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "one. "))
		rec.seal(turn.SteerAck(ctx, "", "steer-1", "noted"))
		turn.SetCarry("", "", "[note")
		got, _, sealed, err := turn.TakeCarry(ctx, "", "s2-say")
		rec.seal(sealed, err)
		if got != "" {
			t.Errorf("TakeCarry handed %q to another message, want the carry kept in s1-say", got)
		}
		if ids := rec.ids(); len(ids) != 3 || ids[2] != "s1-say#2" || rec.text(2) != "[note" {
			t.Errorf("entries are %v, want the carry settled as s1-say#2", ids)
		}
	})

	t.Run("a carry under a minted say joins any message", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "", "one. "))
		turn.SetCarry("", "", "[STE")
		if got, _, sealed, _ := turn.TakeCarry(ctx, "", "s1-say"); got != "[STE" || len(sealed) != 0 {
			t.Errorf("TakeCarry is %q with %d sealed, want the carry joined", got, len(sealed))
		}
	})
}

// longPlaceholder is the assistant message KAS 3.10.2 inserts to keep alternation.
const longPlaceholder = "(No assistant response was recorded for the preceding turn. This placeholder was inserted " +
	"automatically to preserve message alternation \u2014 it is not a reply the assistant produced.)"

func TestSeal_DropsAWholeAlternationEchoCarry(t *testing.T) {
	ctx := t.Context()
	for name, carry := range map[string]string{"alone": longPlaceholder, "then a newline": longPlaceholder + "\n"} {
		t.Run(name, func(t *testing.T) {
			turn, rec := open(t)
			turn.SetCarry("", "s1-say", carry)
			rec.seal(turn.SealOpen(ctx))
			if len(rec.entries) != 0 {
				t.Errorf("the seal filed %v, want nothing for a carry of %q", rec.shape(), carry)
			}
			if turn.Emitted() {
				t.Error("the turn counts as having emitted content, want the placeholder to be none")
			}
		})
	}

	t.Run("an unfinished opener is released", func(t *testing.T) {
		turn, rec := open(t)
		turn.SetCarry("", "s1-say", "(No assistant resp")
		rec.seal(turn.SealOpen(ctx))
		equalShape(t, rec.shape(), []string{"/text"}, "an unfinished opener")
		if got := rec.text(0); got != "(No assistant resp" {
			t.Errorf("sealed text is %q, want the carry", got)
		}
	})
}

func TestTakeCarry_ReportsWhetherTheDeltaOpensItsSay(t *testing.T) {
	ctx := t.Context()
	head := func(t *testing.T, turn *Turn, sayID string) bool {
		t.Helper()
		_, head, _, err := turn.TakeCarry(ctx, "", sayID)
		if err != nil {
			t.Fatalf("TakeCarry: %v", err)
		}
		return head
	}

	t.Run("a fresh lane is at its head", func(t *testing.T) {
		turn, _ := open(t)
		if !head(t, turn, "s1-say") {
			t.Error("head is false on a lane with no entry")
		}
	})

	t.Run("a say with an entry is past its head and another say is not", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "one."))
		if head(t, turn, "s1-say") {
			t.Error("head is true for s1-say after its first entry")
		}
		if !head(t, turn, "s2-say") {
			t.Error("head is false for s2-say, which opened nothing")
		}
	})

	t.Run("a say an ack split stays past its head", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "one."))
		rec.seal(turn.SteerAck(ctx, "", "steer-1", "noted"))
		if head(t, turn, "s1-say") {
			t.Error("head is true for s1-say's next segment after an ack sealed it")
		}
		if head(t, turn, "") {
			t.Error("head is true for an id-less delta continuing s1-say after an ack")
		}
	})

	t.Run("an id-less delta after a seal that ended the say is at a head", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "one."))
		rec.seal(turn.ToolCall(ctx, "", &marotte.EntryToolCall{ID: "call-1"}))
		if !head(t, turn, "") {
			t.Error("head is false for an id-less delta with no say in the lane")
		}
	})

	t.Run("head is read after the seal a message boundary makes", func(t *testing.T) {
		turn, rec := open(t)
		turn.SetCarry("", "s1-say", "[note")
		_, h, sealed, err := turn.TakeCarry(ctx, "", "s2-say")
		rec.seal(sealed, err)
		if !h {
			t.Error("head is false for s2-say after the boundary settled s1-say's carry")
		}
		if ids := rec.ids(); len(ids) != 1 || ids[0] != "s1-say" {
			t.Errorf("entries are %v, want s1-say's carry settled", ids)
		}
	})
}

// Each say numbers its own segments, so a say resumed after another never reuses its first id.
func TestASayResumedAfterAnotherTakesItsNextSegment(t *testing.T) {
	ctx := t.Context()
	turn, rec := open(t)
	rec.seal(turn.TextDelta(ctx, "", "s1-say", "one. "))
	rec.seal(turn.TextDelta(ctx, "", "s2-say", "two. "))
	rec.seal(turn.TextDelta(ctx, "", "s1-say", "three."))
	rec.seal(turn.Close(ctx, marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))
	if got, want := strings.Join(rec.ids()[:3], ","), "s1-say,s2-say,s1-say#2"; got != want {
		t.Errorf("ids are %s, want %s", got, want)
	}
}

// A steer ack sits inside the say's prose: an id-less delta after it continues that say as its
// next segment, while any other seal ends the say.
func TestIdLessTextContinuesTheSayAnAckInterrupted(t *testing.T) {
	ctx := t.Context()
	t.Run("after an ack", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "one. "))
		rec.seal(turn.SteerAck(ctx, "", "steer-1", "noted"))
		rec.seal(turn.TextDelta(ctx, "", "", "two."))
		rec.seal(turn.Close(ctx, marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))
		if got, want := strings.Join(rec.ids(), ","), "s1-say,"+marotte.SteerAckID("steer-1")+",s1-say#2"; !strings.HasPrefix(got, want) {
			t.Errorf("ids are %s, want them to start %s", got, want)
		}
	})
	for name, lane := range map[string]string{"the agent's": "", "a delegate's": "d1"} {
		t.Run("after the read "+name+" ack evidences", func(t *testing.T) {
			turn, rec := open(t)
			rec.seal(turn.TextDelta(ctx, lane, "s1-say", "one. "))
			rec.seal(turn.SteerRead(ctx, lane, "steer-1", &marotte.EntrySteer{State: marotte.SteerStateRead}))
			rec.seal(turn.SteerAck(ctx, lane, "steer-1", "noted"))
			rec.seal(turn.TextDelta(ctx, lane, "", "two."))
			rec.seal(turn.Close(ctx, marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))
			want := "s1-say,steer-1," + marotte.SteerAckID("steer-1") + ",s1-say#2"
			if got := strings.Join(rec.ids(), ","); !strings.HasPrefix(got, want) {
				t.Errorf("ids are %s, want them to start %s", got, want)
			}
		})
	}
	t.Run("after a minted say's ack", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "", "one. "))
		rec.seal(turn.SteerAck(ctx, "", "steer-1", "noted"))
		rec.seal(turn.TextDelta(ctx, "", "", "two."))
		rec.seal(turn.Close(ctx, marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))
		ids := rec.ids()
		if len(ids) < 3 || ids[2] != marotte.SaySegmentID(ids[0], 2) {
			t.Errorf("ids are %v, want the third the minted say's second segment", ids)
		}
	})
	t.Run("after a tool call", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "one. "))
		rec.seal(turn.ToolCall(ctx, "", &marotte.EntryToolCall{ID: "call-1"}))
		rec.seal(turn.TextDelta(ctx, "", "", "two."))
		rec.seal(turn.Close(ctx, marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))
		if ids := rec.ids(); len(ids) < 3 || marotte.SayIDOf(ids[2]) == "s1-say" {
			t.Errorf("ids are %v, want the delta after the card under a say of its own", ids)
		}
	})
}

// SealLane ends ONE lane's prose with nothing to append, so metadata (a refusal) splits the
// prose without a barrier entry.
func TestSealLaneEndsOneLanesProse(t *testing.T) {
	ctx := t.Context()

	t.Run("it seals the named lane and leaves the others open", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "parent "))
		rec.seal(turn.TextDelta(ctx, "d1", "s2-say", "delegate"))
		if _, err := turn.SealLane(ctx, "d1"); err != nil {
			t.Fatalf("SealLane: %v", err)
		}
		equalShape(t, rec.shape(), []string{"d1/text"}, "a lane seal")
		// The parent lane kept accumulating, so its entry seals only at the close.
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "prose"))
		rec.seal(turn.Close(ctx, marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))
		equalShape(t, rec.shape(), []string{"d1/text", "/text", "/turn_close"}, "a lane seal then a close")
		if got := rec.text(1); got != "parent prose" {
			t.Errorf("the parent lane sealed as %q, want the two deltas joined", got)
		}
	})

	t.Run("a later delta in the sealed lane opens a fresh entry", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "before"))
		if _, err := turn.SealLane(ctx, ""); err != nil {
			t.Fatalf("SealLane: %v", err)
		}
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "after"))
		rec.seal(turn.Close(ctx, marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))
		equalShape(t, rec.shape(), []string{"/text", "/text", "/turn_close"}, "a delta after a lane seal")
		if got, want := rec.text(0), "before"; got != want {
			t.Errorf("the first entry is %q, want %q", got, want)
		}
		if got, want := rec.text(1), "after"; got != want {
			t.Errorf("the second entry is %q, want %q", got, want)
		}
	})

	t.Run("it settles the lane's steer carry", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.TextDelta(ctx, "", "s1-say", "see "))
		turn.SetCarry("", "s1-say", "[note")
		if _, err := turn.SealLane(ctx, ""); err != nil {
			t.Fatalf("SealLane: %v", err)
		}
		equalShape(t, rec.shape(), []string{"/text"}, "a lane seal with a carry")
		if len(rec.entries) == 0 {
			t.Fatal("SealLane sealed nothing, so the carry was never released")
		}
		if got := rec.text(0); got != "see [note" {
			t.Errorf("sealed text is %q, want the released carry appended", got)
		}
		if got, _, _, _ := turn.TakeCarry(ctx, "", "s1-say"); got != "" {
			t.Errorf("TakeCarry after the seal is %q, want empty", got)
		}
	})

	t.Run("it is a no-op on a lane with nothing open", func(t *testing.T) {
		turn, rec := open(t)
		sealed, err := turn.SealLane(ctx, "d9")
		if err != nil {
			t.Fatalf("SealLane: %v", err)
		}
		if len(sealed) != 0 || len(rec.entries) != 0 {
			t.Errorf("SealLane on an idle lane sealed %d entries, want none", len(rec.entries))
		}
	})

	t.Run("it is refused after the close", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.Close(ctx, marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))
		if _, err := turn.SealLane(ctx, ""); !errors.Is(err, ErrClosed) {
			t.Errorf("SealLane after a close returned %v, want ErrClosed", err)
		}
	})
}

// A close seals every lane, aborts every unsettled call in its own lane, then writes the
// turn_close, the aggregate's carrier.
func TestCloseSealsAbortsThenWritesTheAggregate(t *testing.T) {
	ctx := t.Context()
	turn, rec := open(t)
	turn.Meter(1.5, 100)
	turn.Meter(0.5, 50)
	turn.SetModel("model-a")
	turn.SetModel("model-b")
	turn.ChangedFile("a.go", 3, 1, false)
	turn.ChangedFile("a.go", 2, 0, false)
	turn.AddCodeReferences(marotte.CodeReference{LicenseName: "MIT"}, marotte.CodeReference{LicenseName: "MIT"})
	turn.SetRefusal(&marotte.RefusalInfo{Category: "policy"})

	rec.seal(turn.ToolCall(ctx, "", &marotte.EntryToolCall{ID: "settled"}))
	rec.seal(turn.ToolResult(ctx, "", "settled", &marotte.EntryToolResult{Status: marotte.ToolCompleted}))
	rec.seal(turn.ToolCall(ctx, "d1", &marotte.EntryToolCall{ID: "hanging"}))
	rec.seal(turn.TextDelta(ctx, "", "s1-say", "tail"))
	rec.seal(turn.Close(ctx, marotte.TurnConclusion{
		Outcome: marotte.TurnOutcomeCompleted, RawStop: marotte.StopReasonEndTurn,
		Reason: "", Truncated: true,
	}))

	equalShape(t, rec.shape(), []string{
		"/tool_call", "/tool_result", "d1/tool_call", "/text",
		"d1/tool_result", "/turn_close",
	}, "a close")

	var aborted marotte.EntryToolResult
	if err := json.Unmarshal(rec.entries[4].Payload, &aborted); err != nil {
		t.Fatalf("parse aborted result: %v", err)
	}
	if aborted.Status != marotte.ToolAborted {
		t.Errorf("the unsettled call settled as %q, want aborted", aborted.Status)
	}
	var footer marotte.EntryTurnClose
	if err := json.Unmarshal(rec.entries[5].Payload, &footer); err != nil {
		t.Fatalf("parse turn_close: %v", err)
	}
	switch {
	case footer.Credits != 2:
		t.Errorf("credits are %v, want the two frames summed", footer.Credits)
	case footer.ElapsedMs != 150:
		t.Errorf("elapsed_ms is %v, want the two frames summed", footer.ElapsedMs)
	case footer.Model != "model-a":
		t.Errorf("model is %q, want the first latched", footer.Model)
	case footer.ChangedFiles["a.go"].LinesAdded != 5:
		t.Errorf("a.go added %d lines, want both edits summed", footer.ChangedFiles["a.go"].LinesAdded)
	case len(footer.CodeReferences) != 1:
		t.Errorf("code references are %v, want the duplicate deduped", footer.CodeReferences)
	case footer.Refusal == nil || footer.Refusal.Category != "policy":
		t.Errorf("refusal is %+v, want the latched one", footer.Refusal)
	case !footer.Truncated:
		t.Error("truncated is false, want the conclusion's value")
	case footer.Outcome != marotte.TurnOutcomeCompleted:
		t.Errorf("outcome is %q, want completed", footer.Outcome)
	case footer.StopReasonRaw != string(marotte.StopReasonEndTurn):
		t.Errorf("stop_reason_raw is %q, want end_turn", footer.StopReasonRaw)
	}
}

// A call appended already settled (a hook's card) has nothing for a close to abort.
func TestClose_TerminalCallGetsNoAbortedResult(t *testing.T) {
	for _, status := range []marotte.ToolStatus{marotte.ToolCompleted, marotte.ToolFailed, marotte.ToolAborted} {
		t.Run(string(status), func(t *testing.T) {
			turn, rec := open(t)
			rec.seal(turn.ToolCall(t.Context(), "", &marotte.EntryToolCall{ID: "hook-op", Status: status}))
			rec.seal(turn.Close(t.Context(), marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))
			equalShape(t, rec.shape(), []string{"/tool_call", "/turn_close"}, "a close after a settled append")
		})
	}
}

// Only a call still in flight extends the compaction reap.
func TestHasCallSince_CountsOnlyCallsInFlight(t *testing.T) {
	turn, rec := open(t)
	rec.seal(turn.ToolCall(t.Context(), "", &marotte.EntryToolCall{ID: "hook-op", Status: marotte.ToolCompleted}))
	if turn.HasCallSince(0) {
		t.Error("a call appended settled extended the reap")
	}
	rec.seal(turn.ToolCall(t.Context(), "", &marotte.EntryToolCall{ID: "cmd", Status: marotte.ToolInProgress}))
	if !turn.HasCallSince(0) {
		t.Error("a call in flight did not extend the reap")
	}
}

// The changed-files aggregate is keyed by path: an empty path is skipped, a repeated path
// sums, and the create flag is the FIRST edit's.
func TestChangedFileAggregatesByPath(t *testing.T) {
	type edit struct {
		path           string
		added, removed int
		isNew          bool
	}
	cases := []struct {
		name  string
		edits []edit
		want  map[string]marotte.FileChange
	}{
		{name: "empty_path_skipped", edits: []edit{{"", 3, 1, true}}, want: map[string]marotte.FileChange{}},
		{name: "one_edit", edits: []edit{{"a.go", 3, 1, false}}, want: map[string]marotte.FileChange{
			"a.go": {LinesAdded: 3, LinesRemoved: 1},
		}},
		{name: "repeated_path_sums", edits: []edit{{"a.go", 3, 1, false}, {"a.go", 2, 4, false}}, want: map[string]marotte.FileChange{
			"a.go": {LinesAdded: 5, LinesRemoved: 5},
		}},
		{name: "create_then_edit_stays_created", edits: []edit{{"n.go", 10, 0, true}, {"n.go", 1, 1, false}}, want: map[string]marotte.FileChange{
			"n.go": {LinesAdded: 11, LinesRemoved: 1, IsNewFile: true},
		}},
		{name: "edit_then_create_is_an_edit", edits: []edit{{"e.go", 1, 1, false}, {"e.go", 2, 0, true}}, want: map[string]marotte.FileChange{
			"e.go": {LinesAdded: 3, LinesRemoved: 1},
		}},
		{name: "two_paths_stay_apart", edits: []edit{{"a.go", 1, 0, false}, {"b.go", 0, 2, true}}, want: map[string]marotte.FileChange{
			"a.go": {LinesAdded: 1}, "b.go": {LinesRemoved: 2, IsNewFile: true},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			turn, rec := open(t)
			for _, e := range tc.edits {
				turn.ChangedFile(e.path, e.added, e.removed, e.isNew)
			}
			rec.seal(turn.Close(t.Context(), marotte.TurnConclusion{
				Outcome: marotte.TurnOutcomeCompleted, RawStop: marotte.StopReasonEndTurn,
			}))
			var footer marotte.EntryTurnClose
			if err := json.Unmarshal(rec.entries[len(rec.entries)-1].Payload, &footer); err != nil {
				t.Fatalf("parse turn_close: %v", err)
			}
			if len(footer.ChangedFiles) != len(tc.want) {
				t.Fatalf("ChangedFiles has %d paths, want %d: %v", len(footer.ChangedFiles), len(tc.want), footer.ChangedFiles)
			}
			for path, want := range tc.want {
				got, ok := footer.ChangedFiles[path]
				if !ok || got != want {
					t.Errorf("ChangedFiles[%q] = %+v, want %+v", path, got, want)
				}
			}
		})
	}
}

// An empty turn closes as two entries and nothing else: the turn_open the store
// wrote and the turn_close carrying outcome: empty.
func TestAnEmptyTurnClosesWithNothingBetween(t *testing.T) {
	turn, rec := open(t)
	rec.seal(turn.Close(t.Context(), marotte.TurnConclusion{Outcome: marotte.TurnOutcomeEmpty}))
	equalShape(t, rec.shape(), []string{"/turn_close"}, "an empty turn")
	var footer marotte.EntryTurnClose
	if err := json.Unmarshal(rec.entries[0].Payload, &footer); err != nil {
		t.Fatalf("parse turn_close: %v", err)
	}
	if footer.Outcome != marotte.TurnOutcomeEmpty {
		t.Errorf("outcome is %q, want empty", footer.Outcome)
	}
}

// A second closer writes nothing: the claim on the turn decides which one appends,
// and a loser must not double the aggregate.
func TestASecondCloseIsRefused(t *testing.T) {
	ctx := t.Context()
	turn, rec := open(t)
	rec.seal(turn.Close(ctx, marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))
	if _, err := turn.Close(ctx, marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCancelled}); !errors.Is(err, ErrClosed) {
		t.Fatalf("a second close answered %v, want ErrClosed", err)
	}
	if _, err := turn.TextDelta(ctx, "", "s1-say", "late"); !errors.Is(err, ErrClosed) {
		t.Fatalf("a late delta answered %v, want ErrClosed", err)
	}
	if len(rec.entries) != 1 {
		t.Errorf("a refused turn wrote %v, want the one turn_close", rec.shape())
	}
}

// A sink failure is reported to the caller and nothing is handed back for a
// broadcast: the client learns of an entry only through the log.
func TestASinkFailureIsReported(t *testing.T) {
	ctx := t.Context()
	turn, rec := open(t)
	rec.seal(turn.TextDelta(ctx, "", "s1-say", "prose"))
	rec.fail = errors.New("disk is gone")
	sealed, err := turn.ToolCall(ctx, "", &marotte.EntryToolCall{ID: "call-1"})
	if err == nil {
		t.Fatal("a failed sink append reported success")
	}
	if len(sealed) != 0 {
		t.Errorf("a failed append handed back %d entries to broadcast, want none", len(sealed))
	}
}

// An unknown stop reason (KAS may add one without notice) reaches the turn_close
// verbatim beside a derived outcome, so the chat stays readable.
func TestCloseCarriesAnUnknownRawStopReasonVerbatim(t *testing.T) {
	turn, rec := open(t)
	rec.seal(turn.Close(t.Context(), marotte.ConcludeStopReason("pause_turn")))

	var footer marotte.EntryTurnClose
	if err := json.Unmarshal(rec.entries[len(rec.entries)-1].Payload, &footer); err != nil {
		t.Fatalf("parse turn_close: %v", err)
	}
	if footer.StopReasonRaw != "pause_turn" {
		t.Errorf("stop_reason_raw = %q, want the upstream's own word pause_turn", footer.StopReasonRaw)
	}
	if footer.Outcome != marotte.TurnOutcomeUnknown {
		t.Errorf("outcome = %q, want unknown: the closed enum is derived, never the raw word", footer.Outcome)
	}
	var wire map[string]any
	if err := json.Unmarshal(rec.entries[len(rec.entries)-1].Payload, &wire); err != nil {
		t.Fatalf("parse turn_close as a map: %v", err)
	}
	if got, ok := wire["stop_reason_raw"].(string); !ok || got != "pause_turn" {
		t.Errorf("stop_reason_raw on the wire = %#v, want the string pause_turn", wire["stop_reason_raw"])
	}
}

func TestTurnBind_ClosesBoundOnlyOnceTheBindIsOnDisk(t *testing.T) {
	ctx := t.Context()
	turn, rec := open(t)
	rec.fail = errors.New("disk full")
	if _, err := turn.TurnBind(ctx, marotte.EntryTurnBind{KASMessageID: "kas-1"}); err == nil {
		t.Fatal("TurnBind on a failing sink = nil, want its error")
	}
	select {
	case <-turn.Bound():
		t.Fatal("Bound() closed after a bind that never reached the sink")
	default:
	}
	rec.fail = nil
	rec.seal(turn.TurnBind(ctx, marotte.EntryTurnBind{KASMessageID: "kas-1"}))
	rec.seal(turn.TurnBind(ctx, marotte.EntryTurnBind{KASMessageID: "kas-2"}))
	select {
	case <-turn.Bound():
	default:
		t.Error("Bound() still open after a bind reached the sink")
	}
}

// A steering box is a laned record of what KAS loaded, never turn content or a call in flight:
// it seals its lane's prose, mints its own id, leaves Emitted and the reap alone, and the
// close aborts nothing for it.
func TestSteeringLoaded_RecordsABoxThatIsNotContent(t *testing.T) {
	ctx := t.Context()
	turn, rec := open(t)
	rec.seal(turn.SteeringLoaded(ctx, "sub-1", &marotte.EntryToolCall{Kind: marotte.ToolKindSteering, Status: marotte.ToolCompleted}))
	if turn.Emitted() {
		t.Error("Emitted() = true after only a steering box, want false")
	}
	if turn.HasCallSince(0) {
		t.Error("a steering box extended the reap")
	}
	if len(rec.entries) != 1 {
		t.Fatalf("sealed %d entries, want 1", len(rec.entries))
	}
	got := rec.entries[0]
	var call marotte.EntryToolCall
	if err := json.Unmarshal(got.Payload, &call); err != nil {
		t.Fatalf("payload: %v", err)
	}
	if !marotte.IsSteeringCallID(got.ID) || call.ID != got.ID || got.Lane != "sub-1" || got.Kind != marotte.EntryKindToolCall {
		t.Errorf("box = id %q payload id %q lane %q kind %s, want a minted steering id on both in lane sub-1",
			got.ID, call.ID, got.Lane, got.Kind)
	}
	rec.seal(turn.TextDelta(ctx, "", "s1", "prose"))
	rec.seal(turn.SteeringLoaded(ctx, "", &marotte.EntryToolCall{Kind: marotte.ToolKindSteering}))
	equalShape(t, rec.shape()[1:], []string{"/text", "/tool_call"}, "a box after open prose")
	if rec.entries[2].ID == got.ID {
		t.Errorf("second box reused id %q", got.ID)
	}
	rec.seal(turn.Close(ctx, marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))
	equalShape(t, rec.shape()[3:], []string{"/turn_close"}, "the close")
	if _, err := turn.SteeringLoaded(ctx, "", &marotte.EntryToolCall{}); !errors.Is(err, ErrClosed) {
		t.Errorf("SteeringLoaded after a close returned %v, want ErrClosed", err)
	}
}
