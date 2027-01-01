package chat

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// The rows are those of a chat whose turn failed with no network while its job ended, as kiro-cli 3.14.0 left them.
func TestLostJobEnds(t *testing.T) {
	const session, job, chatID = "sess-1", "toolu_1", marotte.ChatID("c-1")
	type row struct {
		payload any
		kind    marotte.EntryKind
		id      string
	}
	type turn struct {
		source marotte.TurnOpenSourceName
		end    marotte.TurnOutcome
		rows   []row
	}
	ended := row{marotte.EntryJobEnded{JobID: job, Description: "Print heron", Output: "heron\n", End: marotte.BackgroundJobEnd{Status: marotte.BackgroundJobCompleted}}, marotte.EntryKindJobEnded, marotte.JobEndedID(job)}
	cleared := func(session string, cause marotte.SteerClearCause) row {
		return row{marotte.EntrySteerCleared{Cause: cause, Session: session, IDs: []string{marotte.JobNoticeID(job)}}, marotte.EntryKindSteerCleared, "cleared-1"}
	}
	lost := cleared(session, marotte.SteerClearCauseBoundary)
	steer := func(id string, state marotte.SteerState) row {
		return row{marotte.EntrySteer{Text: "x", Origin: marotte.SteerOriginAgent, State: state}, marotte.EntryKindSteer, id}
	}
	const prompt, wire = marotte.TurnOpenNamePrompt, marotte.TurnOpenNameWireTurnStart
	const failed, clean = marotte.TurnOutcomeFailed, marotte.TurnOutcomeCompleted
	note := marotte.LostJobNoteID(job)
	for _, tc := range []struct {
		name  string
		turns []turn
		want  bool
	}{
		{"lost with a failed turn", []turn{{prompt, clean, nil}, {prompt, failed, []row{ended, lost}}}, true},
		{"lost with a turn that broke off", []turn{{prompt, marotte.TurnOutcomeInterrupted, []row{ended, lost}}}, true},
		{"read before the turn failed", []turn{{prompt, failed, []row{ended, steer(marotte.JobNoticeID(job), marotte.SteerStateRead), lost}}}, false},
		{"a clean end, which kiro-cli wakes its agent after", []turn{{prompt, clean, []row{ended, lost}}}, false},
		{"a stop, across which kiro-cli keeps the notice", []turn{{prompt, marotte.TurnOutcomeCancelled, []row{ended, cleared(session, marotte.SteerClearCauseCancel)}}}, false},
		{"of another session", []turn{{prompt, failed, []row{ended, cleared("sess-0", marotte.SteerClearCauseBoundary)}}}, false},
		{"no notice", []turn{{prompt, failed, []row{ended}}}, false},
		{"told by the prompt since", []turn{{prompt, failed, []row{ended, lost}}, {prompt, clean, []row{steer(note, marotte.SteerStateRead)}}}, false},
		{"the turn with the note failed unread", []turn{{prompt, failed, []row{ended, lost}}, {prompt, failed, []row{steer(note, marotte.SteerStateDropped)}}}, true},
		{"the turn with the note failed once it was read", []turn{{prompt, failed, []row{ended, lost}}, {prompt, failed, []row{steer(note, marotte.SteerStateRead)}}}, false},
		{"a turn of kiro-cli's own since", []turn{{prompt, failed, []row{ended, lost}}, {wire, clean, nil}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newTestStore(t)
			seedChat(t, s, chatID)
			for _, turn := range append(tc.turns, turn{source: prompt}) { // the last is the prompt that asks
				opened, err := s.OpenTurn(t.Context(), chatID, &TurnSpec{Source: turn.source, Prompt: &marotte.EntryPrompt{Text: "hi"}}, nil)
				if err != nil {
					t.Fatal(err)
				}
				rows := turn.rows
				if turn.end != "" {
					rows = append(slices.Clone(rows), row{marotte.EntryTurnClose{Outcome: turn.end}, marotte.EntryKindTurnClose, opened.Turn + ":end"})
				}
				for _, r := range rows {
					raw, err := json.Marshal(r.payload)
					if err == nil {
						err = s.Append(t.Context(), chatID, &marotte.Entry{ID: r.id, Turn: opened.Turn, Kind: r.kind, Payload: raw})
					}
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			got, err := s.LostJobEnds(t.Context(), chatID, session)
			if err != nil || (len(got) == 1) != tc.want || len(got) > 1 {
				t.Errorf("LostJobEnds = %+v (%v), want it %v", got, err, tc.want)
			}
			if tc.want && len(got) == 1 && got[0] != ended.payload {
				t.Errorf("LostJobEnds = %+v, want the job's own row", got[0])
			}
		})
	}
}
