package turnlog

import (
	"encoding/json"
	"slices"
	"strconv"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

var approvalOptions = []AskOption{
	{ID: "accept", Kind: "allow_once", Name: "Yes"},
	{ID: "always", Kind: "allow_always", Name: "Always"},
	{ID: "reject", Kind: "reject_once", Name: "No"},
}

func resultInteraction(t *testing.T, rec *recorder, k int) *marotte.ToolInteraction {
	t.Helper()
	var res marotte.EntryToolResult
	if err := json.Unmarshal(rec.entries[k].Payload, &res); err != nil {
		t.Fatalf("parse tool_result %d: %v", k, err)
	}
	return res.Interaction
}

// A settled call's result says how its ask was answered: by option kind, by label or typed
// text, or by nothing when unanswered.
func TestToolResultCarriesHowTheAskWasAnswered(t *testing.T) {
	tests := []struct {
		want     *marotte.ToolInteraction
		name     string
		kind     string
		outcome  string
		selected string
		options  []AskOption
		asked    bool
	}{
		{
			name: "an approval records the chosen option's kind", kind: "tool_approval",
			options: approvalOptions, asked: true, outcome: "selected", selected: "always",
			want: &marotte.ToolInteraction{Type: "tool_approval", Outcome: "selected", Choice: "allow_always"},
		},
		{
			name: "a question answered by option records its label", kind: "user_input",
			options: []AskOption{{ID: "o1", Kind: "allow_once", Name: "Use Postgres"}},
			asked:   true, outcome: "selected", selected: "o1",
			want: &marotte.ToolInteraction{Type: "user_input", Outcome: "selected", Choice: "Use Postgres"},
		},
		{
			name: "a question answered by text records the text", kind: "user_input",
			asked: true, outcome: "answered", selected: "ship it on Friday",
			want: &marotte.ToolInteraction{Type: "user_input", Outcome: "answered", Choice: "ship it on Friday"},
		},
		{
			name: "a skipped question records a dismissal", kind: "user_input",
			asked: true, outcome: "answered", selected: marotte.UserInputSkippedAnswer,
			want: &marotte.ToolInteraction{Type: "user_input", Outcome: "dismissed"},
		},
		{
			name: "a question closed unanswered records a dismissal", kind: "user_input",
			asked: true, outcome: "answered", selected: marotte.UserInputUnansweredAnswer,
			want: &marotte.ToolInteraction{Type: "user_input", Outcome: "dismissed"},
		},
		{
			name: "a cancelled ask records nothing", kind: "tool_approval",
			options: approvalOptions, asked: true, outcome: "cancelled",
		},
		{
			name: "a rule-decided ask records nothing", kind: "tool_approval",
			options: approvalOptions, asked: true, outcome: "rule_decided",
		},
		{
			name:    "an answer to an ask the turn never saw records nothing",
			outcome: "selected", selected: "always",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			turn, rec := open(t)
			rec.seal(turn.ToolCall(ctx, "", &marotte.EntryToolCall{ID: "c1"}))
			if tt.asked {
				turn.NoteAsk("c1", tt.kind, tt.options)
			}
			turn.NoteAnswer("c1", tt.outcome, tt.selected)
			rec.seal(turn.ToolResult(ctx, "", "c1", &marotte.EntryToolResult{Status: marotte.ToolCompleted}))

			got := resultInteraction(t, rec, 1)
			if (got == nil) != (tt.want == nil) || (got != nil && *got != *tt.want) {
				t.Errorf("tool_result.interaction = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// A call the turn closed before it settled still records the answer it got: an
// approved command that was then cut short was approved.
func TestAbortedResultCarriesTheAnswer(t *testing.T) {
	ctx := t.Context()
	turn, rec := open(t)
	rec.seal(turn.ToolCall(ctx, "", &marotte.EntryToolCall{ID: "c1"}))
	turn.NoteAsk("c1", "tool_approval", approvalOptions)
	turn.NoteAnswer("c1", "selected", "reject")
	rec.seal(turn.Close(ctx, marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCancelled}))

	want := marotte.ToolInteraction{Type: "tool_approval", Outcome: "selected", Choice: "reject_once"}
	if got := resultInteraction(t, rec, 1); got == nil || *got != want {
		t.Errorf("aborted tool_result.interaction = %+v, want %+v", got, want)
	}
}

// The turn_close carries every completion frame's facts: request ids,
// recoveries and steering once each.
func TestCloseCarriesTheCompletionFacts(t *testing.T) {
	ctx := t.Context()
	turn, rec := open(t)
	turn.NoteTurnCompletion(&Completion{
		RequestIDs: []string{"r1", "r2"}, Recoveries: []string{"empty"},
	})
	turn.NoteTurnCompletion(&Completion{
		RequestIDs: []string{"r2", "r3", ""}, Recoveries: []string{"empty", "truncation"},
	})
	turn.NoteTurnCompletion(&Completion{})
	turn.NoteSteering([]string{"file:///w/.kiro/steering/a.md", "file:///w/.kiro/steering/a.md"})
	turn.NoteSteering([]string{"file:///w/.kiro/steering/b.md"})
	rec.seal(turn.Close(ctx, marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))

	var footer marotte.EntryTurnClose
	if err := json.Unmarshal(rec.entries[0].Payload, &footer); err != nil {
		t.Fatalf("parse turn_close: %v", err)
	}
	if want := []string{"r1", "r2", "r3"}; !slices.Equal(footer.RequestIDs, want) {
		t.Errorf("request_ids = %v, want %v", footer.RequestIDs, want)
	}
	if want := []string{"empty", "truncation"}; !slices.Equal(footer.Recoveries, want) {
		t.Errorf("recoveries = %v, want %v", footer.Recoveries, want)
	}
	if want := []string{"file:///w/.kiro/steering/a.md", "file:///w/.kiro/steering/b.md"}; !slices.Equal(footer.Steering, want) {
		t.Errorf("steering = %v, want %v", footer.Steering, want)
	}
}

// The newest context breakdown is the turn's: it measures the last request, and a later frame
// carrying none does not clear it.
func TestCloseCarriesTheNewestContextBreakdown(t *testing.T) {
	turn, rec := open(t)
	first := &marotte.ContextBreakdown{TotalChars: 10, Categories: []marotte.ContextCategory{{Key: "history", Chars: 10}}}
	last := &marotte.ContextBreakdown{TotalChars: 30, Categories: []marotte.ContextCategory{{Key: "steering", Chars: 30}}}
	turn.NoteTurnCompletion(&Completion{ContextBreakdown: first})
	turn.NoteTurnCompletion(&Completion{ContextBreakdown: last})
	turn.NoteTurnCompletion(&Completion{RequestIDs: []string{"r9"}})
	rec.seal(turn.Close(t.Context(), marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))

	var footer marotte.EntryTurnClose
	if err := json.Unmarshal(rec.entries[0].Payload, &footer); err != nil {
		t.Fatalf("parse turn_close: %v", err)
	}
	if footer.ContextBreakdown == nil || footer.ContextBreakdown.TotalChars != 30 {
		t.Errorf("context_breakdown = %+v, want the newest (30 chars) kept through a frame carrying none", footer.ContextBreakdown)
	}
}

// The close carries the turn's first wait before output: a later stamp (a steer's continuation)
// does not replace it, and a nil note does not clear it.
func TestCloseCarriesTheFirstFirstOutput(t *testing.T) {
	turn, rec := open(t)
	turn.NoteFirstOutput(nil)
	turn.NoteFirstOutput(&marotte.TurnFirstOutput{TotalMs: 4200, SetupMs: 900, ModelMs: 2800})
	turn.NoteFirstOutput(&marotte.TurnFirstOutput{TotalMs: 99})
	turn.NoteFirstOutput(nil)
	rec.seal(turn.Close(t.Context(), marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))

	var footer marotte.EntryTurnClose
	if err := json.Unmarshal(rec.entries[0].Payload, &footer); err != nil {
		t.Fatalf("parse turn_close: %v", err)
	}
	want := marotte.TurnFirstOutput{TotalMs: 4200, SetupMs: 900, ModelMs: 2800}
	if footer.FirstOutput == nil || *footer.FirstOutput != want {
		t.Errorf("first_output = %+v, want the first stamp %+v", footer.FirstOutput, want)
	}
}

// A turn with no completion facts closes with none, so the footer shows no rows.
func TestCloseWithoutCompletionFactsCarriesNone(t *testing.T) {
	turn, rec := open(t)
	rec.seal(turn.Close(t.Context(), marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))
	var footer marotte.EntryTurnClose
	if err := json.Unmarshal(rec.entries[0].Payload, &footer); err != nil {
		t.Fatalf("parse turn_close: %v", err)
	}
	if footer.ContextBreakdown != nil || footer.FirstOutput != nil || footer.RequestIDs != nil || footer.Recoveries != nil || footer.Steering != nil {
		t.Errorf("an empty turn's footer carries %+v, want no completion facts", footer)
	}
}

// The engine's class reaches the footer only for a broken turn and only when it
// is a class marotte knows; a minified name or a completed turn shows none.
func TestCloseNamesAKnownEngineClassOnABrokenTurn(t *testing.T) {
	tests := []struct {
		name      string
		errorType string
		want      string
		outcome   marotte.TurnOutcome
	}{
		{name: "a known class on a failed turn", errorType: "ModelThrottleError", outcome: marotte.TurnOutcomeFailed, want: "ModelThrottleError"},
		{name: "an unreachable network on a failed turn", errorType: "NetworkUnreachableError", outcome: marotte.TurnOutcomeFailed, want: "NetworkUnreachableError"},
		{name: "an over-long stream line on a failed turn", errorType: "StreamLineTooLongError", outcome: marotte.TurnOutcomeFailed, want: "StreamLineTooLongError"},
		{name: "a missing seat on a failed turn", errorType: "SeatUnavailableError", outcome: marotte.TurnOutcomeFailed, want: "SeatUnavailableError"},
		{name: "a minified class on a failed turn", errorType: "ge", outcome: marotte.TurnOutcomeFailed},
		{name: "a known class on a completed turn", errorType: "ModelThrottleError", outcome: marotte.TurnOutcomeCompleted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			turn, rec := open(t)
			turn.SetEngineError(marotte.EngineError{Message: "boom", ErrorType: tt.errorType})
			rec.seal(turn.Close(t.Context(), marotte.TurnConclusion{Outcome: tt.outcome}))
			var footer marotte.EntryTurnClose
			if err := json.Unmarshal(rec.entries[0].Payload, &footer); err != nil {
				t.Fatalf("parse turn_close: %v", err)
			}
			if footer.EngineErrorClass != tt.want {
				t.Errorf("engine_error_class = %q, want %q", footer.EngineErrorClass, tt.want)
			}
		})
	}
}

// A gateway source reaches a broken turn's footer whatever its class, and never a completed turn's.
func TestCloseNamesAGatewaySourceOnABrokenTurn(t *testing.T) {
	tests := []struct {
		name    string
		source  string
		want    string
		outcome marotte.TurnOutcome
	}{
		{name: "gateway on a failed turn", source: marotte.EngineSourceGateway, outcome: marotte.TurnOutcomeFailed, want: marotte.EngineSourceGateway},
		{name: "gateway on a completed turn", source: marotte.EngineSourceGateway, outcome: marotte.TurnOutcomeCompleted},
		{name: "no source on a failed turn", outcome: marotte.TurnOutcomeFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			turn, rec := open(t)
			turn.SetEngineError(marotte.EngineError{Message: "boom", ErrorType: "ge", Source: tt.source})
			rec.seal(turn.Close(t.Context(), marotte.TurnConclusion{Outcome: tt.outcome}))
			var footer marotte.EntryTurnClose
			if err := json.Unmarshal(rec.entries[0].Payload, &footer); err != nil {
				t.Fatalf("parse turn_close: %v", err)
			}
			if footer.EngineErrorSource != tt.want || footer.EngineErrorClass != "" {
				t.Errorf("engine_error_source = %q, class = %q, want source %q and no class", footer.EngineErrorSource, footer.EngineErrorClass, tt.want)
			}
		})
	}
}

// A long turn's close names its last 32 requests, the ones support asks for, and counts the earlier ones, however
// often a later frame repeats one.
func TestCloseNamesTheLastRequestsAndCountsTheRest(t *testing.T) {
	turn, rec := open(t)
	var ids []string
	for i := range 40 {
		ids = append(ids, "r"+strconv.Itoa(i))
		turn.NoteTurnCompletion(&Completion{RequestIDs: ids})
	}
	rec.seal(turn.Close(t.Context(), marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}))
	var footer marotte.EntryTurnClose
	if err := json.Unmarshal(rec.entries[0].Payload, &footer); err != nil {
		t.Fatalf("parse turn_close: %v", err)
	}
	if want := ids[8:]; !slices.Equal(footer.RequestIDs, want) {
		t.Errorf("request_ids = %v, want the last 32, %v", footer.RequestIDs, want)
	}
	if footer.RequestIDsLeftOut != 8 {
		t.Errorf("request_ids_left_out = %d, want 8", footer.RequestIDsLeftOut)
	}
}
