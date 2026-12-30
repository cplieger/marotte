package chat

import (
	"cmp"
	"context"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/textsearch"
)

func indexAll(t testing.TB, s *Store) {
	t.Helper()
	if err := s.IndexAll(t.Context()); err != nil {
		t.Fatalf("IndexAll: %v", err)
	}
}

// failer is what testing.TB and rapid.T share here.
type failer interface {
	Helper()
	Fatalf(format string, args ...any)
}

// assertAsPlain fails unless the index answers query as a plain read of every line does. Scores can differ a little: the
// index counts the text of what a setting hides. A word too short for the index can leave a count too high.
func assertAsPlain(t failer, s *Store, query string) SearchAllResult {
	t.Helper()
	ctx := t.(interface{ Context() context.Context }).Context()
	q := parseSearchQuery(query, false)
	scan := s.scan(ctx)
	want := s.searchChats(ctx, scan.headers, &q, nil)
	want.Truncated = want.Truncated || scan.err() != nil
	got := s.searchAll(ctx, query)
	whole := len(indexPhrases(q.terms)) == len(q.terms)
	same := got
	same.Matches = slices.Clone(got.Matches)
	// The index knows about how long a chat is and no more, so two chats of nearly one score can change places.
	place := func(id marotte.ChatID) int {
		return slices.IndexFunc(want.Matches, func(m Match) bool { return m.ID == id })
	}
	slices.SortStableFunc(same.Matches, func(a, b Match) int { return cmp.Compare(place(a.ID), place(b.ID)) })
	for i := range min(len(same.Matches), len(want.Matches)) {
		same.Matches[i].Score = want.Matches[i].Score
		if !whole {
			same.Matches[i].Hits = min(same.Matches[i].Hits, want.Matches[i].Hits)
		}
	}
	if strings.TrimSpace(query) != "" && !reflect.DeepEqual(same, want) {
		t.Fatalf("searchAll(%q) = %+v, want what a plain read finds: %+v", query, got, want)
	}
	return got
}

// findAll is searchAll's answer, the same before and after the index took the chats up.
func findAll(t *testing.T, s *Store, query string) SearchAllResult {
	t.Helper()
	assertAsPlain(t, s, query)
	indexAll(t, s)
	return assertAsPlain(t, s, query)
}

func appendSay(t *testing.T, s *Store, id marotte.ChatID, turn, entry, text string) {
	t.Helper()
	if err := s.Append(t.Context(), id, entryOf(turn, "", entry, marotte.EntryKindText, marotte.EntryText{Text: text})); err != nil {
		t.Fatalf("Append: %v", err)
	}
}

func assertMatched(t *testing.T, s *Store, query string, want int) {
	t.Helper()
	if got := findAll(t, s, query); got.Matched != want {
		t.Errorf("searchAll(%s): Matched = %d, want %d", query, got.Matched, want)
	}
}

// A line that is filed in a turn after its close is found.
func TestSearchIndex_ALateLineIsFound(t *testing.T) {
	s, _ := newTestStore(t)
	seedChatEntries(t, s, "c-a", "Notes", "alpha")
	assertMatched(t, s, "alpha", 1)

	if _, err := s.AppendBetweenTurns(t.Context(), "c-a", entryOf("", "", "", marotte.EntryKindCompactionFailed,
		marotte.EntryCompactionFailed{Reason: "quokka overflow"})); err != nil {
		t.Fatal(err)
	}

	assertMatched(t, s, "quokka", 1)
	assertMatched(t, s, "alpha", 1)
}

