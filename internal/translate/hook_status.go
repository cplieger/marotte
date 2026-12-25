package translate

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/sanitize"
)

// hookUpdateBlock is the kind=="hook_update" sub-block of a session_info_update, one
// frame per hook execution. Name and Output are untrusted workspace content. Output
// stays raw so a malformed one costs the card its output, never the card.
type hookUpdateBlock struct {
	HookID      string          `json:"hookId"`
	OperationID string          `json:"operationId"`
	Name        string          `json:"name"`
	Status      string          `json:"status"`
	Output      json.RawMessage `json:"output"`
}

// hookOutput is a hook's `output`: a runCommand hook's (KAS handleHookAction) once it ran, what it printed and its
// exit code; a PostToolUse hook's top-level systemMessage (KAS emitHookInvoked), that text marked isSystemMessage and
// no exit code.
type hookOutput struct {
	Result *struct {
		Output          *string `json:"output"`
		ExitCode        *int    `json:"exitCode"`
		IsSystemMessage bool    `json:"isSystemMessage"`
	} `json:"result"`
}

// hookResult decodes the frame's output into its text, its exit code and whether the text is the hook's message to
// the user; an absent or malformed output is none of them.
func (h *hookUpdateBlock) hookResult() (printed string, exitCode *int, systemMessage bool) {
	var out hookOutput
	if len(h.Output) == 0 || json.Unmarshal(h.Output, &out) != nil || out.Result == nil {
		return "", nil, false
	}
	if out.Result.Output != nil {
		printed = sanitize.Output(*out.Result.Output)
	}
	return printed, out.Result.ExitCode, out.Result.IsSystemMessage
}

// couldHalt reports whether a card with status could have ended its UserPromptSubmit run's prompt before a turn
// opened. A cancel ends the prompt. KAS reports any non-zero exit failed but blocks only on exit 2, an exit-0
// decision, or a plugin decision, which carries no exit code.
func couldHalt(status marotte.ToolStatus, exitCode *int) bool {
	switch status {
	case marotte.ToolAborted:
		return true
	case marotte.ToolFailed:
		return exitCode == nil || *exitCode == 0 || *exitCode == 2
	default:
		return false
	}
}

// hookStatusCompleted is the wire status of a hook execution KAS reports as successful.
const hookStatusCompleted = "completed"

// hookStatusCanceled is the wire status of a hook execution KAS stopped before it ended.
const hookStatusCanceled = "canceled"

// hookStatusRunning is the frame kiro-cli 3.8.0 sends as a UserPromptSubmit command hook starts; the same
// operation's end frame follows, and it alone is the card.
const hookStatusRunning = "running"

// handleHookUpdate appends a `Hook fired` tool_call card to the turn a content frame with
// attr folds into (the chat's, or a step's run turn), in the lane of the sub-agent that ran
// it (subtask, "" for the session's own agent). Every hook is recorded: hooks.showStatus is
// applied where the transcript draws. A steer's UserPromptSubmit card is filed with its steer (holdForSteer).
func (t *Translator) handleHookUpdate(ctx context.Context, chatID marotte.ChatID, attr FrameAttribution, h *hookUpdateBlock, subtask string) {
	if h.Status == hookStatusRunning {
		return
	}
	call := hookToolCall(h, time.Now().UnixMilli(), t.workDir, t.liveHookTrigger(attr.SessionID, h))
	entry := marotte.EntryToolCallOf(&call)
	if t.holdForSteer(ctx, chatID, attr, subtask, &entry) {
		return
	}
	t.fileHook(ctx, chatID, attr, subtask, &entry)
}

func (t *Translator) fileHook(ctx context.Context, chatID marotte.ChatID, attr FrameAttribution, subtask string, entry *marotte.EntryToolCall) {
	turn, sc, ok := t.foldTarget(ctx, chatID, attr, "")
	if !ok {
		if attr.Step {
			t.lateStepHook(ctx, attr, subtask, entry)
		}
		return
	}
	sealed, err := turn.ToolCall(ctx, subtask, entry)
	t.publishSealed(ctx, sc, sealed)
	if err != nil {
		appendFailed(sc, "hook tool_call", err)
	}
}

