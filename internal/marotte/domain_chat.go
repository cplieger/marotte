package marotte

import (
	"encoding/json"
	"math"
	"slices"
	"strings"

	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/wirenum"
)

// ToolKind identifies the category of a tool invocation, assigned by kiro-cli and
// flowing through ACP unchanged.
type ToolKind string

// ToolKindExecute and the following constants define the valid ToolKind values. KAS
// emits only read/edit/delete/move/search/execute/think/fetch/switch_mode/other; the rest
// back WorkingLabelForKind's table. ToolKindHook is marotte's own `Hook fired` card and
// ToolKindSteering its `Steering loaded` card.
const (
	ToolKindExecute    ToolKind = "execute"
	ToolKindShell      ToolKind = "shell"
	ToolKindRead       ToolKind = "read"
	ToolKindSearch     ToolKind = "search"
	ToolKindFetch      ToolKind = "fetch"
	ToolKindEdit       ToolKind = "edit"
	ToolKindThink      ToolKind = "think"
	ToolKindHook       ToolKind = "hook"
	ToolKindSteering   ToolKind = "steering"
	ToolKindWrite      ToolKind = "write"
	ToolKindDelete     ToolKind = "delete"
	ToolKindMove       ToolKind = "move"
	ToolKindCommand    ToolKind = "command"
	ToolKindBrowser    ToolKind = "browser"
	ToolKindSwitchMode ToolKind = "switch_mode"
	ToolKindMCP        ToolKind = "mcp"
	ToolKindOther      ToolKind = "other"
)

// Values lists ToolKind's wire members in declaration order.
func (ToolKind) Values() []string {
	return []string{
		string(ToolKindExecute),
		string(ToolKindShell),
		string(ToolKindRead),
		string(ToolKindSearch),
		string(ToolKindFetch),
		string(ToolKindEdit),
		string(ToolKindThink),
		string(ToolKindHook),
		string(ToolKindSteering),
		string(ToolKindWrite),
		string(ToolKindDelete),
		string(ToolKindMove),
		string(ToolKindCommand),
		string(ToolKindBrowser),
		string(ToolKindSwitchMode),
		string(ToolKindMCP),
		string(ToolKindOther),
	}
}

// ToolStatus is the lifecycle state of a tool invocation.
type ToolStatus string

// ToolPending and the following constants define the ToolStatus lifecycle states for a tool invocation.
const (
	ToolPending    ToolStatus = "pending"
	ToolInProgress ToolStatus = "in_progress"
	ToolCompleted  ToolStatus = "completed"
	ToolFailed     ToolStatus = "failed"
	// ToolAborted is a call the reader's stop ended or its closed turn left unsettled;
	// `failed` means the tool ran and errored. marotte mints it; it never arrives on the wire.
	ToolAborted ToolStatus = "aborted"
)

// Values lists ToolStatus's wire members in declaration order.
func (ToolStatus) Values() []string {
	return []string{
		string(ToolPending),
		string(ToolInProgress),
		string(ToolCompleted),
		string(ToolFailed),
		string(ToolAborted),
	}
}

// Terminal reports whether nothing can still change s.
func (s ToolStatus) Terminal() bool {
	return s == ToolCompleted || s == ToolFailed || s == ToolAborted
}

// ACPUpdateKind identifies the subtype of an ACP session/update notification.
type ACPUpdateKind string

// ACPUpdateAgentChunk and the following constants define the valid ACPUpdateKind values for ACP session notifications.
const (
	ACPUpdateAgentChunk   ACPUpdateKind = "agent_message_chunk"
	ACPUpdateThoughtChunk ACPUpdateKind = "agent_thought_chunk"
	ACPUpdateToolCall     ACPUpdateKind = "tool_call"
	ACPUpdateToolUpdate   ACPUpdateKind = "tool_call_update"
	ACPUpdatePlan         ACPUpdateKind = "plan"
	ACPUpdateModeChange   ACPUpdateKind = "current_mode_update"
	// ACPUpdateSessionInfo and the three below are v3 (KAS) sub-kinds.
	ACPUpdateSessionInfo ACPUpdateKind = "session_info_update"
	// ACPUpdateAvailableCommands carries KAS's slash-command catalog.
	ACPUpdateAvailableCommands ACPUpdateKind = "available_commands_update"
	// ACPUpdateConfigOption carries every config option the session offers, the model, mode and
	// effort catalog among them; ACPUpdateUsage carries context-window usage. Both v3-only.
	ACPUpdateConfigOption ACPUpdateKind = "config_option_update"
	ACPUpdateUsage        ACPUpdateKind = "usage_update"
)

