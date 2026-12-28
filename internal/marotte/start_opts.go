package marotte

import "context"

// --- Persistence ---

// No ChatStore interface: internal/translate, internal/agent and internal/command each declare
// the narrow interface they need of *chat.Store.

// --- Communication ---

// No Broadcaster interface: the one method is declared by internal/chat, internal/forges and
// internal/command's ChatAccess; *agent.Runtime satisfies all three.

// EngineOpts collects what the one kiro-cli engine is spawned with. Every field is engine-wide:
// KAS reads it at initialize or from the environment, so a change applies only after the engine
// restarts. Lifetime is REQUIRED.
//
// There is no MCPServers field. The user's MCP servers reach KAS through its own config file,
// which marotte renders: passing them on session/new would OUTRANK that file and freeze the set
// for the session's lifetime.
type EngineOpts struct {
	// Lifetime bounds the engine PROCESS: cancelling it closes its stdin and signals its tree.
	// REQUIRED (Start refuses nil), and NOT Start's ctx, which bounds only the handshake.
	Lifetime context.Context
	// Background runs fn on a goroutine the runtime waits for at shutdown, reporting false (and
	// running nothing) once it drains. The engine runs its late-reply hooks, close retries and
	// overflow answers on it. Nil runs them on a plain goroutine.
	Background func(fn func()) bool
	// ReapSession removes a KAS session's on-disk state; the engine calls it for a session KAS
	// created whose door was abandoned. Nil reaps nothing.
	ReapSession func(SessionID)
	// IgnoreFiles RESOLVES the ignore-file basenames KAS enforces for the connection, sent as
	// MethodPolicyIgnoreFilesChanged after initialize (CONNECTION-scope). Read at send time, so a
	// settings save during the start is not overwritten. The list leads with
	// settings.AgentIgnoreFloor. NIL or EMPTY sends nothing: `{files: []}` would CLEAR KAS's list.
	IgnoreFiles func(context.Context) []string
	// TerminalTimeout RESOLVES the shell tool's default timeout (0 = unset) for IgnoreFiles'
	// reason. Start reads it before initialize and again after, and sends
	// MethodTerminalSettingsChanged when the two differ. Nil keeps Features.TerminalCommandTimeoutMs.
	TerminalTimeout func(context.Context) int
	// ContentCollection RESOLVES the content-collection value, at initialize and on every live
	// sync. readable false means the settings could not be read: initialize sends the answer
	// anyway, a live sync keeps the value KAS holds. Nil sends both members false at initialize
	// and nothing live.
	ContentCollection func(context.Context) (c ContentCollection, readable bool)
	// StateDir is marotte's own state directory, where the launcher keeps Node's compile cache; empty turns it off.
	StateDir string
	// AgentShell is the internal/agentshell link KAS runs every command it hosts with, passed as SHELL; empty sets no
	// SHELL.
	AgentShell string
	// ExtraArgs are the operator's kiro-cli flags (MAROTTE_KIRO_ACP_ARGS, bridge.ParseACPArgs),
	// appended after marotte's own.
	ExtraArgs []string
	// AuthArgs are the sign-in backend declaration's SpawnArgs, copied from nowhere else, so the
	// declaration alone decides the engine's authentication argv.
	AuthArgs []string
	// Features are the engine half of the Agent-capabilities settings.
	Features EngineFeatures
	// HeapMiB is the JavaScript heap limit in MiB composed into NODE_OPTIONS; 0 adds no flag and
	// leaves kiro-cli's default.
	HeapMiB int
	// AgentMemoryMiB is the data size limit in MiB the agent shell sets on every command KAS hosts
	// (agentshell.DataLimitVar); 0, or no AgentShell, sets none.
	AgentMemoryMiB int
	// SecretStorage declares `_meta.kiro.secretStorage` at initialize, so KAS asks marotte to hold
	// its MCP OAuth credentials. A COMMITMENT: KAS rethrows a store failure into the MCP connect
	// path, so it is set only when the runtime opened a store (internal/secretstore).
	SecretStorage bool
	// Knowledge gates BOTH knowledge rows, the capability that lists the bases in msg0 and the
	// setting that builds the Knowledge tool. It does not reach `_kiro/knowledge`, so the REST
	// surface keeps working with the switch off.
	Knowledge bool
	// DisableTelemetry turns KAS's agent telemetry off at initialize and the Rust binary's toolkit
	// client off in the environment; the zero value leaves both at kiro-cli's default, on.
	DisableTelemetry bool
	// DebugLogs spawns KAS at its debug log level; the zero value leaves kiro-cli's default, info.
	DebugLogs bool
	// HighThroughput runs the agent server through marotte's node launcher (internal/kasnode) when its checks pass;
	// the zero value is kiro-cli's stock launch.
	HighThroughput bool
	// Untrusted spawns kiro-cli with --workspace-trust=untrusted (Settings → Workspace trust) for the whole process;
	// the zero value sends no flag, kiro-cli's default (trusted).
	Untrusted bool
}

