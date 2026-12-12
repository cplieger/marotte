package translate

import (
	"context"
	"errors"
	"log/slog"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/notice"
	"github.com/cplieger/marotte/internal/turnlog"
)

// HandleElicitationCreate processes a _kiro/mcp/elicitation request: an MCP server asked for
// structured input mid-tool-call. The form is surfaced and CmdElicitationResponse answers on
// msg.ID. On v3 the body is NESTED under "elicitation". The pending-permissions tracker
// replays it on reconnect. KAS signals no upstream cancel. An MCP App view's own call names
// its card's tool call as toolCallId: that ask is the card's, and one for a card with no call
// in flight is answered cancel unshown.
func (t *Translator) HandleElicitationCreate(ctx context.Context, chatID marotte.ChatID, origin AskOrigin, msg *marotte.RPCResponse) {
	if msg.ID == nil {
		// No id means no route for the answer: drop rather than show an unanswerable dialog.
		slog.Warn("elicitation missing id", "chat_id", chatID)
		return
	}
	type elicitBody struct {
		RequestedSchema *marotte.ElicitationRequestSchema `json:"requestedSchema"`
		Mode            string                            `json:"mode"`
		Message         string                            `json:"message"`
		URL             string                            `json:"url"`
	}
	type elicitParams struct {
		SessionID   string     `json:"sessionId"`
		ToolCallID  string     `json:"toolCallId"`
		Elicitation elicitBody `json:"elicitation"`
	}
	reqID := *msg.ID
	p, err := decodeParams[elicitParams](msg)
	if err != nil {
		refuseAsk(ctx, chatID, origin, marotte.MethodElicitationCreate, reqID,
			marotte.ElicitationResult{Action: marotte.ElicitationActionCancel}, err)
		return
	}
	// KAS's URL gate passes an app-scheme or file link on a loopback host. The card is still shown, with the link
	// withheld, so the person chooses Decline or Skip (MCP 2025-11-25 cancel covers a link that cannot load).
	if p.Elicitation.Mode == marotte.ElicitationModeURL && !IsWebURL(p.Elicitation.URL) {
		slog.Warn("elicitation link is not an http or https URL; shown without it", "chat_id", chatID)
		p.Elicitation.URL = ""
	}

	// KAS sends this request outside its ask record, with no requester or ask id, so the step
	// registry attributes it.
	step := t.steps.refFor(p.SessionID)
	message := displayText(p.Elicitation.Message)
	payload := marotte.ElicitationNeededPayload{
		Mode:            p.Elicitation.Mode,
		Message:         message,
		URL:             p.Elicitation.URL,
		ToolCallID:      p.ToolCallID,
		RunID:           step.WorkflowID,
		NodeID:          step.NodeID,
		SessionID:       p.SessionID,
		RequestedSchema: displaySchema(p.Elicitation.RequestedSchema),
	}
	switch tool, state := t.appViews.ViewCallFor(chatID, p.SessionID, p.ToolCallID); state {
	case ViewCallIdle:
		refuseAsk(ctx, chatID, origin, marotte.MethodElicitationCreate, reqID,
			marotte.ElicitationResult{Action: marotte.ElicitationActionCancel}, errAppViewCallEnded)
		return
	case ViewCallLive:
		payload.FromAppView, payload.MCPTool = true, tool
	default:
		payload.MCPTool = t.askingTool(chatID, step, p.SessionID, p.ToolCallID)
	}
	evt := marotte.NewEvent(marotte.EventElicitationNeeded, chatID, payload)
	evt, filed := t.pendingPerms.PendingPermsAdd(ctx, reqID, "", evt, origin)
	if !filed {
		return
	}
	t.bus.Broadcast(ctx, evt)
	t.bus.Broadcast(ctx, marotte.NewEvent(marotte.EventWorkingLabel, chatID, marotte.WorkingLabelPayload{Label: marotte.WorkingLabelInput}))
	n := notice.Question(t.push.NoticeTarget(ctx, chatID, step.WorkflowID),
		step.NodeID, message)
	n.Ask = notice.AskKey(marotte.DecisionRequestID(evt.Payload))
	t.push.Notify(ctx, chatID, &n)
}

// errAppViewCallEnded is an elicitation naming an app card none of whose view calls is still running.
var errAppViewCallEnded = errors.New("elicitation: the app view call that asked has ended")

// askingTool is the MCP identity of the open call an elicitation names, from the turn of the session that asked: the
// step's run turn, the sub-agent's or the chat's own; KAS's request carries no server name of its own.
func (t *Translator) askingTool(chatID marotte.ChatID, step stepRef, session, toolCallID string) *marotte.MCPToolIdentity {
	if toolCallID == "" {
		return nil
	}
	var turn *turnlog.Turn
	var ok bool
	switch {
	case step.WorkflowID != "":
		turn, ok = t.runs.RunOpenTurn(step.WorkflowID, step.NodePath)
	case t.children.owns(chatID, session):
		turn, ok = t.subagentLogs.SubagentOpenTurn(chatID, session)
	default:
		turn, ok = t.turns.OwnTurn(chatID)
	}
	if !ok {
		return nil
	}
	call, ok := turn.OpenCallFor(toolCallID)
	if !ok || call.Call.MCP == nil {
		return nil
	}
	id := *call.Call.MCP
	return &id
}

// displaySchema passes every string the card shows through displayText, in place. Values the
// answer carries (property names, enum values, option consts, defaults) stay as sent, so a
// property with no title gets its sanitized name as one: the card labels it by name.
func displaySchema(s *marotte.ElicitationRequestSchema) *marotte.ElicitationRequestSchema {
	if s == nil {
		return nil
	}
	s.Title = displayText(s.Title)
	s.Description = displayText(s.Description)
	for name := range s.Properties {
		prop := s.Properties[name]
		if prop.Title == "" {
			prop.Title = name
		}
		prop.Title = displayText(prop.Title)
		prop.Description = displayText(prop.Description)
		for i := range prop.EnumNames {
			prop.EnumNames[i] = displayText(prop.EnumNames[i])
		}
		displayOptions(prop.OneOf)
		if prop.Items != nil {
			displayOptions(prop.Items.AnyOf)
		}
		s.Properties[name] = prop
	}
	return s
}

func displayOptions(opts []marotte.ElicitationEnumOption) {
	for i := range opts {
		opts[i].Title = displayText(opts[i].Title)
	}
}
