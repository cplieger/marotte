package translate

import (
	"bytes"
	"cmp"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/turnlog"
	"github.com/cplieger/marotte/internal/workflow"
)

// lineRec is a recording lineRecorder so the diff gates are observable.
type lineRec struct {
	lastDiffs []marotte.ToolDiff
	calls     int
	// lastRecency is the eviction key the tracker was handed.
	lastRecency int
}

func (r *lineRec) RecordFromDiffs(_ marotte.ChatID, diffs []marotte.ToolDiff, recency int, _ string) {
	r.calls++
	r.lastDiffs = diffs
	r.lastRecency = recency
}

type lineDeps struct {
	*baseDeps
	rec *lineRec
	// primed is the tool call primeToolCall created: the delta oracle needs the value the
	// deltas fold ONTO, and its tool_call entry frame was cleared from the stream.
	primed marotte.ToolCall
}

func (d *lineDeps) RecordFromDiffs(chatID marotte.ChatID, diffs []marotte.ToolDiff, turn int, kind string) {
	d.rec.RecordFromDiffs(chatID, diffs, turn, kind)
}

type workDirDeps struct {
	*baseDeps
	workDir string
}

func (d *workDirDeps) WorkDir() string { return d.workDir }

// hookTriggerDeps answers HookTrigger from a fixed table by hook id, as the agent's hook list cache would, and keeps
// each operation it was asked about.
type hookTriggerDeps struct {
	*baseDeps
	triggers map[string]string
	asked    []HookOperation
}

func (d *hookTriggerDeps) HookTrigger(op HookOperation) (string, bool) {
	d.asked = append(d.asked, op)
	trigger, ok := d.triggers[op.HookID]
	return trigger, ok
}

var (
	_ lineRecorder = (*lineRec)(nil)
	_ hostDouble   = (*lineDeps)(nil)
	_ hostDouble   = (*workDirDeps)(nil)
	_ hostDouble   = (*hookTriggerDeps)(nil)
)

func newLineCaptureDeps() (*lineDeps, *lineRec, *[]marotte.ServerEvent) {
	base, events := newEventCaptureDeps()
	rec := &lineRec{}
	return &lineDeps{baseDeps: base, rec: rec}, rec, events
}

// primeToolCall registers one in-flight tool call "tc-1" on an event-capturing
// translator, then clears the captured events so the next update is seen in isolation.
func primeToolCall(t *testing.T) (*Translator, *lineRec, *lineDeps, *[]marotte.ServerEvent, marotte.ChatID) {
	t.Helper()
	deps, rec, events := newLineCaptureDeps()
	tr := New(rolesOf(deps))
	chatID := marotte.ChatID("c1")
	tr.HandleToolCall(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "tc-1",
		"title":      "readFile",
		"kind":       "read",
		"status":     "pending",
	}), FrameAttribution{})
	stashCreatedThenClear(t, deps, events)
	rec.calls = 0
	rec.lastDiffs = nil
	rec.lastRecency = 0
	return tr, rec, deps, events, chatID
}

// stashCreatedThenClear records the tool call the create frames built, then empties the
// stream so a following update is observed in isolation.
func stashCreatedThenClear(t *testing.T, deps *lineDeps, events *[]marotte.ServerEvent) {
	t.Helper()
	deps.primed, _ = foldToolCallUpdates(t, marotte.ToolCall{}, events)
	*events = nil
}

// lastToolCallUpdate folds every tool_progress DELTA onto the call its tool_call entry
// carried, then the tool_result's settled value, and returns the whole. While the call is
// open the fold is cross-checked against the turn's in-flight value, so it is not the
// emitter's rules agreeing with themselves.
func lastToolCallUpdate(t *testing.T, deps *lineDeps, events *[]marotte.ServerEvent) (marotte.ToolCall, bool) {
	t.Helper()
	// Seeded from the create primeToolCall consumed; a tool_call entry still in the stream
	// overrides it.
	folded, ok := foldToolCallUpdates(t, deps.primed, events)
	if !ok {
		return marotte.ToolCall{}, false
	}
	folded = drawnCard(t, folded)
	turn := deps.turns.chats["c1"]
	if turn == nil {
		t.Fatalf("chat c1 has no turn, so the tool call %q cannot be checked", folded.ID)
	}
	open, live := turn.OpenCallFor(folded.ID)
	if folded.Status.Terminal() {
		if live {
			t.Fatalf("tool call %q settled on the wire but the turn still holds it open", folded.ID)
		}
		return folded, true
	}
	if !live {
		t.Fatalf("the turn holds no open tool call %q, so the delta stream cannot be checked", folded.ID)
	}
	if !reflect.DeepEqual(folded, open.Call) {
		t.Fatalf("the delta stream reconstructs\n  %+v\nbut the turn holds\n  %+v\n"+
			"— a field the fold changed is missing from the wire", folded, open.Call)
	}
	return folded, true
}

// foldToolCallUpdates replays the stream: the tool_call entry's whole ToolCall, every
// later tool_progress delta for it in order, and the tool_result entry that settled it.
func foldToolCallUpdates(t *testing.T, seed marotte.ToolCall, events *[]marotte.ServerEvent) (marotte.ToolCall, bool) {
	t.Helper()
	out := seed
	sawUpdate := false
	for _, e := range *events {
		switch p := e.Payload.(type) {
		case marotte.EntryAppendedPayload:
			switch p.Entry.Kind {
			case marotte.EntryKindToolCall:
				call := decodePayload[marotte.EntryToolCall](t, &p.Entry)
				out = marotte.ToolCallOfEntry(&call)
				out.CardTitle, out.Loaded = call.CardTitle, call.Loaded
			case marotte.EntryKindToolResult:
				sawUpdate = true
				r := decodePayload[marotte.EntryToolResult](t, &p.Entry)
				applyToolResult(&out, r)
				foldCard(&out, r.CardTitle, r.Loaded)
			default:
			}
		case marotte.ToolProgressPayload:
			sawUpdate = true
			applyToolCallDelta(&out, p)
			foldCard(&out, p.CardTitle, p.Loaded)
		}
	}
	return out, sawUpdate
}

// foldCard is the client's fold of the served card fields: an absent one keeps the card's.
func foldCard(tc *marotte.ToolCall, title string, loaded []marotte.LoadedResource) {
	if title != "" {
		tc.CardTitle = title
	}
	if loaded != nil {
		tc.Loaded = loaded
	}
}

// drawnCard checks that the card title and loaded list the stream delivered are the folded
// call's own, then clears them, since the turn's in-flight value never holds them.
func drawnCard(t *testing.T, tc marotte.ToolCall) marotte.ToolCall {
	t.Helper()
	title, loaded := tc.CardTitle, tc.Loaded
	tc.CardTitle, tc.Loaded = "", nil
	wantTitle, wantLoaded := marotte.ToolCard(&tc)
	if title != wantTitle {
		t.Errorf("the stream draws card_title %q, but the folded call titles %q", title, wantTitle)
	}
	if want := wantLoaded; !reflect.DeepEqual(loaded, want) {
		t.Errorf("the stream draws loaded %+v, but the folded call loaded %+v", loaded, want)
	}
	return tc
}

func decodePayload[T any](t *testing.T, e *marotte.Entry) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(e.Payload, &v); err != nil {
		t.Fatalf("decode %s %q: %v", e.Kind, e.ID, err)
	}
	return v
}

// applyToolResult is the client's settle, in Go: every field is replaced.
func applyToolResult(tc *marotte.ToolCall, r marotte.EntryToolResult) {
	tc.Title = r.Title
	tc.Kind = r.Kind
	tc.Status = r.Status
	tc.Output = r.Output
	tc.TerminalID = r.TerminalID
	tc.WorkflowID = r.WorkflowID
	tc.CreatedSession = r.CreatedSession
	tc.OutputSpans = r.OutputSpans
	tc.Diffs = r.Diffs
	tc.Locations = r.Locations
	tc.DurationMs = r.DurationMs
	tc.Checkpoint = r.Checkpoint
	tc.Disclosed = r.Disclosed
	tc.Denial = r.Denial
	tc.Offload = r.Offload
	tc.CodeIndex = r.CodeIndex
	tc.McpApp = r.McpApp
	tc.Truncated = r.Truncated
	tc.OutputBytes = r.OutputBytes
	tc.HasFull = r.HasFull
	tc.Declined = r.Declined
	tc.ClassifierApproved = r.ClassifierApproved
	tc.ClassifierNote = r.ClassifierNote
	if r.Input != nil {
		tc.Input = r.Input
	}
	tc.DelegateStop = r.DelegateStop
}

// applyToolCallDelta is the client's fold, in Go: the inverse of toolProgress.
// An absent field means unchanged.
func applyToolCallDelta(tc *marotte.ToolCall, d marotte.ToolProgressPayload) {
	tc.ID = d.ToolCallID
	if d.Title != "" {
		tc.Title = d.Title
	}
	if d.Kind != "" {
		tc.Kind = d.Kind
	}
	if d.Status != "" {
		tc.Status = d.Status
	}
	switch {
	case d.OutputReplace:
		tc.Output = d.OutputDelta
	case d.OutputDelta != "":
		tc.Output += d.OutputDelta
	}
	if d.OutputSpans != nil {
		tc.OutputSpans = d.OutputSpans
	}
	if len(d.DiffsAppended) > 0 {
		tc.Diffs = append(tc.Diffs, d.DiffsAppended...)
	}
	if d.Locations != nil {
		tc.Locations = d.Locations
	}
	if d.Input != nil {
		tc.Input = d.Input
	}
	if d.DurationMs != 0 {
		tc.DurationMs = d.DurationMs
	}
	if d.TerminalID != "" {
		tc.TerminalID = d.TerminalID
	}
	if d.AgentSubtaskID != "" {
		tc.AgentSubtaskID = d.AgentSubtaskID
	}
	if d.WorkflowID != "" {
		tc.WorkflowID = d.WorkflowID
	}
	if d.McpApp != nil {
		tc.McpApp = d.McpApp
	}
	if d.McpAppView != nil {
		tc.McpAppView = d.McpAppView
	}
	if d.Checkpoint != nil {
		tc.Checkpoint = d.Checkpoint
	}
	if d.Disclosed != nil {
		tc.Disclosed = d.Disclosed
	}
	if d.Denial != nil {
		tc.Denial = d.Denial
	}
	if d.Offload != nil {
		tc.Offload = d.Offload
	}
	if d.CodeIndex != nil {
		tc.CodeIndex = d.CodeIndex
	}
	if d.Declined {
		tc.Declined = true
	}
	if d.ClassifierApproved {
		tc.ClassifierApproved = true
	}
	if d.ClassifierNote != "" {
		tc.ClassifierNote = d.ClassifierNote
	}
}

func hasWorkingLabel(events *[]marotte.ServerEvent) bool {
	for _, e := range *events {
		if e.Type == marotte.EventWorkingLabel {
			return true
		}
	}
	return false
}

// closedChangedFiles closes the chat's turn and returns the changed-files aggregate
// its turn_close carries, the only read of what the tool calls tracked.
func closedChangedFiles(t *testing.T, deps *baseDeps, chatID marotte.ChatID) map[string]marotte.FileChange {
	t.Helper()
	turn := deps.turns.chats[chatID]
	if turn == nil {
		t.Fatalf("chat %q has no turn to close", chatID)
	}
	if _, err := turn.Close(t.Context(), marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}); err != nil {
		t.Fatalf("Close: %v", err)
	}
	return turnCloseOf(t, deps.chatEntries(chatID)).ChangedFiles
}

// TestHandleToolCall_DiffGate pins that HandleToolCall records line changes only when the
// call carries at least one diff.
func TestHandleToolCall_DiffGate(t *testing.T) {
	t.Run("WithDiffRecordsLineChanges", func(t *testing.T) {
		deps, rec, _ := newLineCaptureDeps()
		tr := New(rolesOf(deps))
		tr.HandleToolCall(t.Context(), marotte.ChatID("c1"), mustJSON(t, map[string]any{
			"toolCallId": "tc-diff",
			"title":      "writeFile",
			"kind":       "edit",
			"status":     "pending",
			"content": []map[string]any{
				{"type": "diff", "path": "x.go", "oldText": "a", "newText": "b"},
			},
		}), FrameAttribution{})
		if rec.calls != 1 {
			t.Errorf("with diff: RecordFromDiffs calls = %d, want 1", rec.calls)
		}
		// A zero recency would file every range under the bucket evicted first.
		first := rec.lastRecency
		if first <= 0 {
			t.Errorf("with diff: RecordFromDiffs recency = %d, want a positive wall-clock stamp", first)
		}
		// A second diffed call never records behind the first: the key is an ordering.
		tr.HandleToolCall(t.Context(), marotte.ChatID("c1"), mustJSON(t, map[string]any{
			"toolCallId": "tc-diff-2",
			"title":      "writeFile",
			"kind":       "edit",
			"status":     "pending",
			"content": []map[string]any{
				{"type": "diff", "path": "y.go", "oldText": "a", "newText": "b"},
			},
		}), FrameAttribution{})
		if rec.lastRecency < first {
			t.Errorf("second diffed call: RecordFromDiffs recency = %d, want at least the first call's %d", rec.lastRecency, first)
		}
	})
	t.Run("WithoutDiffSkipsLineTracker", func(t *testing.T) {
		deps, rec, _ := newLineCaptureDeps()
		tr := New(rolesOf(deps))
		tr.HandleToolCall(t.Context(), marotte.ChatID("c1"), mustJSON(t, map[string]any{
			"toolCallId": "tc-nodiff",
			"title":      "readFile",
			"kind":       "read",
			"status":     "pending",
		}), FrameAttribution{})
		if rec.calls != 0 {
			t.Errorf("without diff: RecordFromDiffs calls = %d, want 0", rec.calls)
		}
	})
}

// TestToolCallUpdate_StatusApplied pins that a non-empty status in an
// update overwrites the in-flight tool call's status.
func TestToolCallUpdate_StatusApplied(t *testing.T) {
	tr, _, deps, events, chatID := primeToolCall(t)
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "tc-1",
		"status":     "completed",
	}), FrameAttribution{})
	tc, ok := lastToolCallUpdate(t, deps, events)
	if !ok {
		t.Fatal("no tool_progress or tool_result frame emitted")
	}
	if tc.Status != marotte.ToolCompleted {
		t.Errorf("ToolCall.Status = %q, want %q (non-empty status must be applied)", tc.Status, marotte.ToolCompleted)
	}
}

// TestToolCallUpdate_TerminalStatusEmitsWorkingLabel pins that a terminal status
// broadcasts a working_label (Thinking) event.
func TestToolCallUpdate_TerminalStatusEmitsWorkingLabel(t *testing.T) {
	tests := []struct {
		name   string
		status string
	}{
		{name: "Completed", status: "completed"},
		{name: "Failed", status: "failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, _, _, events, chatID := primeToolCall(t)
			tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
				"toolCallId": "tc-1",
				"status":     tt.status,
			}), FrameAttribution{})
			if !hasWorkingLabel(events) {
				t.Errorf("status=%q: no working_label event emitted, want one (terminal status must emit it)", tt.status)
			}
		})
	}
}

// TestToolCallUpdate_OutputAppendedWhenContentPresent pins that update content text is
// sanitized, newline-terminated and appended to Output.
func TestToolCallUpdate_OutputAppendedWhenContentPresent(t *testing.T) {
	tr, _, deps, events, chatID := primeToolCall(t)
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "tc-1",
		"status":     "in_progress",
		"content": []map[string]any{
			{"type": "content", "content": map[string]any{"text": "hello"}},
		},
	}), FrameAttribution{})
	tc, ok := lastToolCallUpdate(t, deps, events)
	if !ok {
		t.Fatal("no tool_progress or tool_result frame emitted")
	}
	if tc.Output != "hello\n" {
		t.Errorf("ToolCall.Output = %q, want %q (output must be appended when content present)", tc.Output, "hello\n")
	}
}

