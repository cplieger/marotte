// Package translate decodes ACP notifications from kiro-cli bridges and dispatches them
// as domain events (SSE broadcasts, chat-store mutations); Runtime stays the coordinator.
package translate

import (
	"cmp"
	"encoding/json"
	"reflect"
	"strings"

	"github.com/cplieger/go/kirocli"
	"github.com/cplieger/marotte/internal/marotte"
)

// acpChunkWire is the wire shape for agent_message_chunk and agent_thought_chunk
// session updates. A nested subagent's chunks ride the parent session id and carry
// _meta.kiro.agentSubtaskId naming the tool call they belong to.
type acpChunkWire struct {
	Content struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Meta acpKiroMeta `json:"_meta"`
}

// acpToolCallContentBlock is one element in a tool_call or tool_call_update's content
// array. On a diff block, KAS's edit tools send whole-file OldText/NewText (others a hunk
// pair), so a line count must diff the two sides.
type acpToolCallContentBlock struct {
	Type    string `json:"type"`
	Path    string `json:"path"`
	OldText string `json:"oldText"`
	NewText string `json:"newText"`
	// TerminalID is set on a type:"terminal" block: this tool call's output is that
	// terminal's stream, rendered on the tool CARD.
	TerminalID string `json:"terminalId"`
	Content    struct {
		Text string `json:"text"`
	} `json:"content"`
}

// acpKiroMeta is the top-level `_meta` carrying a `kiro` block. Kind=="agent-subtask"
// marks a subagent card, AgentSubtaskID links it to its nested chunk deltas. Kiro.HookAsk
// marks a pre-tool-use hook's ask card (KAS has no ToolKind "hook"); it gates nothing.
type acpKiroMeta struct {
	Kiro acpKiroBlock `json:"kiro"`
}

