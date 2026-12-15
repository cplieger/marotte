package marotte

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/cplieger/marotte/internal/wirenum"
)

// EntryKind is the discriminator of an Entry's payload, shared by the chat log and the
// run log.
type EntryKind string

// EntryKindTurnOpen and the following constants are the valid EntryKind values.
const (
	EntryKindTurnOpen         EntryKind = "turn_open"
	EntryKindTurnBind         EntryKind = "turn_bind"
	EntryKindTurnWake         EntryKind = "turn_wake"
	EntryKindRunNamed         EntryKind = "run_named"
	EntryKindText             EntryKind = "text"
	EntryKindThinking         EntryKind = "thinking"
	EntryKindToolCall         EntryKind = "tool_call"
	EntryKindToolResult       EntryKind = "tool_result"
	EntryKindToolRan          EntryKind = "tool_ran"
	EntryKindSteer            EntryKind = "steer"
	EntryKindSteerAck         EntryKind = "steer_ack"
	EntryKindSteerDelivered   EntryKind = "steer_delivered"
	EntryKindSteerCleared     EntryKind = "steer_cleared"
	EntryKindPlan             EntryKind = "plan"
	EntryKindCompaction       EntryKind = "compaction"
	EntryKindCompactionFailed EntryKind = "compaction_failed"
	EntryKindSafetyBlocked    EntryKind = "safety_blocked"
	EntryKindModelSwitched    EntryKind = "model_switched"
	EntryKindModelRouted      EntryKind = "model_routed"
	EntryKindModelFallback    EntryKind = "model_fallback"
	EntryKindModeSwitched     EntryKind = "mode_switched"
	EntryKindProfileSwitched  EntryKind = "profile_switched"
	EntryKindTurnRevert       EntryKind = "turn_revert"
	EntryKindContextReset     EntryKind = "context_reset"
	EntryKindReconciled       EntryKind = "reconciled"
	EntryKindTurnClose        EntryKind = "turn_close"
	EntryKindStepGraded       EntryKind = "step_graded"
	EntryKindJobEnded         EntryKind = "job_ended"
	EntryKindCodeReviewNotice EntryKind = "code_review_notice"
	EntryKindAppCall          EntryKind = "app_call"
)

// Values lists EntryKind's wire members in declaration order.
func (EntryKind) Values() []string {
	return []string{
		string(EntryKindTurnOpen),
		string(EntryKindTurnBind),
		string(EntryKindTurnWake),
		string(EntryKindRunNamed),
		string(EntryKindText),
		string(EntryKindThinking),
		string(EntryKindToolCall),
		string(EntryKindToolResult),
		string(EntryKindToolRan),
		string(EntryKindSteer),
		string(EntryKindSteerAck),
		string(EntryKindSteerDelivered),
		string(EntryKindSteerCleared),
		string(EntryKindPlan),
		string(EntryKindCompaction),
		string(EntryKindCompactionFailed),
		string(EntryKindSafetyBlocked),
		string(EntryKindModelSwitched),
		string(EntryKindModelRouted),
		string(EntryKindModelFallback),
		string(EntryKindModeSwitched),
		string(EntryKindProfileSwitched),
		string(EntryKindTurnRevert),
		string(EntryKindContextReset),
		string(EntryKindReconciled),
		string(EntryKindTurnClose),
		string(EntryKindStepGraded),
		string(EntryKindJobEnded),
		string(EntryKindCodeReviewNotice),
		string(EntryKindAppCall),
	}
}

// Entry is one sealed row of a turn's log. Every field but Payload is the
// envelope. An Entry exists on disk and on the wire only after its payload is
// frozen and its Seq assigned; open state is OpenEntry.
type Entry struct {
	ID   string `json:"id"`
	Turn string `json:"turn"`
	// Lane is "" for the agent owning the log's turn (the chat's, or the step's in a
	// run log), else a delegate's uuid.
	Lane string    `json:"lane,omitempty"`
	Kind EntryKind `json:"kind"`
	// Payload is the payload type Kind selects.
	Payload json.RawMessage `json:"payload"`
	// Seq is per turn, contiguous from 0 (turn_open), assigned at append.
	Seq wirenum.Counter `json:"seq"`
	// Ts is the appender's wall clock at append: metadata, never compared.
	Ts wirenum.Int64 `json:"ts"`
}

// OpenEntry is a text or thinking entry still coalescing deltas. It has no Seq until it
// seals into an Entry, and travels as entry_opened and a GET's open_entries, never the log.
type OpenEntry struct {
	Turn string `json:"turn"`
	ID   string `json:"id"`
	Lane string `json:"lane,omitempty"`
	// Kind is text or thinking.
	Kind EntryKind `json:"kind"`
	// Text is the content coalesced so far.
	Text string `json:"text"`
	// N is the count of deltas applied so far.
	N wirenum.Counter `json:"n"`
}

// TurnOpenSourceName is the wire spelling of what opened a turn; TurnOpenSource maps onto
// it through Name. `event` (a turn an event row opens) has no TurnOpenSource member, and
// `revert` (the carrier a revert opens when no turn survives it) is TurnSourceRevert's.
type TurnOpenSourceName string

// TurnOpenNamePrompt and the following constants are the valid TurnOpenSourceName
// values.
const (
	TurnOpenNamePrompt        TurnOpenSourceName = "prompt"
	TurnOpenNameWireTurnStart TurnOpenSourceName = "wire_turn_start"
	TurnOpenNameEmptyRetry    TurnOpenSourceName = "empty_retry"
	TurnOpenNameEvent         TurnOpenSourceName = "event"
	TurnOpenNameRevert        TurnOpenSourceName = "revert"
	TurnOpenNameWorkflowStep  TurnOpenSourceName = "workflow_step"
)

// Values lists TurnOpenSourceName's wire members in declaration order.
func (TurnOpenSourceName) Values() []string {
	return []string{
		string(TurnOpenNamePrompt),
		string(TurnOpenNameWireTurnStart),
		string(TurnOpenNameEmptyRetry),
		string(TurnOpenNameEvent),
		string(TurnOpenNameRevert),
		string(TurnOpenNameWorkflowStep),
	}
}

