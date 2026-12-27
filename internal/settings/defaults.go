// Defaults and the known-keys set for marotte's `<configDir>/config.json`. A PATCH refuses a key
// outside KnownKeys; an editor save keeps it and warns.

package settings

import (
	"log/slog"
	"slices"
	"strings"
)

// Settings key names. Reference these instead of bare string literals.
const (
	KeyAgentIgnoreFiles = "agent_ignore_files"

	// KeyAdditionalDirectories lists the directories beyond the workspace that agents may read
	// and write (AgentDirs owns which entries are granted). Default empty.
	KeyAdditionalDirectories = "additional_directories"

	// KeyChatRetentionDays is three states: -1 keeps every chat, 0 deletes at close, N keeps N
	// days. A dropped key falls back to the 7-day default, hence PATCH merges, never replaces.
	KeyChatRetentionDays = "chat_retention_days"

	// KeyPruneStepLogs lets the step-log prune remove the oldest finished runs' step sessions while kiro-cli's
	// index writes are slow (agent's step-log prune owns when). Days kept does not gate it.
	KeyPruneStepLogs = "prune_step_logs"

	// KeyHistoryWindowHours is how many hours a closed chat stays in the sidebar's History, one of
	// historyWindowChoices; HistoryWindow caps it at Days kept.
	KeyHistoryWindowHours = "history_window_hours"

	KeyDebugLogs            = "debug_logs"
	KeyNotificationsEnabled = "notifications_enabled"

	// KeyLastMergeMethod is the PR merge method last picked (forge spelling), the merge dialog's
	// next default when the repository offers it. Empty means none picked.
	KeyLastMergeMethod = "last_merge_method"

	KeyNotifyAgentFinished = "notify_agent_finished"
	KeyNotifyPRStatus      = "notify_pr_status"
	KeyNotifyRunOutcome    = "notify_run_outcome"
	KeyNotifySignIn        = "notify_sign_in"
	KeyNotifyBotRule       = "notify_bot_rule"
	KeySupervisedDefault   = "supervised_default"

	// KeySecurityProfile is the stored policyfile profile id new chats, observer passes and parentless run
	// hosts open with while it names a known profile; an unset or unknown value is no saved choice, which
	// agent.securityPresets and agent.runPresets each resolve to their own default.
	KeySecurityProfile = "security_profile"

	// KeyScheduledAutoApprove lets a scheduled or triggered run's tool requests be approved instead
	// of refused after the unattended budget; a triggered run can read text other people wrote. Off
	// by default, and its own switch: unattended consent must be chosen, not inherited. The key
	// keeps its name so a saved value keeps working.
	KeyScheduledAutoApprove = "scheduled_auto_approve"

	// KeyBotAutoApprove lets an automatic Bot turn's tool requests be approved once instead of refused after the
	// unattended budget; a rule's prompt can carry text other people wrote. Off by default, its own switch.
	KeyBotAutoApprove = "bot_auto_approve"

	// keyTriggerMaxLiveRuns and keyTriggerMaxLaunchesPerHour cap every event rule's triggered runs together: the
	// runs live at once and the runs started in any rolling hour (TriggerCaps). Over a cap, events wait queued.
	keyTriggerMaxLiveRuns        = "trigger_max_live_runs"
	keyTriggerMaxLaunchesPerHour = "trigger_max_launches_per_hour"

	// KeyKnowledgeEnabled reaches the agent per spawn under _meta.kiro.settings; it defaults TRUE.
	KeyKnowledgeEnabled  = "knowledge_enabled"
	KeyGuardPayloadLinks = "guard_payload_links"

	// KeyContentCollectionEnabled lets model requests be used by AWS for service
	// improvement. Default on, as in kiro-cli; an organization's lock overrides it.
	// Sent at initialize and pushed live through _kiro/contentCollection/settings_changed.
	KeyContentCollectionEnabled = "content_collection_enabled"

	// KeyMCPWaitForReady makes KAS hold each prompt until every enabled MCP server
	// has settled. It reaches the agent through the rendered KAS MCP file, not the
	// spawn, so a flip is live at the next prompt of every open chat. Default off.
	KeyMCPWaitForReady = "mcp_wait_for_ready" //nolint:gosec // G101: a settings key ("MCPWait" reads as "pw"), not a credential

	// KeyAutoCompactionEnabled and KeyAutoCompactPct are the chat compaction
	// policy internal/agent's autoCompactionPolicy reads. Both ride the session
	// door, so a change reaches a chat at its next session/load.
	KeyAutoCompactionEnabled = "auto_compaction_enabled"
	KeyAutoCompactPct        = "auto_compact_pct"
	// KeyCompactionTrim declares compactionSelect at initialize, so it is an engine
	// setting (a restart applies it); default off, as in kiro-cli's own client.
	KeyCompactionTrim = "compaction_trim_enabled"

	// The Agent capabilities that ride KAS's doors, resolved by internal/agent's sessionFeatures and engineFeatures
	// (values in agent_features.go). KeyWorkValidation, KeyCloudFormationSafety, KeyAutoRouting and KeyAutoDelegation
	// are three-state: empty sends nothing, so kiro-cli's own experiment decides; KeyCloudFormationSafety also takes
	// "enforce". KeyModelFallback sends KAS's refusal and availability fallback flags as true or false, on by default
	// as in kiro-cli. KeyCodeAnalysis and KeyCodeIntelligence are engine settings (a restart applies them), the second
	// on by default as in kiro-cli's own client; KeyBackgroundJobs is a session-door one (open chats reload onto it),
	// and KeyBackgroundJobsAutoMove is read only while it is on.
	KeySpecPlanning           = "spec_planning"
	KeySpecPlanningAskFirst   = "spec_planning_ask_first"
	KeySteeringReminders      = "steering_reminders_enabled"
	KeyCodeAnalysis           = "code_analysis_enabled"
	KeyCodeIntelligence       = "code_intelligence_enabled"
	KeyBackgroundJobs         = "background_jobs"
	KeyBackgroundJobsAutoMove = "background_jobs_auto_move"
	// KeyDefaultV2 is a session-door setting; off withholds KAS's routing setting rather than stating false.
	KeyDefaultV2 = "default_v2_enabled"
	// KeyCodeReview rides the connection and the session door from one value: a restart applies the engine half, a
	// reload the session half.
	KeyCodeReview           = "code_review_enabled"
	KeyWorkflowsEnabled     = "workflows_enabled"
	KeyChatMessaging        = "chat_messaging_enabled"
	KeyChatAwareness        = "chat_awareness_enabled"
	KeyChatLocalSessions    = "chat_local_sessions_enabled"
	KeyWorkValidation       = "work_validation"
	KeyCloudFormationSafety = "cloudformation_safety_check"
	KeyAutoRouting          = "auto_routing"
	KeyAutoDelegation       = "auto_delegation"
	KeyModelFallback        = "model_fallback_enabled"
	// KeyRateLimitRetry lets marotte continue a chat turn that failed on a model throttle by itself, default on
	// (internal/agent's scheduleContinue); turning it off ends every waiting continue.
	KeyRateLimitRetry = "rate_limit_retry_enabled"
	// KeyModelFallbackSeeded lists the models whose account fallback marotte no longer fills with Kiro's default
	// (internal/agent's seedModelFallbacks): it filled the row once, or found one already chosen.
	KeyModelFallbackSeeded = "model_fallback_seeded"
	// KeyHeldKiroSettings maps each kiro-cli setting a governance lock pins to the user's own value, which the lift
	// restores (internal/server's heldKiroPrefs): null for no value, "" for one kiro-cli could not report.
	KeyHeldKiroSettings = "held_kiro_settings"
	// KeyWorkflowLaunch is asserted at the session doors as KAS's workflowLaunch option, and
	// read only while KeyWorkflowsEnabled is on.
	KeyWorkflowLaunch = "workflow_launch"
	// KeyCodeReviewLaunch is asserted at the session doors as KAS's codeReviewLaunch option, and read only while
	// KeyCodeReview is on.
	KeyCodeReviewLaunch = "code_review_launch"
	// KeyWorkflowCreatorEffort is the effort of the step KAS runs to draft a workflow from a prose request, sent in
	// the session doors' workflows object and read only while KeyWorkflowsEnabled is on; empty sends nothing.
	KeyWorkflowCreatorEffort = "workflow_creator_effort"
	// KeyChatMessageDeliveryLimit caps one agent-to-agent exchange between two chats (KAS's
	// sendMessageDeliveryLimit), sent at initialize, so it applies when the engine restarts.
	KeyChatMessageDeliveryLimit = "chat_message_delivery_limit"
	// The Knowledge base indexing settings (knowledge_tuning.go), sent in the initialize block's knowledge object, so
	// each applies when the engine restarts.
	KeyKnowledgeIndexType       = "knowledge_index_type"
	KeyKnowledgeIncludePatterns = "knowledge_include_patterns"
	KeyKnowledgeExcludePatterns = "knowledge_exclude_patterns"
	KeyKnowledgeMaxFiles        = "knowledge_max_files"
	KeyKnowledgeChunking        = "knowledge_chunking"
	// KeyOutputStyle, a KAS output style id, rides each chat prompt as _meta.kiro.outputStyle.
	// KeyTerminalCommandTimeoutMs is the shell tool's default timeout (0 = KAS's
	// 120 s), sent at initialize and pushed live to the engine.
	KeyOutputStyle              = "output_style"
	KeyTerminalCommandTimeoutMs = "terminal_command_timeout_ms"

	// KeyEngineHeapMiB is the agent engine's JavaScript heap limit in MiB: 0 (the default) adds no flag and leaves
	// kiro-cli's own, otherwise ValidEngineHeapMiB's range. It applies when the engine restarts.
	KeyEngineHeapMiB = "engine_heap_mib"

	// KeyHighThroughput starts the agent server on kiro-cli's bundled Node.js with internal/kasnode's flags, default
	// ON (defaultHighThroughput); off is kiro-cli's stock engine. It applies when the engine restarts.
	KeyHighThroughput = "high_throughput_optimizations"

	// KeyTheme is "dark" | "light" | "system" ("system" is a stored choice; absent resolves to
	// system at the client). The browser's localStorage copy is a pre-paint hint this value
	// overwrites.
	KeyTheme = "theme"

	// KeySettingsEpoch and KeySettingsRevision stamp the document's version: Update owns both, and
	// a PATCH may set neither.
	KeySettingsEpoch    = "settings_epoch"
	KeySettingsRevision = "settings_revision"
)

