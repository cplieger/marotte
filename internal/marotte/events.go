package marotte

// SSE (/api/events) envelope, event-type constants and working labels; payload structs live in
// events_payloads.go, dispatch in agent/sse.go.

// EventType identifies the kind of SSE event broadcast to clients.
// Using a typed string instead of bare literals makes typos a compile
// error and the full event vocabulary discoverable via IDE completion.
type EventType string

// ServerEvent is the server→client event envelope: {type, chat_id, payload}.
// Payload is the event-specific JSON object; handlers type-assert based on Type.
// Construct it through NewEvent, which keeps the payload typed at the emit site.
type ServerEvent struct {
	Payload any `json:"payload,omitempty"`
	// Subject is the version stamp of the projection this frame COMPLETES, set by
	// the writer inside the critical section that minted it. Nil on a frame that
	// completes no certified projection; the client's version map ignores those.
	Subject *SubjectStamp `json:"subject,omitempty"`
	Type    EventType     `json:"type"`
	ChatID  ChatID        `json:"chat_id,omitempty"`
	// Topic is the hub topic the frame publishes on, never on the wire: "" reaches every
	// connection, RunTopic(id) only a connection scoped to that run or to everything.
	Topic string `json:"-"`
}

// RunTopic is the hub topic of one run's log frames, the one Go spelling of "run:<workflowID>".
func RunTopic(workflowID string) string {
	return "run:" + workflowID
}

// SubjectStamp names one digest subject at one version. Kind and Ref spell the
// subject the way internal/subject does; Version is opaque decimal, compared by
// equality, except a subject a client mirror holds (`runs`, `mcp_status`), which
// is minted by subject.Versions.BumpCounter so its versions strictly increase
// within an epoch and the mirror orders them as numbers. Epoch is filled by REST
// responses alone, so a response issued under a previous hub epoch is refused by
// the client.
type SubjectStamp struct {
	Kind    string `json:"kind"`
	Ref     string `json:"ref"`
	Version string `json:"version"`
	Epoch   string `json:"epoch,omitempty"`
}

// NewSubjectStamp builds the stamp a frame carries, or nil when version is
// empty: a mutation that moved no counter certifies nothing, and a frame with no
// Subject leaves the client's map untouched.
func NewSubjectStamp(kind, ref, version string) *SubjectStamp {
	if version == "" {
		return nil
	}
	return &SubjectStamp{Kind: kind, Ref: ref, Version: version}
}

// NewEvent constructs a ServerEvent with a typed payload, providing
// compile-time type safety at the construction site.
func NewEvent[T any](t EventType, chatID ChatID, payload T) ServerEvent {
	return ServerEvent{Type: t, ChatID: chatID, Payload: payload}
}

// StopReason identifies why a turn ended. The underlying string is
// the wire value sent over SSE; typed constants prevent typos at
// construction sites.
type StopReason string

// StopReasonEndTurn and the following constants define the valid StopReason values for turn termination.
const (
	StopReasonEndTurn     StopReason = "end_turn"
	StopReasonCancelled   StopReason = "cancelled"
	StopReasonInterrupted StopReason = "interrupted"
	// StopReasonRefusal is kiro-cli 2.13+'s core ACP stop reason for a model
	// refusal (content_filtered): the refusal explanation streamed as the last
	// assistant chunk, tagged with _meta.kiro.refusal (marotte.RefusalInfo).
	StopReasonRefusal StopReason = "refusal"
	// StopReasonUnknown is a turn whose end marotte had to infer. Its one producer
	// is a wire turn_start arriving with the previous turn still open: that turn's
	// own end never came, so nothing on the wire says why it stopped.
	StopReasonUnknown StopReason = "unknown"
	// StopReasonError is KAS's own value for a turn the backend failed, and it is
	// one of the two reasons this enum is OPEN: ACP spec v1's union is closed at
	// five values and KAS exceeds it.
	StopReasonError StopReason = "error"
	// StopReasonContentFiltered is the raw spelling of a refusal. It reaches the
	// same outcome as StopReasonRefusal; both are the model declining rather than
	// anything malfunctioning.
	StopReasonContentFiltered StopReason = "content_filtered"
	// StopReasonMaxTokens is a turn stopped at the output bound. The work that was
	// allowed COMPLETED, and the answer is cut off, which TurnConclusion.Truncated carries.
	StopReasonMaxTokens StopReason = "max_tokens"
	// StopReasonMaxTurnRequests is a turn KAS's iteration limit ended on a path that marks the
	// execution (resolveTurnStopReason, kiro-cli 3.1.0); the other limit paths end on tool_use.
	StopReasonMaxTurnRequests StopReason = "max_turn_requests"
	// StopReasonToolUse is the model's last stop on a turn KAS ended while the model was asking
	// for a tool: at the per-turn model-call limit, or, since kiro-cli 2.32.0, after a tool that
	// ends the turn (update_workflow's handoff). Only KAS's node record tells a workflow step's
	// two cases apart.
	StopReasonToolUse StopReason = "tool_use"
	// StopReasonUnterminated is marotte's OWN value, never KAS's: the store-open closer and the
	// merge's synthesized closer stamp it on a turn nobody closed. An enum member, not a literal,
	// because the generated client decoder rejects a stop reason outside this union.
	StopReasonUnterminated StopReason = "unterminated"
)