// TestToolCallUpdate_LocationsGate pins that Locations are replaced only by a non-empty list.
func TestToolCallUpdate_LocationsGate(t *testing.T) {
	t.Run("LocationsSetWhenPresent", func(t *testing.T) {
		tr, _, deps, events, chatID := primeToolCall(t)
		tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
			"toolCallId": "tc-1",
			"status":     "in_progress",
			"locations":  []map[string]any{{"path": "f.go", "line": 5}},
		}), FrameAttribution{})
		tc, ok := lastToolCallUpdate(t, deps, events)
		if !ok {
			t.Fatal("no tool_progress or tool_result frame emitted")
		}
		if len(tc.Locations) != 1 || tc.Locations[0].Path != "f.go" {
			t.Errorf("ToolCall.Locations = %+v, want one location path=f.go", tc.Locations)
		}
	})
	t.Run("EmptyLocationsNotAssigned", func(t *testing.T) {
		tr, _, deps, events, chatID := primeToolCall(t)
		tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
			"toolCallId": "tc-1",
			"status":     "in_progress",
			"locations":  []map[string]any{}, // decodes to a non-nil empty slice
		}), FrameAttribution{})
		tc, ok := lastToolCallUpdate(t, deps, events)
		if !ok {
			t.Fatal("no tool_progress or tool_result frame emitted")
		}
		if tc.Locations != nil {
			t.Errorf("ToolCall.Locations = %+v (len %d), want nil (empty locations must not be assigned)", tc.Locations, len(tc.Locations))
		}
	})
}

// TestToolCallUpdate_NoDiffSkipsLineTracker pins that an update carrying
// no diffs does not invoke the LineTracker.
func TestToolCallUpdate_NoDiffSkipsLineTracker(t *testing.T) {
	tr, rec, deps, events, chatID := primeToolCall(t)
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "tc-1",
		"status":     "in_progress",
	}), FrameAttribution{})
	if _, ok := lastToolCallUpdate(t, deps, events); !ok {
		t.Fatal("no tool_progress or tool_result frame emitted")
	}
	if rec.calls != 0 {
		t.Errorf("update without diffs: RecordFromDiffs calls = %d, want 0", rec.calls)
	}
}

// TestToolCallUpdate_DiffPresentRecordsAndAppends pins the ledger gate: a diff lands on the
// card unless the tool failed, and only a `completed` tool feeds the changed-file aggregate and tracker.
func TestToolCallUpdate_DiffPresentRecordsAndAppends(t *testing.T) {
	t.Run("InProgressAppendsWithoutRecording", func(t *testing.T) {
		tr, rec, deps, _, chatID := primeToolCall(t)
		tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
			"toolCallId": "tc-1",
			"status":     "in_progress",
			"content": []map[string]any{
				{"type": "diff", "path": "a.go", "oldText": "x", "newText": "y\n"},
			},
		}), FrameAttribution{})
		open, ok := deps.turns.chats[chatID].OpenCallFor("tc-1")
		if !ok {
			t.Fatal("in_progress: the turn no longer holds tc-1 open; a non-terminal update must not settle the call")
		}
		if got := len(open.Call.Diffs); got != 1 {
			t.Fatalf("in_progress: open call Diffs len = %d, want 1 (diff must be appended when present)", got)
		}
		if got := open.Call.Diffs[0].Path; got != "a.go" {
			t.Errorf("in_progress: Diffs[0].Path = %q, want %q", got, "a.go")
		}
		if rec.calls != 0 {
			t.Errorf("in_progress: RecordFromDiffs calls = %d, want 0 (only a completed tool changed a file)", rec.calls)
		}
		if _, ok := closedChangedFiles(t, deps.baseDeps, chatID)["a.go"]; ok {
			t.Error("in_progress: ChangedFiles[a.go] present, want absent (nothing has reached disk yet)")
		}
	})
	t.Run("CompletedRecordsOnce", func(t *testing.T) {
		tr, rec, deps, _, chatID := primeToolCall(t)
		tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
			"toolCallId": "tc-1",
			"status":     "completed",
			"content": []map[string]any{
				{"type": "diff", "path": "a.go", "oldText": "x\n", "newText": "y\n"},
			},
		}), FrameAttribution{})
		results := toolResultsOf(t, deps.chatEntries(chatID))
		if len(results) != 1 {
			t.Fatalf("completed: tool_result entries = %d, want 1 (a terminal update settles the call)", len(results))
		}
		if got := len(results[0].Diffs); got != 1 {
			t.Fatalf("completed: tool_result Diffs len = %d, want 1", got)
		}
		if rec.calls != 1 {
			t.Errorf("completed: RecordFromDiffs calls = %d, want 1 (must record when the tool succeeded)", rec.calls)
		}
		if got := len(rec.lastDiffs); got != 1 {
			t.Errorf("completed: RecordFromDiffs received %d diffs, want 1", got)
		}
		fc, ok := closedChangedFiles(t, deps.baseDeps, chatID)["a.go"]
		if !ok {
			t.Fatal("completed: ChangedFiles[a.go] missing; the diff was not tracked")
		}
		if fc.LinesAdded != 1 {
			t.Errorf("completed: LinesAdded = %d, want 1 (counted once, not once per frame)", fc.LinesAdded)
		}
	})
	t.Run("FailedDoesNotEnterTheLedger", func(t *testing.T) {
		// The write tool's catch emits a diff with a real path and the intended text, so a failed
		// write must not claim a change; the card draws the attempt from the call's input.
		tr, rec, deps, _, chatID := primeToolCall(t)
		tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
			"toolCallId": "tc-1",
			"status":     "failed",
			"content": []map[string]any{
				{"type": "diff", "path": "locked.go", "oldText": "", "newText": "package x\n"},
			},
		}), FrameAttribution{})
		results := toolResultsOf(t, deps.chatEntries(chatID))
		if len(results) != 1 {
			t.Fatalf("failed: tool_result entries = %d, want 1 (a terminal update settles the call)", len(results))
		}
		if got := len(results[0].Diffs); got != 0 {
			t.Errorf("failed: tool_result Diffs len = %d, want 0", got)
		}
		if rec.calls != 0 {
			t.Errorf("failed: RecordFromDiffs calls = %d, want 0", rec.calls)
		}
		if _, ok := closedChangedFiles(t, deps.baseDeps, chatID)["locked.go"]; ok {
			t.Error("failed: ChangedFiles[locked.go] present, want absent (the write failed)")
		}
	})
}

// TestRelPath pins relPath's workspace-root stripping: inside paths become relative slash
// paths; an empty workdir or an escaping path returns the input unchanged.
func TestRelPath(t *testing.T) {
	tests := []struct {
		name    string
		workDir string
		abs     string
		want    string
	}{
		{name: "StripsRootPrefix", workDir: "/work", abs: "/work/sub/file.go", want: "sub/file.go"},
		{name: "OutsideWorkDirReturnsAbs", workDir: "/work", abs: "/elsewhere/x.go", want: "/elsewhere/x.go"},
		{name: "EmptyWorkDirReturnsAbs", workDir: "", abs: "/a/b.go", want: "/a/b.go"},
		// A first component that merely BEGINS with two dots is a name, not a traversal.
		{name: "DotDotPrefixedDirIsRelative", workDir: "/work", abs: "/work/..drafts/x.go", want: "..drafts/x.go"},
		{name: "ParentEscapeReturnsAbs", workDir: "/work", abs: "/x.go", want: "/x.go"},
		// filepath.Clean turns "file:///work/x.go" into the relative "file:/work/x.go", which
		// makes filepath.Rel error and leaks the raw URI.
		{name: "FileURIBecomesRelative", workDir: "/work", abs: "file:///work/sub/file.go", want: "sub/file.go"},
		{name: "FileURIIsPercentDecoded", workDir: "/work", abs: "file:///work/hello%20world.sh", want: "hello world.sh"},
		// Normalising FIRST keeps the outside branch from returning the URI spelling.
		{name: "FileURIOutsideWorkDirIsStillAPath", workDir: "/work", abs: "file:///elsewhere/x.go", want: "/elsewhere/x.go"},
		{name: "FileURIWithEmptyWorkDirIsStillAPath", workDir: "", abs: "file:///a/b.go", want: "/a/b.go"},
		{name: "LocalhostAuthorityIsAccepted", workDir: "/work", abs: "file://localhost/work/x.go", want: "x.go"},
		// A remote authority names a file this process cannot open, so it is left alone.
		{name: "RemoteAuthorityIsLeftAlone", workDir: "/work", abs: "file://host/share/x.go", want: "file://host/share/x.go"},
		{name: "NonFileSchemeIsLeftAlone", workDir: "/work", abs: "https://example.com/x.go", want: "https://example.com/x.go"},
		// "://" trips the cheap gate but parses to no scheme; Clean collapses the slashes.
		{name: "PathContainingSchemeSeparator", workDir: "/work", abs: "/work/weird:///name.go", want: "weird:/name.go"},
		// An unparseable reference is returned as-is rather than mangled.
		{name: "MalformedURIIsLeftAlone", workDir: "/work", abs: "file://%zz/x.go", want: "file://%zz/x.go"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps := &workDirDeps{baseDeps: newBaseDeps(), workDir: tt.workDir}
			tr := New(rolesOf(deps))
			if got := tr.relPath(tt.abs); got != tt.want {
				t.Errorf("relPath(%q) [workDir=%q] = %q, want %q", tt.abs, tt.workDir, got, tt.want)
			}
		})
	}
}

// TestHandleToolCall_IsNewFileFlag pins that a call counts as a new-file creation only when
// it is BOTH an edit kind AND pending.
func TestHandleToolCall_IsNewFileFlag(t *testing.T) {
	t.Run("PendingEditMarksNewFile", func(t *testing.T) {
		deps, _, _ := newLineCaptureDeps()
		tr := New(rolesOf(deps))
		chatID := marotte.ChatID("c1")
		tr.HandleToolCall(t.Context(), chatID, mustJSON(t, map[string]any{
			"toolCallId": "tc-new",
			"title":      "writeFile",
			"kind":       "edit",
			"status":     "pending",
			"content": []map[string]any{
				{"type": "diff", "path": "new.go", "oldText": "", "newText": "package x\n"},
			},
		}), FrameAttribution{})
		fc, ok := closedChangedFiles(t, deps.baseDeps, chatID)["new.go"]
		if !ok {
			t.Fatal("ChangedFiles[new.go] missing; the diff was not tracked")
		}
		if !fc.IsNewFile {
			t.Errorf("IsNewFile = false, want true (a pending edit must be marked a new-file creation)")
		}
	})
	t.Run("CompletedEditIsNotNewFile", func(t *testing.T) {
		deps, _, _ := newLineCaptureDeps()
		tr := New(rolesOf(deps))
		chatID := marotte.ChatID("c2")
		tr.HandleToolCall(t.Context(), chatID, mustJSON(t, map[string]any{
			"toolCallId": "tc-existing",
			"title":      "writeFile",
			"kind":       "edit",
			"status":     "completed",
			"content": []map[string]any{
				{"type": "diff", "path": "existing.go", "oldText": "a\n", "newText": "b\n"},
			},
		}), FrameAttribution{})
		fc, ok := closedChangedFiles(t, deps.baseDeps, chatID)["existing.go"]
		if !ok {
			t.Fatal("ChangedFiles[existing.go] missing; the diff was not tracked")
		}
		if fc.IsNewFile {
			t.Errorf("IsNewFile = true, want false (a completed edit is not a new-file creation)")
		}
	})
}

// TestToolCallUpdate_CheckpointFromWire drives two real kiro-cli shapes through the JSON
// decode, pinning the `_meta.kiro.checkpoint` nesting: a misplaced tag fails silently as
// "Rewind shows no diff". KAS sends NO `original` for a file it just created.
func TestToolCallUpdate_CheckpointFromWire(t *testing.T) {
	const (
		origURI = "kiro-snapshot-v2://sess_51d58124:5c1bae6d/?originalPath%3Dexisting.txt"
		modURI  = "kiro-snapshot-v2://sess_51d58124:952e8e1f/?originalPath%3Dexisting.txt"
		local   = "file:///tmp/ws/existing.txt"
	)
	tests := []struct {
		name       string
		checkpoint map[string]any
		want       marotte.ToolCheckpoint
	}{
		{
			name:       "overwriting an existing file carries all three",
			checkpoint: map[string]any{"original": origURI, "modified": modURI, "local": local},
			want:       marotte.ToolCheckpoint{Original: origURI, Modified: modURI, Local: local},
		},
		{
			name:       "creating a file has no pre-image",
			checkpoint: map[string]any{"modified": modURI, "local": local},
			want:       marotte.ToolCheckpoint{Modified: modURI, Local: local},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, _, deps, events, chatID := primeToolCall(t)
			tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
				"toolCallId": "tc-1",
				"status":     "completed",
				"_meta":      map[string]any{"kiro": map[string]any{"checkpoint": tt.checkpoint}},
			}), FrameAttribution{})
			tc, ok := lastToolCallUpdate(t, deps, events)
			if !ok {
				t.Fatal("no tool_progress or tool_result frame emitted")
			}
			if tc.Checkpoint == nil {
				t.Fatalf("ToolCall.Checkpoint = nil, want %+v (is the _meta.kiro.checkpoint tag path right?)", tt.want)
			}
			if *tc.Checkpoint != tt.want {
				t.Errorf("ToolCall.Checkpoint = %+v, want %+v", *tc.Checkpoint, tt.want)
			}
		})
	}
}

// TestToolCallUpdate_CheckpointMergeIsPerField pins that a later frame with a narrower key
// set cannot erase `original`, the pre-image a diff needs.
func TestToolCallUpdate_CheckpointMergeIsPerField(t *testing.T) {
	tr, _, deps, events, chatID := primeToolCall(t)
	send := func(cp map[string]any) {
		tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
			"toolCallId": "tc-1",
			"_meta":      map[string]any{"kiro": map[string]any{"checkpoint": cp}},
		}), FrameAttribution{})
	}
	send(map[string]any{"original": "orig-uri", "modified": "mod-uri", "local": "local-uri"})
	send(map[string]any{"modified": "mod-uri-2"})

	tc, ok := lastToolCallUpdate(t, deps, events)
	if !ok {
		t.Fatal("no tool_progress or tool_result frame emitted")
	}
	want := marotte.ToolCheckpoint{Original: "orig-uri", Modified: "mod-uri-2", Local: "local-uri"}
	if tc.Checkpoint == nil || *tc.Checkpoint != want {
		t.Errorf("ToolCall.Checkpoint = %+v, want %+v (a narrower frame must refine, not replace)", tc.Checkpoint, want)
	}
}

// TestToolCallUpdate_CheckpointAbsentStaysNil pins that a call touching no file grows no
// checkpoint, so most chat-file tool calls carry no `"checkpoint":{}`.
func TestToolCallUpdate_CheckpointAbsentStaysNil(t *testing.T) {
	tests := []struct {
		name string
		meta map[string]any
	}{
		{name: "no _meta at all", meta: nil},
		{name: "kiro meta without a checkpoint", meta: map[string]any{"kiro": map[string]any{"kind": "other"}}},
		{name: "an explicitly empty checkpoint", meta: map[string]any{"kiro": map[string]any{"checkpoint": map[string]any{}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, _, deps, events, chatID := primeToolCall(t)
			frame := map[string]any{"toolCallId": "tc-1", "status": "completed"}
			if tt.meta != nil {
				frame["_meta"] = tt.meta
			}
			tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, frame), FrameAttribution{})
			tc, ok := lastToolCallUpdate(t, deps, events)
			if !ok {
				t.Fatal("no tool_progress or tool_result frame emitted")
			}
			if tc.Checkpoint != nil {
				t.Errorf("ToolCall.Checkpoint = %+v, want nil (no file was written)", *tc.Checkpoint)
			}
		})
	}
}

// An update's title and kind are applied when present; an omitted one keeps what the
// initial tool_call set (KAS sends both nullish on most updates).
func TestToolCallUpdate_TitleAndKindAppliedOnlyWhenPresent(t *testing.T) {
	tests := []struct {
		name      string
		update    map[string]any
		wantTitle string
		wantKind  marotte.ToolKind
	}{
		{
			name:      "the_update_refines_both",
			update:    map[string]any{"title": "readFile(config.yaml)", "kind": "edit"},
			wantTitle: "readFile(config.yaml)",
			wantKind:  marotte.ToolKind("edit"),
		},
		{
			name:      "the_update_omits_both",
			update:    map[string]any{},
			wantTitle: "readFile",
			wantKind:  marotte.ToolKind("read"),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr, _, deps, events, chatID := primeToolCall(t)
			update := map[string]any{"toolCallId": "tc-1", "status": "completed"}
			maps.Copy(update, tc.update)

			tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, update), FrameAttribution{})

			got, ok := lastToolCallUpdate(t, deps, events)
			if !ok {
				t.Fatal("no tool_progress or tool_result frame emitted")
			}
			if got.Title != tc.wantTitle {
				t.Errorf("ToolCall.Title after an update %v = %q, want %q", tc.update, got.Title, tc.wantTitle)
			}
			if got.Kind != tc.wantKind {
				t.Errorf("ToolCall.Kind after an update %v = %q, want %q", tc.update, got.Kind, tc.wantKind)
			}
		})
	}
}

