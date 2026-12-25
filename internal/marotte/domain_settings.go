package marotte

// KiroDefault is kiro-cli's own resolution of a setting marotte leaves unset: the value and the
// configuration layer that set it. An empty Layer is KAS's built-in default, which no layer
// states; LayerName is KAS's display name for Layer.
type KiroDefault struct {
	Value     string `json:"value"`
	Layer     string `json:"layer"`
	LayerName string `json:"layer_name"`
}

// ModelFallback is kiro-cli's fallback for one model, as KAS composes the account's choice over Kiro's own.
// Configured is the model the account chose ("" when it follows Kiro), VendorDefault Kiro's own first
// target ("" when Kiro states none), and ReadOnlyReason "locked", "multiple-targets" or "" when editable.
type ModelFallback struct {
	Model          string `json:"model"`
	Configured     string `json:"configured"`
	VendorDefault  string `json:"vendor_default"`
	ReadOnlyReason string `json:"read_only_reason"`
}

// ModelPicker is the account's synced model picker lists, which KAS holds and Kiro syncs across the account's clients:
// the model ids hidden from the model menu and the ids in the order the user set.
type ModelPicker struct {
	Hidden []string `json:"hidden"`
	Order  []string `json:"order"`
}

// The list names of ModelPicker, as PUT /api/model-picker and DecodeModelPickerSetting name them.
const (
	ModelPickerHidden = "hidden"
	ModelPickerOrder  = "order"
)

// Set replaces the list named list with ids.
func (p *ModelPicker) Set(list string, ids []string) {
	switch list {
	case ModelPickerHidden:
		p.Hidden = ids
	case ModelPickerOrder:
		p.Order = ids
	}
}

// KnowledgeChunking is how KAS cuts an indexed file into passages: Size words each, the last Overlap of them
// repeated at the start of the next.
type KnowledgeChunking struct {
	Size    int `json:"size"`
	Overlap int `json:"overlap"`
}

// SettingLock names the configuration layer whose lock fixes a kiro-cli setting, with its display name.
type SettingLock struct {
	Layer string `json:"layer"`
	Name  string `json:"name"`
}

// DeviceMemory is marotte's presentation of the Memory rows kiro-cli keeps for the signed-in account on this machine
// (memoryMode and memoryReflection at user-local): Mode is "off", "read_only", "read_write" (reflection off) or
// "learn" (read_write with reflection on), and Lock is set while a layer locks either row. kiro-cli's terminal UI
// offers fewer choices over the same two rows.
type DeviceMemory struct {
	Lock *SettingLock `json:"lock"`
	Mode string       `json:"mode"`
}

// The DeviceMemory modes, one per option of the Memory dropdown.
const (
	DeviceMemoryOff       = "off"
	DeviceMemoryReadOnly  = "read_only"
	DeviceMemoryReadWrite = "read_write"
	DeviceMemoryLearn     = "learn"
)

// PctRange is a percentage slider's bounds and step.
type PctRange struct {
	Min  int `json:"min"`
	Max  int `json:"max"`
	Step int `json:"step"`
}

