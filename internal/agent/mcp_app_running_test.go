package agent

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/turnlog"
)

func chartView() *marotte.ToolMcpAppView {
	return &marotte.ToolMcpAppView{ServerName: "srv", ToolName: "chart", ResourceURI: "ui://srv/chart"}
}

func TestResolveMcpAppRunning(t *testing.T) {
	call := marotte.EntryToolCall{ID: "c1", Input: json.RawMessage(`{"q":1}`), MCP: &marotte.MCPToolIdentity{ServerName: "srv", ToolName: "chart"}}
	cp, err := json.Marshal(call)
	if err != nil {
		t.Fatal(err)
	}
	entries := []marotte.Entry{{ID: "c1", Turn: "t1", Kind: marotte.EntryKindToolCall, Payload: cp}}
	open := func(turn, callID string) (turnlog.OpenCall, bool) {
		if turn != "t1" || callID != "c1" {
			return turnlog.OpenCall{}, false
		}
		return turnlog.OpenCall{Call: marotte.ToolCall{
			ID: "c1", McpAppView: chartView(), Input: json.RawMessage(`{"tool_id":"tool::srv::chart","arguments":{"q":2}}`),
		}}, true
	}

	got, err := resolveMcpApp(entries, "t1", "c1", open)
	if err != nil {
		t.Fatalf("resolveMcpApp: %v", err)
	}
	want := marotte.ToolMcpApp{ServerName: "srv", ToolName: "chart", ResourceURI: "ui://srv/chart"}
	if !got.Running || got.Fallback != "" || !reflect.DeepEqual(got.App, want) || string(got.Arguments) != `{"q":2}` {
		t.Errorf("target = %+v, want a running bind of the open call's view and latest arguments", got)
	}
	if _, err := resolveMcpApp(entries, "t1", "c1", nil); !errors.Is(err, errNoMcpApp) {
		t.Errorf("with no open-call lookup err = %v, want errNoMcpApp", err)
	}
}

// runningApp is c1's open turn holding call-1 of srv's chart tool, its view named as a running frame names it, the
// turn bound to c1's session.
func runningApp(t *testing.T, h *Runtime, cs *testChatStore) *turnlog.Turn {
	t.Helper()
	ctx := t.Context()
	log := h.coord.foldTargetNow(ctx, "c1")
	if log == nil {
		t.Fatal("Setup: no turn opened")
	}
	c, _, err := cs.Lookup(ctx, "c1")
	if err != nil {
		t.Fatalf("Setup: Lookup: %v", err)
	}
	if err := cs.Append(ctx, "c1", &marotte.Entry{
		ID: log.ID() + ":bind", Turn: log.ID(), Kind: marotte.EntryKindTurnBind,
		Payload: mustJSON(t, marotte.EntryTurnBind{KASMessageID: "kas-1", SessionID: c.ACPSessionID}),
	}); err != nil {
		t.Fatalf("Setup: bind: %v", err)
	}
	entry := marotte.EntryToolCall{
		ID: "call-1", Status: marotte.ToolInProgress, Input: json.RawMessage(`{"q":1}`),
		MCP: &marotte.MCPToolIdentity{ServerName: "srv", ToolName: "chart"},
	}
	if _, err := log.ToolCall(ctx, "", &entry); err != nil {
		t.Fatalf("Setup: ToolCall: %v", err)
	}
	open, _ := log.OpenCallFor("call-1")
	live := open.Call
	live.McpAppView = chartView()
	log.SetOpenCall("call-1", &live)
	return log
}

func endAppCall(t *testing.T, log *turnlog.Turn, res marotte.EntryToolResult) {
	t.Helper()
	if _, err := log.ToolResult(t.Context(), "", "call-1", &res); err != nil {
		t.Fatalf("ToolResult: %v", err)
	}
}

func mountRunning(t *testing.T, h *Runtime, turn string) (marotte.McpAppMount, *mcpAppMount) {
	t.Helper()
	got, rec := mountApp(t, h, turn, "call-1")
	m := mountOf(h, got.Mount)
	if m == nil {
		t.Fatalf("mount = %d %s, want a live mount", rec.Code, rec.Body.String())
	}
	return got, m
}

