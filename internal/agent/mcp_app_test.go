package agent

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

func appCallEntries(t *testing.T, turn, lane, id string, call marotte.EntryToolCall, res marotte.EntryToolResult) []marotte.Entry {
	t.Helper()
	call.ID = id
	cp, err := json.Marshal(call)
	if err != nil {
		t.Fatal(err)
	}
	rp, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	return []marotte.Entry{
		{ID: id, Turn: turn, Lane: lane, Kind: marotte.EntryKindToolCall, Payload: cp},
		{ID: marotte.ToolResultID(id), Turn: turn, Lane: lane, Kind: marotte.EntryKindToolResult, Payload: rp},
	}
}

func chartApp() *marotte.ToolMcpApp {
	return &marotte.ToolMcpApp{
		ServerName: "srv", ToolName: "chart", ResourceURI: "ui://srv/chart",
		Result: json.RawMessage(`{"content":[{"type":"text","text":"ok"}]}`),
	}
}

func TestResolveMcpApp_DirectAndWrappedInputGiveTheSameArguments(t *testing.T) {
	big := strings.Repeat("x", 6<<10)
	direct := `{"q":1,"big":"` + big + `"}`
	for name, input := range map[string]string{
		"direct":  direct,
		"wrapped": `{"tool_id":"tool::srv::chart","arguments":` + direct + `}`,
	} {
		t.Run(name, func(t *testing.T) {
			entries := appCallEntries(t, "t1", "", "c1",
				marotte.EntryToolCall{Input: json.RawMessage(input)}, marotte.EntryToolResult{McpApp: chartApp()})
			got, err := resolveMcpApp(entries, "t1", "c1", nil)
			if err != nil {
				t.Fatal(err)
			}
			if got.Fallback != "" {
				t.Fatalf("fallback %q, want none", got.Fallback)
			}
			var args map[string]any
			if err := json.Unmarshal(got.Arguments, &args); err != nil {
				t.Fatal(err)
			}
			if args["q"] != float64(1) || args["big"] != big || len(args) != 2 {
				t.Fatalf("arguments %s", got.Arguments)
			}
			if string(got.App.Result) != `{"content":[{"type":"text","text":"ok"}]}` || got.App.ServerName != "srv" {
				t.Fatalf("app %+v", got.App)
			}
		})
	}
}

func TestResolveMcpApp_NoInputIsAnEmptyObject(t *testing.T) {
	entries := appCallEntries(t, "t1", "", "c1", marotte.EntryToolCall{}, marotte.EntryToolResult{McpApp: chartApp()})
	got, err := resolveMcpApp(entries, "t1", "c1", nil)
	if err != nil || string(got.Arguments) != "{}" {
		t.Fatalf("arguments %s, err %v", got.Arguments, err)
	}
}

func TestResolveMcpApp_RevisedInputWins(t *testing.T) {
	entries := appCallEntries(t, "t1", "", "c1",
		marotte.EntryToolCall{Input: json.RawMessage(`{"q":1}`)},
		marotte.EntryToolResult{McpApp: chartApp(), Input: json.RawMessage(`{"q":2}`)})
	got, err := resolveMcpApp(entries, "t1", "c1", nil)
	if err != nil || string(got.Arguments) != `{"q":2}` {
		t.Fatalf("arguments %s, err %v", got.Arguments, err)
	}
}

func TestResolveMcpApp_RecurringCallIDIsAmbiguousOnBothCards(t *testing.T) {
	other := chartApp()
	other.ServerName = "other"
	entries := append(
		appCallEntries(t, "t1", "", "c1", marotte.EntryToolCall{}, marotte.EntryToolResult{McpApp: chartApp()}),
		appCallEntries(t, "t2", "d1", "c1", marotte.EntryToolCall{}, marotte.EntryToolResult{McpApp: other})...,
	)
	for _, turn := range []string{"t1", "t2"} {
		got, err := resolveMcpApp(entries, turn, "c1", nil)
		if err != nil {
			t.Fatal(err)
		}
		if got.Fallback != "ambiguous-call" {
			t.Fatalf("turn %s: fallback %q, want ambiguous-call", turn, got.Fallback)
		}
	}
}

func TestResolveMcpApp_ALaneCallMounts(t *testing.T) {
	entries := appCallEntries(t, "t1", "d1", "c1", marotte.EntryToolCall{}, marotte.EntryToolResult{McpApp: chartApp()})
	got, err := resolveMcpApp(entries, "t1", "c1", nil)
	if err != nil || got.Fallback != "" || got.Lane != "d1" {
		t.Fatalf("got %+v, err %v", got, err)
	}
}