// Values lists StopReason's wire members in declaration order.
func (StopReason) Values() []string {
	return []string{
		string(StopReasonEndTurn),
		string(StopReasonCancelled),
		string(StopReasonInterrupted),
		string(StopReasonRefusal),
		string(StopReasonUnknown),
		string(StopReasonError),
		string(StopReasonContentFiltered),
		string(StopReasonMaxTokens),
		string(StopReasonMaxTurnRequests),
		string(StopReasonToolUse),
		string(StopReasonUnterminated),
	}
}

// SSE event type constants. Using these instead of bare string literals
// makes typos a compile error and the full event vocabulary discoverable.
const (
	EventChatCreated       EventType = "chat_created"
	EventChatUpdated       EventType = "chat_updated"
	EventChatDeleted       EventType = "chat_deleted"
	EventChatStatus        EventType = "chat_status"
	EventCodeReferences    EventType = "code_references"
	EventCompactionStarted EventType = "compaction_started"
	EventConnected         EventType = "connected"
	// EventDecisionSettled retires an ask on every surface that did NOT answer it: the *_needed
	// events reach every tab and a watching run tab, only the first answer is accepted, and it
	// carries attribution so a collapsing card does not read as a lost click.
	EventDecisionSettled EventType = "decision_settled"
	// EventDraftChanged carries a chat's parked composer state after set_draft or set_attachments,
	// so a device not typing in that chat converges. Its own event, not a header field: it fires
	// on a 600ms debounce, and chat_updated is re-rendered by every client.
	EventDraftChanged      EventType = "draft_changed"
	EventError             EventType = "error"
	EventElicitationNeeded EventType = "elicitation_needed"
	EventUserInputNeeded   EventType = "user_input_needed"
	EventMCPConfigChanged  EventType = "mcp_config_changed"
	// EventMCPPoolChanged is an empty refetch signal for GET /api/mcp/pool: a
	// session's pool was replaced or dropped.
	EventMCPPoolChanged  EventType = "mcp_pool_changed"
	EventMCPPrewarm      EventType = "mcp_prewarm"
	EventMCPSignInClosed EventType = "mcp_sign_in_closed"
	// EventMCPStatus is one row change of GET /api/mcp/status, stamped with the
	// `mcp_status` version.
	EventMCPStatus EventType = "mcp_status"
	// EventMCPIdentityProvider is the organization sign-in's new status, stamped with the
	// `mcp_identity_provider` version.
	EventMCPIdentityProvider EventType = "mcp_identity_provider"
	EventModeChanged         EventType = "mode_changed"
	EventOpenExternalURL     EventType = "open_external_url"
	// EventPermissionNeeded carries a turn's verdict as well as an individual
	// tool ask. There are no pending_change_* or pending_trust_* events:
	// staged writes are KAS's.
	EventPermissionNeeded   EventType = "permission_needed"
	EventPermissionsChanged EventType = "permissions_changed"
	// EventNotification is the in-page twin of a Web Push, shown only by the pages
	// its show_in names.
	EventNotification EventType = "notification"
	// EventPendingSnapshot is the whole pending set (permissions, run asks,
	// steers, across every chat) as ONE frame on a v3 connect, stamped with the
	// `pending` version. Possibly empty: an empty set is what clears a row that
	// was resolved elsewhere while the client was away.
	EventPendingSnapshot EventType = "pending_snapshot"
	EventPolicyError     EventType = "policy_error"
	// EventRunStarted and the two below are the workflow-run lifecycle. Three,
	// not six — see domain_workflow.go for what the other three would have been
	// and why none of them can exist. All ride the launching chat's topic.
	EventRunStarted  EventType = "run_started"
	EventRunProgress EventType = "run_progress"
	EventRunFinished EventType = "run_finished"
	// EventLiveRun is one row change of the live-runs inventory, stamped with the `runs`
	// version the lease store minted for it. Workspace-wide: no chat id.
	EventLiveRun EventType = "live_run"
	// EventRunAsks is one run's steps waiting on a person, replaced whole (RunAsksPayload).
	EventRunAsks EventType = "run_asks"
	// EventRunRev is a run read's new revision (RunRevPayload).
	EventRunRev          EventType = "run_rev"
	EventForgesChanged   EventType = "forges_changed"
	EventSSHHostsChanged EventType = "ssh_hosts_changed"
	EventGovernanceState EventType = "governance_state"
	EventHooksChanged    EventType = "hooks_changed"
	// EventSlashCommandsChanged and EventSteeringIssuesChanged are empty refetch
	// signals for GET /api/slash-commands and GET /api/steering/issues.
	EventSlashCommandsChanged  EventType = "slash_commands_changed"
	EventSteeringIssuesChanged EventType = "steering_issues_changed"
	EventKiroDocsChanged       EventType = "kiro_docs_changed"
	EventSafetyStatus          EventType = "safety_status"
	EventSafetyProperties      EventType = "safety_properties"
	// EventKnowledgeIndexing reports a custom agent's own knowledge base being
	// indexed, chat-scoped. The Settings list never shows these bases.
	EventKnowledgeIndexing EventType = "knowledge_indexing"
	// EventCodeIndexStatus is one workspace root's code-index status (GET /api/code-index's row).
	EventCodeIndexStatus EventType = "code_index_status"
	// EventEnvironmentsChanged carries the whole EnvironmentsView on each accepted _kiro/environment/changed.
	EventEnvironmentsChanged EventType = "environments_changed"
	// EventSubagentLog says a sub-agent session's log under the chat moved (SubagentLogPayload); its page refetches.
	EventSubagentLog EventType = "subagent_log"
	// EventJobUpdate is one background job's state change (GET /api/jobs's row), chat-scoped: the row's chat is the
	// event's ChatID.
	EventJobUpdate EventType = "job_update"
	// EventRecipesChanged is an empty refetch signal for GET /api/recipes.
	EventRecipesChanged EventType = "recipes_changed"
	// EventPowersChanged is an empty refetch signal for GET /api/powers.
	EventPowersChanged EventType = "powers_changed"
	// EventCodeReviewChanged is one review's status move (CodeReviewChangedPayload), workspace-wide so the reviews
	// list and the chat's review card refetch.
	EventCodeReviewChanged EventType = "code_review_changed"
	// EventMemoriesChanged, EventMemorySyncChanged and EventKnowledgeChanged are empty refetch signals for
	// GET /api/memory, GET /api/memory/sync and GET /api/knowledge.
	EventMemoriesChanged   EventType = "memories_changed"
	EventMemorySyncChanged EventType = "memory_sync_changed"
	EventKnowledgeChanged  EventType = "knowledge_changed"
	EventSettingsUpdated   EventType = "settings_updated"
	// EventEngineStatus carries EngineStatus on every engine state change, and on every pending or busy change while a
	// restart is pending.
	EventEngineStatus EventType = "engine_status"
	// EventSignInHealth carries SignInHealth on every move of the Kiro sign-in's state. Workspace-wide.
	EventSignInHealth EventType = "signin_health"
	// EventKiroNotices carries KiroNoticesPayload, the whole current list of Kiro service notices, on every change.
	// Workspace-wide.
	EventKiroNotices EventType = "kiro_notices"
	// EventConfigStandingChanged is an empty refetch signal for GET /api/config/standing.
	EventConfigStandingChanged EventType = "config_standing_changed"
	// EventStatusSnapshot is every retained waiting_on_user row as ONE frame on a
	// v3 connect, stamped with the `status` version; the per-row chat_status
	// replay is the legacy-connect form. Possibly empty, for pending_snapshot's
	// reason.
	EventStatusSnapshot EventType = "status_snapshot"
	// EventSubjectChanged is a fetch instruction and nothing else: the frame that
	// should have carried this stamp was too large for the hub, so the client
	// refetches the subject through its action and observes on commit. The
	// payload is empty; the stamp rides the envelope's Subject.
	EventSubjectChanged EventType = "subject_changed"
	// EventForgeInventory carries one forge connection's pull-request inventory
	// entry each time a cycle writes it, stamped with its forge_inventory version.
	// Workspace-global; the payload type is forges.InventoryChangedPayload.
	EventForgeInventory EventType = "forge_inventory"
	// EventTabsChanged is ONE aggregate frame per committed mutation of the open-tab set (changed,
	// removed, the new order), stamped with that mutation's version. One type, so version and event
	// are one-to-one and a parent's close with children is one frame.
	EventTabsChanged EventType = "tabs_changed"
	// EventSpecChanged says a spec directory's files changed on disk. One frame
	// per coalescing window, workspace-global, payload names the directory.
	EventSpecChanged EventType = "spec_changed"
	// EventFilesChanged says the file browser, the editor or the docs page changed files on disk: workspace-global,
	// the payload names the folders whose listings moved.
	EventFilesChanged EventType = "files_changed"
	// EventSpecApproved says a human approved one phase of a spec: pure invalidation,
	// workspace-global, payload names the directory. Not EventSpecChanged, which means the FILES
	// moved and is coalesced by the watcher; reusing it would make an approval look like an edit.
	EventSpecApproved EventType = "spec_approved"
	// EventSteerQueued says a steer reached KAS's buffer, and it is the only
	// steering EVENT: whether the model then read it or it was dropped is the
	// `steer` entry's own `state`, which arrives as entry_appended and is
	// durable, where an event is not. A row the next prompt carries gets no entry.
	EventSteerQueued EventType = "steer_queued"
	// EventAppCallState is an MCP App view's own tool call asking, running or ended, live only; the end is also
	// the app_call entry, which arrives as entry_appended unless the card is past its per-card bound.
	EventAppCallState EventType = "app_call_state"
	// EventTangentMerged says a tangent's summary reached the chat it was forked from (as a
	// prompt, or a queued follow-up when that chat was busy), on the TANGENT's chat id.
	EventTangentMerged EventType = "tangent_merged"
	// EventAgentNotice is a notice the AGENT produced (a workflow step or subagent reporting into
	// the launching session), arriving on KAS's steering channel. Its own event rather than a
	// steer_queued, because the composer's chip row speaks only of the user's outbound messages;
	// severity is required.
	EventAgentNotice EventType = "agent_notice"
	// EventSystemNotice is KAS's _kiro/system/notify: a notice about the model
	// connection (high load, a paused or retried stream, a model switched for the
	// account), never an error and never an agent's own words.
	EventSystemNotice    EventType = "system_notice"
	EventTerminalCreated EventType = "terminal_created"
	EventTerminalExited  EventType = "terminal_exited"
	EventTerminalOutput  EventType = "terminal_output"
	EventToolJobChanged  EventType = "tool_job_changed"
	EventToolJobOutput   EventType = "tool_job_output"
	EventWorkingLabel    EventType = "working_label"
	// The entry log's live path (events_entries.go): every frame is an append to
	// the log a client can also GET, a delta into an open entry, or a live-only
	// replace of a turn-level value the turn_close will carry.
	EventTurnOpened    EventType = "turn_opened"
	EventEntryOpened   EventType = "entry_opened"
	EventEntryDelta    EventType = "entry_delta"
	EventEntrySealed   EventType = "entry_sealed"
	EventEntryAppended EventType = "entry_appended"
	EventToolProgress  EventType = "tool_progress"
	EventTurnClosed    EventType = "turn_closed"
	// EventTurnIdle is published after a chat's turn registry leaves its last open turn or admission, a reservation
	// released with no turn included, so a client's liveness statement follows what the page GET's live then says.
	EventTurnIdle EventType = "turn_idle"
)

