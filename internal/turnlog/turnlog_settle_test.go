package turnlog

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// resultSeal is the one seal of a tool_result among sealed, failing when there is none or several.
func resultSeal(t *testing.T, sealed []Sealed) Sealed {
	t.Helper()
	var out []Sealed
	for _, s := range sealed {
		if s.Entry != nil && s.Entry.Kind == marotte.EntryKindToolResult {
			out = append(out, s)
		}
	}
	if len(out) != 1 {
		t.Fatalf("%d tool_result seals, want 1", len(out))
	}
	return out[0]
}

var storedShell = marotte.EntryToolCall{
	ID: "c1", Title: "Run Command", Kind: marotte.ToolKindExecute, Status: marotte.ToolPending, Input: json.RawMessage(`{}`),
}

// A tool_result's seal carries the call it settles as its tool_call entry stored it, so a carrier
// titles the result from the same pair a reload joins.
func TestToolResult_TheSealCarriesTheStoredCall(t *testing.T) {
	turn, rec := open(t)
	for _, s := range rec.seal(turn.ToolCall(t.Context(), "", &storedShell)) {
		if s.Call != nil {
			t.Errorf("the tool_call's seal carries a call %+v, want none", s.Call)
		}
	}
	folded := marotte.ToolCallOfEntry(&storedShell)
	folded.Input = json.RawMessage(`{"command":"go vet ./..."}`)
	turn.SetOpenCall("c1", &folded)

	s := resultSeal(t, rec.seal(turn.ToolResult(t.Context(), "", "c1", &marotte.EntryToolResult{Status: marotte.ToolCompleted})))
	if s.Call == nil || !reflect.DeepEqual(*s.Call, storedShell) {
		t.Errorf("the result's seal carries call %+v, want the stored %+v", s.Call, storedShell)
	}
}

// A close's abort keeps what the card drew of the fold, the fields its title reads, so a reload titles the
// aborted card as the live one was, and its seal carries the stored call.
func TestClose_AnAbortKeepsTheFoldsTitleFields(t *testing.T) {
	disclosed := &marotte.ToolDisclosed{Type: "skill", DisplayName: "land"}
	tests := []struct {
		name string
		fold func(*marotte.ToolCall)
		want marotte.EntryToolResult
	}{
		{
			name: "a revised input, retitle and disclosure",
			fold: func(c *marotte.ToolCall) {
				c.Title, c.Kind, c.Input, c.Disclosed = "Reading file", marotte.ToolKindRead, json.RawMessage(`{"path":"a.go"}`), disclosed
			},
			want: marotte.EntryToolResult{
				Title: "Reading file", Kind: marotte.ToolKindRead, Status: marotte.ToolAborted,
				Input: json.RawMessage(`{"path":"a.go"}`), Disclosed: disclosed, Provisional: true,
			},
		},
		{
			name: "an input the create already sent",
			fold: func(*marotte.ToolCall) {},
			want: marotte.EntryToolResult{Title: "Run Command", Kind: marotte.ToolKindExecute, Status: marotte.ToolAborted, Provisional: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			turn, rec := open(t)
			rec.seal(turn.ToolCall(t.Context(), "", &storedShell))
			folded := marotte.ToolCallOfEntry(&storedShell)
			tt.fold(&folded)
			turn.SetOpenCall("c1", &folded)

			s := resultSeal(t, rec.seal(turn.Close(t.Context(), marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCancelled})))
			var got marotte.EntryToolResult
			if err := json.Unmarshal(s.Entry.Payload, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("aborted result = %+v, want %+v", got, tt.want)
			}
			if s.Call == nil || !reflect.DeepEqual(*s.Call, storedShell) {
				t.Errorf("the abort's seal carries call %+v, want the stored %+v", s.Call, storedShell)
			}
		})
	}
}

// A call kiro-cli moved into a background job returned to the model at the move, so the live close seals it
// completed with its whole fold and the job's mark, never aborted: the job outlives the turn.
func TestClose_ABackgroundJobsCardIsSealedRunning(t *testing.T) {
	turn, rec := open(t)
	rec.seal(turn.ToolCall(t.Context(), "", &storedShell))
	folded := marotte.ToolCallOfEntry(&storedShell)
	folded.Status = marotte.ToolInProgress
	folded.Output = "Still running after 30s, so it moved to the background as job 7.\n"
	folded.Job = &marotte.BackgroundJob{ID: "7"}
	turn.SetOpenCall("c1", &folded)

	s := resultSeal(t, rec.seal(turn.Close(t.Context(), marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted})))
	var got marotte.EntryToolResult
	if err := json.Unmarshal(s.Entry.Payload, &got); err != nil {
		t.Fatal(err)
	}
	want := marotte.EntryToolResult{
		Title: "Run Command", Kind: marotte.ToolKindExecute, Status: marotte.ToolCompleted,
		Output: folded.Output, Job: &marotte.BackgroundJob{ID: "7"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("closed job card = %+v, want %+v", got, want)
	}
}

