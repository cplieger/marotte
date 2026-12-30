package chat

import (
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// What one turn draws depends on others: a rewind, a wake, a name given later, a sub-agent's record.

// wireTurn is a closed turn that kiro-cli opened, with entries of its own.
func wireTurn(t *testing.T, s *Store, id marotte.ChatID, entries ...*marotte.Entry) string {
	t.Helper()
	opened, err := s.OpenTurn(t.Context(), id, &TurnSpec{Source: marotte.TurnOpenNameWireTurnStart}, func(c *marotte.Chat) { c.Name = string(id) })
	if err != nil {
		t.Fatalf("OpenTurn: %v", err)
	}
	for _, e := range entries {
		e.Turn = opened.Turn
		if err := s.Append(t.Context(), id, e); err != nil {
			t.Fatalf("Append(%s): %v", e.Kind, err)
		}
	}
	return opened.Turn
}

func rewindTo(t *testing.T, s *Store, id marotte.ChatID, turn string) {
	t.Helper()
	if _, _, err := s.Revert(t.Context(), id, turn, ""); err != nil {
		t.Fatalf("Revert: %v", err)
	}
}

// A wake draws a step's message in its own heading; once the wake is rewound, the message shows where it was filed.
func TestSearchIndex_AMessageShowsAgainWhenItsWakeIsRewound(t *testing.T) {
	s, _ := newTestStore(t)
	const id = "c-aaaaaaaa"
	first := wireTurn(t, s, id,
		entryOf("", "", "st-1", marotte.EntryKindSteer, marotte.EntrySteer{Text: "the quokka report", Origin: marotte.SteerOriginStep, State: marotte.SteerStateDropped}),
		entryOf("", "", "a-1", marotte.EntryKindText, marotte.EntryText{Text: "working"}))
	closeTurn(t, s, id, first, marotte.TurnOutcomeCompleted)
	woken := wireTurn(t, s, id,
		entryOf("", "", "w-1", marotte.EntryKindTurnWake, marotte.EntryTurnWake{
			Reason: marotte.WakeReasonStepMessage, Run: wakeRunID, Steers: []marotte.WakeSteer{{ID: "st-1", Text: "the quokka report"}},
		}),
		entryOf("", "", "a-2", marotte.EntryKindText, marotte.EntryText{Text: "reading"}))
	closeTurn(t, s, id, woken, marotte.TurnOutcomeCompleted)
	indexAll(t, s) // the count is one too high now (indexAnswer.counts)

	rewindTo(t, s, id, woken)

	assertMatched(t, s, "quokka", 1)
}

// A rewind takes back the name a workflow got in its turns, and the name from before draws its wakes again.
func TestSearchIndex_ARewindTakesAWorkflowsNameBack(t *testing.T) {
	s, _ := newTestStore(t)
	const id = "c-aaaaaaaa"
	name := func(n string) *marotte.Entry {
		return entryOf("", "", "named-"+n, marotte.EntryKindRunNamed, marotte.EntryRunNamed{Run: wakeRunID, Name: n})
	}
	first := wireTurn(t, s, id, name("quokka-run"),
		entryOf("", "", "w-1", marotte.EntryKindTurnWake, marotte.EntryTurnWake{Reason: marotte.WakeReasonRunFinished, Run: wakeRunID, RunStatus: marotte.RunStatusCompleted}),
		entryOf("", "", "a-1", marotte.EntryKindText, marotte.EntryText{Text: "reading"}))
	closeTurn(t, s, id, first, marotte.TurnOutcomeCompleted)
	second := wireTurn(t, s, id, name("wombat-run"), entryOf("", "", "a-2", marotte.EntryKindText, marotte.EntryText{Text: "renaming"}))
	closeTurn(t, s, id, second, marotte.TurnOutcomeCompleted)
	assertMatched(t, s, "wombat-run", 1)

	rewindTo(t, s, id, second)

	assertMatched(t, s, "wombat-run", 0)
	assertMatched(t, s, "quokka-run", 1)
}

// A turn that only a quiet hook draws stands in the transcript also while hooks are hidden, with its failure.
func TestSearchIndex_ATurnThatOnlyAHiddenHookDraws(t *testing.T) {
	s, _ := newTestStore(t)
	WithHookStatusShown(func() bool { return false })(s)
	const id = "c-aaaaaaaa"
	turn := wireTurn(t, s, id, entryOf("", "", "h-1", marotte.EntryKindToolCall, marotte.EntryToolCall{
		ID: "h-1", Title: "Hook fired: guard", Kind: marotte.ToolKindHook, Status: marotte.ToolCompleted, HookTrigger: "SessionStart",
	}))
	if err := s.Append(t.Context(), id, entryOf(turn, "", turn+":close", marotte.EntryKindTurnClose,
		marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeFailed, FailureReason: "quokka throttled"})); err != nil {
		t.Fatal(err)
	}

	assertMatched(t, s, "quokka", 1)
}