// A call's lane is fixed at the create: an id arriving on an UPDATE is never adopted,
// because re-laning re-parents the card. A disagreeing update is folded in place and logged.
func TestToolCallUpdate_ALaneOnAnUpdateIsNeverAdopted(t *testing.T) {
	const msg = "tool_call_update lane disagrees with its call's lane; folding where the call is"

	t.Run("an_id_the_create_did_not_carry_is_logged_not_adopted", func(t *testing.T) {
		rec := capture.Default(t)
		tr, _, deps, events, chatID := primeToolCall(t)

		tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
			"toolCallId": "tc-1",
			"status":     "completed",
			"_meta":      map[string]any{"kiro": map[string]any{"agentSubtaskId": "uuid-plain"}},
		}), FrameAttribution{})

		got, ok := lastToolCallUpdate(t, deps, events)
		if !ok {
			t.Fatal("no tool_progress or tool_result frame emitted")
		}
		if got.AgentSubtaskID != "" {
			t.Errorf("ToolCall.AgentSubtaskID after an update carrying an id = %q, want the create's empty lane", got.AgentSubtaskID)
		}
		results := deps.chatEntries(chatID)
		if len(results) == 0 || results[len(results)-1].Kind != marotte.EntryKindToolResult || results[len(results)-1].Lane != "" {
			t.Errorf("tool_result entry = %+v, want it filed in the call's own lane (empty)", results)
		}
		if rec.CountExact(msg) != 1 || !rec.HasAttr(msg, "update_lane", "uuid-plain") {
			t.Errorf("got %d %q lines naming update_lane=uuid-plain, want 1", rec.CountExact(msg), msg)
		}
	})

	t.Run("a_held_id_survives_a_later_frame", func(t *testing.T) {
		deps, _, events := newLineCaptureDeps()
		tr := New(rolesOf(deps))
		chatID := marotte.ChatID("c1")
		tr.HandleToolCall(t.Context(), chatID, mustJSON(t, map[string]any{
			"toolCallId": "tc-1",
			"title":      "readFile",
			"kind":       "read",
			"status":     "pending",
			"_meta":      map[string]any{"kiro": map[string]any{"agentSubtaskId": "uuid-first"}},
		}), FrameAttribution{})
		stashCreatedThenClear(t, deps, events)

		tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
			"toolCallId": "tc-1",
			"status":     "completed",
			"_meta":      map[string]any{"kiro": map[string]any{"agentSubtaskId": "uuid-second"}},
		}), FrameAttribution{})

		got, ok := lastToolCallUpdate(t, deps, events)
		if !ok {
			t.Fatal("no tool_progress or tool_result frame emitted")
		}
		if got.AgentSubtaskID != "uuid-first" {
			t.Errorf("ToolCall.AgentSubtaskID after a second id arrived = %q, want %q (the lane is the create's)",
				got.AgentSubtaskID, "uuid-first")
		}
	})
}

// TestToolCallUpdate_WorkflowIDFromRawOutput pins the one field read out of `rawOutput`:
// the run id `run_workflow` reports, the only link from the invocation to its run. Every
// case is a shape KAS really sends; none may panic or contaminate it.
func TestToolCallUpdate_WorkflowIDFromRawOutput(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		raw  any
		want string
	}{
		{"run_workflow's own shape", map[string]any{
			"message":    "Workflow 'wf_9' started successfully. Status: running.",
			"workflowId": "wf_9",
			"status":     "running",
		}, "wf_9"},
		{"an object carrying no id", map[string]any{"message": "done"}, ""},
		{"a bare string, which most tools send", "some output", ""},
		{"a number", 42, ""},
		{"an array", []any{"a", "b"}, ""},
		{"null", nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tr, _, deps, events, chatID := primeToolCall(t)
			tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
				"toolCallId": "tc-1",
				"status":     "completed",
				"rawOutput":  c.raw,
			}), FrameAttribution{})

			got, ok := lastToolCallUpdate(t, deps, events)
			if !ok {
				t.Fatal("no tool_progress or tool_result frame emitted")
			}
			if got.WorkflowID != c.want {
				t.Errorf("ToolCall.WorkflowID from rawOutput %v = %q, want %q", c.raw, got.WorkflowID, c.want)
			}
		})
	}
}

// TestToolCallUpdate_WorkflowIDIsAdoptedOnce pins that a later frame cannot name a
// different run.
func TestToolCallUpdate_WorkflowIDIsAdoptedOnce(t *testing.T) {
	t.Parallel()
	tr, _, deps, events, chatID := primeToolCall(t)

	for _, id := range []string{"wf_first", "wf_second"} {
		tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
			"toolCallId": "tc-1",
			"status":     "completed",
			"rawOutput":  map[string]any{"workflowId": id},
		}), FrameAttribution{})
	}

	got, ok := lastToolCallUpdate(t, deps, events)
	if !ok {
		t.Fatal("no tool_progress or tool_result frame emitted")
	}
	if got.WorkflowID != "wf_first" {
		t.Errorf("ToolCall.WorkflowID after a second id arrived = %q, want %q", got.WorkflowID, "wf_first")
	}
}

// TestToolCallUpdate_RefusedWorkflowUpdateReadsAsDeclined pins the fifth card outcome:
// `update_workflow` concludes Success while its `updated` field reports the refusal.
func TestToolCallUpdate_RefusedWorkflowUpdateReadsAsDeclined(t *testing.T) {
	t.Parallel()

	const reason = "Cannot update a completed workflow."
	cases := []struct {
		name         string
		raw          any
		wantDeclined bool
	}{
		{"a refused update", map[string]any{"updated": false, "message": reason}, true},
		// `updated` travels on every reply, so reading its PRESENCE would mark every edit refused.
		{"an applied update", map[string]any{"updated": true, "message": "Plan updated."}, false},
		// A queued update is taken (its signal lands at the turn's end).
		{"a queued update", map[string]any{"updated": true, "queued": true}, false},
		// Absent reads as taken, which keeps every OTHER tool untouched.
		{"an absent verdict", map[string]any{"workflowId": "wf_9", "status": "running"}, false},
		{"a bare string, which most tools send", "some output", false},
		{"null", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tr, _, deps, events, chatID := primeToolCall(t)
			tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
				"toolCallId": "tc-1",
				"status":     "completed",
				"rawOutput":  c.raw,
			}), FrameAttribution{})

			got, ok := lastToolCallUpdate(t, deps, events)
			if !ok {
				t.Fatal("no tool_progress or tool_result frame emitted")
			}
			if got.Declined != c.wantDeclined {
				t.Errorf("ToolCall.Declined from rawOutput %v = %v, want %v", c.raw, got.Declined, c.wantDeclined)
			}
			// A second axis, never a status: `failed` would mark a tool that ran correctly as
			// broken.
			if got.Status != marotte.ToolCompleted {
				t.Errorf("ToolCall.Status = %q, want %q (a refusal is still a completion)", got.Status, marotte.ToolCompleted)
			}
		})
	}
}

// TestToolCallUpdate_RefusedWorkflowSaveReadsAsDeclined pins the same outcome for
// `save_workflow_definition`, which concludes Success with `saved: false` on a refusal.
func TestToolCallUpdate_RefusedWorkflowSaveReadsAsDeclined(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		raw          any
		wantDeclined bool
	}{
		{"a refused save", map[string]any{"saved": false, "errorCount": 1}, true},
		// `saved` travels on every reply, so reading its PRESENCE would mark every save refused.
		{"a saved definition", map[string]any{"saved": true, "workflowRef": "wf-def:x"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tr, _, deps, events, chatID := primeToolCall(t)
			tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
				"toolCallId": "tc-1",
				"status":     "completed",
				"rawOutput":  c.raw,
			}), FrameAttribution{})

			got, ok := lastToolCallUpdate(t, deps, events)
			if !ok {
				t.Fatal("no tool_progress or tool_result frame emitted")
			}
			if got.Declined != c.wantDeclined {
				t.Errorf("ToolCall.Declined from rawOutput %v = %v, want %v", c.raw, got.Declined, c.wantDeclined)
			}
			if got.Status != marotte.ToolCompleted {
				t.Errorf("ToolCall.Status = %q, want %q (a refusal is still a completion)", got.Status, marotte.ToolCompleted)
			}
		})
	}
}

// TestToolCallUpdate_DeclinedOnlyGradesASettledCall pins the status gate: an in-flight
// frame has reported nothing yet, whichever workflow tool's verdict it carries.
func TestToolCallUpdate_DeclinedOnlyGradesASettledCall(t *testing.T) {
	t.Parallel()
	for name, raw := range map[string]map[string]any{
		"update": {"updated": false, "message": "not yet"},
		"save":   {"saved": false, "errorCount": 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tr, _, deps, events, chatID := primeToolCall(t)
			tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
				"toolCallId": "tc-1",
				"status":     "in_progress",
				"rawOutput":  raw,
			}), FrameAttribution{})

			got, ok := lastToolCallUpdate(t, deps, events)
			if !ok {
				t.Fatal("no tool_progress or tool_result frame emitted")
			}
			if got.Declined {
				t.Errorf("ToolCall.Declined on an in_progress frame with rawOutput %v = true, want false", raw)
			}
		})
	}
}

// TestToolCallUpdate_DeclinedIsNeverCleared pins the one-way rule: a later frame carries
// no verdict, and reading its absence as "taken" would erase the refusal.
func TestToolCallUpdate_DeclinedIsNeverCleared(t *testing.T) {
	t.Parallel()
	tr, _, deps, events, chatID := primeToolCall(t)
	for _, raw := range []any{
		map[string]any{"updated": false, "message": "refused"},
		map[string]any{"workflowId": "wf_9"},
	} {
		tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
			"toolCallId": "tc-1",
			"status":     "completed",
			"rawOutput":  raw,
		}), FrameAttribution{})
	}

	got, ok := lastToolCallUpdate(t, deps, events)
	if !ok {
		t.Fatal("no tool_progress or tool_result frame emitted")
	}
	if !got.Declined {
		t.Error("ToolCall.Declined after a verdict-free frame followed the refusal = false, want true")
	}
}

// TestToolCallUpdate_AnUpdateCallDoesNotAdoptTheWorkflowID pins that an `update_workflow`
// call, which echoes the run's `workflowId` while starting nothing, is not seated on the
// run's card, where its refusal would render nowhere. `updated` tells the two apart.
func TestToolCallUpdate_AnUpdateCallDoesNotAdoptTheWorkflowID(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		raw  map[string]any
		want string
	}{
		{
			"a refused update echoing the run id",
			map[string]any{"workflowId": "wf_9", "updated": false, "message": "refused"},
			"",
		},
		{
			"an applied update echoing the run id",
			map[string]any{"workflowId": "wf_9", "updated": true, "message": "Plan updated."},
			"",
		},
		{
			// The launch carries no `updated`, so the call that owns the card is untouched.
			"the launch, whose payload carries no verdict",
			map[string]any{"workflowId": "wf_9", "status": "running"},
			"wf_9",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tr, _, deps, events, chatID := primeToolCall(t)
			tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
				"toolCallId": "tc-1",
				"status":     "completed",
				"rawOutput":  c.raw,
			}), FrameAttribution{})

			got, ok := lastToolCallUpdate(t, deps, events)
			if !ok {
				t.Fatal("no tool_progress or tool_result frame emitted")
			}
			if got.WorkflowID != c.want {
				t.Errorf("ToolCall.WorkflowID from rawOutput %v = %q, want %q", c.raw, got.WorkflowID, c.want)
			}
		})
	}
}

// remoteJSONSchemaReason is verbatim from the 2.20.1 bundle: the reason reaching the card
// unaltered is the property under test.
const remoteJSONSchemaReason = "Cannot use this tool to write a Remote JSON Schema in Supervised mode. " +
	"Switch to Autopilot mode to allow this write."

// TestHandleToolCallUpdate_FailedTakesReasonFromRawOutput drives the guard's real frame:
// status failed, the reason as a bare string in rawOutput, and an empty-path diff. KAS's
// edit arm puts the reason in no content block.
func TestHandleToolCallUpdate_FailedTakesReasonFromRawOutput(t *testing.T) {
	tr, _, deps, events, chatID := primeToolCall(t)
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "tc-1",
		"status":     "failed",
		"rawOutput":  remoteJSONSchemaReason,
		"content": []map[string]any{
			{"type": "diff", "path": "", "newText": "{\"$schema\":\"https://example.test/s.json\"}\n"},
		},
	}), FrameAttribution{})

	got, ok := lastToolCallUpdate(t, deps, events)
	if !ok {
		t.Fatal("no tool_progress or tool_result frame emitted")
	}
	if got.Output != remoteJSONSchemaReason {
		t.Errorf("ToolCall.Output on a failed edit = %q, want the reason %q", got.Output, remoteJSONSchemaReason)
	}
	// A path-less diff contributes nothing, or the card would claim a change.
	if len(got.Diffs) != 0 {
		t.Errorf("ToolCall.Diffs = %+v, want none (a diff with no path names no file)", got.Diffs)
	}
	if changed := closedChangedFiles(t, deps.baseDeps, chatID); len(changed) != 0 {
		t.Errorf("ChangedFiles = %v, want empty (the write threw before it reached a path)", changed)
	}
}

// TestHandleToolCallUpdate_FailedKeepsExistingOutput pins the `Output == ""` half of the
// gate: a failed execute tool's own output is what the reader needs.
func TestHandleToolCallUpdate_FailedKeepsExistingOutput(t *testing.T) {
	tr, _, deps, events, chatID := primeToolCall(t)
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "tc-1",
		"status":     "failed",
		"rawOutput":  "Command exited with status 1",
		"content": []map[string]any{
			{"type": "content", "content": map[string]any{"type": "text", "text": "FAIL: 2 tests failed"}},
		},
	}), FrameAttribution{})

	got, ok := lastToolCallUpdate(t, deps, events)
	if !ok {
		t.Fatal("no tool_progress or tool_result frame emitted")
	}
	if got.Output != "FAIL: 2 tests failed\n" {
		t.Errorf("ToolCall.Output = %q, want the command's own output alone", got.Output)
	}
}

// TestHandleToolCallUpdate_AFailureAfterTheReadersStopSettlesAborted pins the stop grade: KAS
// settles a call its cancel stopped as `failed`, a stop (the reader's or a teardown's) makes it
// `aborted`, and a completion or a failure with no stop keeps KAS's status.
func TestHandleToolCallUpdate_AFailureAfterTheReadersStopSettlesAborted(t *testing.T) {
	t.Parallel()
	const l6 = "This tool was interrupted before it reported a result, so it may or may not have taken effect."
	cases := []struct {
		name   string
		status string
		want   marotte.ToolStatus
		stop   marotte.TurnStopCause
	}{
		{name: "failed after the stop", status: "failed", stop: marotte.TurnStopReader, want: marotte.ToolAborted},
		{name: "failed after a teardown", status: "failed", stop: marotte.TurnStopTeardown, want: marotte.ToolAborted},
		{name: "failed with no stop", status: "failed", want: marotte.ToolFailed},
		{name: "completed after the stop", status: "completed", stop: marotte.TurnStopReader, want: marotte.ToolCompleted},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tr, _, deps, events, chatID := primeToolCall(t)
			deps.stopped = map[string]marotte.TurnStopCause{deps.turns.chats[chatID].ID(): c.stop}
			tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
				"toolCallId": "tc-1",
				"status":     c.status,
				"rawOutput":  l6,
				"content": []map[string]any{
					{"type": "content", "content": map[string]any{"type": "text", "text": l6}},
				},
			}), FrameAttribution{})

			got, ok := lastToolCallUpdate(t, deps, events)
			if !ok {
				t.Fatal("no tool_progress or tool_result frame emitted")
			}
			if got.Status != c.want {
				t.Errorf("ToolCall.Status for a %q frame (stop=%v) = %q, want %q", c.status, c.stop, got.Status, c.want)
			}
			if got.Output != l6+"\n" {
				t.Errorf("ToolCall.Output = %q, want KAS's sentence kept on the card", got.Output)
			}
		})
	}
}

