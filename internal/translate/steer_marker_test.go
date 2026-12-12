package translate

import (
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/turnlog"
)

const ack = "[STEERING steer-abc123: adjusted the approach]"

// stripSteerAcks is splitSteerAcks with the emitted text joined.
func stripSteerAcks(carry, incoming string) (emit, newCarry string, acks []steerAck) {
	texts, acks, newCarry := splitSteerAcks(carry, incoming)
	return strings.Join(texts, ""), newCarry, acks
}

// feed streams s through the filter one rune-safe slice at a time using the
// given split points, returning everything emitted plus the final carry. This
// is the shape the real caller has: one filter call per chunk, carry threaded
// between them.
func feed(chunks []string) (emitted, carry string) {
	var out strings.Builder
	for _, c := range chunks {
		var emit string
		emit, carry, _ = stripSteerAcks(carry, c)
		out.WriteString(emit)
	}
	return out.String(), carry
}

func TestStripSteerAcks_RemovesAWholeMarker(t *testing.T) {
	got, carry := feed([]string{"Done. " + ack})
	if got != "Done. " {
		t.Errorf("emitted %q, want %q", got, "Done. ")
	}
	if carry != "" {
		t.Errorf("carry = %q, want empty", carry)
	}
}

// TestStripSteerAcks_SurvivesEverySplitPoint pins one answer for every byte split.
func TestStripSteerAcks_SurvivesEverySplitPoint(t *testing.T) {
	full := "Here is the work. " + ack + " And a closing line."
	want := "Here is the work.  And a closing line."
	for i := 1; i < len(full); i++ {
		got, carry := feed([]string{full[:i], full[i:]})
		if carry != "" {
			t.Fatalf("split at %d: carry left over: %q", i, carry)
		}
		if got != want {
			t.Fatalf("split at %d: emitted %q, want %q", i, got, want)
		}
	}
}

// The pathological streaming case: one byte per chunk. If the carry ever
// releases early, the marker leaks a character at a time.
func TestStripSteerAcks_SurvivesByteAtATime(t *testing.T) {
	full := "ok " + ack + " done"
	chunks := make([]string, 0, len(full))
	for i := range len(full) {
		chunks = append(chunks, full[i:i+1])
	}
	got, carry := feed(chunks)
	if carry != "" {
		t.Errorf("carry = %q, want empty", carry)
	}
	if want := "ok  done"; got != want {
		t.Errorf("emitted %q, want %q", got, want)
	}
}

// TestStripSteerAcks_DoesNotHoldProseHostage pins commitment only at `[STEERING steer-`, so
// prose opening with the words is not stalled.
func TestStripSteerAcks_DoesNotHoldProseHostage(t *testing.T) {
	cases := []string{
		"[STEERING is the name of the feature]",
		"see [docs](https://example.com) for more",
		"an array index like a[STEERING] is fine",
		"[STEER] is not it either",
	}
	for _, in := range cases {
		got, carry := feed([]string{in})
		if got != in || carry != "" {
			t.Errorf("%q: emitted %q carry %q, want the input emitted whole", in, got, carry)
		}
	}
}

// A chunk ending mid-candidate must withhold exactly the candidate and emit
// everything in front of it, so the visible text is never delayed as a whole.
func TestStripSteerAcks_WithholdsOnlyTheCandidate(t *testing.T) {
	tests := []struct {
		in        string
		wantEmit  string
		wantCarry string
	}{
		{in: "text so far [", wantEmit: "text so far ", wantCarry: "["},
		{in: "text [STE", wantEmit: "text ", wantCarry: "[STE"},
		{in: "text [STEERING steer-1: partial", wantEmit: "text ", wantCarry: "[STEERING steer-1: partial"},
		{in: "no candidate at all", wantEmit: "no candidate at all", wantCarry: ""},
	}
	for _, tt := range tests {
		emit, carry, _ := stripSteerAcks("", tt.in)
		if emit != tt.wantEmit || carry != tt.wantCarry {
			t.Errorf("%q: got (%q, %q), want (%q, %q)", tt.in, emit, carry, tt.wantEmit, tt.wantCarry)
		}
	}
}

