package chat

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// persistedTool appends one tool_call and its tool_result in a fresh turn and reads
// both back off DISK, so every assertion is about the RECORD and not about a value
// the test still holds.
func persistedTool(t *testing.T, call marotte.EntryToolCall, res marotte.EntryToolResult) (marotte.EntryToolCall, marotte.EntryToolResult) {
	t.Helper()
	s, _ := newTestStore(t)
	turn := openPromptTurn(t, s, "c1", "m-1")
	for _, e := range []*marotte.Entry{
		entryOf(turn, "", call.ID, marotte.EntryKindToolCall, call),
		entryOf(turn, "", call.ID+":result", marotte.EntryKindToolResult, res),
	} {
		if err := s.Append(t.Context(), "c1", e); err != nil {
			t.Fatalf("Setup: Append(%s): %v", e.Kind, err)
		}
	}
	page, err := s.TurnPage(t.Context(), "c1", turn, 0)
	if err != nil {
		t.Fatalf("Setup: TurnPage: %v", err)
	}
	entries := page.Entries
	if len(entries) != 3 {
		t.Fatalf("Setup: want turn_open, tool_call, tool_result; got %d entries", len(entries))
	}
	var gotCall marotte.EntryToolCall
	var gotRes marotte.EntryToolResult
	if err := json.Unmarshal(entries[1].Payload, &gotCall); err != nil {
		t.Fatalf("Setup: decode tool_call: %v", err)
	}
	if err := json.Unmarshal(entries[2].Payload, &gotRes); err != nil {
		t.Fatalf("Setup: decode tool_result: %v", err)
	}
	return gotCall, gotRes
}

// The output bound applies whatever the log's caps are: it is what keeps one call from
// adding an unbounded number of bytes to the record. The fixture must CONTAIN an output
// over persistBudget.outputBytes, and the assertion reads the value back off disk.
func TestStoreBound_OversizeOutputIsCutWithItsOriginalSizeRecorded(t *testing.T) {
	full := strings.Repeat("o", persistBudget.outputBytes*3)
	_, got := persistedTool(t,
		marotte.EntryToolCall{ID: "tc1", Title: "Execute", Kind: marotte.ToolKindExecute, Status: marotte.ToolInProgress},
		marotte.EntryToolResult{
			Status: marotte.ToolCompleted, Output: full,
			OutputSpans: []marotte.TextSpan{{Start: 0, End: 4, Attrs: 1}},
		})

	if len(got.Output) >= len(full) {
		t.Errorf("persisted output is %d bytes, want fewer than the %d written", len(got.Output), len(full))
	}
	if len(got.Output) > persistBudget.outputBytes+1 {
		t.Errorf("persisted output is %d bytes, want at most %d", len(got.Output), persistBudget.outputBytes+1)
	}
	if got.Truncated == nil {
		t.Fatal("truncated = nil, want the marker: without it the reader is shown less than happened, silently")
	}
	if got.Truncated.OutputBytes != len(full) {
		t.Errorf("truncated.output_bytes = %d, want %d (the size before the cut)", got.Truncated.OutputBytes, len(full))
	}
	if len(got.OutputSpans) != 0 {
		t.Errorf("output_spans = %v, want none: the offsets index the whole output", got.OutputSpans)
	}
	if got.HasFull {
		t.Error("has_full = true on the persisted record; it is the transcript read path's field")
	}
}