// Whether migrated tools still emit a bare string in rawOutput is unmeasured.
// When a content block accompanies one, the content copy remains canonical.
func TestHandleToolCallUpdate_CompletedStringRawOutputKeepsContent(t *testing.T) {
	tr, _, deps, events, chatID := primeToolCall(t)
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "tc-1",
		"status":     "completed",
		"rawOutput":  "wrote 3 lines",
		"content": []map[string]any{
			{"type": "content", "content": map[string]any{"type": "text", "text": "wrote 3 lines"}},
		},
	}), FrameAttribution{})

	got, ok := lastToolCallUpdate(t, deps, events)
	if !ok {
		t.Fatal("no tool_progress or tool_result frame emitted")
	}
	if got.Output != "wrote 3 lines\n" {
		t.Errorf("ToolCall.Output with string rawOutput and content = %q, want one content copy", got.Output)
	}
}

func TestHandleToolCallUpdate_CompletedTakesMessageFromStringifiedObjectOutput(t *testing.T) {
	const message = "Workflow 'wf_9' started successfully. Status: running."
	output := map[string]any{
		"message":    message,
		"workflowId": "wf_9",
		"status":     "running",
	}
	tr, _, deps, events, chatID := primeToolCall(t)
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "tc-1",
		"status":     "completed",
		"rawOutput":  output,
		"content": []map[string]any{
			{"type": "content", "content": map[string]any{"type": "text", "text": string(mustJSON(t, output))}},
		},
	}), FrameAttribution{})

	got, ok := lastToolCallUpdate(t, deps, events)
	if !ok {
		t.Fatal("no tool_progress or tool_result frame emitted")
	}
	if got.Output != message+"\n" {
		t.Errorf("ToolCall.Output from a stringified object = %q, want %q", got.Output, message+"\n")
	}
}

// The sanitizer deletes U+202E from the content copy only, so the match must be
// made on the unsanitized text and the extracted message sanitized after.
func TestHandleToolCallUpdate_StringifiedObjectMatchSurvivesSanitizing(t *testing.T) {
	output := map[string]any{"message": "started\u202e run", "workflowId": "wf_9"}
	tr, _, deps, events, chatID := primeToolCall(t)
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "tc-1",
		"status":     "completed",
		"rawOutput":  output,
		"content": []map[string]any{
			{"type": "content", "content": map[string]any{"type": "text", "text": string(mustJSON(t, output))}},
		},
	}), FrameAttribution{})

	got, ok := lastToolCallUpdate(t, deps, events)
	if !ok {
		t.Fatal("no tool_progress or tool_result frame emitted")
	}
	if got.Output != "started run\n" {
		t.Errorf("ToolCall.Output = %q, want %q", got.Output, "started run\n")
	}
}

// KAS's MCP wrapper returns {response, imageBase64Urls, message} (capture testdata/kas/elicit.jsonl) with the
// message as the content block; where the content block is the envelope stringified, the card still shows the
// tool's text, not the envelope.
func TestHandleToolCallUpdate_UnwrapsTheMCPResponseEnvelope(t *testing.T) {
	const text = "3 issues found:\n- a\n- b"
	envelope := func(text string) map[string]any {
		return map[string]any{"response": text, "imageBase64Urls": []any{}, "message": text}
	}
	cases := map[string]struct {
		rawOutput map[string]any
		content   string // "" sends the stringified rawOutput
		status    string
		want      string
	}{
		"the live envelope shows its content block": {
			rawOutput: envelope(text), content: text, status: "completed", want: text + "\n",
		},
		"a different content block stays canonical": {
			rawOutput: envelope("envelope text"),
			content:   `{"response":"what the content says"}`, status: "completed",
			want: `{"response":"what the content says"}` + "\n",
		},
		"a stringified success envelope": {
			rawOutput: envelope(text), status: "completed", want: text + "\n",
		},
		"a stringified error envelope": {
			rawOutput: envelope("server said no"), status: "failed", want: "server said no\n",
		},
		"another tool's response-bearing object stays as sent": {
			rawOutput: map[string]any{"response": "x", "succeeded": true},
			status:    "completed", want: `{"response":"x","succeeded":true}` + "\n",
		},
		"the message is trimmed": {
			rawOutput: envelope("  padded \n"), status: "completed", want: "padded\n",
		},
		// The match must hold on the unsanitized text.
		"an envelope whose text the sanitizer changes": {
			rawOutput: envelope("left\u202eright"), status: "completed", want: "leftright\n",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			tr, _, deps, events, chatID := primeToolCall(t)
			stringified := cmp.Or(tc.content, string(mustJSON(t, tc.rawOutput)))
			tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
				"toolCallId": "tc-1",
				"status":     tc.status,
				"rawOutput":  tc.rawOutput,
				"content": []map[string]any{
					{"type": "content", "content": map[string]any{"type": "text", "text": stringified}},
				},
			}), FrameAttribution{})
			got, ok := lastToolCallUpdate(t, deps, events)
			if !ok {
				t.Fatal("no tool_progress or tool_result frame emitted")
			}
			if got.Output != tc.want {
				t.Errorf("ToolCall.Output for rawOutput %s = %q, want %q", stringified, got.Output, tc.want)
			}
		})
	}
}

func TestHandleToolCallUpdate_CompletedKeepsDifferentContentOverObjectMessage(t *testing.T) {
	tr, _, deps, events, chatID := primeToolCall(t)
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "tc-1",
		"status":     "completed",
		"rawOutput": map[string]any{
			"message": "internal summary",
			"result":  42,
		},
		"content": []map[string]any{
			{"type": "content", "content": map[string]any{"type": "text", "text": "ordinary tool output"}},
		},
	}), FrameAttribution{})

	got, ok := lastToolCallUpdate(t, deps, events)
	if !ok {
		t.Fatal("no tool_progress or tool_result frame emitted")
	}
	if got.Output != "ordinary tool output\n" {
		t.Errorf("ToolCall.Output with distinct content and object rawOutput = %q, want the content block", got.Output)
	}
}

// TestRawOutputFailureText pins the decode: a bare string, an object's error or message,
// else "". Each negative row is a shape KAS sends that must never become output.
func TestRawOutputFailureText(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"a bare string, which is what the write tool sends", `"lock is held by another process"`, "lock is held by another process"},
		{"an object with error", `{"error":"ENOSPC: no space left on device"}`, "ENOSPC: no space left on device"},
		{"an object with message", `{"message":"policy refused the write"}`, "policy refused the write"},
		{"error wins over message", `{"error":"the cause","message":"the summary"}`, "the cause"},
		{"a whitespace-only string", `"   "`, ""},
		{"an empty string", `""`, ""},
		{"a number", `42`, ""},
		{"an array", `["a","b"]`, ""},
		{"an object with a non-string error", `{"error":{"code":13}}`, ""},
		{"run_workflow's success object", `{"workflowId":"wf_9","status":"running"}`, ""},
		{"malformed json", `{`, ""},
		{"absent", ``, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := rawOutputFailureText(json.RawMessage(c.raw)); got != c.want {
				t.Errorf("rawOutputFailureText(%s) = %q, want %q", c.raw, got, c.want)
			}
		})
	}
}

// A disclosure and a policy denial can arrive on an update. Each fills an empty slot only,
// so a later frame cannot replace the refusal a user is reading.
// KAS tags a call its safety check let run on the settling update, and a call it handed to a person on
// the pending update; both survive the frames that follow, and neither reaches the census as unknown.
// Serial: it swaps the slog default and resets the census ledger.
func TestToolCall_TrustClassifierApproved(t *testing.T) {
	update := func(status string, kiro map[string]any) json.RawMessage {
		return mustJSON(t, map[string]any{"toolCallId": "tc-1", "status": status, "_meta": map[string]any{"kiro": kiro}})
	}
	t.Run("approved_on_the_settling_update", func(t *testing.T) {
		resetCensus(t)
		var logbuf bytes.Buffer
		captureSlog(t, &logbuf)
		tr, _, deps, events, chatID := primeToolCall(t)
		tr.HandleToolCallUpdate(t.Context(), chatID, update("in_progress", map[string]any{"trustClassifierApproved": true}), FrameAttribution{})
		tr.HandleToolCallUpdate(t.Context(), chatID, update("completed", map[string]any{}), FrameAttribution{})
		got, ok := lastToolCallUpdate(t, deps, events)
		if !ok {
			t.Fatal("no tool_progress or tool_result frame emitted")
		}
		if !got.ClassifierApproved {
			t.Errorf("ClassifierApproved = false after an update KAS tagged trustClassifierApproved")
		}
		if strings.Contains(logbuf.String(), "UNKNOWN _meta.kiro field") {
			t.Errorf("trustClassifierApproved reached the census:\n%s", logbuf.String())
		}
	})
	t.Run("a_handed_over_call_keeps_its_note", func(t *testing.T) {
		resetCensus(t)
		var logbuf bytes.Buffer
		captureSlog(t, &logbuf)
		tr, _, deps, events, chatID := primeToolCall(t)
		tr.HandleToolCallUpdate(t.Context(), chatID, update("pending", map[string]any{
			"trustClassifier": map[string]any{"decision": "prompt", "reason": "Kiro's safety check flagged\u202ethis"},
		}), FrameAttribution{})
		tr.HandleToolCallUpdate(t.Context(), chatID, update("completed", map[string]any{
			"trustClassifier": map[string]any{"decision": "prompt", "reason": "a later reason"},
		}), FrameAttribution{})
		got, ok := lastToolCallUpdate(t, deps, events)
		if !ok {
			t.Fatal("no tool_progress or tool_result frame emitted")
		}
		if got.ClassifierNote != "Kiro's safety check flagged this" {
			t.Errorf("ClassifierNote = %q, want the first reason with its bidi override made a space", got.ClassifierNote)
		}
		if got.ClassifierApproved {
			t.Error("ClassifierApproved = true on a call the safety check handed to a person")
		}
		if strings.Contains(logbuf.String(), "UNKNOWN _meta.kiro field") {
			t.Errorf("trustClassifier reached the census:\n%s", logbuf.String())
		}
	})
	t.Run("another_decision_writes_no_note", func(t *testing.T) {
		tr, _, deps, events, chatID := primeToolCall(t)
		tr.HandleToolCallUpdate(t.Context(), chatID, update("completed", map[string]any{
			"trustClassifier": map[string]any{"decision": "allow", "reason": "fine"},
		}), FrameAttribution{})
		if got, ok := lastToolCallUpdate(t, deps, events); !ok || got.ClassifierNote != "" {
			t.Errorf("ClassifierNote = %q (frame %v), want none for a decision other than prompt", got.ClassifierNote, ok)
		}
	})
}

func TestToolCallUpdate_DisclosureAndDenialAdoptedLate(t *testing.T) {
	t.Run("a_disclosure_on_the_update_is_adopted", func(t *testing.T) {
		tr, _, deps, events, chatID := primeToolCall(t)

		tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
			"toolCallId": "tc-1",
			"status":     "completed",
			"_meta": map[string]any{"kiro": map[string]any{
				"disclosedContext": map[string]any{
					"type": "skill", "displayName": "deploy-app", "uri": "file:///skills/deploy-app.md",
				},
			}},
		}), FrameAttribution{})

		got, ok := lastToolCallUpdate(t, deps, events)
		if !ok {
			t.Fatal("no tool_progress or tool_result frame emitted")
		}
		if got.Disclosed == nil {
			t.Fatalf("ToolCall.Disclosed after an update carrying disclosedContext = nil, want the skill")
		}
		if got.Disclosed.DisplayName != "deploy-app" || got.Disclosed.Type != "skill" {
			t.Errorf("ToolCall.Disclosed = %+v, want type %q name %q", *got.Disclosed, "skill", "deploy-app")
		}
	})

	t.Run("a_denial_on_the_update_is_adopted", func(t *testing.T) {
		tr, _, deps, events, chatID := primeToolCall(t)

		tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
			"toolCallId": "tc-1",
			"status":     "failed",
			"_meta": map[string]any{"kiro": map[string]any{
				"policyDenial": map[string]any{
					"capability": "fs.write", "resource": "/etc/passwd", "scope": "workspace", "source": "policy.json",
				},
			}},
		}), FrameAttribution{})

		got, ok := lastToolCallUpdate(t, deps, events)
		if !ok {
			t.Fatal("no tool_progress or tool_result frame emitted")
		}
		if got.Denial == nil {
			t.Fatalf("ToolCall.Denial after an update carrying policyDenial = nil, want the refusal")
		}
		if got.Denial.Capability != "fs.write" || got.Denial.Resource != "/etc/passwd" {
			t.Errorf("ToolCall.Denial = %+v, want capability %q resource %q", *got.Denial, "fs.write", "/etc/passwd")
		}
	})

	refusalFrame := func(extraMeta map[string]any) map[string]any {
		reason := runCommandOutput(unparseableRefusal)
		return map[string]any{
			"toolCallId": "tc-1",
			"status":     "failed",
			"rawOutput":  map[string]any{"message": reason},
			"content": []map[string]any{
				{"type": "content", "content": map[string]any{"type": "text", "text": reason}},
			},
			"_meta": map[string]any{"kiro": extraMeta},
		}
	}

	t.Run("an_unparseable_shell_refusal_reads_as_a_denial", func(t *testing.T) {
		tr, _, deps, events, chatID := primeToolCall(t)
		tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, refusalFrame(nil)), FrameAttribution{})

		got, ok := lastToolCallUpdate(t, deps, events)
		if !ok {
			t.Fatal("no tool_progress or tool_result frame emitted")
		}
		if got.Denial == nil {
			t.Fatal("ToolCall.Denial after KAS's unparseable refusal = nil, want a denial")
		}
		if got.Denial.Basis != marotte.DenialUnparseable || got.Denial.Capability != "shell" {
			t.Errorf("ToolCall.Denial = %+v, want basis %q capability %q", *got.Denial, marotte.DenialUnparseable, "shell")
		}
	})

	t.Run("a_policyDenial_wins_over_a_refusal_text", func(t *testing.T) {
		tr, _, deps, events, chatID := primeToolCall(t)
		tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, refusalFrame(map[string]any{
			"policyDenial": map[string]any{"capability": "shell", "resource": "rm -rf x", "scope": "user", "source": "permissions.yaml"},
		})), FrameAttribution{})

		got, ok := lastToolCallUpdate(t, deps, events)
		if !ok {
			t.Fatal("no tool_progress or tool_result frame emitted")
		}
		if got.Denial == nil {
			t.Fatal("ToolCall.Denial = nil, want the policyDenial")
		}
		if got.Denial.Resource != "rm -rf x" || got.Denial.Basis != "" {
			t.Errorf("ToolCall.Denial = %+v, want the policyDenial's resource %q with no basis", *got.Denial, "rm -rf x")
		}
	})

	t.Run("a_refusal_after_a_stop_stays_a_denial", func(t *testing.T) {
		tr, _, deps, events, chatID := primeToolCall(t)
		deps.stopped = map[string]marotte.TurnStopCause{deps.turns.chats[chatID].ID(): marotte.TurnStopReader}
		tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, refusalFrame(nil)), FrameAttribution{})

		got, ok := lastToolCallUpdate(t, deps, events)
		if !ok {
			t.Fatal("no tool_progress or tool_result frame emitted")
		}
		if got.Status != marotte.ToolAborted {
			t.Errorf("ToolCall.Status = %q, want %q (the stop still grades the call)", got.Status, marotte.ToolAborted)
		}
		if got.Denial == nil || got.Denial.Basis != marotte.DenialUnparseable {
			t.Errorf("ToolCall.Denial = %+v, want basis %q", got.Denial, marotte.DenialUnparseable)
		}
	})

	t.Run("values_held_from_the_create_survive_a_later_frame", func(t *testing.T) {
		deps, _, events := newLineCaptureDeps()
		tr := New(rolesOf(deps))
		chatID := marotte.ChatID("c1")
		tr.HandleToolCall(t.Context(), chatID, mustJSON(t, map[string]any{
			"toolCallId": "tc-1",
			"title":      "disclose_context",
			"kind":       "other",
			"status":     "pending",
			"_meta": map[string]any{"kiro": map[string]any{
				"disclosedContext": map[string]any{"type": "skill", "displayName": "first", "uri": "file:///a.md"},
				"policyDenial":     map[string]any{"capability": "fs.write", "resource": "/first"},
			}},
		}), FrameAttribution{})
		stashCreatedThenClear(t, deps, events)

		tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
			"toolCallId": "tc-1",
			"status":     "completed",
			"_meta": map[string]any{"kiro": map[string]any{
				"disclosedContext": map[string]any{"type": "steering", "displayName": "second", "uri": "file:///b.md"},
				"policyDenial":     map[string]any{"capability": "shell.exec", "resource": "/second"},
			}},
		}), FrameAttribution{})

		got, ok := lastToolCallUpdate(t, deps, events)
		if !ok {
			t.Fatal("no tool_progress or tool_result frame emitted")
		}
		if got.Disclosed == nil || got.Disclosed.DisplayName != "first" {
			t.Errorf("ToolCall.Disclosed after a second disclosure arrived = %+v, want the one held from the create (%q)",
				got.Disclosed, "first")
		}
		if got.Denial == nil || got.Denial.Resource != "/first" {
			t.Errorf("ToolCall.Denial after a second denial arrived = %+v, want the one held from the create (%q)",
				got.Denial, "/first")
		}
	})
}