// acpKiroBlock is the `kiro` object inside an `_meta`, named so it can carry the census.
type acpKiroBlock struct {
	// Refusal is present only on the agent_message_chunk carrying a model-refusal
	// explanation. The turn then ends with core stopReason "refusal".
	Refusal *acpRefusalMeta `json:"refusal"`
	// DisclosedContext identifies the skill or steering document a `disclose_context` call
	// loaded. KAS persists it, so the activation renders as itself after a reload.
	DisclosedContext *acpDisclosedContext `json:"disclosedContext,omitempty"`
	// PolicyDenial is KAS's persisted reason for a tool call the Cedar policy refused, so a
	// refusal is not mistaken for a broken command.
	PolicyDenial *acpPolicyDenial   `json:"policyDenial,omitempty"`
	Checkpoint   *acpCheckpointMeta `json:"checkpoint"`
	// OutputTransformation rides the terminal tool_call_update, live and replayed, when KAS
	// offloaded an output of 30,000+ characters to a file.
	OutputTransformation *acpOutputTransformation `json:"outputTransformation,omitempty"`
	// CodeIndex rides code_index_explore's frames, live (its build progress too) and replayed.
	CodeIndex *acpCodeIndexMeta `json:"codeIndex,omitempty"`
	// McpApp binds an MCP App view to the call. It rides every tool_call_update of a ui:// tool;
	// an unanswered end carries no result.
	McpApp *acpMcpApp `json:"mcpApp,omitempty"`
	// TrustClassifier is KAS's safety check handing a pending call to a person (decision "prompt").
	TrustClassifier *acpTrustClassifier `json:"trustClassifier,omitempty"`
	// Job marks a tool call KAS moved into a background job, with End once the job ended.
	Job            *acpJobMeta `json:"job,omitempty"`
	Kind           string      `json:"kind"`
	AgentSubtaskID string      `json:"agentSubtaskId"`
	// ToolID is KAS's machine name for the few tool calls it stamps one on (`disclose_context`,
	// `user_input`). Not model- or locale-composed, so the internal-tool suppression keys on it.
	ToolID string `json:"toolId"`
	// ServerName is stamped from engine config by KAS's MCP wrapper and Power routes, but
	// kiro_powers' own serverName argument reaches it too, so it names an MCP call only beside
	// KAS's `@…<server>/<tool>` title (mcpCallIdentity).
	ServerName string `json:"serverName"`
	// WorkflowID names the run a `run_workflow` invocation started. On a REPLAY it is the only
	// channel carrying it: replayed `rawOutput` is prose (kiro-cli 2.21.4).
	WorkflowID string `json:"workflowId"`
	// ReplayID is the `messageId` KAS reports for this message on REPLAY; it arrives on the
	// LIVE frame only (kiro-cli 2.21.4: `<uuid>-say`). The agent's id space, never marotte's.
	ReplayID string `json:"replayId"`
	// UserMessageTag marks a user row KAS filed under a PROMPT rather than as steering. Read
	// for PRESENCE only: the value can be client-supplied text, so no rule keys on its prefix.
	UserMessageTag string `json:"userMessageTag"`
	// MessageID and Timestamp (RFC3339 ms) are KAS's identity for the frame's message record.
	// Without them the replay projection fabricates ids and dates all history to now.
	MessageID string `json:"messageId"`
	Timestamp string `json:"timestamp"`
	// TurnID and ExecutionID name a replayed frame's KAS turn (turnId, else executionId); a live frame carries
	// neither (kiro-cli 3.8.0).
	TurnID      string `json:"turnId"`
	ExecutionID string `json:"executionId"`
	// Source marks the whole steering CHANNEL (progress rows, step notices, boundaries). The
	// replay builder stamps it here, not on the update object.
	Source string `json:"source"`
	// StopReason is a sub-agent result's stop when it was not end_turn (max_turn_requests, refusal,
	// max_tokens), on the terminal tool_call_update live (handleSubAgentAction) and replayed
	// (sub_agent_complete). KAS still reports such a delegate `completed`.
	StopReason string `json:"stopReason"`
	// AgentInitiatedReason names what started an engine turn, on AgentInitiated's frames.
	AgentInitiatedReason agentInitiatedReason `json:"agentInitiatedReason"`
	// Notification tags a row KAS wrote onto a chat on something else's behalf;
	// "workflow-progress" is a step's progress, a user_message_chunk carrying JSON.
	Notification struct {
		// JobEnd and JobID are on a job notice's row (kind system-notification).
		JobEnd *acpJobEnd `json:"jobEnd"`
		Kind   string     `json:"kind"`
		// Status is KAS's severity for a notification-kind row; only a REPLAY carries it here (the
		// live frame uses notificationSeverity), so a replayed step note keeps its label.
		Status string `json:"status"`
		// Sender is "parent" or "step" on a workflow message's row (send_message).
		Sender string `json:"sender"`
		// ReviewID is on a code review notice's row (kind system-notification).
		ReviewID string `json:"reviewId"`
		// NotifyID is KAS's id for the row, which the outer messageId repeats.
		NotifyID string `json:"notifyId"`
		JobID    string `json:"jobId"`
		// BufferOnly marks a row KAS filed without waking for it (busy, closing or a step's session).
		BufferOnly bool `json:"bufferOnly"`
	} `json:"notification"`
	// Workflow is on every frame of a workflow STEP's session and is the only mark of one.
	// Nested at `params.update._meta.kiro.workflow`, not `params._meta`.
	Workflow *ACPWorkflowMeta `json:"workflow"`
	// TTFT rides the turn's first displayed chunk when the prompt asked for it.
	TTFT    *acpTurnTiming  `json:"ttft"`
	HookAsk json.RawMessage `json:"hookAsk,omitempty"`
	// AgentInitiated marks a turn the ENGINE started. It rides CONTENT frames, never the
	// bracket, and a zero-content auto-wake sends none.
	AgentInitiated bool `json:"agentInitiated"`
	// TrustClassifierApproved marks a call KAS's safety check let run with no ask, live and replayed.
	TrustClassifierApproved bool `json:"trustClassifierApproved"`
}

// acpTrustClassifier is _meta.kiro.trustClassifier: a decision ("prompt" when the call goes to a
// person) and KAS's reason, prose such as "Kiro's safety check flagged this".
type acpTrustClassifier struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
}

// acpJobMeta is _meta.kiro.job on a moved tool call's updates (KAS's LiveJobCards). OutputFile is the job's
// whole log, a path on the engine's host; the output is read through _kiro/job/output.
type acpJobMeta struct {
	End        *acpJobEnd `json:"end"`
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	OutputFile string     `json:"outputFile"`
}

// jobKindSubagent is KAS's job kind for a sub-agent it runs as its own session, whose id is the job's.
const jobKindSubagent = "subagent"

// subagentJobID is the child session a moved card's job names, "" for any other job.
func subagentJobID(in *acpJobMeta) string {
	if in == nil || in.Kind != jobKindSubagent {
		return ""
	}
	return in.ID
}

// acpJobEnd is a job's end record (KAS's jobEndOf): times are ISO 8601.
type acpJobEnd struct {
	Status     string  `json:"status"`
	StopReason string  `json:"stopReason"`
	StartedAt  string  `json:"startedAt"`
	EndedAt    string  `json:"endedAt"`
	DurationMs float64 `json:"durationMs"`
}

