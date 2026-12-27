package agent

// ACP method name constants, centralised so a protocol rename is one edit.

// v3 (KAS) `_kiro/*` notification names; the unhandled ones are noopMethods.
const (
	methodV3MCPStatus            = "_kiro/mcp/status"                        // consolidated MCP server state (connected/failed/oauth)
	methodV3MCPResetServer       = "_kiro/mcp/resetServer"                   // C→A request: reconnect a server in one session; {sessionId, serverName, startOAuth?} → {success}
	methodKiroMCPOAuthCompleted  = "_kiro/mcp/oauthCompleted"                // A→C notification: a mid-session re-auth ended; {serverName, success, oauthFlowId}
	methodKiroMCPIdPSignIn       = "_kiro/mcp/identityProvider/signIn"       // C→A request, no session: {} → {success} once the organization sign-in completed, or its error
	methodKiroMCPIdPSignOut      = "_kiro/mcp/identityProvider/signOut"      // C→A request, no session: {} → {success}; also cancels a sign-in in progress
	methodV3SessionsChanged      = "_kiro/sessions/changed"                  // session inventory diff (no client consumer on v3)
	methodV3SpecPhaseCheckpoint  = "_kiro/spec/phaseCheckpoint"              // A→C notification: {sessionId, featureName, phase, artifactPath} per accepted in-process spec-document write (spec_checkpoint.go)
	methodV3RateLimit            = "_kiro/error/rate_limit"                  // {sessionId, message}
	methodV3CustomAgentNotFound  = "_kiro/customAgent/not_found"             // {sessionId, requestedAgent, fallbackAgent}
	methodV3CustomAgentConfigErr = "_kiro/customAgent/config_error"          // {sessionId, path, error}
	methodV3SystemNotify         = "_kiro/system/notify"                     // {level, message} → system_notice (see init_errors.go)
	methodV3Governance           = "_kiro/governance/state"                  // org/account feature-flag policy → governance_state SSE + GET /api/governance (HandleGovernanceState)
	methodV3ToolsDidChange       = "_kiro/tools/didChange"                   // recognised-ignored (tool catalog; marotte fetches via REST)
	methodV3SteeringDocs         = "_kiro/steering/documents_changed"        // consumed for configIssues (GET /api/steering/issues)
	methodV3ProgressiveContext   = "_kiro/progressive_context/items_changed" // the engine's skills/steering catalog moved → kiro_docs_changed SSE
	methodV3Powers               = "_kiro/powers/items_changed"              // installed Powers moved: re-render the legacy block, broadcast powers_changed
	methodV3CodeReferences       = "_kiro/code_references"                   // licensed-code attributions → per-turn chip (HandleCodeReferences)
	methodKiroConfigurationState = "_kiro/configuration/state"               // the engine declares configurationState; Settings' kiro_defaults
	methodKiroConfigurationGet   = "_kiro/configuration/getState"            // C→A request: {observer, roots?} → the same composed view; the picker's custom agents
	methodKiroConfigurationSet   = "_kiro/configuration/set"                 // C→A request: {krn, value, layer} → {setting}; a refusal carries data {reason: locked|notGranted|unavailable, layer}
)

// KAS's command sandbox status, engine-global and pushed to every local session, and the MCP refusal that
// _kiro/governance/state's features.mcpEnabled and disabledReason already carry whole.
const (
	methodKiroSandboxStatus         = "_kiro/sandbox/status"          // A→C notification: {sessionId, status, backend?, reason?, fsMode?, networkMode?, mcpSandboxed?}
	methodKiroMCPGovernanceDisabled = "_kiro/mcp/governance_disabled" // A→C notification: {sessionId, reason}
)

// KAS's MCP client-secret requests, C→A and session-less, advertised only with _meta.kiro.secretStorage declared:
// KAS stores the secret through _kiro/secret/store and reconnects every running server with that url and clientId.
const (
	methodKiroMCPSetClientSecret   = "_kiro/mcp/oauth/setClientSecret"   //nolint:gosec // G101: ACP method name; {url, clientId, clientSecret, authorizationServer?} → {success}
	methodKiroMCPClearClientSecret = "_kiro/mcp/oauth/clearClientSecret" //nolint:gosec // G101: ACP method name; {url, clientId} → {success}
)