// A job's end files as an interjection: it seals no lane, so the reply streaming beside it keeps its entry.
func TestJobEnded_InterjectsWithoutSealing(t *testing.T) {
	turn, rec := open(t)
	rec.seal(turn.TextDelta(t.Context(), "", "say-1", "still "))
	sealed := rec.seal(turn.JobEnded(t.Context(), &marotte.EntryJobEnded{
		JobID: "7", End: marotte.BackgroundJobEnd{Status: marotte.BackgroundJobFailed, DurationMs: 5},
	}))
	if len(sealed) != 1 || sealed[0].Entry.Kind != marotte.EntryKindJobEnded || sealed[0].Entry.ID != marotte.JobEndedID("7") {
		t.Fatalf("seals = %+v, want only the job_ended", sealed)
	}
	if open := turn.OpenEntries(); len(open) != 1 || open[0].Text != "still " {
		t.Errorf("open entries = %+v, want the reply still open", open)
	}
}

// A refused call files with its result as one settled pair: a close after it aborts nothing, a repeat files nothing,
// and a closed turn refuses it whole.
func TestRefusedCall_FilesOneSettledPair(t *testing.T) {
	t.Run("then a close", func(t *testing.T) {
		turn, rec := open(t)
		call := marotte.EntryToolCall{ID: "c1", Status: marotte.ToolFailed}
		res := marotte.EntryToolResult{Status: marotte.ToolFailed}
		rec.seal(turn.RefusedCall(t.Context(), "", &call, &res))
		rec.seal(turn.RefusedCall(t.Context(), "", &call, &res))
		rec.seal(turn.Close(t.Context(), marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))
		equalShape(t, rec.shape(), []string{"/tool_call", "/tool_result", "/turn_close"}, "a refusal, its repeat and a close")
	})
	t.Run("after a close", func(t *testing.T) {
		turn, rec := open(t)
		rec.seal(turn.Close(t.Context(), marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))
		call := marotte.EntryToolCall{ID: "c1", Status: marotte.ToolFailed}
		if _, err := turn.RefusedCall(t.Context(), "", &call, &marotte.EntryToolResult{Status: marotte.ToolFailed}); !errors.Is(err, ErrClosed) {
			t.Errorf("RefusedCall after close = %v, want ErrClosed", err)
		}
		equalShape(t, rec.shape(), []string{"/turn_close"}, "a refusal after the close")
	})
}

// A duplicate create of a call the turn settled files nothing, so the close aborts nothing and the completion stands.
func TestToolCall_ADuplicateCreateReopensNoSettledCall(t *testing.T) {
	turn, rec := open(t)
	pending := marotte.EntryToolCall{ID: "c1", Status: marotte.ToolInProgress}
	rec.seal(turn.ToolCall(t.Context(), "", &pending))
	rec.seal(turn.ToolResult(t.Context(), "", "c1", &marotte.EntryToolResult{Status: marotte.ToolCompleted}))
	rec.seal(turn.ToolCall(t.Context(), "", &pending))
	rec.seal(turn.Close(t.Context(), marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))
	equalShape(t, rec.shape(), []string{"/tool_call", "/tool_result", "/turn_close"}, "a create, its completion, a duplicate create and a close")
}

// A terminal shown on progress of an announced call is evidence the close carries: a refusal for it after the close is
// no refusal.
func TestNoteRan_OutlivesTheClose(t *testing.T) {
	turn, rec := open(t)
	rec.seal(turn.ToolCall(t.Context(), "", &marotte.EntryToolCall{ID: "c1", Status: marotte.ToolInProgress}))
	rec.seal(turn.NoteRan(t.Context(), "c1", "T"))
	rec.seal(turn.Close(t.Context(), marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))
	if !rec.settle.Ran(turn.ID(), "c1") {
		t.Error("the close dropped the call's ran evidence")
	}
}

// A close whose abort append fails keeps the call, so the retried close files its abort before the turn_close.
func TestClose_AFailedAbortAppendKeepsTheCall(t *testing.T) {
	ctx := t.Context()
	turn, rec := open(t)
	rec.seal(turn.ToolCall(ctx, "", &marotte.EntryToolCall{ID: "a"}))
	rec.fail = context.Canceled
	if _, err := turn.Close(ctx, marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}); err == nil {
		t.Fatal("Close on a failing sink = nil, want its error")
	}
	rec.fail = nil
	rec.seal(turn.Close(ctx, marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))
	equalShape(t, rec.shape(), []string{"/tool_call", "/tool_result", "/turn_close"}, "a retried close")
}