const labelRunning = "Running"

// Kinds whose label depends on runtime data (ToolKindExecute and ToolKindShell incorporate the
// title) are handled in WorkingLabelForKind directly; ToolKindOther and any unrecognized kind fall
// back to WorkingLabelThinking. Keep this in sync with the ToolKind constants.
var workingLabelByKind = map[ToolKind]string{
	ToolKindRead:       "Reading",
	ToolKindSearch:     "Searching",
	ToolKindFetch:      "Fetching",
	ToolKindEdit:       "Writing",
	ToolKindWrite:      "Writing",
	ToolKindThink:      "Reasoning",
	ToolKindDelete:     "Deleting",
	ToolKindMove:       "Moving",
	ToolKindCommand:    labelRunning,
	ToolKindBrowser:    "Browsing",
	ToolKindSwitchMode: "Switching",
	ToolKindMCP:        labelRunning,
	ToolKindHook:       "Running hook",
}

// WorkingLabelForKind maps a tool kind to a human-readable label.
// Matches ASAI's VV() function from the frontend reducer.
func WorkingLabelForKind(kind ToolKind, title string) string {
	if kind == ToolKindExecute || kind == ToolKindShell {
		if title != "" {
			return labelRunning + " " + title
		}
		return labelRunning
	}
	if label, ok := workingLabelByKind[kind]; ok {
		return label
	}
	return WorkingLabelThinking
}

// Working-label constants. Centralised so agent callers reference these
// instead of bare string literals; a future label rename lands in one place.
const (
	WorkingLabelThinking = "Thinking"
	WorkingLabelApproval = "Waiting for approval"
	WorkingLabelInput    = "Waiting for input"
)
