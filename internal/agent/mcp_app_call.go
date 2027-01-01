package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
)

// appCallVerdict is what the chat's permission policy says of one tool call an MCP App view makes itself.
type appCallVerdict int

const (
	appCallDeny appCallVerdict = iota
	appCallAllow
	appCallAsk
)

// mcpAppConsent judges m's view calling tool of m's server. KAS asks nothing for a view's call, so this is its only
// consent: a Bot chat, where nobody can answer an ask, is denied; otherwise the chat's own
// session judges it as KAS judges the model calling the same tool.
func (rt *Runtime) mcpAppConsent(ctx context.Context, m *mcpAppMount, tool string) (appCallVerdict, marotte.AppCallDecider, error) {
	if rt.mcpAppUnattended(ctx, m.chat) {
		return appCallDeny, marotte.AppCallByBotFloor, nil
	}
	sb := rt.coord.bridgeFor(m.chat)
	if sb == nil {
		return appCallDeny, "", errors.New("permissions/explain: the chat has no session")
	}
	var res *marotte.PolicyExplainResult
	err := sb.use(ctx, func(ctx context.Context, s engineSession) error {
		var callErr error
		res, callErr = explainMCPCall(ctx, s, s.SessionID(), m.server, tool)
		return callErr
	})
	if err != nil {
		return appCallDeny, "", err
	}
	switch {
	case res.IsExplicitAsk || res.Effect == "ask":
		return appCallAsk, marotte.AppCallByPolicy, nil
	case res.Effect == "allow":
		return appCallAllow, marotte.AppCallByPolicy, nil
	default:
		return appCallDeny, marotte.AppCallByPolicy, nil
	}
}

// mcpAppUnattended is a Bot chat: nobody is there to answer a view's ask or read its suggestion. It fails closed: a
// chat whose record cannot be read counts as unattended, since an ordinary verdict there would let a policy-allowed
// tool run in a Bot chat.
func (rt *Runtime) mcpAppUnattended(ctx context.Context, chatID marotte.ChatID) bool {
	rec, found, err := rt.coord.chatStore.Lookup(ctx, chatID)
	if err != nil && ctx.Err() == nil {
		slog.Warn("mcp app: chat record unreadable, the view is treated as unattended", "chat_id", chatID, "error", err)
	}
	return err != nil || !found || rec.Bot != nil
}

const (
	// mcpAppCallLimitBytes is KAS's cap on a view call's result, mcpAppCallResultBytes the same plus room for its
	// envelope. KAS refuses a larger result itself, so a reply past this bound is not one it meant to send.
	mcpAppCallLimitBytes  = 8 << 20
	mcpAppCallResultBytes = mcpAppCallLimitBytes + 64<<10
	// mcpAppCancelBudget bounds cancelCallTool; mcpAppCancelGrace is how long a cancelled call then waits for the
	// engine's -32800 or its result before it is filed as unknown.
	mcpAppCancelBudget      = 5 * time.Second
	mcpAppCancelGrace       = 10 * time.Second
	rpcCodeRequestCancelled = -32800
)

// mcpToolName is the MCP tool-name charset (https://modelcontextprotocol.io/specification/2025-11-25/server/tools,
// "Tool Names"). The name becomes the policy resource <server>/<tool>, so a slash or a glob character is refused.
var mcpToolName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

// handleMcpAppCall runs one tools/call the mount's view made itself. The mount, never the request, names the
// session, the server and the appToolCallId. The answer is NDJSON held open until the call ends: an Ask line while
// the reader decides, then one final line. The request's end, or the mount's, cancels the call.
func (rt *Runtime) handleMcpAppCall(w http.ResponseWriter, r *http.Request) {
	m, ok := rt.mcpApps.touch(r.PathValue("mount"))
	if !ok {
		answerMcpAppGone(w)
		return
	}
	var req marotte.McpAppCallRequest
	if !httpreply.DecodeJSON(w, r, &req) {
		return
	}
	args, ok := mcpAppCallArguments(req.Arguments)
	if !ok || !mcpToolName.MatchString(req.Name) {
		httpreply.BadRequest(w, "The tool name or its arguments are not valid.")
		return
	}
	call := &appCall{CallID: ids.NewMessageID(), Tool: req.Name, ArgumentsPreview: args}
	if !rt.mcpApps.beginCall(m, call.CallID, call.Tool) {
		answerMcpAppGone(w)
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "application/x-ndjson")
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(m.ctx, cancel)()
	line := rt.runMcpAppCall(ctx, m, call, args, func(l marotte.McpAppCallLine) { writeAppCallLine(w, rc, &l) })
	rt.recordAppCall(m, call)
	writeAppCallLine(w, rc, &line)
}