// KAS native Cedar policy methods: list/explain are observer-pass requests for the read-only
// view; presets/stores is sessionless (a sessionId is -32602); changed/error are notifications.
// policy/check is never used: it raises a real session/request_permission. explain raises none.
const (
	methodV3PermissionsList           = "_kiro/permissions/list"           // C→A request: {sessionId, scope?} → {rules[]}
	methodV3PermissionsExplain        = "_kiro/permissions/explain"        // C→A request: {sessionId, capability|toolId, resource?} → {effect, matchedRule?, scope, source, isExplicitAsk}
	methodKiroPermissionsPresetStores = "_kiro/permissions/presets/stores" // C→A request: {workspaceRoots?: absolute paths} → {stores: [{scope, workspaceRoot?, file, read}]}
	methodV3PolicyChanged             = "_kiro/policy/changed"             // A→C notification: {sessionId, status, errors?}
	methodV3PolicyError               = "_kiro/policy/error"               // A→C notification: {sessionId, errors[]}
)

// v3 request names outside the notification set: openExternalUrl and compaction/select are A→C (bridge_v3_hostreq.go,
// compaction_select.go), the others C→A on the engine.
const (
	methodKiroOpenExternalURL  = "_kiro/openExternalUrl"   // A→C request: {url} — open a URL for the user (MCP OAuth); needs the openExternalUrl client capability
	methodKiroCompactionSelect = "_kiro/compaction/select" // A→C request: {compactionId, budget, items, pinned, …} → decline | select; needs the compactionSelect client capability
	methodKiroGetUsage         = "_kiro/account/getUsage"  // C→A request: account/subscription usage; needs the authenticated profile
	methodKiroCodeIntel        = "_kiro/codeIntelligence"  // C→A request: code-intelligence status/init (subcommand param); needs the session opted in via initialize _meta.kiro.settings
)

// The code index's verbs, served while the engine's c2s setting is on; a refusal is -32000.
const (
	methodKiroCodeIndexStatus      = "_kiro/codeIntelligence/indexStatus" // A→C notification: {sessionId, workspaceRoot, store {state, summary? {files, functions}}, build? {buildId, state, phase, message, reason?, detail?}}
	methodKiroCodeIndexStartBuild  = "_kiro/codeIntelligence/startBuild"  // C→A request: {sessionId, analysisScope?} → {buildId, workspaceRoot, analysisScope, status}
	methodKiroCodeIndexCancelBuild = "_kiro/codeIntelligence/cancelBuild" // C→A request: {sessionId, buildId?} → {status: canceled|not-running}
)

// methodKiroInAppNotificationsChanged needs the inAppNotifications client capability and kiro-cli's
// in_app_notifications flag.
const methodKiroInAppNotificationsChanged = "_kiro/inAppNotifications/changed" // A→C notification: {notifications: [{notificationId, severity, content, learnMoreUrl?}]}

// A session's background jobs, live only with kiro-cli's job shell on (settings.universalBackgroundTool).
const (
	methodKiroJobUpdate        = "_kiro/job/update"          // A→C notification: {sessionId, id, kind, description, status, startedAt, endedAt?}
	methodKiroJobCancel        = "_kiro/job/cancel"          // C→A request: {sessionId, jobId} → {jobs: [{jobId, wasRunning, confirmed}]}
	methodKiroJobOutput        = "_kiro/job/output"          // C→A request: {sessionId, jobId, lines?: 1..1000} → {status, lines[], gap?: {at}}
	methodKiroToolContentChunk = "_kiro/tools/content_chunk" // A→C notification: {sessionId, toolCallId, content: {type: content, content: {type: text, text}}}; needs streamingShellContent
)

// methodKiroSessionNotify is the notification KAS's `send_message` builtin raises:
// `{sessionId, callerSessionId, message, severity, workflowId?, nodeId?}`. `message` is the only
// carrier of a step's question (KAS's pause detail is empty); a `session/prompt` to
// callerSessionId reroutes into the run.
const methodKiroSessionNotify = "_kiro/session/notify"

