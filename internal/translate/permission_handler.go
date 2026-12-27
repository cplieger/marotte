package translate

import (
	"context"
	"log/slog"
	"slices"
	"strings"

	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/notice"
	"github.com/cplieger/marotte/internal/wirenum"
)

// askKindTurnApproval is the `_meta.kiro.askKind` of a turn approval.
const askKindTurnApproval = "turn_approval"

// ToolIDUpdateWorkflow is the `_meta.kiro.toolId` of a workflow plan approval, on the live ask
// and on the re-ask KAS restores after a restart.
const ToolIDUpdateWorkflow = "update_workflow"

type permOptionWire struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// HandlePermissionRequest processes session/request_permission. The v3 params are FLAT
// ({sessionId, toolCall, options}) and the correlation id is the envelope's msg.ID: a
// params-wrapped decode reads all zeros and answers on id 0, wedging the tool call.
func (t *Translator) HandlePermissionRequest(ctx context.Context, chatID marotte.ChatID, origin AskOrigin, msg *marotte.RPCResponse) {
	if msg.ID == nil {
		// No id, no route for the outcome: drop rather than show an unanswerable dialog.
		slog.Warn("permission request missing id", "chat_id", chatID)
		return
	}
	// Field order is fieldalignment's rather than the wire's.
	type permReq struct {
		SessionID string `json:"sessionId"`
		ToolCall  struct {
			ToolCallID string           `json:"toolCallId"`
			Title      string           `json:"title"`
			Kind       marotte.ToolKind `json:"kind"`
			Locations  []struct {
				Path string `json:"path"`
			} `json:"locations"`
		} `json:"toolCall"`
		Options []permOptionWire `json:"options"`
		// Meta carries KAS's ask identity, the turn approval's file list and the persistability
		// verdict (see acpPermissionMeta).
		Meta acpPermissionMeta `json:"_meta"`
	}
	reqID := *msg.ID
	req, err := decodeParams[permReq](msg)
	if err != nil {
		// CANCELLED names no option: the only safe answer when options[] could not be read.
		refuseAsk(ctx, chatID, origin, marotte.MethodRequestPermission, reqID, marotte.PermissionOutcomeCancelled(), err)
		return
	}

	options := make([]marotte.PermissionOption, len(req.Options))
	for i, o := range req.Options {
		// Name is the button text, a decision surface like the title; OptionID and Kind are echoed
		// identifiers and stay exactly as received.
		options[i] = marotte.PermissionOption{OptionID: o.OptionID, Name: displayText(o.Name), Kind: o.Kind}
	}

	// Workspace-relative, like every other path marotte puts on the wire.
	files := t.approvalFiles(&req.Meta.Kiro)

	// Persistability as a marotte CODE, not KAS's reason string. Absent means persistable, so only
	// present-and-false blocks the offer (a plain bool would block every pre-2.19.1 frame).
	var alwaysAllowBlocked marotte.AlwaysAllowBlock
	if c := req.Meta.Kiro.Consent.PersistableConsent; c != nil && !*c {
		alwaysAllowBlocked = marotte.AlwaysAllowBlockUnparseable
	}

	// A step's ask is attributed to its run whichever lane it arrived on; the node id says WHO asks.
	step, watch := askStep(&req.Meta.Kiro)
	var locations []string
	for _, l := range req.ToolCall.Locations {
		if l.Path != "" {
			locations = append(locations, displayText(t.relPath(l.Path)))
		}
	}
	mcpTool := mcpToolIdentity(&req.Meta.Kiro)
	title := displayText(req.ToolCall.Title)
	if name, ok := remoteWrapperAsk(&req.Meta.Kiro); ok {
		// KAS's own title here is its fallback "remote/<name>"; the transcript row titles the call <name>.
		title = displayText(name)
	}
	consent := permissionConsent(&req.Meta.Kiro.Consent, t.askReachOrigin(chatID, &req.Meta.Kiro))

	evt := marotte.NewEvent(marotte.EventPermissionNeeded, chatID, marotte.PermissionNeededPayload{
		MCPTool:       mcpTool,
		Consent:       consent,
		Command:       permissionCommand(req.Meta.Kiro.Command),
		CreateSession: createSessionAsk(req.Meta.Kiro.CreateSession),
		ToolCallID:    req.ToolCall.ToolCallID,
		// Every shown string here is a decision surface, defused: a Bidi override in the title could
		// render `rm -rf /workspace` as a harmless command (see displayText).
		Title:              title,
		Kind:               toolKindFromWire(req.ToolCall.Kind),
		RunID:              step.WorkflowID,
		NodeID:             step.NodeID,
		SessionID:          req.SessionID,
		Subagent:           req.Meta.Kiro.Requester.asker(),
		TurnApproval:       req.Meta.Kiro.AskKind == askKindTurnApproval,
		Watch:              watch,
		Locations:          locations,
		ConsentRound:       wirenum.Int(req.Meta.Kiro.ConsentRound),
		Options:            options,
		Files:              files,
		AlwaysAllowBlocked: alwaysAllowBlocked,
		AdminRequired:      ManagedConsentScope(req.Meta.Kiro.Consent.Scope),
		ClassifierNote:     classifierNote(req.Meta.Kiro.TrustClassifier),
		RejectionNote:      rejectionNote(&req.Meta.Kiro, options),
	})
	evt, filed := t.pendingPerms.PendingPermsAdd(ctx, reqID, req.Meta.Kiro.AskID, evt, origin)
	if !filed {
		return
	}
	t.bus.Broadcast(ctx, evt)
	t.bus.Broadcast(ctx, marotte.NewEvent(marotte.EventWorkingLabel, chatID, marotte.WorkingLabelPayload{Label: marotte.WorkingLabelApproval}))
	n := notice.Permission(t.push.NoticeTarget(ctx, chatID, step.WorkflowID),
		step.NodeID, title, len(files))
	n.Ask = notice.AskKey(marotte.DecisionRequestID(evt.Payload))
	t.push.Notify(ctx, chatID, &n)
}