// JobState maps KAS's job status onto the closed set; a value KAS adds later reads as outcome_unknown.
func JobState(s string) marotte.BackgroundJobState {
	switch st := marotte.BackgroundJobState(s); st {
	case marotte.BackgroundJobRunning, marotte.BackgroundJobCompleted, marotte.BackgroundJobFailed,
		marotte.BackgroundJobCancelled, marotte.BackgroundJobTimedOut, marotte.BackgroundJobOutcomeUnknown,
		marotte.BackgroundJobDetached:
		return st
	}
	return marotte.BackgroundJobOutcomeUnknown
}

// jobEndFrom is nil for no end; an end is never running.
func jobEndFrom(in *acpJobEnd) *marotte.BackgroundJobEnd {
	if in == nil {
		return nil
	}
	st := JobState(in.Status)
	if st == marotte.BackgroundJobRunning {
		st = marotte.BackgroundJobOutcomeUnknown
	}
	return &marotte.BackgroundJobEnd{
		Status: st, StopReason: in.StopReason, StartedAt: in.StartedAt, EndedAt: in.EndedAt,
		DurationMs: int64(max(in.DurationMs, 0)),
	}
}

// jobFrom is nil when the frame names no job.
func jobFrom(in *acpJobMeta) *marotte.BackgroundJob {
	if in == nil || in.ID == "" {
		return nil
	}
	return &marotte.BackgroundJob{ID: in.ID, End: jobEndFrom(in.End)}
}

// classifierAsksPerson is the acpTrustClassifier decision that hands the call to a person.
const classifierAsksPerson = "prompt"

// agentInitiatedReason is KAS's engine-turn cause, from a closed set of four values; an unknown value is
// kept as sent.
type agentInitiatedReason string

const (
	// reasonSendMessageWake is a turn KAS started to deliver a send_message or runtime note to an
	// idle session, or to re-deliver an info note after a reader's cancel (rewakeWithInfo).
	reasonSendMessageWake agentInitiatedReason = "send-message-wake"
	// reasonWorkflowCompleteWake is a launched run's terminal run_complete reaching an idle parent
	// (autoWakeParentOnComplete).
	reasonWorkflowCompleteWake agentInitiatedReason = "workflow-complete-wake"
	// reasonNotificationRewake re-delivers the unread notifications a reader's cancel kept
	// (rewakeClearedNotifications); its prompt retires them (retireRewakeNotes).
	reasonNotificationRewake agentInitiatedReason = "notification-rewake"
	// reasonJobEndWake is a background job of a session with jobs on ending while the session was
	// idle (JobEndNotifications).
	reasonJobEndWake agentInitiatedReason = "job-end-wake"
)

// wakeReason maps KAS's cause onto the turn_wake's; any other value, an empty one included, is
// unknown, and a non-empty one is reported once by the census.
func (r agentInitiatedReason) wakeReason() marotte.WakeReason {
	switch r {
	case reasonSendMessageWake:
		return marotte.WakeReasonStepMessage
	case reasonWorkflowCompleteWake:
		return marotte.WakeReasonRunFinished
	case reasonNotificationRewake:
		return marotte.WakeReasonRewake
	case reasonJobEndWake:
		return marotte.WakeReasonJobEnded
	}
	censusWakeReason(string(r))
	return marotte.WakeReasonUnknown
}

// acpKiroBlockShadow strips the UnmarshalJSON method so the real decode does not recurse.
type acpKiroBlockShadow acpKiroBlock

// UnmarshalJSON decodes the block and reports any member KAS sent that this type does not
// read. The census runs here because encoding/json hands this method just the
// `_meta.kiro` bytes. It contributes no error.
func (b *acpKiroBlock) UnmarshalJSON(data []byte) error {
	if err := json.Unmarshal(data, (*acpKiroBlockShadow)(b)); err != nil {
		return err
	}
	// `preview` repeats the checkpoint URIs plus both file bodies: noise on every write.
	// `replay` is already read on ACPSessionUpdateBase's own kiro block, its single owner.
	// `toolOrigin` names who provides the called tool; a deferred MCP call reads "default".
	// `agentMode` rides only replayed frames; the chat's mode comes from its configuration state.
	// `steeringClearedIds` lists read steers too, so it cannot mark a steer unread.
	// `elicitation` repeats the _kiro/mcp/elicitation request that follows its tool_call_update.
	// `callerLabel` is marotte's own prompt key echoed back; the turn's sender is PromptCommand.Caller.
	// `displayText` rides a replayed user row whose hook added text; KAS already sent it as the row's text.
	censusMeta("_meta.kiro", data, reflect.TypeFor[acpKiroBlockShadow](),
		"preview", "replay", "toolOrigin", "agentMode", "steeringClearedIds",
		"elicitation", "callerLabel", "displayText")
	return nil
}