func TestSearchIndex_ARunNamedFindsTheEarlierWakeByItsName(t *testing.T) {
	s, _ := newTestStore(t)
	const id = "c-aaaaaaaa"
	turn, err := s.OpenTurn(t.Context(), id, &TurnSpec{Source: marotte.TurnOpenNameWireTurnStart},
		func(c *marotte.Chat) { c.Name = string(id) })
	if err != nil {
		t.Fatalf("OpenTurn: %v", err)
	}
	wake := marotte.EntryTurnWake{Reason: marotte.WakeReasonRunFinished, Run: wakeRunID, RunStatus: marotte.RunStatusCompleted}
	for _, e := range []*marotte.Entry{
		entryOf(turn.Turn, "", "w1", marotte.EntryKindTurnWake, wake),
		entryOf(turn.Turn, "", "a1", marotte.EntryKindText, marotte.EntryText{Text: "Reading the results."}),
	} {
		if err := s.Append(t.Context(), id, e); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}
	closeTurn(t, s, id, turn.Turn, marotte.TurnOutcomeCompleted)
	if got := findAll(t, s, "publish-docs"); got.Matched != 0 {
		t.Fatalf("Setup: SearchAll(publish-docs) before the name: Matched = %d, want 0", got.Matched)
	}

	if _, err := s.AppendBetweenTurns(t.Context(), id, entryOf("", "", "", marotte.EntryKindRunNamed,
		marotte.EntryRunNamed{Run: wakeRunID, Name: "publish-docs"})); err != nil {
		t.Fatalf("AppendBetweenTurns: %v", err)
	}
	if got := findAll(t, s, "publish-docs"); got.Matched != 1 {
		t.Errorf("searchAll(publish-docs) after the run_named: Matched = %d, want the chat whose wake it names", got.Matched)
	}
}

// What a rewind hides is not found, and what comes after it is.
func TestSearchIndex_ARewindHidesItsTurns(t *testing.T) {
	s, _ := newTestStore(t)
	const id = "c-aaaaaaaa"
	for i, word := range []string{"keptword", "cutword"} {
		turn := openPromptTurn(t, s, id, "m-"+strconv.Itoa(i))
		appendSay(t, s, id, turn, "a"+strconv.Itoa(i), word)
		closeTurn(t, s, id, turn, marotte.TurnOutcomeCompleted)
		if word == "cutword" {
			assertMatched(t, s, word, 1)
			if _, _, err := s.Revert(t.Context(), id, turn, ""); err != nil {
				t.Fatalf("Revert: %v", err)
			}
		}
	}
	next := openPromptTurn(t, s, id, "m-3")
	appendSay(t, s, id, next, "a3", "nextword")
	closeTurn(t, s, id, next, marotte.TurnOutcomeCompleted)

	assertMatched(t, s, "cutword", 0)
	assertMatched(t, s, "keptword", 1)
	assertMatched(t, s, "nextword", 1)
}

// A merge that writes a turn anew leaves nothing of the old one.
func TestSearchIndex_ARewriteTakesTheOldWordsOut(t *testing.T) {
	s, _ := newTestStore(t)
	const id = "c-aaaaaaaa"
	seedChatEntries(t, s, id, "Notes", "oldword")
	assertMatched(t, s, "oldword", 1)
	entries, err := s.All(t.Context(), id)
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	entries[1].Payload = entryOf("", "", "", marotte.EntryKindText, marotte.EntryText{Text: "mergedword"}).Payload

	if _, _, err := s.Reconcile(t.Context(), id, func(l *EntryLog, _ EntryHeader) (bool, error) {
		return true, l.Rewrite(t.Context(), entries)
	}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}

	assertMatched(t, s, "mergedword", 1)
	assertMatched(t, s, "oldword", 0)
}

func TestSearchIndex_ADeletedChatIsNotFound(t *testing.T) {
	s, _ := newTestStore(t)
	seedChatEntries(t, s, "c-aaaaaaaa", "Notes", "alpha bravo")
	assertMatched(t, s, "alpha", 1)

	if _, err := deleteCurrent(t, s, "c-aaaaaaaa"); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	assertMatched(t, s, "alpha", 0)
}

// Two words in one turn but in no item of it are a spread hit, also with more of them than are read at once.
func TestSearchIndex_WordsBetweenTheItemsOfATurn(t *testing.T) {
	s, _ := newTestStore(t)
	const id = "c-aaaaaaaa"
	for i := range readTurns + 5 {
		turn := openPromptTurn(t, s, id, "m-"+strconv.Itoa(i))
		appendSay(t, s, id, turn, "a"+strconv.Itoa(i), "alpha")
		closeTurn(t, s, id, turn, marotte.TurnOutcomeCompleted)
	}
	turn := openPromptTurn(t, s, id, "m-both")
	appendSay(t, s, id, turn, "x1", "alpha")
	if err := s.Append(t.Context(), id, entryOf(turn, "", "x2", marotte.EntryKindThinking, marotte.EntryThinking{Text: "bravo"})); err != nil {
		t.Fatal(err)
	}
	closeTurn(t, s, id, turn, marotte.TurnOutcomeCompleted)

	got := findAll(t, s, "alpha bravo")

	if got.Matched != 1 || !got.Matches[0].Spread || got.Matches[0].Hits != 1 {
		t.Errorf("searchAll = %+v, want one spread hit", got.Matches)
	}
}