func TestMcpAppSettle(t *testing.T) {
	other := chartApp()
	other.ResourceURI = "ui://srv/other"
	cut := chartApp()
	cut.Result, cut.ResultCut = nil, true
	cases := []struct {
		res  *marotte.EntryToolResult
		want marotte.McpAppSettle
		name string
	}{
		{name: "open", res: nil},
		{name: "answered", res: &marotte.EntryToolResult{Status: marotte.ToolCompleted, McpApp: chartApp()},
			want: marotte.McpAppSettle{Result: chartApp().Result}},
		{name: "another view", res: &marotte.EntryToolResult{Status: marotte.ToolCompleted, McpApp: other},
			want: marotte.McpAppSettle{Remount: true}},
		{name: "cut", res: &marotte.EntryToolResult{Status: marotte.ToolCompleted, McpApp: cut},
			want: marotte.McpAppSettle{Fallback: mcpAppResultCut, Reason: mcpAppReasons[mcpAppResultCut]}},
		{name: "completed with no view", res: &marotte.EntryToolResult{Status: marotte.ToolCompleted},
			want: marotte.McpAppSettle{Remount: true}},
		{name: "failed", res: &marotte.EntryToolResult{Status: marotte.ToolFailed},
			want: marotte.McpAppSettle{Cancelled: "The tool call failed."}},
		{name: "stopped", res: &marotte.EntryToolResult{Status: marotte.ToolAborted},
			want: marotte.McpAppSettle{Cancelled: "The tool call was stopped."}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, cs, br := mcpAppHub(t, true)
			br.setCallResult(getResource, viewResource("<p>chart</p>"))
			log := runningApp(t, h, cs)
			got, _ := mountRunning(t, h, log.ID())
			if !got.Running || got.Payload == nil || string(got.Payload.Arguments) != `{"q":1}` || string(got.Payload.Result) != "null" {
				t.Fatalf("mount = %+v, want a running mount with the call's arguments and no result", got)
			}
			if tc.res != nil {
				endAppCall(t, log, *tc.res)
			}

			rec := mcpAppRequest(t, h, http.MethodGet, "/api/mcp-apps/"+got.Mount+"/settle", "")

			if tc.res == nil {
				if rec.Code != http.StatusConflict {
					t.Errorf("settle = %d %s, want 409 while the call is open", rec.Code, rec.Body.String())
				}
				return
			}
			var out marotte.McpAppSettle
			if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || !reflect.DeepEqual(out, tc.want) {
				t.Errorf("settle = %d %s, want %+v", rec.Code, rec.Body.String(), tc.want)
			}
		})
	}
}

func appCallRefusedRunning(lines []marotte.McpAppCallLine) bool {
	return len(lines) == 1 && lines[0].Error != nil && lines[0].Error.Code == -32000 &&
		lines[0].Error.Message == "The tool call has not ended."
}

func TestMcpAppCallRefusedWhileRunning(t *testing.T) {
	h, cs, br := mcpAppHub(t, true)
	br.setCallResult(getResource, viewResource("<p>chart</p>"))
	br.setCallResult(methodV3PermissionsExplain, explainReply("allow", false))
	log := runningApp(t, h, cs)
	_, m := mountRunning(t, h, log.ID())

	lines := viewCall(t.Context(), t, h, m, `{"name":"refresh"}`)

	if !appCallRefusedRunning(lines) {
		t.Errorf("lines = %+v, want one -32000 'The tool call has not ended.'", lines)
	}
	if br.called(methodV3PermissionsExplain) || br.called(callTool) {
		t.Errorf("calls %v, want neither explain nor callTool", br.callLog())
	}
}

func TestMcpAppCallAfterEndReachesConsent(t *testing.T) {
	h, cs, br := mcpAppHub(t, true)
	br.setCallResult(getResource, viewResource("<p>chart</p>"))
	br.setCallResult(methodV3PermissionsExplain, explainReply("allow", false))
	br.setCallResult(callTool, json.RawMessage(`{"content":[]}`))
	log := runningApp(t, h, cs)
	_, first := mountRunning(t, h, log.ID())
	endAppCall(t, log, marotte.EntryToolResult{Status: marotte.ToolCompleted, McpApp: chartApp()})
	got, second := mountRunning(t, h, log.ID())
	if got.Running {
		t.Errorf("a mount after the call ended answered running")
	}

	lines := viewCall(t.Context(), t, h, second, `{"name":"refresh"}`)

	if appCallRefusedRunning(lines) || !br.called(methodV3PermissionsExplain) {
		t.Errorf("lines = %+v, calls %v, want the second mount's call to reach consent", lines, br.callLog())
	}
	if _, _, state := h.mcpApps.viewCall("c1", first.session, "call-1"); state != translate.ViewCallIdle {
		t.Errorf("viewCall = %v, want idle once the call ended", state)
	}
}

func TestViewCallRunningCardIsTheModelCall(t *testing.T) {
	h, cs, br := mcpAppHub(t, true)
	br.setCallResult(getResource, viewResource("<p>chart</p>"))
	log := runningApp(t, h, cs)
	_, m := mountRunning(t, h, log.ID())

	if _, _, state := h.mcpApps.viewCall("c1", m.session, "call-1"); state != translate.ViewCallNone {
		t.Errorf("viewCall = %v, want none while the card's call is open", state)
	}
}