// acpDisclosedContext is _meta.kiro.disclosedContext on a disclose_context call.
type acpDisclosedContext struct {
	// Type is "skill" or "steering".
	Type        string `json:"type"`
	DisplayName string `json:"displayName"`
	URI         string `json:"uri"`
}

// acpMcpApp is _meta.kiro.mcpApp: {serverName, toolName, resourceUri, result?, resultOmitted?}.
type acpMcpApp struct {
	ServerName    string          `json:"serverName"`
	ToolName      string          `json:"toolName"`
	ResourceURI   string          `json:"resourceUri"`
	Result        json.RawMessage `json:"result"`
	ResultOmitted bool            `json:"resultOmitted"`
}

// acpOutputTransformation is _meta.kiro.outputTransformation; "offloaded" is the
// only kind KAS emits.
type acpOutputTransformation struct {
	Kind        string `json:"kind"`
	AbsFilePath string `json:"absFilePath"`
	TotalChars  int    `json:"totalChars"`
}

// acpCodeIndexMeta is _meta.kiro.codeIndex (KAS's extractCodeIndexMeta). store and build are
// the shapes _kiro/codeIntelligence/indexStatus sends.
type acpCodeIndexMeta struct {
	Outcome string               `json:"outcome"`
	Folders []acpCodeIndexFolder `json:"folders"`
}

type acpCodeIndexFolder struct {
	Store *struct {
		Summary   *marotte.CodeIndexSummary   `json:"summary"`
		Staleness *marotte.CodeIndexStaleness `json:"staleness"`
		State     string                      `json:"state"`
	} `json:"store"`
	Build         *acpCodeIndexBuild `json:"build"`
	WorkspaceRoot string             `json:"workspaceRoot"`
	Outcome       string             `json:"outcome"`
}

// acpCodeIndexBuild keeps only what the tool card draws: a build's state.
type acpCodeIndexBuild struct {
	State string `json:"state"`
}

// acpPolicyDenial is _meta.kiro.policyDenial on a tool call Cedar refused. MatchedRule
// names the rule the user owns. The outer `effect` is always "deny" and not decoded; the
// inner rule's effect can be deny or ask.
type acpPolicyDenial struct {
	MatchedRule *acpPolicyRule `json:"matchedRule"`
	Capability  string         `json:"capability"`
	Resource    string         `json:"resource"`
	Scope       string         `json:"scope"`
	Source      string         `json:"source"`
}

// acpPolicyRule is the matched rule inside a policy denial.
type acpPolicyRule struct {
	Capability string   `json:"capability"`
	Effect     string   `json:"effect"`
	Match      []string `json:"match,omitempty"`
	Exclude    []string `json:"exclude,omitempty"`
}

// ACPWorkflowMeta is the _meta.kiro.workflow block on a step session's frames. Per-step
// attribution keys on NodePath (two iterations share a NodeID). Its `iter-<n>` segment
// is the FRAME spelling; inspect's state tree names it `<repeatId>#<n>`.
type ACPWorkflowMeta struct {
	WorkflowID string   `json:"workflowId"`
	NodeID     string   `json:"nodeId"`
	NodePath   []string `json:"nodePath"`
}

// acpCheckpointMeta is the _meta.kiro.checkpoint object on a file-writing
// tool_call_update. Every field is independently optional, so it merges per field (see
// marotte.ToolCheckpoint).
type acpCheckpointMeta struct {
	Original string `json:"original"`
	Modified string `json:"modified"`
	Local    string `json:"local"`
}

// acpRefusalMeta is the _meta.kiro.refusal block on a refusal explanation chunk. The
// chunk's text is kept OUT of the assistant entry, so this block, flowing into
// marotte.RefusalInfo, is where the explanation survives.
type acpRefusalMeta struct {
	Category         string `json:"category"`
	Explanation      string `json:"explanation"`
	RecommendedModel string `json:"recommendedModel"`
}