// EngineFeatures are the Agent-capabilities settings KAS reads per engine. InfraSafety, AutoRouting and
// AutoDelegation are "" (send nothing, kiro-cli's experiment decides), "on" or "off"; InfraSafety also "enforce".
type EngineFeatures struct {
	InfraSafety    string
	AutoRouting    string
	AutoDelegation string
	// Knowledge is how KAS builds a knowledge base.
	Knowledge KnowledgeTuning
	// TerminalCommandTimeoutMs is the shell tool's default timeout; 0 is unset.
	TerminalCommandTimeoutMs int
	// MessageDeliveryLimit is KAS's sendMessageDeliveryLimit; 0 withholds it.
	MessageDeliveryLimit int
	SteeringReminders    bool
	// CodeAnalysis registers KAS's code index tools (its c2s setting) on every session of the engine.
	CodeAnalysis bool
	// CodeIntelligence registers KAS's code tool on every session of the engine.
	CodeIntelligence bool
	// CodeReview is the engine half of KAS's codeReview gate; SessionFeatures.CodeReview carries the same value.
	CodeReview bool
	// ModelFallback sends KAS's refusal and availability fallback flags.
	ModelFallback bool
}

// KnowledgeTuning is how KAS builds a knowledge base, sent inside the knowledge setting at initialize whether or not
// the agent's Knowledge tool is on, since the Knowledge bases panel indexes either way. A zero member is withheld, so
// kiro-cli's own default applies; Chunking is withheld whole.
type KnowledgeTuning struct {
	IndexType       string
	IncludePatterns []string
	ExcludePatterns []string
	MaxFiles        int
	Chunking        KnowledgeChunking
}

// SessionRole names what a session is for: a chat's, a parentless run's host, or an observer
// pass that reads one answer and closes.
type SessionRole string

// The session roles.
const (
	SessionRoleChat     SessionRole = "chat"
	SessionRoleHost     SessionRole = "host"
	SessionRoleObserver SessionRole = "observer"
)

// SessionOpts collects what one session door sends. KAS persists neither the presets nor the steering, so a load
// sends them again.
type SessionOpts struct {
	// SessionID is the session to load; empty creates one under an id the engine mints.
	SessionID string
	Role      SessionRole
	// Model, Effort and Mode ride session/new's _meta.kiro and are repaired after it; a load
	// re-asserts the effort only.
	Model  string
	Effort string
	Mode   string
	// Thinking is the chat's thinking choice (ThinkingOn, ThinkingOff or empty), asserted after
	// either door when the session reports a different value. Effort is already capped for it.
	Thinking string
	// DeviceMemoryMode is KAS's device memoryMode while MemoryFromDevice, empty while unread (kascap.SessionSpawn).
	DeviceMemoryMode string
	// Presets are the KAS policy-preset ids of the active security profile (policyfile.Profile),
	// sent as _meta.kiro.policyPreset on BOTH doors since KAS persists neither. EMPTY is the Custom
	// profile and withholds the key.
	Presets []string
	// Steering is the chat's client steering, sent on both doors; nil sends no key. Chat sessions
	// only: it carries chat-user guidance a workflow host and an observer have no use for.
	Steering []ClientSteeringDoc
	// CustomAgents are the session-scoped client custom agents, sent on both doors: KAS rebuilds the session's
	// registry from each call's list. A started Bot's chat carries its role; every other session none.
	CustomAgents []ClientCustomAgent
	// AdditionalDirectories are the directories beyond the workspace the session may reach, sent
	// on BOTH doors: KAS adopts the list per call, so a door without it drops them.
	AdditionalDirectories []string
	// CompactionInstructions rides inside compaction beside the threshold; only a chat door sets it.
	CompactionInstructions string
	// Features are the session half of the Agent-capabilities settings; an observer leaves them zero.
	Features SessionFeatures
	// AutoCompactionThreshold is the context use, in percent, at which KAS compacts inside a turn; zero withholds
	// it, so KAS keeps its default (an observer's and a run host's door).
	AutoCompactionThreshold int
	// Supervised sets `autopilot` FALSE after the door, requesting KAS's turn-approval gate.
	Supervised bool
	// DisableAutoCompaction turns KAS's own compaction off for this session. KAS persists it per session, so every
	// chat door sends it either way.
	DisableAutoCompaction bool
	// MemoryFromDevice lets KAS take kiro-cli's device Memory choice (what a door states then is
	// kascap.SessionSpawn.LoadStatesMemory's); the zero value sends memory off. Each door's builder decides it.
	MemoryFromDevice bool
}