// rejectionNote names the note a card offers with reject_once. KAS reads a note only on a tool
// approval (an ask carrying toolId, never a turn approval); keying the plan kind on toolId holds
// where KAS could not attach workflowPlan, and on the restored re-ask, which carries no consent.
func rejectionNote(k *acpPermissionKiroBlock, options []marotte.PermissionOption) marotte.RejectionNote {
	if k.ToolID == "" || k.AskKind == askKindTurnApproval ||
		!slices.ContainsFunc(options, func(o marotte.PermissionOption) bool { return o.Kind == "reject_once" }) {
		return ""
	}
	if k.ToolID == ToolIDUpdateWorkflow {
		return marotte.RejectionNotePlanEdits
	}
	return marotte.RejectionNoteReason
}

// nil on any other ask.
func (t *Translator) approvalFiles(k *acpPermissionKiroBlock) []marotte.ApprovalFile {
	if k.AskKind != askKindTurnApproval {
		return nil
	}
	files := make([]marotte.ApprovalFile, 0, len(k.Files))
	for _, f := range k.Files {
		files = append(files, marotte.ApprovalFile{
			Path:        t.relPath(f.Path),
			SnapshotURI: f.SnapshotURI,
			ActionID:    f.ToolCallID,
		})
	}
	return files
}

// askStep attributes an ask to the workflow step its requester names, falling back to the run
// a workflow WATCH polls for when no step asked.
func askStep(k *acpPermissionKiroBlock) (stepRef, *marotte.PermissionWatch) {
	step := k.Requester.step()
	w := k.WorkflowWatch
	if w == nil || w.WorkflowID == "" {
		return step, nil
	}
	if step.WorkflowID == "" {
		step = stepRef{WorkflowID: w.WorkflowID, NodeID: w.NodeID}
	}
	return step, &marotte.PermissionWatch{WorkflowID: w.WorkflowID, NodeID: w.NodeID}
}

// remoteWrapperAsk is the built-in an ask from KAS's remote wrapper runs. Its id and identity must
// name the same tool: an ask whose two fields disagree keeps the MCP rendering.
func remoteWrapperAsk(k *acpPermissionKiroBlock) (string, bool) {
	name, ok := remoteWrappedTool(k.ToolID)
	if !ok || k.MCPTool.Identity.ServerName != remoteWrapperServer || k.MCPTool.Identity.ToolName != name {
		return "", false
	}
	return name, true
}

// mcpToolIdentity is the MCP server and tool an ask names, nil unless both are or when the ask
// is the remote wrapper's, which names a built-in.
func mcpToolIdentity(k *acpPermissionKiroBlock) *marotte.MCPToolIdentity {
	if _, ok := remoteWrapperAsk(k); ok {
		return nil
	}
	serverName := displayText(k.MCPTool.Identity.ServerName)
	toolName := displayText(k.MCPTool.Identity.ToolName)
	if serverName == "" || toolName == "" {
		return nil
	}
	return &marotte.MCPToolIdentity{ServerName: serverName, ToolName: toolName}
}

