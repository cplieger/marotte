package chat

import (
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// seedHookChat records one closed turn of calls in the chat's own lane, each with its settled result.
func seedHookChat(t *testing.T, s *Store, id marotte.ChatID, calls []marotte.EntryToolCall, results []marotte.EntryToolResult) {
	t.Helper()
	seedHookTurn(t, s, id, "m-"+string(id), calls, results)
}

// seedHookTurn records one closed turn of calls, opened by prompt promptID.
func seedHookTurn(t *testing.T, s *Store, id marotte.ChatID, promptID string, calls []marotte.EntryToolCall, results []marotte.EntryToolResult) {
	t.Helper()
	opened, err := s.OpenTurn(t.Context(), id, &TurnSpec{
		Source: marotte.TurnOpenNamePrompt,
		Prompt: &marotte.EntryPrompt{ID: promptID, Text: "run the build"},
	}, func(c *marotte.Chat) { c.Name = "Hooks" })
	if err != nil {
		t.Fatalf("OpenTurn: %v", err)
	}
	for i := range calls {
		if err := s.Append(t.Context(), id, entryOf(opened.Turn, "", calls[i].ID, marotte.EntryKindToolCall, calls[i])); err != nil {
			t.Fatalf("Append(%s): %v", calls[i].ID, err)
		}
		res := entryOf(opened.Turn, "", marotte.ToolResultID(calls[i].ID), marotte.EntryKindToolResult, results[i])
		if err := s.Append(t.Context(), id, res); err != nil {
			t.Fatalf("Append(%s result): %v", calls[i].ID, err)
		}
	}
	closeTurn(t, s, id, opened.Turn, marotte.TurnOutcomeCompleted)
}

func guard(id, trigger string) marotte.EntryToolCall {
	return marotte.EntryToolCall{
		ID: id, Title: "Hook fired: Destructive command guard", Kind: marotte.ToolKindHook,
		Status: marotte.ToolCompleted, HookTrigger: trigger,
	}
}

func command(id string) marotte.EntryToolCall {
	return marotte.EntryToolCall{ID: id, Title: "go test ./...", Kind: marotte.ToolKindExecute, Status: marotte.ToolInProgress}
}

func invocation(id string) marotte.EntryToolCall {
	return marotte.EntryToolCall{
		ID: id, Title: "invokeSubAgent", Kind: marotte.ToolKindOther, Status: marotte.ToolInProgress, AgentSubtaskID: "sub-1",
	}
}

func completed() marotte.EntryToolResult {
	return marotte.EntryToolResult{Status: marotte.ToolCompleted}
}

// With hooks.showStatus off, find counts a hook only where the transcript draws it as a row (static-src/hook-fold.ts).
func TestSearch_HookStatusOffSkipsTheHooksTheTranscriptHides(t *testing.T) {
	const q = "?q=Destructive"
	cases := []struct {
		name    string
		calls   []marotte.EntryToolCall
		results []marotte.EntryToolResult
		shown   bool
		want    int
	}{
		{
			name:    "switch on finds a passing guard",
			calls:   []marotte.EntryToolCall{guard("h1", "PreToolUse"), command("c1")},
			results: []marotte.EntryToolResult{completed(), completed()},
			shown:   true, want: 1,
		},
		{
			name:    "switch off skips a passing guard",
			calls:   []marotte.EntryToolCall{guard("h1", "PreToolUse"), command("c1")},
			results: []marotte.EntryToolResult{completed(), completed()},
			want:    0,
		},
		{
			name:    "switch off skips a passing prompt-submit hook",
			calls:   []marotte.EntryToolCall{guard("h1", "UserPromptSubmit")},
			results: []marotte.EntryToolResult{completed()},
			want:    0,
		},
		{
			name:  "switch off skips the guards of a denied command",
			calls: []marotte.EntryToolCall{guard("h1", "PreToolUse"), command("c1")},
			results: []marotte.EntryToolResult{completed(), {
				Status: marotte.ToolFailed, Denial: &marotte.ToolDenial{Resource: "rm -rf /"},
			}},
			want: 0,
		},
		{
			name:    "switch off skips the guards of a failed command",
			calls:   []marotte.EntryToolCall{guard("h1", "PreToolUse"), command("c1")},
			results: []marotte.EntryToolResult{completed(), {Status: marotte.ToolFailed}},
			want:    0,
		},
		{
			name:  "switch off skips the guards of a command aborted after a rejected ask",
			calls: []marotte.EntryToolCall{guard("h1", "PreToolUse"), command("c1")},
			results: []marotte.EntryToolResult{completed(), {
				Status:      marotte.ToolAborted,
				Interaction: &marotte.ToolInteraction{Type: "tool_approval", Outcome: "selected", Choice: "reject_once"},
			}},
			want: 0,
		},
		{
			name:    "switch off skips the guard of a delegate's invocation",
			calls:   []marotte.EntryToolCall{guard("h1", "PreToolUse"), invocation("i1")},
			results: []marotte.EntryToolResult{completed(), completed()},
			want:    0,
		},
		{
			name:    "switch off skips the guard of a failed delegate's invocation",
			calls:   []marotte.EntryToolCall{guard("h1", "PreToolUse"), invocation("i1")},
			results: []marotte.EntryToolResult{completed(), {Status: marotte.ToolFailed}},
			want:    0,
		},
		{
			name:    "switch off skips the after-hook of a failed delegate's invocation",
			calls:   []marotte.EntryToolCall{invocation("i1"), guard("h1", "PostToolUse")},
			results: []marotte.EntryToolResult{{Status: marotte.ToolFailed}, completed()},
			want:    0,
		},
		{
			name:    "switch off skips a failed delegate's guard that belongs to its next call",
			calls:   []marotte.EntryToolCall{invocation("i1"), guard("h1", "PreToolUse")},
			results: []marotte.EntryToolResult{{Status: marotte.ToolFailed}, completed()},
			want:    0,
		},
		{
			name: "switch off skips a failed delegate's own hooks before another call",
			calls: []marotte.EntryToolCall{
				guard("h1", "PreToolUse"), invocation("i1"), guard("h2", "PostToolUse"), command("c2"),
			},
			results: []marotte.EntryToolResult{completed(), {Status: marotte.ToolFailed}, completed(), completed()},
			want:    0,
		},
		{
			name:    "switch off skips a failed command's guard filed before a delegate's card",
			calls:   []marotte.EntryToolCall{command("c1"), guard("h1", "PreToolUse"), invocation("i1")},
			results: []marotte.EntryToolResult{{Status: marotte.ToolFailed}, completed(), completed()},
			want:    0,
		},
		{
			name:    "switch off skips a refused call's permission hook",
			calls:   []marotte.EntryToolCall{command("c1"), guard("h1", "PermissionRequest")},
			results: []marotte.EntryToolResult{{Status: marotte.ToolFailed}, completed()},
			want:    0,
		},
		{
			name:    "switch off skips a failed delegate's permission hook",
			calls:   []marotte.EntryToolCall{invocation("i1"), guard("h1", "PermissionRequest")},
			results: []marotte.EntryToolResult{{Status: marotte.ToolFailed}, completed()},
			want:    0,
		},
		{
			name:    "switch off keeps a hook that printed",
			calls:   []marotte.EntryToolCall{guard("h1", "PostToolUse"), command("c1")},
			results: []marotte.EntryToolResult{{Status: marotte.ToolCompleted, Output: "run the linter next"}, completed()},
			want:    1,
		},
		{
			name:  "switch off keeps a hook whose one printed word the store's bound cut",
			calls: []marotte.EntryToolCall{guard("h1", "PostToolUse"), command("c1")},
			results: []marotte.EntryToolResult{{
				Status: marotte.ToolCompleted, Output: strings.Repeat(" ", 20<<10) + "warning" + strings.Repeat(" ", 20<<10),
			}, completed()},
			want: 1,
		},
		{
			name:    "switch off keeps a failed hook",
			calls:   []marotte.EntryToolCall{guard("h1", "PreToolUse"), command("c1")},
			results: []marotte.EntryToolResult{{Status: marotte.ToolFailed}, completed()},
			want:    1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newTestStore(t)
			shown := tc.shown
			WithHookStatusShown(func() bool { return shown })(s)
			seedHookChat(t, s, "c1", tc.calls, tc.results)
			if got := searchVia(t, s, "c1", q).Matched; int(got) != tc.want {
				t.Errorf("in-chat find matched %d, want %d", got, tc.want)
			}
			wantChats := min(tc.want, 1)
			if got := len(s.searchAll(t.Context(), "Destructive").Matches); got != wantChats {
				t.Errorf("History search found %d chats, want %d", got, wantChats)
			}
		})
	}
}

// TestSearch_HookStatusOffJudgesEachTurnsHookByItsOwnResult pins that a call id reused by a later turn hides only that
// turn's quiet hook: a call id is unique only within its turn.
func TestSearch_HookStatusOffJudgesEachTurnsHookByItsOwnResult(t *testing.T) {
	s, _ := newTestStore(t)
	WithHookStatusShown(func() bool { return false })(s)
	seedHookTurn(t, s, "c1", "m-1", []marotte.EntryToolCall{guard("h1", "PostToolUse")},
		[]marotte.EntryToolResult{{Status: marotte.ToolCompleted, Output: "run the linter next"}})
	seedHookTurn(t, s, "c1", "m-2", []marotte.EntryToolCall{guard("h1", "PostToolUse")}, []marotte.EntryToolResult{completed()})
	if got := searchVia(t, s, "c1", "?q=Destructive").Matched; got != 1 {
		t.Errorf("in-chat find matched %d, want 1: the first turn's hook printed", got)
	}
	if got := len(s.searchAll(t.Context(), "Destructive").Matches); got != 1 {
		t.Errorf("History search found %d chats, want 1", got)
	}
}