// KAS's filesystem verbs, each gated on `clientCapabilities.fs._meta.kiro.<name>`. Undeclared,
// KAS runs the same operation unconfined. Read/write stay undeclared so
// fs/{read,write}_text_file keeps its guardrails.
const (
	methodKiroFSStat          = "_kiro/fs/stat"
	methodKiroFSReadDirectory = "_kiro/fs/read_directory"
	methodKiroFSDelete        = "_kiro/fs/delete"
)

// KAS credential-storage requests, A→C only (client→agent returns -32603), built only when
// initialize declares `_meta.kiro.secretStorage`. KAS fails that MCP connect on any get, store or
// delete error (a get error reads "Sign-in for <server> could not be read from the secret store"),
// so a miss answers null, KAS's "no credential yet", never an error.
const (
	methodKiroSecretGet    = "_kiro/secret/get"
	methodKiroSecretStore  = "_kiro/secret/store"  //nolint:gosec // G101: ACP method name, not a credential
	methodKiroSecretDelete = "_kiro/secret/delete" //nolint:gosec // G101: ACP method name, not a credential
)

// KAS's spec editor-context pulls, A→C, `{sessionId}`, sent before each non-continuation turn of a spec,
// quick-spec or bug-fix session under a 250 ms budget. KAS keeps `path` / `paths` only when the result is an
// object holding that key; null counts as a rejected pull.
const (
	methodKiroWorkspaceActiveFile = "_kiro/workspace/active_file"
	methodKiroWorkspaceOpenFiles  = "_kiro/workspace/currently_open_files"
)

// `_kiro/spec/*` is deliberately unwired: its invoke verbs drive fire-and-forget turns with no turn-end signal.

// KAS memory verbs, session-less engine requests: list {limit 1..1000, cursor?, scopes?,
// memoryTypes?, query?, sort?, sortDirection?} → {memories, nextCursor?, total, counts}, of which
// marotte sends only limit and cursor, since it reads the whole capped store and filters it itself;
// get/update → {memory}; delete → {id, title}. changed is A→C and
// sessionless, {total, counts{byType, byScope}}, sent after any change to the store, debounced 250 ms.
// getSyncStatus {} → {state, reason?, lastSyncAt?, pending?}; syncStatus is A→C and sessionless, the
// same status whenever it moves. _kiro/memory/sync is not wired: it can rewrite the local store, and
// KAS pulls on its own.
const (
	methodKiroMemoryList          = "_kiro/memory/list"
	methodKiroMemoryGet           = "_kiro/memory/get"
	methodKiroMemoryUpdate        = "_kiro/memory/update"
	methodKiroMemoryDelete        = "_kiro/memory/delete"
	methodKiroMemoryChanged       = "_kiro/memory/changed"
	methodKiroMemoryGetSyncStatus = "_kiro/memory/getSyncStatus"
	methodKiroMemorySyncStatus    = "_kiro/memory/syncStatus"
)

// KAS code review verbs, live only while the connection's codeReview setting is on (else -32000 with data.reason
// CODE_REVIEW_NOT_ENABLED). list {nextToken?} → {reviews[], nextToken?} is connection-wide; get {reviewId} →
// {review, iteration, findings[]}. changed is A→C, {sessionId, reviewId, status, iteration, ...}, sent when one
// session's review moves.
const (
	methodKiroCodeReviewList    = "_kiro/codeReview/list"
	methodKiroCodeReviewGet     = "_kiro/codeReview/get"
	methodKiroCodeReviewChanged = "_kiro/codeReview/changed"
)

// KAS gateway key verbs, connection-level: setKey {url, key} and removeKey {url} → {} write kiro-cli's key file and
// push _kiro/governance/state to every local session. A key holding a control character other than tab or a
// character above U+00FF is -32602; a key file kiro-cli cannot read or write is -32000 with data.errorType
// GatewayKeyFileUnreadableError or GatewayKeyFileUnwritableError.
const (
	methodKiroGatewaySetKey    = "_kiro/gateway/setKey"
	methodKiroGatewayRemoveKey = "_kiro/gateway/removeKey"
)