// askReachOrigin is what an ask's always reaches are named from: whether a workflow step asked,
// and whether the session at the root of its launch chain is a run host's. The root is the one
// requester.rootSessionId names when marotte holds it, else the lane the ask arrived on.
func (t *Translator) askReachOrigin(chatID marotte.ChatID, k *acpPermissionKiroBlock) reachOrigin {
	root := chatID
	if k.Requester != nil && k.Requester.RootSessionID != "" {
		if c, ok := t.sessions.ChatForACPSession(k.Requester.RootSessionID); ok {
			root = c
		}
	}
	return reachOrigin{step: k.Requester.step().WorkflowID != "", runRoot: marotte.IsRunHostChat(root)}
}

type reachOrigin struct {
	step, runRoot bool
}

// reach names the rule an always answer kept at KAS's scope covers for this origin, false for a
// scope the card does not offer: workspace, since one marotte is one HOME and one workspace root,
// so the user file already holds every rule, and any scope KAS adds later.
func (o reachOrigin) reach(scope string) (marotte.AlwaysReach, bool) {
	session, launching := marotte.AlwaysReachChat, marotte.AlwaysReachLaunchingChat
	if o.step {
		session = marotte.AlwaysReachStep
	}
	if o.runRoot {
		launching = marotte.AlwaysReachRun
	}
	for _, r := range []marotte.AlwaysReach{session, launching, marotte.AlwaysReachUser} {
		if r.ConsentScope() == scope {
			return r, true
		}
	}
	return "", false
}

// permissionConsent is what an ask is about, nil when KAS named no capability. The subject
// and folder are decision surfaces like the title, so the shown copies are defused the same
// way while the raw ones stay the rule keys; the capability is an identifier the answer echoes.
func permissionConsent(c *acpConsentMeta, origin reachOrigin) *marotte.PermissionConsent {
	if c.Capability == "" {
		return nil
	}
	subject := c.subject()
	out := &marotte.PermissionConsent{Capability: c.Capability, Subject: displayText(subject), Resource: subject}
	if i := strings.LastIndex(subject, "/"); strings.HasPrefix(c.Capability, "fs_") && i > 0 {
		// A folder whose shown copy reads the same as the subject's would be two identical
		// choices that save different rules.
		if folder := subject[:i] + "/**"; displayText(folder) != out.Subject {
			out.Folder, out.FolderResource = displayText(folder), folder
		}
	}
	for _, scope := range c.Scopes {
		if r, ok := origin.reach(scope); ok && !slices.Contains(out.Reaches, r) {
			out.Reaches = append(out.Reaches, r)
		}
	}
	return out
}

// maxApprovalCommandBytes is above any command a person vets in the card's box and matches
// what the record keeps of one input member; every pending ask rides the SSE connect's one
// pending_snapshot frame, under the hub's 1 MiB frame cap.
const maxApprovalCommandBytes = 8 << 10

// permissionCommand is the command an ask shows, nil when it names none. Past the cap the head
// and the tail both stay, so a suffix such as `; rm -rf ~` is never what the cut hides.
func permissionCommand(raw string) *marotte.PermissionCommand {
	if raw == "" {
		return nil
	}
	clean := displayLines(raw)
	if len(clean) <= maxApprovalCommandBytes {
		return &marotte.PermissionCommand{Text: clean}
	}
	head := textsafe.CapBytes(clean, maxApprovalCommandBytes/2)
	tail := textsafe.CapBytesTail(clean, maxApprovalCommandBytes/2)
	return &marotte.PermissionCommand{Text: head, Tail: tail, OmittedBytes: wirenum.Int(len(clean) - len(head) - len(tail))}
}

// ManagedConsentScope reports whether scope, an ask's `_meta.kiro.consent.scope`, is one KAS gives an
// organization's rules (its Kiro policy and the machine's managed settings, both read as managed_rule): no allow
// rule, Always allow or hook settles such an ask, so a person must answer it.
func ManagedConsentScope(scope string) bool {
	return scope == "organization" || scope == "administration"
}

// ConsentScopeKiro is the `_meta.kiro.consent.scope` of Kiro's own ask rules, such as the one guarding the files it
// loads or runs in later sessions; an explicit ask at it outranks every allow rule.
const ConsentScopeKiro = "kiro"

// createSessionAsk is the shown form of a create_session ask, nil on any other ask.
func createSessionAsk(a *acpCreateSessionAsk) *marotte.CreateSessionAsk {
	if a == nil {
		return nil
	}
	out := &marotte.CreateSessionAsk{}
	if p := permissionCommand(a.Prompt); p != nil {
		out.Prompt = *p
	}
	if r := a.Requested; r != nil {
		out.Agent, out.Model, out.Effort = displayText(r.Agent), displayText(r.ModelID), displayText(r.EffortLevel)
	}
	return out
}