// ToolCall is a tool invocation inside an assistant message. Each can be updated
// in place as status changes (pending → in_progress → completed/failed/aborted).
type ToolCall struct {
	ID     string     `json:"id"`
	Title  string     `json:"title"`
	Kind   ToolKind   `json:"kind"`
	Status ToolStatus `json:"status"`
	Output string     `json:"output,omitempty"`
	// CardTitle and Loaded are never set on a ToolCall in Go: the client folds them in from served entries and frames.
	CardTitle string `json:"card_title,omitempty"`
	// ToolName is the built-in tool's id (`update_workflow`, `web_search`) when the translator
	// could name one the transcript distinguishes, else empty. Fixed at the create frame.
	ToolName string `json:"tool_name,omitempty"`
	// ToolID is the tool id the engine stamped on the create (`_meta.kiro.toolId`), whatever the transcript draws.
	ToolID string `json:"tool_id,omitempty"`
	// AgentSubtaskID is _meta.kiro.agentSubtaskId on a subagent's tool_call; it links
	// the card to its nested deltas, which carry the same id.
	AgentSubtaskID string `json:"agent_subtask_id,omitempty"`
	// WorkflowID names the run a `run_workflow` invocation started (rawOutput.workflowId).
	// The client keys the run card on it, and a step's blocks carry the same id in
	// `agent_subtask_id`.
	WorkflowID string `json:"workflow_id,omitempty"`
	// CreatedSession is the session a local `create_session` call created (rawOutput.sessionId), which the card links
	// to the chat that claims it.
	CreatedSession string `json:"created_session,omitempty"`
	// TerminalID links an execute call to its agent terminal (the ACP type:"terminal"
	// block), making the card the terminal's rendering surface.
	TerminalID string `json:"terminal_id,omitempty"`
	// SourcePath is the workspace-relative file that DEFINES the call (a hook card's
	// hook file), which a click opens. Not in Locations, whose readers treat a path as
	// one the call touched.
	SourcePath string `json:"source_path,omitempty"`
	// ClassifierNote is _meta.kiro.trustClassifier's reason when the safety check handed the call
	// to a person; one-way.
	ClassifierNote string `json:"classifier_note,omitempty"`
	// DelegateStop is a sub-agent invocation's raw stop when its delegate did not end its turn
	// cleanly; DelegateStatus has already graded Status from it. A plain string: KAS's set is open.
	DelegateStop string `json:"delegate_stop,omitempty"`
	// HookTrigger is a hook card's canonical trigger (CanonicalHookTrigger), empty only when
	// neither the hook list nor an Agent Plugin handler id names it.
	HookTrigger string `json:"hook_trigger,omitempty"`
	// HookPlugin names the Agent Plugin whose hooks.json handler a hook card ran, empty for any other hook.
	HookPlugin string `json:"hook_plugin,omitempty"`
	// Checkpoint is KAS's snapshot mapping (_meta.kiro.checkpoint) for a call that
	// wrote a file. Pointers sit ahead of the slices for govet fieldalignment.
	Checkpoint *ToolCheckpoint `json:"checkpoint,omitempty"`
	// MCP is KAS's MCP server and tool for this call, nil for any other tool.
	MCP *MCPToolIdentity `json:"mcp,omitempty"`
	// Disclosed names the skill or steering doc a `disclose_context` call loaded
	// (_meta.kiro.disclosedContext), the only signal that its body reached the model.
	Disclosed *ToolDisclosed `json:"disclosed,omitempty"`
	// Denial is why Kiro's permission check refused the call: a rule's verdict
	// (_meta.kiro.policyDenial) or a recognised rule-less refusal, so a refusal reads as
	// one rather than as a tool failure.
	Denial *ToolDenial `json:"denial,omitempty"`
	// Offload is set once KAS offloaded the full output to a file; one-way.
	Offload *ToolOffload `json:"offload,omitempty"`
	// CodeIndex is a code_index_explore call's per-folder index state, the newest frame's.
	CodeIndex *ToolCodeIndex `json:"code_index,omitempty"`
	// McpApp is the MCP App view bound to this call (_meta.kiro.mcpApp), absent when the call did
	// not answer.
	McpApp *ToolMcpApp `json:"mcp_app,omitempty"`
	// Interaction is how the call's approval or question was answered; one-way.
	Interaction *ToolInteraction `json:"interaction,omitempty"`
	// Job is set once kiro-cli moved the call into a background job; one-way.
	Job *BackgroundJob `json:"job,omitempty"`
	// HookRefusal is the result's: a hook refused this call.
	HookRefusal *HookRefusal `json:"hook_refusal,omitempty"`
	// Truncated is what the STORE dropped to bound this call on disk, nil when it fit.
	Truncated *ToolTruncation  `json:"truncated,omitempty"`
	Input     json.RawMessage  `json:"input,omitempty"`
	Locations []ToolLocation   `json:"locations,omitempty"`
	Diffs     []ToolDiff       `json:"diffs,omitempty"`
	Loaded    []LoadedResource `json:"loaded,omitempty"`
	// SteeringDocs are the document ids (a file URI for an on-disk doc) a steering card
	// announces, as KAS's steering_inclusion sent them.
	SteeringDocs []string `json:"steering_docs,omitempty"`
	// OutputSpans styles ranges of Output, parsed server-side so Output stays plain
	// text and the client never builds HTML from agent-controlled bytes.
	OutputSpans []TextSpan    `json:"output_spans,omitempty"`
	Ts          wirenum.Int64 `json:"ts"`
	DurationMs  wirenum.Int   `json:"duration_ms,omitempty"`
	// OutputBytes is the PERSISTED output's length, set ONLY alongside HasFull; where
	// the store also cut the call, Truncated carries the size before that cut.
	OutputBytes wirenum.Int `json:"output_bytes,omitempty"`
	// HasFull says Input, Output and Diffs are a PREVIEW of GET
	// /api/chats/{id}/turns/{turn}/tools/{id}. Set by the transcript read path alone.
	HasFull bool `json:"has_full,omitempty"`
	// Declined says the tool RAN CORRECTLY AND REFUSED, a card outcome distinct from
	// Status. A field rather than a ToolStatus member because the predicates asking
	// whether a call is over (`isToolDone`, the ToolFailed gates) must read it as over.
	// The reason is the tool's own Output.
	Declined bool `json:"declined,omitempty"`
	// Printed says Output held more than whitespace before a bound cut it, so a hook whose one word the cut dropped
	// still reads as one that printed. Set only with a cut; one-way.
	Printed bool `json:"printed,omitempty"`
	// ClassifierApproved is _meta.kiro.trustClassifierApproved: Kiro's safety check let the call
	// run with no ask. One-way.
	ClassifierApproved bool `json:"classifier_approved,omitempty"`
}

// ToolTruncation is what the store DROPPED to bound one tool call on disk, each cut field
// carrying its size BEFORE the cut; a zero field was not cut.
type ToolTruncation struct {
	// OutputBytes and InputBytes are each field's original length.
	OutputBytes wirenum.Int `json:"output_bytes,omitempty"`
	InputBytes  wirenum.Int `json:"input_bytes,omitempty"`
	// DiffBytes and DiffCount are the original totals. Diffs are dropped WHOLE: a cut
	// before/after pair would describe an edit nobody made.
	DiffBytes wirenum.Int `json:"diff_bytes,omitempty"`
	DiffCount wirenum.Int `json:"diff_count,omitempty"`
}

// ToolCallBulk is GET /api/chats/{id}/turns/{turn}/tools/{toolCallID}: the whole PERSISTED content of
// the three fields a HasFull preview cut.
type ToolCallBulk struct {
	// Field order is govet fieldalignment's and carries no meaning.
	Output      string          `json:"output,omitempty"`
	ID          string          `json:"id"`
	Diffs       []ToolDiff      `json:"diffs,omitempty"`
	OutputSpans []TextSpan      `json:"output_spans,omitempty"`
	Input       json.RawMessage `json:"input,omitempty"`
}

// TextSpan styles the half-open range [Start,End) of a sibling text field, mirroring
// internal/ansitext.Span. Attrs matches web-terminal-engine's vt.WireRun.A; colour stays
// a palette INDEX so a persisted chat does not bake in today's theme.
type TextSpan struct {
	// Start is the inclusive offset in UTF-16 CODE UNITS, because the consumer indexes
	// JavaScript strings; a byte offset would point mid-character.
	Start wirenum.Int `json:"start"`
	// End is the exclusive offset into the styled text, in UTF-16 code units.
	End wirenum.Int `json:"end"`
	// FG is the foreground colour: -1 default, 0-255 a palette index, or
	// 0x1000000|RGB for 24-bit.
	FG int32 `json:"fg"`
	// BG is the background colour, encoded like FG.
	BG int32 `json:"bg"`
	// Attrs is a bitfield: 1 bold, 2 italic, 4 underline, 8 inverse, 16 strike,
	// 32 dim, 64 hidden, 128 blink, 256 overline, 512 double-underline.
	Attrs uint16 `json:"attrs"`
}

// ToolDisclosed identifies a skill or steering document loaded into context by a
// `disclose_context` action the agent started, directly or through `load_resource`.
// Type is "skill" or "steering".
type ToolDisclosed struct {
	Type        string `json:"type"`
	DisplayName string `json:"display_name"`
	URI         string `json:"uri"`
}

// ToolOffload is where KAS wrote a tool's full output when it was too large for the
// model's context (`_meta.kiro.outputTransformation` "offloaded"); Output is then KAS's
// preview. Path is absolute, under the session's tool-outputs directory.
type ToolOffload struct {
	Path       string      `json:"path"`
	TotalChars wirenum.Int `json:"total_chars"`
}

// ToolMcpApp is the MCP App view KAS bound to an MCP tool call: the server that ran it, the
// `ui://` resource that renders it, and the result the view receives. ResultOmitted is KAS
// sending no result; ResultCut is marotte dropping one over its persisted bound. Either
// way the view cannot be given the call's real result.
type ToolMcpApp struct {
	ServerName    string          `json:"server_name"`
	ToolName      string          `json:"tool_name"`
	ResourceURI   string          `json:"resource_uri"`
	Result        json.RawMessage `json:"result,omitempty"`
	ResultOmitted bool            `json:"result_omitted,omitempty"`
	ResultCut     bool            `json:"result_cut,omitempty"`
}

// McpAppMountRequest names the one call whose app view a card mounts (POST /api/chats/{id}/mcp-apps).
type McpAppMountRequest struct {
	Turn       string `json:"turn"`
	ToolCallID string `json:"tool_call_id"`
}

// McpAppPathPrefix is the frame document route, outside /api; its one segment is the mount's one-use token.
const McpAppPathPrefix = "/mcp-app/"

// McpAppMountPathPrefix is where a live mount's routes sit; their first segment is the mount id, a credential the
// access log templates away.
const McpAppMountPathPrefix = "/api/mcp-apps/"