// A hook refusal the extractor read off a whole intercept envelope is recorded on the result before the output bound
// cuts its text, so the record and the served page name the hook the whole text named, whatever the cut dropped.
func TestStoreBound_AnOversizeRefusalKeepsItsHook(t *testing.T) {
	const marker = "MIDDLE-OF-THE-REFUSAL"
	// Past the preview's line window and byte cap, within what the store keeps, so only the preview cuts the middle.
	pad := strings.Repeat(strings.Repeat("x", 99)+"\n", previewBudget.outputLines+10)
	full := "Tool \"execute_bash\" was intercepted by PreToolUse hooks before execution.\n\n" +
		"destructive-guard: blocked [git-commit] no marker\n" + pad + marker + "\n" + pad +
		"\n\nThe tool was NOT executed. Address each hook instruction, then decide whether to proceed with the original " +
		"tool call, modify your approach, or take a different action. If the instructions show an ExitCode that is not " +
		"0, it means that the hook failed and you should not process with the origin tool call."
	refusal, _ := marotte.HookRefusalOf(full)
	if refusal == nil || refusal.Hook != "destructive-guard [git-commit]" {
		t.Fatalf("Setup: HookRefusalOf = %+v; want the fixture to be a whole envelope naming its guard", refusal)
	}
	s := storeWith(t, marotte.EntryToolCall{ID: "tc1", Title: "Run Command", Kind: marotte.ToolKindExecute, Status: marotte.ToolInProgress},
		&marotte.EntryToolResult{Status: marotte.ToolFailed, Output: full, HookRefusal: refusal})
	page := getPage(t, s, "c1", "")
	var served *marotte.EntryToolResult
	for i := range page.Entries {
		if page.Entries[i].Kind == marotte.EntryKindToolResult {
			var r marotte.EntryToolResult
			if err := json.Unmarshal(page.Entries[i].Payload, &r); err != nil {
				t.Fatal(err)
			}
			served = &r
		}
	}
	if served == nil {
		t.Fatal("the served page holds no tool_result")
	}
	if strings.Contains(served.Output, marker) || !served.HasFull {
		t.Errorf("served preview keeps the middle (%v) or marks no full copy (has_full %v)", strings.Contains(served.Output, marker), served.HasFull)
	}
	if served.HookRefusal == nil || *served.HookRefusal != *refusal {
		t.Errorf("served hook_refusal = %+v, want %+v", served.HookRefusal, refusal)
	}
	rec := httptest.NewRecorder()
	newRouter(s).handleOne(rec, httptest.NewRequest(http.MethodGet, toolsPath(t, s, "tc1"), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var bulk marotte.ToolCallBulk
	if err := json.Unmarshal(rec.Body.Bytes(), &bulk); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(bulk.Output, marker) {
		t.Error("the disclosure's bulk output lost the refusal's middle")
	}
}

// A ToolDiff is a before/after pair the client line-diffs, so a cut pair renders hunks
// describing an edit nobody made: a diff is kept WHOLE or dropped. The fixture holds one
// diff that fits and one that does not, or a test could pass by dropping everything.
func TestStoreBound_OversizeDiffIsDroppedNotTruncated(t *testing.T) {
	half := persistBudget.diffBytes
	diffs := []marotte.ToolDiff{
		{Path: "small.go", OldText: "a", NewText: "b"},
		{Path: "huge.go", OldText: strings.Repeat("o", half), NewText: strings.Repeat("n", half)},
	}
	_, got := persistedTool(t,
		marotte.EntryToolCall{ID: "tc1", Title: "Edit", Kind: marotte.ToolKindEdit, Status: marotte.ToolInProgress},
		marotte.EntryToolResult{Status: marotte.ToolCompleted, Diffs: diffs})

	if len(got.Diffs) != 1 || got.Diffs[0].Path != "small.go" {
		t.Fatalf("persisted diffs = %v, want only the one that fit", got.Diffs)
	}
	if got.Diffs[0].OldText != "a" || got.Diffs[0].NewText != "b" {
		t.Errorf("kept diff = %+v, want it whole", got.Diffs[0])
	}
	if got.Truncated == nil {
		t.Fatal("truncated = nil, want the marker")
	}
	if got.Truncated.DiffCount != 2 {
		t.Errorf("truncated.diff_count = %d, want 2 (the count before the cut)", got.Truncated.DiffCount)
	}
	if want := diffsBytes(diffs); got.Truncated.DiffBytes != want {
		t.Errorf("truncated.diff_bytes = %d, want %d", got.Truncated.DiffBytes, want)
	}
}

// The claim line is built from an input's small members, so the bulk member goes and
// the small ones stay, with the whole input's size recorded.
func TestStoreBound_OversizeInputKeepsTheClaimLine(t *testing.T) {
	in, err := json.Marshal(map[string]any{
		"path": "internal/app/main.go",
		"text": strings.Repeat("L", persistBudget.inputMember*3),
	})
	if err != nil {
		t.Fatalf("Setup: marshal input: %v", err)
	}
	got, _ := persistedTool(t,
		marotte.EntryToolCall{ID: "tc1", Title: "Write", Kind: marotte.ToolKindWrite, Status: marotte.ToolInProgress, Input: in},
		marotte.EntryToolResult{Status: marotte.ToolCompleted})

	var kept map[string]any
	if uerr := json.Unmarshal(got.Input, &kept); uerr != nil {
		t.Fatalf("persisted input is not an object: %s", got.Input)
	}
	if kept["path"] != "internal/app/main.go" {
		t.Errorf("path = %v, want it kept", kept["path"])
	}
	if _, present := kept["text"]; present {
		t.Error("text survived, want the over-budget member dropped")
	}
	if got.Truncated == nil || got.Truncated.InputBytes != len(in) {
		t.Errorf("truncated = %+v, want InputBytes = %d", got.Truncated, len(in))
	}
}

// A result's revised input is bounded like the create's, so an append whose text lands only on the update still
// stays within the record's budget.
func TestStoreBound_OversizeRevisedInputIsBounded(t *testing.T) {
	in, err := json.Marshal(map[string]any{
		"path": "notes.txt",
		"text": strings.Repeat("L", persistBudget.inputMember*3),
	})
	if err != nil {
		t.Fatalf("Setup: marshal input: %v", err)
	}
	_, got := persistedTool(t,
		marotte.EntryToolCall{
			ID: "tc1", Title: "Append", Kind: marotte.ToolKindEdit, Status: marotte.ToolInProgress,
			Input: json.RawMessage(`{"path":"notes.txt"}`),
		},
		marotte.EntryToolResult{Status: marotte.ToolCompleted, Input: in})

	var kept map[string]any
	if uerr := json.Unmarshal(got.Input, &kept); uerr != nil {
		t.Fatalf("persisted result input is not an object: %s", got.Input)
	}
	if kept["path"] != "notes.txt" {
		t.Errorf("path = %v, want it kept", kept["path"])
	}
	if _, present := kept["text"]; present {
		t.Error("text survived, want the over-budget member dropped")
	}
	if got.Truncated == nil || got.Truncated.InputBytes != len(in) {
		t.Errorf("truncated = %+v, want InputBytes = %d", got.Truncated, len(in))
	}
}

func TestStoreBound_SmallCallIsPersistedWhole(t *testing.T) {
	call := marotte.EntryToolCall{
		ID: "tc1", Title: "Execute", Kind: marotte.ToolKindExecute, Status: marotte.ToolInProgress,
		Input: json.RawMessage(`{"command":"ls"}`),
	}
	res := marotte.EntryToolResult{
		Status: marotte.ToolCompleted, Output: "all done\n",
		OutputSpans: []marotte.TextSpan{{Start: 0, End: 3, Attrs: 1}},
		Diffs:       []marotte.ToolDiff{{Path: "a.go", OldText: "x", NewText: "y"}},
	}
	gotCall, gotRes := persistedTool(t, call, res)

	if gotCall.Truncated != nil || gotRes.Truncated != nil {
		t.Errorf("truncated = %+v / %+v, want nil for a small call", gotCall.Truncated, gotRes.Truncated)
	}
	if gotRes.Output != res.Output || len(gotRes.OutputSpans) != 1 || len(gotRes.Diffs) != 1 {
		t.Errorf("persisted result = %+v, want it as written", gotRes)
	}
	var gotIn, wantIn map[string]any
	if err := json.Unmarshal(gotCall.Input, &gotIn); err != nil {
		t.Fatalf("persisted input is not an object: %s", gotCall.Input)
	}
	if err := json.Unmarshal(call.Input, &wantIn); err != nil {
		t.Fatalf("Setup: fixture input is not an object: %s", call.Input)
	}
	if !maps.Equal(gotIn, wantIn) {
		t.Errorf("input = %v, want %v", gotIn, wantIn)
	}
}

// A view's result has its own bound at KAS's 256 KiB, outside the output cut, and is kept
// whole or dropped: a shortened result would draw a view of data the tool never returned.
func TestStoreBound_AnMcpAppResultIsKeptWholeOrDropped(t *testing.T) {
	result := func(n int) json.RawMessage {
		return json.RawMessage(`{"text":"` + strings.Repeat("r", n) + `"}`)
	}
	call := marotte.EntryToolCall{ID: "tc1", Title: "forecast", Status: marotte.ToolInProgress}
	for name, tc := range map[string]struct {
		size    int
		wantCut bool
	}{
		"200KiB": {200 << 10, false},
		"300KiB": {300 << 10, true},
	} {
		t.Run(name, func(t *testing.T) {
			app := &marotte.ToolMcpApp{ServerName: "weather", ResourceURI: "ui://weather/v", Result: result(tc.size)}
			_, got := persistedTool(t, call, marotte.EntryToolResult{Status: marotte.ToolCompleted, McpApp: app})
			if got.McpApp == nil {
				t.Fatal("persisted result lost its mcp_app")
			}
			if got.McpApp.ResultCut != tc.wantCut {
				t.Errorf("result_cut = %v, want %v", got.McpApp.ResultCut, tc.wantCut)
			}
			wantLen := len(app.Result)
			if tc.wantCut {
				wantLen = 0
			}
			if len(got.McpApp.Result) != wantLen {
				t.Errorf("persisted result is %d bytes, want %d", len(got.McpApp.Result), wantLen)
			}
		})
	}
}

// The card never draws a view's result, so the served transcript does not carry it.
func TestPreviewEntry_ServesAnMcpAppWithoutItsResult(t *testing.T) {
	app := &marotte.ToolMcpApp{ServerName: "weather", ResourceURI: "ui://weather/v", Result: json.RawMessage(`{"a":1}`)}
	raw, err := json.Marshal(marotte.EntryToolResult{Status: marotte.ToolCompleted, McpApp: app})
	if err != nil {
		t.Fatal(err)
	}
	e := marotte.Entry{Kind: marotte.EntryKindToolResult, Payload: raw}
	previewEntry(&e, nil)
	var got marotte.EntryToolResult
	if err := json.Unmarshal(e.Payload, &got); err != nil {
		t.Fatal(err)
	}
	if got.McpApp == nil || got.McpApp.Result != nil || got.McpApp.ResourceURI != app.ResourceURI {
		t.Errorf("served mcp_app = %+v, want the binding without its result", got.McpApp)
	}
}

// An app call's arguments come from a view, so the record keeps only what the card's row previews.
func TestStoreBound_AnAppCallKeepsOnlyItsArgumentsPreview(t *testing.T) {
	s, _ := newTestStore(t)
	turn := openPromptTurn(t, s, "c1", "m-1")
	args := json.RawMessage(`{"q":"small","bulk":"` + strings.Repeat("b", 1<<20) + `"}`)
	e := entryOf(turn, "", marotte.AppCallID("ac1"), marotte.EntryKindAppCall, marotte.EntryAppCall{
		ToolCallID: "tc1", CallID: "ac1", Tool: "refresh", ArgumentsPreview: args, Status: marotte.AppCallDone,
	})
	if err := s.Append(t.Context(), "c1", e); err != nil {
		t.Fatalf("Append: %v", err)
	}
	page, err := s.TurnPage(t.Context(), "c1", turn, 0)
	if err != nil || len(page.Entries) != 2 {
		t.Fatalf("TurnPage = %v, %v; want turn_open and the app_call", page, err)
	}
	var got marotte.EntryAppCall
	if err := json.Unmarshal(page.Entries[1].Payload, &got); err != nil {
		t.Fatalf("decode app_call: %v", err)
	}
	if string(got.ArgumentsPreview) != `{"q":"small"}` {
		t.Errorf("persisted arguments_preview = %.80s, want only the members within the preview bound", got.ArgumentsPreview)
	}
}

// The merge rewrite hands every entry back through the bound, so the marker must keep
// the FIRST measurement: a re-bounded already-cut output would otherwise report its own
// shortened length as the size before the cut.
func TestStoreBound_RewriteKeepsTheFirstMeasurement(t *testing.T) {
	full := strings.Repeat("o", persistBudget.outputBytes*3)
	s, _ := newTestStore(t)
	turn := openPromptTurn(t, s, "c1", "m-1")
	call := marotte.EntryToolCall{ID: "tc1", Title: "Execute", Kind: marotte.ToolKindExecute, Status: marotte.ToolInProgress}
	for _, e := range []*marotte.Entry{
		entryOf(turn, "", "tc1", marotte.EntryKindToolCall, call),
		entryOf(turn, "", "tc1:result", marotte.EntryKindToolResult, marotte.EntryToolResult{Status: marotte.ToolCompleted, Output: full}),
	} {
		if err := s.Append(t.Context(), "c1", e); err != nil {
			t.Fatalf("Setup: Append(%s): %v", e.Kind, err)
		}
	}
	for range 3 {
		entries, err := s.All(t.Context(), "c1")
		if err != nil {
			t.Fatalf("All: %v", err)
		}
		if _, _, err := s.Reconcile(t.Context(), "c1", func(l *EntryLog, _ EntryHeader) (bool, error) {
			return true, l.Rewrite(t.Context(), entries)
		}); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
	}

	page, err := s.TurnPage(t.Context(), "c1", turn, 0)
	if err != nil {
		t.Fatalf("TurnPage: %v", err)
	}
	entries := page.Entries
	var res marotte.EntryToolResult
	if len(entries) != 3 || json.Unmarshal(entries[2].Payload, &res) != nil {
		t.Fatalf("want three entries with a decodable tool_result, got %d", len(entries))
	}
	if res.Truncated == nil {
		t.Fatal("truncated = nil after a rewrite, want the marker to survive")
	}
	if res.Truncated.OutputBytes != len(full) {
		t.Errorf("truncated.output_bytes = %d after 3 rewrites, want %d (the FIRST measurement)",
			res.Truncated.OutputBytes, len(full))
	}
}

// A merge hands saved entries back to the bound, so an output cut once must pass it unchanged.
func TestBoundOutput_ACutTextIsNotCutAgain(t *testing.T) {
	for name, s := range map[string]string{
		"one long line":             strings.Repeat("a", 3*persistBudget.outputBytes),
		"one byte over":             strings.Repeat("a", persistBudget.outputBytes+2),
		"few lines, all long":       strings.Repeat(strings.Repeat("b", 1000)+"\n", 60),
		"many lines, all long":      strings.Repeat(strings.Repeat("c", 300)+"\n", 900),
		"many lines, then one long": strings.Repeat("d\n", 7000) + strings.Repeat("d", persistBudget.outputBytes),
		"long runes":                strings.Repeat("é", 2*persistBudget.outputBytes),
	} {
		t.Run(name, func(t *testing.T) {
			once, cut := boundOutput(s, persistBudget)
			if !cut {
				t.Fatalf("a text of %d bytes was not cut", len(s))
			}
			if again, cut := boundOutput(once, persistBudget); cut {
				t.Errorf("the cut text of %d bytes was cut again, to %d", len(once), len(again))
			}
		})
	}
}
