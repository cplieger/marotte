package marotte

import (
	"encoding/json"
	"slices"
	"testing"
)

// settleNow files e when Settle admits it, as a log whose write landed does.
func settleNow(s *Settlement, e *Entry) bool {
	commit, ok := s.Settle(e)
	if ok {
		commit()
	}
	return ok
}

func settleCall(turn, id string, c EntryToolCall) *Entry {
	raw, _ := json.Marshal(c)
	return &Entry{Kind: EntryKindToolCall, Turn: turn, ID: id, Payload: raw}
}

func settleResult(turn, id string, r EntryToolResult) *Entry {
	raw, _ := json.Marshal(r)
	return &Entry{Kind: EntryKindToolResult, Turn: turn, ID: ToolResultID(id), Payload: raw}
}

func refusedResult() EntryToolResult {
	return EntryToolResult{Status: ToolFailed, Output: "intercepted", HookRefusal: &HookRefusal{Hook: "guard"}}
}

func provisional() EntryToolResult {
	fold := ToolCall{Status: ToolInProgress}
	return ClosedResult(&fold)
}

func TestSettlement_Settle(t *testing.T) {
	type step struct {
		e    *Entry
		want bool
	}
	cases := []struct {
		name  string
		steps []step
	}{
		{"an engine result replaces the close's provisional abort once", []step{
			{settleCall("t1", "a", EntryToolCall{Status: ToolInProgress}), true},
			{settleResult("t1", "a", provisional()), true},
			{settleResult("t1", "a", EntryToolResult{Status: ToolCompleted, Output: "done"}), true},
			{settleResult("t1", "a", refusedResult()), false},
		}},
		{"a refusal after a completion files nothing", []step{
			{settleCall("t1", "a", EntryToolCall{Status: ToolInProgress}), true},
			{settleResult("t1", "a", EntryToolResult{Status: ToolCompleted, TerminalID: "T"}), true},
			{settleResult("t1", "a", refusedResult()), false},
		}},
		{"a completion after a refusal files nothing", []step{
			{settleResult("t1", "a", refusedResult()), true},
			{settleResult("t1", "a", EntryToolResult{Status: ToolCompleted}), false},
		}},
		{"a duplicate create files nothing and the close cannot reopen a final call", []step{
			{settleCall("t1", "a", EntryToolCall{Status: ToolInProgress}), true},
			{settleResult("t1", "a", EntryToolResult{Status: ToolCompleted}), true},
			{settleCall("t1", "a", EntryToolCall{Status: ToolInProgress}), false},
			{settleResult("t1", "a", provisional()), false},
		}},
		{"a close never aborts a create filed settled", []step{
			{settleCall("t1", "h", EntryToolCall{Status: ToolCompleted}), true},
			{settleResult("t1", "h", provisional()), false},
		}},
		{"a second close abort files nothing", []step{
			{settleCall("t1", "a", EntryToolCall{Status: ToolInProgress}), true},
			{settleResult("t1", "a", provisional()), true},
			{settleResult("t1", "a", provisional()), false},
		}},
		{"a reused id in another turn settles on its own", []step{
			{settleCall("t1", "a", EntryToolCall{Status: ToolInProgress}), true},
			{settleResult("t1", "a", EntryToolResult{Status: ToolCompleted}), true},
			{settleCall("t2", "a", EntryToolCall{Status: ToolInProgress}), true},
			{settleResult("t2", "a", EntryToolResult{Status: ToolCompleted}), true},
		}},
		{"a result with no call id files nothing", []step{
			{settleResult("t1", "", EntryToolResult{Status: ToolCompleted}), false},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := NewSettlement()
			for i, st := range tc.steps {
				if got := settleNow(s, st.e); got != st.want {
					t.Errorf("step %d (%s %s): Settle = %v, want %v", i, st.e.Kind, st.e.ID, got, st.want)
				}
			}
		})
	}
}