// EffectiveSettings is what GET /api/settings answers: every marotte-owned preference the client
// renders, resolved against config.json rather than echoed from it. The PATCH body is its partial.
// NO FIELD CARRIES omitempty: wiregen then emits a REQUIRED TypeScript field, so the client cannot
// keep a fallback default of its own. Field order is fieldalignment's (strings, then the slice,
// then non-pointers), not topical.
type EffectiveSettings struct {
	// EffortDefaults is kiro-cli's saved effort level per model id (chat.modelDefaults, workspace
	// file over global), the level a chat first opening on that model starts at. Read-only here: a
	// landed effort pick saves it through `kiro-cli settings`, as kiro-cli's own model picker does.
	EffortDefaults map[string]string `json:"effort_defaults"`
	// KiroDefaults is what an UNSET three-state setting resolves to in kiro-cli, keyed by the
	// marotte setting key; a key is absent while that is unknown, and never present for a key the
	// user has set.
	KiroDefaults map[string]KiroDefault `json:"kiro_defaults"`
	// Memory is kiro-cli's device Memory choice, null until the engine has reported a configuration view.
	Memory *DeviceMemory `json:"memory"`
	// AdditionalDirectoriesRefused maps each AdditionalDirectories entry that
	// settings.AgentDirs.Assess refuses at this GET to its reason; it is never stored, and an
	// entry absent from it is granted.
	AdditionalDirectoriesRefused map[string]string `json:"additional_directories_refused"`
	// Theme is "", "dark", "light" or "system". The empty string is a REAL value
	// meaning nothing has been chosen, which the client resolves to the OS
	// preference; it is deliberately not normalised to "system" here, because the
	// client's one-time paint-cache carry-across is reachable only while the
	// server says nothing.
	Theme string `json:"theme"`
	// LastMergeMethod is the PR merge method picked last, in the forge's own
	// spelling, the merge dialog's default where the repository offers it. Empty
	// means nothing picked yet.
	LastMergeMethod string `json:"last_merge_method"`
	// InterruptMode is the composer's default beside a running turn, steer unless queue was chosen.
	InterruptMode InterruptMode `json:"interrupt_mode"`
	// SpecPlanning is "off", "quick" or "full"; default off, matching kiro-cli.
	SpecPlanning string `json:"spec_planning"`
	// WorkValidation, CloudFormationSafetyCheck, AutoRouting and AutoDelegation
	// are "", "on" or "off", and CloudFormationSafetyCheck also "enforce". The empty
	// string is a real value: marotte sends nothing and kiro-cli decides.
	WorkValidation            string `json:"work_validation"`
	CloudFormationSafetyCheck string `json:"cloudformation_safety_check"`
	AutoRouting               string `json:"auto_routing"`
	AutoDelegation            string `json:"auto_delegation"`
	// OutputStyle is a KAS output style id (GET /api/config-template output_styles);
	// "default" is never sent.
	OutputStyle string `json:"output_style"`
	// WorkflowLaunch is "when-asked", "large-tasks" or "delegate-all", KAS's workflowLaunch
	// values; it applies only while WorkflowsEnabled is on.
	WorkflowLaunch string `json:"workflow_launch"`
	// WorkflowCreatorEffort is "" (KAS's creator agent decides) or a KAS effort level for the step that drafts a
	// workflow from a prose request; it applies only while WorkflowsEnabled is on.
	WorkflowCreatorEffort string `json:"workflow_creator_effort"`
	// CodeReviewLaunch is "when-asked", "before-pr" or "autofix", KAS's codeReviewLaunch values; it applies only
	// while CodeReviewEnabled is on.
	CodeReviewLaunch string `json:"code_review_launch"`
	// KnowledgeIndexType is "" (kiro-cli's own, semantic unless its legacy knowledge.json says fast), "fast" or
	// "best": the index a knowledge base added from now on is built as.
	KnowledgeIndexType string `json:"knowledge_index_type"`
	// WorkspaceTrust is the stored engine trust, "trusted" (kiro-cli's default) or "untrusted"; the running engine's
	// own is EngineStatus.Untrusted.
	WorkspaceTrust string `json:"workspace_trust"`
	// CompactionInstructions is what every summary of a chat must follow, "" for none; a stored value
	// CompactInstructionsValid refuses reads as "" and is listed in RejectedKeys.
	CompactionInstructions string `json:"compaction_instructions"`
	// KnowledgeIncludePatterns and KnowledgeExcludePatterns are glob lists matched against a file's path inside the
	// indexed folder; empty is kiro-cli's own (every file of a type it indexes, and no exclusion).
	KnowledgeIncludePatterns []string `json:"knowledge_include_patterns"`
	KnowledgeExcludePatterns []string `json:"knowledge_exclude_patterns"`
	// AgentIgnoreFiles is the ignore-FILE basename list marotte sends kiro-cli,
	// which is what enforces it; marotte runs no matcher of its own. The default is
	// EMPTY (settings.DefaultAgentIgnoreFiles), and an absent key must still not
	// read as the zero value: the panel row is authoritative on write, so a client
	// falling back to an empty list persists that emptiness on the next edit.
	AgentIgnoreFiles []string `json:"agent_ignore_files"`
	// AdditionalDirectories is the stored list of directories beyond the workspace that agents
	// may read and write, default EMPTY. An entry that settings.AgentDirs.Assess refuses stays
	// listed, grants nothing, and is a key of AdditionalDirectoriesRefused.
	AdditionalDirectories []string `json:"additional_directories"`
	// RejectedKeys are the stored keys whose value did not fit, each served as its default; never stored.
	RejectedKeys []string `json:"rejected_keys"`
	// RejectedValues maps each of RejectedKeys to why its stored value was refused, never the
	// value itself; never stored.
	RejectedValues map[string]string `json:"rejected_values"`
	// ModelFallbacks is kiro-cli's fallback for each model it serves, empty until the engine reported a view.
	ModelFallbacks []ModelFallback `json:"model_fallbacks"`
	// ModelPicker is the account's hidden and ordered model lists, null while KAS does not hold them.
	ModelPicker *ModelPicker `json:"model_picker"`
	// HistoryWindowChoices are the hours HistoryWindowHours accepts, ascending; never stored.
	HistoryWindowChoices []int `json:"history_window_choices"`
	// ChatRetentionDays is -1 (keep forever), 0 (delete on close) or a day count.
	// Zero is the most destructive value in the document, so absent must never
	// resolve to it.
	ChatRetentionDays int `json:"chat_retention_days"`
	// HistoryWindowHours is the stored choice, served uncapped; Days kept caps it where it is used.
	HistoryWindowHours int `json:"history_window_hours"`
	// AutoCompactPct is inside AutoCompactPctRange; a stored value outside it reads as
	// settings.DefaultAutoCompactPct and is listed in RejectedKeys.
	AutoCompactPct int `json:"auto_compact_pct"`
	// AutoCompactPctRange is settings.AutoCompactPctRange; never stored.
	AutoCompactPctRange PctRange `json:"auto_compact_pct_range"`
	// CompactionInstructionsMax is MaxCompactInstructionUnits; never stored.
	CompactionInstructionsMax int `json:"compaction_instructions_max"`
	// TerminalCommandTimeoutMs is the shell tool's default timeout in ms; 0 is
	// unset (kiro-cli's 120 s).
	TerminalCommandTimeoutMs int `json:"terminal_command_timeout_ms"`
	// EngineHeapMiB is the agent engine's JavaScript heap limit in MiB; 0 is kiro-cli's default.
	EngineHeapMiB int `json:"engine_heap_mib"`
	// AgentCommandMemoryMiB is the data size limit in MiB on each process of an agent command; 0 is off.
	AgentCommandMemoryMiB int `json:"agent_command_memory_mib"`
	// AgentCommandMemoryDefaultMiB is the limit this machine gets when none is stored; never stored.
	AgentCommandMemoryDefaultMiB int `json:"agent_command_memory_default_mib"`
	// TriggerMaxLiveRuns and TriggerMaxLaunchesPerHour are the fleet caps on triggered runs, 1 to 100, default 3
	// and 6 (settings.TriggerCaps).
	TriggerMaxLiveRuns        int `json:"trigger_max_live_runs"`
	TriggerMaxLaunchesPerHour int `json:"trigger_max_launches_per_hour"`
	// ChatMessageDeliveryLimit caps one agent-to-agent exchange between two chats, 1 to 500, default 50
	// (settings.DefaultChatMessageDeliveryLimit, kiro-cli's own).
	ChatMessageDeliveryLimit int `json:"chat_message_delivery_limit"`
	// KnowledgeMaxFiles caps the files one knowledge base indexes, default 10000, and KnowledgeChunking is its
	// passage shape, default 512 and 128 (settings.DefaultKnowledgeMaxFiles and its siblings, kiro-cli's own).
	KnowledgeMaxFiles int               `json:"knowledge_max_files"`
	KnowledgeChunking KnowledgeChunking `json:"knowledge_chunking"`
	// SettingsEpoch and SettingsRevision are config.json's version (settings.KeySettingsEpoch and
	// KeySettingsRevision), both 0 before the first write and compared epoch first. A config.json
	// written without these keys or restored with lower ones is rewritten at a later version by
	// the next outside-write check that reads it, and a removed one when two consecutive checks
	// find it absent.
	SettingsEpoch    uint64 `json:"settings_epoch"`
	SettingsRevision uint64 `json:"settings_revision"`
	// AutoCompactionEnabled defaults TRUE: off means nothing compacts a chat
	// until the reader presses Compact.
	AutoCompactionEnabled bool `json:"auto_compaction_enabled"`
	// KnowledgeEnabled defaults TRUE, so it is the other key whose zero value is
	// the wrong answer: the index, its REST surface and its UI all predate the
	// switch, so an absent key read as false takes the knowledge tool away from
	// every existing install.
	KnowledgeEnabled bool `json:"knowledge_enabled"`
	// ContentCollection is the stored content-collection choice, default on
	// (settings.DefaultContentCollectionEnabled). An organization's lock
	// overrides what marotte sends, not this value.
	ContentCollection bool `json:"content_collection_enabled"`
	// GuardPayloadLinks defaults to settings.defaultGuardPayloadLinks; no server path
	// reads it.
	GuardPayloadLinks bool `json:"guard_payload_links"`
	// PruneStepLogs defaults to settings.DefaultPruneStepLogs: the step-log prune may remove the oldest finished
	// runs' step sessions while the engine's index writes are slow.
	PruneStepLogs bool `json:"prune_step_logs"`
	// MCPWaitForReady renders waitForReady on every server in KAS's MCP file, so
	// a prompt waits for the servers to settle. Default off.
	MCPWaitForReady bool `json:"mcp_wait_for_ready"`
	// NotificationsEnabled is the push master switch, default off. The per-kind
	// switches below take their defaults from settings.Default*, and those are not
	// uniform either: pr_status and bot_rule are OFF where their siblings are ON. That
	// asymmetry is why the client must not guess any of them.
	NotificationsEnabled bool `json:"notifications_enabled"`
	NotifyAgentFinished  bool `json:"notify_agent_finished"`
	NotifyPRStatus       bool `json:"notify_pr_status"`
	NotifyRunOutcome     bool `json:"notify_run_outcome"`
	NotifySignIn         bool `json:"notify_sign_in"`
	NotifyBotRule        bool `json:"notify_bot_rule"`
	// SupervisedDefault seeds newly created chats; ScheduledAutoApprove decides an unattended run's permission ask at
	// its deadline and BotAutoApprove an automatic Bot turn's, both fail-closed by decision. DebugLogs raises the log
	// level; all four default off. SpecPlanningAskFirst, SteeringReminders, CodeAnalysis, CodeReviewEnabled,
	// ChatMessaging, ChatAwareness, ChatLocalSessions and DefaultV2Enabled default off, as in kiro-cli (DefaultV2Enabled
	// off leaves Default v2 to Kiro's rollout); BackgroundJobs, BackgroundJobsAutoMove and CodeIntelligence default on,
	// as kiro-cli's own client's do. WorkflowsEnabled defaults ON (user's choice, where the TUI's default is off).
	SpecPlanningAskFirst   bool `json:"spec_planning_ask_first"`
	SteeringReminders      bool `json:"steering_reminders_enabled"`
	CodeAnalysis           bool `json:"code_analysis_enabled"`
	CodeIntelligence       bool `json:"code_intelligence_enabled"`
	CodeReviewEnabled      bool `json:"code_review_enabled"`
	BackgroundJobs         bool `json:"background_jobs"`
	BackgroundJobsAutoMove bool `json:"background_jobs_auto_move"`
	DefaultV2Enabled       bool `json:"default_v2_enabled"`
	WorkflowsEnabled       bool `json:"workflows_enabled"`
	ChatMessaging          bool `json:"chat_messaging_enabled"`
	ChatAwareness          bool `json:"chat_awareness_enabled"`
	ChatLocalSessions      bool `json:"chat_local_sessions_enabled"`
	SupervisedDefault      bool `json:"supervised_default"`
	ScheduledAutoApprove   bool `json:"scheduled_auto_approve"`
	BotAutoApprove         bool `json:"bot_auto_approve"`
	DebugLogs              bool `json:"debug_logs"`
	// HighThroughput starts the agent engine with the high throughput Node.js flags, default on.
	HighThroughput bool `json:"high_throughput_optimizations"`
	// ModelFallback defaults on, matching kiro-cli: on, KAS may retry a turn its model refused or
	// could not serve on the next model of its fallback chain, or record why it declined to, except a
	// refusal on Auto, which the withheld KIRO_FEATURE_MODEL_FALLBACK_AUTO_REFUSAL_ENABLED row leaves
	// to kiro-cli's experiment default.
	ModelFallback bool `json:"model_fallback_enabled"`
	// RateLimitRetry lets marotte continue a chat turn that failed on a model throttle by itself, default on.
	RateLimitRetry bool `json:"rate_limit_retry_enabled"`
	// HookStatusShown is kiro-cli's hooks.showStatus as its settings file holds it, default on,
	// which the transcript applies when it draws hook cards. Read-only here: the Experimental
	// switch writes it through PUT /api/kiro-settings.
	HookStatusShown bool `json:"hook_status_shown"`
}

// KiroHookStatusKey is kiro-cli's Show hook status setting, the key EffectiveSettings.HookStatusShown mirrors.
const KiroHookStatusKey = "hooks.showStatus"

// KiroDefaultModelKey is kiro-cli's saved default model, the one a new chat opens on; unset is KAS's own default.
const KiroDefaultModelKey = "chat.defaultModel"