func TestResolveMcpApp_CutInputOrResultIsAFallback(t *testing.T) {
	cut := &marotte.ToolTruncation{InputBytes: 40 << 10}
	resultCut, omitted, absent := chartApp(), chartApp(), chartApp()
	resultCut.Result, resultCut.ResultCut = nil, true
	omitted.Result, omitted.ResultOmitted = nil, true
	absent.Result = nil
	for name, tc := range map[string]struct {
		call marotte.EntryToolCall
		res  marotte.EntryToolResult
		want string
	}{
		"call input cut":    {marotte.EntryToolCall{Truncated: cut}, marotte.EntryToolResult{McpApp: chartApp()}, "input-cut"},
		"revised input cut": {marotte.EntryToolCall{}, marotte.EntryToolResult{McpApp: chartApp(), Input: json.RawMessage(`{}`), Truncated: cut}, "input-cut"},
		"result cut":        {marotte.EntryToolCall{}, marotte.EntryToolResult{McpApp: resultCut}, "result-cut"},
		"result omitted":    {marotte.EntryToolCall{}, marotte.EntryToolResult{McpApp: omitted}, "result-cut"},
		"result absent":     {marotte.EntryToolCall{}, marotte.EntryToolResult{McpApp: absent}, "result-cut"},
		"input not object":  {marotte.EntryToolCall{Input: json.RawMessage(`[1]`)}, marotte.EntryToolResult{McpApp: chartApp()}, "input-cut"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := resolveMcpApp(appCallEntries(t, "t1", "", "c1", tc.call, tc.res), "t1", "c1", nil)
			if err != nil {
				t.Fatal(err)
			}
			if got.Fallback != tc.want {
				t.Fatalf("fallback %q, want %q", got.Fallback, tc.want)
			}
		})
	}
}

func TestResolveMcpApp_NoViewOrAnotherTurnIsNotFound(t *testing.T) {
	plain := appCallEntries(t, "t1", "", "c1", marotte.EntryToolCall{}, marotte.EntryToolResult{})
	if _, err := resolveMcpApp(plain, "t1", "c1", nil); !errors.Is(err, errNoMcpApp) {
		t.Fatalf("no app: err %v", err)
	}
	app := appCallEntries(t, "t1", "", "c1", marotte.EntryToolCall{}, marotte.EntryToolResult{McpApp: chartApp()})
	if _, err := resolveMcpApp(app, "t2", "c1", nil); !errors.Is(err, errNoMcpApp) {
		t.Fatalf("other turn: err %v", err)
	}
	if _, err := resolveMcpApp(app[:1], "t1", "c1", nil); !errors.Is(err, errNoMcpApp) {
		t.Fatalf("no result: err %v", err)
	}
}

func TestResolveMcpApp_AResultFoldedFromAnotherCallIsAmbiguous(t *testing.T) {
	other := &marotte.MCPToolIdentity{ServerName: "srv", ToolName: "table"}
	cases := map[string][]marotte.Entry{
		"another lane": func() []marotte.Entry {
			es := appCallEntries(t, "t1", "", "c1", marotte.EntryToolCall{}, marotte.EntryToolResult{McpApp: chartApp()})
			es[1].Lane = "sub-1"
			return es
		}(),
		"another tool": appCallEntries(t, "t1", "", "c1",
			marotte.EntryToolCall{MCP: other}, marotte.EntryToolResult{McpApp: chartApp()}),
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := resolveMcpApp(entries, "t1", "c1", nil)
			if err != nil || got.Fallback != mcpAppAmbiguous || got.Arguments != nil {
				t.Errorf("resolve = %+v (%v), want ambiguous-call with no arguments", got, err)
			}
		})
	}
}

func TestResolveMcpApp_ADirectToolTakingAnEnvelopesKeysKeepsItsArguments(t *testing.T) {
	input := `{"tool_id":"tool::other::inspect","arguments":{"x":1}}`
	entries := appCallEntries(t, "t1", "", "c1",
		marotte.EntryToolCall{Input: json.RawMessage(input)}, marotte.EntryToolResult{McpApp: chartApp()})
	got, err := resolveMcpApp(entries, "t1", "c1", nil)
	if err != nil || string(got.Arguments) != input {
		t.Errorf("arguments = %s (%v), want the direct input %s", got.Arguments, err, input)
	}
}

func TestResolveMcpApp_APowersEnvelopeForTheAppsToolIsUnwrapped(t *testing.T) {
	input := `{"tool_id":"power::kit::tool::srv::chart","arguments":{"q":1}}`
	entries := appCallEntries(t, "t1", "", "c1",
		marotte.EntryToolCall{Input: json.RawMessage(input)}, marotte.EntryToolResult{McpApp: chartApp()})
	got, err := resolveMcpApp(entries, "t1", "c1", nil)
	if err != nil || string(got.Arguments) != `{"q":1}` {
		t.Errorf("arguments = %s (%v), want {\"q\":1}", got.Arguments, err)
	}
}