func TestSettlement_RanClearsTheRefusal(t *testing.T) {
	cases := []struct {
		name  string
		setup func(s *Settlement)
	}{
		{"evidence before any create", func(s *Settlement) { s.NoteRan("t1", "a") }},
		{"a create that carried a terminal", func(s *Settlement) {
			settleNow(s, settleCall("t1", "a", EntryToolCall{Status: ToolInProgress, TerminalID: "T"}))
		}},
		{"evidence carried through the close", func(s *Settlement) {
			settleNow(s, settleCall("t1", "a", EntryToolCall{Status: ToolInProgress}))
			s.NoteRan("t1", "a")
			settleNow(s, settleResult("t1", "a", provisional()))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := NewSettlement()
			tc.setup(s)
			e := settleResult("t1", "a", refusedResult())
			if !settleNow(s, e) {
				t.Fatal("Settle = false, want the result filed")
			}
			var r EntryToolResult
			if err := json.Unmarshal(e.Payload, &r); err != nil {
				t.Fatal(err)
			}
			if r.HookRefusal != nil || r.Output != "intercepted" || r.Status != ToolFailed {
				t.Errorf("filed %+v, want the failed result without its hook refusal", r)
			}
		})
	}
}

func TestSettlement_KeepsTheRefusalOfACallThatNeverRan(t *testing.T) {
	s := NewSettlement()
	s.NoteRan("t0", "a")
	e := settleResult("t1", "a", refusedResult())
	settleNow(s, e)
	var r EntryToolResult
	_ = json.Unmarshal(e.Payload, &r)
	if r.HookRefusal == nil {
		t.Error("hook_refusal cleared by another turn's evidence")
	}
}

func TestSettlement_Owner(t *testing.T) {
	s := NewSettlement()
	settleNow(s, settleCall("t1", "a", EntryToolCall{Status: ToolInProgress}))
	settleNow(s, settleResult("t1", "a", provisional()))
	settleNow(s, settleCall("t2", "a", EntryToolCall{Status: ToolInProgress}))
	s.NoteRan("t3", "b")
	settleNow(s, settleCall("t1", "c", EntryToolCall{Status: ToolInProgress}))
	settleNow(s, settleResult("t1", "c", provisional()))
	settleNow(s, settleCall("t2", "c", EntryToolCall{Status: ToolInProgress}))
	settleNow(s, settleResult("t2", "c", EntryToolResult{Status: ToolCompleted}))
	cases := []struct {
		name      string
		id        string
		turns     []string
		want      string
		final, ok bool
	}{
		{"a newer open reuse shadows an older abort", "a", []string{"t1", "t2"}, "t2", false, true},
		{"the abort once the reuse's turn is gone", "a", []string{"t1"}, "t1", false, true},
		{"evidence alone names its turn", "b", []string{"t1", "t3"}, "t3", false, true},
		{"a newer final reuse shadows an older abort", "c", []string{"t1", "t2"}, "t2", true, true},
		{"an unknown call", "e", []string{"t1"}, "", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, final, ok := s.Owner(tc.id, tc.turns)
			if got != tc.want || final != tc.final || ok != tc.ok {
				t.Errorf("Owner(%q) = %q, %v, %v, want %q, %v, %v", tc.id, got, final, ok, tc.want, tc.final, tc.ok)
			}
		})
	}
}

func TestSettlement_ToolRanFilesOnceAndRebuildsRan(t *testing.T) {
	ran := &Entry{Kind: EntryKindToolRan, Turn: "t1", ID: ToolRanID("a"), Payload: json.RawMessage(`{"terminal_id":"T"}`)}
	s := NewSettlement()
	settleNow(s, settleCall("t1", "a", EntryToolCall{Status: ToolInProgress}))
	if !settleNow(s, ran) {
		t.Fatal("Settle refused a first tool_ran")
	}
	if settleNow(s, ran) {
		t.Error("Settle filed a second tool_ran for the call")
	}
	if !s.Ran("t1", "a") {
		t.Error("Ran = false after a filed tool_ran")
	}
	settleNow(s, settleResult("t1", "a", EntryToolResult{Status: ToolCompleted}))
	if settleNow(s, &Entry{Kind: EntryKindToolRan, Turn: "t1", ID: ToolRanID("b")}); !s.Ran("t1", "b") {
		t.Error("a tool_ran before any create was not recorded")
	}
	final := NewSettlement()
	settleNow(final, settleCall("t1", "a", EntryToolCall{Status: ToolInProgress}))
	settleNow(final, settleResult("t1", "a", EntryToolResult{Status: ToolCompleted}))
	if settleNow(final, ran) {
		t.Error("Settle filed a tool_ran for a call already final")
	}
}