// McpAppMount is the mount's answer: either a mounted view (Mount, Token, Nonce, Payload, Tool, Server) or
// Fallback, the reason code the card shows its text output for, with Reason for the person.
type McpAppMount struct {
	Payload  *McpAppData `json:"payload,omitempty"`
	Mount    string      `json:"mount,omitempty"`
	Token    string      `json:"token,omitempty"`
	Nonce    string      `json:"nonce,omitempty"`
	Tool     string      `json:"tool,omitempty"`
	Server   string      `json:"server,omitempty"`
	Fallback string      `json:"fallback,omitempty"`
	Reason   string      `json:"reason,omitempty"`
	// Unattended is a Bot chat or an unattended run, where nobody reads a suggestion: the card refuses the view's
	// ui/message, as the server denies its tool calls.
	Unattended bool `json:"unattended,omitempty"`
}

// McpAppData is what the view is given once it initialised: the call's arguments and its result, both read
// from the mounted entry.
type McpAppData struct {
	Arguments json.RawMessage `json:"arguments"`
	Result    json.RawMessage `json:"result"`
}

// McpAppCallRequest is one tools/call an MCP App view made itself (POST /api/mcp-apps/{mount}/calls).
// The mount, never the request, names the session, the server and the call the view is bound to.
type McpAppCallRequest struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

// McpAppCallLine is one NDJSON line of a view call's answer: an Ask line while the call waits on the reader's
// answer (POST .../asks/{Ask}), then exactly one final line with Result (the tool's CallToolResult, passed through)
// or Error (the JSON-RPC error the view gets).
type McpAppCallLine struct {
	Error  *McpAppCallError `json:"error,omitempty"`
	Ask    string           `json:"ask,omitempty"`
	Result json.RawMessage  `json:"result,omitempty"`
}

// McpAppCallError is the JSON-RPC error a view's call ends with; an engine refusal keeps the engine's own code,
// message and data.
type McpAppCallError struct {
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
	Code    wirenum.Int     `json:"code"`
}

// McpAppAskAnswer is the reader's answer to a view call's ask (POST /api/mcp-apps/{mount}/asks/{call}).
type McpAppAskAnswer struct {
	Allow bool `json:"allow"`
}

// ToolInteraction is how a tool call's ask was answered, from KAS's interaction_resolved.
// Type is `tool_approval` or `user_input`; Outcome is `selected`, `answered` or
// `dismissed`, which also records a question closed with a not-an-answer text
// (IsUserInputNonAnswer). Choice is the chosen option's KIND for an approval (`allow_once`, …)
// and the answer text for a question; empty when the outcome carries none.
type ToolInteraction struct {
	Type    string `json:"type"`
	Outcome string `json:"outcome"`
	Choice  string `json:"choice,omitempty"`
}

// ToolDenial is the policy verdict that refused a tool call. Rule names what to edit and
// Scope plus Source say which `permissions.yaml` to open.
type ToolDenial struct {
	Rule       *ToolDenialRule `json:"rule,omitempty"`
	Capability string          `json:"capability"`
	Resource   string          `json:"resource"`
	Scope      string          `json:"scope"`
	Source     string          `json:"source"`
	// Basis says why a refusal names no rule; empty for a rule's denial.
	Basis DenialBasis `json:"basis,omitempty"`
}

// DenialBasis is why Kiro refused a call without naming a rule.
type DenialBasis string

// DenialUnparseable and the following constants are the DenialBasis values.
const (
	// DenialUnparseable is a shell command Kiro could not parse to check.
	DenialUnparseable DenialBasis = "unparseable"
	// DenialCedarUnavailable is Kiro's permission engine failing to load.
	DenialCedarUnavailable DenialBasis = "cedar-unavailable"
	// DenialNotLoaded is no permission policy loaded, so every call is refused.
	DenialNotLoaded DenialBasis = "not-loaded"
	// DenialPermissionsInvalid is a permissions file that failed to parse.
	DenialPermissionsInvalid DenialBasis = "permissions-invalid"
	// DenialCheckFailed is a permission check that failed to evaluate, then went unapproved.
	DenialCheckFailed DenialBasis = "check-failed"
)

// Values lists DenialBasis's wire members in declaration order.
func (DenialBasis) Values() []string {
	return []string{
		string(DenialUnparseable),
		string(DenialCedarUnavailable),
		string(DenialNotLoaded),
		string(DenialPermissionsInvalid),
		string(DenialCheckFailed),
	}
}

// ToolDenialRule is the Cedar rule that produced a denial. Effect is "deny", "ask" (an
// unanswered ask that timed out reaches here as a denial) or "evaluate" (a trust-classifier block).
type ToolDenialRule struct {
	Capability string   `json:"capability"`
	Effect     string   `json:"effect"`
	Match      []string `json:"match,omitempty"`
	Exclude    []string `json:"exclude,omitempty"`
}

// ToolCheckpoint is KAS's pre/post-image mapping for one file write, persisted verbatim.
// Original and Modified are opaque `kiro-snapshot-v2://` handles, not paths. ALL THREE
// FIELDS ARE INDEPENDENTLY OPTIONAL: a file CREATE has no pre-image. Granularity is one
// file write, so multi-file attribution must not be inferred from it.
type ToolCheckpoint struct {
	// Original is the pre-image snapshot URI. Empty on a file creation.
	Original string `json:"original,omitempty"`
	// Modified is the post-image snapshot URI.
	Modified string `json:"modified,omitempty"`
	// Local is the `file://` URI of the live file on disk.
	Local string `json:"local,omitempty"`
}

// ToolLocation is a file path, and optional line, the agent is working with.
type ToolLocation struct {
	Path string      `json:"path"`
	Line wirenum.Int `json:"line,omitempty"`
}

// ToolDiff is a before/after text change from a write tool call; Path is
// workspace-relative. OldText/NewText may be the WHOLE FILE or a hunk pair, so a consumer
// must DIFF them: counting newlines reports a one-line edit as the whole file rewritten.
type ToolDiff struct {
	Path    string `json:"path"`
	OldText string `json:"old_text,omitempty"`
	NewText string `json:"new_text"`
}

// CodeReference is one licensed-code attribution. KAS drops the upstream content span,
// so attributions are TURN-scoped.
type CodeReference struct {
	LicenseName string `json:"license_name"`
	Repository  string `json:"repository,omitempty"`
	URL         string `json:"url,omitempty"`
}

// RefusalInfo is the refusal metadata KAS attaches when the turn ends with stopReason
// "refusal". Explanation is the service's own sentence, which KAS also streams as a text
// chunk; it lives here so the refusal callout owns the words rather than the reply's prose.
type RefusalInfo struct {
	Category         string `json:"category,omitempty"`
	Explanation      string `json:"explanation,omitempty"`
	RecommendedModel string `json:"recommended_model,omitempty"`
}

// PlanStatus is the lifecycle state of a plan entry.
type PlanStatus string

// PlanPending and the following constants define the PlanStatus lifecycle states for a plan entry.
const (
	PlanPending    PlanStatus = "pending"
	PlanInProgress PlanStatus = "in_progress"
	PlanCompleted  PlanStatus = "completed"
)

// Values lists PlanStatus's wire members in declaration order.
func (PlanStatus) Values() []string {
	return []string{string(PlanPending), string(PlanInProgress), string(PlanCompleted)}
}

// PlanEntry is one item in an agent-authored plan.
type PlanEntry struct {
	Content  string     `json:"content"`
	Priority string     `json:"priority"`
	Status   PlanStatus `json:"status"`
}

// Usage is a chat's last-known context and billing snapshot.
type Usage struct {
	// ContextPct is nil until the first reading, and again after a model switch.
	ContextPct    *float64       `json:"context_pct,omitempty"`
	MeteringItems []MeteringItem `json:"metering_items,omitempty"`
	ContextSize   wirenum.Int    `json:"context_size"`
	Credits       float64        `json:"credits"`
	LastTurnMs    float64        `json:"last_turn_ms"`
}

// MeteringItem is one usage dimension from kiro-cli's meteringUsage array.
// UnitPlural is the canonical identifier ("credits", "tokens", "requests").
type MeteringItem struct {
	UnitSingular string  `json:"unit_singular"`
	UnitPlural   string  `json:"unit_plural"`
	Value        float64 `json:"value"`
}