// TestParseToolUpdateContent_UnmodelledType pins that an undecoded content block renders
// nothing and logs the two Debug lines that make the drop findable.
// Serial (no t.Parallel): captureSlog swaps the process-wide slog default.
func TestParseToolUpdateContent_UnmodelledType(t *testing.T) {
	deps, _ := newEventCaptureDeps()
	tr := New(rolesOf(deps))

	t.Run("an unknown type renders nothing and logs both lines", func(t *testing.T) {
		var logs bytes.Buffer
		captureSlog(t, &logs)

		got := tr.parseToolUpdateContent("tc-1", []acpToolCallContentBlock{
			{Type: "structuredContent"},
		})

		if got.output != "" || got.diffs != nil || got.terminalID != "" {
			t.Errorf("an unmodelled block produced output: %#v", got)
		}
		line := logs.String()
		for _, want := range []string{"unmodelled type", "structuredContent", "tc-1"} {
			if !strings.Contains(line, want) {
				t.Errorf("log %q missing %q", line, want)
			}
		}
		// The second line is the observable symptom a reader searches for.
		if !strings.Contains(line, "produced nothing to render") {
			t.Errorf("log %q missing the empty-render line", line)
		}
	})

	t.Run("a claim-only tool logs nothing", func(t *testing.T) {
		// No content blocks is the common case; logging here would bury the real line.
		var logs bytes.Buffer
		captureSlog(t, &logs)
		tr.parseToolUpdateContent("tc-2", nil)
		if logs.Len() != 0 {
			t.Errorf("a claim-only tool logged %q", logs.String())
		}
	})

	t.Run("a known type with an unmatched payload is not called unmodelled", func(t *testing.T) {
		// An empty-text block and a path-less diff are NORMAL frames, so the guard is on the TYPE
		// rather than on whether an arm matched.
		var logs bytes.Buffer
		captureSlog(t, &logs)
		tr.parseToolUpdateContent("tc-3", []acpToolCallContentBlock{
			{Type: contentTypeContent},
			{Type: contentTypeDiff},
			{Type: contentTypeTerminal},
		})
		line := logs.String()
		if strings.Contains(line, "unmodelled type") {
			t.Errorf("log %q calls a known type unmodelled", line)
		}
		// Content arrived and none of it reached the card: worth logging.
		if !strings.Contains(line, "produced nothing to render") {
			t.Errorf("log %q missing the empty-render line", line)
		}
	})

	t.Run("a block that renders logs nothing", func(t *testing.T) {
		var logs bytes.Buffer
		captureSlog(t, &logs)
		// acpToolCallContentBlock.Content is an anonymous struct, so a literal would restate it.
		blk := acpToolCallContentBlock{Type: contentTypeContent}
		blk.Content.Text = "hello"
		got := tr.parseToolUpdateContent("tc-4", []acpToolCallContentBlock{blk})
		if got.output == "" {
			t.Fatal("a content block with text produced no output")
		}
		if logs.Len() != 0 {
			t.Errorf("a rendering block logged %q", logs.String())
		}
	})
}

// TestKnownToolContentType lists the closed set rather than deriving it, which would agree
// with any switch.
func TestKnownToolContentType(t *testing.T) {
	for _, known := range []string{contentTypeContent, contentTypeDiff, contentTypeTerminal} {
		if !knownToolContentType(known) {
			t.Errorf("knownToolContentType(%q) = false, want true", known)
		}
	}
	for _, unknown := range []string{"structuredContent", "", "Content", "resource_link"} {
		if knownToolContentType(unknown) {
			t.Errorf("knownToolContentType(%q) = true, want false", unknown)
		}
	}
}

// TestToolCallTitle_IsTreatedAtTheDecodeDoor pins the treatment where the title ENTERS, so
// its four sinks (chat file, tool card, working pill, connect snapshot) are covered once.
// The ASCII titles the client classifies on are byte-identical under the treatment.
func TestToolCallTitle_IsTreatedAtTheDecodeDoor(t *testing.T) {
	cases := map[string]struct {
		in   string
		want string
	}{
		"bidi override is defused rather than deleted": {
			in:   "Run \u202ednuof-emaN- ecapskrow/ fr- mr\u202c",
			want: "Run  dnuof-emaN- ecapskrow/ fr- mr ",
		},
		"a newline cannot split a single-line surface": {
			in:   "Write file\nrm -rf /",
			want: "Write file rm -rf /",
		},
		"an ANSI introducer's ESC becomes a space": {
			in:   "Read \u001b]0;pwn\u0007file",
			want: "Read  ]0;pwn file",
		},
		"a delegate invocation's title is byte-identical": {
			in:   "Sub-agent: context-gatherer",
			want: "Sub-agent: context-gatherer",
		},
		"a CJK title is byte-identical": {
			in:   "ファイルを読む",
			want: "ファイルを読む",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := toolCallFromWire(
				&acpToolCallWire{ToolCallID: "tc", Title: tc.in},
				"", toolUpdateContent{}, 0,
			)
			if got.Title != tc.want {
				t.Errorf("toolCallFromWire(title %q).Title = %q, want %q", tc.in, got.Title, tc.want)
			}
		})
	}
}

// TestToolCallTitle_IsBounded pins the cap: nothing else bounds the title on the connect
// snapshot or the working pill.
func TestToolCallTitle_IsBounded(t *testing.T) {
	long := strings.Repeat("x", 4096)
	got := toolCallFromWire(&acpToolCallWire{ToolCallID: "tc", Title: long}, "", toolUpdateContent{}, 0)
	// The preset's "..." sits OUTSIDE the cap.
	if maxLen := maxDisplayTextBytes + len("..."); len(got.Title) > maxLen {
		t.Errorf("title length = %d, want at most %d bytes", len(got.Title), maxLen)
	}
	if !strings.HasSuffix(got.Title, "...") {
		t.Errorf("a truncated title must say so; got %q", got.Title[max(0, len(got.Title)-16):])
	}
}

func TestToolCallUpdate_OffloadAdoptedFromTheSettlingFrame(t *testing.T) {
	tr, _, deps, events, chatID := primeToolCall(t)
	path := "/config/home/.kiro/sessions/ab12/sess_1/tool-outputs/execute_bash-0a1b2c3d.txt"
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "tc-1",
		"status":     "completed",
		"_meta": map[string]any{"kiro": map[string]any{
			"outputTransformation": map[string]any{"kind": "offloaded", "absFilePath": path, "totalChars": 48213},
		}},
	}), FrameAttribution{})

	got, ok := lastToolCallUpdate(t, deps, events)
	if !ok {
		t.Fatal("no tool_progress or tool_result frame emitted")
	}
	if got.Offload == nil || got.Offload.Path != path || got.Offload.TotalChars != 48213 {
		t.Errorf("ToolCall.Offload = %+v, want path %q and 48213 chars", got.Offload, path)
	}
}

// The view's binding rides KAS's tool_call_update, settling or not, and is adopted once.
func TestToolCallUpdate_McpAppAdoptedFromItsFrame(t *testing.T) {
	for _, status := range []string{"in_progress", "completed"} {
		t.Run(status, func(t *testing.T) {
			tr, _, deps, events, chatID := primeToolCall(t)
			tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
				"toolCallId": "tc-1",
				"status":     status,
				"_meta": map[string]any{"kiro": map[string]any{
					"mcpApp": map[string]any{
						"serverName": "weather", "toolName": "forecast", "resourceUri": "ui://weather/view.html",
						"result": map[string]any{"content": []any{}}, "resultOmitted": false,
					},
				}},
			}), FrameAttribution{})
			tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
				"toolCallId": "tc-1", "status": status,
			}), FrameAttribution{})

			got, ok := lastToolCallUpdate(t, deps, events)
			if !ok {
				t.Fatal("no tool_progress or tool_result frame emitted")
			}
			want := &marotte.ToolMcpApp{
				ServerName: "weather", ToolName: "forecast", ResourceURI: "ui://weather/view.html",
				Result: json.RawMessage(`{"content":[]}`),
			}
			if !reflect.DeepEqual(got.McpApp, want) {
				t.Errorf("ToolCall.McpApp = %+v, want %+v", got.McpApp, want)
			}
		})
	}
}

func runningMcpAppMeta() map[string]any {
	return map[string]any{"kiro": map[string]any{"mcpApp": map[string]any{
		"serverName": "weather", "toolName": "forecast", "resourceUri": "ui://weather/view.html",
	}}}
}

// KAS's first frame of an auto-allowed call is a Running create naming the view, and its next may be the terminal
// one, so the create alone must reach the open call and the client.
func TestHandleToolCall_McpAppViewFromCreate(t *testing.T) {
	deps, _, events := newLineCaptureDeps()
	tr := New(rolesOf(deps))
	tr.HandleToolCall(t.Context(), "c1", mustJSON(t, map[string]any{
		"toolCallId": "tc-1", "title": "forecast", "kind": "other", "status": "in_progress",
		"_meta": runningMcpAppMeta(),
	}), FrameAttribution{})

	want := &marotte.ToolMcpAppView{ServerName: "weather", ToolName: "forecast", ResourceURI: "ui://weather/view.html"}
	open, ok := deps.turns.chats["c1"].OpenCallFor("tc-1")
	if !ok || !reflect.DeepEqual(open.Call.McpAppView, want) {
		t.Errorf("open call McpAppView = %+v (open %v), want %+v", open.Call.McpAppView, ok, want)
	}
	createdAt, progressAt := -1, -1
	for i, e := range *events {
		switch p := e.Payload.(type) {
		case marotte.EntryAppendedPayload:
			if p.Entry.Kind == marotte.EntryKindToolCall && createdAt < 0 {
				createdAt = i
			}
		case marotte.ToolProgressPayload:
			if reflect.DeepEqual(p.McpAppView, want) {
				progressAt = i
			}
		}
	}
	if progressAt < 0 || createdAt < 0 || progressAt < createdAt {
		t.Errorf("tool_call entry at %d, tool_progress with the view at %d: want the progress after the entry",
			createdAt, progressAt)
	}
}

// A running update names the view when the create did not, and the delta ships it once.
func TestToolCallUpdate_McpAppViewFromRunningFrames(t *testing.T) {
	tr, _, deps, events, chatID := primeToolCall(t)
	for range 2 {
		tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
			"toolCallId": "tc-1", "status": "in_progress", "_meta": runningMcpAppMeta(),
		}), FrameAttribution{})
	}
	shipped := 0
	for _, e := range *events {
		if p, ok := e.Payload.(marotte.ToolProgressPayload); ok && p.McpAppView != nil {
			shipped++
		}
	}
	if shipped != 1 {
		t.Errorf("tool_progress frames carrying mcp_app_view = %d, want 1", shipped)
	}
	got, ok := lastToolCallUpdate(t, deps, events)
	want := &marotte.ToolMcpAppView{ServerName: "weather", ToolName: "forecast", ResourceURI: "ui://weather/view.html"}
	if !ok || !reflect.DeepEqual(got.McpAppView, want) {
		t.Errorf("ToolCall.McpAppView = %+v, want %+v", got.McpAppView, want)
	}
}

func TestMcpAppFrom_KeepsOnlyAUIViewOfANamedServer(t *testing.T) {
	for name, in := range map[string]*acpMcpApp{
		"absent":      nil,
		"http_view":   {ServerName: "s", ResourceURI: "https://evil.example/view.html"},
		"no_scheme":   {ServerName: "s", ResourceURI: "view.html"},
		"no_server":   {ResourceURI: "ui://s/view.html"},
		"scheme_only": {ServerName: "s", ResourceURI: "ui://"},
	} {
		if got := mcpAppFrom(in); got != nil {
			t.Errorf("mcpAppFrom(%s) = %+v, want nil", name, got)
		}
	}
	got := mcpAppFrom(&acpMcpApp{ServerName: "s", ToolName: "t", ResourceURI: "ui://s/v", Result: json.RawMessage("null"), ResultOmitted: true})
	if got == nil || got.Result != nil || !got.ResultOmitted {
		t.Errorf("mcpAppFrom(omitted) = %+v, want a view with no result and ResultOmitted", got)
	}
}

func TestOffloadFrom_RefusesWhatIsNotAnOffloadedFile(t *testing.T) {
	for name, in := range map[string]*acpOutputTransformation{
		"absent":        nil,
		"other_kind":    {Kind: "clipped", AbsFilePath: "/a/b.txt", TotalChars: 1},
		"relative_path": {Kind: "offloaded", AbsFilePath: "b.txt", TotalChars: 1},
		"negative_size": {Kind: "offloaded", AbsFilePath: "/a/b.txt", TotalChars: -1},
	} {
		if got := offloadFrom(in); got != nil {
			t.Errorf("offloadFrom(%s) = %+v, want nil", name, got)
		}
	}
}

// TestHandleToolCallUpdate_ALateFailedStepResultKeepsItsError: a terminal update for a step whose
// turn already closed is filed with KAS's failure text, which a failed call can carry only as
// rawOutput's error member.
func TestHandleToolCallUpdate_ALateFailedStepResultKeepsItsError(t *testing.T) {
	deps, _ := newEventCaptureDeps()
	tr := New(rolesOf(deps))
	path := []string{"wf_1", "build"}
	attr := FrameAttribution{Step: true, RunID: "wf_1", NodePath: workflow.PathKey(path)}
	deps.RunNodeStart(t.Context(), &RunStep{RunID: attr.RunID, NodePath: attr.NodePath}, "c1")
	announceStepCall(t, tr, attr, "tc-late")
	deps.RunNodeComplete(t.Context(), attr.RunID, path, "completed", "")

	tr.HandleToolCallUpdate(t.Context(), "c1", mustJSON(t, map[string]any{
		"toolCallId": "tc-late",
		"status":     "failed",
		"rawOutput":  map[string]any{"error": "permission denied"},
	}), attr)

	late := deps.runBetween[runPathKey(attr.RunID, attr.NodePath)]
	if len(late) != 1 || late[0].Kind != marotte.EntryKindToolResult {
		t.Fatalf("filed after the close: %+v, want one tool_result", late)
	}
	if res := decodePayload[marotte.EntryToolResult](t, &late[0]); res.Output != "permission denied" {
		t.Errorf("late tool_result output = %q, want the failure text %q", res.Output, "permission denied")
	}
}

// TestLateStepResult_AFailedEditKeepsItsRawOutputText: a late failed step result whose text is
// only rawOutput.message keeps that text, and a refusal in it reads as a denial.
func TestLateStepResult_AFailedEditKeepsItsRawOutputText(t *testing.T) {
	deps, _ := newEventCaptureDeps()
	tr := New(rolesOf(deps))
	path := []string{"wf_1", "build"}
	attr := FrameAttribution{Step: true, RunID: "wf_1", NodePath: workflow.PathKey(path)}
	deps.RunNodeStart(t.Context(), &RunStep{RunID: attr.RunID, NodePath: attr.NodePath}, "c1")
	announceStepCall(t, tr, attr, "tc-late")
	deps.RunNodeComplete(t.Context(), attr.RunID, path, "completed", "")

	tr.HandleToolCallUpdate(t.Context(), "c1", mustJSON(t, map[string]any{
		"toolCallId": "tc-late",
		"kind":       "edit",
		"status":     "failed",
		"rawOutput":  map[string]any{"message": notLoadedRefusal},
	}), attr)

	late := deps.runBetween[runPathKey(attr.RunID, attr.NodePath)]
	if len(late) != 1 || late[0].Kind != marotte.EntryKindToolResult {
		t.Fatalf("filed after the close: %+v, want one tool_result", late)
	}
	res := decodePayload[marotte.EntryToolResult](t, &late[0])
	if res.Output != notLoadedRefusal {
		t.Errorf("late tool_result output = %q, want the refusal text %q", res.Output, notLoadedRefusal)
	}
	if res.Denial == nil || res.Denial.Basis != marotte.DenialNotLoaded {
		t.Errorf("late tool_result denial = %+v, want basis %q", res.Denial, marotte.DenialNotLoaded)
	}
}

