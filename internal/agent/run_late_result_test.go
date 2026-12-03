package agent

import (
	"context"
	"encoding/json"
	"reflect"
	"sync"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/workflow"
)

type frameLog struct {
	mu     sync.Mutex
	events []marotte.ServerEvent
}

func (f *frameLog) Broadcast(_ context.Context, evt marotte.ServerEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, evt)
}

// appendedResults is every tool_result the frames carried as entry_appended.
func (f *frameLog) appendedResults(t *testing.T) []marotte.EntryToolResult {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []marotte.EntryToolResult
	for _, evt := range f.events {
		p, ok := evt.Payload.(marotte.EntryAppendedPayload)
		if !ok || p.Entry.Kind != marotte.EntryKindToolResult {
			continue
		}
		var r marotte.EntryToolResult
		if err := json.Unmarshal(p.Entry.Payload, &r); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// A step's result KAS sends after its turn closed is announced titled from the call the close aborted, as a
// reload of the run log titles it.
func TestRunAppendAfterClosed_TitlesALateResultFromItsCall(t *testing.T) {
	t.Parallel()
	step := workflow.PathKey([]string{"wf1", "build"})
	tests := []struct {
		name       string
		call       marotte.EntryToolCall
		res        marotte.EntryToolResult
		wantTitle  string
		wantLoaded []marotte.LoadedResource
	}{
		{
			name: "a placeholder shell call whose command only the result holds",
			call: marotte.EntryToolCall{ID: "call-1", Title: "Run Command", Kind: marotte.ToolKindExecute, Input: json.RawMessage(`{}`)},
			res: marotte.EntryToolResult{
				Title: "Run Command", Kind: marotte.ToolKindExecute, Status: marotte.ToolCompleted,
				Input: json.RawMessage(`{"command":"go vet ./..."}`),
			},
			wantTitle: "go vet ./...",
		},
		{
			name: "a load call whose tool name only the call holds",
			call: marotte.EntryToolCall{
				ID: "call-1", Title: "Tool Load", Kind: marotte.ToolKindOther, ToolName: "tool_load",
				Input: json.RawMessage(`{"id":"skill::land"}`),
			},
			res:        marotte.EntryToolResult{Title: "Tool Load", Kind: marotte.ToolKindOther, Status: marotte.ToolCompleted},
			wantTitle:  "Loaded skill: land",
			wantLoaded: []marotte.LoadedResource{{ID: "skill::land", Type: marotte.LoadedSkill, Name: "land"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRunLog(t.TempDir())
			turn, _, err := r.open(t.Context(), &translate.RunStep{RunID: "wf1", NodePath: step}, "c-1")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := turn.ToolCall(t.Context(), "", &tt.call); err != nil {
				t.Fatal(err)
			}
			if _, _, err := r.closeNode(t.Context(), "wf1", step, "cancelled", "", nil); err != nil {
				t.Fatal(err)
			}
			frames := &frameLog{}
			rs := &Runs{log: r, bus: frames}
			late := marotte.Entry{Kind: marotte.EntryKindToolResult, ID: marotte.ToolResultID("call-1")}
			raw, err := json.Marshal(tt.res)
			if err != nil {
				t.Fatal(err)
			}
			late.Payload = raw

			if err := rs.RunAppendAfterClosed(t.Context(), "wf1", step, &late); err != nil {
				t.Fatal(err)
			}

			got := frames.appendedResults(t)
			if len(got) != 1 {
				t.Fatalf("%d tool_result frames, want the late result's one", len(got))
			}
			if got[0].CardTitle != tt.wantTitle || !reflect.DeepEqual(got[0].Loaded, tt.wantLoaded) {
				t.Errorf("late frame card_title %q loaded %+v, want %q %+v", got[0].CardTitle, got[0].Loaded, tt.wantTitle, tt.wantLoaded)
			}
			reloaded := runLogEntries(t, r, "wf1")
			marotte.ServeToolEntries(reloaded, nil)
			last := reloaded[len(reloaded)-1]
			var res marotte.EntryToolResult
			if err := json.Unmarshal(last.Payload, &res); err != nil {
				t.Fatal(err)
			}
			if res.CardTitle != got[0].CardTitle {
				t.Errorf("reloaded late result card_title %q, live %q", res.CardTitle, got[0].CardTitle)
			}
		})
	}
}

// A hook refusal KAS sends after its step turn closed files its call only when the closed turn holds no card for it,
// its result only when the turn did not settle it, and either once however often the frame repeats.
func TestRunAppendRefusalAfterClosed_FilesTheMissingHalfOnce(t *testing.T) {
	t.Parallel()
	step := workflow.PathKey([]string{"wf1", "build"})
	call := marotte.EntryToolCall{ID: "call-1", Title: "Run Workflow", Kind: marotte.ToolKindOther, Status: marotte.ToolFailed}
	res := marotte.EntryToolResult{Status: marotte.ToolFailed, Output: "refused", HookRefusal: &marotte.HookRefusal{Hook: "g [r]"}}
	tests := []struct {
		name string
		// before files the closed turn's own entries for call-1.
		before    func(t *testing.T, r *runLog, step string)
		wantKinds []marotte.EntryKind
	}{
		{
			name:      "a call the closed turn never saw",
			before:    func(*testing.T, *runLog, string) {},
			wantKinds: []marotte.EntryKind{marotte.EntryKindToolCall, marotte.EntryKindToolResult},
		},
		{
			name: "a call the close aborted",
			before: func(t *testing.T, r *runLog, step string) {
				turn := r.turn("wf1", step)
				pending := call
				pending.Status = marotte.ToolPending
				if _, err := turn.ToolCall(t.Context(), "", &pending); err != nil {
					t.Fatal(err)
				}
			},
			wantKinds: []marotte.EntryKind{marotte.EntryKindToolResult},
		},
		{
			name: "a call the turn settled",
			before: func(t *testing.T, r *runLog, step string) {
				turn := r.turn("wf1", step)
				if _, err := turn.RefusedCall(t.Context(), "", &call, &res); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRunLog(t.TempDir())
			if _, _, err := r.open(t.Context(), &translate.RunStep{RunID: "wf1", NodePath: step}, "c-1"); err != nil {
				t.Fatal(err)
			}
			tt.before(t, r, step)
			if _, _, err := r.closeNode(t.Context(), "wf1", step, "cancelled", "", nil); err != nil {
				t.Fatal(err)
			}
			before := len(runLogEntries(t, r, "wf1"))
			rs := &Runs{log: r, bus: &frameLog{}}
			for range 2 {
				ce := marotte.Entry{Kind: marotte.EntryKindToolCall, ID: call.ID}
				re := marotte.Entry{Kind: marotte.EntryKindToolResult, ID: marotte.ToolResultID(call.ID)}
				var err error
				if ce.Payload, err = json.Marshal(call); err != nil {
					t.Fatal(err)
				}
				if re.Payload, err = json.Marshal(res); err != nil {
					t.Fatal(err)
				}
				if err := rs.RunAppendRefusalAfterClosed(t.Context(), "wf1", step, &ce, &re); err != nil {
					t.Fatal(err)
				}
			}
			var kinds []marotte.EntryKind
			for _, e := range runLogEntries(t, r, "wf1")[before:] {
				kinds = append(kinds, e.Kind)
			}
			if !reflect.DeepEqual(kinds, tt.wantKinds) {
				t.Errorf("filed after the close %v, want %v", kinds, tt.wantKinds)
			}
		})
	}
}

// A late hook-refusal frame for a call whose closed card reached a terminal files its result without the refusal: the
// call ran, so no hook refused it.
func TestRunAppendRefusalAfterClosed_ACallThatRanIsNotRefused(t *testing.T) {
	t.Parallel()
	step := workflow.PathKey([]string{"wf1", "build"})
	r := newRunLog(t.TempDir())
	if _, _, err := r.open(t.Context(), &translate.RunStep{RunID: "wf1", NodePath: step}, "c-1"); err != nil {
		t.Fatal(err)
	}
	ran := marotte.EntryToolCall{ID: "call-1", Title: "Run Command", Kind: marotte.ToolKindExecute, Status: marotte.ToolInProgress, TerminalID: "term-1"}
	if _, err := r.turn("wf1", step).ToolCall(t.Context(), "", &ran); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.closeNode(t.Context(), "wf1", step, "cancelled", "", nil); err != nil {
		t.Fatal(err)
	}
	ce := marotte.Entry{Kind: marotte.EntryKindToolCall, ID: ran.ID}
	re := marotte.Entry{Kind: marotte.EntryKindToolResult, ID: marotte.ToolResultID(ran.ID)}
	var err error
	if ce.Payload, err = json.Marshal(ran); err != nil {
		t.Fatal(err)
	}
	refused := marotte.EntryToolResult{Status: marotte.ToolFailed, Output: "refused", HookRefusal: &marotte.HookRefusal{Hook: "g [r]"}}
	if re.Payload, err = json.Marshal(refused); err != nil {
		t.Fatal(err)
	}
	rs := &Runs{log: r, bus: &frameLog{}}
	if err := rs.RunAppendRefusalAfterClosed(t.Context(), "wf1", step, &ce, &re); err != nil {
		t.Fatal(err)
	}
	entries := runLogEntries(t, r, "wf1")
	last := entries[len(entries)-1]
	if last.Kind != marotte.EntryKindToolResult {
		t.Fatalf("last entry is %s, want the late tool_result", last.Kind)
	}
	var got marotte.EntryToolResult
	if err := json.Unmarshal(last.Payload, &got); err != nil {
		t.Fatal(err)
	}
	if got.HookRefusal != nil || got.Output != "refused" {
		t.Errorf("late result refusal %+v output %q, want no refusal and the call's output", got.HookRefusal, got.Output)
	}
}

// A late hook refusal whose result append fails keeps the call it filed, so the repeated frame files only the result.
func TestRunAppendRefusalAfterClosed_AFailedResultAppendFilesTheCallOnce(t *testing.T) {
	t.Parallel()
	step := workflow.PathKey([]string{"wf1", "build"})
	r := newRunLog(t.TempDir())
	if _, _, err := r.open(t.Context(), &translate.RunStep{RunID: "wf1", NodePath: step}, "c-1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.closeNode(t.Context(), "wf1", step, "cancelled", "", nil); err != nil {
		t.Fatal(err)
	}
	before := len(runLogEntries(t, r, "wf1"))
	call := marotte.EntryToolCall{ID: "call-1", Title: "Run Workflow", Kind: marotte.ToolKindOther, Status: marotte.ToolFailed}
	res := marotte.EntryToolResult{Status: marotte.ToolFailed, Output: "refused", HookRefusal: &marotte.HookRefusal{Hook: "g [r]"}}
	rs := &Runs{log: r, bus: &frameLog{}}
	for i := range 2 {
		ce := marotte.Entry{Kind: marotte.EntryKindToolCall, ID: call.ID}
		re := marotte.Entry{Kind: marotte.EntryKindToolResult, ID: marotte.ToolResultID(call.ID)}
		var err error
		if ce.Payload, err = json.Marshal(call); err != nil {
			t.Fatal(err)
		}
		if re.Payload, err = json.Marshal(res); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			// A payload that is not JSON fails the result's write and nothing else.
			re.Payload = json.RawMessage("{")
			if err := rs.RunAppendRefusalAfterClosed(t.Context(), "wf1", step, &ce, &re); err == nil {
				t.Fatal("first append err = nil, want the result's write error")
			}
			continue
		}
		if err := rs.RunAppendRefusalAfterClosed(t.Context(), "wf1", step, &ce, &re); err != nil {
			t.Fatal(err)
		}
	}
	var kinds []marotte.EntryKind
	for _, e := range runLogEntries(t, r, "wf1")[before:] {
		kinds = append(kinds, e.Kind)
	}
	if want := []marotte.EntryKind{marotte.EntryKindToolCall, marotte.EntryKindToolResult}; !reflect.DeepEqual(kinds, want) {
		t.Errorf("filed after the close %v, want %v", kinds, want)
	}
}