func TestSettlement_AnUncommittedVerdictRecordsNothing(t *testing.T) {
	s := NewSettlement()
	if _, ok := s.Settle(settleCall("t1", "a", EntryToolCall{Status: ToolInProgress})); !ok {
		t.Fatal("Settle refused a first create")
	}
	if s.Holds("t1", "a") || len(s.Open("t1")) != 0 {
		t.Error("a create whose write never landed is recorded")
	}
	if !settleNow(s, settleCall("t1", "a", EntryToolCall{Status: ToolInProgress})) {
		t.Error("the retried create is refused")
	}
}

func TestSettlement_Open(t *testing.T) {
	s := NewSettlement()
	for _, id := range []string{"a", "b", "c"} {
		settleNow(s, settleCall("t1", id, EntryToolCall{Status: ToolInProgress}))
	}
	settleNow(s, settleCall("t1", "h", EntryToolCall{Status: ToolCompleted}))
	settleNow(s, settleResult("t1", "b", EntryToolResult{Status: ToolCompleted}))
	if got := s.Open("t1"); !slices.Equal(got, []string{"a", "c"}) {
		t.Errorf("Open = %v, want [a c]", got)
	}
}

func TestClosedResult(t *testing.T) {
	t.Run("an in-flight call is aborted and provisional", func(t *testing.T) {
		r := ClosedResult(&ToolCall{Title: "Run", Kind: ToolKindExecute, Status: ToolInProgress})
		if r.Status != ToolAborted || !r.Provisional || r.Title != "Run" || r.Kind != ToolKindExecute {
			t.Errorf("ClosedResult = %+v", r)
		}
	})
	t.Run("a job's call is sealed completed and final", func(t *testing.T) {
		r := ClosedResult(&ToolCall{Status: ToolInProgress, Output: "out", Job: &BackgroundJob{ID: "j"}})
		if r.Status != ToolCompleted || r.Provisional || r.Output != "out" {
			t.Errorf("ClosedResult = %+v", r)
		}
	})
}

func TestInterceptFits(t *testing.T) {
	cases := []struct {
		name, named, toolID, toolName string
		kind                          ToolKind
		want                          bool
	}{
		{"the engine's tool id decides over a shell kind", "execute_powershell", "execute_bash", "", ToolKindExecute, false},
		{"the engine's own tool", "execute_bash", "execute_bash", "", ToolKindExecute, true},
		{"the transcript's tool name", "run_workflow", "", "run_workflow", ToolKindOther, true},
		{"an edit intercept on a workflow card", "str_replace", "", "run_workflow", ToolKindOther, false},
		{"a shell intercept on a command of unknown tool", "execute_bash", "", "", ToolKindExecute, true},
		{"an edit intercept on a command of unknown tool", "str_replace", "", "", ToolKindExecute, false},
		{"a call of unknown tool and kind", "str_replace", "", "", ToolKindOther, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := InterceptFits(c.named, c.toolID, c.toolName, c.kind); got != c.want {
				t.Errorf("InterceptFits(%q, %q, %q, %q) = %v, want %v", c.named, c.toolID, c.toolName, c.kind, got, c.want)
			}
		})
	}
}

// A refusal whose intercept names another tool than an open call's create keeps its status and output and loses the
// refusal.
func TestSettlement_ARefusalNamingAnotherToolIsNone(t *testing.T) {
	s := NewSettlement()
	settleNow(s, settleCall("t1", "a", EntryToolCall{Status: ToolInProgress, ToolName: "run_workflow", Kind: ToolKindOther}))
	e := settleResult("t1", "a", EntryToolResult{
		Status: ToolFailed, Output: "Tool \"str_replace\" was intercepted by PreToolUse hooks before execution.\nx",
		HookRefusal: &HookRefusal{Hook: "g"},
	})
	if !settleNow(s, e) {
		t.Fatal("Settle refused the engine result")
	}
	var r EntryToolResult
	_ = json.Unmarshal(e.Payload, &r)
	if r.HookRefusal != nil || r.Status != ToolFailed {
		t.Errorf("filed %+v, want the failure with no refusal", r)
	}
}