// createdCall is the tool_call entry one create frame sealed, as the client reads it.
func createdCall(t *testing.T, frame map[string]any) marotte.ToolCall {
	t.Helper()
	deps, _, events := newLineCaptureDeps()
	tr := New(rolesOf(deps))
	tr.HandleToolCall(t.Context(), "c1", mustJSON(t, frame), FrameAttribution{})
	got, _ := foldToolCallUpdates(t, marotte.ToolCall{}, events)
	if got.ID == "" {
		t.Fatal("the create frame sealed no tool_call entry")
	}
	return drawnCard(t, got)
}

func TestHandleToolCall_MCPIdentityFromServerName(t *testing.T) {
	got := createdCall(t, map[string]any{
		"toolCallId": "tc-1",
		"title":      "@probe/echo_text",
		"kind":       "other",
		"status":     "pending",
		"rawInput":   map[string]any{"tool_id": "probe::echo_text", "arguments": map[string]any{}},
		"_meta":      map[string]any{"kiro": map[string]any{"serverName": "probe", "toolOrigin": "default"}},
	})
	want := &marotte.MCPToolIdentity{ServerName: "probe", ToolName: "echo_text"}
	if !reflect.DeepEqual(got.MCP, want) {
		t.Errorf("tool_call entry mcp = %+v, want %+v", got.MCP, want)
	}
}

// The model writes tool_id, so it names no server: only KAS's stamp does.
func TestHandleToolCall_ToolIDAloneNamesNoServer(t *testing.T) {
	got := createdCall(t, map[string]any{
		"toolCallId": "tc-1",
		"title":      "Tool Call",
		"kind":       "other",
		"status":     "pending",
		"rawInput":   map[string]any{"tool_id": "github::create_issue", "arguments": map[string]any{}},
	})
	if got.MCP != nil {
		t.Errorf("tool_call entry mcp = %+v, want none for a tool_id with no serverName", got.MCP)
	}
}

// openCall seals one create frame on an event-capturing translator and clears the stream, so the next update is
// observed in isolation.
func openCall(t *testing.T, frame map[string]any) (*Translator, *lineDeps, *[]marotte.ServerEvent) {
	t.Helper()
	deps, _, events := newLineCaptureDeps()
	tr := New(rolesOf(deps))
	tr.HandleToolCall(t.Context(), "c1", mustJSON(t, frame), FrameAttribution{})
	stashCreatedThenClear(t, deps, events)
	return tr, deps, events
}

// lastProgress is the newest tool_progress payload in the stream.
func lastProgress(t *testing.T, events *[]marotte.ServerEvent) marotte.ToolProgressPayload {
	t.Helper()
	for i := range slices.Backward(*events) {
		if p, ok := (*events)[i].Payload.(marotte.ToolProgressPayload); ok {
			return p
		}
	}
	t.Fatal("no tool_progress frame emitted")
	return marotte.ToolProgressPayload{}
}

// lastResult is the newest tool_result entry in the stream.
func lastResult(t *testing.T, events *[]marotte.ServerEvent) marotte.EntryToolResult {
	t.Helper()
	for i := range slices.Backward(*events) {
		if p, ok := (*events)[i].Payload.(marotte.EntryAppendedPayload); ok && p.Entry.Kind == marotte.EntryKindToolResult {
			return decodePayload[marotte.EntryToolResult](t, &p.Entry)
		}
	}
	t.Fatal("no tool_result entry emitted")
	return marotte.EntryToolResult{}
}

// KAS's fs_append streams {path} as the create, then sends the whole arguments on the kind-less pending update
// before the approval, with a path-less placeholder diff.
func TestHandleToolCallUpdate_AdoptsRevisedRawInput(t *testing.T) {
	tr, deps, events := openCall(t, map[string]any{
		"toolCallId": "tc-1", "title": "Append to notes.txt", "kind": "edit", "status": "in_progress",
		"rawInput": map[string]any{"path": "/work/notes.txt"},
	})
	full := `{"path":"/work/notes.txt","text":"one more line\n"}`
	tr.HandleToolCallUpdate(t.Context(), "c1", mustJSON(t, map[string]any{
		"toolCallId": "tc-1", "status": "pending",
		"rawInput": json.RawMessage(full),
		"content":  []map[string]any{{"type": "diff", "path": "", "oldText": "", "newText": ""}},
	}), FrameAttribution{})

	if got := lastProgress(t, events).Input; string(got) != full {
		t.Errorf("tool_progress input = %s, want %s", got, full)
	}
	got, _ := lastToolCallUpdate(t, deps, events)
	if string(got.Input) != full {
		t.Errorf("open call input = %s, want %s", got.Input, full)
	}
	if len(got.Diffs) != 0 {
		t.Errorf("diffs = %+v, want none from the path-less placeholder", got.Diffs)
	}
	if changed := closedChangedFiles(t, deps.baseDeps, "c1"); len(changed) != 0 {
		t.Errorf("ChangedFiles = %v, want empty", changed)
	}
}

// str_replace's create carries {path, oldStr, newStr}; replace_all arrives only on the update.
func TestHandleToolCallUpdate_ReplaceAllReachesInput(t *testing.T) {
	tr, deps, events := openCall(t, map[string]any{
		"toolCallId": "tc-1", "title": "Edit a.go", "kind": "edit", "status": "in_progress",
		"rawInput": map[string]any{"path": "/work/a.go", "oldStr": "x", "newStr": "y"},
	})
	full := `{"path":"/work/a.go","oldStr":"x","newStr":"y","replace_all":true}`
	tr.HandleToolCallUpdate(t.Context(), "c1", mustJSON(t, map[string]any{
		"toolCallId": "tc-1", "status": "pending", "rawInput": json.RawMessage(full),
	}), FrameAttribution{})

	got, _ := lastToolCallUpdate(t, deps, events)
	if string(got.Input) != full {
		t.Errorf("open call input = %s, want %s", got.Input, full)
	}
}

// An update with no arguments to offer keeps the held input: KAS's stream-error path sends {} for a call aborted
// before its args landed.
func TestHandleToolCallUpdate_EmptyRawInputKeepsInput(t *testing.T) {
	const held = `{"path":"/work/notes.txt"}`
	for name, raw := range map[string]any{
		"absent": nil,
		"null":   json.RawMessage("null"),
		"empty":  json.RawMessage("{}"),
	} {
		t.Run(name, func(t *testing.T) {
			tr, deps, events := openCall(t, map[string]any{
				"toolCallId": "tc-1", "kind": "edit", "status": "in_progress", "rawInput": json.RawMessage(held),
			})
			frame := map[string]any{"toolCallId": "tc-1", "status": "pending"}
			if raw != nil {
				frame["rawInput"] = raw
			}
			tr.HandleToolCallUpdate(t.Context(), "c1", mustJSON(t, frame), FrameAttribution{})

			if got := lastProgress(t, events).Input; got != nil {
				t.Errorf("tool_progress input = %s, want none", got)
			}
			got, _ := lastToolCallUpdate(t, deps, events)
			if string(got.Input) != held {
				t.Errorf("open call input = %s, want the held %s", got.Input, held)
			}
		})
	}
}

// The tool_result carries input only when an update revised the create's, so "absent means unchanged" holds and
// the common call stores its input once.
func TestToolResult_CarriesInputOnlyWhenRevised(t *testing.T) {
	const created = `{"path":"/work/notes.txt"}`
	const revised = `{"path":"/work/notes.txt","text":"x"}`
	for _, tt := range []struct {
		name, update, want string
	}{
		{name: "revised", update: revised, want: revised},
		{name: "unchanged", update: created},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tr, _, events := openCall(t, map[string]any{
				"toolCallId": "tc-1", "kind": "edit", "status": "in_progress", "rawInput": json.RawMessage(created),
			})
			tr.HandleToolCallUpdate(t.Context(), "c1", mustJSON(t, map[string]any{
				"toolCallId": "tc-1", "status": "completed", "rawInput": json.RawMessage(tt.update),
			}), FrameAttribution{})
			if got := lastResult(t, events).Input; string(got) != tt.want {
				t.Errorf("tool_result input = %s, want %q", got, tt.want)
			}
		})
	}
}

// A str_replace that fails after reading the file settles with KAS's diff of the whole file against "", a write that
// never happened; the card would draw the file as deleted once reloaded.
func TestHandleToolCallUpdate_AFailedEditContributesNoDiff(t *testing.T) {
	tr, deps, events := openCall(t, map[string]any{
		"toolCallId": "tc-1", "title": "Edit a.go", "kind": "edit", "status": "in_progress",
		"rawInput": map[string]any{"path": "/work/a.go", "oldStr": "missing", "newStr": "y"},
	})
	tr.HandleToolCallUpdate(t.Context(), "c1", mustJSON(t, map[string]any{
		"toolCallId": "tc-1", "status": "failed",
		"rawOutput": "oldStr was not found in /work/a.go",
		"content":   []map[string]any{{"type": "diff", "path": "/work/a.go", "oldText": "package a\n\nfunc A() {}\n", "newText": ""}},
	}), FrameAttribution{})

	if got := lastResult(t, events); len(got.Diffs) != 0 {
		t.Errorf("tool_result diffs = %+v, want none from a failed edit", got.Diffs)
	}
	if changed := closedChangedFiles(t, deps.baseDeps, "c1"); len(changed) != 0 {
		t.Errorf("ChangedFiles = %v, want empty", changed)
	}
}

// KAS reports a sub-agent stopped at its turn limit `completed`, with the stop in _meta.kiro.stopReason.
func TestHandleToolCallUpdate_ADelegateStoppedAtItsTurnLimitSettlesFailed(t *testing.T) {
	for _, tt := range []struct {
		name, stop string
		want       marotte.ToolStatus
	}{
		{name: "turn limit", stop: "max_turn_requests", want: marotte.ToolFailed},
		{name: "report cut off", stop: "max_tokens", want: marotte.ToolCompleted},
		{name: "a clean end", want: marotte.ToolCompleted},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tr, _, events := openCall(t, map[string]any{
				"toolCallId": "tc-1", "title": "invokeSubAgent", "kind": "other", "status": "in_progress",
				"_meta": map[string]any{"kiro": map[string]any{"kind": "agent-subtask", "agentSubtaskId": "sub-1"}},
			})
			kiro := map[string]any{"kind": "agent-subtask", "agentSubtaskId": "sub-1"}
			if tt.stop != "" {
				kiro["stopReason"] = tt.stop
			}
			tr.HandleToolCallUpdate(t.Context(), "c1", mustJSON(t, map[string]any{
				"toolCallId": "tc-1", "status": "completed",
				"rawOutput": "Sub-agent 'x' stopped at its turn limit. Its work is NOT done.",
				"_meta":     map[string]any{"kiro": kiro},
			}), FrameAttribution{})
			res := lastResult(t, events)
			if res.Status != tt.want || res.DelegateStop != tt.stop {
				t.Errorf("tool_result status, delegate_stop = %q, %q; want %q, %q", res.Status, res.DelegateStop, tt.want, tt.stop)
			}
		})
	}
}

// A step's late sub-agent result is graded like a live one.
func TestLateStepResult_ADelegatesStopGradesTheLateResult(t *testing.T) {
	deps, _ := newEventCaptureDeps()
	tr := New(rolesOf(deps))
	path := []string{"wf_1", "build"}
	attr := FrameAttribution{Step: true, RunID: "wf_1", NodePath: workflow.PathKey(path)}
	deps.RunNodeStart(t.Context(), &RunStep{RunID: attr.RunID, NodePath: attr.NodePath}, "c1")
	announceStepCall(t, tr, attr, "tc-late")
	deps.RunNodeComplete(t.Context(), attr.RunID, path, "completed", "")

	tr.HandleToolCallUpdate(t.Context(), "c1", mustJSON(t, map[string]any{
		"toolCallId": "tc-late", "status": "completed", "rawOutput": "The model refused.",
		"_meta": map[string]any{"kiro": map[string]any{"stopReason": "refusal"}},
	}), attr)

	late := deps.runBetween[runPathKey(attr.RunID, attr.NodePath)]
	if len(late) != 1 || late[0].Kind != marotte.EntryKindToolResult {
		t.Fatalf("filed after the close: %+v, want one tool_result", late)
	}
	res := decodePayload[marotte.EntryToolResult](t, &late[0])
	if res.Status != marotte.ToolFailed || res.DelegateStop != "refusal" {
		t.Errorf("late tool_result status, delegate_stop = %q, %q; want failed, refusal", res.Status, res.DelegateStop)
	}
}

// refusedDelegateUpdate is the one frame kiro-cli 3.8.0 sends live for an invoke_sub_agent a PreToolUse hook refused,
// recorded over ACP: no tool_call create comes before it, and its subtask stamp is the call's own id.
func refusedDelegateUpdate(t *testing.T) []byte {
	t.Helper()
	return mustJSON(t, map[string]any{
		"toolCallId": "toolu_refused",
		"title":      "Sub-agent execution",
		"status":     "failed",
		"rawInput":   map[string]any{"name": "semantic_reviewer", "prompt": "Reply with the single word: pong"},
		"rawOutput": "Tool \"invoke_sub_agent\" was intercepted by PreToolUse hooks before execution.\n\n" +
			"Each <HOOK_INSTRUCTION> block below is a separate request that you must address:\n\n" +
			"PROBE-REFUSE-6T: scratch hook refused this call on purpose\n" + interceptClose,
		"_meta": map[string]any{"kiro": map[string]any{"kind": "agent-subtask", "agentSubtaskId": "toolu_refused"}},
	})
}

// TestToolCallUpdate_FilesAnUnannouncedHookRefusal pins that a hook-refused call kiro-cli never announced is filed
// as the session replay files it: an ordinary call in the issuer's lane, with no subtask, and its failed result
// carrying the hook refusal. A repeat of the frame files nothing more.
func TestToolCallUpdate_FilesAnUnannouncedHookRefusal(t *testing.T) {
	tr, _, _, events, chatID := primeToolCall(t)
	tr.HandleToolCallUpdate(t.Context(), chatID, refusedDelegateUpdate(t), FrameAttribution{})
	tr.HandleToolCallUpdate(t.Context(), chatID, refusedDelegateUpdate(t), FrameAttribution{})
	var calls []marotte.EntryToolCall
	var results []marotte.EntryToolResult
	for _, e := range *events {
		p, ok := e.Payload.(marotte.EntryAppendedPayload)
		if !ok {
			continue
		}
		switch p.Entry.Kind {
		case marotte.EntryKindToolCall:
			if p.Entry.Lane != "" {
				t.Errorf("tool_call lane = %q, want the issuer's lane %q", p.Entry.Lane, "")
			}
			calls = append(calls, decodePayload[marotte.EntryToolCall](t, &p.Entry))
		case marotte.EntryKindToolResult:
			results = append(results, decodePayload[marotte.EntryToolResult](t, &p.Entry))
		default:
		}
	}
	if len(calls) != 1 || len(results) != 1 {
		t.Fatalf("filed %d tool_call and %d tool_result entries, want 1 of each", len(calls), len(results))
	}
	if c := calls[0]; c.ID != "toolu_refused" || c.AgentSubtaskID != "" {
		t.Errorf("tool_call id %q subtask %q, want toolu_refused with no subtask", c.ID, c.AgentSubtaskID)
	}
	r := results[0]
	if r.Status != marotte.ToolFailed || r.HookRefusal == nil ||
		r.HookRefusal.Hook != "PROBE-REFUSE-6T: scratch hook refused this call on purpose" {
		t.Errorf("tool_result status %q hook refusal %+v, want failed with the probe hook's line", r.Status, r.HookRefusal)
	}
}

// TestToolCallUpdate_DropsAnUnannouncedFailure pins that an update for a call this turn never saw, which no hook
// refused, still files nothing.
func TestToolCallUpdate_DropsAnUnannouncedFailure(t *testing.T) {
	tr, _, _, events, chatID := primeToolCall(t)
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "toolu_unknown",
		"status":     "failed",
		"rawOutput":  "Sub-agent execution failed: Too many requests, client has been throttled.",
	}), FrameAttribution{})
	for _, e := range *events {
		if p, ok := e.Payload.(marotte.EntryAppendedPayload); ok {
			t.Errorf("filed a %s entry for an unannounced failure no hook refused", p.Entry.Kind)
		}
	}
}