func TestStripSteerAcks_RemovesEveryMarkerInAChunk(t *testing.T) {
	in := "a " + ack + " b [STEERING steer-x: second] c"
	got, carry := feed([]string{in})
	if want := "a  b  c"; got != want || carry != "" {
		t.Errorf("emitted %q carry %q, want %q and no carry", got, carry, want)
	}
}

// TestStripSteerAcks_DoesNotHoldTextInFrontOfAMarker pins that text before a complete marker
// is emitted: holding it breaks the suffix invariant and could splice a stale candidate onto
// the NEXT chunk (row two).
func TestStripSteerAcks_DoesNotHoldTextInFrontOfAMarker(t *testing.T) {
	tests := map[string]struct {
		chunks   []string
		wantEmit string
		wantIDs  []string
	}{
		"bracket before a marker": {
			chunks:   []string{"[[STEERING steer-0: 0]"},
			wantEmit: "[",
			wantIDs:  []string{"steer-0"},
		},
		"candidate before a marker cannot splice": {
			chunks:   []string{"[STEERING stee[STEERING steer-1: x]", "r-9: y]"},
			wantEmit: "[STEERING steer-9: y]",
			wantIDs:  []string{"steer-1"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			emit, carry, acks := feedAcks(tt.chunks)
			if emit != tt.wantEmit {
				t.Errorf("emitted %q, want %q", emit, tt.wantEmit)
			}
			if carry != "" {
				t.Errorf("carry = %q, want empty", carry)
			}
			var ids []string
			for _, a := range acks {
				ids = append(ids, a.SteerID)
			}
			if !slices.Equal(ids, tt.wantIDs) {
				t.Errorf("ack ids = %v, want %v", ids, tt.wantIDs)
			}
		})
	}
}

func TestStripSteerAcks_HoldsABracketTheMarkerAccepts(t *testing.T) {
	tests := map[string]struct {
		chunks []string
		wantID string
		wantAt string
	}{
		"bracket opening the body": {[]string{"[STEERING steer-0: ]00", "0]"}, "steer-0", "]000"},
		"bracket inside the id":    {[]string{"[STEERING steer-a]b", ": done]"}, "steer-a]b", "done"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			emit, carry, acks := feedAcks(tt.chunks)
			if emit != "" || carry != "" {
				t.Errorf("emitted %q carry %q, want neither", emit, carry)
			}
			if len(acks) != 1 || acks[0].SteerID != tt.wantID || acks[0].Text != tt.wantAt {
				t.Errorf("acks = %+v, want one %s %q", acks, tt.wantID, tt.wantAt)
			}
		})
	}
}

func TestStripSteerAcks_ReleasesWhatTheMarkerRefuses(t *testing.T) {
	tests := map[string]string{
		"bracket then space in the id": "[STEERING steer-a] then prose",
		"space ends the id":            "[STEERING steer-a b",
		"tab ends the id":              "[STEERING steer-a\tb",
		"newline ends the id":          "[STEERING steer-a\nb",
		"form feed ends the id":        "[STEERING steer-a\fb",
		"carriage return ends the id":  "[STEERING steer-a\rb",
		"empty id":                     "[STEERING steer-:",
		"no space after the colon":     "[STEERING steer-a:b",
	}
	for name, in := range tests {
		t.Run(name, func(t *testing.T) {
			emit, carry, acks := stripSteerAcks("", in)
			if carry != "" {
				t.Errorf("stripSteerAcks(\"\", %q) carry = %q, want it released", in, carry)
			}
			if emit != in {
				t.Errorf("stripSteerAcks(\"\", %q) emitted %q, want the input whole", in, emit)
			}
			if len(acks) != 0 {
				t.Errorf("stripSteerAcks(\"\", %q) acks = %+v, want none", in, acks)
			}
		})
	}
}