// Name is s spelled for the wire. Total over the declared TurnOpenSource members;
// an out-of-range value answers "" rather than a name it does not have.
func (s TurnOpenSource) Name() TurnOpenSourceName {
	switch s {
	case TurnSourcePrompt:
		return TurnOpenNamePrompt
	case TurnSourceRevert:
		return TurnOpenNameRevert
	case TurnSourceWireTurnStart:
		return TurnOpenNameWireTurnStart
	case TurnSourceEmptyRetry:
		return TurnOpenNameEmptyRetry
	case turnSourceWorkflowStep:
		return TurnOpenNameWorkflowStep
	}
	return ""
}

// EntryPrompt is the words that opened a turn: the reader's or an API caller's message, or
// a replayed step session's instruction; ID is the message id. Resends names the steer rows (their dock keys) whose words
// this prompt carries; the record owns it and the projection never synthesises it. Label is
// the PromptCommand.DisplayText the prompt was sent with, which KAS's replay gives as the text.
type EntryPrompt struct {
	// Caller is set on a prompt an API caller sent.
	Caller      *Caller      `json:"caller,omitempty"`
	ID          string       `json:"id"`
	Text        string       `json:"text"`
	Label       string       `json:"label,omitempty"`
	Attachments []Attachment `json:"attachments,omitempty"`
	Resends     []string     `json:"resends,omitempty"`
	// Parts carries the prompt row's QueuedPrompt.Parts.
	Parts []PromptPart `json:"parts,omitempty"`
	// Instruction is set on the prompt of a replayed step session's first turn: the
	// workflow's own instruction to the step, which nobody sent as a message.
	Instruction bool `json:"instruction,omitempty"`
	// Typed carries the prompt row's QueuedPrompt.Typed, which owns the rule; a prompt without it, a replay's or one
	// recorded before the field, is not the reader's.
	Typed bool `json:"typed,omitempty"`
}

// EntryTurnOpen is the turn_open payload. Prompt is present for a prompt or
// empty_retry turn and for a workflow_step turn a message opened, and absent
// otherwise. Run, NodePath and SessionID are set on a run log's turns only.
type EntryTurnOpen struct {
	Prompt    *EntryPrompt       `json:"prompt,omitempty"`
	Source    TurnOpenSourceName `json:"source"`
	Run       string             `json:"run,omitempty"`
	NodePath  string             `json:"node_path,omitempty"`
	SessionID string             `json:"session_id,omitempty"`
	// KASTurnID is KAS's id for the turn, from the bracket that opened a wire turn or from the replay.
	KASTurnID string `json:"kas_turn_id,omitempty"`
	// N is the transcript ordinal the appender assigns at open, from 1.
	N wirenum.Counter `json:"n"`
}

// EntryTurnBind is the turn_bind payload: the id KAS holds the prompt under and
// the session it went out on.
type EntryTurnBind struct {
	KASMessageID string `json:"kas_message_id"`
	SessionID    string `json:"session_id"`
}

// PromptTarget is what a rewind or a branch addresses: the turn the prompt opened,
// that turn's turn_bind id on the current session ("" when no bind arrived), and the
// runs a rewind's cut would un-say.
type PromptTarget struct {
	Turn         string
	KASMessageID string
	// LaunchedRuns are the workflow ids the entries inside the cut launched: the
	// runs whose launching tool call the rewind un-says.
	LaunchedRuns []string
}

// PromptReceipt is what a chat's log holds of one prompt id: whether any turn opened under it,
// whether KAS bound any of those turns (on any session), and the words and label it went out with.
type PromptReceipt struct {
	Text   string
	Label  string
	Opened bool
	Bound  bool
}

// EntryText is the text payload.
type EntryText struct {
	Text string `json:"text"`
}

// EntryThinking is the thinking payload.
type EntryThinking struct {
	Text string `json:"text"`
}

// EntryToolCall is the tool_call payload: the call as created. Status holds the
// initial value only; the settled value is the tool_result's. AgentSubtaskID is
// the delegate uuid on a subagent invocation and the merge's pairing key for it.
type EntryToolCall struct {
	ID             string           `json:"id"`
	Title          string           `json:"title"`
	Kind           ToolKind         `json:"kind"`
	Status         ToolStatus       `json:"status"`
	Output         string           `json:"output,omitempty"`
	CardTitle      string           `json:"card_title,omitempty"`
	ToolName       string           `json:"tool_name,omitempty"`
	ToolID         string           `json:"tool_id,omitempty"`
	AgentSubtaskID string           `json:"agent_subtask_id,omitempty"`
	WorkflowID     string           `json:"workflow_id,omitempty"`
	TerminalID     string           `json:"terminal_id,omitempty"`
	SourcePath     string           `json:"source_path,omitempty"`
	ClassifierNote string           `json:"classifier_note,omitempty"`
	HookTrigger    string           `json:"hook_trigger,omitempty"`
	HookPlugin     string           `json:"hook_plugin,omitempty"`
	Checkpoint     *ToolCheckpoint  `json:"checkpoint,omitempty"`
	MCP            *MCPToolIdentity `json:"mcp,omitempty"`
	Disclosed      *ToolDisclosed   `json:"disclosed,omitempty"`
	Denial         *ToolDenial      `json:"denial,omitempty"`
	Truncated      *ToolTruncation  `json:"truncated,omitempty"`
	// Job is set by a read on the card a sub-agent session's record names, with AgentSubtaskID: kiro-cli names the
	// child only on the card's move update, which reaches no entry until the result.
	Job          *BackgroundJob   `json:"job,omitempty"`
	Input        json.RawMessage  `json:"input,omitempty"`
	Locations    []ToolLocation   `json:"locations,omitempty"`
	SteeringDocs []string         `json:"steering_docs,omitempty"`
	Diffs        []ToolDiff       `json:"diffs,omitempty"`
	OutputSpans  []TextSpan       `json:"output_spans,omitempty"`
	Loaded       []LoadedResource `json:"loaded,omitempty"`
	Ts           wirenum.Int64    `json:"ts"`
	DurationMs   wirenum.Int      `json:"duration_ms,omitempty"`
	OutputBytes  wirenum.Int      `json:"output_bytes,omitempty"`
	HasFull      bool             `json:"has_full,omitempty"`
	Declined     bool             `json:"declined,omitempty"`
	Printed      bool             `json:"printed,omitempty"`
	// ClassifierApproved, ClassifierNote, CardTitle and Loaded are ToolCall's.
	ClassifierApproved bool `json:"classifier_approved,omitempty"`
}

