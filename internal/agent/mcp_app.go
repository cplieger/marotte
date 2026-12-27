package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/turnlog"
)

// The reasons a resolved app view shows the card's text output instead of the view.
const (
	mcpAppAmbiguous = "ambiguous-call"
	mcpAppInputCut  = "input-cut"
	mcpAppResultCut = "result-cut"
)

var errNoMcpApp = errors.New("mcp app: the call has no app view")

// mcpAppTarget is one resolved app call: the view KAS bound to it and the arguments it was invoked with. Fallback
// is set when the view must not mount, and Arguments is then unset.
type mcpAppTarget struct {
	Arguments json.RawMessage
	Lane      string
	Fallback  string
	// Session is the session the turn went out on, "" when no entry names it.
	Session string
	App     marotte.ToolMcpApp
	// Running is a call its turn still holds open: App names its view with no result.
	Running bool
}

// openCallFunc answers the call callID while turn holds it open, false once it settled.
type openCallFunc func(turn, callID string) (turnlog.OpenCall, bool)

// onSession reports whether the turn went out on session, false for a turn that names none. KAS finds an
// appToolCallId only in its current session and otherwise reads the server by name alone, so a turn from a
// replaced session has no binding.
func (t *mcpAppTarget) onSession(session string) bool {
	return t.Session != "" && t.Session == session
}

// resolveMcpApp finds the call (turn, callID) in a chat's record. KAS resolves an appToolCallId by its first
// tool call with that id in any turn or child log, so an id that occurs twice is ambiguous: KAS could bind the
// view to the other call's server and data. A call with no result binds from open, its turn's open call; a nil
// open binds only a settled call.
func resolveMcpApp(entries []marotte.Entry, turn, callID string, open openCallFunc) (mcpAppTarget, error) {
	var t mcpAppTarget
	at, err := findAppCall(entries, turn, callID)
	if err != nil {
		return t, err
	}
	if at.res == nil {
		return runningMcpApp(entries, &at, turn, callID, open)
	}
	if at.res.McpApp == nil {
		return t, errNoMcpApp
	}
	call, res := at.call, at.res
	t.App, t.Lane = *res.McpApp, entries[at.callAt].Lane
	t.Session = turnSession(entries, turn)
	input, cut := call.Input, call.Truncated
	if len(res.Input) > 0 {
		input, cut = res.Input, res.Truncated
	}
	args, ok := invocationArguments(input, &t.App)
	switch {
	case at.seen > 1 || !sameCall(call, &t.App, entries[at.callAt].Lane, entries[at.resAt].Lane):
		t.Fallback = mcpAppAmbiguous
	case !ok || (cut != nil && cut.InputBytes > 0):
		t.Fallback = mcpAppInputCut
	case t.App.ResultCut || t.App.ResultOmitted || len(t.App.Result) == 0:
		t.Fallback = mcpAppResultCut
	default:
		t.Arguments = args
	}
	return t, nil
}

// openAppCall is chatID's call callID while its turn holds it open: the one source of whether an app card's call
// is running, read at each use because every mount of the card shares the answer.
func (rt *Runtime) openAppCall(chatID marotte.ChatID, turn, callID string) (turnlog.OpenCall, bool) {
	return rt.coord.turns.openCall(chatID, turn, callID)
}

// openCallsOf is openAppCall bound to chatID.
func (rt *Runtime) openCallsOf(chatID marotte.ChatID) openCallFunc {
	return func(turn, callID string) (turnlog.OpenCall, bool) { return rt.openAppCall(chatID, turn, callID) }
}

// runningMcpApp binds the call at holds no result for from its open call: the view its running frames named and
// the latest revision of its input.
func runningMcpApp(entries []marotte.Entry, at *appCallAt, turn, callID string, open openCallFunc) (mcpAppTarget, error) {
	var t mcpAppTarget
	if open == nil {
		return t, errNoMcpApp
	}
	oc, ok := open(turn, callID)
	if !ok || oc.Call.McpAppView == nil {
		return t, errNoMcpApp
	}
	v := oc.Call.McpAppView
	t.App = marotte.ToolMcpApp{ServerName: v.ServerName, ToolName: v.ToolName, ResourceURI: v.ResourceURI}
	t.Lane, t.Running = entries[at.callAt].Lane, true
	t.Session = turnSession(entries, turn)
	args, argsOK := invocationArguments(oc.Call.Input, &t.App)
	switch {
	case at.seen > 1 || !sameCall(at.call, &t.App, entries[at.callAt].Lane, oc.Lane):
		t.Fallback = mcpAppAmbiguous
	case !argsOK:
		t.Fallback = mcpAppInputCut
	default:
		t.Arguments = args
	}
	return t, nil
}