// A closed call's late failed intercept naming another tool than its create is another call's refusal: the close's
// abort stands; one naming the call's own tool replaces it, and so does a result that completed or ran whatever
// intercept text its output quotes.
func TestSettlement_AnotherToolsInterceptKeepsTheAbort(t *testing.T) {
	intercept := func(tool string) string {
		return "Tool \"" + tool + "\" was intercepted by PreToolUse hooks before execution.\n\n" +
			interceptPreamble + "\n\nguard: blocked [rule] no" + interceptFooter
	}
	for _, c := range []struct {
		name   string
		result EntryToolResult
		ran    bool
		want   bool
	}{
		{
			name:   "another tool",
			result: EntryToolResult{Status: ToolFailed, Output: intercept("str_replace")},
		},
		{
			name:   "the call's own tool",
			result: EntryToolResult{Status: ToolFailed, Output: intercept("execute_bash")},
			want:   true,
		},
		{
			name: "a failure quoting another tool's intercept header with no envelope",
			result: EntryToolResult{
				Status: ToolFailed, Output: "Tool \"str_replace\" was intercepted by PreToolUse hooks before execution.\nx",
			},
			want: true,
		},
		{
			name:   "a run that failed quoting another tool's intercept, terminal on the result",
			result: EntryToolResult{Status: ToolFailed, TerminalID: "term-1", Output: intercept("str_replace")},
			want:   true,
		},
		{
			name:   "a failed result quoting another tool's intercept, evidence filed earlier",
			result: EntryToolResult{Status: ToolFailed, Output: intercept("str_replace")},
			ran:    true,
			want:   true,
		},
		{
			name:   "a completion with no terminal quoting another tool's intercept",
			result: EntryToolResult{Status: ToolCompleted, Output: intercept("str_replace")},
			want:   true,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := NewSettlement()
			settleNow(s, settleCall("t1", "a", EntryToolCall{Status: ToolInProgress, ToolID: "execute_bash", Kind: ToolKindExecute}))
			if c.ran {
				s.NoteRan("t1", "a")
			}
			settleNow(s, settleResult("t1", "a", provisional()))
			if got := settleNow(s, settleResult("t1", "a", c.result)); got != c.want {
				t.Errorf("Settle filed the late intercept = %v, want %v", got, c.want)
			}
		})
	}
}

// A late engine result that omits the card fields keeps the ones its close's abort carried from the fold; fields the
// result states win.
func TestSettlement_ALateResultKeepsTheAbortsCardFields(t *testing.T) {
	s := NewSettlement()
	settleNow(s, settleCall("t1", "a", EntryToolCall{Status: ToolPending, Input: json.RawMessage(`{"command":"go"}`)}))
	settleNow(s, settleResult("t1", "a", closedResultWithInput()))
	e := settleResult("t1", "a", EntryToolResult{Status: ToolCompleted, Output: "ok", Kind: ToolKindRead})
	if !settleNow(s, e) {
		t.Fatal("Settle refused the engine result")
	}
	var r EntryToolResult
	if err := json.Unmarshal(e.Payload, &r); err != nil {
		t.Fatal(err)
	}
	if string(r.Input) != `{"command":"go test ./..."}` || r.Title != "Run Command" {
		t.Errorf("result input %s title %q, want the abort's full command and title", r.Input, r.Title)
	}
	if r.Kind != ToolKindRead || r.Status != ToolCompleted || r.Output != "ok" {
		t.Errorf("result %+v, want its own kind, status and output", r)
	}
}

// closedResultWithInput is a close's abort for a fold whose progress revised the input.
func closedResultWithInput() EntryToolResult {
	r := ClosedResult(&ToolCall{Title: "Run Command", Kind: ToolKindExecute})
	r.Input = json.RawMessage(`{"command":"go test ./..."}`)
	return r
}
