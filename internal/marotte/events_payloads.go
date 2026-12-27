package marotte

import (
	"encoding/json"
	"time"

	"github.com/cplieger/marotte/internal/wirenum"
)

// Per-event payload structs for SSE events; the envelope types live in events.go.

// FileChange tracks per-file change stats during a turn.
type FileChange struct {
	LinesAdded   wirenum.Int `json:"lines_added"`
	LinesRemoved wirenum.Int `json:"lines_removed"`
	IsNewFile    bool        `json:"is_new_file,omitempty"`
}

// LiveRev orders the server's liveness decisions about one chat: N rises at every decision, and only revisions of
// one Epoch (one process) compare.
type LiveRev struct {
	Epoch string          `json:"epoch"`
	N     wirenum.Counter `json:"n"`
}

// BusyChat is one chat the handshake states, with the revision of its last liveness decision.
type BusyChat struct {
	Chat    ChatID  `json:"chat"`
	LiveRev LiveRev `json:"live_rev"`
	Live    bool    `json:"live"`
}

// ConnectedPayload is the payload for type="connected", the SSE handshake. Floor is the
// oldest event ID still in the replay ring, Head the newest; a client whose last-seen id
// is below Floor missed events and must refetch authoritative state.
type ConnectedPayload struct {
	// Workspace is the absolute workspace root, needed from the first frame because the
	// client cannot derive it: ACP-supplied paths arrive workspace-RELATIVE while the
	// /api/file* surface is container-ABSOLUTE, and opening a changed file rejoins them.
	Workspace string `json:"workspace,omitempty"`
	// KiroSteering is the absolute global steering folder whose `.md` documents the file API
	// reads (filebrowse.AllowKiroSteering), absent when KIRO_HOME resolved to no absolute path.
	KiroSteering string `json:"kiro_steering,omitempty"`
	// LiveRunsVersion is the `runs` version LiveRuns was read at, from the same lease-store
	// read, stated even when the list is withheld.
	LiveRunsVersion string `json:"live_runs_version"`
	// Build is the stamp of the bundle this process embeds (internal/buildstamp), "" when it
	// embeds none. No omitempty, so wiregen emits a REQUIRED field and "" stays a statement
	// that there is no bundle to match.
	Build string `json:"build"`
	// Floor and Head are the replay ring's bounds, present ONLY on a legacy connect
	// (a client that sent no SSE-Wire header): the v2 bundle reads them as numbers
	// to detect a gap, and a v3 client gets the same facts from the library's hello.
	Floor *wirenum.Counter `json:"floor,omitempty"`
	Head  *wirenum.Counter `json:"head,omitempty"`
	// Busy lists, each at its revision, every chat with a turn of its OWN in flight at connect (an open non-step
	// turn, or an admitted prompt not minted yet) and every chat whose liveness changed after BusyRev was read. A
	// chat it omits is idle at BusyRev: nothing else tells a client a turn died with the previous process. Capped at
	// maxBusyChats, with overflow reported through BusyStated, never truncated.
	Busy []BusyChat `json:"busy,omitempty"`
	// BusyRev is the revision counter the handshake read before its walk, stated even when Busy is withheld.
	BusyRev LiveRev `json:"busy_rev"`
	// LiveRuns is every run marotte's lease registry says is in flight, the same
	// projection GET /api/runs/live serves. Here because every connect wants it and the
	// client's own fetch was three serialized round trips behind whoami; costs no KAS
	// call, because the projection is a lease-store read.
	//
	// Emitted for a topic-filtered connect too: the inventory is workspace-global, so
	// there is nothing to scope. CAPPED at maxConnectLiveRuns — see LiveRunsStated.
	LiveRuns []LiveRun `json:"live_runs,omitempty"`
	// BusyStated says whether Busy is the COMPLETE set, and it is the ONE flag two
	// conditions clear: a topic-filtered connect (the list is scoped) and an over-cap
	// workspace (the list is withheld). No omitempty, so wiregen emits a REQUIRED field
	// and an absent marker can never read as "stated": a withheld list is withheld
	// WHOLE rather than truncated, so a reader has to be told which it holds.
	BusyStated bool `json:"busy_stated"`
	// LiveRunsStated says whether LiveRuns is the COMPLETE inventory. False only when the
	// lease store holds more than maxConnectLiveRuns rows: the list is WITHHELD and the client
	// reads GET /api/runs/live. A truncated list would drop runs from a client that adopts it
	// whole, and an empty one reads as "no runs are live". No omitempty, for BusyStated's reason.
	LiveRunsStated bool `json:"live_runs_stated"`
}

// AlwaysAllowBlock names why a permission card must not offer to persist a rule for the
// command it is asking about. A CODE rather than KAS's reason string: KAS owns the
// VERDICT, marotte owns the copy, and a code extends by enum member.
type AlwaysAllowBlock string

// AlwaysAllowBlockUnparseable is the one verdict KAS reports today: no shell pattern would
// match this command, so a saved rule would be a permanent no-op in permissions.yaml.
const AlwaysAllowBlockUnparseable AlwaysAllowBlock = "unparseable"

// Values lists AlwaysAllowBlock's wire members in declaration order.
func (AlwaysAllowBlock) Values() []string {
	return []string{string(AlwaysAllowBlockUnparseable)}
}

// RejectionNote names which note a permission card offers with its reject_once option.
// KAS hands either note to the model as the user's reason; on a plan approval it also
// keeps the note and gives it to the steps of the next approved plan as a correction.
type RejectionNote string

const (
	// RejectionNoteReason is an ordinary tool approval's note: why the user denies the call.
	RejectionNoteReason RejectionNote = "reason"
	// RejectionNotePlanEdits is a workflow plan approval's note: the edits the user wants.
	RejectionNotePlanEdits RejectionNote = "plan_edits"
)

// Values lists RejectionNote's wire members in declaration order.
func (RejectionNote) Values() []string {
	return []string{string(RejectionNoteReason), string(RejectionNotePlanEdits)}
}

// AlwaysReach names what the rule an always answer saves covers: marotte's word for it, which
// only the server can pick, since it knows whether a step asked and which lane the ask came on.
type AlwaysReach string

const (
	// AlwaysReachChat is a rule the asking chat keeps until its session closes; nothing is saved.
	AlwaysReachChat AlwaysReach = "chat"
	// AlwaysReachStep is a rule the asking workflow step keeps; the run's other steps still ask.
	AlwaysReachStep AlwaysReach = "step"
	// AlwaysReachRun is a rule a parentless run's host keeps until the run ends; nothing is saved.
	AlwaysReachRun AlwaysReach = "run"
	// AlwaysReachLaunchingChat is a rule the chat that launched the run keeps, for that chat and
	// every run it launches, until its session closes or reloads; nothing is saved.
	AlwaysReachLaunchingChat AlwaysReach = "launching_chat"
	// AlwaysReachUser is a rule saved to the user permissions file, which every session reads.
	AlwaysReachUser AlwaysReach = "user"
)

