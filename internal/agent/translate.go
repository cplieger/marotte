// ACP → domain event translation: translateACPEvent is the single dispatch point, handlers live in
// translate_*.go. An unhandled `_kiro/*` extension logs at Debug (an unstable namespace).

package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

// A global handler gets an empty chatID.
type chatHandler = func(ctx context.Context, chatID marotte.ChatID, msg *marotte.RPCResponse)

type askHandler = func(ctx context.Context, chatID marotte.ChatID, origin translate.AskOrigin, msg *marotte.RPCResponse)

func ignoreAttribution(fn func(context.Context, marotte.ChatID, json.RawMessage)) sessionUpdateHandler {
	return func(ctx context.Context, chatID marotte.ChatID, raw json.RawMessage, _ translate.FrameAttribution) {
		fn(ctx, chatID, raw)
	}
}

// initDispatch builds the method → handler maps once, eagerly: several bridge goroutines read them.
func (rt *Runtime) initDispatch() {
	// The request-shaped asks, behind both doors (routeInboundRequest, dispatchRequest).
	rt.askHandlers = map[string]askHandler{
		// Answered on a short budget for a scheduled run and in an automatic Bot turn.
		marotte.MethodRequestPermission: rt.permissionWithBotFloor(
			rt.runs.permissionWithUnattendedFloor(rt.askReportsStepProgress(rt.translator.HandlePermissionRequest)),
		),
		marotte.MethodElicitationCreate: rt.askReportsStepProgress(rt.translator.HandleElicitationCreate),
		// Gated on the _meta.kiro.userInput initialize capability (bridge.go).
		marotte.MethodKiroUserInput: rt.askReportsStepProgress(rt.translator.HandleUserInput),
	}
	rt.chatHandlers = map[string]chatHandler{
		marotte.MethodSessionUpdate: rt.handleSessionUpdate,
		// v3 _kiro/* notifications.
		methodV3RateLimit:            rt.translator.HandleRateLimit,
		methodV3CustomAgentNotFound:  rt.coord.noteBotRoleMissing(rt.translator.HandleAgentNotFound),
		methodV3CustomAgentConfigErr: rt.translator.HandleAgentConfigError,
		methodV3MCPStatus:            rt.translator.HandleMCPStatus,
		methodV3CodeReferences:       rt.translator.HandleCodeReferences,
		// Live once KAS installs the safety gate (translate/safety.go).
		methodV3SafetyStatusChanged: rt.translator.HandleSafetyStatusChanged,
		methodV3SafetyPropertiesChg: rt.translator.HandleSafetyPropertiesChanged,
		// Wrapped so the run clock (run_bounds.go) sees start/pause/finish; run_start is an agent run's only frame.
		methodWFRunStart:    rt.runs.observeStart,
		methodWFRunComplete: rt.runs.observeComplete,
		// A step's question text, its only carrier; also on a run host's door ((*Runtime).dispatch).
		methodKiroSessionNotify: rt.runs.onNotify,
		// An in-process spec write by a spec-mode session (spec_checkpoint.go).
		methodV3SpecPhaseCheckpoint: rt.handleSpecPhaseCheckpoint,
		// A custom agent's own knowledge bases; the Settings list never shows them.
		methodKiroKnowledgeIndexingStarted:   rt.translator.HandleKnowledgeIndexing(marotte.KnowledgeIndexingStarted),
		methodKiroKnowledgeIndexingCompleted: rt.translator.HandleKnowledgeIndexing(marotte.KnowledgeIndexingCompleted),
		methodKiroJobUpdate:                  rt.translator.HandleJobUpdate,
		methodKiroToolContentChunk:           rt.translator.HandleToolContentChunk,
	}
	for method, kind := range map[string]marotte.RunProgressKind{
		methodWFNodeStart:     marotte.RunProgressNodeStart,
		methodWFNodeComplete:  marotte.RunProgressNodeComplete,
		methodWFNodePaused:    marotte.RunProgressNodePaused,
		methodWFPaused:        marotte.RunProgressPaused,
		methodWFLoopIteration: marotte.RunProgressLoopIteration,
		methodWFWatchPoll:     marotte.RunProgressWatchPoll,
		methodWFStepsQueued:   marotte.RunProgressStepsQueued,
	} {
		rt.chatHandlers[method] = rt.translator.RunProgressHandler(kind)
	}
	// A run-level pause stops the clock; node pauses do not. Two wrappers over different collaborators, ordered:
	// the clock parks before anything can resume.
	rt.chatHandlers[methodWFPaused] = rt.runs.observePaused(
		rt.runs.healPaused(rt.chatHandlers[methodWFPaused]),
	)
	// A completed node is the only honest evidence a pause cleared.
	rt.chatHandlers[methodWFNodeComplete] = rt.runs.healProgress(rt.chatHandlers[methodWFNodeComplete])
	// Outermost, so a frame is read for asks after its lease and clocks moved.
	for _, method := range []string{
		methodWFRunStart, methodWFRunComplete, methodWFNodeStart, methodWFNodeComplete,
		methodWFNodePaused, methodWFPaused, methodWFLoopIteration, methodWFStepsQueued,
	} {
		rt.chatHandlers[method] = rt.runs.asksOnFrame(rt.chatHandlers[method])
	}
	rt.chatHandlers[methodWFWatchPoll] = rt.runs.asksOnMotion(rt.chatHandlers[methodWFWatchPoll])
	// Every workflow frame is the run's activity, which its silence is measured from (run_silence.go).
	for _, method := range []string{
		methodWFRunStart, methodWFRunComplete, methodWFNodeStart, methodWFNodeComplete,
		methodWFNodePaused, methodWFPaused, methodWFLoopIteration, methodWFStepsQueued, methodWFWatchPoll,
	} {
		rt.chatHandlers[method] = rt.runs.framed(rt.chatHandlers[method])
	}
	// Recognised and ignored, kept out of the Debug log.
	rt.noopMethods = map[string]struct{}{
		methodV3SessionsChanged: {},
		methodV3ToolsDidChange:  {},
	}
	rt.initWorkspaceHandlers()
	// Eager: several bridge goroutines read it.
	rt.sessUpdateHandlers = map[marotte.ACPUpdateKind]sessionUpdateHandler{
		marotte.ACPUpdateAgentChunk: func(ctx context.Context, chatID marotte.ChatID, raw json.RawMessage, attr translate.FrameAttribution) {
			rt.translator.HandleAssistantChunk(ctx, chatID, raw, false, attr)
		},
		marotte.ACPUpdateThoughtChunk: func(ctx context.Context, chatID marotte.ChatID, raw json.RawMessage, attr translate.FrameAttribution) {
			rt.translator.HandleAssistantChunk(ctx, chatID, raw, true, attr)
		},
		marotte.ACPUpdateToolCall:   rt.translator.HandleToolCall,
		marotte.ACPUpdateToolUpdate: rt.translator.HandleToolCallUpdate,
		marotte.ACPUpdatePlan:       rt.translator.HandlePlan,
		marotte.ACPUpdateModeChange: rt.coord.keepBotRole(ignoreAttribution(rt.translator.HandleModeUpdate)),
		// The metadata channels.
		marotte.ACPUpdateSessionInfo: rt.translator.HandleSessionInfoUpdate,
		marotte.ACPUpdateUsage:       ignoreAttribution(rt.translator.HandleUsageUpdate),
		// The only frame telling marotte that KAS moved the effort level or the messaging switch, or offered
		// workflowLaunch, itself.
		marotte.ACPUpdateConfigOption: rt.coord.observeMessaging(
			rt.coord.healWorkflowLaunch(rt.coord.healEffort(rt.translator.HandleConfigOptionUpdate)),
		),
		// The slash-menu catalog; any session's own frame feeds it.
		marotte.ACPUpdateAvailableCommands: rt.translator.HandleAvailableCommandsUpdate,
		translate.UserChunkKind:            rt.translator.HandleJobNotice,
	}
	// A parentless run's host session folds content into the run record and reads step metering; chat-only kinds are
	// dropped, since `run:<id>` has no chat record.
	rt.runStepHandlers = map[marotte.ACPUpdateKind]sessionUpdateHandler{
		marotte.ACPUpdateAgentChunk:   rt.sessUpdateHandlers[marotte.ACPUpdateAgentChunk],
		marotte.ACPUpdateThoughtChunk: rt.sessUpdateHandlers[marotte.ACPUpdateThoughtChunk],
		marotte.ACPUpdateToolCall:     rt.translator.HandleToolCall,
		marotte.ACPUpdateToolUpdate:   rt.translator.HandleToolCallUpdate,
		marotte.ACPUpdateSessionInfo:  rt.translator.HandleStepInfoUpdate,
	}
}