// There is no notify_permission key: a permission ask blocks the turn, so its notice cannot
// be silenced (push.TestPermissionKindHasNoSettingsKey). The master switch still covers it.

// DefaultChatRetentionDays is the default for chat_retention_days: -1 forever, 0 delete on
// close, N purge after N days. The purge treats <= 0 as no purge. GET
// /api/settings resolves it, so the client carries no copy.
const DefaultChatRetentionDays = 7

// DefaultPruneStepLogs is ON: a step bucket that slows every index write slows the whole app.
const DefaultPruneStepLogs = true

// DefaultAgentIgnoreFiles is the default for agent_ignore_files: EMPTY (other Kiro clients
// apply no workspace ignore file; AgentIgnoreFloor is sent regardless). Non-nil, so it marshals [].
func DefaultAgentIgnoreFiles() []string {
	return []string{}
}

// defaultAdditionalDirectories is the default for additional_directories: EMPTY, so agents
// reach only the workspace until the user grants more. Non-nil, so it marshals [].
func defaultAdditionalDirectories() []string {
	return []string{}
}

// KnownKeys is the set of marotte-managed config.json keys; PATCH refuses others and an editor
// save warns about them. kiro-cli's own settings (cli.json) are not in it. There is no
// model_effort key: effort is per chat (Chat.Effort), seeded by kiro-cli's chat.modelDefaults.
var KnownKeys = map[string]struct{}{
	KeyAgentIgnoreFiles:         {},
	KeyAdditionalDirectories:    {},
	KeyAutoCompactionEnabled:    {},
	KeyAutoCompactPct:           {},
	KeyCompactionTrim:           {},
	KeyAutoDelegation:           {},
	KeyAutoRouting:              {},
	KeyChatRetentionDays:        {},
	KeyPruneStepLogs:            {},
	KeyCloudFormationSafety:     {},
	KeyDebugLogs:                {},
	KeyEngineHeapMiB:            {},
	KeyHighThroughput:           {},
	KeyWorkspaceTrust:           {},
	KeyHistoryWindowHours:       {},
	KeyInterruptMode:            {},
	KeyOutputStyle:              {},
	KeySpecPlanning:             {},
	KeySpecPlanningAskFirst:     {},
	KeySteeringReminders:        {},
	KeyCodeAnalysis:             {},
	KeyCodeIntelligence:         {},
	KeyBackgroundJobs:           {},
	KeyBackgroundJobsAutoMove:   {},
	KeyDefaultV2:                {},
	KeyCodeReview:               {},
	KeyCodeReviewLaunch:         {},
	KeyTerminalCommandTimeoutMs: {},
	KeyWorkValidation:           {},
	KeyWorkflowsEnabled:         {},
	KeyChatMessaging:            {},
	KeyChatAwareness:            {},
	KeyChatLocalSessions:        {},
	KeyChatMessageDeliveryLimit: {},
	KeyWorkflowLaunch:           {},
	KeyWorkflowCreatorEffort:    {},
	KeyGuardPayloadLinks:        {},
	KeyHeldKiroSettings:         {},
	KeyKnowledgeEnabled:         {},
	KeyKnowledgeIndexType:       {},
	KeyKnowledgeIncludePatterns: {},
	KeyKnowledgeExcludePatterns: {},
	KeyKnowledgeMaxFiles:        {},
	KeyKnowledgeChunking:        {},
	KeyModelFallback:            {},
	KeyModelFallbackSeeded:      {},
	KeyRateLimitRetry:           {},
	KeyContentCollectionEnabled: {},
	KeyLastMergeMethod:          {},
	KeyMCPWaitForReady:          {},
	KeyNotificationsEnabled:     {},
	KeyNotifyAgentFinished:      {},
	KeyNotifyPRStatus:           {},
	KeyNotifyRunOutcome:         {},
	KeyNotifySignIn:             {},
	KeyNotifyBotRule:            {},
	KeySupervisedDefault:        {},
	KeyScheduledAutoApprove:     {},
	KeyBotAutoApprove:           {},
	KeySecurityProfile:          {},
	KeySettingsEpoch:            {},
	KeySettingsRevision:         {},
	KeyTheme:                    {},

	keyTriggerMaxLiveRuns:        {},
	keyTriggerMaxLaunchesPerHour: {},
}