// mcpAppCallArguments is the call's arguments, {} when omitted, false unless they are a JSON object.
func mcpAppCallArguments(raw json.RawMessage) (json.RawMessage, bool) {
	if raw == nil {
		return json.RawMessage(`{}`), true
	}
	raw = bytes.TrimSpace(raw)
	return raw, len(raw) > 0 && raw[0] == '{'
}

func writeAppCallLine(w http.ResponseWriter, rc *http.ResponseController, l *marotte.McpAppCallLine) {
	raw, err := json.Marshal(l)
	if err != nil {
		slog.Error("mcp app: encode call line", "error", err)
		return
	}
	if _, err := w.Write(append(raw, '\n')); err != nil {
		return
	}
	_ = rc.Flush()
}

// appCall is one view call on its way through consent and the engine. started is set once its started row is
// filed, so its end files the matching end row.
type appCall struct {
	marotte.EntryAppCall
	started bool
}

// runMcpAppCall takes call through consent and, when it may run, the engine, setting its decider and status, and
// answers the final line. send writes an earlier line.
func (rt *Runtime) runMcpAppCall(
	ctx context.Context, m *mcpAppMount, call *appCall, args json.RawMessage, send func(marotte.McpAppCallLine),
) marotte.McpAppCallLine {
	verdict, by, err := rt.mcpAppConsent(ctx, m, call.Tool)
	call.DecidedBy = by
	if err != nil {
		if ctx.Err() != nil {
			call.Status = marotte.AppCallCancelled
			return appCallCancelledLine()
		}
		slog.Warn("mcp app: consent", "chat_id", m.chat, "tool", call.Tool, "error", err)
		call.Status = marotte.AppCallError
		return appCallErrorLine("The chat's permission policy could not be read.")
	}
	if verdict == appCallAsk {
		allow, answered := rt.askMcpAppCall(ctx, m, call, send)
		if !answered {
			call.Status = marotte.AppCallCancelled
			return appCallCancelledLine()
		}
		call.DecidedBy = marotte.AppCallByUser
		if !allow {
			call.Status = marotte.AppCallDenied
			return appCallDeniedLine("Denied on the app's card.")
		}
		// The answer was to the policy of its moment; a rule changed or a chat turned Bot meanwhile wins over it.
		again, by, err := rt.mcpAppConsent(ctx, m, call.Tool)
		switch {
		case err != nil:
			call.Status = marotte.AppCallError
			return appCallErrorLine("The chat's permission policy could not be read.")
		case again == appCallDeny:
			call.DecidedBy = by
			call.Status = marotte.AppCallDenied
			return appCallDeniedLine("Denied by the chat's permission policy, which changed while you were asked.")
		}
		verdict = appCallAllow
	}
	if verdict != appCallAllow {
		call.Status = marotte.AppCallDenied
		return appCallDeniedLine("Denied by the chat's permission policy.")
	}
	if err := rt.mcpAppStillBound(ctx, m); err != nil {
		call.Status = marotte.AppCallError
		if errors.Is(err, errMcpAppRewound) {
			return appCallErrorLine("The chat was rewound past this card, so its app view can no longer call its tools.")
		}
		return appCallErrorLine("The chat could not be read.")
	}
	if err := rt.startAppCall(m, call); err != nil {
		call.Status = marotte.AppCallError
		return appCallErrorLine("The app call could not be recorded, so it did not run.")
	}
	return rt.callMcpAppTool(ctx, m, call, args)
}

// askMcpAppCall holds call's ask on m, never in the turn's pending asks: only the tab holding the mount can deliver
// the call to its view, so only it answers. answered is false when the call or its mount ended first, or when the
// chat made a liveness decision (a turn opened or closed) while the ask waited: the reader answered a request
// made in a moment that has passed.
func (rt *Runtime) askMcpAppCall(
	ctx context.Context, m *mcpAppMount, call *appCall, send func(marotte.McpAppCallLine),
) (allow, answered bool) {
	answer, ok := rt.mcpApps.holdAsk(m, call.CallID)
	if !ok {
		return false, false
	}
	defer rt.mcpApps.dropAsk(m, call.CallID)
	rev := rt.coord.turns.chatRev(m.chat)
	send(marotte.McpAppCallLine{Ask: call.CallID})
	rt.publishAppCallState(m, call, marotte.AppCallAsking)
	select {
	case allow = <-answer:
		return allow, rt.coord.turns.chatRev(m.chat) == rev
	case <-ctx.Done():
		return false, false
	}
}