// KAS memory import and export, session-less too.
const (
	methodKiroMemoryGetImportPrompt = "_kiro/memory/getImportPrompt" // {} → {prompt}
	methodKiroMemoryImport          = "_kiro/memory/import"          // {content: JSONL} → {totalLines, added[], duplicates[], skipped[], failed[]}
	methodKiroMemoryPreviewImport   = "_kiro/memory/previewImport"   // import's params and answer; applies nothing, added[] has no id
	methodKiroMemoryExport          = "_kiro/memory/export"          // {} → {format: "jsonl", content: JSONL, recordCount}
)

// keyContent is the text key of fs/read_text_file's answer and of the memory update and import params.
const keyContent = "content"

// KAS knowledge methods. _kiro/knowledge is dispatched by `subcommand` with no sessionId (the
// global store). The two indexing notifications fire only for a custom agent's own bases.
const (
	methodKiroKnowledge                  = "_kiro/knowledge"                   // C→A request: {subcommand, ...} → {success, entries?/message?}
	methodKiroKnowledgeIndexingStarted   = "_kiro/knowledge/indexingStarted"   // A→C: {sessionId, name, fileCount}
	methodKiroKnowledgeIndexingCompleted = "_kiro/knowledge/indexingCompleted" // A→C: {sessionId, name, status: success|failed, itemCount?}
	methodKiroConfigTemplate             = "_kiro/config/template"             // C→A request (2.14+): {} → {modes:{availableModes,currentModeId}, configOptions[]} — session-less catalog
	// workspacePaths is a required array; anything else fails -32603 "not iterable".
	methodKiroWorkflowList    = "_kiro/workflow/list"    // C→A request: {workspacePaths[]} → {runs[]}
	methodKiroWorkflowInspect = "_kiro/workflow/inspect" // C→A request: {workflowId} → {workflowId, state, nodePlan}
)

// The nine workflow lifecycle notifications, KAS's KIND_TO_METHOD table. Payloads carry
// `parentSessionId` when parented and no top-level `sessionId` except node_start (the step's).
// They arrive on the launching chat's bridge.
const (
	methodWFRunStart     = "_kiro/workflow/run_start"     // {workflowId, workflowName, inputs, nodeTree[], parentSessionId?}
	methodWFRunComplete  = "_kiro/workflow/run_complete"  // {workflowId, status, finalState}
	methodWFNodeStart    = "_kiro/workflow/node_start"    // {workflowId, nodeId, nodePath[], type, agentName?, sessionId?, iteration?, branchId?}
	methodWFNodeComplete = "_kiro/workflow/node_complete" // {workflowId, nodeId, nodePath[], status, artifacts?, capturedOutput?, failureReason?}
	methodWFNodePaused   = "_kiro/workflow/node_paused"   // {workflowId, nodeId, nodePath[], reason} — note `reason`, not `pauseReason`
	// The heal reads `pauseDetail` ({class, code, occurredAt}), not the reason prose KAS re-renders
	// for parallel branches. Absent for an interruption, permanent failure or need-input park.
	methodWFPaused        = "_kiro/workflow/paused"         // {workflowId, pauseReason, pauseDetail?}
	methodWFLoopIteration = "_kiro/workflow/loop_iteration" // {workflowId, loopId, iteration, stopConditionMet}
	methodWFWatchPoll     = "_kiro/workflow/watch_poll"     // {workflowId, nodeId, nodePath[], outcome, at}
	methodWFStepsQueued   = "_kiro/workflow/steps_queued"   // {workflowId, pendingSteps[], resolution?}
)

