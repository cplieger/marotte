package marotte

import "github.com/cplieger/go/httpwire"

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

// The settings lie in these seven groups, one row of marotte.db each. No field carries omitempty, so wiregen emits
// required TypeScript fields and a chosen "off" is stored as such. A choice that follows kiro-cli is "" until the user
// makes one.

// GeneralSettings are the settings of marotte itself.
type GeneralSettings struct {
	// InterruptMode is what a message sent while a turn runs does, for a send that names no mode of its own.
	InterruptMode InterruptMode `json:"interrupt_mode"`
	// GuardPayloadLinks asks before a link that carries data is opened. No server path reads it.
	GuardPayloadLinks bool `json:"guard_payload_links"`
	// ContentCollection lets AWS use model requests for service improvement. An organization's lock overrides what
	// marotte sends, not this value.
	ContentCollection bool `json:"content_collection_enabled"`
	DebugLogs         bool `json:"debug_logs"`
}

// AgentSettings are the agent's capabilities.
type AgentSettings struct {
	// SpecPlanning is "off", "quick" or "full".
	SpecPlanning string `json:"spec_planning"`
	// WorkValidation, DefaultV2, CloudFormationSafetyCheck, AutoRouting and AutoDelegation are "" (kiro-cli
	// decides), "on" or "off"; CloudFormationSafetyCheck also takes "enforce", which blocks a change that breaks a
	// rule until the user allows it.
	WorkValidation            string `json:"work_validation"`
	DefaultV2                 string `json:"default_v2"`
	CloudFormationSafetyCheck string `json:"cloudformation_safety_check"`
	AutoRouting               string `json:"auto_routing"`
	AutoDelegation            string `json:"auto_delegation"`
	// OutputStyle is an id of GET /api/config-template output_styles; "default" is never sent, and kiro-cli reads one
	// it does not serve as default.
	OutputStyle string `json:"output_style"`
	// WorkflowLaunch is "when-asked", "large-tasks" or "delegate-all". It and WorkflowCreatorEffort apply only while
	// WorkflowsEnabled is on.
	WorkflowLaunch string `json:"workflow_launch"`
	// WorkflowCreatorEffort is the effort of the step that drafts a workflow from a request, "" for kiro-cli's own.
	WorkflowCreatorEffort string `json:"workflow_creator_effort"`
	// CodeReviewLaunch is "when-asked", "before-pr" or "autofix"; it applies only while CodeReviewEnabled is on.
	CodeReviewLaunch string `json:"code_review_launch"`
	// AgentIgnoreFiles are the names of the ignore files kiro-cli enforces beside .kiroignore.
	AgentIgnoreFiles []string `json:"agent_ignore_files"`
	// TerminalCommandTimeoutMs is the shell tool's default timeout, 0 for kiro-cli's 120 s.
	TerminalCommandTimeoutMs int `json:"terminal_command_timeout_ms"`
	// ChatMessageDeliveryLimit caps one agent-to-agent exchange between two chats.
	ChatMessageDeliveryLimit int  `json:"chat_message_delivery_limit"`
	SpecPlanningAskFirst     bool `json:"spec_planning_ask_first"`
	SteeringReminders        bool `json:"steering_reminders_enabled"`
	CodeAnalysis             bool `json:"code_analysis_enabled"`
	CodeIntelligence         bool `json:"code_intelligence_enabled"`
	CodeReviewEnabled        bool `json:"code_review_enabled"`
	BackgroundJobs           bool `json:"background_jobs"`
	// BackgroundJobsAutoMove is read only while BackgroundJobs is on.
	BackgroundJobsAutoMove bool `json:"background_jobs_auto_move"`
	WorkflowsEnabled       bool `json:"workflows_enabled"`
	ChatMessaging          bool `json:"chat_messaging_enabled"`
	ChatAwareness          bool `json:"chat_awareness_enabled"`
	ChatLocalSessions      bool `json:"chat_local_sessions_enabled"`
	// ModelFallback lets kiro-cli retry a turn that its model refused or could not serve on the next model of its
	// fallback chain, except a refusal on Auto, which stays kiro-cli's.
	ModelFallback bool `json:"model_fallback_enabled"`
	// RateLimitRetry lets marotte continue a chat turn that failed on a model throttle by itself.
	RateLimitRetry bool `json:"rate_limit_retry_enabled"`
	// MCPWaitForReady holds each prompt until every enabled MCP server has settled. It reaches kiro-cli through the
	// rendered MCP file, so a change holds at the next prompt of every open chat.
	MCPWaitForReady bool `json:"mcp_wait_for_ready"`
}

// SettingsFault is why marotte cannot go by its settings.
type SettingsFault string

// The faults. The first two end by themselves, and SettingsShut with a restart.
const (
	SettingsFine    SettingsFault = ""
	SettingsUnread  SettingsFault = "unread"
	SettingsUnsaved SettingsFault = "unsaved" // the question for a yes, as on a full disk
	SettingsShut    SettingsFault = "shut"    // the file is not open
)