// EntryToolResult is the tool_result payload: the settled value of every field a
// tool_call_update deltas. Output and Diffs are whole, never a delta.
type EntryToolResult struct {
	Checkpoint *ToolCheckpoint `json:"checkpoint,omitempty"`
	Disclosed  *ToolDisclosed  `json:"disclosed,omitempty"`
	Denial     *ToolDenial     `json:"denial,omitempty"`
	Offload    *ToolOffload    `json:"offload,omitempty"`
	CodeIndex  *ToolCodeIndex  `json:"code_index,omitempty"`
	McpApp     *ToolMcpApp     `json:"mcp_app,omitempty"`
	// Interaction is how the call's approval or question was answered.
	Interaction *ToolInteraction `json:"interaction,omitempty"`
	// Job is ToolCall's. A result whose job has no End sealed the call while the job ran on.
	Job *BackgroundJob `json:"job,omitempty"`
	// HookRefusal is set on a call a hook refused, recorded when the result is filed.
	HookRefusal *HookRefusal `json:"hook_refusal,omitempty"`
	// Truncated is what the STORE dropped to bound this result on disk, nil when it
	// fit; OutputBytes and HasFull mark the served PREVIEW, as on EntryToolCall.
	Truncated *ToolTruncation `json:"truncated,omitempty"`
	Title     string          `json:"title,omitempty"`
	// CardTitle and Loaded are ToolCall's, from the result joined with its call.
	CardTitle string   `json:"card_title,omitempty"`
	Kind      ToolKind `json:"kind,omitempty"`
	// Status is a closed enum because every value is marotte's own (aborted, or a
	// normalised terminal status). The client validates it with reqOneOf, so a value
	// copied verbatim off the wire would fail the whole window.
	Status     ToolStatus `json:"status"`
	Output     string     `json:"output,omitempty"`
	TerminalID string     `json:"terminal_id,omitempty"`
	WorkflowID string     `json:"workflow_id,omitempty"`
	// CreatedSession is ToolCall's.
	CreatedSession string `json:"created_session,omitempty"`
	// AgentSubtaskID is set when an update named the delegate after the create: a sub-agent kiro-cli runs as its
	// own session is named by its job.
	AgentSubtaskID string `json:"agent_subtask_id,omitempty"`
	ClassifierNote string `json:"classifier_note,omitempty"`
	// DelegateStop is ToolCall's.
	DelegateStop string           `json:"delegate_stop,omitempty"`
	OutputSpans  []TextSpan       `json:"output_spans,omitempty"`
	Diffs        []ToolDiff       `json:"diffs,omitempty"`
	Locations    []ToolLocation   `json:"locations,omitempty"`
	Loaded       []LoadedResource `json:"loaded,omitempty"`
	// Input is set only when an update revised the create's input; absent means the create's stands.
	Input       json.RawMessage `json:"input,omitempty"`
	DurationMs  wirenum.Int     `json:"duration_ms,omitempty"`
	OutputBytes wirenum.Int     `json:"output_bytes,omitempty"`
	HasFull     bool            `json:"has_full,omitempty"`
	Declined    bool            `json:"declined,omitempty"`
	// Printed is ToolCall's.
	Printed bool `json:"printed,omitempty"`
	// ClassifierApproved and ClassifierNote are ToolCall's.
	ClassifierApproved bool `json:"classifier_approved,omitempty"`
	// Provisional marks a close's aborted result for a call still in flight (ClosedResult), which the engine's own
	// result for the call replaces (Settlement).
	Provisional bool `json:"provisional,omitempty"`
}

// SteerReason is why a steer was never read. A closed enum because the client's
// "Not read · <clause>" wording table must be total; a reason with no clause reads as fine.
type SteerReason string

const (
	// SteerReasonRestart is the merge's reason on a projected steer the record never
	// held: KAS persists a steer's text at send, its pending state dies with the process.
	SteerReasonRestart SteerReason = "restart"
	// SteerReasonBoundary is a steer whose turn ended first: a user steer still unread when its
	// chat's tab closed (the close cancels the turn and no prompt carries the steer), or an agent
	// note KAS's turn-end clear named.
	SteerReasonBoundary SteerReason = "boundary"
	// SteerReasonHookBlocked is a steer a UserPromptSubmit hook refused at its send: KAS stored nothing.
	SteerReasonHookBlocked SteerReason = "hook_blocked"
)

// Values lists SteerReason's wire members in declaration order.
func (SteerReason) Values() []string {
	return []string{string(SteerReasonRestart), string(SteerReasonBoundary), string(SteerReasonHookBlocked)}
}

// EntrySteer is the steer payload. Text has the `[notification/<sev>]` prefix stripped; Severity
// (KAS's vocabulary) is set on a note KAS's buffer carried; State is absent where nothing stamped it
// (a replay-projected steer, a workflow message). OriginRun is the run a note came from. ProducedTs
// is when the words were sent and ReadTs when the receiver took a workflow message up; both label,
// never order, and a log read fills ReadTs, or Cleared, from steer_delivered. Step names
// the step on a workflow message's far end, in the launching chat's log only; StepPath is its node
// path on both sides' rows, and Chat the launching chat on the step's row. Resends names the steer
// rows (dock keys) this one re-sends, taken from the steer record at the read.
type EntrySteer struct {
	// Caller is set on a user-origin steer an API caller sent.
	Caller   *Caller     `json:"caller,omitempty"`
	Text     string      `json:"text"`
	Origin   SteerOrigin `json:"origin"`
	State    SteerState  `json:"state,omitempty"`
	Reason   SteerReason `json:"reason,omitempty"`
	Severity string      `json:"severity,omitempty"`
	// KASID is the id the notify frame gave a workflow message (`notifyId`), the id a steering clear
	// names it by; empty when KAS failed to persist the message.
	KASID string `json:"kas_id,omitempty"`
	// ToSession is the KAS session a workflow message was sent to, on the receiver's row only.
	ToSession string   `json:"to_session,omitempty"`
	OriginRun string   `json:"origin_run,omitempty"`
	Step      string   `json:"step,omitempty"`
	StepPath  string   `json:"step_path,omitempty"`
	Chat      ChatID   `json:"chat,omitempty"`
	Resends   []string `json:"resends,omitempty"`
	// Parts are the rows a steer read as one batch carried, in order, which recall offers one by one instead of Text.
	Parts      []PromptPart  `json:"parts,omitempty"`
	ProducedTs wirenum.Int64 `json:"produced_ts,omitempty"`
	ReadTs     wirenum.Int64 `json:"read_ts,omitempty"`
	// Cleared marks a workflow message its receiver's buffer was emptied of with no proof it was read
	// or dropped; State stays absent, since which is not known.
	Cleared bool `json:"cleared,omitempty"`
	// Typed is set on a user-origin steer whose every row carried QueuedPrompt.Typed, which owns the rule.
	Typed bool `json:"typed,omitempty"`
}