// translateACPEvent is the sole entry point from a session's forward goroutine, origin being the session msg arrived
// on. Every branch returns promptly; long work belongs in a goroutine.
func (rt *Runtime) translateACPEvent(chatID marotte.ChatID, origin acpResponder, msg *marotte.RPCResponse) {
	ctx, cancel := rt.lifecycle.derivedContext()
	defer cancel()

	// A run host session's frames take their own door.
	if marotte.IsRunHostChat(chatID) {
		rt.dispatch(ctx, chatID, origin, msg)
		return
	}

	if msg.ID != nil && rt.routeInboundRequest(ctx, chatID, origin, msg) {
		return
	}
	if rt.dispatchWorkspace(ctx, chatID, msg) {
		return
	}

	// The id test keeps a future request-shaped method in this map from being swallowed.
	if fn, ok := rt.chatHandlers[msg.Method]; ok && msg.ID == nil {
		fn(ctx, chatID, msg)
		return
	}
	// Same reason: one landing in the noop table would return unanswered, and log nothing.
	if _, ok := rt.noopMethods[msg.Method]; ok && msg.ID == nil {
		return
	}
	// An unrecognised request must be answered: KAS's ext-method calls have no timeout, so silence wedges the turn
	// and every later prompt 409s. -32601, not -32603, so a deliberate refusal does not read as our fault.
	if msg.ID != nil {
		slog.Warn("chat session: refusing an unexpected peer request",
			"method", msg.Method, "chat_id", chatID, "id", *msg.ID)
		if err := respondOn(ctx, rt.bridge.mgr, chatID, origin, msg, nil,
			&marotte.RPCError{
				Code:    marotte.RPCCodeMethodNotFound,
				Message: "unsupported on the chat session: " + msg.Method,
			}); err != nil {
			slog.Error("chat session: refusal could not be delivered; the turn may be wedged",
				"method", msg.Method, "chat_id", chatID, "error", err)
		}
		return
	}
	// Debug rather than a silent drop; nothing is owed for a notification.
	if strings.HasPrefix(msg.Method, "_kiro/") {
		slog.Debug("unhandled kiro extension",
			"method", msg.Method, "chat_id", chatID)
	}
}