// EngineSettings apply when the agent engine restarts.
type EngineSettings struct {
	// AgentCommandMemoryMiB is the data size limit of each process of an agent command, 0 for none, null for what this
	// machine gives (EffectiveSettings.AgentCommandMemoryDefaultMiB).
	AgentCommandMemoryMiB *httpwire.Null[int] `json:"agent_command_memory_mib"`
	// EngineHeapMiB is the engine's JavaScript heap limit, 0 for kiro-cli's own.
	EngineHeapMiB int `json:"engine_heap_mib"`
	// HighThroughput starts the engine on kiro-cli's bundled Node.js with internal/kasnode's flags.
	HighThroughput bool `json:"high_throughput_optimizations"`
}

// KnowledgeSettings say how kiro-cli indexes and searches the Knowledge bases.
type KnowledgeSettings struct {
	// KnowledgeIndexType is "fast", "best" or "" for kiro-cli's own: what a base added from now on is built as.
	KnowledgeIndexType string `json:"knowledge_index_type"`
	// KnowledgeIncludePatterns and KnowledgeExcludePatterns are globs over a file's path inside the indexed folder.
	KnowledgeIncludePatterns []string          `json:"knowledge_include_patterns"`
	KnowledgeExcludePatterns []string          `json:"knowledge_exclude_patterns"`
	KnowledgeChunking        KnowledgeChunking `json:"knowledge_chunking"`
	// KnowledgeMaxFiles caps the files one base indexes.
	KnowledgeMaxFiles int  `json:"knowledge_max_files"`
	KnowledgeEnabled  bool `json:"knowledge_enabled"`
}

// ChatSettings say how chats are compacted, kept and saved.
type ChatSettings struct {
	// CompactionInstructions is what every summary of a chat must follow, "" for none.
	CompactionInstructions string `json:"compaction_instructions"`
	// AutoCompactPct is inside EffectiveSettings.AutoCompactPctRange.
	AutoCompactPct int `json:"auto_compact_pct"`
	// ChatRetentionDays is -1 (keep forever), 0 (delete on close) or a day count.
	ChatRetentionDays int `json:"chat_retention_days"`
	// HistoryWindowHours is how long a closed chat stays in the sidebar's History, as chosen; Days kept caps it where
	// it is used.
	HistoryWindowHours int `json:"history_window_hours"`
	// AutoCompactionEnabled off means nothing compacts a chat until the reader presses Compact.
	AutoCompactionEnabled bool `json:"auto_compaction_enabled"`
	// PruneStepLogs lets the step-log prune remove the oldest finished runs' step sessions while the engine's index
	// writes are slow. Days kept does not gate it.
	PruneStepLogs bool `json:"prune_step_logs"`
	// NightlyBackup makes a backup of the chats each night.
	NightlyBackup bool `json:"nightly_backup"`
}

// NotificationSettings are the push switches; NotificationsEnabled off silences every kind. A permission ask blocks the
// turn, so it has no switch of its own.
type NotificationSettings struct {
	NotificationsEnabled bool `json:"notifications_enabled"`
	NotifyAgentFinished  bool `json:"notify_agent_finished"`
	NotifyPRStatus       bool `json:"notify_pr_status"`
	NotifyRunOutcome     bool `json:"notify_run_outcome"`
	NotifySignIn         bool `json:"notify_sign_in"`
	NotifyBotRule        bool `json:"notify_bot_rule"`
	NotifyBotSetup       bool `json:"notify_bot_setup"`
	// VapidSubject is the contact in the signature of each push, "" for marotte's own.
	VapidSubject string `json:"vapid_subject"`
}

// SecuritySettings widen what an agent reaches without asking, so only a person changes them, on marotte's page.
type SecuritySettings struct {
	// WorkspaceTrust is "trusted" or "untrusted": whether repository .kiro content, ignore files and workspace MCP
	// servers load into the engine. It applies when the engine restarts; the running engine's own is
	// EngineStatus.Untrusted.
	WorkspaceTrust string `json:"workspace_trust"`
	// AdditionalDirectories are the folders beyond the workspace that agents may read and write. One that
	// settings.AgentDirs.Assess refuses stays listed and grants nothing.
	AdditionalDirectories []string `json:"additional_directories"`
	// BrowseRoots are more folders that the file browser shows, and no agent.
	BrowseRoots []string `json:"browse_roots"`
	// BridgeEnv names variables of marotte's own environment that pass to kiro-cli, agent commands, git and ssh though
	// their names look like a credential's.
	BridgeEnv []string `json:"bridge_env"`
	// ACPArgs are more flags for `kiro-cli acp`, separated by spaces.
	ACPArgs string `json:"acp_args"`
	// ToolCatalogURL is where the catalog of tools comes from, "" for marotte's own. It applies when marotte restarts.
	ToolCatalogURL string `json:"tool_catalog_url"`
	// SupervisedDefault starts a new chat with its review gate on.
	SupervisedDefault bool `json:"supervised_default"`
	// BotAutoApprove approves an automatic Bot turn's tool request once, instead of refusing it after its wait.
	BotAutoApprove bool `json:"bot_auto_approve"`
	// BotsByAgents lets an agent in a chat create, change and start Bots, which go on after the chat is closed.
	BotsByAgents bool `json:"bots_by_agents_enabled"`
}

