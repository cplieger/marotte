package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// askedWords is the words of the chat's compact_asked entries, in log order.
func askedWords(t *testing.T, cs *testChatStore) []string {
	t.Helper()
	var out []string
	for _, e := range logOf(t, cs, "c1") {
		if e.Kind != marotte.EntryKindCompactAsked {
			continue
		}
		var p marotte.EntryCompactAsked
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			t.Fatalf("decode compact_asked %q: %v", e.ID, err)
		}
		out = append(out, p.Instructions)
	}
	return out
}

const wordsToKeep = "keep the names of the three servers\nand the open question"

// Whatever kiro-cli makes of the press, the chat still holds the words typed after /compact.
func TestCompactPress_TheWordsStayInTheChatWhateverTheOutcome(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		set  func(br *fakeBridge)
	}{
		{name: "refused before it started", set: func(br *fakeBridge) {
			br.setCallResult(marotte.MethodSessionCompact, json.RawMessage(`{"success":false}`))
		}},
		{name: "the call failed", set: func(br *fakeBridge) {
			br.setCallErr(marotte.MethodSessionCompact, errors.New("engine gone"))
		}},
		{name: "accepted with nothing compacted", set: func(*fakeBridge) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")
			tc.set(br)

			if rec := answeredWithin2s(t, pressCompactWith(t, h, wordsToKeep)); rec.Code != http.StatusOK {
				t.Fatalf("press = %d %s, want 200", rec.Code, rec.Body.String())
			}
			waitFor(t, func() bool { _, waits := compactionEntry(h); return !waits })

			if got := askedWords(t, cs); !slices.Equal(got, []string{wordsToKeep}) {
				t.Errorf("compact_asked words = %q, want the press's own", got)
			}
		})
	}
}

// The words of a press that waits behind a running turn are in the chat's log before the press is answered, where a
// restart finds them.
func TestCompactPress_TheWordsAreSavedBeforeAWaitingPressIsAnswered(t *testing.T) {
	t.Parallel()
	h, cs, _, release := busyHubIn(t, "/tmp/work")
	t.Cleanup(release)

	if rec := answeredWithin2s(t, pressCompactWith(t, h, wordsToKeep)); rec.Code != http.StatusOK {
		t.Fatalf("press = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if e, ok := compactionEntry(h); !ok || e.State != marotte.RunPending {
		t.Fatalf("list = %+v, want a pending compaction entry", listOf(h, "c1"))
	}
	if got := askedWords(t, cs); !slices.Equal(got, []string{wordsToKeep}) {
		t.Errorf("compact_asked words = %q, want the waiting press's own", got)
	}
}

// A press whose words cannot be saved is refused with nothing sent, so the page gives them back.
func TestCompactPress_WordsThatCannotBeSavedRefuseThePress(t *testing.T) {
	t.Parallel()
	h, _, br, _ := idleAfterFirstTurn(t, "/tmp/work")
	h.coord.compact.keep = func(context.Context, marotte.ChatID, string) error { return errors.New("disk full") }

	rec := answeredWithin2s(t, pressCompactWith(t, h, wordsToKeep))
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), `"compact_not_started"`) {
		t.Errorf("press = %d %s, want 502 compact_not_started", rec.Code, rec.Body.String())
	}
	if _, waits := compactionEntry(h); waits || br.callCount(marotte.MethodSessionCompact) != 0 {
		t.Error("a refused press still compacts")
	}
}

// A bare press has no words, and one refused at once gives its words back, so neither leaves a line.
func TestCompactPress_ABareOrRefusedPressLeavesNoLine(t *testing.T) {
	t.Parallel()
	h, cs, _, release := busyHubIn(t, "/tmp/work")
	t.Cleanup(release)
	pressQueued(t, h)

	if rec := answeredWithin2s(t, pressCompactWith(t, h, wordsToKeep)); rec.Code != http.StatusConflict {
		t.Fatalf("second press = %d %s, want 409", rec.Code, rec.Body.String())
	}
	if got := askedWords(t, cs); len(got) != 0 {
		t.Errorf("compact_asked words = %q, want none", got)
	}
}