// SessionMode describes one mode the running agent supports, from
// `modes.availableModes`. The list holds bundled modes AND workspace custom agents;
// Source is what lets the picker group them.
type SessionMode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source,omitempty"` // "bundled" | "global" | "workspace" (v3 _meta.kiro.source)
	// Shadows is the Source of the mode this custom agent replaces under the same id, set only on
	// GET /api/config-template's catalog; empty when it replaces nothing.
	Shadows string `json:"shadows,omitempty"`
}

// SessionModel describes one model the running agent can swap to, as declared by
// kiro-cli's session/new response.
type SessionModel struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// DefaultEffortLevel is this MODEL's default level, the last rung of a chat's first level on it.
	DefaultEffortLevel string `json:"default_effort_level,omitempty"`
	// ThinkingOffEffortCap is the tier KAS runs xhigh and max at on this model while thinking is
	// off (CapEffortForThinkingOff over its tiers), empty when none is lower. Server-side only.
	ThinkingOffEffortCap string `json:"-"`
	// EffortSchemaPath is the entry path, output_config or reasoning, under which kiro-cli saves this model's
	// effort default (chat.modelDefaults); empty when KAS named none. Server-side only.
	EffortSchemaPath string `json:"-"`
	// EffortTiers are the model's tier ids, lowest first; empty when KAS named none. KAS
	// silently drops a level sent to a tierless model (`auto`), so the effort row hides.
	EffortTiers    []string `json:"effort_tiers,omitempty"`
	RateMultiplier float64  `json:"rate_multiplier,omitempty"`
	// ThinkingToggleable reports whether thinking can be turned off for this model;
	// ThinkingDefaultOff, whether that is the model's default.
	ThinkingToggleable bool `json:"thinking_toggleable,omitempty"`
	ThinkingDefaultOff bool `json:"thinking_default_off,omitempty"`
	// IsDefault marks Kiro's default model; KAS never marks an Auto default.
	IsDefault bool `json:"is_default,omitempty"`
}

// ModelChoiceMeta is the `_meta` block KAS stamps on one CHOICE of the `model` config
// option at every door (session/new, session/load, `_kiro/config/template`,
// `config_option_update`). One type so the doors cannot decode different fields. Name it
// as a field, never embed it: encoding/json promotes an embed's fields and decodes nothing.
type ModelChoiceMeta struct {
	Kiro struct {
		// DefaultThinkingEnabled is the model's thinking default; absent means on.
		DefaultThinkingEnabled *bool `json:"defaultThinkingEnabled"`
		// DefaultEffortLevel is the tier this MODEL defaults to.
		DefaultEffortLevel string `json:"defaultEffortLevel"`
		// EffortSchemaPath is the request path the model's effort rides on, output_config or reasoning.
		EffortSchemaPath string `json:"effortSchemaPath"`
		// EffortLevels are the model's tier ids, lowest first.
		EffortLevels []string `json:"effortLevels"`
		// RateMultiplier is the model's credit cost relative to the cheapest one.
		RateMultiplier float64 `json:"rateMultiplier"`
		// ThinkingToggleable reports whether thinking can be turned off.
		ThinkingToggleable bool `json:"thinkingToggleable"`
		IsDefaultModel     bool `json:"isDefaultModel"`
	} `json:"kiro"`
}

// thinkingDefaultOff reads a choice's defaultThinkingEnabled, absent meaning on.
func (m *ModelChoiceMeta) thinkingDefaultOff() bool {
	return m.Kiro.DefaultThinkingEnabled != nil && !*m.Kiro.DefaultThinkingEnabled
}

// SessionModel is the catalog entry of the choice id, name and description it rides on.
func (m *ModelChoiceMeta) SessionModel(id, name, description string) SessionModel {
	return SessionModel{
		ID: id, Name: name, Description: description,
		DefaultEffortLevel:   m.Kiro.DefaultEffortLevel,
		ThinkingOffEffortCap: m.thinkingOffEffortCap(),
		EffortSchemaPath:     m.Kiro.EffortSchemaPath,
		EffortTiers:          slices.Clone(m.Kiro.EffortLevels),
		RateMultiplier:       m.Kiro.RateMultiplier,
		ThinkingToggleable:   m.Kiro.ThinkingToggleable,
		ThinkingDefaultOff:   m.thinkingDefaultOff(),
		IsDefault:            m.Kiro.IsDefaultModel,
	}
}

func (m *ModelChoiceMeta) thinkingOffEffortCap() string {
	levels := make([]SessionEffortLevel, 0, len(m.Kiro.EffortLevels))
	for _, id := range m.Kiro.EffortLevels {
		levels = append(levels, SessionEffortLevel{ID: id})
	}
	if capped := CapEffortForThinkingOff(string(EffortMax), levels); capped != string(EffortMax) {
		return capped
	}
	return ""
}

// SessionEffortLevel is one reasoning-effort tier the running session offers, from the
// `effortLevel` option's `options[]`. The list IS the capability: a tier absent here is a
// level the service rejects.
type SessionEffortLevel struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// CatalogState is GET /api/config-template's verdict on the pre-session model catalog.
// KAS omits the `model` option alike for an unresolved cache and an unentitled account,
// so copy over CatalogEmpty must not invent a cause. The template is a pure cache read,
// so a retry converges on CatalogUnavailable, never on CatalogEmpty.
type CatalogState string

const (
	// CatalogReady means a `model` option was decoded; its list may still be empty
	// after the [Deprecated]/[Legacy] filter.
	CatalogReady CatalogState = "ready"
	// CatalogEmpty means the reply decoded and carried no `model` option at all.
	CatalogEmpty CatalogState = "empty"
	// CatalogUnavailable means marotte never got an answer it could read.
	CatalogUnavailable CatalogState = "unavailable"
)

// Values lists CatalogState's wire members in declaration order.
func (CatalogState) Values() []string {
	return []string{string(CatalogReady), string(CatalogEmpty), string(CatalogUnavailable)}
}

// CatalogReason discriminates the two ways a read fails, on CatalogUnavailable only.
type CatalogReason string

const (
	// CatalogReasonRPC means the read itself failed: retrying may succeed.
	CatalogReasonRPC CatalogReason = "rpc"
	// CatalogReasonDecode means the reply arrived unreadable: the contract moved.
	CatalogReasonDecode CatalogReason = "decode"
)

// Values lists CatalogReason's wire members in declaration order.
func (CatalogReason) Values() []string {
	return []string{string(CatalogReasonRPC), string(CatalogReasonDecode)}
}

// ConfigTemplateResponse is the GET /api/config-template reply: the pre-session mode and
// model catalog plus its verdict. Not …Payload: wirespec's binding tests key on that
// suffix, and this is bound to no SSE event.
type ConfigTemplateResponse struct {
	// Subject is the `catalog` digest stamp with the hub epoch, read under the
	// catalog's lock beside the two lists it vouches for.
	Subject *SubjectStamp `json:"subject,omitempty"`
	// Catalog has NO omitempty, so wiregen emits a required TypeScript field the
	// retry policy can rely on.
	Catalog       CatalogState  `json:"catalog"`
	CatalogReason CatalogReason `json:"catalog_reason,omitempty"`
	// Every list is non-null on every path, so a generated decoder requiring an array
	// cannot fail on a failure body.
	Modes        []SessionMode  `json:"modes"`
	Models       []SessionModel `json:"models"`
	OutputStyles []OutputStyle  `json:"output_styles"`
	// ModelsAllHidden marks an empty Models as the answer: the account was advertised models and the picker hides
	// every one. Otherwise an empty Models is a catalog not known yet, which never replaces a landed one.
	ModelsAllHidden bool `json:"models_all_hidden,omitempty"`
}

