package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/chat/chattest"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

// askedWords is the words of the chat's compact_asked entries, in log order.
func askedWords(t *testing.T, cs *testChatStore) []string {
	t.Helper()
	return askedWordsOf(t, logOf(t, cs, "c1"))
}

func askedWordsOf(t *testing.T, entries []marotte.Entry) []string {
	t.Helper()
	var out []string
	for _, e := range entries {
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

	next, err := chattest.Open(t, cs.Dir())
	if err != nil {
		t.Fatalf("the next process's store: %v", err)
	}
	entries, err := next.All(t.Context(), "c1")
	if err != nil {
		t.Fatalf("the next process's read: %v", err)
	}
	if got := askedWordsOf(t, entries); !slices.Equal(got, []string{wordsToKeep}) {
		t.Errorf("compact_asked words after a restart = %q, want the waiting press's own", got)
	}
}

// kiro-cli's record knows nothing of the words, so its replay leaves their line once and in its place, inside a turn
// and after one.
func TestMergeEntries_TheWordsAskedOfACompactionKeepTheirPlace(t *testing.T) {
	t.Parallel()
	asked := func(id string) entryRow {
		return entryRow{kind: marotte.EntryKindCompactAsked, id: id, payload: marotte.EntryCompactAsked{Instructions: wordsToKeep}}
	}
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, &marotte.EntryPrompt{ID: "m-1", Text: "go"}),
		bindRow("T1:e1", "kas-1", "sid-1"),
		textRow("A", "", "first"),
		asked("T1:e2"),
		textRow("B", "", "second"),
		liveClose("T1:e3", marotte.TurnOutcomeCompleted, "end_turn"),
		asked("T1:e4"),
	)}
	projected := []translate.ProjectedTurn{projTurn(t, "P1",
		openRow("P1", 0, &marotte.EntryPrompt{ID: "kas-1", Text: "go"}),
		textRow("A", "", "first"),
		textRow("B", "", "second"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)}

	merged, _ := mergeEntries(record, projected, "sid-1")
	if len(merged) != 1 {
		t.Fatalf("merged %d turns, want 1:\n%s", len(merged), dumpMerged(merged))
	}
	want := []string{"T1", "T1:e1", "A", "T1:e2", "B", "T1:e3", "T1:e4"}
	if got := idsOf(merged[0]); !slices.Equal(got, want) {
		t.Errorf("merged order = %q, want %q:\n%s", got, want, dumpMerged(merged))
	}
	assertStableMerge(t, merged, projected)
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

// A press with words during a rewind is refused, since the rewind would hide their line with everything before it.
func TestCompactPress_WordsPressedDuringARewindAreGivenBack(t *testing.T) {
	t.Parallel()
	h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")
	br.setCallResult(marotte.MethodCheckpointRevertMultiple, json.RawMessage(`{"success":true}`))
	release := holdCall(t, br, marotte.MethodCheckpointRevertMultiple)
	rewound := make(chan struct{})
	go func() { rewindTo(t, h, "m-first"); close(rewound) }()
	waitForCall(t, br, marotte.MethodCheckpointRevertMultiple)

	rec := answeredWithin2s(t, pressCompactWith(t, h, wordsToKeep))
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), `"compact_not_started"`) {
		t.Errorf("press during a rewind = %d %s, want 502 compact_not_started", rec.Code, rec.Body.String())
	}
	release()
	<-rewound
	if got := askedWords(t, cs); len(got) != 0 {
		t.Errorf("compact_asked words = %q, want none", got)
	}
}

// The words go after the turn when it closes between the look and the save, and a chat with no message refuses them.
func TestKeepCompactWords_FilesAfterATurnThatClosedMeanwhile(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	seedQueue(t, cs, "c1")
	finishedTurn(t, h, "c1")
	h.stagePromptTurn(t, "c1")
	log, ok := h.coord.turns.foldTarget("c1")
	if !ok {
		t.Fatal("Setup: no open turn")
	}
	if _, err := log.Close(t.Context(), marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}); err != nil {
		t.Fatalf("Setup: close the turn's log: %v", err)
	}

	if err := h.coord.keepCompactWords(t.Context(), "c1", wordsToKeep); err != nil {
		t.Fatalf("keepCompactWords beside a closed turn: %v", err)
	}
	if got := askedWords(t, cs); !slices.Equal(got, []string{wordsToKeep}) {
		t.Errorf("compact_asked words = %q, want the press's own", got)
	}
	if err := h.coord.keepCompactWords(t.Context(), "no-such-chat", wordsToKeep); !errors.Is(err, errCompactNothingYet) {
		t.Errorf("keepCompactWords for a chat with no message = %v, want errCompactNothingYet", err)
	}
}