// errMcpAppRewound is a call of a view whose card a rewind cut.
var errMcpAppRewound = errors.New("mcp app: the chat was rewound past the card")

// mcpAppStillBound refuses a call of a view whose card a rewind cut since it was mounted: the engine no longer
// holds that call, so nothing it runs belongs to the card.
func (rt *Runtime) mcpAppStillBound(ctx context.Context, m *mcpAppMount) error {
	revert, _ := rt.chatStore.NewestRevert(ctx, m.chat)
	if revert == m.revert {
		return nil
	}
	entries, err := rt.chatStore.All(ctx, m.chat)
	if err != nil {
		return err
	}
	t, err := resolveMcpApp(entries, m.turn, m.callID)
	if err != nil || t.Fallback != "" || t.Session != m.session {
		return errMcpAppRewound
	}
	rt.mcpApps.noteRevert(m, revert)
	return nil
}

// callMcpAppTool runs call in the engine on the chat's session. The engine call outlives ctx: ctx's end sends
// cancelCallTool, and the call settles on what the engine answers next, or as unknown after the cancel grace.
func (rt *Runtime) callMcpAppTool(ctx context.Context, m *mcpAppMount, call *appCall, args json.RawMessage) marotte.McpAppCallLine {
	sb := rt.coord.bridgeFor(m.chat)
	if sb == nil {
		call.Status = marotte.AppCallError
		return appCallErrorLine("The chat has no open session.")
	}
	if ctx.Err() != nil {
		call.Status = marotte.AppCallCancelled
		return appCallCancelledLine()
	}
	rt.publishAppCallState(m, call, marotte.AppCallRunning)
	callCtx, stopCall := context.WithCancel(context.WithoutCancel(ctx))
	defer stopCall()
	callDone, cancelled := make(chan struct{}), make(chan struct{})
	var unanswered bool
	stop := context.AfterFunc(ctx, func() {
		defer close(cancelled)
		call.CancelSent = cancelMcpAppCall(ctx, sb, m, &call.EntryAppCall)
		grace := time.NewTimer(rt.mcpApps.cancelGrace)
		defer grace.Stop()
		select {
		case <-grace.C:
			unanswered = true
			stopCall()
		case <-callDone:
		}
	})
	var raw json.RawMessage
	err := sb.use(callCtx, func(ctx context.Context, s engineSession) error {
		if string(s.SessionID()) != m.session {
			return errMcpAppSessionMoved
		}
		var callErr error
		raw, callErr = observerCall(ctx, s, marotte.MethodMCPCallTool, marotte.MethodMCPCallTool, map[string]any{
			"serverName": m.server, "toolName": call.Tool, "appToolCallId": m.callID, "callId": call.CallID,
			"arguments": args,
		})
		return callErr
	})
	close(callDone)
	if !stop() {
		<-cancelled
	}
	rpc, refused := errors.AsType[*marotte.RPCError](err)
	switch {
	case err == nil:
		return appCallResultLine(&call.EntryAppCall, raw)
	case refused:
		call.Status = marotte.AppCallRefused
		if rpc.Code == rpcCodeRequestCancelled {
			call.Status = marotte.AppCallCancelled
		}
		if size, limit, ok := appResponseTooLarge(rpc); ok {
			call.Status, call.ResultBytes, call.LimitBytes = marotte.AppCallError, size, limit
		}
		return marotte.McpAppCallLine{Error: &marotte.McpAppCallError{Code: rpc.Code, Message: rpc.Message, Data: rpc.Data}}
	case errors.Is(err, errMcpAppSessionMoved):
		call.Status = marotte.AppCallError
		return appCallErrorLine("The chat moved to a new session, so this app view can no longer call its tools.")
	case unanswered:
		// The engine acknowledges a cancel for a call it has not registered yet, so its silence proves nothing.
		call.Status = marotte.AppCallUnknown
		return appCallCancelledLine()
	case ctx.Err() != nil:
		call.Status = marotte.AppCallCancelled
		return appCallCancelledLine()
	default:
		slog.Warn("mcp app: call", "chat_id", m.chat, "tool", call.Tool, "error", err)
		call.Status = marotte.AppCallError
		return appCallErrorLine("The app call failed.")
	}
}