// EntrySteerAck is the steer_ack payload: KAS's acknowledgement of a steer,
// stripped from the chunk it rode.
type EntrySteerAck struct {
	SteerID string `json:"steer_id"`
	Text    string `json:"text"`
}

// EntrySteerDelivered is the steer_delivered payload: the receiver took up the workflow message
// SteerID names, recorded at send, at ReadTs; Cleared instead says a steering clear emptied the
// receiver's buffer at ReadTs with no proof it was read, and Dropped that a turn-boundary clear
// named it unread. It renders on that message's row, not where it sits. KASID is the id KAS
// persisted the message under, which its replay row carries.
type EntrySteerDelivered struct {
	SteerID string        `json:"steer_id"`
	KASID   string        `json:"kas_id,omitempty"`
	ReadTs  wirenum.Int64 `json:"read_ts"`
	Cleared bool          `json:"cleared,omitempty"`
	Dropped bool          `json:"dropped,omitempty"`
}

// SteerDeliveredID is the steer_delivered entry id for a steer: `<steer>:delivered`.
func SteerDeliveredID(steerID string) string {
	return steerID + ":delivered"
}

// SteerClearCause is what emptied a receiver's steering buffer, which decides what the clear means
// for a workflow message it names (EntrySteerCleared.Settlement).
type SteerClearCause string

const (
	// SteerClearCauseCancel is the reader's session/cancel, which keeps the unread notifications: KAS
	// re-wakes them, or leaves them for the next prompt when that re-wake fails or is skipped.
	SteerClearCauseCancel SteerClearCause = "cancel"
	// SteerClearCauseBoundary is any other clear (a turn end with steering left, a teardown, an
	// error, `_session/steer/clear`), which drops what it cleared unread.
	SteerClearCauseBoundary SteerClearCause = "boundary"
)

// EntrySteerCleared is the steer_cleared payload: KAS emptied Session's steering buffer, naming
// IDs, for Cause. Settlement says what it means for each unsettled workflow message filed before
// it. It renders nothing.
type EntrySteerCleared struct {
	Cause   SteerClearCause `json:"cause"`
	Session string          `json:"session"`
	IDs     []string        `json:"ids"`
}

// SteerClearedIDPrefix marks a steer_cleared entry's id, minted at the clear: a clear may name no id.
const SteerClearedIDPrefix = "cleared-"

// EntryPlan is the plan payload, one per distinct plan state.
type EntryPlan struct {
	Entries []PlanEntry `json:"entries"`
}

// EntryCompaction is the compaction payload.
type EntryCompaction struct {
	Summary string `json:"summary"`
}

// EntryCompactionFailed is the compaction_failed payload.
type EntryCompactionFailed struct {
	Reason string `json:"reason"`
}

// EntrySafetyBlocked is the safety_blocked payload: the safety properties an
// enforce-mode block violated.
type EntrySafetyBlocked struct {
	Properties []string `json:"properties"`
}

// EntryModelSwitched is the model_switched payload. From == To means the model did
// not move and only the reasoning effort did, so the renderer needs no second entry
// kind and no trigger field to tell the two apart.
type EntryModelSwitched struct {
	From string `json:"from"`
	To   string `json:"to"`
	// Effort is the reasoning tier in force; a plain string, as Chat.Effort, so a
	// level another build wrote decodes rather than throws.
	Effort string `json:"effort,omitempty"`
	// Unoffered is the tier the chat wanted that To does not offer, so it runs at Effort instead.
	Unoffered string `json:"unoffered,omitempty"`
	// Reason is set only on a switch KAS made by itself.
	Reason ModelSwitchReason `json:"reason,omitempty"`
}

// EntryModelRouted is the model_routed payload: KAS's Auto routing moved the chat's requests up a
// model category inside a turn. It names no model, because KAS keeps reporting Auto; Message is
// KAS's own notice text, treated at the decode door.
type EntryModelRouted struct {
	Message string `json:"message"`
}

// EntryModelFallback is the model_fallback payload: KAS's fallback decision after From refused a
// turn or was unavailable. A non-empty Reason marks a decline; KAS's notice for a retry carries To
// and Scope and no Reason, and ModelFallbackScopeSession means To now serves the session. Every
// string is KAS's open vocabulary, display-sanitized. Subagent is set only in an entry an earlier
// build recorded: the translator now drops a sub-agent's fallback, and readers hide such an entry.
type EntryModelFallback struct {
	From     string `json:"from"`
	To       string `json:"to,omitempty"`
	Scope    string `json:"scope,omitempty"`
	Trigger  string `json:"trigger"`
	Reason   string `json:"reason,omitempty"`
	Subagent bool   `json:"subagent,omitempty"`
}

// The EntryModelFallback.Scope values KAS sends: a fallback that now serves the session, or one for
// the turn it happened in. Scope stays an open string, since KAS may add a value.
const (
	ModelFallbackScopeSession = "session"
	ModelFallbackScopeTurn    = "turn"
)

// ModelSwitchReason says why KAS moved a chat off its model. A closed enum
// because the client words it, so the wording table must be total.
type ModelSwitchReason string

const (
	// ModelSwitchReasonUnavailable is KAS moving the chat off a model the account
	// cannot use: the frame's catalog no longer offers it, or a held pick was not served.
	ModelSwitchReasonUnavailable ModelSwitchReason = "unavailable"
	// ModelSwitchReasonRepinned is KAS moving the chat off a model it still offers,
	// which states no cause: a model_fallback notice that follows names it.
	ModelSwitchReasonRepinned ModelSwitchReason = "repinned"
	// ModelSwitchReasonDefaultUnavailable is a new chat opening without the user's saved default model
	// (kiro-cli's chat.defaultModel) because the account does not serve it.
	ModelSwitchReasonDefaultUnavailable ModelSwitchReason = "default_unavailable"
)