// EffectiveSettings is what GET /api/settings answers: the settings, and what the page needs beside them. The PATCH
// body is the settings, Theme and LastMergeMethod, as many as change.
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
	// settings.AgentDirs.Assess refuses at this GET to its reason; an entry absent from it is granted.
	AdditionalDirectoriesRefused map[string]string `json:"additional_directories_refused"`
	// ToolCatalogURLPending: marotte has started with another ToolCatalogURL than the saved one.
	ToolCatalogURLPending bool `json:"tool_catalog_url_pending"`
	// RejectedValues maps each of RejectedKeys to why its stored value was refused, never the value itself.
	RejectedValues map[string]string `json:"rejected_values"`
	// TimeZone is what the nightly backup and the Bots' rules go by, "" for ServerTimeZone.
	TimeZone string `json:"time_zone"`
	// BackupHour is when the nightly backup is due in it, and BackupsNightly and BackupsByHand are how many of the chats'
	// stay.
	BackupHour     int `json:"backup_hour"`
	BackupsNightly int `json:"backups_nightly"`
	BackupsByHand  int `json:"backups_by_hand"`
	// ServerTimeZone names the zone of the server's own clock.
	ServerTimeZone string `json:"server_time_zone"`
	// Confirmed is false while somebody has to look at the settings and say yes (POST /api/settings/confirm): until then
	// marotte deletes nothing by age or number, shares no content and starts no agent. A PATCH does not take it.
	Confirmed bool `json:"confirmed"`
	// SettingsFault is why marotte cannot go by its settings, "" while it can. What is here is then from before, or the
	// standard, and nothing can be saved or confirmed.
	SettingsFault SettingsFault `json:"settings_fault"`
	// ModelPicker is the account's hidden and ordered model lists, null while KAS does not hold them.
	ModelPicker *ModelPicker `json:"model_picker"`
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
	// RejectedKeys are the stored keys whose value no longer passes, each served as its default.
	RejectedKeys []string `json:"rejected_keys"`
	// ModelFallbacks is kiro-cli's fallback for each model it serves, empty until the engine reported a view.
	ModelFallbacks []ModelFallback `json:"model_fallbacks"`
	// HistoryWindowChoices are the hours HistoryWindowHours accepts, ascending.
	HistoryWindowChoices []int `json:"history_window_choices"`
	AgentSettings
	KnowledgeSettings
	SecuritySettings
	ChatSettings
	GeneralSettings
	EngineSettings
	// AutoCompactPctRange is what AutoCompactPct accepts.
	AutoCompactPctRange PctRange `json:"auto_compact_pct_range"`
	// CompactionInstructionsMax is MaxCompactInstructionUnits.
	CompactionInstructionsMax int `json:"compaction_instructions_max"`
	// AgentCommandMemoryMiB takes the place of the one in EngineSettings: the limit in force.
	AgentCommandMemoryMiB int `json:"agent_command_memory_mib"`
	// AgentCommandMemoryDefaultMiB is the limit this machine gets when none is stored.
	AgentCommandMemoryDefaultMiB int `json:"agent_command_memory_default_mib"`
	// SettingsEpoch and SettingsRevision are the version of the settings, compared epoch first: when marotte started,
	// in milliseconds, and how many saves there have been since.
	SettingsEpoch    uint64 `json:"settings_epoch"`
	SettingsRevision uint64 `json:"settings_revision"`
	NotificationSettings
	// HookStatusShown is kiro-cli's hooks.showStatus as its settings file holds it, default on,
	// which the transcript applies when it draws hook cards. Read-only here: the Experimental
	// switch writes it through PUT /api/kiro-settings.
	HookStatusShown bool `json:"hook_status_shown"`
}

// KiroHookStatusKey is kiro-cli's Show hook status setting, the key EffectiveSettings.HookStatusShown mirrors.
const KiroHookStatusKey = "hooks.showStatus"

// KiroDefaultModelKey is kiro-cli's saved default model, the one a new chat opens on; unset is KAS's own default.
const KiroDefaultModelKey = "chat.defaultModel"

// MovedVariable is an environment variable whose job a setting does now, and the place of that on the page.
type MovedVariable struct {
	Name  string `json:"name"`
	Place string `json:"place"`
}
