package agent

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
)

// initWorkspaceHandlers builds the one table of workspace-global notifications. Each may reach any resident session's
// lane (hooks/didChange goes only to sessions whose hook projection changed), so a method handled on one lane and
// dropped on another would be lost or not by which session KAS addressed; none may sit in chatHandlers or noopMethods.
func (rt *Runtime) initWorkspaceHandlers() {
	rt.workspaceHandlers = map[string]workspaceHandler{
		methodKiroHooksDidChange: func(_ context.Context, _ marotte.ChatID, _ acpResponder, _ uint64, msg *marotte.RPCResponse) {
			rt.hookTriggers.changed(msg.Params)
			rt.config.broadcastHooksChanged()
		},
		methodV3ProgressiveContext: func(ctx context.Context, _ marotte.ChatID, _ acpResponder, _ uint64, _ *marotte.RPCResponse) {
			rt.Broadcast(ctx, marotte.NewEvent(marotte.EventKiroDocsChanged, "", marotte.KiroDocsChangedPayload{}))
			// KAS sends this when its skill scan moved, which moves the loaded skill set.
			rt.standing.scanMoved()
		},
		methodV3Powers: func(ctx context.Context, _ marotte.ChatID, _ acpResponder, _ uint64, msg *marotte.RPCResponse) {
			rt.powers.itemsChanged(ctx, msg.Params)
		},
		methodKiroWorkflowRecipesChanged: func(ctx context.Context, _ marotte.ChatID, _ acpResponder, _ uint64, _ *marotte.RPCResponse) {
			rt.runs.recipes.invalidate()
			rt.Broadcast(ctx, marotte.NewEvent(marotte.EventRecipesChanged, "", marotte.RecipesChangedPayload{}))
		},
		methodV3Governance: func(_ context.Context, _ marotte.ChatID, _ acpResponder, _ uint64, msg *marotte.RPCResponse) {
			rt.config.applyGovernance(msg.Params)
		},
		methodKiroSandboxStatus: rt.onSandboxStatus,
		methodKiroConfigurationState: func(_ context.Context, _ marotte.ChatID, _ acpResponder, _ uint64, msg *marotte.RPCResponse) {
			rt.config.cacheConfigurationState(msg.Params)
			rt.standing.scanMoved()
		},
		methodKiroMemoryChanged: func(_ context.Context, _ marotte.ChatID, _ acpResponder, _ uint64, _ *marotte.RPCResponse) {
			rt.config.broadcastMemoriesChanged()
		},
		methodKiroMemorySyncStatus: func(_ context.Context, _ marotte.ChatID, _ acpResponder, _ uint64, _ *marotte.RPCResponse) {
			rt.config.broadcastMemorySyncChanged()
		},
		methodKiroCodeReviewChanged:         anyGeneration(rt.onCodeReviewChanged),
		methodKiroCodeIndexStatus:           rt.onCodeIndexStatus,
		methodKiroInAppNotificationsChanged: rt.onKiroNotices,
		methodV3PolicyChanged:               anyGeneration(rt.onPolicyChanged),
		methodV3PolicyError:                 anyGeneration(rt.translator.HandlePolicyError),
		methodV3SteeringDocs:                anyGeneration(rt.translator.HandleSteeringDocuments),
		methodKiroEnvironmentChanged:        anyGeneration(rt.onEnvironmentChanged),
		// A run lane's run:<id> keeps naming the run in the toast.
		methodV3SystemNotify: anyGeneration(rt.translator.HandleSystemNotify),
	}
}

// sandboxStatusUnavailable is `_kiro/sandbox/status`'s status while KAS's command sandbox is not running.
const sandboxStatusUnavailable = "unavailable"

// onSandboxStatus records whether KAS's command sandbox is unavailable, read only from a status about origin's own
// session when marotte's session/new minted it (or forked it from one it minted): KAS computes the status per session,
// such a session carries no pin and reads the process record, and a step's or a resumed session's reads its own pin.
// An unreadable frame, or a chat record that cannot be read, keeps the last value.
func (rt *Runtime) onSandboxStatus(ctx context.Context, chatID marotte.ChatID, origin acpResponder, _ uint64, msg *marotte.RPCResponse) {
	var p struct {
		SessionID marotte.SessionID `json:"sessionId"`
		Status    string            `json:"status"`
	}
	if err := json.Unmarshal(msg.Params, &p); err != nil || p.Status == "" {
		slog.Warn("sandbox status: kiro-cli sent one marotte cannot read, so the last status stands", "error", err)
		return
	}
	if own, ok := origin.(acpSession); !ok || p.SessionID != own.SessionID() {
		slog.Debug("sandbox status: dropped a status about a session other than its lane's own",
			"method", msg.Method, "session_id", logsafe.Field(string(p.SessionID)))
		return
	}
	foreign, err := rt.foreignChatSession(ctx, chatID, p.SessionID)
	switch {
	case err != nil:
		slog.Warn("sandbox status: the chat's record could not be read, so the last status stands",
			"chat_id", chatID, "error", err)
		return
	case foreign:
		slog.Debug("sandbox status: dropped a status about a session marotte did not open, which keeps its own pin",
			"chat_id", chatID, "session_id", logsafe.Field(string(p.SessionID)))
		return
	}
	rt.config.setSandboxStatus(p.Status == sandboxStatusUnavailable)
}

// foreignChatSession reports whether chatID's record names session as one marotte's session/new did not mint. The
// observer's and a run host's lanes have no chat record, and their sessions are marotte's own.
func (rt *Runtime) foreignChatSession(ctx context.Context, chatID marotte.ChatID, session marotte.SessionID) (bool, error) {
	if chatID == "" || marotte.IsRunHostChat(chatID) {
		return false, nil
	}
	c, found, err := rt.chatStore.Lookup(ctx, chatID)
	if err != nil || !found {
		return false, err
	}
	return c.SessionForeign(string(session)), nil
}

// workspaceHandler handles one workspace-global notification; origin is the session or engine it arrived on, nil on a
// lane with none, and gen is the engine generation that sent it, 0 when origin names none.
type workspaceHandler = func(
	ctx context.Context, chatID marotte.ChatID, origin acpResponder, gen uint64, msg *marotte.RPCResponse,
)

// anyGeneration is a workspace handler for state that does not die with the engine that sent it.
func anyGeneration(fn chatHandler) workspaceHandler {
	return func(ctx context.Context, chatID marotte.ChatID, _ acpResponder, _ uint64, msg *marotte.RPCResponse) {
		fn(ctx, chatID, msg)
	}
}

// dispatchWorkspace handles a workspace-global notification wherever it landed and reports whether method is one.
// Every lane's consumer calls it once per frame, before its own handlers; origin is the session or engine the frame
// arrived on.
func (rt *Runtime) dispatchWorkspace(
	ctx context.Context, chatID marotte.ChatID, origin acpResponder, msg *marotte.RPCResponse,
) (claimed bool) {
	if msg.ID != nil {
		return false
	}
	fn, ok := rt.workspaceHandlers[msg.Method]
	if !ok {
		return false
	}
	var gen uint64
	if g, ok := origin.(generationOrigin); ok {
		gen = g.Generation()
	}
	fn(ctx, chatID, origin, gen, msg)
	return true
}