// An unclosed marker cannot be allowed to swallow the rest of the turn. Past the
// bound the carry is released as ordinary text, which is the lesser wrong: some
// machinery shows, rather than the response disappearing.
func TestStripSteerAcks_ReleasesAnOverlongCandidate(t *testing.T) {
	open := "[STEERING steer-1: " + strings.Repeat("x", maxSteerCarry+1)
	emit, carry, _ := stripSteerAcks("", open)
	if carry != "" {
		t.Errorf("carry = %d bytes, want it released at the bound", len(carry))
	}
	if emit != open {
		t.Error("the over-bound candidate was not emitted; text would be lost")
	}
}

// feedAcks is feed's sibling for the extraction half: it accumulates the
// acknowledgements across chunks, which is what the live caller does one
// broadcast at a time.
func feedAcks(chunks []string) (emitted, carry string, acks []steerAck) {
	var out strings.Builder
	for _, c := range chunks {
		var emit string
		var got []steerAck
		emit, carry, got = stripSteerAcks(carry, c)
		out.WriteString(emit)
		acks = append(acks, got...)
	}
	return out.String(), carry, acks
}

func TestStripSteerAcks_LiftsTheIDAndTheAgentsStatement(t *testing.T) {
	_, _, acks := feedAcks([]string{"Done. " + ack})
	if len(acks) != 1 {
		t.Fatalf("got %d acks, want 1: %+v", len(acks), acks)
	}
	if acks[0].SteerID != "steer-abc123" {
		t.Errorf("SteerID = %q, want steer-abc123", acks[0].SteerID)
	}
	if acks[0].Text != "adjusted the approach" {
		t.Errorf("Text = %q, want the agent's own sentence", acks[0].Text)
	}
}

// One ack per marker, in order, so two steers answered in one response do not
// collapse onto one chip or land on each other's.
func TestStripSteerAcks_LiftsEveryMarkerInOrder(t *testing.T) {
	in := "a [STEERING steer-1: rebased onto main instead] b [STEERING steer-2: skipped the rename] c"
	emit, carry, acks := feedAcks([]string{in})
	if want := "a  b  c"; emit != want || carry != "" {
		t.Errorf("emitted %q carry %q, want %q and no carry", emit, carry, want)
	}
	if len(acks) != 2 {
		t.Fatalf("got %d acks, want 2: %+v", len(acks), acks)
	}
	if acks[0].SteerID != "steer-1" || acks[0].Text != "rebased onto main instead" {
		t.Errorf("first ack = %+v", acks[0])
	}
	if acks[1].SteerID != "steer-2" || acks[1].Text != "skipped the rename" {
		t.Errorf("second ack = %+v", acks[1])
	}
}

// TestStripSteerAcks_ReportsAnAckOnceAcrossEverySplit pins exactly one ack, when the marker
// CLOSES.
func TestStripSteerAcks_ReportsAnAckOnceAcrossEverySplit(t *testing.T) {
	full := "Here is the work. " + ack + " And a closing line."
	for i := 1; i < len(full); i++ {
		_, carry, acks := feedAcks([]string{full[:i], full[i:]})
		if carry != "" {
			t.Fatalf("split at %d: carry left over: %q", i, carry)
		}
		if len(acks) != 1 {
			t.Fatalf("split at %d: got %d acks, want exactly 1", i, len(acks))
		}
		if acks[0].SteerID != "steer-abc123" || acks[0].Text != "adjusted the approach" {
			t.Fatalf("split at %d: ack = %+v", i, acks[0])
		}
	}
}