// interceptOf is kiro-cli's intercept text for tool, refused by a guard naming itself.
func interceptOf(tool string) string {
	return "Tool \"" + tool + "\" was intercepted by PreToolUse hooks before execution.\n\n" +
		"Each <HOOK_INSTRUCTION> block below is a separate request that you must address:\n\n" +
		"destructive-guard: blocked [git-commit] no marker\n" + interceptClose
}

// interceptClose is kiro-cli 3.8.0's closing paragraph of every intercept text.
const interceptClose = "\n\nThe tool was NOT executed. Address each hook instruction, then decide whether to proceed with " +
	"the original tool call, modify your approach, or take a different action. If the instructions show an " +
	"ExitCode that is not 0, it means that the hook failed and you should not process with the origin tool call."

// appendedEntries is the entries a capture's events appended, in order.
func appendedEntries(events *[]marotte.ServerEvent) []marotte.Entry {
	var out []marotte.Entry
	for _, e := range *events {
		if p, ok := e.Payload.(marotte.EntryAppendedPayload); ok {
			out = append(out, p.Entry)
		}
	}
	return out
}

// TestToolCallUpdate_ADiagnosticBlockHidesNoRawOutputRefusal pins that a refusal in rawOutput.message is read off its
// own field when a content block carries other text, and that field is the result's output.
func TestToolCallUpdate_ADiagnosticBlockHidesNoRawOutputRefusal(t *testing.T) {
	tr, _, _, events, chatID := primeToolCall(t)
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "toolu_wf", "title": "Run Workflow", "status": "failed",
		"rawOutput": map[string]any{"message": interceptOf("run_workflow")},
		"content":   []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "diagnostic"}}},
	}), FrameAttribution{})
	got := appendedEntries(events)
	if len(got) != 2 || got[0].Kind != marotte.EntryKindToolCall || got[1].Kind != marotte.EntryKindToolResult {
		t.Fatalf("appended %d entries, want the refused call and its result", len(got))
	}
	call := decodePayload[marotte.EntryToolCall](t, &got[0])
	if call.Kind != marotte.ToolKindOther {
		t.Errorf("tool_call kind = %q, want the create default %q", call.Kind, marotte.ToolKindOther)
	}
	res := decodePayload[marotte.EntryToolResult](t, &got[1])
	if res.HookRefusal == nil || res.HookRefusal.Hook != "destructive-guard [git-commit]" || res.Output != interceptOf("run_workflow") {
		t.Errorf("tool_result refusal %+v output %q, want the guard and the intercept text", res.HookRefusal, res.Output)
	}
}

// TestToolCallUpdate_AStopBeforeTheRefusalKeepsIt pins that an announced call a Stop regrades aborted keeps the refusal
// its failed intercept stated.
func TestToolCallUpdate_AStopBeforeTheRefusalKeepsIt(t *testing.T) {
	deps, _, events := newLineCaptureDeps()
	tr := New(rolesOf(deps))
	chatID := marotte.ChatID("c1")
	tr.HandleToolCall(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "tc-1", "title": "Run Command", "kind": "execute", "status": "pending",
	}), FrameAttribution{})
	turn, _ := deps.OwnTurn(chatID)
	deps.stopped = map[string]marotte.TurnStopCause{turn.ID(): marotte.TurnStopReader}
	*events = nil
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "tc-1", "status": "failed", "rawOutput": interceptOf("execute_bash"),
	}), FrameAttribution{})
	got := appendedEntries(events)
	if len(got) != 1 {
		t.Fatalf("appended %d entries, want the result", len(got))
	}
	res := decodePayload[marotte.EntryToolResult](t, &got[0])
	if res.Status != marotte.ToolAborted || res.HookRefusal == nil {
		t.Errorf("tool_result status %q refusal %+v, want aborted with the refusal", res.Status, res.HookRefusal)
	}
}

// TestToolCallUpdate_RefusalNamesTheCallsTool pins that an intercept naming another tool, or arriving on a call that
// reached a terminal, is no refusal of that call.
func TestToolCallUpdate_RefusalNamesTheCallsTool(t *testing.T) {
	cases := []struct {
		name    string
		content []any
		output  string
	}{
		{name: "an edit intercept on a command", output: interceptOf("str_replace")},
		{
			name:    "a shell intercept on a command that ran",
			output:  interceptOf("execute_bash"),
			content: []any{map[string]any{"type": "terminal", "terminalId": "term-1"}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			deps, _, events := newLineCaptureDeps()
			tr := New(rolesOf(deps))
			chatID := marotte.ChatID("c1")
			tr.HandleToolCall(t.Context(), chatID, mustJSON(t, map[string]any{
				"toolCallId": "tc-1", "title": "Run Command", "kind": "execute", "status": "pending",
			}), FrameAttribution{})
			*events = nil
			tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
				"toolCallId": "tc-1", "status": "failed", "rawOutput": c.output, "content": c.content,
			}), FrameAttribution{})
			got := appendedEntries(events)
			if len(got) != 1 || got[0].Kind != marotte.EntryKindToolResult {
				t.Fatalf("appended %d entries, want exactly the call's one ordinary result", len(got))
			}
			if res := decodePayload[marotte.EntryToolResult](t, &got[0]); res.HookRefusal != nil || res.Status != marotte.ToolFailed {
				t.Errorf("tool_result status %q refusal %+v, want failed with none", res.Status, res.HookRefusal)
			}
		})
	}
}

// TestToolCallUpdate_DropsAnUnannouncedRefusalWithNoID pins that a frame with no call id files nothing.
func TestToolCallUpdate_DropsAnUnannouncedRefusalWithNoID(t *testing.T) {
	tr, _, _, events, chatID := primeToolCall(t)
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"status": "failed", "rawOutput": interceptOf("run_workflow"),
	}), FrameAttribution{})
	if got := appendedEntries(events); len(got) != 0 {
		t.Errorf("appended %d entries for an id-less frame, want none", len(got))
	}
}

// TestLateStepResult_FilesALateRefusalWithItsCall pins that a refused launch whose step turn closed first is filed with
// its call after the close, once.
func TestLateStepResult_FilesALateRefusalWithItsCall(t *testing.T) {
	deps, _ := newEventCaptureDeps()
	tr := New(rolesOf(deps))
	path := []string{"wf_1", "build"}
	attr := FrameAttribution{Step: true, RunID: "wf_1", NodePath: workflow.PathKey(path)}
	deps.RunNodeStart(t.Context(), &RunStep{RunID: attr.RunID, NodePath: attr.NodePath}, "c1")
	deps.RunNodeComplete(t.Context(), attr.RunID, path, "completed", "")
	frame := mustJSON(t, map[string]any{
		"toolCallId": "toolu_wf", "title": "Run Workflow", "status": "failed", "rawOutput": interceptOf("run_workflow"),
	})
	tr.HandleToolCallUpdate(t.Context(), "c1", frame, attr)
	late := deps.runBetween[runPathKey(attr.RunID, attr.NodePath)]
	if len(late) != 2 || late[0].Kind != marotte.EntryKindToolCall || late[1].Kind != marotte.EntryKindToolResult {
		t.Fatalf("filed after the close: %+v, want the call and its result", late)
	}
	if res := decodePayload[marotte.EntryToolResult](t, &late[1]); res.HookRefusal == nil {
		t.Errorf("late tool_result carries no refusal")
	}
}

// TestToolCallUpdate_FilesAnUnannouncedRefusalInItsIssuersLane pins that a refusal stamped with a delegate's lane files
// in that lane, as the replay files it.
func TestToolCallUpdate_FilesAnUnannouncedRefusalInItsIssuersLane(t *testing.T) {
	tr, _, _, events, chatID := primeToolCall(t)
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "toolu_wf", "title": "Run Workflow", "status": "failed", "rawOutput": interceptOf("run_workflow"),
		"_meta": map[string]any{"kiro": map[string]any{"agentSubtaskId": "sub-9"}},
	}), FrameAttribution{})
	got := appendedEntries(events)
	var lanes []string
	for _, e := range got {
		if e.Kind == marotte.EntryKindToolCall || e.Kind == marotte.EntryKindToolResult {
			lanes = append(lanes, e.Lane)
		}
	}
	if !slices.Equal(lanes, []string{"sub-9", "sub-9"}) {
		t.Errorf("tool entry lanes = %v, want the call and result in sub-9", lanes)
	}
}

// announceStepCall sends call id's in-progress create for the step, so the step's close aborts it and a late result
// has a call to settle.
func announceStepCall(t *testing.T, tr *Translator, attr FrameAttribution, id string) {
	t.Helper()
	tr.HandleToolCall(t.Context(), "c1", mustJSON(t, map[string]any{"toolCallId": id, "status": "in_progress"}), attr)
}

// staleTurnDeps answers the chat's turn even after its close, as a fold that read its turn just before a close does.
type staleTurnDeps struct {
	*baseDeps
	turn *turnlog.Turn
}

func (d *staleTurnDeps) OwnTurn(marotte.ChatID) (*turnlog.Turn, bool) { return d.turn, d.turn != nil }

// TestToolCallUpdate_AResultTheCloseBeatFilesLate pins that a result read by a turn already closed, as a stale OwnTurn
// answers it, files after the close, replacing the close's abort, instead of being dropped.
func TestToolCallUpdate_AResultTheCloseBeatFilesLate(t *testing.T) {
	base, _ := newEventCaptureDeps()
	deps := &staleTurnDeps{baseDeps: base}
	tr := New(rolesOf(deps))
	chatID := marotte.ChatID("c1")
	tr.HandleToolCall(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "tc-1", "title": "Run Command", "kind": "execute", "status": "in_progress",
	}), FrameAttribution{})
	deps.turn, _ = base.OwnTurn(chatID)
	if _, err := deps.turn.Close(t.Context(), marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}); err != nil {
		t.Fatal(err)
	}
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "tc-1", "status": "completed", "rawOutput": "done",
	}), FrameAttribution{})
	var results []marotte.EntryToolResult
	for _, e := range base.turns.chatLog[chatID] {
		if e.Kind == marotte.EntryKindToolResult {
			results = append(results, decodePayload[marotte.EntryToolResult](t, &e))
		}
	}
	if len(results) != 2 || !results[0].Provisional || results[1].Status != marotte.ToolCompleted {
		t.Errorf("results = %+v, want the close's abort and the completion", results)
	}
}

// TestToolCallUpdate_AReusedIDsFrameBelongsToTheNewestTurn pins that a live frame for a call id two turns hold
// belongs to the newer: its open call takes the frame, the older turn's late completion too since a live frame names
// no turn, a repeat of its final result files nothing, and the older turn's card keeps its close's abort.
func TestToolCallUpdate_AReusedIDsFrameBelongsToTheNewestTurn(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outputs []string
		want    []string
	}{
		{name: "a repeat after the newer final", outputs: []string{"two", "two", "one-done"}, want: []string{"two"}},
		{name: "the older completion while the newer call runs", outputs: []string{"one-done", "two"}, want: []string{"one-done"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, _ := newEventCaptureDeps()
			tr := New(rolesOf(base))
			chatID := marotte.ChatID("c1")
			create := mustJSON(t, map[string]any{
				"toolCallId": "tc-1", "title": "Run Command", "kind": "execute", "status": "in_progress",
			})
			tr.HandleToolCall(t.Context(), chatID, create, FrameAttribution{})
			older, _ := base.OwnTurn(chatID)
			if _, err := older.Close(t.Context(), marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}); err != nil {
				t.Fatal(err)
			}
			tr.HandleToolCall(t.Context(), chatID, create, FrameAttribution{})
			newer, _ := base.OwnTurn(chatID)
			for _, out := range tc.outputs {
				tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
					"toolCallId": "tc-1", "status": "completed", "rawOutput": out,
				}), FrameAttribution{})
			}
			results := map[string][]marotte.EntryToolResult{}
			for _, e := range base.turns.chatLog[chatID] {
				if e.Kind == marotte.EntryKindToolResult {
					results[e.Turn] = append(results[e.Turn], decodePayload[marotte.EntryToolResult](t, &e))
				}
			}
			if got := results[older.ID()]; len(got) != 1 || !got[0].Provisional {
				t.Errorf("older turn's results = %+v, want only the close's abort", got)
			}
			var outputs []string
			for _, r := range results[newer.ID()] {
				outputs = append(outputs, r.Output)
			}
			if !slices.Equal(outputs, tc.want) {
				t.Errorf("newer turn's outputs = %q, want %q", outputs, tc.want)
			}
		})
	}
}

// TestToolCallUpdate_AnOlderTurnsCallTakesNothingFromTheOpenTurn pins live frames for a call id only an older turn
// holds, arriving while a newer turn is open: a progress terminal and completion after its final file nothing on the
// newer turn; an intercept refusing another tool than an aborted create leaves that abort; a refusal after the older
// call's final files nothing, the frame naming no turn to file it in.
func TestToolCallUpdate_AnOlderTurnsCallTakesNothingFromTheOpenTurn(t *testing.T) {
	completed := map[string]any{"toolCallId": "tc-1", "status": "completed", "rawOutput": "done"}
	for _, tc := range []struct {
		name string
		// older is the older turn's frames after its create; later is the frames after the newer turn opens.
		older, later []map[string]any
		olderWant    []marotte.ToolStatus
	}{
		{
			name:  "progress and a completion after the final",
			older: []map[string]any{completed},
			later: []map[string]any{
				{"toolCallId": "tc-1", "status": "in_progress", "content": []any{map[string]any{"type": "terminal", "terminalId": "term-1"}}},
				{"toolCallId": "tc-1", "status": "completed", "rawOutput": "repeat-or-new"},
			},
			olderWant: []marotte.ToolStatus{marotte.ToolCompleted},
		},
		{
			name:      "another tool's refusal after the close's abort",
			later:     []map[string]any{{"toolCallId": "tc-1", "status": "failed", "rawOutput": interceptOf("execute")}},
			olderWant: []marotte.ToolStatus{marotte.ToolAborted},
		},
		{
			name:      "a refusal after the final",
			older:     []map[string]any{completed},
			later:     []map[string]any{{"toolCallId": "tc-1", "status": "failed", "rawOutput": interceptOf("execute")}},
			olderWant: []marotte.ToolStatus{marotte.ToolCompleted},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, _ := newEventCaptureDeps()
			tr := New(rolesOf(base))
			chatID := marotte.ChatID("c1")
			create := func(id string) []byte {
				return mustJSON(t, map[string]any{"toolCallId": id, "title": "Run", "kind": "execute", "status": "in_progress"})
			}
			tr.HandleToolCall(t.Context(), chatID, create("tc-1"), FrameAttribution{})
			for _, f := range tc.older {
				tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, f), FrameAttribution{})
			}
			older, _ := base.OwnTurn(chatID)
			if _, err := older.Close(t.Context(), marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}); err != nil {
				t.Fatal(err)
			}
			tr.HandleToolCall(t.Context(), chatID, create("other"), FrameAttribution{})
			newer, _ := base.OwnTurn(chatID)
			for _, f := range tc.later {
				tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, f), FrameAttribution{})
			}
			var olderGot []marotte.ToolStatus
			for _, e := range base.turns.chatLog[chatID] {
				switch {
				case e.Turn == newer.ID() && e.ID != "other":
					t.Errorf("the newer turn filed %s %s", e.Kind, e.ID)
				case e.Turn == older.ID() && e.Kind == marotte.EntryKindToolResult:
					olderGot = append(olderGot, decodePayload[marotte.EntryToolResult](t, &e).Status)
				}
			}
			if !slices.Equal(olderGot, tc.olderWant) {
				t.Errorf("older turn's result statuses = %v, want %v", olderGot, tc.olderWant)
			}
		})
	}
}

// TestToolCallUpdate_EvidenceBeforeAnyCreateRefusesNothing pins that a terminal id on a create-less update is filed as
// the call's tool_ran, so a failed intercept that follows is no refusal of a call that ran.
func TestToolCallUpdate_EvidenceBeforeAnyCreateRefusesNothing(t *testing.T) {
	tr, _, _, events, chatID := primeToolCall(t)
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "toolu_ran", "status": "in_progress",
		"content": []any{map[string]any{"type": "terminal", "terminalId": "term-1"}},
	}), FrameAttribution{})
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "toolu_ran", "status": "failed", "rawOutput": interceptOf("execute_bash"),
	}), FrameAttribution{})
	if got := appendedEntries(events); len(got) != 1 || got[0].Kind != marotte.EntryKindToolRan {
		t.Errorf("appended %+v, want only the call's tool_ran", got)
	}
}