// OutputStyle is one choice of the template's outputStyle select; ID is the value
// EffectiveSettings.OutputStyle stores.
type OutputStyle struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Chat is the persisted chat header, <dir>/<id>/chat.json; the transcript is the
// entry log beside it.
type Chat struct {
	// Record is this record's identity, minted at creation and kept by every write (chat.Store.Mutate): a record made
	// later at a deleted id has another, so a destructive operation names the record it acts on. The store gives a
	// header written before it existed one on its first read (chat.Store.load), so no served row carries "".
	Record        RecordID `json:"record,omitempty"`
	Name          string   `json:"name"`
	Model         string   `json:"model,omitempty"`
	ACPSessionID  string   `json:"acp_session_id,omitempty"`
	CurrentModeID string   `json:"current_mode_id,omitempty"`
	// Effort is the chat's uncapped effort preference for Model: a pick, its first session's seed,
	// or a level a session reported; a model switch carries it when the new model offers it. Every
	// session door sends it, capped while thinking is off, so turning thinking on restores it. A
	// plain string so a value another build wrote decodes rather than throws; the command boundary
	// validates EffortLevel.
	Effort string `json:"effort,omitempty"`
	// Draft is the composer text typed but not sent. NOT on ChatHeader: the autosave
	// would put it in a chat_updated frame on every debounce, racing the typing tab's
	// caret. Store.SetDraft must not touch UpdatedAt, which the purge ages from.
	Draft string `json:"draft,omitempty"`
	// DraftSource names the MCP App server whose suggestion the draft is, until any edit, send or clear.
	DraftSource         string `json:"draft_source,omitempty"`
	CompactionWatermark string `json:"compaction_watermark,omitempty"`
	ID                  string `json:"id"`
	// Attachments are the workspace paths staged beside the draft, under Draft's rules.
	// Paths, not contents: BuildPromptBlocks reads and confines them at send time.
	Attachments []string `json:"attachments,omitempty"`
	// ServedModelIDs is every model id the last session advertised, UNFILTERED: the
	// only evidence at the session door, before session/new answers, that the stored model still
	// runs. Empty means unknowable, and ModelServed then allows the send.
	ServedModelIDs []string `json:"served_model_ids,omitempty"`
	// EffortLevels is the effort vocabulary the last session advertised, per chat
	// because it is THIS chat's model's. EMPTY means the model has no tiers.
	EffortLevels []SessionEffortLevel `json:"effort_levels,omitempty"`
	// EffortActive is the level the session last reported RUNNING at; Effort is the chat's.
	EffortActive string `json:"effort_active,omitempty"`
	// Thinking is the chat's thinking CHOICE, empty for the model's default;
	// ThinkingActive is what the session last reported.
	Thinking       string `json:"thinking,omitempty"`
	ThinkingActive string `json:"thinking_active,omitempty"`
	// SecurityProfile is the policyfile profile id this chat's session doors send. Empty until the chat's first
	// door gives it the Settings profile; a fork or tangent copies its parent's.
	SecurityProfile string `json:"security_profile,omitempty"`
	// LastTurnOutcome is how the newest finished non-carrier turn ended, written with TurnCount.
	LastTurnOutcome TurnOutcome `json:"last_turn_outcome,omitempty"`
	// PendingModel is a model pick awaiting its apply between turns.
	PendingModel string `json:"pending_model,omitempty"`
	// PendingEffort is the tier picked with PendingModel, applied with it; empty carries Effort.
	PendingEffort string `json:"pending_effort,omitempty"`
	// ParkedSwitches are the model_switched rows made before the chat's first turn, written into that turn when
	// it opens: a between-turns row would render the empty chat as a conversation. A row KAS's move made (Reason
	// set) is kept beside the user's newest pick, which replaces an earlier pick. Persisted, so a restart keeps it.
	ParkedSwitches []ParkedSwitch `json:"parked_switches,omitempty"`
	// PriorACPSessionIDs are the KAS sessions this chat USED to run on, oldest first.
	// Never trimmed: each still holds history on disk, so the reaper spares the whole
	// chain. Maintained by RecordSession.
	PriorACPSessionIDs []string `json:"prior_acp_session_ids,omitempty"`
	// ReplayedCredits is a prior session's replayed credit total, which a return's load delivers before the return
	// is recorded (ReturnToSession). Any session move clears it.
	ReplayedCredits *SessionCreditTotal `json:"replayed_credits,omitempty"`
	// Run is the chat's ordered list of what runs next, as its live lifecycle last wrote it (agent's runList owns it);
	// a life starts from SanitizeRun of it.
	Run []RunEntry `json:"run,omitempty"`
	// TangentMerges are this tangent's merge operations; internal/command owns their lifecycle.
	TangentMerges []TangentMerge `json:"tangent_merges,omitempty"`
	// Keep holds every fact that keeps this chat out of the retention purge, by holder key. Server-internal:
	// Header copies none of it. Only internal/chat's keep primitives write it.
	Keep map[string]KeepFact `json:"keep,omitempty"`
	// Bot makes this chat a Bot; nil is a regular chat.
	Bot *Bot `json:"bot,omitempty"`
	// StoppedProcesses is the note owed to the agent of the chat's session about the terminals a recycle of it
	// stopped, sent before its next prompt. Server-internal, like Keep.
	StoppedProcesses *StoppedProcessNote `json:"stopped_processes,omitempty"`
	Usage            Usage               `json:"usage"`
	CreatedAt        int64               `json:"created_at"`
	UpdatedAt        int64               `json:"updated_at"`
	// KeepFilledAt is the Unix ms at which a create or the first keep-state reconcile wrote this record's keep
	// facts; zero on a record that predates them. The purge ages a chat from the later of this and UpdatedAt.
	KeepFilledAt int64 `json:"keep_filled_at,omitempty"`
	// LastTurnEndedAt is the unix ms the newest finished non-carrier turn closed, written with TurnCount; an idle
	// rule trigger counts from it.
	LastTurnEndedAt int64 `json:"last_turn_ended_at,omitempty"`
	// RunVersion grows with every write of Run, across lives and restarts, so a page keeps the newest.
	RunVersion uint64 `json:"run_version,omitempty"`
	// ThinkingPicks counts the thinking choices written by a pick (PickThinking).
	ThinkingPicks uint64 `json:"thinking_picks,omitempty"`
	// SessionCredits is KAS's running credit total for ACPSessionID (session_usage), overwritten;
	// CreditOffset is the rest of Usage.Credits: retired sessions' totals and step spend, less an
	// inherited baseline. Server-internal, like Keep; only the spend methods below write them.
	SessionCredits float64 `json:"session_credits,omitempty"`
	CreditOffset   float64 `json:"credit_offset,omitempty"`
	// TurnCount is the newest turn_open's n, the counter windows are read against.
	TurnCount      int  `json:"turn_count"`
	SupervisedMode bool `json:"supervised_mode,omitempty"`
	// MessagingOff takes this chat out of messages between chats while the Settings switch is on;
	// the zero value is on. The chat's session runs the switch AND NOT this.
	MessagingOff bool `json:"messaging_off,omitempty"`
	// NameSetByUser marks Name as the user's own: no other title overwrites it, and
	// every KAS session the chat opens is renamed to it.
	NameSetByUser bool `json:"name_set_by_user,omitempty"`
	// Tangent marks a chat whose session KAS forked from another chat's, which is what offers a
	// merge back; a fork that fell back to a fresh session is not one. Which chat it merges into
	// is KAS's parent session link, never this record.
	Tangent bool `json:"tangent,omitempty"`
	// SpendInherited marks a current session whose first replayed total is already counted elsewhere: a tangent's
	// fork carries the parent's spend, a returned session its own from before the chat left it. The first
	// session_usage settles the baseline (SetSessionCredits).
	SpendInherited bool `json:"spend_inherited,omitempty"`
	// Compacting is set while a compaction runs: the reader's Compact call, or kiro-cli's own summary between its
	// running and outcome frames. It goes with the process that set it: the log's first open in a process clears one
	// an earlier process left.
	Compacting bool `json:"compacting,omitempty"`
}