// Values lists AlwaysReach's wire members in declaration order.
func (AlwaysReach) Values() []string {
	return []string{
		string(AlwaysReachChat),
		string(AlwaysReachStep),
		string(AlwaysReachRun),
		string(AlwaysReachLaunchingChat),
		string(AlwaysReachUser),
	}
}

// MCPToolIdentity names the MCP server and tool KAS reports behind a permission request or a
// tool call; both halves are set or the value is nil.
type MCPToolIdentity struct {
	ServerName string `json:"server_name"`
	ToolName   string `json:"tool_name"`
}

// AskSubagent names the sub-agent that raised a permission ask or a question, and is absent when the chat's own
// agent did. Depth 1 is a sub-agent the chat's agent started, 2 or more one another sub-agent started. Display only:
// no unattended floor, grant or always reach reads it.
type AskSubagent struct {
	Name  string      `json:"name,omitempty"`
	Depth wirenum.Int `json:"depth"`
}

// PermissionNeededPayload is the payload for type="permission_needed".
type PermissionNeededPayload struct {
	MCPTool *MCPToolIdentity `json:"mcp_tool,omitempty"`
	// Watch marks an ask a workflow WATCH raised on the launching session, naming the
	// run and node it polls for; RunID and NodeID repeat it so the run's asks retire with it.
	Watch      *PermissionWatch `json:"watch,omitempty"`
	Subagent   *AskSubagent     `json:"subagent,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	Title      string           `json:"title,omitempty"`
	// Kind forwards the ACP toolCall.kind so the client can style distinctive prompts
	// (switch_mode gets a different dialog from an execute_bash prompt).
	Kind ToolKind `json:"kind,omitempty"`
	// RunID + NodeID attribute a WORKFLOW STEP's ask to its run, stamped from the
	// step-session registry whichever lane the ask arrived on, so a run tab can render
	// the ask of a run it is watching even though the ask is keyed to the launching chat.
	RunID  string `json:"run_id,omitempty"`
	NodeID string `json:"node_id,omitempty"`
	// SessionID is the ACP session that asked: a step execution's own, which tells two executions sharing a node id
	// apart. Server-side only.
	SessionID string `json:"-"`
	// Consent names what this ask is about, present when KAS sent it; an always answer
	// saves a rule for this capability.
	Consent *PermissionConsent `json:"consent,omitempty"`
	// Command is the command a shell, hook or watch ask would run, absent on any other ask.
	Command *PermissionCommand `json:"command,omitempty"`
	// CreateSession is what a create_session ask would start, absent on any other ask.
	CreateSession *CreateSessionAsk `json:"create_session,omitempty"`
	// AlwaysAllowBlocked names why the card must not offer to persist a rule for this
	// command. Empty means the offer stands.
	AlwaysAllowBlocked AlwaysAllowBlock `json:"always_allow_blocked,omitempty"`
	// RejectionNote names the note the card offers with reject_once; empty means none.
	RejectionNote RejectionNote `json:"rejection_note,omitempty"`
	// ClassifierNote is _meta.kiro.trustClassifier's reason: Kiro's safety check did not clear the
	// call and handed it to a person. Both unattended floors, a scheduled or triggered run's and an
	// automatic Bot turn's, refuse such an ask.
	ClassifierNote string             `json:"classifier_note,omitempty"`
	Options        []PermissionOption `json:"options"`
	// Locations are the workspace-relative paths the tool call touches.
	Locations []string `json:"locations,omitempty"`
	// Files is the turn's staged file list, present ONLY on a turn approval. Such an
	// approval arrives as an ordinary session/request_permission, so it rides this payload
	// rather than a second event; it expects per-file decisions back.
	Files []ApprovalFile `json:"files,omitempty"`
	// ConsentRound counts the asks one tool call has raised, from 1; KAS can ask
	// again for the same toolCallId.
	ConsentRound wirenum.Int `json:"consent_round,omitempty"`
	// RequestID is marotte's id for this ask, unique in the process, which the answer echoes;
	// never the ACP request id, which KAS mints and may repeat after an engine restart. All three asks share it.
	RequestID wirenum.Int64 `json:"request_id"`
	// AdminRequired marks an ask raised by the organization's rules (its Kiro policy or the machine's
	// managed settings), which a person must answer: the card says so, and unattended runs refuse it.
	AdminRequired bool `json:"admin_required,omitempty"`
	// TurnApproval is KAS's askKind turn_approval, which a turn approval carries whatever its file list. Server-side only.
	TurnApproval bool `json:"-"`
}

// PermissionConsent is what one permission ask is about. A compound command asks once per
// part it has not approved, and Subject is that part. Subject and Folder are display-treated
// copies of what an always answer saves, which only the server holds.
type PermissionConsent struct {
	Capability string `json:"capability"`
	Subject    string `json:"subject"`
	// Folder is the `<dir>/**` pattern over a path subject's parent, empty when there is none.
	Folder string `json:"folder,omitempty"`
	// Resource and FolderResource are KAS's own subject and its folder pattern, the rule keys:
	// Subject and Folder can differ from them (controls replaced, cut at 512 bytes).
	Resource       string `json:"-"`
	FolderResource string `json:"-"`
	// Reaches are the rules an always answer to this ask can save, widest last; empty when
	// KAS offers to save none.
	Reaches []AlwaysReach `json:"reaches,omitempty"`
}

// PermissionCommand is the command an ask would run, display-treated with its line breaks
// kept: whole in Text, or past the cap its head in Text and its tail in Tail, with
// OmittedBytes left out between them.
type PermissionCommand struct {
	Text         string      `json:"text"`
	Tail         string      `json:"tail,omitempty"`
	OmittedBytes wirenum.Int `json:"omitted_bytes,omitempty"`
}

// CreateSessionAsk is the new session a create_session ask would start: its first prompt, display-treated and bounded
// as a command is, and the agent, model and effort the asking agent requested, each empty when it requested none.
type CreateSessionAsk struct {
	Agent  string            `json:"agent,omitempty"`
	Model  string            `json:"model,omitempty"`
	Effort string            `json:"effort,omitempty"`
	Prompt PermissionCommand `json:"prompt"`
}

// PermissionWatch names the workflow run and node a watch command belongs to.
type PermissionWatch struct {
	WorkflowID string `json:"workflow_id"`
	NodeID     string `json:"node_id"`
}

// ApprovalFile is one file a turn wants to write, as offered for review.
type ApprovalFile struct {
	// Path is workspace-relative (KAS sends it absolute; translate normalizes).
	Path string `json:"path"`
	// SnapshotURI addresses the pre-image, so a diff is a snapshot read.
	SnapshotURI string `json:"snapshot_uri,omitempty"`
	// ActionID is KAS's pending-action id and THE KEY the decision map must use. KAS
	// restores every id the response omits, so omission counts as a REJECT.
	ActionID string `json:"action_id"`
}

// PermissionOption is one selectable response in a permission dialog.
type PermissionOption struct {
	OptionID string `json:"option_id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// DecisionKind names which of the three asks a settled decision was. They share one
// pending-request tracker, so one event settles all three and the kind is what tells the
// client which card to retire.
type DecisionKind string

// The three decision kinds, one per *_needed event that can be answered.
const (
	DecisionKindPermission  DecisionKind = "permission"
	DecisionKindElicitation DecisionKind = "elicitation"
	DecisionKindUserInput   DecisionKind = "user_input"
)

// Values lists DecisionKind's wire members in declaration order.
func (DecisionKind) Values() []string {
	return []string{string(DecisionKindPermission), string(DecisionKindElicitation), string(DecisionKindUserInput)}
}

// SettledBy names what answered a decision: a person, the unattended floor, nobody (moot or
// ended), or the person's own steer. Attribution rather than a bare "it's gone": the cases call
// for different reactions from the reader.
type SettledBy string

const (
	// SettledByUser means a person answered through a marotte client. A client receiving
	// this while still showing the card is not that person.
	SettledByUser SettledBy = "user"
	// SettledByUnattended means nobody answered, so marotte answered for the absent user
	// when the unattended floor's budget expired (agent/run_unattended.go). Named so an
	// operator knows a machine made the choice, and on which side it defaults.
	SettledByUnattended SettledBy = "unattended"
	// SettledByMoot means NOBODY answered and nobody had to: the question stopped being
	// answerable. User and unattended both ASSERT an answer, so retiring a discarded ask under
	// one of them would tell the reader their question was decided. A request KAS withdrew
	// itself (interaction_resolved, outcome cancelled) carries it, and so does an ask a Stop
	// or a tab close answered with its kind's cancel.
	SettledByMoot SettledBy = "moot"
	// SettledByEnded means nobody answered and nobody now can: the session the ask arrived on
	// ended, and an answer may only go back on that session. Separate from moot because the
	// reader is owed the reason the card went.
	SettledByEnded SettledBy = "ended"
	// SettledBySteer means a person's own message into the running turn answered it: a permission
	// declined, a question or form dismissed, so the agent reads the message at once. Neither user,
	// which tells the sender's own window someone else answered, nor moot, which says nobody did.
	SettledBySteer SettledBy = "steer"
)

// Values lists SettledBy's wire members in declaration order.
func (SettledBy) Values() []string {
	return []string{
		string(SettledByUser),
		string(SettledByUnattended),
		string(SettledByMoot),
		string(SettledByEnded),
		string(SettledBySteer),
	}
}

// DecisionSettledPayload is the payload for type="decision_settled": the request named
// here was answered, and not by the surface reading this. A decision is offered on EVERY
// surface at once while only one answer is accepted, so without this event the losers keep
// a live-looking card for a closed question.
type DecisionSettledPayload struct {
	Kind      DecisionKind  `json:"kind"`
	SettledBy SettledBy     `json:"settled_by"`
	RequestID wirenum.Int64 `json:"request_id"`
}

// DecisionKindForEvent maps a tracked *_needed event to its decision kind, reporting false
// for anything else. A false is tracker misuse rather than a wire case, and a bool beats an
// empty-string fallback: an unknown kind is a value no client can switch on.
func DecisionKindForEvent(t EventType) (DecisionKind, bool) {
	switch t {
	case EventPermissionNeeded:
		return DecisionKindPermission, true
	case EventElicitationNeeded:
		return DecisionKindElicitation, true
	case EventUserInputNeeded:
		return DecisionKindUserInput, true
	default:
		return "", false
	}
}

// DecisionRunID reads the workflow run a tracked decision's payload belongs to, answering
// "" for a payload that is not one of the three or carries no run. The tracker is keyed
// {chat, requestID} — what an ANSWER arrives naming — so a run-scoped clear has to read the
// payload. All three are matched as VALUES, which is how each *_needed event is broadcast.
func DecisionRunID(payload any) string {
	switch p := payload.(type) {
	case PermissionNeededPayload:
		return p.RunID
	case ElicitationNeededPayload:
		return p.RunID
	case UserInputNeededPayload:
		return p.RunID
	default:
		return ""
	}
}

// DecisionNodeID is the workflow node a *_needed payload's ask came from, "" for any other payload or one of no run.
func DecisionNodeID(payload any) string {
	switch p := payload.(type) {
	case PermissionNeededPayload:
		return p.NodeID
	case ElicitationNeededPayload:
		return p.NodeID
	case UserInputNeededPayload:
		return p.NodeID
	default:
		return ""
	}
}

// DecisionSessionID is the ACP session a *_needed payload's ask came from, "" for any other payload or one unnamed.
func DecisionSessionID(payload any) string {
	switch p := payload.(type) {
	case PermissionNeededPayload:
		return p.SessionID
	case ElicitationNeededPayload:
		return p.SessionID
	case UserInputNeededPayload:
		return p.SessionID
	default:
		return ""
	}
}

// DecisionRequestID is the ask id a *_needed payload carries, 0 for any other payload.
func DecisionRequestID(payload any) int64 {
	switch p := payload.(type) {
	case PermissionNeededPayload:
		return int64(p.RequestID)
	case ElicitationNeededPayload:
		return int64(p.RequestID)
	case UserInputNeededPayload:
		return int64(p.RequestID)
	default:
		return 0
	}
}

// ErrorCode identifies an SSE error event class.
type ErrorCode string

// ErrCodeRecoveryFailed and the following constants define the valid ErrorCode values for SSE error events.
const (
	ErrCodeRecoveryFailed    ErrorCode = "recovery_failed"
	ErrCodeBridgeStartFailed ErrorCode = "bridge_start_failed"
	ErrCodePromptFailed      ErrorCode = "prompt_failed"
	ErrCodeAgentNotFound     ErrorCode = "agent_not_found"
	ErrCodeAgentConfigError  ErrorCode = "agent_config_error"
	ErrCodeRateLimit         ErrorCode = "rate_limit"
	ErrCodeSwitchFailed      ErrorCode = "switch_failed"
	ErrCodeCompactionFailed  ErrorCode = "compaction_failed"
	// ErrCodeModeNotApplied means session/set_mode was refused at spawn. The chat's record
	// holds the ACTUAL mode, so this event is the only thing that names the request.
	ErrCodeModeNotApplied ErrorCode = "mode_not_applied"
	// ErrCodeSupervisedNotApplied means the session refused `autopilot: off` at spawn, so the chat
	// runs unsupervised. Unlike mode_not_applied, the record keeps the REQUEST, so the next spawn
	// re-asserts; this event is the only thing naming the refusal.
	ErrCodeSupervisedNotApplied ErrorCode = "supervised_not_applied"
	// ErrCodeMemoryNotLoaded means a Bot's session opened without its memory file loaded; the Bot runs without its
	// notes until its next session opens.
	ErrCodeMemoryNotLoaded ErrorCode = "memory_not_loaded"
	// ErrCodeModelNotServed means an explicitly-picked model is absent from the set this
	// account's session advertises, so it was refused before the wire rather than rejected
	// mid-prompt on every later turn.
	ErrCodeModelNotServed ErrorCode = "model_not_served"
	// ErrCodeAuthTokenUnavailable means the backend rejected the active credential.
	// The client offers sign-in instead of retrying the turn.
	ErrCodeAuthTokenUnavailable ErrorCode = "auth_token_unavailable" //nolint:gosec // G101: an SSE error code, not a credential
	// ErrCodeTangentMergeFailed means a tangent merge stopped after it was accepted: the summary
	// turn did not finish cleanly, or its summary could not be delivered.
	ErrCodeTangentMergeFailed ErrorCode = "tangent_merge_failed"
	// ErrCodeEffortDefaultNotSaved means a reasoning tier the chat took was not saved as its model's kiro-cli
	// default, so new chats keep theirs.
	ErrCodeEffortDefaultNotSaved ErrorCode = "effort_default_not_saved"
	// ErrCodeLocalChildNoTab means a chat this chat's agent started got no tab because every tab slot was taken; it
	// runs all the same and History lists it.
	ErrCodeLocalChildNoTab ErrorCode = "local_child_no_tab"
)

// Values lists ErrorCode's wire members in declaration order.
func (ErrorCode) Values() []string {
	return []string{
		string(ErrCodeRecoveryFailed),
		string(ErrCodeBridgeStartFailed),
		string(ErrCodePromptFailed),
		string(ErrCodeAgentNotFound),
		string(ErrCodeAgentConfigError),
		string(ErrCodeRateLimit),
		string(ErrCodeSwitchFailed),
		string(ErrCodeCompactionFailed),
		string(ErrCodeModeNotApplied),
		string(ErrCodeSupervisedNotApplied),
		string(ErrCodeMemoryNotLoaded),
		string(ErrCodeModelNotServed),
		string(ErrCodeAuthTokenUnavailable),
		string(ErrCodeTangentMergeFailed),
		string(ErrCodeEffortDefaultNotSaved),
		string(ErrCodeLocalChildNoTab),
	}
}

// ErrorPayload is the payload for type="error"; Code lets clients react per-class.
type ErrorPayload struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
	// OpID is the client-minted op_id of the command this failure ends, when it carried one.
	OpID string `json:"op_id,omitempty"`
	// TurnScoped reports that a turn's entry log now carries this failure's text durably, so the
	// reason is already in that turn's card; the turn need not have ended. A property of the EMISSION,
	// not of the Code: the recovery's reopen failure shares ErrCodeRecoveryFailed with
	// the retry turn's abandon and closes no turn, so no per-code answer fits. Absent
	// means NO, the safe direction — report the failure rather than trust an inline row
	// that may not exist.
	TurnScoped bool `json:"turn_scoped,omitempty"`
}

// WorkingLabelPayload is the payload for type="working_label", sent when the agent starts
// or finishes a tool call so the client can show a contextual label.
type WorkingLabelPayload struct {
	Label string `json:"label"`
}

// CodeReferencesPayload is the payload for type="code_references": the licensed-code
// attributions on the in-flight turn. References is the full deduped list, so a later
// notification REPLACES rather than appends. Live only; the durable value is the
// turn_close aggregate's code_references. Chat-scoped: KAS broadcasts one references
// list to every session on the engine, so a step's copy carries the chat's own
// attributions and there is nothing a run-scoped frame could report that this one does
// not.
type CodeReferencesPayload struct {
	Turn       string          `json:"turn"`
	References []CodeReference `json:"references"`
}

// KnowledgeIndexingPhase says which half of an index build a knowledge_indexing
// frame reports.
type KnowledgeIndexingPhase string

// KnowledgeIndexingStarted and KnowledgeIndexingCompleted are the two phases.
const (
	KnowledgeIndexingStarted   KnowledgeIndexingPhase = "started"
	KnowledgeIndexingCompleted KnowledgeIndexingPhase = "completed"
)

// Values lists KnowledgeIndexingPhase's wire members in declaration order.
func (KnowledgeIndexingPhase) Values() []string {
	return []string{string(KnowledgeIndexingStarted), string(KnowledgeIndexingCompleted)}
}

// KnowledgeIndexingStatus is how a completed index build ended.
type KnowledgeIndexingStatus string

// KnowledgeIndexingSuccess and KnowledgeIndexingFailed are KAS's two outcomes.
const (
	KnowledgeIndexingSuccess KnowledgeIndexingStatus = "success"
	KnowledgeIndexingFailed  KnowledgeIndexingStatus = "failed"
)

// Values lists KnowledgeIndexingStatus's wire members in declaration order.
func (KnowledgeIndexingStatus) Values() []string {
	return []string{string(KnowledgeIndexingSuccess), string(KnowledgeIndexingFailed)}
}

// KnowledgeIndexingPayload is the payload for type="knowledge_indexing". FileCount
// rides the started phase; Status the completed one, with ItemCount on success.
type KnowledgeIndexingPayload struct {
	Name      string                  `json:"name"`
	Phase     KnowledgeIndexingPhase  `json:"phase"`
	Status    KnowledgeIndexingStatus `json:"status,omitempty"`
	FileCount wirenum.Int             `json:"file_count,omitempty"`
	ItemCount wirenum.Int             `json:"item_count,omitempty"`
}

// SafetyStatus is the v3 (KAS) Infrastructure-Safety gate state, which evaluates
// infrastructure-as-code tool calls against remotely-formalized safety properties. Typed so
// wiregen emits a TS union.
type SafetyStatus string

// SafetyStatusIdle and the following constants are the v3 (KAS) GateStatus values carried
// on _kiro/safety/statusChanged.
const (
	SafetyStatusIdle        SafetyStatus = "idle"
	SafetyStatusFormalizing SafetyStatus = "formalizing"
	SafetyStatusEvaluating  SafetyStatus = "evaluating"
	SafetyStatusBlocked     SafetyStatus = "blocked"
	SafetyStatusError       SafetyStatus = "error"
)

// Values lists SafetyStatus's wire members in declaration order.
func (SafetyStatus) Values() []string {
	return []string{
		string(SafetyStatusIdle),
		string(SafetyStatusFormalizing),
		string(SafetyStatusEvaluating),
		string(SafetyStatusBlocked),
		string(SafetyStatusError),
	}
}

// SafetyStatusPayload is the payload for type="safety_status", translated from the v3 (KAS)
// _kiro/safety/statusChanged notification and rendered as a transient banner. KAS installs
// the gate when the client declares infrastructureSafety and the infraSafetyMonitor setting or
// experiment is on; the experiment is ramped for individual accounts too. Distinct from
// supervised mode, which is KAS's autopilot gate.
type SafetyStatusPayload struct {
	Status            SafetyStatus `json:"status"`
	Detail            string       `json:"detail,omitempty"`
	ToolID            string       `json:"tool_id,omitempty"`
	BlockedProperties []string     `json:"blocked_properties,omitempty"`
}

// SafetyProperty is one formalized Infrastructure-Safety property. Authored OUT-OF-BAND by
// KAS via a remote MCP tool; there is no client RPC to create, set or toggle one, so marotte
// only ever displays them.
type SafetyProperty struct {
	Description string      `json:"description"`
	Index       wirenum.Int `json:"index,omitempty"`
	Enabled     bool        `json:"enabled,omitempty"`
}

// SafetyPropertiesPayload is the payload for type="safety_properties". Reason is the KAS
// PropertyChangeReason (formalized/toggled/expired). Same gating and authoring caveats as
// SafetyStatusPayload.
type SafetyPropertiesPayload struct {
	Reason     string           `json:"reason,omitempty"`
	Properties []SafetyProperty `json:"properties"`
}

// GovernanceFeatures is the org/account feature-flag set carried by the v3 (KAS)
// _kiro/governance/state notification. Every field is the RESOLVED effective value, so a
// Builder-ID login reads permissive with isEnterprise=false and no disabledReason.
// Infrastructure-Safety is NOT here: it rides a separate isFeatureEnabled channel, so the
// safety banner is gated by KAS's own emission rather than by any field here.
// ContentCollection, PromptLogging and AutonomousAgents are REPORTED only: KAS gates
// nothing on them, so a consumer that needs one enforced must compose it itself.
type GovernanceFeatures struct {
	// MCPEnabled reports whether the MCP subsystem is permitted; false means enterprise
	// governance suppressed MCP entirely, and KAS enforces it.
	MCPEnabled bool `json:"mcp_enabled"`
	// WebToolsEnabled reports whether built-in web tools are permitted; KAS removes them
	// when false.
	WebToolsEnabled bool `json:"web_tools_enabled"`
	// UsageAnalytics reports whether usage analytics collection is enabled; KAS gates its
	// own agent telemetry on it for an enterprise identity.
	UsageAnalytics bool `json:"usage_analytics"`
	// ContentCollection reports the org's content-collection choice; reported only.
	ContentCollection bool `json:"content_collection"`
	// PromptLogging reports the org's prompt-logging choice; reported only.
	PromptLogging bool `json:"prompt_logging"`
	// CodeReferenceTracker governs whether KAS emits _kiro/code_references at all, so the
	// attribution chip is dormant unless this is true.
	CodeReferenceTracker bool `json:"code_reference_tracker"`
	// AutonomousAgents reports the org's autonomous-agents choice; reported only.
	AutonomousAgents bool `json:"autonomous_agents"`
}

// GovernanceStatePayload is the payload for type="governance_state". Governance is
// account-global, so the wire sessionId is dropped and the SSE is broadcast with an empty
// chat id; GET /api/governance serves the cached copy so a fresh page load can read it with
// no chat open. Clients MUST gate affordances only when Known is true — the all-false zero
// value otherwise reads as "everything disabled" when the policy is simply unobserved.
type GovernanceStatePayload struct {
	// Locks is the settings an administrator pins, keyed by the Lock* constants. A
	// locked control renders read-only with the lock's value, and the server sends that
	// value whatever the stored setting says. Absent means nothing is locked.
	Locks map[string]GovernanceLock `json:"locks,omitempty"`
	// MCPRegistry is present only while the organization restricts MCP to its registry.
	MCPRegistry *GovernanceMCPRegistry `json:"mcp_registry,omitempty"`
	// Gateway is present only while the organization routes AI requests through its own gateway.
	Gateway *GovernanceGateway `json:"gateway,omitempty"`
	// DisabledReason is KAS's token for why governance turned a feature off
	// (admin_disabled, api_failure, no_endpoint), worded by the client; empty on a
	// normal account.
	DisabledReason string `json:"disabled_reason,omitempty"`
	// SandboxBlock is set while KAS requires its command sandbox and reports it unavailable, so it refuses every
	// command and stdio MCP server: SandboxBlockOrganization or SandboxBlockUnreadable. Empty otherwise.
	SandboxBlock string `json:"sandbox_block,omitempty"`
	// Features is the resolved effective feature-flag set.
	Features GovernanceFeatures `json:"features"`
	// Known is true once the real policy has been observed. Clients MUST only gate
	// affordances when it is true: the all-false zero value means "not yet known".
	Known bool `json:"known"`
	// IsEnterprise reports whether this is an enterprise/managed account.
	IsEnterprise bool `json:"is_enterprise,omitempty"`
	// AdminRestricted reports that the machine's administrator file holds at least one
	// rule, so some tools ask or are refused whatever the security profile allows.
	AdminRestricted bool `json:"admin_restricted,omitempty"`
}

// Lock keys. A key names the marotte or kiro-cli setting the lock pins, or, for a
// capability with no setting of its own, the capability.
const (
	LockContentCollection = "content_collection_enabled"
	LockTelemetry         = "telemetry.enabled"
	LockWorkflows         = "workflows_enabled"
	LockWebTools          = "web_tools"
	LockPowers            = "powers"
	LockMCP               = "mcp"
)

// Sandbox blocks: the organization requires the sandbox, or kiro-cli requires it because it cannot read the
// organization's settings.
const (
	SandboxBlockOrganization = "organization"
	SandboxBlockUnreadable   = "unreadable"
)

// Lock sources: the organization's account profile, the machine administrator's managed-settings rules, or a
// kiro-cli variable in marotte's environment.
const (
	LockSourceOrganization  = "organization"
	LockSourceAdministrator = "administrator"
	LockSourceEnvironment   = "environment"
)

// GovernanceLock is one setting someone other than the user pins.
type GovernanceLock struct {
	// Source is LockSourceOrganization, LockSourceAdministrator or LockSourceEnvironment.
	Source string `json:"source"`
	// Reason is the sentence the locked control shows.
	Reason string `json:"reason"`
	// Value is the value the lock requires.
	Value bool `json:"value"`
}

// GovernanceMCPRegistry is the organization's MCP registry, from the registry fields of
// _kiro/mcp/status. In registry mode KAS runs only the catalog servers a `{"type":
// "registry"}` entry enables and drops every other configured server.
type GovernanceMCPRegistry struct {
	// Servers is the organization's catalog.
	Servers []GovernanceRegistryServer `json:"servers"`
	// Filtered names configured servers the registry mode drops.
	Filtered []string `json:"filtered"`
	// Unresolved names registry entries the catalog does not carry.
	Unresolved []string `json:"unresolved"`
}

// GovernanceGateway is the organization's AI gateway and whether kiro-cli holds a key for it. The key itself never
// leaves kiro-cli.
type GovernanceGateway struct {
	// State is GatewayStateGrace (a key is optional until EnforcedDate) or GatewayStateEnforced.
	State string `json:"state"`
	URL   string `json:"url"`
	// EnforcedDate is when a grace gateway becomes enforced, as kiro-cli sends it; empty when not announced.
	EnforcedDate string `json:"enforced_date,omitempty"`
	// KeyUpdatedBy is "user" or "admin"; empty with KeyStored false.
	KeyUpdatedBy string `json:"key_updated_by,omitempty"`
	KeyUpdatedAt string `json:"key_updated_at,omitempty"`
	KeyStored    bool   `json:"key_stored"`
}

// Gateway states KAS sends besides "disabled", which decodes to no gateway.
const (
	GatewayStateGrace    = "grace"
	GatewayStateEnforced = "enforced"
)

// GovernanceRegistryServer is one server in the organization's MCP catalog.
type GovernanceRegistryServer struct {
	Name        string `json:"name"`
	Version     string `json:"version,omitempty"`
	Description string `json:"description,omitempty"`
	Enabled     bool   `json:"enabled"`
}

// OpenExternalURLPayload is the payload for type="open_external_url". Browsers popup-block a
// window.open() not driven by a user gesture, so the client surfaces a banner link rather
// than auto-opening. Only http/https URLs are broadcast. ExpiresAt is when KAS stops waiting for
// the callback; a replayed event carries the original time, so the client shows only what is left.
// Server is the MCP server KAS named, and FlowID the mid-session re-auth that mcp_sign_in_closed
// ends; either is absent when KAS named none. IdentityProvider marks the organization's own sign-in
// page, named IdentityProviderName when kiro-cli has reported the provider; it ends when
// mcp_identity_provider leaves signing-in.
type OpenExternalURLPayload struct {
	ExpiresAt            time.Time `json:"expires_at"`
	URL                  string    `json:"url"`
	Server               string    `json:"server,omitempty"`
	FlowID               string    `json:"flow_id,omitempty"`
	IdentityProviderName string    `json:"identity_provider_name,omitempty"`
	IdentityProvider     bool      `json:"identity_provider,omitempty"`
}

// MCPIdentityProviderPayload is the organization sign-in's status, the payload for type="mcp_identity_provider"
// and GET /api/mcp/identity-provider's status. Known is false until kiro-cli reports after the engine started;
// a nil Status while Known means kiro-cli has no provider. SigningIn is a Sign in the user started, its consent
// page OAuthURL once kiro-cli opened it and Relayed once its callback was pasted; SignInError is why kiro-cli
// ended the last one without signing in.
type MCPIdentityProviderPayload struct {
	Status      *MCPIdentityProviderStatus `json:"status,omitempty"`
	OAuthURL    string                     `json:"oauth_url,omitempty"`
	SignInError string                     `json:"sign_in_error,omitempty"`
	Known       bool                       `json:"known"`
	SigningIn   bool                       `json:"signing_in,omitempty"`
	Relayed     bool                       `json:"relayed,omitempty"`
}

// MCPSignInClosedPayload is the payload for type="mcp_sign_in_closed": KAS ended the mid-session
// re-auth FlowID names (_kiro/mcp/oauthCompleted), whose open_external_url banner closes. Success
// false means it got no token, and the server's next tool call asks again.
type MCPSignInClosedPayload struct {
	Server  string `json:"server"`
	FlowID  string `json:"flow_id"`
	Success bool   `json:"success"`
}

// RPC error code constants for typed dispatch in retry logic.
const (
	// RPCCodeParseError is the JSON-RPC 2.0 "Parse error" code (-32700).
	RPCCodeParseError = -32700
	// RPCCodeInternal is the JSON-RPC 2.0 "Internal error" code (-32603).
	RPCCodeInternal = -32603
	// RPCCodeMethodNotFound is the JSON-RPC 2.0 "Method not found" code (-32601). KAS
	// answers its own unknown ext-methods with -32603 and switches on nothing, so either
	// settles its promise — but -32603 means "I broke", and labelling a deliberate refusal
	// as an internal fault makes marotte's logs lie about which side has the problem.
	RPCCodeMethodNotFound = -32601
	// RPCCodeSessionBusy is KAS's SessionBusyError: a prompt or a close is already in flight
	// on the session.
	RPCCodeSessionBusy = -32002
	// RPCCodeBridgeExited marks the engine-exited reply marotte hands its own pending calls. It
	// sits outside the JSON-RPC reserved range (-32768 to -32000), so no KAS code can equal it;
	// classify by errors.Is(err, ErrBridgeExited), since callers never see this reply.
	RPCCodeBridgeExited = -33000
)

// TerminalOutputPayload is the payload for type="terminal_output". Data is PLAIN text with
// escape sequences parsed off server-side, so the browser never builds HTML out of
// agent-controlled bytes; Spans style ranges of it. Offset is where this chunk begins in the
// terminal's accumulated output, in the UTF-16 code units the spans use — and the spans carry
// ABSOLUTE offsets, so a client painting one chunk must subtract this base.
type TerminalOutputPayload struct {
	TerminalID string      `json:"terminal_id"`
	Data       string      `json:"data"`
	Spans      []TextSpan  `json:"spans,omitempty"`
	Offset     wirenum.Int `json:"offset"`
}

// TerminalExitedPayload is the payload for type="terminal_exited". A signal-killed process
// carries Signal with ExitCode omitted; a normal exit carries ExitCode (>=0) with Signal
// empty. Mirrors KAS's zTerminalExitStatus, so a signal death never reports exit_code:-1.
type TerminalExitedPayload struct {
	ExitCode   *wirenum.Int `json:"exit_code,omitempty"`
	TerminalID string       `json:"terminal_id"`
	Signal     string       `json:"signal,omitempty"`
}

// TerminalCreatedPayload is the payload for type="terminal_created". It names the command by its program's base
// name, or "unnamed" when that name is not plain, and argument count, never the line, which can carry a credential.
type TerminalCreatedPayload struct {
	TerminalID string      `json:"terminal_id"`
	Program    string      `json:"program"`
	ArgCount   wirenum.Int `json:"arg_count"`
}

// ModeChangedPayload is the payload for type="mode_changed".
type ModeChangedPayload struct {
	ModeID string `json:"mode_id"`
}

// TurnIdlePayload is the payload for type="turn_idle"; the envelope's chat id names the chat. LiveRev is the
// revision of the transition that left the chat idle.
type TurnIdlePayload struct {
	LiveRev LiveRev `json:"live_rev"`
}

// ChatDeletedPayload is the payload for type="chat_deleted".
type ChatDeletedPayload struct {
	ID string `json:"id"`
}

// DraftChangedPayload is the payload for type="draft_changed": the composer state one chat
// now holds, sent so an idle device converges on a draft it is not typing. Both halves travel
// on every frame and BOTH writers fill both, because the event describes the COMPOSER rather
// than the field that moved. The set_draft reply carries only a byte count, which is not a
// contradiction: that goes back to the device that already has the words.
type DraftChangedPayload struct {
	Text string `json:"text"`
	// Taken is the draft a resend took from the composer: a device whose draft is still exactly it clears it, the
	// chat it is typing in included, where a plain frame is ignored.
	Taken string `json:"taken,omitempty"`
	// Source is the MCP App server whose suggestion Text is; absent for the reader's own words.
	Source      string   `json:"source,omitempty"`
	Attachments []string `json:"attachments,omitempty"`
}

// CompactionStartedPayload is the payload for type="compaction_started".
type CompactionStartedPayload struct{}

// ChatStatusPayload is the payload for type="chat_status": the agent's self-declared activity,
// off the KAS focus_update channel. Status is in_progress | waiting_on_user | completed | idle.
// Ephemeral by design, so a restart or reconnect gap resets tabs to neutral instead of
// replaying a stale "in_progress".
type ChatStatusPayload struct {
	Status      string `json:"status,omitempty"`
	Description string `json:"description,omitempty"`
	// TurnScoped marks a status the engine's activity tracker stated during a live turn
	// (`activity.turnActive`), its only source. Server-side only.
	TurnScoped bool `json:"-"`
}

// ChatStatusWaitingOnUser is the one Status value the server branches on, as KAS's
// focus_update channel spells it: the only status whose meaning can OUTLIVE its turn, when it
// is not TurnScoped, so the only one the connect-time replay retains. Every other value
// travels through opaque.
const ChatStatusWaitingOnUser = "waiting_on_user"

// PendingSnapshotPayload is the payload for type="pending_snapshot": every
// pending item across every chat, each a complete ServerEvent envelope of one
// of the five kinds (permission_needed, elicitation_needed, user_input_needed,
// steer_queued, and one run_asks per run marotte answers for). Raw so the client can
// re-dispatch each through the decoder it already has for that type; the
// stamp rides the snapshot's own envelope, never an item.
type PendingSnapshotPayload struct {
	Items []json.RawMessage `json:"items"`
}

// StatusSnapshotPayload is the payload for type="status_snapshot": every
// retained waiting_on_user row for a chat that is not busy.
type StatusSnapshotPayload struct {
	Rows []StatusRow `json:"rows"`
}

// StatusRow is one chat's retained status inside a StatusSnapshotPayload.
type StatusRow struct {
	ChatID      ChatID `json:"chat_id"`
	Status      string `json:"status"`
	Description string `json:"description,omitempty"`
}

// SubjectChangedPayload is the payload for type="subject_changed". Empty: the
// stamp travels on the envelope, and the event is the whole instruction.
type SubjectChangedPayload struct{}

// MCPConfigChangedPayload is the payload for type="mcp_config_changed".
type MCPConfigChangedPayload struct{}

// MCPPoolChangedPayload is the payload for type="mcp_pool_changed".
type MCPPoolChangedPayload struct{}

// ForgesChangedPayload is the payload for type="forges_changed".
// Sent after a forge is connected, disconnected, or re-probed.
type ForgesChangedPayload struct{}

// SSHHostsChangedPayload is the payload for type="ssh_hosts_changed", workspace-global and empty: a key or host
// changed in Settings → Integrations → SSH hosts, so the list refetches.
type SSHHostsChangedPayload struct{}

// HooksChangedPayload is the payload for type="hooks_changed", workspace-global and empty.
// The client refetches GET /api/hooks on receipt.
type HooksChangedPayload struct{}

// KiroDocsChangedPayload is the payload for type="kiro_docs_changed", workspace-global and
// empty. The client refetches GET /api/workspace/kiro-docs on receipt.
type KiroDocsChangedPayload struct{}

// PowersChangedPayload is the payload for type="powers_changed", workspace-global
// and empty: the installed Powers moved, so the Powers tab refetches.
type PowersChangedPayload struct{}

// MemoriesChangedPayload is the payload for type="memories_changed", workspace-global and empty: the memory store
// changed (KAS's _kiro/memory/changed, or a marotte write answered), so the Memories list refetches.
type MemoriesChangedPayload struct{}

// CodeReviewChangedPayload is the payload for type="code_review_changed": KAS's _kiro/codeReview/changed, its session
// mapped to the chat holding it (empty when no chat does).
type CodeReviewChangedPayload struct {
	ChatID   ChatID `json:"chat_id"`
	ReviewID string `json:"review_id"`
	Status   string `json:"status"`
}

// SubagentLogPayload is the payload for type="subagent_log": the child session whose log moved.
type SubagentLogPayload struct {
	Session string `json:"session"`
}

// MemorySyncChangedPayload is the payload for type="memory_sync_changed", workspace-global and empty: KAS's memory
// sync state or the cloudMemory choice moved, so the Memories tab's Cloud sync section refetches.
type MemorySyncChangedPayload struct{}

// KnowledgeChangedPayload is the payload for type="knowledge_changed", workspace-global and empty: a knowledge
// base change answered, so the Knowledge list refetches.
type KnowledgeChangedPayload struct{}

// RecipesChangedPayload is the payload for type="recipes_changed", workspace-global and
// empty. The client refetches GET /api/recipes on receipt.
type RecipesChangedPayload struct{}

// ConfigStandingChangedPayload is the payload for type="config_standing_changed": a refetch signal for
// GET /api/config/standing.
type ConfigStandingChangedPayload struct{}

// ToolJobChangedPayload is the payload for type="tool_job_changed", workspace-global, on
// every job state transition. The job carries no output tail; output streams via
// tool_job_output.
type ToolJobChangedPayload struct {
	Job ToolJob `json:"job"`
}

// ToolJobOutputPayload is the payload for type="tool_job_output": a coalesced batch of
// output lines from the running tool job.
type ToolJobOutputPayload struct {
	JobID string   `json:"job_id"`
	Lines []string `json:"lines"`
}

// SettingsUpdatedPayload is the payload for type="settings_updated": config.json's version
// (EffectiveSettings.SettingsEpoch and SettingsRevision) once the change it announces is stored.
// settings.Update's events leave in version order; settings.Announce reports the version stored
// now, which a config.json restored from outside can lower, so a client refuses a lower one.
type SettingsUpdatedPayload struct {
	SettingsEpoch    wirenum.Counter `json:"settings_epoch"`
	SettingsRevision wirenum.Counter `json:"settings_revision"`
}

// TangentMergedPayload is the payload for type="tangent_merged": the summary reached
// ParentChatID as a prompt or a queued follow-up. OpID echoes the merge_tangent command's.
type TangentMergedPayload struct {
	ParentChatID string `json:"parent_chat_id"`
	OpID         string `json:"op_id,omitempty"`
}

// AppCallStatePayload is the payload for type="app_call_state": one call of the view mounted on the card
// (Turn, ToolCallID) is asking, running or ended with Status.
type AppCallStatePayload struct {
	Turn       string        `json:"turn"`
	ToolCallID string        `json:"tool_call_id"`
	CallID     string        `json:"call_id"`
	Tool       string        `json:"tool"`
	Status     AppCallStatus `json:"status"`
}

// SteerQueuedPayload is the payload for type="steer_queued": a mid-turn steer reached KAS's
// per-session buffer and is waiting for the next node boundary. Text travels even though the
// sender has it, because the chip row is a projection of server state and must be
// reconstructible from the events alone — for every other device and for the sender after a
// reconnect.
type SteerQueuedPayload struct {
	// Caller is set on a row an API caller sent (on a batch, only when every row has a recorded caller: SharedCaller).
	Caller  *Caller `json:"caller,omitempty"`
	SteerID string  `json:"steer_id"`
	Text    string  `json:"text"`
	// Origin is whose words these are, resolved server-side. NO omitempty: an absent field
	// lets the client invent a fallback, and the one it would pick is wrong for a
	// workflow's report.
	Origin SteerOrigin `json:"origin"`
	// State is the row's dock state; a batch frame is always queued.
	State SteerRowState `json:"state"`
	// WorkflowID and NodePath are set on a RUN STEP's row (its frame carries no chat id): the run
	// tab's dock for that step holds it.
	WorkflowID string `json:"workflow_id,omitempty"`
	NodePath   string `json:"node_path,omitempty"`
	// Replaces is set on a BATCH frame: SteerID is an id KAS holds several rows (or one
	// re-sent row) under, and these are the rows' keys. A batch frame adds no row, so
	// a resubmit repaints nothing; a ROW frame (SteerID is the row's key) leaves it empty.
	Replaces []string `json:"replaces,omitempty"`
	// Parts are a batch read's rows, each one's message id, words and typed record, for its read entry
	// (EntrySteer.Parts). Server-only.
	Parts []PromptPart `json:"-"`
	// AwaitsPrompt is set on an unsent row that no clean turn close sends as a prompt of its own: a
	// prompt that has opened carries it into its turn, or KAS may re-inject it after a load.
	AwaitsPrompt bool `json:"awaits_prompt,omitempty"`
	// Typed is set when every row the frame carries was recorded as typed (QueuedPrompt.Typed).
	Typed bool `json:"typed,omitempty"`
}

// SteerRowState is a dock row's state as the dock draws it. Every row that is or may
// be in KAS reads queued, or delivering while a turn end's continuation may read it, so a row moving
// between the server's finer states repaints nothing.
type SteerRowState string

const (
	// SteerRowQueued is a row waiting to be read.
	SteerRowQueued SteerRowState = "queued"
	// SteerRowDelivering is a row KAS holds while a turn end is unsettled: KAS's
	// continuation of that turn reads it, or its boundary drops it and the chat's next
	// prompt carries it. A delete now would clear the buffer under that read, so the
	// server refuses one.
	SteerRowDelivering SteerRowState = "delivering"
	// SteerRowUnsent is an unread row the server holds with no turn to deliver it to:
	// its session ended, its buffer was cleared with no turn running, or a turn-end resend
	// failed. The chat's next prompt carries it; a server restart discards it.
	SteerRowUnsent SteerRowState = "unsent"
	// SteerRowRemoved retires a row that leaves with no steer entry to leave on.
	SteerRowRemoved SteerRowState = "removed"
)

// Values lists SteerRowState's wire members in declaration order.
func (SteerRowState) Values() []string {
	return []string{
		string(SteerRowQueued),
		string(SteerRowDelivering),
		string(SteerRowUnsent),
		string(SteerRowRemoved),
	}
}

// AgentNoticePayload is the payload for type="agent_notice": a progress notice a workflow step
// or subagent reported into the session that launched it. KAS decides this by sniffing the text
// for a `[notification/<severity>]` prefix and delivers it through the steering buffer, and
// marotte refuses a user's text in that shape, so a notice here is never the user's words. Severity
// (info/success/warning/error) is why this is its own event rather than a field on a steer: a
// consumer never has to decide whose voice a message is in. There is no id — a notice has no
// later state to address.
type AgentNoticePayload struct {
	Severity string `json:"severity"`
	Text     string `json:"text"`
}

// NoticeLevel is a system notice's level; the client colours its toast by it.
type NoticeLevel string

// The three levels KAS sends; any other value is folded to NoticeInfo at the door.
const (
	NoticeInfo    NoticeLevel = "info"
	NoticeWarning NoticeLevel = "warning"
	NoticeError   NoticeLevel = "error"
)

// Values lists NoticeLevel's wire members in declaration order.
func (NoticeLevel) Values() []string {
	return []string{string(NoticeInfo), string(NoticeWarning), string(NoticeError)}
}

// SystemNoticePayload is the payload for type="system_notice". The frame names no
// session, so the chat id is the lane that received it: a chat's, a run's
// (`run:<id>`), or empty for the engine's own lane. Live only, never persisted.
// ChatName is the chat's name when the notice was raised, so a client whose row is
// gone or renamed still names it; empty for a run, the engine lane, or no record.
type SystemNoticePayload struct {
	Level    NoticeLevel `json:"level"`
	Message  string      `json:"message"`
	ChatName string      `json:"chat_name,omitempty"`
}

// TabsChangedPayload is the payload for type="tabs_changed": ONE committed mutation of the
// open-tab set, workspace-global, so the chat id is empty. REMOVAL IS STATED, never inferred:
// absence from Order never means closure, and a client holding a tab the order does not name
// keeps its position and sorts last.
type TabsChangedPayload struct {
	// Changed is the one tab this mutation added or altered, absent on a close and a
	// reorder. A pointer because "no tab changed" and "a zero-valued tab changed" are
	// different facts the client branches on.
	Changed *TabSubject `json:"changed,omitempty"`
	// Recent is the whole Recently closed list when this mutation changed it; absent means
	// unchanged, which is a different fact from an emptied list.
	Recent *RecentList `json:"recent,omitempty"`
	// OpID is the client-minted correlation id echoed back so a caller can match the frame
	// to its own dispatch; empty for a mutation no client asked for. Distinct from
	// Idempotency-Key: this has no TTL, no cache and no 409 branch.
	OpID string `json:"op_id,omitempty"`
	// RemovedIDs names every tab this mutation closed, per id. Closing a parent with
	// children is one mutation, so this is where the children arrive.
	RemovedIDs []string `json:"removed_ids,omitempty"`
	// Order is the EXPANDED list, children included, so a client never derives a position
	// from a delta.
	Order []string `json:"order,omitempty"`
	// Version is the client's only watermark, with three exhaustive rules: at or below local
	// is ignored, exactly one past applies, more than one past means re-list. ONLY AN EVENT
	// MAY ADVANCE IT — adopting a response's v+2 would make another device's in-flight v+1
	// read as stale, so no gap could ever be detected.
	Version wirenum.Counter `json:"version"`
}

// SpecChangedPayload is the payload for type="spec_changed": the workspace-relative spec
// directory whose files changed. Workspace-global, so the chat id is empty.
type SpecChangedPayload struct {
	Dir string `json:"dir"`
}

// FilesChangedPayload is the payload for type="files_changed": the absolute folders whose entries changed.
type FilesChangedPayload struct {
	Dirs []string `json:"dirs"`
}

// SpecApprovedPayload is the payload for type="spec_approved": the
// workspace-relative spec directory whose approval record moved. Pure
// invalidation — it carries neither the phase nor the hash, because the client
// refetches the spec rather than patching a badge from an event.
// Workspace-global, so the chat id is empty.
type SpecApprovedPayload struct {
	Dir string `json:"dir"`
}