// A word of two letters beside a longer one is asked for in the line that is shown.
func TestSearchIndex_AShortWordIsLookedForInTheLineShown(t *testing.T) {
	s, _ := newTestStore(t)
	seedChatEntries(t, s, "c-both", "One", "alpha", "alpha zq")
	seedChatEntries(t, s, "c-long", "Two", "alpha")

	got := findAll(t, s, "alpha zq")

	if got.Matched != 1 || got.Matches[0].ID != "c-both" || !strings.Contains(got.Matches[0].Best.Excerpt, "zq") {
		t.Errorf("searchAll = %+v, want c-both alone with the line that has both", got.Matches)
	}
}

// A sub-agent has ended a turn of its own while the turn with its card is still open: the index has the one and not the
// other.
func TestSearchIndex_WordsApartInAWorkingSubagentsTurn(t *testing.T) {
	s, _ := newTestStore(t)
	const id, session = "c-parent", "sess_child"
	turn := openPromptTurn(t, s, id, "m-1")
	if err := s.Append(t.Context(), id, entryOf(turn, "", "call-sub", marotte.EntryKindToolCall,
		marotte.EntryToolCall{ID: "call-sub", Title: "run_subagent_session", AgentSubtaskID: session})); err != nil {
		t.Fatal(err)
	}
	recordChild(t, s, id, session, marotte.BackgroundJobRunning)
	open, err := s.OpenSubagentTurn(t.Context(), id, session, &TurnSpec{Source: marotte.TurnOpenNameWireTurnStart, SessionID: session})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []*marotte.Entry{
		entryOf(open.ID, "", "k1", marotte.EntryKindText, marotte.EntryText{Text: "alpha"}),
		entryOf(open.ID, "", "k2", marotte.EntryKindThinking, marotte.EntryThinking{Text: "bravo"}),
		entryOf(open.ID, "", "k3", marotte.EntryKindTurnClose, marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted}),
	} {
		if err := s.SubagentSink(id, session).Append(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}

	assertMatched(t, s, "alpha bravo", 1)
	assertMatched(t, s, "alpha", 1)
}

// A tangent has the card of its parent's sub-agent, whose log it has not. Its words are found in the parent, also when
// the parent's turn was indexed last.
func TestSearchIndex_ATangentWithTheCardHidesNoSubagent(t *testing.T) {
	s, _ := newTestStore(t)
	turn := seedCardChat(t, s, "c-parent", "sess_child", false)
	recordChild(t, s, "c-parent", "sess_child", marotte.BackgroundJobCompleted)
	writeChildTurn(t, s, "c-parent", "sess_child", "the zanzibar ledger balances")
	seedCardChat(t, s, "c-tangent", "sess_child", false)
	assertMatched(t, s, "zanzibar", 1)

	if err := s.AppendAfterTurn(t.Context(), "c-parent", turn, entryOf(turn, "", "late", marotte.EntryKindCompactionFailed,
		marotte.EntryCompactionFailed{Reason: "quokka overflow"})); err != nil {
		t.Fatal(err)
	}

	assertMatched(t, s, "zanzibar", 1)
}

// The card of a sub-agent in a turn that a rewind hides does not hide it behind the card that still shows.
func TestSearchIndex_ASubagentIsFoundAtTheCardThatShows(t *testing.T) {
	s, _ := newTestStore(t)
	hidden := seedCardChat(t, s, "c-parent", "sess_child", false)
	recordChild(t, s, "c-parent", "sess_child", marotte.BackgroundJobCompleted)
	writeChildTurn(t, s, "c-parent", "sess_child", "the zanzibar ledger balances")
	if _, _, err := s.Revert(t.Context(), "c-parent", hidden, ""); err != nil {
		t.Fatalf("Revert: %v", err)
	}
	assertMatched(t, s, "zanzibar", 0)

	shown := seedCardChat(t, s, "c-parent", "sess_child", false)

	got := findAll(t, s, "zanzibar")
	if len(got.Matches) != 1 {
		t.Fatalf("searchAll(zanzibar) = %+v, want the chat", got)
	}
	assertChildHit(t, got.Matches[0].Best, shown, "sess_child", "zanzibar")
}