// TestLateStepResult_EvidenceOnProgressOutlivesTheClose pins that a terminal id on an announced call's progress is kept
// through the step's close, so a late intercept files no refusal for it.
func TestLateStepResult_EvidenceOnProgressOutlivesTheClose(t *testing.T) {
	deps, _ := newEventCaptureDeps()
	tr := New(rolesOf(deps))
	path := []string{"wf_1", "build"}
	attr := FrameAttribution{Step: true, RunID: "wf_1", NodePath: workflow.PathKey(path)}
	deps.RunNodeStart(t.Context(), &RunStep{RunID: attr.RunID, NodePath: attr.NodePath}, "c1")
	tr.HandleToolCall(t.Context(), "c1", mustJSON(t, map[string]any{
		"toolCallId": "tc-late", "title": "Run Command", "kind": "execute", "status": "in_progress",
	}), attr)
	tr.HandleToolCallUpdate(t.Context(), "c1", mustJSON(t, map[string]any{
		"toolCallId": "tc-late", "status": "in_progress",
		"content": []any{map[string]any{"type": "terminal", "terminalId": "term-1"}},
	}), attr)
	deps.RunNodeComplete(t.Context(), attr.RunID, path, "completed", "")
	tr.HandleToolCallUpdate(t.Context(), "c1", mustJSON(t, map[string]any{
		"toolCallId": "tc-late", "status": "failed", "rawOutput": interceptOf("execute_bash"),
	}), attr)
	for _, e := range deps.runBetween[runPathKey(attr.RunID, attr.NodePath)] {
		if e.Kind == marotte.EntryKindToolCall {
			t.Error("a late intercept filed a second card for an announced call")
		}
		if res := decodePayload[marotte.EntryToolResult](t, &e); e.Kind == marotte.EntryKindToolResult && res.HookRefusal != nil {
			t.Errorf("late result hook_refusal = %+v, want none for a call that ran", res.HookRefusal)
		}
	}
}

// TestLateStepResult_AnIDLessLateFrameFilesNothing pins that a step's late terminal frame with no call id files no
// ":result" entry.
func TestLateStepResult_AnIDLessLateFrameFilesNothing(t *testing.T) {
	deps, _ := newEventCaptureDeps()
	tr := New(rolesOf(deps))
	path := []string{"wf_1", "build"}
	attr := FrameAttribution{Step: true, RunID: "wf_1", NodePath: workflow.PathKey(path)}
	deps.RunNodeStart(t.Context(), &RunStep{RunID: attr.RunID, NodePath: attr.NodePath}, "c1")
	deps.RunNodeComplete(t.Context(), attr.RunID, path, "completed", "")
	tr.HandleToolCallUpdate(t.Context(), "c1", mustJSON(t, map[string]any{"status": "failed", "rawOutput": "boom"}), attr)
	if late := deps.runBetween[runPathKey(attr.RunID, attr.NodePath)]; len(late) != 0 {
		t.Errorf("filed %+v after the close, want nothing for an id-less frame", late)
	}
}

// closingDeps closes its turn when the fold records a completed edit's lines, which runs after the update read the
// open call and before its result files: the order a turn_end racing the result takes.
type closingDeps struct {
	*baseDeps
	t    *testing.T
	turn *turnlog.Turn
}

func (d *closingDeps) RecordFromDiffs(marotte.ChatID, []marotte.ToolDiff, int, string) {
	if _, err := d.turn.Close(d.t.Context(), marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}); err != nil {
		d.t.Fatal(err)
	}
}

// TestToolCallUpdate_AResultACloseRacesFilesOverItsAbort pins the retry of a result whose turn closed after the
// update read its open call: the completion replaces the close's abort.
func TestToolCallUpdate_AResultACloseRacesFilesOverItsAbort(t *testing.T) {
	base, _ := newEventCaptureDeps()
	deps := &closingDeps{baseDeps: base, t: t}
	tr := New(rolesOf(deps))
	chatID := marotte.ChatID("c1")
	tr.HandleToolCall(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "tc-1", "title": "Edit a.go", "kind": "edit", "status": "in_progress",
	}), FrameAttribution{})
	deps.turn, _ = base.OwnTurn(chatID)
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "tc-1", "status": "completed",
		"content": []map[string]any{{"type": "diff", "path": "a.go", "oldText": "a", "newText": "b"}},
	}), FrameAttribution{})
	var results []marotte.EntryToolResult
	for _, e := range base.turns.chatLog[chatID] {
		if e.Kind == marotte.EntryKindToolResult {
			results = append(results, decodePayload[marotte.EntryToolResult](t, &e))
		}
	}
	if len(results) != 2 || !results[0].Provisional || results[1].Status != marotte.ToolCompleted {
		t.Errorf("results = %+v, want the close's abort and the completion", results)
	}
}

// Execution evidence on a frame that files no result is the call's tool_ran: progress after its turn closed, or a
// create-less terminal frame, so a matching intercept after it labels no call that ran.
func TestToolCallUpdate_EvidenceNoResultCarriesRefusesNothing(t *testing.T) {
	term := []any{map[string]any{"type": "terminal", "terminalId": "T"}}
	refused := map[string]any{"toolCallId": "A", "status": "failed", "rawOutput": interceptOf("execute_bash")}
	bash := map[string]any{
		"toolCallId": "A", "title": "executeBash", "kind": "execute", "status": "in_progress",
		"_meta": map[string]any{"kiro": map[string]any{"toolId": "execute_bash"}},
	}
	other := map[string]any{"toolCallId": "B", "title": "Run Command", "kind": "execute", "status": "in_progress"}
	for _, c := range []struct {
		name     string
		closeA   bool
		create   map[string]any
		evidence map[string]any
	}{
		{
			name: "progress after the close", closeA: true, create: bash,
			evidence: map[string]any{"toolCallId": "A", "status": "in_progress", "content": term},
		},
		{
			name: "a create-less terminal completion", create: other,
			evidence: map[string]any{"toolCallId": "A", "status": "completed", "content": term, "rawOutput": "ok"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			base, _ := newEventCaptureDeps()
			tr := New(rolesOf(base))
			chatID := marotte.ChatID("c1")
			tr.HandleToolCall(t.Context(), chatID, mustJSON(t, c.create), FrameAttribution{})
			if c.closeA {
				turn, _ := base.OwnTurn(chatID)
				if _, err := turn.Close(t.Context(), marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}); err != nil {
					t.Fatal(err)
				}
			}
			tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, c.evidence), FrameAttribution{})
			tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, refused), FrameAttribution{})
			ran := false
			for _, e := range base.turns.chatLog[chatID] {
				switch e.Kind {
				case marotte.EntryKindToolRan:
					ran = ran || e.ID == marotte.ToolRanID("A")
				case marotte.EntryKindToolResult:
					if r := decodePayload[marotte.EntryToolResult](t, &e); r.HookRefusal != nil {
						t.Errorf("filed a refusal %+v for a call that ran", r)
					}
				default:
				}
			}
			if !ran {
				t.Error("filed no tool_ran for A")
			}
		})
	}
}

// staleOwnTurnDeps answers a turn the log already closed, as OwnTurn can across a close and the next open.
type staleOwnTurnDeps struct {
	*baseDeps
	stale *turnlog.Turn
}

func (d *staleOwnTurnDeps) OwnTurn(chatID marotte.ChatID) (*turnlog.Turn, bool) {
	if d.stale != nil {
		return d.stale, true
	}
	return d.baseDeps.OwnTurn(chatID)
}

// TestToolCallUpdate_AnUnannouncedRefusalAClosedTurnReadFilesThere pins that a refusal read by a turn that closed
// before it filed lands in that turn, not in the turn opened since.
func TestToolCallUpdate_AnUnannouncedRefusalAClosedTurnReadFilesThere(t *testing.T) {
	base, _ := newEventCaptureDeps()
	deps := &staleOwnTurnDeps{baseDeps: base}
	tr := New(rolesOf(deps))
	chatID := marotte.ChatID("c1")
	tr.HandleToolCall(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "B", "title": "Run Command", "kind": "execute", "status": "in_progress",
	}), FrameAttribution{})
	older, _ := base.OwnTurn(chatID)
	if _, err := older.Close(t.Context(), marotte.TurnConclusion{Outcome: marotte.TurnOutcomeCompleted}); err != nil {
		t.Fatal(err)
	}
	tr.HandleToolCall(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "C", "title": "Run Command", "kind": "execute", "status": "in_progress",
	}), FrameAttribution{})
	newer, _ := base.OwnTurn(chatID)
	deps.stale = older
	tr.HandleToolCallUpdate(t.Context(), chatID, refusedDelegateUpdate(t), FrameAttribution{})
	filed := 0
	for _, e := range base.turns.chatLog[chatID] {
		if e.ID != "B" && e.ID != "C" && (e.Kind == marotte.EntryKindToolCall || e.Kind == marotte.EntryKindToolResult) &&
			!strings.HasPrefix(e.ID, "B:") && !strings.HasPrefix(e.ID, "C:") {
			filed++
			if e.Turn != older.ID() {
				t.Errorf("%s %s filed in %s, want the turn that read it %s (not %s)", e.Kind, e.ID, e.Turn, older.ID(), newer.ID())
			}
		}
	}
	if filed != 2 {
		t.Errorf("filed %d refusal entries, want the call and its result", filed)
	}
}

// A code index call's folders follow the newest frame: a progress update's build, then the answer's outcome and store.
func TestToolCallUpdate_CodeIndexFollowsTheNewestFrame(t *testing.T) {
	tr, _, deps, events, chatID := primeToolCall(t)
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "tc-1",
		"status":     "in_progress",
		"_meta": map[string]any{"kiro": map[string]any{
			"kind": "code-index-build-progress", "toolId": "code_index_explore",
			"codeIndex": map[string]any{"folders": []any{map[string]any{
				"workspaceRoot": "/workspace/app",
				"build":         map[string]any{"buildId": "b1", "state": "running", "phase": "parse", "message": "app: parsing"},
			}}},
		}},
	}), FrameAttribution{})
	got, ok := lastToolCallUpdate(t, deps, events)
	if !ok || got.CodeIndex == nil || len(got.CodeIndex.Folders) != 1 ||
		!reflect.DeepEqual(got.CodeIndex.Folders[0].Build, &marotte.CodeIndexBuild{State: "running", Phase: "parse"}) {
		t.Fatalf("progress CodeIndex = %+v, want one folder building at parse", got.CodeIndex)
	}
	// KAS sends one progress frame per building folder, so a second folder's frame joins the first.
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "tc-1",
		"status":     "in_progress",
		"_meta": map[string]any{"kiro": map[string]any{
			"kind": "code-index-build-progress", "toolId": "code_index_explore",
			"codeIndex": map[string]any{"folders": []any{map[string]any{
				"workspaceRoot": "/data/lib", "build": map[string]any{"buildId": "b2", "state": "running", "phase": "scan"},
			}}},
		}},
	}), FrameAttribution{})
	got, ok = lastToolCallUpdate(t, deps, events)
	wantBoth := &marotte.ToolCodeIndex{Folders: []marotte.ToolCodeIndexFolder{
		{WorkspaceRoot: "/workspace/app", Build: &marotte.CodeIndexBuild{State: "running", Phase: "parse"}},
		{WorkspaceRoot: "/data/lib", Build: &marotte.CodeIndexBuild{State: "running", Phase: "scan"}},
	}}
	if !ok || !reflect.DeepEqual(got.CodeIndex, wantBoth) {
		t.Fatalf("second folder's progress CodeIndex = %+v, want %+v", got.CodeIndex, wantBoth)
	}
	tr.HandleToolCallUpdate(t.Context(), chatID, mustJSON(t, map[string]any{
		"toolCallId": "tc-1",
		"status":     "completed",
		"_meta": map[string]any{"kiro": map[string]any{
			"toolId": "code_index_explore",
			"codeIndex": map[string]any{"outcome": "answered", "folders": []any{map[string]any{
				"workspaceRoot": "/workspace/app", "outcome": "answered",
				"store": map[string]any{"state": "ready", "summary": map[string]any{"files": 12, "functions": 340}},
			}}},
		}},
	}), FrameAttribution{})
	got, ok = lastToolCallUpdate(t, deps, events)
	want := &marotte.ToolCodeIndex{Outcome: "answered", Folders: []marotte.ToolCodeIndexFolder{{
		WorkspaceRoot: "/workspace/app", Outcome: "answered",
		Store: &marotte.CodeIndexStore{State: "ready", Summary: &marotte.CodeIndexSummary{Files: 12, Functions: 340}},
	}}}
	if !ok || !reflect.DeepEqual(got.CodeIndex, want) {
		t.Errorf("settled CodeIndex = %+v, want %+v", got.CodeIndex, want)
	}
}

func TestCodeIndexFrom_KeepsOpenValuesAndDropsRootlessFolders(t *testing.T) {
	t.Parallel()
	if got := codeIndexFrom(nil); got != nil {
		t.Errorf("codeIndexFrom(nil) = %+v, want nil", got)
	}
	if got := codeIndexFrom(&acpCodeIndexMeta{Folders: []acpCodeIndexFolder{{Outcome: "answered"}}}); got != nil {
		t.Errorf("only a rootless folder: codeIndexFrom = %+v, want nil", got)
	}
	got := codeIndexFrom(&acpCodeIndexMeta{Outcome: "someNewOutcome", Folders: []acpCodeIndexFolder{
		{WorkspaceRoot: "/w/a/../b\x1b[31m", Outcome: "laterOutcome", Build: &acpCodeIndexBuild{State: "paused\n", Phase: "link"}},
		{Outcome: "answered"},
	}})
	want := &marotte.ToolCodeIndex{Outcome: "someNewOutcome", Folders: []marotte.ToolCodeIndexFolder{{
		WorkspaceRoot: displayText("/w/b\x1b[31m"), Outcome: "laterOutcome",
		Build: &marotte.CodeIndexBuild{State: displayText("paused\n"), Phase: "link"},
	}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("codeIndexFrom = %+v, want %+v", got, want)
	}
}

// mcpCallFails opens create on a translator recording disconnects, fails it with rawOutput, and returns what was
// recorded.
func mcpCallFails(t *testing.T, create map[string]any, rawOutput any) []mcpDisconnect {
	t.Helper()
	deps, _ := newEventCaptureDeps()
	var got []mcpDisconnect
	tr := New(rolesOf(&mcpCaptureDeps{baseDeps: deps, disconnects: &got}))
	attr := FrameAttribution{SessionID: "s-frame"}
	tr.HandleToolCall(t.Context(), "c1", mustJSON(t, create), attr)
	tr.HandleToolCallUpdate(t.Context(), "c1", mustJSON(t, map[string]any{
		"toolCallId": create["toolCallId"], "status": "failed", "rawOutput": rawOutput,
	}), attr)
	return got
}

func mcpCreate() map[string]any {
	return map[string]any{
		"toolCallId": "tc-1", "title": "@srv/tool", "kind": "other", "status": "pending",
		"_meta": map[string]any{"kiro": map[string]any{"serverName": "srv"}},
	}
}

// KAS keeps a server whose transport is gone connected, so the call's failure is the only sign of it.
func TestToolCallUpdate_NotConnectedNotesDisconnect(t *testing.T) {
	got := mcpCallFails(t, mcpCreate(), map[string]any{"message": "MCP tool call failed: Not connected"})

	want := []mcpDisconnect{{chat: "c1", session: "s-frame", server: "srv"}}
	if !slices.Equal(got, want) {
		t.Errorf("disconnects = %+v, want %+v", got, want)
	}
}

func TestToolCallUpdate_OtherMCPFailureNotesNothing(t *testing.T) {
	builtin := map[string]any{"toolCallId": "tc-1", "title": "readFile", "kind": "read", "status": "pending"}
	cases := map[string]struct {
		create    map[string]any
		rawOutput any
	}{
		"another MCP failure":           {mcpCreate(), map[string]any{"message": "MCP tool call failed: boom"}},
		"a longer message":              {mcpCreate(), map[string]any{"message": "MCP tool call failed: Not connected yet"}},
		"the tool's own error result":   {mcpCreate(), map[string]any{"message": "MCP tool error: Not connected"}},
		"the text as a bare string":     {mcpCreate(), "MCP tool call failed: Not connected"},
		"a built-in with the same text": {builtin, map[string]any{"message": "MCP tool call failed: Not connected"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := mcpCallFails(t, tc.create, tc.rawOutput); len(got) != 0 {
				t.Errorf("disconnects = %+v, want none", got)
			}
		})
	}
}