// acpConsentMeta is the _meta.kiro.consent object on a session/request_permission: what the
// ask is about, present whenever KAS offers to persist an answer. PersistableConsent is a
// pointer because absent means yes. One compound command asks once per unapproved part, and
// TriggeringResource names that part; Resource is the whole command.
type acpConsentMeta struct {
	PersistableConsent       *bool  `json:"persistableConsent"`
	PersistableConsentReason string `json:"persistableConsentReason"`
	// Scope is the policy scope that asked: "organization" and "administration" are the organization's and need a
	// person (ManagedConsentScope); "kiro" is Kiro's own ask rules.
	Scope              string `json:"scope"`
	Capability         string `json:"capability"`
	Resource           string `json:"resource"`
	TriggeringResource string `json:"triggeringResource"`
	// Scopes is where KAS lets an always answer keep its rule, in KAS's order.
	Scopes []string `json:"scopes"`
}

type acpConsentMetaShadow acpConsentMeta

// UnmarshalJSON decodes the block and reports any member it does not read. askType needs no
// reader (KAS offers no Always allow on an explicit ask); matchedRule and source name the rule
// that asked, which the card does not show; KAS falls back to the request's own workspaceRoot
// when an answer omits it; alwaysAllowUnavailableReason says why an ask offers no Always allow,
// which the card reads from the options KAS sends.
func (c *acpConsentMeta) UnmarshalJSON(data []byte) error {
	if err := json.Unmarshal(data, (*acpConsentMetaShadow)(c)); err != nil {
		return err
	}
	censusMeta("session/request_permission._meta.kiro.consent", data, reflect.TypeFor[acpConsentMetaShadow](),
		"askType", "matchedRule", "source", "workspaceRoot", "alwaysAllowUnavailableReason")
	return nil
}

// subject is the part of the command this ask is about.
func (c *acpConsentMeta) subject() string {
	return cmp.Or(c.TriggeringResource, c.Resource)
}

// acpPermissionMeta is the `_meta` on a session/request_permission, named because it
// multiplexes three concerns on the one human APPROVAL surface.
type acpPermissionMeta struct {
	Kiro acpPermissionKiroBlock `json:"kiro"`
}

// acpPermissionKiroBlock is the `kiro` object inside a permission request's `_meta`.
// Field order is fieldalignment's.
type acpPermissionKiroBlock struct {
	// WorkflowWatch names the run and node a watch command polls for; the launching session
	// raises the ask, so its requester names that session, not the watch's run.
	WorkflowWatch *acpWorkflowWatch `json:"workflowWatch"`
	// TrustClassifier is set when KAS's safety check did not clear the call and handed it to a person.
	TrustClassifier *acpTrustClassifier `json:"trustClassifier"`
	// Requester names who asked; its workflow attributes a step's ask.
	Requester *acpAskRequester `json:"requester"`
	// CreateSession is create_session's ask: the task the new session would start on.
	CreateSession *acpCreateSessionAsk `json:"createSession"`
	// Consent names what the ask is about and whether an always answer can persist.
	Consent acpConsentMeta `json:"consent"`
	// MCPTool carries the identity KAS verified for an MCP-backed tool.
	MCPTool acpmcpToolWire `json:"mcpTool"`
	// AskID is KAS's id for this consent round of the ask, which its withdrawal names.
	AskID string `json:"askId"`
	// AskKind is KAS's kind for the ask; turn_approval alone tells a turn approval from a tool approval.
	AskKind string `json:"askKind"`
	// ToolID is set on the ordinary tool approval alone, whose reject reads a rejectionReason.
	ToolID string `json:"toolId"`
	// Command is the command a shell, hook or watch ask would run, whole and raw.
	Command string `json:"command"`
	// Files is the turn approval's staged file list: ABSOLUTE paths and a `toolCallId` action
	// id, both renamed on the way out.
	Files []acpApprovalFile `json:"files"`
	// ConsentRound counts KAS's asks for one tool call, from 1.
	ConsentRound int `json:"consentRound"`
}

// acpCreateSessionAsk is `_meta.kiro.createSession`: the first prompt and the agent, model and effort the creating
// agent asked for, each absent when it asked for none.
type acpCreateSessionAsk struct {
	Requested *struct {
		Agent       string `json:"agent"`
		ModelID     string `json:"modelId"`
		EffortLevel string `json:"effortLevel"`
	} `json:"requested"`
	Location string `json:"location"`
	Prompt   string `json:"prompt"`
}

// acpWorkflowWatch is `_meta.kiro.workflowWatch` on a watch command's ask.
type acpWorkflowWatch struct {
	WorkflowID string `json:"workflowId"`
	NodeID     string `json:"nodeId"`
}