// Values lists ModelSwitchReason's wire members in declaration order.
func (ModelSwitchReason) Values() []string {
	return []string{string(ModelSwitchReasonUnavailable), string(ModelSwitchReasonRepinned), string(ModelSwitchReasonDefaultUnavailable)}
}

// ModeSwitchSource says who applied a mode switch; a closed enum because the renderer
// branches on it.
type ModeSwitchSource string

// The two sources. Each string is the wire value AND the client's
// ModeSwitchSource union member, so a rename here is a cross-language change.
const (
	// ModeSwitchSourceUser is a switch the reader asked for, from set_mode.
	ModeSwitchSourceUser ModeSwitchSource = "user"
	// ModeSwitchSourceAgent is a switch KAS applied on its own (current_mode_update):
	// the Plan-to-Execute flip at turn end, or an approved switch_mode tool call.
	ModeSwitchSourceAgent ModeSwitchSource = "agent"
)

// Values lists ModeSwitchSource's wire members in declaration order.
func (ModeSwitchSource) Values() []string {
	return []string{string(ModeSwitchSourceUser), string(ModeSwitchSourceAgent)}
}

// EntryModeSwitched is the mode_switched payload. From and To are mode ids, so a mode the
// catalog no longer offers still renders; From is empty when no mode was recorded.
type EntryModeSwitched struct {
	From   string           `json:"from"`
	To     string           `json:"to"`
	Source ModeSwitchSource `json:"source"`
}

// EntryProfileSwitched is the profile_switched payload: the chat's security profile moved From To, and the agent runs
// under To from this entry on. Both are profile ids; From is empty when the chat had none recorded.
type EntryProfileSwitched struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// EntryTurnRevert is the turn_revert payload, the record that makes a reverted range
// unreadable rather than absent. From names the reverted turn and FromN its turn_open.n,
// so a partial window can place the cut. KASMessageID ties it to KAS's checkpoint_revert.
type EntryTurnRevert struct {
	From string `json:"from"`
	// Through is the NEWEST turn when the revert landed: the upper bound STATED, never
	// implied by this entry's offset. groupByTurn relocates this carrier-owned record
	// above the reverted turns, so an offset bound would un-revert them on the next open.
	Through      string          `json:"through"`
	KASMessageID string          `json:"kas_message_id"`
	Cause        TurnRevertCause `json:"cause"`
	FromN        wirenum.Counter `json:"from_n"`
}

// TurnRevertCause is why a range was reverted. The client's wording is total over the
// type, so a second member cannot compile without wording of its own.
type TurnRevertCause string

// TurnRevertCauseRewind is the only cause: a rewind the reader asked for.
const TurnRevertCauseRewind TurnRevertCause = "rewind"

// Values lists TurnRevertCause's wire members in declaration order.
func (TurnRevertCause) Values() []string {
	return []string{string(TurnRevertCauseRewind)}
}

// EntryContextReset is the context_reset payload: the chat moved to another engine session that
// lacks turns above this entry, so the agent does not remember them.
type EntryContextReset struct {
	Cause ContextResetCause `json:"cause"`
}

// ContextResetCause is why the chat lost its engine session. The client's wording is total
// over the type, so a new member cannot compile without wording of its own.
type ContextResetCause string

// ContextResetSessionMissing and the following constants are the valid ContextResetCause values.
const (
	// ContextResetSessionMissing: reopening the chat found the agent's record of its session
	// gone, so the agent would have answered with no memory of the chat.
	ContextResetSessionMissing ContextResetCause = "session_missing"
	// ContextResetLoadFailed: the agent refused to reopen the chat's session.
	ContextResetLoadFailed ContextResetCause = "load_failed"
	// ContextResetEmptyRetry: a reply that came back empty was retried on a new session.
	ContextResetEmptyRetry ContextResetCause = "empty_retry"
	// ContextResetLaunchingSession: the chat went back to the session its running workflows were
	// launched from, which holds none of the turns since the chat left it.
	ContextResetLaunchingSession ContextResetCause = "launching_session"
)

// Values lists ContextResetCause's wire members in declaration order.
func (ContextResetCause) Values() []string {
	return []string{
		string(ContextResetSessionMissing),
		string(ContextResetLoadFailed),
		string(ContextResetEmptyRetry),
		string(ContextResetLaunchingSession),
	}
}

// EntryToolRan records that a frame showed its call reach TerminalID, so no hook refused the call; it draws nothing
// and is filed at most once per (turn, call) (Settlement.Settle).
type EntryToolRan struct {
	TerminalID string `json:"terminal_id"`
}

// AppCallDecider is what let an MCP App view's own tool call run, or refused it.
type AppCallDecider string

// AppCallByPolicy and the following constants are the valid AppCallDecider values.
const (
	// AppCallByPolicy: the chat's permission policy allowed or denied the call.
	AppCallByPolicy AppCallDecider = "policy"
	// AppCallByUser: the reader answered the call's ask on its card.
	AppCallByUser AppCallDecider = "user"
	// AppCallByBotFloor: an unattended chat, where nobody can answer an ask, refused it.
	AppCallByBotFloor AppCallDecider = "bot-floor"
)

// Values lists AppCallDecider's wire members in declaration order.
func (AppCallDecider) Values() []string {
	return []string{string(AppCallByPolicy), string(AppCallByUser), string(AppCallByBotFloor)}
}

// AppCallStatus is how an MCP App view's own tool call ended.
type AppCallStatus string

// AppCallDone and the following constants are the valid AppCallStatus values.
const (
	AppCallDone      AppCallStatus = "done"
	AppCallError     AppCallStatus = "error"
	AppCallDenied    AppCallStatus = "denied"
	AppCallCancelled AppCallStatus = "cancelled"
	// AppCallRefused: the engine refused the call before it ran.
	AppCallRefused AppCallStatus = "refused"
	// AppCallStarted is filed before a call reaches the engine, and its end files a second row (AppCallEndID). A
	// started row with no end row is a call whose outcome was never recorded: a restart or a failed write.
	AppCallStarted AppCallStatus = "started"
	// AppCallUnknown: the call was cancelled and the engine never answered, so whether the tool ran is unknown.
	AppCallUnknown AppCallStatus = "unknown"
	// AppCallAsking and AppCallRunning are live states (AppCallStatePayload), never filed.
	AppCallAsking  AppCallStatus = "asking"
	AppCallRunning AppCallStatus = "running"
)