// Every arm owes a response, on origin.
func (rt *Runtime) routeInboundRequest(ctx context.Context, chatID marotte.ChatID, origin acpResponder, msg *marotte.RPCResponse) bool {
	if rt.inbound.handleFSRequest(ctx, chatID, origin, msg) {
		return true
	}
	// Confined execution of KAS's own fs verbs.
	if rt.inbound.handleKiroFSRequest(ctx, chatID, origin, msg) {
		return true
	}
	if rt.inbound.handleKiroClientRequest(ctx, chatID, origin, msg) {
		return true
	}
	if rt.inbound.handleKiroSearchRequest(ctx, chatID, origin, msg) {
		return true
	}
	// Must be answered: KAS rethrows a store or delete failure into MCP connect.
	if rt.inbound.handleKiroSecretRequest(ctx, chatID, origin, msg) {
		return true
	}
	if strings.HasPrefix(msg.Method, methodTermPrefix) {
		rt.handleTerminalRequest(ctx, chatID, origin, msg.Method, msg)
		return true
	}
	if fn, ok := rt.askHandlers[msg.Method]; ok {
		fn(ctx, chatID, origin, msg)
		return true
	}
	return false
}

// askReportsStepProgress reports a step's ask as progress before the handler, attributed by session id and the
// requester's workflow (absent on an elicitation, which falls to the step registry), through the run host
// session's key when it arrived on one.
func (rt *Runtime) askReportsStepProgress(inner askHandler) askHandler {
	return func(ctx context.Context, chatID marotte.ChatID, origin translate.AskOrigin, msg *marotte.RPCResponse) {
		var params struct {
			Meta struct {
				Kiro struct {
					Requester struct {
						Workflow *translate.ACPWorkflowMeta `json:"workflow"`
					} `json:"requester"`
				} `json:"kiro"`
			} `json:"_meta"`
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(msg.Params, &params) == nil {
			wf := params.Meta.Kiro.Requester.Workflow
			var attr translate.FrameAttribution
			if runID := marotte.RunHostWorkflowID(chatID); runID != "" {
				attr = rt.translator.StepAttribution(runID, params.SessionID, wf)
			} else {
				attr = rt.translator.Attribute(chatID, params.SessionID, wf)
			}
			rt.translator.ReportStepProgress(attr)
		}
		inner(ctx, chatID, origin, msg)
	}
}

func (rt *Runtime) handleSessionUpdate(ctx context.Context, chatID marotte.ChatID, msg *marotte.RPCResponse) {
	env, base, ok := translate.DecodeSessionUpdate(msg.Params)
	if !ok {
		return
	}

	// The one shared classifier, so a step frame classifies the same through either door.
	attr := rt.translator.Attribute(chatID, env.SessionID, base.Meta.Kiro.Workflow)

	// A replayed frame is history: live handlers would open a phantom turn nothing ends. The gate is per frame, since current-state frames are untagged.
	if base.Meta.Kiro.Replay {
		// The load-time credit total is the session's current figure, not history (InfoKindSessionUsage).
		if base.Kind == marotte.ACPUpdateSessionInfo && base.Meta.Kiro.Kind == translate.InfoKindSessionUsage && attr.ChatOwned() {
			rt.translator.HandleSessionInfoUpdate(ctx, chatID, env.Update, attr)
			return
		}
		// A load in flight consumes the frame; otherwise it is dropped.
		if !rt.replay.ingestReplayFrame(chatID, base.Kind, env.Update) {
			slog.Debug("session/update: dropping replayed frame, no load in flight",
				"chat_id", chatID, "kind", base.Kind)
		}
		return
	}

	// After the replay gate: history is not progress.
	rt.translator.ReportStepProgress(attr)
	rt.reportStepHeadway(attr, base.Kind)
	if attr.Step {
		rt.runs.askTurnEdge(attr.RunID, env.SessionID, base.Edge())
	}

	// The decode reported an unnamed kind, so a miss is a named kind this door does not consume.
	fn, handled := rt.sessionUpdateHandlers()[base.Kind]
	if !handled {
		return
	}
	fn(ctx, chatID, env.Update, attr)
}

// reportStepHeadway refills a run's heal budget (Runs.healHeadway) on a step's model output. Only output kinds count:
// a metering or info frame says the session is alive, not that a resume got any work done.
func (rt *Runtime) reportStepHeadway(attr translate.FrameAttribution, kind marotte.ACPUpdateKind) {
	if !attr.Step || attr.RunID == "" {
		return
	}
	switch kind {
	case marotte.ACPUpdateAgentChunk, marotte.ACPUpdateThoughtChunk, marotte.ACPUpdateToolCall, marotte.ACPUpdateToolUpdate:
		rt.runs.healHeadway(attr.RunID)
	}
}

// handleRunStepFrame is a parentless run host session's session/update door: a step's frame is folded into the run
// record, and replayed frames and the host's own are dropped.
func (rt *Runtime) handleRunStepFrame(ctx context.Context, chatID marotte.ChatID, msg *marotte.RPCResponse) {
	env, base, ok := translate.DecodeSessionUpdate(msg.Params)
	if !ok || base.Meta.Kiro.Replay {
		return
	}
	if sb := rt.bridge.mgr.get(chatID); sb != nil && marotte.SessionID(env.SessionID) == sb.SessionID() {
		// A turn KAS started on the host (marotte.RunHostAgent owns why it can): no step's output, heal or headway.
		if base.Edge() == translate.TurnEdgeStart {
			slog.Info("a run's host session took a turn", "workflow_id", marotte.RunHostWorkflowID(chatID),
				"session_id", env.SessionID)
		}
		return
	}
	attr := rt.translator.StepAttribution(marotte.RunHostWorkflowID(chatID), env.SessionID, base.Meta.Kiro.Workflow)
	rt.translator.ReportStepProgress(attr)
	rt.reportStepHeadway(attr, base.Kind)
	rt.runs.askTurnEdge(marotte.RunHostWorkflowID(chatID), env.SessionID, base.Edge())
	fn, handled := rt.runStepHandlers[base.Kind]
	if !handled {
		return
	}
	fn(ctx, chatID, env.Update, attr)
}

type sessionUpdateHandler = func(ctx context.Context, chatID marotte.ChatID, raw json.RawMessage, attr translate.FrameAttribution)

func (rt *Runtime) sessionUpdateHandlers() map[marotte.ACPUpdateKind]sessionUpdateHandler {
	return rt.sessUpdateHandlers
}