// StoppedProcessNote is what one KAS session's agent is owed about the terminals marotte stopped when that session
// ended: Processes holds at most MaxStoppedProcesses, More counts the rest.
type StoppedProcessNote struct {
	Session string `json:"session"`
	// Cause completes "were stopped when ...".
	Cause     string           `json:"cause"`
	Processes []StoppedProcess `json:"processes"`
	More      int              `json:"more,omitempty"`
}

// StoppedProcess is one stopped terminal and its command line.
type StoppedProcess struct {
	TerminalID string `json:"terminal_id"`
	Line       string `json:"line"`
}

// MaxStoppedProcesses caps the processes a StoppedProcessNote lists.
const MaxStoppedProcesses = 10

// Merge folds a newer note for the same session into n, keeping the newer cause and each terminal once. A note
// for another session replaces n.
func (n *StoppedProcessNote) Merge(newer *StoppedProcessNote) *StoppedProcessNote {
	if n == nil || n.Session != newer.Session {
		return newer.Capped()
	}
	out := &StoppedProcessNote{Session: n.Session, Cause: newer.Cause, Processes: slices.Clone(n.Processes), More: n.More + newer.More}
	for _, p := range newer.Processes {
		if !slices.Contains(out.Processes, p) {
			out.Processes = append(out.Processes, p)
		}
	}
	return out.Capped()
}

// Capped is a copy of n listing at most MaxStoppedProcesses, the rest counted in More.
func (n *StoppedProcessNote) Capped() *StoppedProcessNote {
	out := *n
	out.Processes = slices.Clone(n.Processes)
	if extra := len(out.Processes) - MaxStoppedProcesses; extra > 0 {
		out.Processes = out.Processes[:MaxStoppedProcesses]
		out.More += extra
	}
	return &out
}

// Equal reports whether n and o hold the same note; nil equals only nil.
func (n *StoppedProcessNote) Equal(o *StoppedProcessNote) bool {
	if n == nil || o == nil {
		return n == o
	}
	return n.Session == o.Session && n.Cause == o.Cause && n.More == o.More && slices.Equal(n.Processes, o.Processes)
}

// SessionCreditTotal is one session's running credit total.
type SessionCreditTotal struct {
	SessionID string  `json:"session_id"`
	Credits   float64 `json:"credits"`
}

// SetSessionCredits records KAS's running credit total for session id and reports whether the record
// changed. A replayed total for a session in PriorACPSessionIDs is held for a return (ReplayedCredits); any
// other total for a session but the current one is a straggler and is ignored. On a SpendInherited chat the
// first total settles the baseline: a replayed (load-time) one is already counted, so it is subtracted; a
// live one is new spend.
func (c *Chat) SetSessionCredits(id string, total float64, replay bool) bool {
	if replay && id != "" && id != c.ACPSessionID && slices.Contains(c.PriorACPSessionIDs, id) {
		c.ReplayedCredits = &SessionCreditTotal{SessionID: id, Credits: total}
		return true
	}
	if id == "" || id != c.ACPSessionID || (total == c.SessionCredits && !c.SpendInherited) {
		return false
	}
	if c.SpendInherited {
		c.SpendInherited = false
		if replay {
			c.CreditOffset -= total
		}
	}
	c.SessionCredits = total
	c.recomputeCredits()
	return true
}

// AddSpend adds spend no session total carries (a workflow step's) to the chat's figure.
func (c *Chat) AddSpend(credits float64) {
	if credits <= 0 {
		return
	}
	c.CreditOffset += credits
	c.recomputeCredits()
}

// creditResolution rounds away the float residue a subtract-then-add leaves, which would otherwise read
// as a positive sub-cent spend.
const creditResolution = 1e9

func (c *Chat) recomputeCredits() {
	credits := max(0, math.Round((c.CreditOffset+c.SessionCredits)*creditResolution)/creditResolution)
	c.Usage.Credits = credits
}

// InterruptMode is what a message sent while a turn runs does: a send's own choice, else the interrupt_mode setting.
type InterruptMode string

const (
	// InterruptSteer joins the running turn (_session/steer).
	InterruptSteer InterruptMode = "steer"
	// InterruptQueue holds the message as a queued row for the turn's end.
	InterruptQueue InterruptMode = "queue"
)

// Values lists InterruptMode's wire members in declaration order.
func (InterruptMode) Values() []string {
	return []string{string(InterruptSteer), string(InterruptQueue)}
}

// Valid reports whether m is a member of the vocabulary; empty is not.
func (m InterruptMode) Valid() bool {
	return m == InterruptSteer || m == InterruptQueue
}

// MaxQueuedPrompts caps the rows on Chat.Run, which the header carries to every device. A
// user's queue_prompt stops short of it, so a carried row always has a slot.
const MaxQueuedPrompts = 20

// carrySeparator joins the steers one carried row resends.
const carrySeparator = "\n\n"

// CarryCost is the bytes a steer of this text adds to its carried row, separator included.
func CarryCost(text string) int { return len(text) + len(carrySeparator) }

// QueuedPrompt is the message a row or retry entry of Chat.Run sends. A row with Resends is CARRIED: an
// earlier version's shutdown wrote it from unread steers, and it stays held. Label is the row's
// PromptCommand.DisplayText; Model is the POST's model, which seeds a new record's.
type QueuedPrompt struct {
	// Caller is set on a row an API caller queued.
	Caller      *Caller      `json:"caller,omitempty"`
	ID          string       `json:"id"`
	Text        string       `json:"text"`
	Label       string       `json:"label,omitempty"`
	Model       string       `json:"model,omitempty"`
	Attachments []Attachment `json:"attachments,omitempty"`
	Resends     []string     `json:"resends,omitempty"`
	// Parts are the steers a prompt carrying unread steers joined, in order: each one's id, words and typed record,
	// which recall offers one by one instead of the joined text.
	Parts []PromptPart `json:"parts,omitempty"`
	// Typed is the reader-origin record: the command door sets it from the composer field with no caller and no label
	// (typedAt); a carrier is typed only when every part is. Recorded origin, not authentication.
	Typed bool `json:"typed,omitempty"`
}

// PromptPart is one steer a carrier prompt or a batch steer joined: its row's message id, words and QueuedPrompt.Typed.
type PromptPart struct {
	ID    string `json:"id"`
	Text  string `json:"text"`
	Typed bool   `json:"typed,omitempty"`
}

// SameSubmission reports o as the submission q is: the same trimmed words, label and attachment paths from the same
// sender (Caller.SameSender; both nil for the user's).
func (q *QueuedPrompt) SameSubmission(o *QueuedPrompt) bool {
	if strings.TrimSpace(q.Text) != strings.TrimSpace(o.Text) || q.Label != o.Label ||
		!slices.EqualFunc(q.Attachments, o.Attachments, func(a, b Attachment) bool { return a.Path == b.Path }) {
		return false
	}
	if q.Caller == nil || o.Caller == nil {
		return q.Caller == o.Caller
	}
	return q.Caller.SameSender(o.Caller)
}

// FromRule reports whether a Bot's rule sent the row.
func (q *QueuedPrompt) FromRule() bool { return q.Caller != nil && q.Caller.Kind == CallerKindRule }

// Carried reports whether the row resends dropped steers.
func (q *QueuedPrompt) Carried() bool { return len(q.Resends) > 0 }

// SessionChain returns every KAS session id this chat has run on, current one last: the
// reaper's keep-set.
func (c *Chat) SessionChain() []string {
	return sessionChain(c.ACPSessionID, c.PriorACPSessionIDs)
}

// ComposerState is a chat's unsent text and staged files, returned by Store.SetDraft and
// Store.SetAttachments for the draft_changed broadcast. Not a wire type.
type ComposerState struct {
	Text string
	// Source is the MCP App server whose suggestion Text is, "" for the reader's own words.
	Source string
	// Version is the `chat` version the write minted under the chat's lock; empty
	// on a read.
	Version     string
	Attachments []string
}