// A marker the model opens and never closes yields NO ack. The over-bound
// release emits the text as prose, and inventing a verdict from a half-written
// sentence would be worse than showing nothing.
func TestStripSteerAcks_UnclosedMarkerYieldsNoAck(t *testing.T) {
	cases := map[string][]string{
		"still open":     {"[STEERING steer-1: I was about to"},
		"over bound":     {"[STEERING steer-1: " + strings.Repeat("x", maxSteerCarry+1)},
		"never a marker": {"[STEERING is the feature name]"},
	}
	for name, chunks := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, acks := feedAcks(chunks); len(acks) != 0 {
				t.Errorf("got %d acks, want none: %+v", len(acks), acks)
			}
		})
	}
}

// The body is rendered as a label, and KAS's own shape leaves it with the
// separator's space in front. Trimming here rather than at the renderer keeps
// every consumer honest about what the agent said.
func TestStripSteerAcks_TrimsTheAgentsStatement(t *testing.T) {
	_, _, acks := feedAcks([]string{"[STEERING steer-1:   \n padded answer \t ]"})
	if len(acks) != 1 {
		t.Fatalf("got %d acks, want 1", len(acks))
	}
	if acks[0].Text != "padded answer" {
		t.Errorf("Text = %q, want it trimmed", acks[0].Text)
	}
}

// FuzzStripSteerAcks_AccountsForEveryByte pins that emitted text plus carry account for every
// byte not in a matched marker.
func FuzzStripSteerAcks_AccountsForEveryByte(f *testing.F) {
	f.Add("Done. " + ack)
	f.Add("[STEERING steer-1: a][STEERING steer-2: b]")
	f.Add("prose [STEERING with no id]")
	f.Add("[STEERING steer-1: unclosed")
	f.Fuzz(func(t *testing.T, in string) {
		emit, carry, acks := stripSteerAcks("", in)
		if !strings.HasSuffix(in, carry) {
			t.Fatalf("carry %q is not a suffix of the input", carry)
		}
		consumed := len(emit) + len(carry)
		for _, a := range acks {
			// A matched marker's span is at least its two groups plus the fixed literals.
			if a.SteerID == "" {
				t.Errorf("ack with an empty id: %+v", a)
			}
			if consumed+len(a.SteerID)+len(a.Text) > len(in) {
				t.Fatalf("acks claim more bytes than the input holds: emit=%d carry=%d acks=%+v in=%d",
					len(emit), len(carry), acks, len(in))
			}
		}
		if consumed > len(in) {
			t.Fatalf("emit+carry = %d bytes from a %d byte input", consumed, len(in))
		}
	})
}

// TestStripSteerAcks_TheBoundMeasuresTheCandidate pins the bound on the withheld CANDIDATE
// (not the whole reply) and its edge inside the budget.
func TestStripSteerAcks_TheBoundMeasuresTheCandidate(t *testing.T) {
	atBound := turnlog.SteerAckPrefix + strings.Repeat("x", maxSteerCarry-len(turnlog.SteerAckPrefix))
	longReply := strings.Repeat("y", maxSteerCarry)
	tests := []struct {
		name      string
		in        string
		wantEmit  string
		wantCarry string
	}{
		{
			name:      "a_candidate_exactly_at_the_bound_is_still_held",
			in:        "prose " + atBound,
			wantEmit:  "prose ",
			wantCarry: atBound,
		},
		{
			name:      "a_long_reply_in_front_of_a_short_candidate_holds_it",
			in:        longReply + "[STE",
			wantEmit:  longReply,
			wantCarry: "[STE",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			emit, carry, acks := stripSteerAcks("", tt.in)
			if emit != tt.wantEmit {
				t.Errorf("stripSteerAcks(\"\", %d bytes) emitted %d bytes, want %d",
					len(tt.in), len(emit), len(tt.wantEmit))
			}
			if carry != tt.wantCarry {
				t.Errorf("stripSteerAcks(\"\", %d bytes) carry = %d bytes, want %d",
					len(tt.in), len(carry), len(tt.wantCarry))
			}
			if len(acks) != 0 {
				t.Errorf("acks = %+v, want none (no complete marker in the input)", acks)
			}
		})
	}
}