func recordCard(t *testing.T, s *Store, id marotte.ChatID, session, call string) {
	t.Helper()
	if _, err := s.RecordSubagent(t.Context(), id, &SubagentChild{Session: session, Agent: "worker", Card: call, State: marotte.BackgroundJobCompleted}); err != nil {
		t.Fatalf("RecordSubagent(%s): %v", session, err)
	}
}

// kiro-cli gives the calls of a turn that it repeats their ids again, so two sub-agents' records can name one call.
func TestSearchIndex_TwoSubagentsOfOneCallAreBothFound(t *testing.T) {
	s, _ := newTestStore(t)
	const id = "c-parent"
	for _, session := range []string{"sess_first", "sess_second"} {
		seedCardChat(t, s, id, session, false)
		recordCard(t, s, id, session, "call-sub")
	}
	writeChildTurn(t, s, id, "sess_first", "the quokka ledger")
	writeChildTurn(t, s, id, "sess_second", "the wombat ledger")

	assertMatched(t, s, "quokka", 1)
	assertMatched(t, s, "wombat", 1)
}

// A card in a sub-agent's own log opens nothing for the chat, which has the card of the same sub-agent in a later turn.
func TestSearchIndex_ACardInASubagentsLogIsNotTheChats(t *testing.T) {
	s, _ := newTestStore(t)
	const id = "c-parent"
	seedCardChat(t, s, id, "sess_outer", false)
	recordChild(t, s, id, "sess_outer", marotte.BackgroundJobCompleted)
	open, err := s.OpenSubagentTurn(t.Context(), id, "sess_outer", &TurnSpec{Source: marotte.TurnOpenNameWireTurnStart, SessionID: "sess_outer"})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []*marotte.Entry{
		entryOf(open.ID, "", "call-inner", marotte.EntryKindToolCall, marotte.EntryToolCall{ID: "call-inner", Title: "run_subagent_session", AgentSubtaskID: "sess_inner"}),
		entryOf(open.ID, "", "outer-close", marotte.EntryKindTurnClose, marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted}),
	} {
		if err := s.SubagentSink(id, "sess_outer").Append(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	recordChild(t, s, id, "sess_inner", marotte.BackgroundJobCompleted)
	writeChildTurn(t, s, id, "sess_inner", "the quokka ledger")
	turn := openPromptTurn(t, s, id, "m-later")
	if err := s.Append(t.Context(), id, entryOf(turn, "", "call-later", marotte.EntryKindToolCall,
		marotte.EntryToolCall{ID: "call-later", Title: "run_subagent_session", AgentSubtaskID: "sess_inner"})); err != nil {
		t.Fatal(err)
	}
	closeTurn(t, s, id, turn, marotte.TurnOutcomeCompleted)

	assertMatched(t, s, "quokka", 1)
}

// A record that names another card now leaves the first one with nothing to open.
func TestSearchIndex_ASubagentWhoseRecordMovesToAnotherCard(t *testing.T) {
	s, _ := newTestStore(t)
	const id = "c-parent"
	card := func(prompt, call string) {
		t.Helper()
		turn := openPromptTurn(t, s, id, prompt)
		if err := s.Append(t.Context(), id, entryOf(turn, "", call, marotte.EntryKindToolCall,
			marotte.EntryToolCall{ID: call, Title: "run_subagent_session"})); err != nil {
			t.Fatal(err)
		}
		closeTurn(t, s, id, turn, marotte.TurnOutcomeInterrupted)
	}
	card("m-1", "call-1")
	recordCard(t, s, id, "sess_child", "call-1")
	writeChildTurn(t, s, id, "sess_child", "the quokka ledger")
	assertMatched(t, s, "quokka", 1)

	card("m-2", "call-2")
	recordCard(t, s, id, "sess_child", "call-2")

	assertMatched(t, s, "quokka", 1)
}