// A turn that kiro-cli opened and ended with nothing drawn has no place in the transcript, so nothing of it is found.
func TestSearchIndex_ATurnThatDrawsNothingIsNotFound(t *testing.T) {
	s, _ := newTestStore(t)
	const id = "c-aaaaaaaa"
	seedChatEntries(t, s, id, "Notes", "alpha")
	opened, err := s.OpenTurn(t.Context(), id, &TurnSpec{Source: marotte.TurnOpenNameWireTurnStart}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []*marotte.Entry{
		entryOf(opened.Turn, "", "w1", marotte.EntryKindTurnWake,
			marotte.EntryTurnWake{Reason: marotte.WakeReasonRunFinished, Run: wakeRunID, RunStatus: marotte.RunStatusCompleted}),
		entryOf(opened.Turn, "", "c1", marotte.EntryKindTurnClose, marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeFailed, FailureReason: "quokka throttled"}),
	} {
		if err := s.Append(t.Context(), id, e); err != nil {
			t.Fatal(err)
		}
	}

	assertMatched(t, s, "quokka", 0)
	assertMatched(t, s, "alpha", 1)
}

// A word too short for the index can lie in the last of many turns that have the longer one.
func TestSearchIndex_AShortWordInTheLastOfManyTurns(t *testing.T) {
	s, _ := newTestStore(t)
	const id = "c-aaaaaaaa"
	for i := range 3*readTurns + 1 {
		turn := openPromptTurn(t, s, id, "m-"+strconv.Itoa(i))
		say := "alpha"
		if i == 3*readTurns {
			say = "alpha zq"
		}
		appendSay(t, s, id, turn, "a"+strconv.Itoa(i), say)
		closeTurn(t, s, id, turn, marotte.TurnOutcomeCompleted)
	}

	if got := findAll(t, s, "alpha zq"); got.Matched != 1 || !strings.Contains(got.Matches[0].Best.Excerpt, "zq") {
		t.Errorf("searchAll = %+v, want the line of the last turn", got.Matches)
	}
}

// The line shown is the one whose words lie closest together, also when that one is in the open turn.
func TestSearchIndex_TheTighterLineOfTheOpenTurnIsShown(t *testing.T) {
	s, _ := newTestStore(t)
	const id = "c-aaaaaaaa"
	seedChatEntries(t, s, id, "Notes", "alpha and a long way from there to bravo")
	turn := openPromptTurn(t, s, id, "m-live")
	appendSay(t, s, id, turn, "live", "alpha bravo")

	got := findAll(t, s, "alpha bravo")

	if got.Matched != 1 || got.Matches[0].Hits != 2 || got.Matches[0].Best.TurnID != turn {
		t.Errorf("searchAll = %+v, want two hits and the line of the open turn", got.Matches)
	}
}

func TestIndexPhrases(t *testing.T) {
	for name, tc := range map[string]struct {
		query string
		want  []string
	}{
		"a word":                         {"Éclair", []string{`"eclair"`}},
		"signs of FTS5 are text":         {`foo-bar NEAR NOT a*b (x`, []string{`"foo-bar"`, `"near"`, `"not"`, `"a*b"`}},
		"a phrase":                       {"\"two \t words\"", []string{`"two words"`}},
		"two letters":                    {"go", nil},
		"two letters beside a word":      {"go test", []string{`"test"`}},
		"letters beyond the first plane": {"𐐀𐐁𐐂 𐐀𐐁", []string{`"𐐨𐐩𐐪"`}},
		"a NUL":                          {"ab\x00cd", nil},
	} {
		t.Run(name, func(t *testing.T) {
			if got := indexPhrases(textsearch.ParseQuery(tc.query, isChatFilter).Terms); !slices.Equal(got, tc.want) {
				t.Errorf("indexPhrases(%q) = %q; want %q", tc.query, got, tc.want)
			}
		})
	}
}

