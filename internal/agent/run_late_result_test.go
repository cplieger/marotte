package agent

import (
	"context"
	"encoding/json"
	"reflect"
	"sync"
	"testing"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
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
			r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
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
func TestRunAppendLate_FilesTheMissingHalfOnce(t *testing.T) {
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
			r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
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
				if err := rs.RunAppendLate(t.Context(), "wf1", step, &chat.LateResult{Call: &ce, Result: &re}); err != nil {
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
func TestRunAppendLate_ACallThatRanIsNotRefused(t *testing.T) {
	t.Parallel()
	step := workflow.PathKey([]string{"wf1", "build"})
	r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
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
	if err := rs.RunAppendLate(t.Context(), "wf1", step, &chat.LateResult{Call: &ce, Result: &re}); err != nil {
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
func TestRunAppendLate_AFailedResultAppendFilesTheCallOnce(t *testing.T) {
	t.Parallel()
	step := workflow.PathKey([]string{"wf1", "build"})
	r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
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
			if err := rs.RunAppendLate(t.Context(), "wf1", step, &chat.LateResult{Call: &ce, Result: &re}); err == nil {
				t.Fatal("first append err = nil, want the result's write error")
			}
			continue
		}
		if err := rs.RunAppendLate(t.Context(), "wf1", step, &chat.LateResult{Call: &ce, Result: &re}); err != nil {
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

// lateEntries is a late frame's call and result entries for id.
func lateEntries(t *testing.T, id string, call *marotte.EntryToolCall, res marotte.EntryToolResult) *chat.LateResult {
	t.Helper()
	late := &chat.LateResult{Result: &marotte.Entry{Kind: marotte.EntryKindToolResult, ID: marotte.ToolResultID(id)}}
	setPayload(late.Result, res)
	if call != nil {
		late.Call = &marotte.Entry{Kind: marotte.EntryKindToolCall, ID: id}
		setPayload(late.Call, call)
	}
	return late
}

// resultsOf is every tool_result entry the run log holds for call id, in file order.
func resultsOf(t *testing.T, r *runLog, id string) []marotte.Entry {
	t.Helper()
	var out []marotte.Entry
	for _, e := range runLogEntries(t, r, "wf1") {
		if e.Kind == marotte.EntryKindToolResult && e.ID == marotte.ToolResultID(id) {
			out = append(out, e)
		}
	}
	return out
}

// openStepCall opens the step's turn with call id announced in progress and answers the turn.
func openStepCall(t *testing.T, r *runLog, step, id string) string {
	t.Helper()
	turn, _, err := r.open(t.Context(), &translate.RunStep{RunID: "wf1", NodePath: step}, "c-1")
	if err != nil {
		t.Fatal(err)
	}
	if id != "" {
		pending := marotte.EntryToolCall{ID: id, Title: "Run Command", Kind: marotte.ToolKindExecute, Status: marotte.ToolInProgress}
		if _, err := turn.ToolCall(t.Context(), "", &pending); err != nil {
			t.Fatal(err)
		}
	}
	return turn.ID()
}

func closeLateStep(t *testing.T, r *runLog, step string) {
	t.Helper()
	if _, _, err := r.closeNode(t.Context(), "wf1", step, "cancelled", "", nil); err != nil {
		t.Fatal(err)
	}
}

// After a close aborted a call, the call's first engine result replaces the abort and any later one files nothing,
// in either order of a completion and a refusal.
func TestRunAppendLate_TheFirstEngineResultIsFinal(t *testing.T) {
	t.Parallel()
	refused := marotte.EntryToolResult{Status: marotte.ToolFailed, Output: "refused", HookRefusal: &marotte.HookRefusal{Hook: "g [r]"}}
	completed := marotte.EntryToolResult{Status: marotte.ToolCompleted, Output: "done", TerminalID: "term-1"}
	for _, tt := range []struct {
		name   string
		frames []marotte.EntryToolResult
		want   marotte.ToolStatus
	}{
		{name: "a completion then a refusal", frames: []marotte.EntryToolResult{completed, refused}, want: marotte.ToolCompleted},
		{name: "a refusal then a completion", frames: []marotte.EntryToolResult{refused, completed}, want: marotte.ToolFailed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			step := workflow.PathKey([]string{"wf1", "build"})
			r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
			openStepCall(t, r, step, "call-1")
			closeLateStep(t, r, step)
			rs := &Runs{log: r, bus: &frameLog{}}
			for _, res := range tt.frames {
				if err := rs.RunAppendLate(t.Context(), "wf1", step, lateEntries(t, "call-1", nil, res)); err != nil {
					t.Fatal(err)
				}
			}
			got := resultsOf(t, r, "call-1")
			if len(got) != 2 {
				t.Fatalf("filed %d results, want the close's abort and one engine result", len(got))
			}
			var last marotte.EntryToolResult
			decodePayload(t, got[1], &last)
			if last.Status != tt.want {
				t.Errorf("engine result status = %q, want %q", last.Status, tt.want)
			}
		})
	}
}

// A call a progress frame showed running keeps no refusal from a late intercept after its turn closed.
func TestRunAppendLate_ACallThatRanBeforeTheCloseIsNotRefused(t *testing.T) {
	t.Parallel()
	step := workflow.PathKey([]string{"wf1", "build"})
	r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
	openStepCall(t, r, step, "call-1")
	if _, err := r.turn("wf1", step).NoteRan(t.Context(), "call-1", "T"); err != nil {
		t.Fatal(err)
	}
	closeLateStep(t, r, step)
	refused := marotte.EntryToolResult{Status: marotte.ToolFailed, Output: "refused", HookRefusal: &marotte.HookRefusal{Hook: "g [r]"}}
	rs := &Runs{log: r, bus: &frameLog{}}
	if err := rs.RunAppendLate(t.Context(), "wf1", step, lateEntries(t, "call-1", &marotte.EntryToolCall{ID: "call-1"}, refused)); err != nil {
		t.Fatal(err)
	}
	got := resultsOf(t, r, "call-1")
	if len(got) != 2 {
		t.Fatalf("filed %d results, want the abort and the late result", len(got))
	}
	var last marotte.EntryToolResult
	decodePayload(t, got[1], &last)
	if last.HookRefusal != nil {
		t.Errorf("late result hook_refusal = %+v, want none for a call that ran", last.HookRefusal)
	}
}

// A late result for a call an earlier attempt of the path announced settles that attempt's turn, not the newest one;
// after a restart the path's persisted turns still take it, and its frame opens no new turn.
func TestRunAppendLate_SettlesTheTurnThatHoldsTheCall(t *testing.T) {
	t.Parallel()
	step := workflow.PathKey([]string{"wf1", "build"})
	completed := marotte.EntryToolResult{Status: marotte.ToolCompleted, Output: "done"}
	t.Run("a retried attempt", func(t *testing.T) {
		t.Parallel()
		r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
		first := openStepCall(t, r, step, "call-1")
		closeLateStep(t, r, step)
		openStepCall(t, r, step, "")
		closeLateStep(t, r, step)
		rs := &Runs{log: r, bus: &frameLog{}}
		if err := rs.RunAppendLate(t.Context(), "wf1", step, lateEntries(t, "call-1", nil, completed)); err != nil {
			t.Fatal(err)
		}
		got := resultsOf(t, r, "call-1")
		if len(got) != 2 || got[1].Turn != first {
			t.Fatalf("results %+v, want the late one in the first attempt %q", got, first)
		}
	})
	t.Run("a restart", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		r := newRunLog(testsupport.ChatDB(t, root))
		first := openStepCall(t, r, step, "call-1")
		closeLateStep(t, r, step)
		r = newRunLog(testsupport.ChatDB(t, root))
		rs := &Runs{log: r, bus: &frameLog{}}
		if _, ok := rs.RunFoldTarget(t.Context(), &translate.RunStep{RunID: "wf1", NodePath: step}, "c-1"); ok {
			t.Error("a late frame after a restart opened a new turn for the closed path")
		}
		if err := rs.RunAppendLate(t.Context(), "wf1", step, lateEntries(t, "call-1", nil, completed)); err != nil {
			t.Fatal(err)
		}
		got := resultsOf(t, r, "call-1")
		if len(got) != 2 || got[1].Turn != first {
			t.Fatalf("results %+v, want the late one in the persisted turn %q", got, first)
		}
	})
}

// A step's create-less frame for its own call id finds no owner in another step that holds the same id: step Y's
// execution evidence lands nowhere in step X, whose late refusal keeps its label.
func TestRunAppendLate_AnotherStepsEvidenceLeavesTheCallAlone(t *testing.T) {
	t.Parallel()
	x, y := workflow.PathKey([]string{"wf1", "build"}), workflow.PathKey([]string{"wf1", "test"})
	r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
	openStepCall(t, r, x, "call-1")
	closeLateStep(t, r, x)
	openStepCall(t, r, y, "other")
	if _, _, known := r.turn("wf1", y).CallOwner("call-1"); known {
		t.Error("step Y's frame for call-1 finds an owner in step X")
	}
	if _, err := r.turn("wf1", y).NoteRan(t.Context(), "call-1", "T"); err != nil {
		t.Fatal(err)
	}
	intercept := "Tool \"execute_bash\" was intercepted by PreToolUse hooks before execution.\n\n" +
		"Each <HOOK_INSTRUCTION> block below is a separate request that you must address:\n\n" +
		"g: blocked [r] no\n\nThe tool was NOT executed. Address each hook instruction, then decide whether to proceed " +
		"with the original tool call, modify your approach, or take a different action. If the instructions show an " +
		"ExitCode that is not 0, it means that the hook failed and you should not process with the origin tool call."
	refused := marotte.EntryToolResult{Status: marotte.ToolFailed, Output: intercept, HookRefusal: &marotte.HookRefusal{Hook: "g [r]"}}
	rs := &Runs{log: r, bus: &frameLog{}}
	if err := rs.RunAppendLate(t.Context(), "wf1", x, lateEntries(t, "call-1", nil, refused)); err != nil {
		t.Fatal(err)
	}
	got := resultsOf(t, r, "call-1")
	if len(got) != 2 {
		t.Fatalf("filed %d results, want step X's abort and its late refusal", len(got))
	}
	var last marotte.EntryToolResult
	decodePayload(t, got[1], &last)
	if last.HookRefusal == nil {
		t.Error("step X's refusal lost its label to step Y's evidence")
	}
}