// SessionFeatures are the Agent-capabilities settings KAS reads per session. WorkValidation and DefaultV2 are
// "" (kiro-cli decides), "on" or "off".
type SessionFeatures struct {
	// SpecPlan is "" (off), "quick" or "full"; it only changes Autonomous mode.
	SpecPlan       string
	WorkValidation string
	// WorkflowLaunch is the workflowLaunch value the session doors assert where KAS offers the
	// option; empty asserts nothing.
	WorkflowLaunch string
	// WorkflowCreatorEffort is the effort level of the step KAS runs to draft a workflow; empty sends none.
	WorkflowCreatorEffort string
	// CodeReviewLaunch is When to review, empty while CodeReview is off: both doors send it as settings.codeReview.launch,
	// and the doors and the heal assert it where KAS offers codeReviewLaunch at another value.
	CodeReviewLaunch string
	// Workflows gives the agent its workflow tools; the zero value withholds them.
	Workflows bool
	// Messaging is KAS's sessionToolsMessaging switch; KAS delivers only between sessions that both have it on. It
	// is pushed to resident sessions live (agent's ensureChatMessaging), so it stays out of the session-door
	// fingerprint.
	Messaging bool `json:"-"`
	// Awareness is KAS's sessionToolsAwareness switch, which gives the session the tools that list and search others.
	Awareness bool
	// LocalSessions is KAS's sessionToolsLocal switch, which gives the session create_session for a new session on the
	// same engine. KAS reads it only on session/new and session/load, so it is in the fingerprint.
	LocalSessions        bool
	SpecAskClarification bool
	// BackgroundJobs is KAS's universalBackgroundTool switch: on, KAS hosts the session's commands and moves a command
	// still running after 60 s into a background job, unless BackgroundJobsAutoMove is off.
	BackgroundJobs bool
	// BackgroundJobsAutoMove is KAS's autoMoveToBackground, read only with BackgroundJobs on.
	BackgroundJobsAutoMove bool
	// DefaultV2 is KAS's vibeToDefaultV2Routing: on, a session asking for Default runs Default v2.
	DefaultV2 string
	// CodeReview is the session half of KAS's codeReview gate.
	CodeReview bool
}

// AssertedOptions are the session config options the doors assert, by configId, each with its wanted value; an empty
// value asserts nothing. The key set is the same for every SessionFeatures.
func (f *SessionFeatures) AssertedOptions() map[string]string {
	return map[string]string{
		ConfigOptionWorkflowLaunch:   f.WorkflowLaunch,
		ConfigOptionCodeReviewLaunch: f.CodeReviewLaunch,
	}
}

// No ACPSession interface: internal/agent declares the session contract at its consumer.
// EngineOpts and SessionOpts stay here as types internal/bridge decodes.

// --- HTTP ---

// No RouteHandler interface: only internal/server consumes it, so it is declared there as
// routeHandler; internal/agent exports RouteRegistrar for the one value it hands out.

// No PushService interface: internal/agent and internal/server each declare the methods they use;
// internal/forges notifies through *agent.Runtime (PRNotifier).