// cancelMcpAppCall tells the engine to abort call, answering whether it was told.
func cancelMcpAppCall(ctx context.Context, sb *sharedBridge, m *mcpAppMount, call *marotte.EntryAppCall) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mcpAppCancelBudget)
	defer cancel()
	err := sb.use(ctx, func(ctx context.Context, s engineSession) error {
		_, err := observerCall(ctx, s, marotte.MethodMCPCancelCallTool, marotte.MethodMCPCancelCallTool,
			map[string]any{"callId": call.CallID})
		return err
	})
	if err != nil {
		slog.Warn("mcp app: cancel call", "chat_id", m.chat, "tool", call.Tool, "error", err)
	}
	return err == nil
}

// appResponseTooLarge reads KAS's McpAppResponseTooLargeError: the tool ran, and its result was over KAS's limit.
func appResponseTooLarge(rpc *marotte.RPCError) (size, limit int, ok bool) {
	var d struct {
		ErrorType  string `json:"errorType"`
		Bytes      int    `json:"bytes"`
		LimitBytes int    `json:"limitBytes"`
	}
	if json.Unmarshal(rpc.Data, &d) != nil || d.ErrorType != "McpAppResponseTooLargeError" {
		return 0, 0, false
	}
	return d.Bytes, d.LimitBytes, true
}

// appCallResultLine passes the engine's CallToolResult through, filing a tool error as an error.
func appCallResultLine(call *marotte.EntryAppCall, raw json.RawMessage) marotte.McpAppCallLine {
	if len(raw) > mcpAppCallResultBytes {
		call.Status, call.ResultBytes, call.LimitBytes = marotte.AppCallError, len(raw), mcpAppCallLimitBytes
		return appCallErrorLine(fmt.Sprintf("The tool's result is %d bytes, over the 8 MiB limit for an app call.", len(raw)))
	}
	var res struct {
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		call.Status = marotte.AppCallError
		return appCallErrorLine("The tool's result is not valid.")
	}
	call.ResultBytes = len(raw)
	call.Status = marotte.AppCallDone
	if res.IsError {
		call.Status = marotte.AppCallError
	}
	return marotte.McpAppCallLine{Result: raw}
}

func appCallErrorLine(msg string) marotte.McpAppCallLine {
	return marotte.McpAppCallLine{Error: &marotte.McpAppCallError{Code: marotte.RPCCodeInternal, Message: msg}}
}

func appCallCancelledLine() marotte.McpAppCallLine {
	return marotte.McpAppCallLine{Error: &marotte.McpAppCallError{Code: rpcCodeRequestCancelled, Message: "Request cancelled"}}
}

// appCallDeniedLine is a refusal as the view's SDK expects one from a tool: a result with isError.
func appCallDeniedLine(msg string) marotte.McpAppCallLine {
	type block struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	raw, _ := json.Marshal(struct {
		Content []block `json:"content"`
		IsError bool    `json:"isError"`
	}{Content: []block{{Type: marotte.ContentTypeText, Text: msg}}, IsError: true})
	return marotte.McpAppCallLine{Result: raw}
}

func (rt *Runtime) publishAppCallState(m *mcpAppMount, call *appCall, status marotte.AppCallStatus) {
	rt.bus.Broadcast(context.Background(), marotte.NewEvent(marotte.EventAppCallState, m.chat, marotte.AppCallStatePayload{
		Turn: m.turn, ToolCallID: m.callID, CallID: call.CallID, Tool: call.Tool, Status: status,
	}))
}

// handleMcpAppAsk delivers the reader's answer to one call ask the mount holds.
func (rt *Runtime) handleMcpAppAsk(w http.ResponseWriter, r *http.Request) {
	var ans marotte.McpAppAskAnswer
	if !httpreply.DecodeJSON(w, r, &ans) {
		return
	}
	live, held := rt.mcpApps.answerAsk(r.PathValue("mount"), r.PathValue("call"), ans.Allow)
	switch {
	case !live:
		answerMcpAppGone(w)
	case !held:
		httpreply.NotFound(w, "The app call is not waiting on an answer.")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