// Values lists AppCallStatus's wire members in declaration order.
func (AppCallStatus) Values() []string {
	return []string{
		string(AppCallDone),
		string(AppCallError),
		string(AppCallDenied),
		string(AppCallCancelled),
		string(AppCallRefused),
		string(AppCallStarted),
		string(AppCallUnknown),
		string(AppCallAsking),
		string(AppCallRunning),
	}
}

// EntryAppCall is the app_call payload: one tool call an MCP App view made itself, in the turn and lane of the card
// ToolCallID names, because the engine records none. A call that reaches the engine files a started row before it
// and an end row after it; any other call files one row at its end. No result body is kept. A counter entry
// carries More, the calls one mount made past the card's per-call entry cap; a card's count is the sum of its
// counters. A mount whose call past the cap reached the engine files its counter as a started row (CallID,
// Status started, More 1) before that call runs and an end row with the count at its end; a started counter with
// no end row counts calls that ran but were never counted.
type EntryAppCall struct {
	ToolCallID       string          `json:"tool_call_id"`
	CallID           string          `json:"call_id,omitempty"`
	Tool             string          `json:"tool,omitempty"`
	DecidedBy        AppCallDecider  `json:"decided_by,omitempty"`
	Status           AppCallStatus   `json:"status,omitempty"`
	ArgumentsPreview json.RawMessage `json:"arguments_preview,omitempty"`
	ResultBytes      wirenum.Int     `json:"result_bytes,omitempty"`
	More             wirenum.Int     `json:"more,omitempty"`
	// CancelSent is set once the view's call was cancelled and the engine told; Status is what followed.
	CancelSent bool `json:"cancel_sent,omitempty"`
}

// EntryReconciled records that a merge looked and had nothing to add, the only fact that
// stops a reconcile signal. EXACTLY ONE field is set: Turn for a per-turn signal (a
// synthesized closer, an empty steer), Session for "this record adopted that history".
type EntryReconciled struct {
	Turn    string `json:"turn,omitempty"`
	Session string `json:"session,omitempty"`
}

