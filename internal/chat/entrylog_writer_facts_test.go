package chat

import (
	"maps"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// The steer hand-off's and the context-reset check's reads answer the surviving turns: a rewound turn's resends and
// sessions count no more, though boundSessions, the reconcile check's log-wide set, still names its session.
func TestEntryLog_ResentKeysAndHoldsTurnsOfReadTheSurvivingTurns(t *testing.T) {
	f := newLogFixture(t)
	sentTurn := func(text, session string, resends ...string) string {
		t.Helper()
		turn := f.openTurn(&TurnSpec{
			Source: marotte.TurnOpenNamePrompt,
			Prompt: &marotte.EntryPrompt{ID: "m-" + text, Text: text, Resends: resends},
		})
		f.append(turn, "", turn+":bind", marotte.EntryKindTurnBind,
			marotte.EntryTurnBind{KASMessageID: "kas-" + text, SessionID: session})
		return turn
	}
	kept := sentTurn("kept", "sess-kept", "steer-a")
	// A merge can leave a turn holding a second bind.
	f.append(kept, "", kept+":bind-2", marotte.EntryKindTurnBind,
		marotte.EntryTurnBind{KASMessageID: "kas-kept-2", SessionID: "sess-merged"})
	f.closeTurn(kept, marotte.TurnOutcomeCompleted)
	rewound := sentTurn("rewound", "sess-rewound", "steer-b", "steer-c")
	f.closeTurn(rewound, marotte.TurnOutcomeCompleted)
	if _, _, err := f.log.Revert(t.Context(), rewound, marotte.TurnRevertCauseRewind, ""); err != nil {
		t.Fatalf("Setup: Revert: %v", err)
	}

	f.phases(func(phase string) {
		if got := f.log.resentKeys(); !maps.Equal(got, map[string]bool{"steer-a": true}) {
			t.Errorf("%s: resentKeys() = %v, want only the surviving turn's steer-a", phase, got)
		}
		for session, want := range map[string]bool{
			"sess-kept": true, "sess-merged": true, "sess-rewound": false, "sess-other": false, "": false,
		} {
			if got := f.log.holdsTurnsOf(session); got != want {
				t.Errorf("%s: holdsTurnsOf(%q) = %v, want %v", phase, session, got, want)
			}
		}
		if _, ok := f.log.boundSessions["sess-rewound"]; !ok {
			t.Errorf("%s: boundSessions = %v, want the rewound turn's session kept log-wide", phase, f.log.boundSessions)
		}
	})
}