type acpPermissionKiroBlockShadow acpPermissionKiroBlock

// UnmarshalJSON decodes the block and reports any member KAS sent that it does not read;
// the declined ones are read elsewhere or belong to asks this frame does not render.
// workflowPlan is a plan approval's structured step list, which the card has no view for;
// type repeats askKind.
func (b *acpPermissionKiroBlock) UnmarshalJSON(data []byte) error {
	if err := json.Unmarshal(data, (*acpPermissionKiroBlockShadow)(b)); err != nil {
		return err
	}
	censusMeta("session/request_permission._meta.kiro", data, reflect.TypeFor[acpPermissionKiroBlockShadow](),
		"agentManagesTrust", "disclosedContext", "hookName", "executionId", "kind",
		"requirementText", "question", "requirementRange", "requirementsFilePath", "workflowPlan",
		"type")
	return nil
}

// acpAskRequester is `_meta.kiro.requester` on an ask: the session that asked and, for a
// workflow step, its run and node.
type acpAskRequester struct {
	Workflow *ACPWorkflowMeta `json:"workflow"`
	// Subagent names the sub-agent that asked, absent on the session's own agent's ask.
	Subagent *acpAskSubagent `json:"subagent"`
	// SessionID is the session that asked.
	SessionID string `json:"sessionId"`
	// RootSessionID is the session at the root of the asker's launch chain, the one a
	// launching-session rule is kept on.
	RootSessionID string `json:"rootSessionId"`
}

type acpAskRequesterShadow acpAskRequester

// UnmarshalJSON decodes the block and reports any member it does not read. launchingSessionId names a chat the lane
// the ask arrived on already files it under.
func (r *acpAskRequester) UnmarshalJSON(data []byte) error {
	if err := json.Unmarshal(data, (*acpAskRequesterShadow)(r)); err != nil {
		return err
	}
	censusMeta("_meta.kiro.requester", data, reflect.TypeFor[acpAskRequesterShadow](),
		"launchingSessionId")
	return nil
}

// acpAskSubagent is `_meta.kiro.requester.subagent`. agentSubtaskId is not decoded: the card does not link to the
// sub-agent's block.
type acpAskSubagent struct {
	AgentName string `json:"agentName"`
	// Depth is 1 for a sub-agent the session's agent started, more for one another sub-agent started.
	Depth int `json:"depth"`
}

// asker names the sub-agent that asked, nil when the session's own agent did. KAS sends depth 1 or more only.
func (r *acpAskRequester) asker() *marotte.AskSubagent {
	if r == nil || r.Subagent == nil || r.Subagent.Depth < 1 {
		return nil
	}
	return &marotte.AskSubagent{Name: displayText(r.Subagent.AgentName), Depth: r.Subagent.Depth}
}

// sessionID is the session that asked, "" when no requester is named.
func (r *acpAskRequester) sessionID() string {
	if r == nil {
		return ""
	}
	return r.SessionID
}

// step is the workflow step that asked, the zero stepRef when no step did.
func (r *acpAskRequester) step() stepRef {
	if r == nil || r.Workflow == nil || r.Workflow.WorkflowID == "" {
		return stepRef{}
	}
	return stepRef{WorkflowID: r.Workflow.WorkflowID, NodeID: r.Workflow.NodeID, NodePath: runNodePath(r.Workflow)}
}

// acpmcpToolWire is the verified MCP identity attached to a permission request.
type acpmcpToolWire struct {
	Identity struct {
		ServerName string `json:"serverName"`
		ToolName   string `json:"toolName"`
	} `json:"identity"`
}

// acpApprovalFile is one entry of a turn approval's `files` array.
type acpApprovalFile struct {
	Path        string `json:"path"`
	SnapshotURI string `json:"snapshotUri"`
	ToolCallID  string `json:"toolCallId"`
}

// acpToolCallWire is the wire shape for tool_call session updates.
type acpToolCallWire struct {
	ToolCallID string                    `json:"toolCallId"`
	Title      string                    `json:"title"`
	Kind       marotte.ToolKind          `json:"kind"`
	Status     marotte.ToolStatus        `json:"status"`
	RawInput   json.RawMessage           `json:"rawInput"`
	Locations  []marotte.ToolLocation    `json:"locations"`
	Content    []acpToolCallContentBlock `json:"content"`
	// Meta trails: acpKiroBlock ends in a bool and fieldalignment counts leading pointer bytes.
	Meta acpKiroMeta `json:"_meta"`
}