// sameCall reports whether a result's view belongs to the call it sits under. Settlement keys calls by (turn, id)
// across lanes, so a parent and a child call reusing an id in one turn can fold one's result onto the other: the
// trace is a result in another lane, or a view naming another server or tool than the call's own.
func sameCall(call *marotte.EntryToolCall, app *marotte.ToolMcpApp, callLane, resLane string) bool {
	if callLane != resLane {
		return false
	}
	return call.MCP == nil || (call.MCP.ServerName == app.ServerName && call.MCP.ToolName == app.ToolName)
}

// appCallAt is a call and its result in one turn, their offsets in the record, and how many tool calls in the
// whole record carry the call's id.
type appCallAt struct {
	call          *marotte.EntryToolCall
	res           *marotte.EntryToolResult
	callAt, resAt int
	seen          int
}

// findAppCall reads the call and its result in turn; res is nil while the call has none.
func findAppCall(entries []marotte.Entry, turn, callID string) (appCallAt, error) {
	callAt, resAt, seen := -1, -1, 0
	resultID := marotte.ToolResultID(callID)
	for i := range entries {
		e := &entries[i]
		switch {
		case e.Kind == marotte.EntryKindToolCall && e.ID == callID:
			seen++
			if e.Turn == turn && callAt < 0 {
				callAt = i
			}
		case e.Kind == marotte.EntryKindToolResult && e.ID == resultID && e.Turn == turn:
			resAt = i
		}
	}
	if callAt < 0 {
		return appCallAt{}, errNoMcpApp
	}
	at := appCallAt{call: &marotte.EntryToolCall{}, callAt: callAt, resAt: resAt, seen: seen}
	if err := json.Unmarshal(entries[callAt].Payload, at.call); err != nil {
		return appCallAt{}, err
	}
	if resAt < 0 {
		return at, nil
	}
	at.res = &marotte.EntryToolResult{}
	if err := json.Unmarshal(entries[resAt].Payload, at.res); err != nil {
		return appCallAt{}, err
	}
	return at, nil
}

// turnSession is the session a turn_bind or the turn_open of turn names, "" when none does.
func turnSession(entries []marotte.Entry, turn string) string {
	session := ""
	for i := range entries {
		e := &entries[i]
		switch {
		case e.Kind == marotte.EntryKindTurnOpen && e.Turn == turn:
			var open marotte.EntryTurnOpen
			if json.Unmarshal(e.Payload, &open) == nil && open.SessionID != "" {
				session = open.SessionID
			}
		case e.Kind == marotte.EntryKindTurnBind && e.Turn == turn:
			var bind marotte.EntryTurnBind
			if json.Unmarshal(e.Payload, &bind) == nil && bind.SessionID != "" {
				session = bind.SessionID
			}
		}
	}
	return session
}

// invocationArguments is the object app's tool was invoked with, false when the input is not one. Kiro's deferred
// `tool_call` envelope ({tool_id, arguments}) holds the real arguments one level down; it is unwrapped only when
// its tool_id names app's own tool, so a direct tool whose schema takes those two keys keeps its arguments.
func invocationArguments(input json.RawMessage, app *marotte.ToolMcpApp) (json.RawMessage, bool) {
	if len(bytes.TrimSpace(input)) == 0 {
		return json.RawMessage(`{}`), true
	}
	if !isJSONObject(input) {
		return nil, false
	}
	var obj map[string]json.RawMessage
	_ = json.Unmarshal(input, &obj)
	if !isToolEnvelope(obj, app) {
		return input, true
	}
	args, ok := obj["arguments"]
	if !ok {
		return json.RawMessage(`{}`), true
	}
	return args, isJSONObject(args)
}

func isToolEnvelope(obj map[string]json.RawMessage, app *marotte.ToolMcpApp) bool {
	var toolID string
	if json.Unmarshal(obj["tool_id"], &toolID) != nil {
		return false
	}
	// KAS's resource id: tool::<server>::<tool>, or a power's or plugin's <kind>::<name>::tool::<server>::<tool>.
	own := "tool::" + app.ServerName + "::" + app.ToolName
	if toolID != own && !strings.HasSuffix(toolID, "::"+own) {
		return false
	}
	_, hasArgs := obj["arguments"]
	return len(obj) == 1 || (len(obj) == 2 && hasArgs)
}

func isJSONObject(raw json.RawMessage) bool {
	var obj map[string]json.RawMessage
	return json.Unmarshal(raw, &obj) == nil && obj != nil
}