// A turn that changes while it is indexed stays to be read as it is.
func TestSearchIndex_ATurnThatChangesMeanwhileStaysStale(t *testing.T) {
	s, _ := newTestStore(t)
	seedChatEntries(t, s, "c-a", "Notes", "alpha")
	read, _, err := s.db.NextStale(t.Context(), 0)
	if err != nil || read == nil {
		t.Fatalf("Setup: NextStale = %v, %v", read, err)
	}
	if _, err := s.AppendBetweenTurns(t.Context(), "c-a", entryOf("", "", "", marotte.EntryKindCompactionFailed,
		marotte.EntryCompactionFailed{Reason: "quokka overflow"})); err != nil {
		t.Fatal(err)
	}

	if err := s.db.Index(t.Context(), read, []store.Item{{Text: "alpha"}}, nil); err != nil {
		t.Errorf("Index = %v", err)
	}

	if again, _, err := s.db.NextStale(t.Context(), 0); err != nil || again == nil {
		t.Errorf("NextStale = %v, %v; want the turn still to do", again, err)
	}
	assertMatched(t, s, "quokka", 1)
	assertMatched(t, s, "alpha", 1)
}

// A turn that draws nothing shares no number with another, so what is indexed after it takes nobody's place.
func TestSearchIndex_ATurnThatDrawsNothingSharesNoNumber(t *testing.T) {
	s, _ := newTestStore(t)
	seedChatEntries(t, s, "c-a", "First", "alpha")
	seedChatEntries(t, s, "c-b", "Empty", "nothing")
	indexAll(t, s)
	late := func(reason string) {
		t.Helper()
		for _, id := range []marotte.ChatID{"c-b", "c-a"} {
			if _, err := s.AppendBetweenTurns(t.Context(), id, entryOf("", "", "", marotte.EntryKindCompactionFailed,
				marotte.EntryCompactionFailed{Reason: reason})); err != nil {
				t.Fatal(err)
			}
			stale, _, err := s.db.NextStale(t.Context(), 0)
			if err != nil || stale == nil {
				t.Fatalf("NextStale = %v, %v", stale, err)
			}
			var items []store.Item
			if id == "c-a" {
				items = []store.Item{{Text: reason}}
			}
			if err := s.db.Index(t.Context(), stale, items, nil); err != nil {
				t.Fatalf("Index: %v", err)
			}
		}
	}
	late("quokka")
	seedChatEntries(t, s, "c-c", "Third", "omega")
	indexAll(t, s)

	found, err := s.db.Search(t.Context(), []string{`"quokka"`}, store.HooksShown)
	if err != nil || len(found["c-a"].Hits) != 1 || len(found["c-c"].Hits) != 0 {
		t.Errorf("Search(quokka) = %+v, %+v, %v; want it in the first chat alone", found["c-a"], found["c-c"], err)
	}
}

// The line shown is one with the words close together, in either order, though more turns before it hold them apart than
// are read at once.
func TestSearchIndex_TheLineShownHasTheWordsTogether(t *testing.T) {
	s, _ := newTestStore(t)
	var turns []*turnFixture
	for i := range readTurns + 2 {
		id, text := fmt.Sprintf("t-%d", i), "quokka "+strings.Repeat("and so on ", 10)+"wombat"
		if i > readTurns {
			text = "the wombat, a quokka"
		}
		turns = append(turns, openTurn(id, uint64(i+1), nil).text(id+"-a1", text).close(marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted}))
	}
	entries, _ := chatOf(turns...)
	seedChatDir(t, s, &marotte.Chat{ID: "c-a", Name: "Notes", UpdatedAt: 1}, entries)
	indexAll(t, s)

	got := s.searchAll(t.Context(), "quokka wombat")
	if len(got.Matches) != 1 || got.Matches[0].Best == nil || got.Matches[0].Best.Excerpt != "the wombat, a quokka" {
		t.Fatalf("searchAll(quokka wombat) = %+v, want the line with both together", got)
	}
	if got.Matches[0].Hits != len(turns) {
		t.Errorf("Hits = %d, want %d", got.Matches[0].Hits, len(turns))
	}
}