// C→A workflow verbs beyond list/inspect. listRecipes' `source` is the launch key
// (`bundled://<name>` or a *.workflow.json path). new requires `parentSessionId` (kiro-cli 2.21.4);
// marotte sends the run host session's id, which then routes all nine lifecycle frames and
// supplies the workspace roots and model/effort fallbacks. invoke is fire-and-forget; cancel
// and resume act at node boundaries.
const (
	methodKiroWorkflowListRecipes = "_kiro/workflow/listRecipes"
	methodKiroWorkflowNew         = "_kiro/workflow/new"
	methodKiroWorkflowInvoke      = "_kiro/workflow/invoke"
	methodKiroWorkflowCancel      = "_kiro/workflow/cancel"
	// The only verb that removes a run from `_kiro/workflow/list`; cancel only settles a status.
	methodKiroWorkflowDelete = "_kiro/workflow/delete"
	methodKiroWorkflowResume = "_kiro/workflow/resume"
	// Stops the run by cancelling its in-flight turn (KAS pauseAbortController). cancel's
	// `targetStatus` is never sent, so a stop records the same status whichever door was used.
	methodKiroWorkflowPause = "_kiro/workflow/pause"

	// Resets a failed or aborted run's failed and aborted nodes plus ancestors; KAS loads an
	// unregistered run itself (0.66.22). Resetting zero nodes succeeds.
	methodKiroWorkflowRetry = "_kiro/workflow/retry"

	// marotte narrows this to a step-status update; `replace_remaining` is not wired. marotte sends a
	// `nodeId` only for a repeat paused at maxIterations, though KAS also ends any paused step by `nodeId`.
	methodKiroWorkflowUpdate = "_kiro/workflow/update"

	// The recipe catalog changed; GET /api/recipes stays the one reader.
	methodKiroWorkflowRecipesChanged = "_kiro/workflow/recipes_changed"
)

// KAS hook methods: list/setEnabled are session-less engine requests gated on v2Hooks, didChange a
// notification. triggerHook and executeHook are deliberately absent: naming one makes it reachable.
const (
	methodKiroHooksList       = "_kiro/hooks/list"       // C→A request: {workspacePaths?,trigger?,toolId?,includeDisabled?} → {hooks[]}
	methodKiroHooksSetEnabled = "_kiro/hooks/setEnabled" // C→A request: {hookId, enabled} → {success, code?, error?}
	methodKiroHooksDidChange  = "_kiro/hooks/didChange"  // A→C notification: {sessionId, hooks[]}, hooks[] being that session's projection (file plus agent-profile hooks)
	// A→C notification: {sessionId}, sent after a session/cancel so the client stops the hook commands it runs for
	// KAS (executeHook). marotte runs none, so it is a noop method.
	methodKiroHooksCancel = "_kiro/hooks/cancel"
)

// KAS Infrastructure-Safety notifications fire only with the infrastructureSafety capability and
// an AWS governance flag. No set RPC exists.
const (
	methodV3SafetyPropertiesChg = "_kiro/safety/propertiesChanged" // A→C notification → safety_properties SSE
	methodV3SafetyStatusChanged = "_kiro/safety/statusChanged"     // A→C notification → safety_status SSE
)

// Terminal methods: v3 uses snake_case terminal/wait_for_exit.
const (
	methodTermPrefix      = "terminal/"
	methodTermCreate      = "terminal/create"
	methodTermOutput      = "terminal/output"
	methodTermRelease     = "terminal/release"
	methodTermWaitForExit = "terminal/wait_for_exit"
	methodTermKill        = "terminal/kill"
)

// KAS persistent sandbox verbs, connection-level (environments.go). changed is A→C, sent only to a client declaring
// environmentChanges: {kind: sandbox, availability: available, sandboxes[]} or {..., unavailable, reason, message}.
const (
	methodKiroEnvironmentChanged       = "_kiro/environment/changed"
	methodKiroEnvironmentCreate        = "_kiro/environment/create_sandbox"
	methodKiroEnvironmentResume        = "_kiro/environment/resume_sandbox"
	methodKiroEnvironmentStop          = "_kiro/environment/stop_sandbox"
	methodKiroEnvironmentDelete        = "_kiro/environment/delete_sandbox"
	methodKiroEnvironmentUpdate        = "_kiro/environment/update_sandbox"
	methodKiroEnvironmentStartSSH      = "_kiro/environment/start_ssh_session"
	methodKiroEnvironmentNetworkConfig = "_kiro/environment/get_network_configuration"
)