// acpToolCallUpdateWire is the wire shape for tool_call_update session updates. rawOutput
// stays opaque except for the workflow link and the narrow text fallbacks.
type acpToolCallUpdateWire struct {
	ToolCallID string                    `json:"toolCallId"`
	Title      string                    `json:"title"`
	Kind       marotte.ToolKind          `json:"kind"`
	Status     marotte.ToolStatus        `json:"status"`
	RawInput   json.RawMessage           `json:"rawInput"`
	RawOutput  json.RawMessage           `json:"rawOutput"`
	Locations  []marotte.ToolLocation    `json:"locations"`
	Content    []acpToolCallContentBlock `json:"content"`
	// Meta trails: acpKiroBlock ends in a bool and fieldalignment counts leading pointer bytes.
	Meta acpKiroMeta `json:"_meta"`
}

// acpRawOutput is the object shape read out of a tool call's `rawOutput` (KAS: `unknown`).
// WorkflowID is run_workflow's link to its run; Error and Message are failure fallbacks
// (Message also unwraps a stringified copy); Updated is update_workflow's own verdict and
// Saved save_workflow_definition's, pointers because absent means TAKEN. SessionID and
// RelationshipRecorded are a local create_session's result. Kept narrow so success payloads
// stay off the card.
type acpRawOutput struct {
	Updated              *bool  `json:"updated"`
	Saved                *bool  `json:"saved"`
	RelationshipRecorded *bool  `json:"relationshipRecorded"`
	WorkflowID           string `json:"workflowId"`
	SessionID            string `json:"sessionId"`
	Error                string `json:"error"`
	Message              string `json:"message"`
}

// rawOutputCreatedSession is the session a local create_session call created: the sessionId of KAS's creation result
// ({sessionId, relationshipRecorded, firstPrompt}), "" for any other rawOutput or an id unsafe to use.
func rawOutputCreatedSession(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var out acpRawOutput
	if json.Unmarshal(raw, &out) != nil || out.RelationshipRecorded == nil {
		return ""
	}
	if _, err := kirocli.ParseSessionID(out.SessionID); err != nil {
		return ""
	}
	return out.SessionID
}

// mcpCallNotConnected is KAS's rawOutput.message for a call to an MCP server whose transport is gone while KAS still
// lists it connected (kiro-cli 3.10.2); a tool's own error result reads "MCP tool error: ...", never this.
const mcpCallNotConnected = "MCP tool call failed: Not connected"

// rawOutputNotConnected reports whether rawOutput is an object whose message is exactly mcpCallNotConnected.
func rawOutputNotConnected(raw json.RawMessage) bool {
	var out acpRawOutput
	return len(raw) > 0 && json.Unmarshal(raw, &out) == nil && out.Message == mcpCallNotConnected
}

// rawOutputWorkflowID extracts the workflow id a `run_workflow` invocation
// reports, or "" when this update's rawOutput is absent, not an object, or
// carries no id.
func rawOutputWorkflowID(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var out acpRawOutput
	if json.Unmarshal(raw, &out) != nil {
		return ""
	}
	return out.WorkflowID
}

// rawOutputStatesUpdate reports whether a workflow-update tool stated its own verdict. It is
// false for an absent, non-object or malformed rawOutput and for one with no `updated` key (only
// one tool's object carries it), so absent means TAKEN, as in agent's stepStatusRefusal.
func rawOutputStatesUpdate(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var out acpRawOutput
	return json.Unmarshal(raw, &out) == nil && out.Updated != nil
}

// rawOutputVerdict reports a workflow tool's own verdict (`updated`, else `saved`) and whether
// it stated one, with rawOutputStatesUpdate's absent-means-taken rule.
func rawOutputVerdict(raw json.RawMessage) (accepted, present bool) {
	if len(raw) == 0 {
		return false, false
	}
	var out acpRawOutput
	if json.Unmarshal(raw, &out) != nil {
		return false, false
	}
	switch {
	case out.Updated != nil:
		return *out.Updated, true
	case out.Saved != nil:
		return *out.Saved, true
	default:
		return false, false
	}
}

// rawOutputString extracts rawOutput only when it is a bare JSON string, KAS's shape when
// an edit's diff block is suppressed: the one non-content channel safe on any status.
func rawOutputString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return ""
	}
	return strings.TrimSpace(text)
}

