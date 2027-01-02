package settings

// The names of the settings that code beside their struct (marotte.GeneralSettings and its siblings) speaks of: in a
// rule, as the reason of an engine restart, or in a log line.
const (
	KeyInterruptMode     = "interrupt_mode"
	KeyDebugLogs         = "debug_logs"
	KeyContentCollection = "content_collection_enabled"

	KeySpecPlanning             = "spec_planning"
	KeyWorkValidation           = "work_validation"
	KeyDefaultV2                = "default_v2"
	KeyCloudFormationSafety     = "cloudformation_safety_check"
	KeyAutoRouting              = "auto_routing"
	KeyAutoDelegation           = "auto_delegation"
	KeyOutputStyle              = "output_style"
	KeyWorkflowLaunch           = "workflow_launch"
	KeyWorkflowCreatorEffort    = "workflow_creator_effort"
	KeyCodeReviewLaunch         = "code_review_launch"
	KeyAgentIgnoreFiles         = "agent_ignore_files"
	KeyTerminalCommandTimeoutMs = "terminal_command_timeout_ms"
	KeyChatMessageDeliveryLimit = "chat_message_delivery_limit"
	KeySteeringReminders        = "steering_reminders_enabled"
	KeyCodeAnalysis             = "code_analysis_enabled"
	KeyCodeIntelligence         = "code_intelligence_enabled"
	KeyCodeReview               = "code_review_enabled"
	KeyModelFallback            = "model_fallback_enabled"
	KeyWorkflowsEnabled         = "workflows_enabled"
	KeyChatLocalSessions        = "chat_local_sessions_enabled"
	KeyRateLimitRetry           = "rate_limit_retry_enabled"

	KeyEngineHeapMiB         = "engine_heap_mib"
	KeyAgentCommandMemoryMiB = "agent_command_memory_mib"
	KeyHighThroughput        = "high_throughput_optimizations"

	KeyKnowledgeEnabled         = "knowledge_enabled"
	KeyKnowledgeIndexType       = "knowledge_index_type"
	KeyKnowledgeIncludePatterns = "knowledge_include_patterns"
	KeyKnowledgeExcludePatterns = "knowledge_exclude_patterns"
	KeyKnowledgeMaxFiles        = "knowledge_max_files"
	KeyKnowledgeChunking        = "knowledge_chunking"

	KeyAutoCompactionEnabled  = "auto_compaction_enabled"
	KeyAutoCompactPct         = "auto_compact_pct"
	KeyCompactionInstructions = "compaction_instructions"
	KeyChatRetentionDays      = "chat_retention_days"
	KeyPruneStepLogs          = "prune_step_logs"
	KeyNightlyBackup          = "nightly_backup"
	KeyHistoryWindowHours     = "history_window_hours"

	KeyWorkspaceTrust        = "workspace_trust"
	KeyAdditionalDirectories = "additional_directories"
	KeySecurityProfile       = "security_profile"
	KeyBotAutoApprove        = "bot_auto_approve"
	KeyBotsByAgents          = "bots_by_agents_enabled"
	KeySupervisedDefault     = "supervised_default"
	KeyBrowseRoots           = "browse_roots"
	KeyBridgeEnv             = "bridge_env"
	KeyACPArgs               = "acp_args"
	KeyToolCatalogURL        = "tool_catalog_url"

	keyVapidSubject = "vapid_subject"
)

// The sections by which marotte deletes.
const (
	sectionChats   = "chats"
	sectionBackups = "backups"
)

// The version of the settings, which the server counts and nobody writes.
const (
	KeySettingsEpoch    = "settings_epoch"
	KeySettingsRevision = "settings_revision"
)

// What marotte remembers beside the settings (Store.Remember). A PATCH takes the first two; the others never leave the
// server.
const (
	KeyTheme           = "theme"
	KeyLastMergeMethod = "last_merge_method"
	// KeyModelFallbackSeeded lists the models whose account fallback marotte no longer fills with Kiro's default
	// (internal/agent's seedModelFallbacks): it filled the row once, or found one already chosen.
	KeyModelFallbackSeeded = "model_fallback_seeded"
	// KeyHeldKiroSettings maps each kiro-cli setting a governance lock pins to the user's own value, which the lift
	// restores (internal/server's heldKiroPrefs): null for no value, "" for one kiro-cli could not report.
	KeyHeldKiroSettings = "held_kiro_settings"
)

// Who changed a setting, for the history. There is no sign-in yet that would name a person.
const (
	ByPage    = "page"
	ByProgram = "program"
)