// ownerKeys are the KnownKeys only marotte's page may write, because each widens what an agent reaches without
// asking; a program's settings write naming one is refused.
var ownerKeys = map[string]struct{}{
	// The profile new chats, observer passes and parentless run hosts open with.
	KeySecurityProfile: {},
	// Unattended approval of a scheduled or triggered run's tool requests.
	KeyScheduledAutoApprove: {},
	// Unattended approval of an automatic Bot turn's tool requests.
	KeyBotAutoApprove: {},
	// Whether a new chat starts with its review gate on.
	KeySupervisedDefault: {},
	// The directories beyond the workspace an agent may read and write.
	KeyAdditionalDirectories: {},
	// Whether repository .kiro content, ignore files and workspace MCP servers load into the engine.
	KeyWorkspaceTrust: {},
}

// OwnerKeysIn lists the ownerKeys among keys, sorted.
func OwnerKeysIn(keys []string) []string {
	var owned []string
	for _, k := range keys {
		if _, ok := ownerKeys[k]; ok {
			owned = append(owned, k)
		}
	}
	slices.Sort(owned)
	return owned
}

// OwnerOnlyText is the refusal of a program's write naming the owner keys owned.
func OwnerOnlyText(owned []string) string {
	return strings.Join(owned, ", ") + " can be changed only from marotte's page; a program cannot change them"
}

// UnknownKeys returns the keys outside KnownKeys in input order, nil when all are known.
func UnknownKeys(keys []string) []string {
	var unknown []string
	for _, k := range keys {
		if _, ok := KnownKeys[k]; !ok {
			unknown = append(unknown, k)
		}
	}
	return unknown
}

// WarnUnknownKeys logs one warning counting UnknownKeys(keys), never naming one (a key is the writer's own text),
// and returns them. source identifies the call site.
func WarnUnknownKeys(keys []string, source string) []string {
	unknown := UnknownKeys(keys)
	if len(unknown) > 0 {
		slog.Warn("settings: unknown keys in write",
			"source", source,
			"unknown_count", len(unknown))
	}
	return unknown
}