// EntryTurnClose is the turn_close payload: TurnConclusion's persisted fields plus the
// turn's footer. StopReasonRaw is a plain string because KAS adds stop reasons (`tool_use`)
// and a closed enum would make such a chat undecodable; Outcome is derived, so closed.
type EntryTurnClose struct {
	ChangedFiles map[string]FileChange `json:"changed_files,omitempty"`
	Refusal      *RefusalInfo          `json:"refusal,omitempty"`
	// ContextBreakdown is KAS's measure of the turn's last model request.
	ContextBreakdown *ContextBreakdown `json:"context_breakdown,omitempty"`
	Outcome          TurnOutcome       `json:"outcome"`
	StopReasonRaw    string            `json:"stop_reason_raw,omitempty"`
	FailureReason    string            `json:"failure_reason,omitempty"`
	// FailureKind classifies a failed turn the client offers a remedy for.
	FailureKind    FailureKind     `json:"failure_kind,omitempty"`
	Model          string          `json:"model,omitempty"`
	CodeReferences []CodeReference `json:"code_references,omitempty"`
	// EngineErrorClass is the engine's error class for a broken turn, set only
	// for a class rpcerr.KnownClass names: an unmapped error's class is minified.
	EngineErrorClass string `json:"engine_error_class,omitempty"`
	// EngineErrorSource is EngineSourceGateway on a broken turn whose engine error the organization's
	// gateway answered, whatever its class.
	EngineErrorSource string `json:"engine_error_source,omitempty"`
	// FirstOutput is KAS's measure of the wait before the turn's first displayed output.
	FirstOutput *TurnFirstOutput `json:"first_output,omitempty"`
	// RequestIDs are the backend request ids of the turn's model calls.
	RequestIDs []string `json:"request_ids,omitempty"`
	// Recoveries are KAS's names for the turn's recoveries; an open vocabulary.
	Recoveries []string `json:"recoveries,omitempty"`
	// Steering is the ids of the steering KAS added during the turn, first-seen order.
	Steering  []string `json:"steering,omitempty"`
	Credits   float64  `json:"credits,omitempty"`
	ElapsedMs float64  `json:"elapsed_ms,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
	// Carrier marks the close of a turn the log minted to hold a record, which no agent ran. A turn's
	// source cannot say so: a replayed `event` turn can be one KAS ran.
	Carrier bool `json:"carrier,omitempty"`
	// Unanswered marks a workflow step's close that its own turn ended with no answer text and no
	// signal call after its last tool call; the run grades it against KAS's record of the step.
	Unanswered bool `json:"unanswered,omitempty"`
	// EndedOffTurn marks a workflow step's close that its own turn did not end: KAS had parked the node,
	// or its turn had not ended, when node_complete came.
	EndedOffTurn bool `json:"ended_off_turn,omitempty"`
}

// EntryStepGraded is the step_graded payload: a run-log step turn's end under KAS's record of the node, filed after
// the turn's turn_close. It replaces the close's outcome, failure kind and reason; the close's refusal stands only
// while the grade is refused.
type EntryStepGraded struct {
	Outcome       TurnOutcome `json:"outcome"`
	FailureReason string      `json:"failure_reason,omitempty"`
	FailureKind   FailureKind `json:"failure_kind,omitempty"`
	// EndedByHand marks a step KAS completed with no completion signal after something other than its own turn
	// ended it: Mark step done, or a parent's update_status.
	EndedByHand bool `json:"ended_by_hand,omitempty"`
}

// EntryCodeReviewNotice is KAS's notice that a chat's code review moved (finished, needs context, or can no longer be
// watched), filed once per notice row (CodeReviewNoticeID). Text is KAS's words to the model; the review itself is
// read through GET /api/code-reviews/{id}.
type EntryCodeReviewNotice struct {
	ReviewID string `json:"review_id"`
	Severity string `json:"severity,omitempty"`
	Text     string `json:"text"`
}

// CodeReviewNoticeID is the entry id of the notice KAS filed under messageID.
func CodeReviewNoticeID(messageID string) string { return "code-review:" + messageID }

// ContextBreakdown is what one model request carried, in characters as KAS measures them (the
// turn_completion contextBreakdown, kiro-cli 2.28). Categories are ordered by size; Key is KAS's
// category name, an open vocabulary.
type ContextBreakdown struct {
	Media      *ContextMedia     `json:"media,omitempty"`
	Categories []ContextCategory `json:"categories"`
	TotalChars wirenum.Int64     `json:"total_chars"`
	ModelCalls wirenum.Int       `json:"model_calls"`
	Compacted  bool              `json:"compacted,omitempty"`
}

// ContextCategory is one category's share. Parts are its named sub-totals (history's user and
// assistant text); Items are KAS's largest members, the rest counted in Omitted*.
type ContextCategory struct {
	Key          string        `json:"key"`
	Parts        []ContextPart `json:"parts,omitempty"`
	Items        []ContextItem `json:"items,omitempty"`
	Chars        wirenum.Int64 `json:"chars"`
	Percent      float64       `json:"percent"`
	OmittedChars wirenum.Int64 `json:"omitted_chars,omitempty"`
	Count        wirenum.Int   `json:"count,omitempty"`
	OmittedCount wirenum.Int   `json:"omitted_count,omitempty"`
}

// ContextItem is one member of a category: a steering document, a tool, an MCP server, an
// attached file. URI is set only for a file: link; Inclusion is KAS's open vocabulary (always,
// fileMatch, auto, …).
type ContextItem struct {
	Name      string        `json:"name"`
	URI       string        `json:"uri,omitempty"`
	Inclusion string        `json:"inclusion,omitempty"`
	Chars     wirenum.Int64 `json:"chars"`
	Percent   float64       `json:"percent"`
	Count     wirenum.Int   `json:"count,omitempty"`
}

// ContextPart is one named sub-total of a category.
type ContextPart struct {
	Key   string        `json:"key"`
	Chars wirenum.Int64 `json:"chars"`
}

// ContextMedia counts the images and documents a request attached.
type ContextMedia struct {
	ImageBytes    wirenum.Int64 `json:"image_bytes"`
	DocumentBytes wirenum.Int64 `json:"document_bytes"`
	Images        wirenum.Int   `json:"images"`
	Documents     wirenum.Int   `json:"documents"`
}

// TurnFirstOutput is the wait before a turn's first displayed output, in whole ms from KAS's
// stamps: Total from the prompt's arrival, Setup until the first model request left, Model from
// then to the model's first token. Setup and Model are 0 when KAS's stamps could not place them.
type TurnFirstOutput struct {
	TotalMs wirenum.Int64 `json:"total_ms"`
	SetupMs wirenum.Int64 `json:"setup_ms,omitempty"`
	ModelMs wirenum.Int64 `json:"model_ms,omitempty"`
}

// FailureKind names a turn failure with a reader-facing remedy. A registered
// wire enum, so the client's branch over it is total.
type FailureKind string

// FailureKindContextLimit is a turn that overflowed the model's context window:
// the remedy is compacting the context and sending the prompt again.
const FailureKindContextLimit FailureKind = "context_limit"

// FailureKindModelCallLimit is a turn kiro-cli stopped at its per-turn model-call
// limit: the work may be unfinished, and the remedy is running it again or splitting it.
const FailureKindModelCallLimit FailureKind = "model_call_limit"

// FailureKindEmptyAnswer is a step KAS completed with no signal after its model's final answer came back
// empty: the steps after it ran without its work, and the remedy is running it again.
const FailureKindEmptyAnswer FailureKind = "empty_answer"

// FailureKindSignIn is a turn the engine failed because Kiro or the vault refused its credential, or a replayed one
// whose cause is not known: the remedy is signing in again.
const FailureKindSignIn FailureKind = "sign_in"

// FailureKindSignInUnreachable is a turn the engine failed because the identity provider gave no usable renewal of
// its credential: the remedy is waiting out the outage, and signing in again does no harm.
const FailureKindSignInUnreachable FailureKind = "sign_in_unreachable"

// FailureKindAPIKeyRefused is a turn the engine failed because Kiro refused the KIRO_API_KEY it signs in with: the
// remedy is replacing the key, since marotte takes no sign-in while one is set.
const FailureKindAPIKeyRefused FailureKind = "api_key_refused"

// FailureKindPromptBlocked is a prompt a UserPromptSubmit hook of the workspace refused before any model call: the
// prompt was never run, and the remedy is changing the prompt or the hook and sending again.
const FailureKindPromptBlocked FailureKind = "prompt_blocked"

// FailureKindGatewayKey is a turn the organization's gateway refused because kiro-cli holds no key for it, or the
// gateway rejected the one held: the remedy is entering a key in Settings.
const FailureKindGatewayKey FailureKind = "gateway_key"

// Values lists FailureKind's wire members in declaration order.
func (FailureKind) Values() []string {
	return []string{
		string(FailureKindContextLimit),
		string(FailureKindModelCallLimit),
		string(FailureKindEmptyAnswer),
		string(FailureKindSignIn),
		string(FailureKindSignInUnreachable),
		string(FailureKindAPIKeyRefused),
		string(FailureKindPromptBlocked),
		string(FailureKindGatewayKey),
	}
}

// SignIn reports a failure of the Kiro sign-in, whichever its cause.
func (k FailureKind) SignIn() bool {
	return k == FailureKindSignIn || k == FailureKindSignInUnreachable || k == FailureKindAPIKeyRefused
}

// SaySegmentID is the id of the k-th segment of a say a seal split: `<say>#k`.
func SaySegmentID(say string, k int) string {
	return say + "#" + strconv.Itoa(k)
}

// SayIDOf is the say a text entry id belongs to: entryID with a `#k` segment
// suffix removed, or entryID itself when it carries none.
func SayIDOf(entryID string) string {
	i := strings.LastIndexByte(entryID, '#')
	if i < 0 || i == len(entryID)-1 {
		return entryID
	}
	for _, c := range entryID[i+1:] {
		if c < '0' || c > '9' {
			return entryID
		}
	}
	return entryID[:i]
}

// ToolResultID is the tool_result entry id for a tool_call entry: `<call>:result`.
func ToolResultID(callID string) string {
	return callID + ":result"
}

// ToolCallIDOfResult is ToolResultID's inverse.
func ToolCallIDOfResult(resultID string) string {
	return strings.TrimSuffix(resultID, ":result")
}

// AppCallID is the app_call entry id for an MCP App view's call (or a counter's own id): `app_call:<id>`.
func AppCallID(id string) string {
	return "app_call:" + id
}

// AppCallEndID is the id of the row that ends a call whose start was filed: `app_call:<id>:end`.
func AppCallEndID(id string) string {
	return AppCallID(id) + ":end"
}

// ToolRanID is the tool_ran entry id for a call: `<call>:ran`.
func ToolRanID(callID string) string {
	return callID + ":ran"
}

// ToolCallIDOfRan is ToolRanID's inverse.
func ToolCallIDOfRan(ranID string) string {
	return strings.TrimSuffix(ranID, ":ran")
}

// SteeringCallIDPrefix starts every steering card's id. KAS's steering_inclusion carries
// no id, so the replay merge pairs these cards by ordinal per turn instead.
const SteeringCallIDPrefix = "steering-"

// IsSteeringCallID reports whether a tool_call id is a steering card's.
func IsSteeringCallID(id string) bool {
	return strings.HasPrefix(id, SteeringCallIDPrefix)
}

// SteerAckID is the steer_ack entry id for a steer: `<steer>:ack`.
func SteerAckID(steerID string) string {
	return steerID + ":ack"
}

// CompactionEntryID derives a compaction's id from its summary so the live handler and the
// replay projection agree. An empty summary is `compaction-empty-<emptyOrdinal>`, counting
// the log's empty-summary compactions from 1.
func CompactionEntryID(summary []byte, emptyOrdinal int) string {
	if len(summary) == 0 {
		return "compaction-empty-" + strconv.Itoa(emptyOrdinal)
	}
	sum := sha256.Sum256(summary)
	return "compaction-" + hex.EncodeToString(sum[:8])
}

// EntryToolCallOf is the tool_call payload for a call as the wire created it: the card's
// fields minus Offload, CodeIndex and Interaction, which only a result carries.
func EntryToolCallOf(tc *ToolCall) EntryToolCall {
	return EntryToolCall{
		ID:             tc.ID,
		Title:          tc.Title,
		Kind:           tc.Kind,
		Status:         tc.Status,
		Output:         tc.Output,
		ToolName:       tc.ToolName,
		ToolID:         tc.ToolID,
		AgentSubtaskID: tc.AgentSubtaskID,
		WorkflowID:     tc.WorkflowID,
		TerminalID:     tc.TerminalID,
		SourcePath:     tc.SourcePath,
		HookTrigger:    tc.HookTrigger,
		HookPlugin:     tc.HookPlugin,
		Checkpoint:     tc.Checkpoint,
		MCP:            tc.MCP,
		Disclosed:      tc.Disclosed,
		Denial:         tc.Denial,
		Truncated:      tc.Truncated,
		Input:          tc.Input,
		Locations:      tc.Locations,
		SteeringDocs:   tc.SteeringDocs,
		Diffs:          tc.Diffs,
		OutputSpans:    tc.OutputSpans,
		Ts:             tc.Ts,
		DurationMs:     tc.DurationMs,
		OutputBytes:    tc.OutputBytes,
		HasFull:        tc.HasFull,
		Declined:       tc.Declined,
		Printed:        tc.Printed,

		ClassifierApproved: tc.ClassifierApproved,
		ClassifierNote:     tc.ClassifierNote,
	}
}

// ToolCallOfEntry is EntryToolCallOf's inverse, the card a tool_call payload
// describes before any result folded into it.
func ToolCallOfEntry(e *EntryToolCall) ToolCall {
	return ToolCall{
		ID:             e.ID,
		Title:          e.Title,
		Kind:           e.Kind,
		Status:         e.Status,
		Output:         e.Output,
		ToolName:       e.ToolName,
		ToolID:         e.ToolID,
		AgentSubtaskID: e.AgentSubtaskID,
		WorkflowID:     e.WorkflowID,
		TerminalID:     e.TerminalID,
		SourcePath:     e.SourcePath,
		HookTrigger:    e.HookTrigger,
		HookPlugin:     e.HookPlugin,
		Checkpoint:     e.Checkpoint,
		MCP:            e.MCP,
		Disclosed:      e.Disclosed,
		Denial:         e.Denial,
		Truncated:      e.Truncated,
		Input:          e.Input,
		Locations:      e.Locations,
		SteeringDocs:   e.SteeringDocs,
		Diffs:          e.Diffs,
		OutputSpans:    e.OutputSpans,
		Ts:             e.Ts,
		DurationMs:     e.DurationMs,
		OutputBytes:    e.OutputBytes,
		HasFull:        e.HasFull,
		Declined:       e.Declined,
		Printed:        e.Printed,

		ClassifierApproved: e.ClassifierApproved,
		ClassifierNote:     e.ClassifierNote,
	}
}

// EntryToolResultOf is the tool_result payload carrying a call's settled value:
// every field the progress frames folded, as it stands at the settle.
func EntryToolResultOf(tc *ToolCall) EntryToolResult {
	return EntryToolResult{
		Checkpoint:  tc.Checkpoint,
		Disclosed:   tc.Disclosed,
		Denial:      tc.Denial,
		Offload:     tc.Offload,
		CodeIndex:   tc.CodeIndex,
		McpApp:      tc.McpApp,
		Interaction: tc.Interaction,
		Job:         tc.Job,
		HookRefusal: tc.HookRefusal,
		Truncated:   tc.Truncated,
		Title:       tc.Title,
		Kind:        tc.Kind,
		Status:      tc.Status,
		Output:      tc.Output,
		TerminalID:  tc.TerminalID,
		WorkflowID:  tc.WorkflowID,
		OutputSpans: tc.OutputSpans,

		AgentSubtaskID: tc.AgentSubtaskID,
		CreatedSession: tc.CreatedSession,

		Diffs:       tc.Diffs,
		Locations:   tc.Locations,
		DurationMs:  tc.DurationMs,
		OutputBytes: tc.OutputBytes,
		HasFull:     tc.HasFull,
		Declined:    tc.Declined,
		Printed:     tc.Printed,

		ClassifierApproved: tc.ClassifierApproved,
		ClassifierNote:     tc.ClassifierNote,
		DelegateStop:       tc.DelegateStop,
	}
}