// stringifiedRawOutputMessage returns message only when content encodes the same
// multi-field object as rawOutput; a different content block remains canonical.
func stringifiedRawOutputMessage(raw json.RawMessage, content string) string {
	var out acpRawOutput
	var rawObject map[string]any
	var contentObject map[string]any
	if json.Unmarshal(raw, &out) != nil || json.Unmarshal(raw, &rawObject) != nil || len(rawObject) < 2 {
		return ""
	}
	if json.Unmarshal([]byte(strings.TrimSpace(content)), &contentObject) != nil {
		return ""
	}
	if !reflect.DeepEqual(rawObject, contentObject) {
		return ""
	}
	return strings.TrimSpace(out.Message)
}

func rawOutputFailureText(raw json.RawMessage) string {
	if text := rawOutputString(raw); text != "" {
		return text
	}
	var out acpRawOutput
	if json.Unmarshal(raw, &out) != nil {
		return ""
	}
	if out.Error != "" {
		return strings.TrimSpace(out.Error)
	}
	return strings.TrimSpace(out.Message)
}

// acpPlanWire is the wire shape for plan session updates.
type acpPlanWire struct {
	Entries []marotte.PlanEntry `json:"entries"`
}

// acpModeUpdateWire is the current_mode_update sub-kind. The mode is `currentModeId`, NOT
// `modeId` (the outbound set_mode field): the wrong one drops agent mode changes.
type acpModeUpdateWire struct {
	ModeID string `json:"currentModeId"`
}

// ACPSessionUpdateEnvelope is the outer envelope for session/update
// notifications.
type ACPSessionUpdateEnvelope struct {
	SessionID string          `json:"sessionId"`
	Update    json.RawMessage `json:"update"`
}

// ACPSessionUpdateBase extracts the sessionUpdate kind and whether the frame is a replay.
// A session/load replays history tagged `_meta.kiro.replay: true` on the UPDATE object,
// not params. Absent means live, meaning "current state, not history": a rule, not a
// list, since the untagged set grows.
type ACPSessionUpdateBase struct {
	Kind marotte.ACPUpdateKind `json:"sessionUpdate"`
	Meta struct {
		Kiro struct {
			// Workflow is the discriminator the dispatcher classifies a step on.
			Workflow *ACPWorkflowMeta `json:"workflow"`
			// TurnStart and TurnEnd are the session's turn bracket on session_info_update.
			TurnStart *bool     `json:"turnStart"`
			TurnEnd   *struct{} `json:"turnEnd"`
			// Kind is session_info_update's sub-kind, read only to let session_usage past the replay gate.
			Kind   string `json:"kind"`
			Replay bool   `json:"replay"`
		} `json:"kiro"`
	} `json:"_meta"`
}

// DecodeSessionUpdate decodes a session/update frame's params into its envelope and base,
// reporting an undecodable frame or an unnamed kind to the wire census. Every session/update
// door decodes through it, so a kind KAS adds is reported whichever door it reaches.
func DecodeSessionUpdate(params json.RawMessage) (ACPSessionUpdateEnvelope, ACPSessionUpdateBase, bool) {
	var env ACPSessionUpdateEnvelope
	var base ACPSessionUpdateBase
	switch {
	case json.Unmarshal(params, &env) != nil || env.Update == nil:
		censusUndecodableUpdate(undecodableEnvelope)
		return env, base, false
	case json.Unmarshal(env.Update, &base) != nil:
		censusUndecodableUpdate(undecodableUpdate)
		return env, base, false
	case base.Kind == "":
		censusUndecodableUpdate(undecodableKind)
		return env, base, false
	}
	censusUpdateKind(base.Kind)
	return env, base, true
}

// TurnEdge is the turn bracket a session/update frame carries, if any.
type TurnEdge int

// The two brackets and their absence.
const (
	TurnEdgeNone TurnEdge = iota
	TurnEdgeStart
	TurnEdgeEnd
)

// Edge reports the turn bracket this frame carries.
func (b *ACPSessionUpdateBase) Edge() TurnEdge {
	switch {
	case b.Meta.Kiro.TurnStart != nil && *b.Meta.Kiro.TurnStart:
		return TurnEdgeStart
	case b.Meta.Kiro.TurnEnd != nil:
		return TurnEdgeEnd
	}
	return TurnEdgeNone
}

// contentTypeContent is the ACP content-block type discriminator value "content".
// Distinct from jsonFieldContent, which is the JSON field *name* "content".
const contentTypeContent = "content"

// contentTypeDiff is the ACP content-block type for file-change diffs.
const contentTypeDiff = "diff"

// contentTypeTerminal is the content-block type naming the terminal running an execute
// tool call; its terminalId finds the card's output stream.
const contentTypeTerminal = "terminal"