// lateStepHook files a step's hook card after the path's closed turn: KAS runs UserPromptSubmit hooks on the words
// that resume a paused step before its next turn opens, and a hook that blocks them opens none.
func (t *Translator) lateStepHook(ctx context.Context, attr FrameAttribution, subtask string, call *marotte.EntryToolCall) {
	e := marotte.Entry{Kind: marotte.EntryKindToolCall, ID: call.ID, Lane: subtask}
	setPayload(&e, call)
	if err := t.runs.RunAppendAfterClosed(ctx, attr.RunID, attr.NodePath, &e); err != nil {
		appendFailed(runScope(attr.RunID), "late hook tool_call", err)
	}
}

func (t *Translator) liveHookTrigger(sessionID string, h *hookUpdateBlock) string {
	if t.hookTriggers == nil {
		return ""
	}
	trigger, _ := t.hookTriggers.HookTrigger(HookOperation{SessionID: sessionID, HookID: h.HookID, OperationID: h.OperationID})
	return trigger
}

// hookToolCall is a hook frame's Hook fired card. An Agent Plugin handler's trigger is its id's event; any other
// hook's is the listed one, empty when the hook list did not name it.
func hookToolCall(h *hookUpdateBlock, ts int64, workDir, trigger string) marotte.ToolCall {
	printed, exitCode, systemMessage := h.hookResult()
	status := hookToolStatus(h.Status)
	if exitCode != nil && *exitCode != 0 && status == marotte.ToolCompleted {
		status = marotte.ToolFailed
	}
	title := "Hook fired: " + displayText(h.Name)
	plugin, event, index, ok := pluginHandlerOf(h.HookID)
	if ok {
		title = "Hook fired: " + displayText(plugin) + " plugin, " + event + " handler " + index
		trigger = event
	}
	return marotte.ToolCall{
		ID:          "hook-" + h.OperationID,
		Title:       title,
		Kind:        marotte.ToolKindHook,
		Status:      status,
		Output:      printed,
		SourcePath:  hookSourcePath(workDir, h.HookID),
		HookTrigger: trigger,
		HookPlugin:  displayText(plugin),
		HookMessage: systemMessage && printed != "",
		Ts:          ts,
	}
}

// pluginHandlerOf splits an Agent Plugin handler's id, which KAS mints as `<plugin>#<Event>-<index>`. A plugin
// name may hold "#" but never "/", so the split is at the last "#" and a file hook's path never parses.
func pluginHandlerOf(hookID string) (plugin, event, index string, ok bool) {
	at := strings.LastIndexByte(hookID, '#')
	if at <= 0 || strings.ContainsAny(hookID[:at], "/\\") {
		return "", "", "", false
	}
	event, index, found := strings.Cut(hookID[at+1:], "-")
	if !found || index == "" || strings.Trim(index, "0123456789") != "" || !marotte.IsPluginHookEvent(event) {
		return "", "", "", false
	}
	return hookID[:at], event, index, true
}

// hookIDFileSep separates a hook file's absolute path from the hook's index in it.
const hookIDFileSep = "#hook-"

// hookSourcePath is the workspace-relative hook file a hook id names, or "". KAS mints a
// file hook's id as `<absolute path>#hook-<index>` and an agent profile's as
// `<profile id>#hook-<index>`; a file outside the workspace is a global hook.
func hookSourcePath(workDir, hookID string) string {
	at := strings.LastIndex(hookID, hookIDFileSep)
	if at <= 0 || workDir == "" {
		return ""
	}
	index := hookID[at+len(hookIDFileSep):]
	if index == "" || strings.Trim(index, "0123456789") != "" {
		return ""
	}
	file := hookID[:at]
	if !filepath.IsAbs(file) {
		return ""
	}
	rel := relPathIn(workDir, file)
	if filepath.IsAbs(rel) || rel == "." {
		return ""
	}
	return rel
}

// hookToolStatus maps the frame's status onto the card's terminal state. On the in-process
// hook path KAS hardcodes actionState:"Success" and sends no exit code, so a failed hook still
// arrives "completed" (kirodotdev/Kiro#11369); mapping from the wire paints red once a build
// reports failures. A canceled hook was stopped, not failed.
func hookToolStatus(s string) marotte.ToolStatus {
	switch s {
	case hookStatusCompleted:
		return marotte.ToolCompleted
	case hookStatusCanceled:
		return marotte.ToolAborted
	default:
		return marotte.ToolFailed
	}
}