// Composer returns the chat's current composer state.
func (c *Chat) Composer() ComposerState {
	return ComposerState{Text: c.Draft, Source: c.DraftSource, Attachments: slices.Clone(c.Attachments)}
}

// sessionChain is the chat's full session chain, shared by Chat and ChatHeader. Freshly
// allocated on EVERY branch, so a caller's append can never rewrite the retention set.
func sessionChain(current string, prior []string) []string {
	chain := make([]string, 0, len(prior)+1)
	chain = append(chain, prior...)
	if current == "" {
		return chain
	}
	return append(chain, current)
}

// RecordSession points the chat at session id, retiring the current one into the chain.
// "" detaches without forgetting (a failed session/load). Idempotent.
func (c *Chat) RecordSession(id string) {
	if c.ACPSessionID == id {
		return
	}
	// The outgoing session's total stays in the figure; the new session reports its own from zero.
	c.CreditOffset += c.SessionCredits
	c.SessionCredits = 0
	c.SpendInherited = false
	c.ReplayedCredits = nil
	c.recomputeCredits()
	if c.ACPSessionID != "" && !slices.Contains(c.PriorACPSessionIDs, c.ACPSessionID) {
		c.PriorACPSessionIDs = append(c.PriorACPSessionIDs, c.ACPSessionID)
	}
	c.ACPSessionID = id
	// A revisited id lives in exactly one place: the current field.
	if id != "" {
		c.PriorACPSessionIDs = slices.DeleteFunc(c.PriorACPSessionIDs, func(s string) bool { return s == id })
	}
}

// ReturnToSession points the chat back at id, an earlier session of its chain, and answers the session it left
// ("" when the chat was detached). An id outside PriorACPSessionIDs is a no-op answering "".
func (c *Chat) ReturnToSession(id string) (left string) {
	if id == "" || !slices.Contains(c.PriorACPSessionIDs, id) {
		return ""
	}
	replayed := c.ReplayedCredits
	left = c.ACPSessionID
	c.RecordSession(id)
	// id's load replays its whole total, which RecordSession already folded into CreditOffset when the chat left it.
	if replayed != nil && replayed.SessionID == id {
		c.CreditOffset -= replayed.Credits
		c.SessionCredits = replayed.Credits
		c.recomputeCredits()
	} else {
		c.SpendInherited = true
	}
	return left
}

// Header returns the chat's metadata: the list endpoints' row and the
// chat_updated payload.
func (c *Chat) Header() ChatHeader {
	return ChatHeader{
		ID:                  c.ID,
		Name:                c.Name,
		Model:               c.Model,
		ACPSessionID:        c.ACPSessionID,
		PriorACPSessionIDs:  c.PriorACPSessionIDs,
		CurrentModeID:       c.CurrentModeID,
		Effort:              c.Effort,
		LastTurnOutcome:     c.LastTurnOutcome,
		EffortLevels:        c.EffortLevels,
		EffortActive:        c.EffortActive,
		Thinking:            c.Thinking,
		ThinkingActive:      c.ThinkingActive,
		SecurityProfile:     c.SecurityProfile,
		Usage:               c.Usage,
		CreatedAt:           wirenum.Int64(c.CreatedAt),
		UpdatedAt:           wirenum.Int64(c.UpdatedAt),
		Record:              c.Record,
		TurnCount:           wirenum.Int(c.TurnCount),
		PendingModel:        c.PendingModel,
		PendingEffort:       c.PendingEffort,
		SupervisedMode:      c.SupervisedMode,
		MessagingOff:        c.MessagingOff,
		CompactionWatermark: c.CompactionWatermark,
		Run:                 RunViewOf(c.Run, c.RunVersion),
		Tangent:             c.Tangent,
		Compacting:          c.Compacting,
		Bot:                 c.Bot.summary(c.LastTurnEndedAt),
	}
}

// MoveToModel points the chat at model. A move drops what the old model's session reported
// (EffortActive, EffortLevels, ThinkingActive): each describes one model, and a door reading them
// for the new one would send the old model's tier. The new model's next config_option_update
// reports its own. Effort is the mover's to set.
func (c *Chat) MoveToModel(model string) {
	if c.Model == model {
		return
	}
	c.Model = model
	c.EffortActive, c.ThinkingActive = "", ""
	c.EffortLevels = nil
}

// PickThinking writes a picked thinking choice and counts the pick (ThinkingPicks), equal to the current
// choice or not.
func (c *Chat) PickThinking(choice string) {
	c.Thinking = choice
	c.ThinkingPicks++
}

// ParkedSwitch is one model_switched row parked for the first turn. ID is minted when it is parked and names the
// entry it is written as (ParkedSwitchEntryID), so a write the take-off did not follow, a crash between them, is
// recognised in the log and not written twice.
type ParkedSwitch struct {
	ID string `json:"id"`
	EntryModelSwitched
}

// ParkedSwitchEntryID is the log entry id a parked row with id is written as.
func ParkedSwitchEntryID(id string) string {
	return "parked-switch-" + id
}

// ParkSwitch keeps sw for the first turn (ParkedSwitches) under a fresh id: a pick replaces the parked pick, and a
// row KAS's move made is added.
func (c *Chat) ParkSwitch(sw *EntryModelSwitched) {
	if sw.Reason == "" {
		c.ParkedSwitches = slices.DeleteFunc(c.ParkedSwitches, func(p ParkedSwitch) bool { return p.Reason == "" })
	}
	c.ParkedSwitches = append(c.ParkedSwitches, ParkedSwitch{ID: ids.New(10, ids.StdLower), EntryModelSwitched: *sw})
}

// NextModel is the model the chat's next turn runs on: a pick parked behind a turn, else Model.
func (c *Chat) NextModel() string {
	if c.PendingModel != "" {
		return c.PendingModel
	}
	return c.Model
}

// NextEffort is the effort pick the chat's next turn runs at, in switch_model's terms: a tier parked with a pick,
// else SwitchEffortOff while the chat chose thinking off, else Effort.
func (c *Chat) NextEffort() string {
	if c.PendingEffort != "" {
		return c.PendingEffort
	}
	if c.Thinking == ThinkingOff {
		return string(SwitchEffortOff)
	}
	return c.Effort
}

// ThinkingIsOff reports whether the chat's session runs, or will run, with thinking off:
// the session's report, else the chat's choice, else the model's default. Callers apply
// it only on a toggleable model.
func (c *Chat) ThinkingIsOff(modelDefaultOff bool) bool {
	if c.ThinkingActive != "" {
		return c.ThinkingActive == ThinkingOff
	}
	return c.ThinkingChosenOff(modelDefaultOff)
}

// ThinkingChosenOff is ThinkingIsOff without the session's report, for a model the session does
// not run yet: the chat's choice, else the model's default.
func (c *Chat) ThinkingChosenOff(modelDefaultOff bool) bool {
	if c.Thinking != "" {
		return c.Thinking == ThinkingOff
	}
	return modelDefaultOff
}

// CapEffortForThinkingOff mirrors KAS's cap: with thinking off, xhigh and max run as the
// highest lower tier in the model's vocabulary. Anything else is returned unchanged.
func CapEffortForThinkingOff(level string, levels []SessionEffortLevel) string {
	if level != string(effortXHigh) && level != string(EffortMax) {
		return level
	}
	for _, l := range slices.Backward(levels) {
		if l.ID != string(effortXHigh) && l.ID != string(EffortMax) {
			return l.ID
		}
	}
	return level
}

