package agent

import (
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

func hookRow(id string, status marotte.ToolStatus) entryRow {
	return entryRow{
		kind:    marotte.EntryKindToolCall,
		id:      id,
		payload: marotte.EntryToolCall{ID: id, Title: "Hook fired: gate", Kind: marotte.ToolKindHook, Status: status},
	}
}

// TestMergeEntries_ATrailingLostAttemptsHookGoesToACarrierAfterTheTurn pins a blocked attempt after the last turn
// that the record lost: KAS replays its hook after that turn closed, and with no recorded attempt to own it the card
// goes into a closed carrier after the turn, never into the turn it followed. A second merge changes nothing.
func TestMergeEntries_ATrailingLostAttemptsHookGoesToACarrierAfterTheTurn(t *testing.T) {
	t.Parallel()
	record := []recordTurn{recTurn(t, "T1",
		openRow("T1", 1, &marotte.EntryPrompt{ID: "m-1", Text: "go"}),
		bindRow("T1:e1", "kas-1", "sid-1"),
		textRow("S", "", "answer"),
		liveClose("T1:e2", marotte.TurnOutcomeCompleted, "end_turn"),
	)}
	proj := projTurn(t, "P1",
		openRow("P1", 0, &marotte.EntryPrompt{ID: "kas-1", Text: "go"}),
		textRow("S", "", "answer"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
		hookRow("hook-late", marotte.ToolFailed),
	)
	proj.HooksAfter = []translate.ReplayedHook{{CardID: "hook-late", HookID: "/w/.kiro/hooks/gate.json#hook-0"}}
	projected := []translate.ProjectedTurn{proj}

	merged, _ := mergeEntries(record, projected, "sid-1")
	if len(merged) != 2 {
		t.Fatalf("merged %d turns, want the turn and a carrier after it:\n%s", len(merged), dumpMerged(merged))
	}
	if got := idsOfKind(merged[0].Entries, marotte.EntryKindToolCall); len(got) != 0 {
		t.Errorf("the turn holds cards %q, want none", got)
	}
	if c := closesOf(t, merged[1].Entries); len(c) != 1 || !c[0].Carrier {
		t.Errorf("the second turn's close = %+v, want one carrier close", c)
	}
	if got := idsOfKind(merged[1].Entries, marotte.EntryKindToolCall); !slices.Equal(got, []string{"hook-late"}) {
		t.Errorf("the carrier holds cards %q, want the late hook", got)
	}
	again, changed := mergeEntries(mergedAsRecord(merged), projected, "sid-1")
	if changed {
		t.Errorf("a second merge changed the transcript:\nfirst:\n%s\nsecond:\n%s", dumpMerged(merged), dumpMerged(again))
	}
}

// TestMergeEntries_AReplayedHookARevertedTurnHoldsStaysReverted pins that a hook card the record holds only in a
// reverted turn is never restored into a surviving turn or a carrier, though KAS replays it ahead of the next prompt.
func TestMergeEntries_AReplayedHookARevertedTurnHoldsStaysReverted(t *testing.T) {
	t.Parallel()
	blocked := recTurn(t, "T0",
		openRow("T0", 1, &marotte.EntryPrompt{ID: "m-0", Text: "blocked"}),
		hookRow("hook-0", marotte.ToolFailed),
		closeRow("T0:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeFailed, FailureKind: marotte.FailureKindPromptBlocked}),
	)
	blocked.Reverted = true
	record := []recordTurn{blocked, recTurn(t, "T1",
		openRow("T1", 1, &marotte.EntryPrompt{ID: "m-1", Text: "go"}),
		bindRow("T1:e1", "kas-1", "sid-1"),
		hookRow("hook-1", marotte.ToolCompleted),
		textRow("S", "", "answer"),
		liveClose("T1:e2", marotte.TurnOutcomeCompleted, "end_turn"),
	)}
	proj := projTurn(t, "P1",
		hookRow("hook-0", marotte.ToolFailed),
		hookRow("hook-1", marotte.ToolCompleted),
		openRow("P1", 0, &marotte.EntryPrompt{ID: "kas-1", Text: "go"}),
		textRow("S", "", "answer"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)
	const gate = "/w/.kiro/hooks/gate.json#hook-0"
	proj.HooksBefore = []translate.ReplayedHook{{CardID: "hook-0", HookID: gate}, {CardID: "hook-1", HookID: gate}}

	merged, _ := mergeEntries(record, []translate.ProjectedTurn{proj}, "sid-1")
	for i := range merged {
		if merged[i].Reverted {
			continue
		}
		if got := idsOfKind(merged[i].Entries, marotte.EntryKindToolCall); slices.Contains(got, "hook-0") {
			t.Errorf("surviving turn %s holds the reverted turn's card:\n%s", merged[i].Entries[0].Turn, dumpMerged(merged))
		}
	}
}

// TestMergeEntries_ALostAttemptsHookNeverJoinsTheAcceptedTurn pins a pre-prompt window with no recorded blocked
// attempt: a lost attempt's blocking card and the accepted turn's passing card, under different hook definitions,
// read as one run, which its blocking card keeps from the accepted turn, so every card the record lacks goes into a
// closed carrier ahead of the turn, never under the successful prompt. A second merge changes nothing.
func TestMergeEntries_ALostAttemptsHookNeverJoinsTheAcceptedTurn(t *testing.T) {
	t.Parallel()
	proj := projTurn(t, "P1",
		hookRow("hook-a", marotte.ToolFailed),
		hookRow("hook-b", marotte.ToolCompleted),
		openRow("P1", 0, &marotte.EntryPrompt{ID: "kas-1", Text: "go"}),
		textRow("S", "", "answer"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)
	proj.HooksBefore = []translate.ReplayedHook{
		{CardID: "hook-a", HookID: "/w/.kiro/hooks/gate.json#hook-0", CouldHalt: true},
		{CardID: "hook-b", HookID: "/w/.kiro/hooks/check.json#hook-0"},
	}
	projected := []translate.ProjectedTurn{proj}
	accepted := recTurn(t, "T1",
		openRow("T1", 1, &marotte.EntryPrompt{ID: "m-1", Text: "go"}),
		bindRow("T1:e1", "kas-1", "sid-1"),
		hookRow("hook-b", marotte.ToolCompleted),
		textRow("S", "", "answer"),
		liveClose("T1:e2", marotte.TurnOutcomeCompleted, "end_turn"),
	)
	for _, tc := range []struct {
		name          string
		record        []recordTurn
		carried, kept []string
	}{
		{"the accepted turn kept", []recordTurn{accepted}, []string{"hook-a"}, []string{"hook-b"}},
		{"an empty record", nil, []string{"hook-a", "hook-b"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			merged, _ := mergeEntries(tc.record, projected, "sid-1")
			if len(merged) != 2 {
				t.Fatalf("merged %d turns, want a carrier and the accepted turn:\n%s", len(merged), dumpMerged(merged))
			}
			if c := closesOf(t, merged[0].Entries); len(c) != 1 || !c[0].Carrier {
				t.Errorf("the first turn's close = %+v, want one carrier close", c)
			}
			if got := idsOfKind(merged[0].Entries, marotte.EntryKindToolCall); !slices.Equal(got, tc.carried) {
				t.Errorf("the carrier holds cards %q, want %q", got, tc.carried)
			}
			if got := idsOfKind(merged[1].Entries, marotte.EntryKindToolCall); !slices.Equal(got, tc.kept) {
				t.Errorf("the accepted turn holds cards %q, want %q", got, tc.kept)
			}
			again, changed := mergeEntries(mergedAsRecord(merged), projected, "sid-1")
			if changed {
				t.Errorf("a second merge changed the transcript:\nfirst:\n%s\nsecond:\n%s", dumpMerged(merged), dumpMerged(again))
			}
		})
	}
}

// TestMergeEntries_ALostPrePromptHookReturnsToItsAcceptedTurn pins a pre-prompt window with no blocked attempt
// around it: one run of passing cards, which no blocked attempt's run can be, so the accepted turn owns it and a lost
// card returns into that turn ahead of its reply, never into a carrier. A second merge changes nothing.
func TestMergeEntries_ALostPrePromptHookReturnsToItsAcceptedTurn(t *testing.T) {
	t.Parallel()
	proj := projTurn(t, "P1",
		openRow("P1", 0, &marotte.EntryPrompt{ID: "kas-1", Text: "go"}),
		hookRow("hook-1", marotte.ToolCompleted),
		textRow("S", "", "answer"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)
	proj.HooksBefore = []translate.ReplayedHook{{CardID: "hook-1", HookID: "/w/.kiro/hooks/gate.json#hook-0"}}
	projected := []translate.ProjectedTurn{proj}
	accepted := recTurn(t, "T1",
		openRow("T1", 1, &marotte.EntryPrompt{ID: "m-1", Text: "go"}),
		bindRow("T1:e1", "kas-1", "sid-1"),
		textRow("S", "", "answer"),
		liveClose("T1:e2", marotte.TurnOutcomeCompleted, "end_turn"),
	)
	for _, tc := range []struct {
		name   string
		record []recordTurn
	}{
		{"the accepted turn kept", []recordTurn{accepted}},
		{"an empty record", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			merged, _ := mergeEntries(tc.record, projected, "sid-1")
			if len(merged) != 1 {
				t.Fatalf("merged %d turns, want the accepted turn alone:\n%s", len(merged), dumpMerged(merged))
			}
			keys := entryKeys(merged[0].Entries)
			if card, say := slices.Index(keys, "tool_call[] hook-1"), slices.Index(keys, "text[] S"); card < 0 || say < 0 || card > say {
				t.Errorf("the accepted turn holds %q, want hook-1 ahead of its reply", keys)
			}
			again, changed := mergeEntries(mergedAsRecord(merged), projected, "sid-1")
			if changed {
				t.Errorf("a second merge changed the transcript:\nfirst:\n%s\nsecond:\n%s", dumpMerged(merged), dumpMerged(again))
			}
		})
	}
}

// TestMergeEntries_ALostPrePromptCardReturnsUnlessItCouldHaveEndedItsPrompt pins a lone pre-prompt run of one card the
// record lost: a failure that never blocks, as a UserPromptSubmit hook that exits 1, is the accepted turn's and returns
// into it ahead of its reply, while a card that could have ended its prompt, as a cancel, goes into a carrier ahead.
func TestMergeEntries_ALostPrePromptCardReturnsUnlessItCouldHaveEndedItsPrompt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		status    marotte.ToolStatus
		couldHalt bool
	}{
		{"a failure that never blocks", marotte.ToolFailed, false},
		{"a cancel", marotte.ToolAborted, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			proj := projTurn(t, "P1",
				openRow("P1", 0, &marotte.EntryPrompt{ID: "kas-1", Text: "go"}),
				hookRow("hook-1", tc.status),
				textRow("S", "", "answer"),
				closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
			)
			proj.HooksBefore = []translate.ReplayedHook{{CardID: "hook-1", HookID: "/w/.kiro/hooks/gate.json#hook-0", CouldHalt: tc.couldHalt}}
			projected := []translate.ProjectedTurn{proj}
			record := []recordTurn{recTurn(t, "T1",
				openRow("T1", 1, &marotte.EntryPrompt{ID: "m-1", Text: "go"}),
				bindRow("T1:e1", "kas-1", "sid-1"),
				textRow("S", "", "answer"),
				liveClose("T1:e2", marotte.TurnOutcomeCompleted, "end_turn"),
			)}

			merged, _ := mergeEntries(record, projected, "sid-1")
			turn := merged[len(merged)-1].Entries
			if tc.couldHalt {
				if len(merged) != 2 {
					t.Fatalf("merged %d turns, want a carrier and the accepted turn:\n%s", len(merged), dumpMerged(merged))
				}
				if got := idsOfKind(merged[0].Entries, marotte.EntryKindToolCall); !slices.Equal(got, []string{"hook-1"}) {
					t.Errorf("the carrier holds cards %q, want hook-1", got)
				}
				if got := idsOfKind(turn, marotte.EntryKindToolCall); len(got) != 0 {
					t.Errorf("the accepted turn holds cards %q, want none", got)
				}
			} else {
				if len(merged) != 1 {
					t.Fatalf("merged %d turns, want the accepted turn alone:\n%s", len(merged), dumpMerged(merged))
				}
				keys := entryKeys(turn)
				if card, say := slices.Index(keys, "tool_call[] hook-1"), slices.Index(keys, "text[] S"); card < 0 || say < 0 || card > say {
					t.Errorf("the accepted turn holds %q, want hook-1 ahead of its reply", keys)
				}
			}
			assertStableMerge(t, merged, projected)
		})
	}
}

// TestMergeEntries_ALoneRecordedAttemptNeverOwnsALaterLostAttemptsCard pins a trailing window of one run whose only
// recorded owner is a blocked attempt that lost its card: a second attempt the record lost whole, blocked by another
// hook, reads as the same run, so the window proves no owner and both cards go into a carrier after the attempt.
func TestMergeEntries_ALoneRecordedAttemptNeverOwnsALaterLostAttemptsCard(t *testing.T) {
	t.Parallel()
	record := []recordTurn{
		recTurn(t, "T1",
			openRow("T1", 1, &marotte.EntryPrompt{ID: "m-1", Text: "go"}),
			bindRow("T1:e1", "kas-1", "sid-1"),
			textRow("S", "", "answer"),
			liveClose("T1:e2", marotte.TurnOutcomeCompleted, "end_turn"),
		),
		recTurn(t, "T2",
			openRow("T2", 2, &marotte.EntryPrompt{ID: "m-2", Text: "HOLD"}),
			closeRow("T2:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeFailed, FailureKind: marotte.FailureKindPromptBlocked}),
		),
	}
	proj := projTurn(t, "P1",
		openRow("P1", 0, &marotte.EntryPrompt{ID: "kas-1", Text: "go"}),
		textRow("S", "", "answer"),
		closeRow("P1:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
		hookRow("hook-a", marotte.ToolFailed),
		hookRow("hook-b", marotte.ToolFailed),
	)
	proj.HooksAfter = []translate.ReplayedHook{
		{CardID: "hook-a", HookID: "/w/.kiro/hooks/gate.json#hook-0", CouldHalt: true},
		{CardID: "hook-b", HookID: "/w/.kiro/hooks/check.json#hook-0", CouldHalt: true},
	}

	merged, _ := mergeEntries(record, []translate.ProjectedTurn{proj}, "sid-1")
	if len(merged) != 3 {
		t.Fatalf("merged %d turns, want the turn, the attempt and a carrier:\n%s", len(merged), dumpMerged(merged))
	}
	if got := idsOfKind(merged[1].Entries, marotte.EntryKindToolCall); len(got) != 0 {
		t.Errorf("the attempt holds cards %q, want none", got)
	}
	if c := closesOf(t, merged[2].Entries); len(c) != 1 || !c[0].Carrier {
		t.Errorf("the third turn's close = %+v, want one carrier close", c)
	}
	if got := idsOfKind(merged[2].Entries, marotte.EntryKindToolCall); !slices.Equal(got, []string{"hook-a", "hook-b"}) {
		t.Errorf("the carrier holds cards %q, want both lost attempts' cards", got)
	}
}

// TestSwapMerged_ANewWakeWhoseHookARevertedTurnHoldsSurvivesTheRewrite pins a genuinely new wake whose pre-open hook
// card the record holds only in the first of two reverted turns: the wake goes after the surviving turn ahead of the
// revert window, never inside it, so the reopened log still shows it and a second load changes nothing.
func TestSwapMerged_ANewWakeWhoseHookARevertedTurnHoldsSurvivesTheRewrite(t *testing.T) {
	t.Parallel()
	f := newSwapFixture(t)
	f.oneClosedTurn("S")
	r1 := f.promptTurn("undo me")
	f.append(r1, marotte.EntryKindToolCall, "hook-0",
		marotte.EntryToolCall{ID: "hook-0", Title: "Hook fired: gate", Kind: marotte.ToolKindHook, Status: marotte.ToolCompleted})
	f.append(r1, marotte.EntryKindText, "SR1", marotte.EntryText{Text: "rewound words"})
	f.closeTurn(r1, marotte.TurnOutcomeCompleted, "end_turn")
	r2 := f.promptTurn("and this")
	f.append(r2, marotte.EntryKindText, "SR2", marotte.EntryText{Text: "more rewound words"})
	f.closeTurn(r2, marotte.TurnOutcomeCompleted, "end_turn")
	f.revert(r1)

	done := closeRow("P:close", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"})
	wake := projTurn(t, "P2",
		hookRow("hook-0", marotte.ToolCompleted),
		openRow("P2", 0, nil),
		entryRow{kind: marotte.EntryKindTurnWake, id: "P2:wake", payload: marotte.EntryTurnWake{Reason: marotte.WakeReasonJobCheckIn}},
		textRow("W2", "", "checked in again"),
		done,
	)
	wake.HooksBefore = []translate.ReplayedHook{{CardID: "hook-0", HookID: "/w/.kiro/hooks/gate.json#hook-0"}}
	projected := []translate.ProjectedTurn{
		projTurn(t, "P0", openRow("P0", 0, nil), textRow("S", "", "half an answer"), done),
		wake,
	}
	if !f.swap(projected) {
		t.Fatalf("the load changed nothing, want the wake inserted")
	}
	if got, want := f.survivingTexts(), []string{"half an answer", "checked in again"}; !slices.Equal(got, want) {
		t.Fatalf("the reopened log shows texts %q, want %q:\n%s", got, want, f.bytes())
	}
	before := f.bytes()
	if f.swap(projected) || string(f.bytes()) != string(before) {
		t.Errorf("a second load moved the log; texts now %q", f.survivingTexts())
	}
}

// TestMergeEntries_ABlockingSecondRunNeverJoinsTheAcceptedTurn pins definition D blocking two attempts and then
// disabled for the accepted third prompt, with the record keeping the first attempt and the accepted turn: KAS
// replays both D cards ahead of the third prompt, the two read as two runs, and the second holds a blocking card,
// which no accepted turn runs, so its card goes into a closed carrier, never under the prompt.
func TestMergeEntries_ABlockingSecondRunNeverJoinsTheAcceptedTurn(t *testing.T) {
	t.Parallel()
	record := []recordTurn{
		recTurn(t, "T0",
			openRow("T0", 1, &marotte.EntryPrompt{ID: "m-0", Text: "first"}),
			hookRow("hook-1", marotte.ToolFailed),
			closeRow("T0:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeFailed, FailureKind: marotte.FailureKindPromptBlocked}),
		),
		recTurn(t, "T2",
			openRow("T2", 3, &marotte.EntryPrompt{ID: "m-2", Text: "third"}),
			bindRow("T2:e1", "kas-2", "sid-1"),
			textRow("S", "", "answer"),
			liveClose("T2:e2", marotte.TurnOutcomeCompleted, "end_turn"),
		),
	}
	proj := projTurn(t, "P2",
		hookRow("hook-1", marotte.ToolFailed),
		hookRow("hook-2", marotte.ToolFailed),
		openRow("P2", 0, &marotte.EntryPrompt{ID: "kas-2", Text: "third"}),
		textRow("S", "", "answer"),
		closeRow("P2:e1", marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted, StopReasonRaw: "end_turn"}),
	)
	const gate = "/w/.kiro/hooks/gate.json#hook-0"
	proj.HooksBefore = []translate.ReplayedHook{{CardID: "hook-1", HookID: gate, CouldHalt: true}, {CardID: "hook-2", HookID: gate, CouldHalt: true}}
	projected := []translate.ProjectedTurn{proj}

	merged, _ := mergeEntries(record, projected, "sid-1")
	if len(merged) != 3 {
		t.Fatalf("merged %d turns, want the attempt, a carrier and the accepted turn:\n%s", len(merged), dumpMerged(merged))
	}
	if got := idsOfKind(merged[0].Entries, marotte.EntryKindToolCall); !slices.Equal(got, []string{"hook-1"}) {
		t.Errorf("the blocked attempt holds cards %q, want its own", got)
	}
	if c := closesOf(t, merged[1].Entries); len(c) != 1 || !c[0].Carrier {
		t.Errorf("the second turn's close = %+v, want one carrier close:\n%s", c, dumpMerged(merged))
	}
	if got := idsOfKind(merged[1].Entries, marotte.EntryKindToolCall); !slices.Equal(got, []string{"hook-2"}) {
		t.Errorf("the carrier holds cards %q, want the lost attempt's", got)
	}
	if got := idsOfKind(merged[2].Entries, marotte.EntryKindToolCall); len(got) != 0 {
		t.Errorf("the accepted turn holds cards %q, want none:\n%s", got, dumpMerged(merged))
	}
	assertStableMerge(t, merged, projected)
}