// ChatHeader is the metadata-only view of a Chat; field order is fieldalignment's.
type ChatHeader struct {
	// Record mirrors Chat's, so History names a record from the list alone.
	Record        RecordID `json:"record,omitempty"`
	Name          string   `json:"name"`
	Model         string   `json:"model,omitempty"`
	ACPSessionID  string   `json:"acp_session_id,omitempty"`
	CurrentModeID string   `json:"current_mode_id,omitempty"`
	// Effort mirrors Chat's: the header is the only projection reaching every chat,
	// and the effort control reads the ACTIVE chat's.
	Effort string `json:"effort,omitempty"`
	// LastTurnOutcome mirrors Chat's for the tab dot; carrier turns are skipped. Never `running`.
	LastTurnOutcome TurnOutcome `json:"last_turn_outcome,omitempty"`
	// EffortActive and EffortLevels mirror Chat's, as Effort does.
	EffortActive string `json:"effort_active,omitempty"`
	// Thinking and ThinkingActive mirror Chat's for the effort slider's Off stop.
	Thinking       string `json:"thinking,omitempty"`
	ThinkingActive string `json:"thinking_active,omitempty"`
	// SecurityProfile mirrors Chat's for the composer's profile pill.
	SecurityProfile string `json:"security_profile,omitempty"`
	// PendingModel and PendingEffort mirror Chat's for the model badge and the pill's card.
	PendingModel  string               `json:"pending_model,omitempty"`
	PendingEffort string               `json:"pending_effort,omitempty"`
	EffortLevels  []SessionEffortLevel `json:"effort_levels,omitempty"`
	// The model and mode vocabulary is a workspace fact (agent.catalog), never here.
	ID                  string `json:"id"`
	CompactionWatermark string `json:"compaction_watermark,omitempty"`
	// PriorACPSessionIDs mirrors Chat's: the retention sweep reads headers only.
	PriorACPSessionIDs []string `json:"prior_acp_session_ids,omitempty"`
	// Run is Chat.Run as the dock and the composer draw it.
	Run RunView `json:"run"`
	// Bot is the Bot's summary; absent on a regular chat.
	Bot       *BotSummary   `json:"bot,omitempty"`
	Usage     Usage         `json:"usage"`
	CreatedAt wirenum.Int64 `json:"created_at"`
	UpdatedAt wirenum.Int64 `json:"updated_at"`
	// ReadPosition is wire-only: EntryLog.ReadPosition of the opened log, 0 when the log is not
	// open. chat.Store fills it; Chat.Header does not.
	ReadPosition   wirenum.Counter `json:"read_position,omitempty"`
	TurnCount      wirenum.Int     `json:"turn_count"`
	SupervisedMode bool            `json:"supervised_mode,omitempty"`
	// MessagingOff mirrors Chat's for the Chat options switch.
	MessagingOff bool `json:"messaging_off,omitempty"`
	// Tangent mirrors Chat's for the merge controls.
	Tangent bool `json:"tangent,omitempty"`
	// Compacting mirrors Chat's for the dock's Compacting row and the Compact controls. Outside Run: the run version
	// does not move with it, so a page takes it from every header.
	Compacting bool `json:"compacting,omitempty"`
}

// SessionChain returns the same set as Chat.SessionChain.
func (h *ChatHeader) SessionChain() []string {
	return sessionChain(h.ACPSessionID, h.PriorACPSessionIDs)
}

// ResumableSession is one stored KAS session the previous-session picker offers (GET
// /api/sessions). Field order is fieldalignment's.
type ResumableSession struct {
	// Record is the row's Chat.Record, which a delete from History names.
	Record    RecordID `json:"record,omitempty"`
	SessionID string   `json:"session_id"`
	Title     string   `json:"title"`
	AgentMode string   `json:"agent_mode,omitempty"`
	// Status is KAS's own session status: idle | failed | waiting_on_user.
	Status string `json:"status,omitempty"`
	// Description is the agent's self-declared focus, present on a minority of rows.
	Description string `json:"description,omitempty"`
	// ChatID names the marotte chat that already owns this session, if any.
	ChatID string `json:"chat_id,omitempty"`
	// Model, CurrentModeID, TurnCount and Credits are the owning chat's header facts, so the History row states
	// them without the chat being open in a tab.
	Model         string        `json:"model,omitempty"`
	CurrentModeID string        `json:"current_mode_id,omitempty"`
	Credits       float64       `json:"credits,omitempty"`
	UpdatedAt     wirenum.Int64 `json:"updated_at"`
	CreatedAt     wirenum.Int64 `json:"created_at,omitempty"`
	TurnCount     wirenum.Int   `json:"turn_count,omitempty"`
	// Bot labels a Bot's row, from its owning chat's header.
	Bot bool `json:"bot,omitempty"`
}

// ReadState is one list read's outcome on GET /api/sessions. Two-valued: an empty list is
// an empty array, so only a failure needs stating.
type ReadState string

const (
	// ReadReady means the list read succeeded; an empty list is a real answer.
	ReadReady ReadState = "ready"
	// ReadUnavailable means the read failed, so the list says nothing.
	ReadUnavailable ReadState = "unavailable"
)

// Values lists ReadState's wire members in declaration order.
func (ReadState) Values() []string {
	return []string{string(ReadReady), string(ReadUnavailable)}
}

// SessionListResponse is the GET /api/sessions reply. The two lists come from separate
// verbs and degrade independently; neither verdict has omitempty, so absence never reads
// as success.
type SessionListResponse struct {
	SessionsState ReadState          `json:"sessions_state"`
	RunsState     ReadState          `json:"runs_state"`
	Sessions      []ResumableSession `json:"sessions"`
	Runs          []WorkflowRun      `json:"runs"`
}

// WorkflowRun is one previous workflow run in GET /api/sessions. Sourced from
// _kiro/workflow/list, NOT session/list, whose workflow rows are STEP sessions that
// report idle whatever the run did.
type WorkflowRun struct {
	// Standing is where a running or paused run stands; absent on a finished run.
	Standing   *RunStanding `json:"standing,omitempty"`
	WorkflowID string       `json:"workflow_id"`
	// Name is what to DISPLAY (RunDisplayName), not the recipe; "" when nothing names the run.
	Name string `json:"name"`
	// WorkflowName is the RECIPE, the only field a per-recipe decision may read:
	// labels rewrite Name, so a rule keyed on it fails OPEN. "" for a prompt-built run.
	WorkflowName string `json:"workflow_name,omitempty"`
	// Status is run-level: paused / completed / failed.
	Status RunStatus `json:"status,omitempty"`
	// ParentChatID is the marotte chat that launched the run, via its session chain.
	ParentChatID string `json:"parent_chat_id,omitempty"`
	// ParentChatName is that chat's name from its stored header, so the History row names it without the chat
	// being open in a tab.
	ParentChatName string `json:"parent_chat_name,omitempty"`
	// EndReason says which bound stopped the run ("overran", "stalled", "orphaned"):
	// KAS reports `cancelled` for a bound and a person alike. In-memory, so a run
	// stopped before a restart falls back to the plain status.
	EndReason string        `json:"end_reason,omitempty"`
	UpdatedAt wirenum.Int64 `json:"updated_at"`
	CreatedAt wirenum.Int64 `json:"created_at,omitempty"`
	StartedAt wirenum.Int64 `json:"started_at,omitempty"`
}

// RunStandingKind says how to read a RunStanding's node.
type RunStandingKind string

// RunStandingKind values: the node is the step running, the watch polling, or the repeat at its cap.
const (
	RunStandingStep      RunStandingKind = "step"
	RunStandingWatch     RunStandingKind = "watch"
	RunStandingPassLimit RunStandingKind = "pass_limit"
)

// Values lists RunStandingKind's wire members in declaration order.
func (RunStandingKind) Values() []string {
	return []string{string(RunStandingStep), string(RunStandingWatch), string(RunStandingPassLimit)}
}

// RunStanding is where a running or paused run stands, from KAS's list row. Node is a bare
// node id; for pass_limit it is the repeat at its cap.
type RunStanding struct {
	Node string          `json:"node"`
	Kind RunStandingKind `json:"kind"`
}
