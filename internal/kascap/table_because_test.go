package kascap

import "testing"

// because is why marotte sends or withholds each table row's key, by rowID: what it buys,
// what breaks without it, and where the handler lives. Mandatory (TestEveryDeclHasABecause);
// one that restates the key counts as missing.
var because = map[string]string{
	"capability.resolvesSteeringCommands": `WITHHELD on purpose. KAS reads clientMeta.resolvesSteeringCommands at every
non-agent-initiated prompt and, unless it is true, activates the manual or
auto steering document a leading /<name> names for that turn. marotte relies on
that native activation (the slash menu lists those documents), so sending true
would turn every /<steering> into prose the model reads.`,
	"object.notifications": `WITHHELD on purpose. notifications.documentsChanged !== false gates
_kiro/steering/documents_changed, which marotte consumes for each steering
document's configIssues (the /docs badges). Withholding the object keeps the
default, on.`,
	"capability.openExternalUrl": `_meta.kiro.openExternalUrl opts into KAS's _kiro/openExternalUrl
request (open a URL for the user, e.g. an MCP OAuth page).
openExternalUrl advertises that we can open a URL for the user; KAS (v3) gates
its _kiro/openExternalUrl request on it (proactively opening an MCP server's
OAuth page — the client surfaces a clickable banner, no auto-open; see
agent/bridge_v3_hostreq.go).`,
	"capability.infrastructureSafety": `_meta.kiro.infrastructureSafety opts into KAS's Infrastructure-Safety
gate for infrastructure-as-code tool calls. It is NOT dormant on individual
accounts: initialize installs the gate (on a hooks-enabled engine) when this
capability is declared AND the monitor is on, and the monitor reads the client's
infraSafetyMonitor setting when one is sent, else the kiroInfraSafetyMonitor
experiment, which AWS has ramped on for individual accounts (measured on
2.27.0's "Active experiments" log line). marotte sends no infraSafetyMonitor, so
the experiment decides. Required for the gate's statusChanged/propertiesChanged
notifications to surface (translate/safety.go); infraSafetyEnforce can block
infra-as-code writes. Distinct from supervised mode (KAS's autopilot gate).`,
	"capability.userInput": `_meta.kiro.userInput opts into KAS's _kiro/userInput request (2.14+):
the agent's structured questions (plan-mode clarifications, spec
gates) arrive as answerable A→C requests with full option metadata
(descriptions, recommended, sub-options) instead of being flattened
into permission prompts — and free-form questions are SURFACED
instead of silently skipped (without the capability KAS advances
past them). Handled by translate/user_input.go; answered via the
user_input_response command.`,
	"capability.mcpElicitation": `SENT: it tells KAS this client answers _kiro/mcp/elicitation
(translate.HandleElicitationCreate), the same key-plus-handler pairing kiro-cli's
own TUI declares, and it is true in every engine state like userInput. KAS reads
it only for a session it relays to a cloud sandbox: attachedClientChannelFor
then hands the session a requestElicitation that forwards the sandbox's MCP ask
here, and promptAdmitted stamps mcpElicitationRespond on a forwarded user
prompt, so the sandbox asks instead of declining the ask itself with a notify.
A local session's ask reaches _kiro/mcp/elicitation ungated either way.`,
	"capability.textSearch": `_meta.kiro.textSearch makes KAS send every grep_search to
_kiro/search/text_search (agent/bridge_kiro_search.go, internal/kirosearch).
Without it KAS runs its bundled rg, rejects rg's exit 2 (an unreadable path
anywhere) and its 30 s budget, and falls back to a Node walker with no time
limit and no cancel, which held workflow steps for 20 to 142 minutes.`,
	"capability.findFiles": `_meta.kiro.findFiles makes KAS send every file_search to
_kiro/search/find_files, answered by marotte's bounded rg listing. Without it
KAS runs rg --files (no --follow) and keeps an exit 2 that still listed files;
any other failure falls back to a Node walk that stops after 30 s and returns
the partial listing it found.`,
	"capability.backgroundProcesses": `_meta.kiro.backgroundProcesses opts into KAS's background-process tools
(list_processes, get_process_output and a start/stop tool) over marotte's
terminal handlers (agent/agent_terminal.go). From 2.28 each start holds
terminal/wait_for_exit open for the process's life, a stop is terminal/kill then
up to 3 s for the exit then terminal/release, a session dispose releases every
live one, and the model-visible terminalId is marotte's id. Without process
tools the agent cannot run a dev server or a watcher without blocking its turn
on a foreground command.

From 2.27.0 it is the FALLBACK: the backgroundExecution session-door setting
outranks it and selects the engine's control_process class over the same
client-terminal executor. This key answers only for a session whose resolved
backgroundExecution is false, such as the steps of a run persisted with false
before that row existed, which would otherwise get no process tools.`,
	"capability.knowledge": `_meta.kiro.knowledge gates getKnowledgeListing into the system prompt,
i.e. it tells the agent WHICH knowledge bases are indexed (four lines
per base, undefined when none). marotte ships the knowledge UI, so the
index exists and /knowledge works — the agent just could not see what
was in it.

GATED since 2026-08, on marotte's own knowledge_enabled setting. The
control used to write kiro-cli's chat.enableKnowledge, which measured as
unable to reach a running chat at all (on the 2.19.2 bundle: zero occurrences of
cli.json, kiro-cli/settings, readSettingsFile and loadCliSettings), so the switch in
Settings → General appeared to turn knowledge off and did nothing. It
now drives this key and the setting below, which are the two KAS reads.

Engine-wide: it rides initialize, so a change applies after the agent engine
restarts. It does not affect the knowledge PANEL: handleKnowledge
consults neither this key nor the setting, so _kiro/knowledge lists and
edits the store whatever the switch says. That split is the intent — the
switch decides what the AGENT can reach, not what a person can.`,
	"capability.telemetryEnabled": `_meta.kiro.telemetryEnabled is the only switch for KAS's own agent telemetry
(clientTelemetryEnabled, default true; an enterprise profile without usage
analytics also turns it off). KAS under kiro-cli acp reads neither kiro-cli's
telemetry.enabled in cli.json nor KIRO_TELEMETRY_ENABLED; the TUI forwards that
variable through this same capability. Measured on 2.28.0: cli.json at false
logged only "[AgentTelemetry] Initialized", while this key at false logged
"Telemetry disabled by user preference". So marotte resolves the Data sharing
switch (kiro-cli's telemetry.enabled, the organization's telemetry lock, or
KIRO_DISABLE_TELEMETRY / Q_DISABLE_TELEMETRY in marotte's environment, which
KAS also ignores) when the engine starts. KAS reads it at initialize only, so a change applies
after the agent engine restarts.`,
	"capability.secretStorage": `_meta.kiro.secretStorage opts into KAS's AcpSecretStorage: it then asks
the client to HOLD the MCP OAuth credentials it derives (the DCR result,
the token set, the PKCE verifier, a confidential client's secret) via
_kiro/secret/{get,store,delete}, and it advertises
_kiro/mcp/oauth/{set,clear}ClientSecret only then.
KAS keeps only an in-process memory copy and has no file of its own, so
without this flag the store is never constructed and every engine start
re-runs discovery and a fresh POST /register — measured, and measured to
stop at zero DCRs once a stored blob is replayed. Answered by
agent/bridge_v3_secret.go against internal/secretstore. Declaring it is a
COMMITMENT: KAS rethrows a client-side store/delete failure into the MCP
connect path, so the engine lane and every session lane must answer them.

Which is why it is CONDITIONAL rather than a literal true. The store is
best-effort (no configDir, or a mode internal/secretstore cannot verify as
0600, leaves it nil), and declaring the capability over a nil store made
every MCP OAuth connect fail on the -32603 from secretStoreResult — worse
than not offering it, because undeclared merely costs one DCR per engine start.
The engine owner reads the store at spawn (EngineOpts.SecretStorage); a false here
means KAS never asks, so the unanswerable request is never made.`,
	"capability.configurationState": `SENT on the engine's initialize, so KAS pushes _kiro/configuration/state:
per setting, the composed value and the layer that won (experiment allocation,
KIRO_FEATURE_* env, knowledge.json, organization). The connection view is what a
new session resolves for a key marotte withholds; GET /api/settings shows it as a
three-state setting's Default (agent.kiroDefaultKeys). A constant: the one engine
always wants the view, and a session view echoes values marotte itself sent.`,
	"object.hooks": `hooks opts into KAS's v2 hook engine, so _kiro/hooks/list|setEnabled|triggerHook
serve the hooks dashboard and the workspace's user-authored .kiro/hooks/*.json
hooks autofire on their triggers during an agent turn or a workflow step. In v2
mode KAS loads the hook files and runs runCommand hooks internally; it does not
call back the client to run autofired hooks. A constant on the one engine. See
agent/hooks.go.`,
	"setting.codeIntelligence": `SENT from "Code intelligence" (code_intelligence_enabled, default on, as
kiro-cli's own client sends it: its TUI maps chat.enableCodeIntelligence, on unless
false, onto this key; KAS's own default is off). Value-gated, so off is a stated
false. While on, KAS adds its code tool to every session with no language-server
precondition: symbol search, file outlines and structural search and rewrite run on
tree-sitter, and an installed language server plus the lsp.json the init writes
(agent/code_intel.go) adds navigation, references, rename and diagnostics. The tool's
description and schema, about 4.7 KB, ride every model request while on. KAS refuses
the init on an engine spawned off, so the init gate reads the running engine's value.
Restart-only, like every connection row.`,
	"setting.knowledge": `_meta.kiro.settings.knowledge is the THIRD part of the knowledge
gate, and without it the other two are decoration.
isSettingEnabled(settings, "knowledge") treats an absent key as
false, and that is the sole gate on KAS constructing its Knowledge
TOOL. So before this key: chat.enableKnowledge made the index
exist, _meta.kiro.knowledge told the agent WHAT was indexed, and
no tool existed to read it. marotte shipped the whole knowledge UI,
the REST surface, the progress polling and a system-prompt listing
over a store the agent could not query, silently in both
directions (no error, no -32601).

GATED since 2026-08 on knowledge_enabled, together with the capability
row above — see that row for why the switch moved off
chat.enableKnowledge and why the knowledge PANEL is unaffected. The
member name is the only thing this key shares with the index CONFIG KAS
reads off the same object: ResolvedKnowledgeConfig.resolve reads
indexType, includePatterns, excludePatterns, maxFiles and chunking and
never touches enabled, so sending {"enabled": false} withdraws the tool
without disturbing how the store is built.

The index config rides here too, from the Knowledge base indexing rows
(knowledge_index_type, knowledge_include_patterns,
knowledge_exclude_patterns, knowledge_max_files, knowledge_chunking),
in both states of enabled, since the Knowledge bases panel indexes
through _kiro/knowledge either way. Each member is withheld at kiro-cli's
own default (best, every indexed file type, no exclusion, 10000 files,
512/128 words), and an empty include list is withheld because KAS's
matchesInclude includes nothing for one. KAS reads the members from the
initialize block only (the kiroAgent table) and builds its knowledge
registry once per process, so a change applies on engine restart.`,
	"setting.toolSearch": `WITHHELD. KAS defers every MCP tool behind tool_load or load_resource, then tool_call,
except those of the servers ASBX_KIRO_MANDATORY_MCPS names, and the only member it
still reads here is neverDefer, a list of server::tool ids kept in the
always-loaded belt (session tool assembly, 2.31.0 @11,676,859). marotte offers no
control for either: kiro-cli's own TUI writes no neverDefer (its toolSearch.* keys
map enabled, minPct and minTokens, none read by KAS), the key rides initialize so
any change needs a new process, and what it saves is one load call per server per
session. marotte sets no value for the variable either, because it is a mandatory
grant past agent policy (3.5.0 @2,059,808, read once per process): a listed server starts in every
session whatever includeMcpJson says, and its tools join the agent's after
allowedTools filtering.`,
	"setting.vibeToDefaultV2Routing": `SENT {enabled:true} on both session doors only while the "Default v2" setting
(default_v2_enabled, default off) is on. Off withholds the key so the gate follows AWS's
experiment ramp, as it does in kiro-cli's own TUI (the user ruled "dont pin"; never
{enabled:false}). The experiment-gate resolver reads {enabled} here on session/new and
session/load before the environment arm and the experiment, so it is the one client lever
that serves Default v2 to a session asking for vibe, custom agents included; the persisted
mode is the requested one, so a reopen re-routes under the new value.`,
	"setting.workflows": `_meta.kiro.settings.workflows gates the agent's workflow TOOLS the
same way: resolveWorkflows resolves an absent key to false, and KAS then
withholds every agent-side workflow tool (its run tool, its chat workflow
tools and a custom agent's workflow-authoring tool) plus the workflow
steering doc. marotte drives the workflow surface
from the CLIENT side (POST /api/runs, GET /api/recipes, the
/docs/workflows tab, a run's host session), so the run half worked while
the agent had no way to reach a workflow itself.

It rides the SESSION door, and that is the whole defect this row
records. KAS resolves it per session, not per connection: the only
readers are createNewSessionState, which calls resolveWorkflows(parsed2)
over parseSettings(kiroMeta?.settings) off the session call's own _meta
with NO persisted default, and hydrateSessionForLoad, which passes
persisted.metadata.workflowsEnabled as that default. Nothing on the
connection door reads settings.workflows at all — on 2.18.0 the literal
isSettingEnabled key set is codeIntelligence, goal, inlineAgents,
knowledge, subagentOrchestration, toolSearch and _providerPowers, and
workflows is absent from every isSettingEnabled AND every
isFeatureEnabled call in the bundle (the latter matters because a
connection-door closure bridges initialize's settings onto the feature-flag
provider, so a key read that way WOULD be connection-scoped) — so
declaring it at
initialize resolved absent-to-false on every session and cost the agent
the entire workflow tool array with no error, no log and no -32601.

Sent on session/load as well as session/new, because the persisted
default only carries a value a PREVIOUS create put there: every session
created before this row existed persisted workflowsEnabled false, so a
resumed chat would keep losing the capability a fresh one has. The
client value wins over the persisted one, which is what lets a load
repair such a session.

What makes the session door work at all: KiroSessionMetaSchema declares
no settings field, but it ends in .passthrough(), so the key survives
parseKiroMeta rather than being stripped. That is a property of somebody
else's schema, which is why TestSessionNewCarriesWorkflowsAtSessionDoor
pins the wire and the census pins the version it was read from.

Driven by the "Workflows" setting (workflows_enabled, default on), which
gates what the AGENT can reach: KAS's workflowsGatedOn hides the run tool,
the chat workflow tools and the steering doc, while _kiro/workflow/new reads
no workflowsEnabled, so marotte's own run surfaces work either way. An
observer pass resolves no setting and sends false.

With workflows on, "Workflow planning effort" (workflow_creator_effort, unset by
default) adds creatorEffort, one of KAS's low, medium, high, xhigh or max. KAS
reads it as settings.workflows.creatorEffort on session/new and session/load
(readSessionCreatorEffort, recorded as workflowsCreatorEffort): a workflows
object without the member records no effort, so unset leaves the planning step
of a run started from a prose request (wf-workflow-creator) at that agent's own
effortLevel, and a stated value replaces the record on load.`,
	"setting-object.sessionTools": `SENT on both session doors as {"messaging": {"enabled": bool},
"awareness": {"enabled": bool}, "cloud": {"enabled": false}, "local": {"enabled": bool}}. messaging is the Messages between chats
setting (chat_messaging_enabled, default off, kiro-cli's own
sessionToolsMessaging default); awareness is Search other chats
(chat_awareness_enabled, default off, kiro-cli's own sessionToolsAwareness
default), which gives the session list_sessions, search_sessions,
get_session_summary and consult_sessions (createSessionAwarenessTools) and pushes it
session_index_update progress while KAS indexes. Both switches are SessionToolSwitch
rows with the same reader and record shape. KAS's session-tools reader takes
settings.sessionTools and reads each switch's .enabled as a boolean, a
non-boolean being malformed and dropped. With it on, the agent's send_message
can target another session as a peer. A chat gets send_message only inside
workflowChatTools, pushed while workflowsGatedOn holds: workflowsEnabled on and
a mode other than plan, autonomous, spec, quick-spec or bug-fix. Receiving
reads only the target's messaging flag; KAS authorizes that only when the
workspace is trusted, both sessions have messaging on, the target is not a
workflow step and the two sessions' workspace paths overlap, so every chat door
carries it. The delivered message is a _kiro/session/notify with sender peer,
which marotte renders as the From and To rows. Always present because on load a
stated value replaces the persisted sessionMessagingEnabled
(saveSessionMessaging) while an absent one leaves it in force, so withholding
off would leave a chat once opened with it on still reachable; awareness
persists the same way (saveSessionAwareness).

cloud is sessionToolsCloud, the cloud-session switch marotte declines (it gives
the agent create_session once a relay is configured, cloudToolsPlaced). It is an
ordinary layered setting, so ~/.kiro, Kiro's synced settings or an organization
can resolve it on at session/new, which KAS persists as cloudSessionsEnabled;
on load an absent member leaves that in force. marotte therefore states it false
on every session/new and session/load: the session layer overrides every other
one, and a stated false clears the persisted field. There is no setting for it.

local is Chats can start chats (chat_local_sessions_enabled, default off, kiro-cli's
own sessionToolsLocal default, record field localSessionsEnabled), which gives the
agent create_session for a new session on the same engine and folders, opened,
linked and first prompted by KAS itself (localSessionCreation) outside plan,
autonomous and spec modes and never in a workflow step. marotte adopts that session
as a chat from the creator's create_session result, so its frames and asks reach a
chat. A started Bot's doors state it false, since a session a Bot created would run
outside the Bot's profile, pause and budgets; run-host and observer doors state it
false too. It is stated in every state for the reason cloud is: a layered setting,
and a stated false clears the persisted field on load. KAS reads it only on
session/new and session/load (only sessionToolsMessaging is a live config option),
so it is in the session-door fingerprint and a change reloads resident chats.
`,
	"setting-object.sendMessage": `SENT on the engine's initialize as {"deliveryLimit": n} when "Messages per
exchange" (chat_message_delivery_limit) holds a value other than kiro-cli's own
default, 50; the default withholds it. KAS reads settings.sendMessage.deliveryLimit
from the initialize block only (the kiroAgent table, readPeerDeliveryLimit off the
startup configuration), clamps it into 1..500, and refuses a peer send_message once
one exchange between two sessions passes it, until either side's user sends a new
prompt. Initialize-only, so a change applies when the engine restarts.`,
	"setting-object.localSessions": `Withheld. KAS reads settings.localSessions {maxChildren, maxDepth} from the
initialize block (the localSessionsMaxChildren and localSessionsMaxDepth registry
rows) as the limits on sessions the agent creates with the local create_session:
how many children one session may create over its life (default 100, counted from
KAS's link record, so a closed child still counts) and how deep a chain of created
sessions may go (default 2). marotte has no reason to differ from kiro-cli's
limits, so it withholds the object and KAS's defaults apply.`,
	"setting.backgroundExecution": `SENT {"enabled": true} on both session doors, so every session marotte
creates (chat, run host, observer) and every workflow step (KAS copies the
parent's resolved value into run state) uses KAS's control_process class: a start
whose turn was cancelled, whose approval went stale or that is now blocked is
refused just before terminal/create, and stopping an untracked id says so. Same
tool ids, schema and terminal/* traffic as the backgroundProcesses class, because
the process manager is chosen separately (terminal:true and no sandbox means
marotte's terminal handlers). KAS reads it per session, setting over persisted
over the experiment registry, so it also pins the class against a ramp. The census
cannot see it: KAS reads it through a variable-key resolver, so this row is its
only record.`,
	"enum.shellType": `SENT on both session doors so KAS resolves the session's shell from
metadata instead of a _kiro/terminal/shell_type round trip during session
creation. KAS's own workflow step reloads carry no shellType and still probe, so
agent/bridge_v3_hostreq.go keeps answering; its value is marotte.HostShellType and
must equal this one (pinned by an internal/bridge test, since kascap imports nothing).`,
	"setting.goal": `_meta.kiro.settings.goal makes KAS's own /goal parser reachable.
Two sites read it, both off the stored initialize block
(isSettingEnabled(this.clientMeta?.settings ?? {}, "goal"), so this is a
CONNECTION-door key even though its sibling workflows is not): the
slash-command source that publishes /goal in available_commands_update,
and the prompt path, where parseGoalCommand turns "/goal <text> [--max
N]" into launchGoal — a bundled repeat workflow that iterates toward the
goal until it self-declares success or the iteration budget runs out.

Worth sending for one reason: without it, typed /goal reaches the MODEL
as prose and the model answers as though it had run something, which is
exactly the lie typed /compact used to tell. With it, the verb either
launches a real run or is not offered.

This row is LOAD-BEARING for a real affordance, not a muscle-memory
fallback: the composer's chat-options menu has a Set-a-goal row, and it
composes exactly "/goal <text> [--max N]" and sends it through the
ordinary prompt path, because the parser is the only route that can set
the iteration bound. The bundled recipe's repeat node is written
maxIterations: 200 and launchGoal applies the user's bound by mutating
that node on a clone, so launching the recipe by source instead bounds
every goal at 200. Stop sending this key and that row goes back to
reaching the model as prose.

The composer's / menu lists /goal from available_commands_update (the
catalog keeps only kind workflow with commandId goal), so the typed verb
is discoverable there too. Note the loop it starts
is an ordinary workflow run parented on the calling session, so it lands
in the same unsupervised population as an agent-launched run — and its
frames arrive on the calling chat's topic, which is why the row opens no
run tab.`,
	"setting.sessionEviction": `WITHHELD, pending a probe that prices it. sessionEviction is an
opt-in disk budget: resolveSessionEviction reads {enabled, maxBytes} off
the session call's own settings, and when enabled createNewSessionState
fires checkStorageBudget, which calls runSessionEviction to DELETE the
least recently modified sessions until the tree is under budget.

The reason to withhold it is not cost, it is authority. marotte already
owns retention end to end: chat_retention_days drives its own reaper, and
kiro-cli's competing purge is pinned off (cleanup.periodDays=0) for
exactly this reason. Turning this on would install a SECOND retention
authority with a different key (bytes, not age), a different unit of
deletion (a KAS session, not a marotte chat) and no knowledge of the
chain: a chat's acp_session_id plus its prior_acp_session_ids are one
session chain, retention keys on the whole chain, and an LRU that walks
sessions by mtime would happily evict an earlier segment of a LIVE chat's
chain. Nothing in this tier would notice, and the visible symptom would be
a chat whose older turns stopped replaying.

What a probe has to answer before this can flip: whether eviction
respects a session marotte still references, what the default budget is
against a real /config volume, and whether the reaper and the budget can
be expressed as one policy rather than two. Until then the disk is
bounded by the reaper, which is the authority that knows about chains.`,
	"setting.specPlan": `SENT on both session doors from Spec planning (spec_planning, default
off, matching kiro-cli, the IDE and Crew). resolveSpecPlan reads
{enabled, workflow, skipClarification} per session, and its only effect on a
kiro-cli client is Autonomous mode: the {{#specPlanEnabled}} arms live only in
the four Autonomous planner subagent templates, which then MUST plan through
subagent/create-spec (an explicit-visibility delegate no other mode reaches)
and write .kiro/specs/<feature>/, which the spec tab renders. Every other
mode's prompt and tools are unchanged.

Always present, off included: session/load takes the client value first and
falls back to the persisted specPlanEnabled, so withholding false would keep a
chat created while the setting was on planning through specs forever. KAS's
defaults are workflow quick and skipClarification true; the checkbox maps to
skipClarification false.`,
	"setting.steeringReminders": `SENT from "Steering reminders" (steering_reminders_enabled, default off,
matching kiro-cli). The live key is the un-underscored one: the schema declares
_steeringReminders, but the reader is Ty("steeringReminders") through the
initialize settings bridge, so the schema spelling is inert. When on, a long
conversation re-injects the steering docs that fit a size budget as one
<steering-reminder> block, skipped when they do not fit. Value-gated so off holds
against a ramp.`,
	"setting.validation": `SENT only when the user has chosen ("Work validation", work_validation:
"on" or "off"); the default sends nothing, so kiro-cli's own resolution decides
(the client value, then the persisted validationSettingEnabled, then the
AB_VALIDATION experiment). When on, KAS registers its bundled validation agent in
the default and vibe subagent sets, a reviewer the agent can call to challenge a
substantial, under-verified change. Both session doors: KAS re-reads and persists
it on load, so a choice reaches a resumed chat. fta (the workflow coder's twin)
stays withheld.`,
	"setting.infraSafetyMonitor": `SENT only when the user has chosen ("AWS CloudFormation safety check",
cloudformation_safety_check: "on", "enforce" or "off"; enforce sends true); the
default sends nothing, so the KIRO_INFRA_SAFETY_MONITOR experiment decides, as in
kiro-cli. Read inside
initialize (Object.hasOwn on the settings), and honoured only on a connection
that declares hooks and the infrastructureSafety capability: on a CloudFormation
template write or a cdk deploy/destroy, Kiro's service derives safety properties
and reports a would-violate as a safety status. Monitor mode never blocks.`,
	"setting.steeringSupervisor": `WITHHELD, matching kiro-cli (a hidden setting no client sends), so the
AB_STEERING_SUPERVISOR experiment decides: session/new resolves Y??experiment, and
session/load resolves the setting, then the record's steeringSupervisorEnabled,
then the experiment. A chat created while marotte sent {"enabled": false} keeps
that persisted false on resume; a client cannot clear a record field by omission.
In 3.2.0 the supervisor is shadow-only (buildPreToolUseGate: "verdict not applied").`,
	"setting._providerPowers": `SENT as a compiled {"enabled": false} on both session doors, matching
KAS's own default (km("_providerPowers","off",{hidden:true})). On, KAS drops
installed Powers' MCP tools from the direct list and serves them only through
kiro_powers; it reads the key only on session/load (session/new initialises
providerPowersEnabled false), so on would split a chat's first session from its
resumes. kiro-cli's TUI never sends it, and every MCP tool is deferred anyway.
Sent so every session states KAS's default.`,
	"setting.fta": `WITHHELD, matching kiro-cli (no client sends it; default off). fta's prompt
arms live only in the bundled workflow coder agents, so it is the workflow twin of
validation and has no chat behaviour of its own.`,
	"setting.infraSafetyEnforce": `SENT {"enabled": true} only when the CloudFormation check is set to enforce
(cloudformation_safety_check "enforce"); every other choice withholds it. KAS reads
it in initialize through the bridged feature lookup, which answers a key absent
from the settings block from the model config provider, and that provider's
isFeatureEnabled is the constant false, so withholding gives the same off as a
false and leaves the value to kiro-cli. With it on the gate runs even
with monitor off, and a change that breaks a rule is held behind a permission ask
(requestSafetyOverridePermission: Keep blocked or Allow anyway), which an unattended
run never approves.`,
	"setting-object.contentCollection": `ALWAYS SENT with the "Share content with AWS for service improvement" switch
(content_collection_enabled, or the organization lock). KAS holds one
content-collection value per process, the opt-out header on every model request,
and initialize applies settings.contentCollection before startupRecovery, so a run
resumed at startup never sends on the relay's environment default (unset reads
on). A malformed value turns collection off. Read field by field, not through
isSettingEnabled. isContentCollectionOptIn rides beside enabled, always sent:
it only sets the isContentCollectionOptIn attribute on KAS's usage metrics
(enabled and opt-in both true), which kiro-cli reports true only for a
non-enterprise account with collection on, so it equals enabled unless an
organization lock decides (then false); an absent member keeps KAS's prior
value. A change to either reaches the running engine through
_kiro/contentCollection/settings_changed (bridge.Engine.RefreshContentCollection);
no session door carries it.`,
	"setting-object.terminal": `SENT when "Shell command timeout" is set (terminal_command_timeout_ms).
initialize stores wGt(settings), which returns commandTimeoutMs only while
enabled is true, and the shell tool uses it as the DEFAULT when the model passes
no timeout of its own (clamped to 1,800,000; unset is 120,000). Same semantics as
the Kiro IDE's kiroAgent.terminalCommandTimeout. The running engine is updated live
through _kiro/terminal/settings_changed, which is how clearing it reaches KAS
({"enabled": false}).`,
	"capability.specPhaseCheckpoints": `specPhaseCheckpoints is a capability KAS lifts onto its agentContext at
initialize (specPhaseCheckpoints: capabilities?.specPhaseCheckpoints) and
reads as === true when building the spec-mode prompt, where it selects a
different workflow-selection process and injects a "# Phase Checkpoints"
section.

It is a promise about the CLIENT, not a feature request: declaring it
tells the agent to stop at phase boundaries and expect the client to
carry the user across them. The checkpoint arrives as an ordinary
_kiro/userInput ask, so the interaction dock renders it and the
answer rides user_input_response like any other.

The promise is now kept, which is why this is sent: the spec tab
(static-src/spec-view.ts) renders the document under review and mounts a
dock host of its own, so the ask and the document are one tab apart. The
one contract the flag could not be flipped without: after tasks.md the
checkpoint offers "Run required tasks", "Run required and optional
tasks" and "Not now", and KAS's prompt tells the agent that the CLIENT
carries a Run answer out and then ends the turn — so the page dispatches
its own Run all for both (the second with the not-marked-optional clause
dropped), or the reader picks Run and the turn ends with nothing running.`,
	"capability.requirementsAnalysis": `requirementsAnalysis is the sibling of specPhaseCheckpoints on the same
lift (requirementsAnalysis: capabilities?.requirementsAnalysis, also read
off clientMeta) and the same === true gate in the spec-mode prompt
builder, where it turns on a requirements-analysis step ahead of the plan
and adds an "Analyze requirements" option to the requirements-phase
checkpoint.

It needs NO client work of its own: the analysis is a tool the agent
calls and a document it rewrites, so what renders for it is the
requirements document the spec tab already shows and the extra option on
a checkpoint card the dock already draws.

Both spec capabilities are sent together for the reason they were
withheld together: they are two thirds of one spec-mode prompt arm, and
neither is a security decision.`,
	"object-list.customAgents": `customAgents registers client custom agents in the one session that sends them
(validateAndConvertClientCustomAgents, then the session registry's client scope): a Bot's chat
carries its role, marotte-bot, built by internal/bot from the chat record, and every other session
sends no key. Both doors: session/load rebuilds the session's registry from that call's list, so a
load without it cannot resolve the restored marotte-bot mode, falls back to vibe and queues
_kiro/customAgent/not_found, and an edited role reaches KAS only on the next door. A session agent
rather than a file under agents/: a file agent would be listed in every chat's mode pill and in
kiro-cli's TUI, and would be a second copy of the record. KAS drops an invalid entry with only a log
line, so a malformed role shows as that same not_found fallback.`,
	"enum-list.policyPreset": `policyPreset restores the fs_read floor that KAS grants a bundled mode
and denies a custom one, which kiro-cli 2.19.1 turned from a latent asymmetry
into a silent capability loss.

The 2.19.1 mechanism: filterSearchResults now runs every grep_search and
file_search result through evaluateSingleResource({capability:"fs_read"}) and
admits only effect === "allow". mostRestrictive([]) returns an implicit ASK, so
"no matching rule" is a DROP, not a pass. The rule that normally makes that a
non-event is DEFAULT_AGENT_POLICY's fs_read allow ./** — and
resolveAgentPermissions hands that agent-scope policy ONLY to KAS-shipped
profiles: a user- or workspace-authored agent "stays fail-closed and contributes
no agent-scope rules".

marotte is exactly the client that loses. It seeds ZERO Cedar rules by decision,
and its mode pill offers every workspace custom agent as a one-click mode
threaded to SessionOpts.Mode. A custom agent that declares a permissions block
REPLACES the default rather than extending it, and custom agents commonly
declare no fs_read rule at all. So without this
row, a chat switched to any custom agent gets zero search results after the pin
bump, and file_search compounds it: hasMoreResults is computed from the
PRE-filter provider count while the FILTERED list is sliced, so the agent is
told an empty result set is "incomplete" and to keep refining a query that can
never return anything. Builtin and bundled modes are unaffected, and a subagent
under a builtin parent is safe (combineResults returns the parent's allow).

Why a preset and not a rule file: read-workspace resolves to
[FS_READ_WORKSPACE_RULE], the same object a builtin mode already gets, so this
grants NOTHING beyond the status quo for the default mode. It is session-scope,
so precedence by restrictiveness means it can never override a user or workspace
deny. And it needs no permissions.yaml, which keeps marotte's seeds-zero-rules
posture intact — the alternative would have been writing a real allow rule to
disk, which is a standing policy decision this row deliberately does not touch.

It rides the SESSION door because resolvePresetIds reads _meta.kiro.policyPreset
off the session call's own _meta, on BOTH session/new and session/load, and the
value is NOT persisted in session metadata — so a key sent only on new dies at
the first resume. withSessionMeta covers both verbs already.

Two traps. validatePresetIds THROWS InvalidParamsError on an unknown id, so an
upstream rename of read-workspace would fail session/new OUTRIGHT rather than
degrade — every chat refusing to start, which is why VALID_PRESET_IDS is worth
watching at a bump. And this key is in neither the isSettingEnabled nor the
isFeatureEnabled population, so the census cannot see it and will not list it in
unclaimed.txt: this row is the only record it exists.`,
	"setting.disableAutoCompaction": `SENT on the session door only. A chat session sends the
inverse of auto_compaction_enabled (Compact automatically), so kiro-cli compacts inside a
turn at the Compact at point unless the reader turned it off. Every other session sends
false.

resolveDisableAutoCompaction reads three inputs, the session call's own _meta, the
initialize _meta and KAS's persisted session metadata, and freezes the answer per
session until the next load. Absence falls through to the persisted value, so
withholding false would leave an earlier true in force: that is why the row is
always present. It stays off the initialize door because KAS-created workflow step
sessions get settings {workflows, memory} only and must resolve false from the
initialize input.

The flag disables more than the 80% summarization: KAS's 95% truncation and its
context-overflow recovery go with it, so an overflow fails the turn with
ContextWindowExceededError (-32000) and internal/command names the Compact button.
In-chat subagents share the parent's session services, so they run without
compaction too; nothing marotte can call compacts a subagent.`,
	"setting-object.compaction": `SENT on every chat session door as {enabled: true,
autoCompactionThreshold: auto_compact_pct}; withheld on an observer's and a run host's door,
which keep KAS's default (80). KAS reads the object through its own resolver
(resolveSessionAutoCompactionThreshold), not isSettingEnabled: without enabled === true the
threshold reads as the default, silently. Its validator throws -32602 on a value outside
0..80 (initialize advertises autoCompactionThreshold {min, max, default}), which is why the
Compact at slider stops at 80. kiro-cli acp applies no cli.json threshold (only the TUI and
chat --no-interactive send one), so this row is its only setter. A resident session's
session/load applies the request's value (applyResidentAutoCompactionThreshold), and the
value rides the session fingerprint, so a slider move reloads open chats at their next
message. excludePercent and excludeMessages, the object's other members, are declared in
KAS's schema with no reader and stay unsent.

thinking, tangentMode, checkpoint, _subagent and _delegate are declared in KAS's
schema with zero readers, so this table has no row for them. marotte's fork and
Rewind need neither tangentMode nor checkpoint: TestTangentModeAndCheckpointHaveNoReader.`,
	"setting-object.memory": `WITHHELD on a regular chat's session/new, and on its session/load unless the
device mode is read_only; SENT {"mode": "disabled", "reflection":
false} on a started Bot's door, a parentless run's host door and an observer pass
(SessionOpts.MemoryFromDevice is false). A Bot keeps its memory in its own file,
and a run no person's chat parents may read outsiders' text unattended; KAS
copies a session's memory config into the runs it launches and its forks, so a
Bot's runs and tangents are off too, and a chat-parented run follows its chat.
KAS reads it
through U$ (data.memory), not isSettingEnabled, so a sent value is {mode,
reflection}, never the {enabled} object.

Withheld so KAS's chooseSessionMemory takes the device Memory choice: a
session/new with no memory field and no userMemoryOptIn opt-out reads the
memoryMode and memoryReflection rows as composed for the signed-in account
(deviceMemorySettings), user-local where kiro-cli's terminal UI and marotte's
Memory dropdown write them (PUT /api/memory/mode), and falls back to {disabled,
reflection: false} for a row no layer states. So marotte keeps no memory store, a
choice made in either client applies to the other's new chats, and the dropdown
shows the same composed value the session takes.

A chat's session/load SENDS {"mode": "read_only", "reflection": false} when the
device mode is read_only (SessionSpawn.LoadStatesMemory): KAS's
recordedMemoryChoice lets a load's memory replace a record whose source is not
explicit, which every chat opened before a device choice existed holds as
{read_write, true}, so Use-only reaches those chats at their next load, and
marotte reloads every open chat when the choice moves to it. Off is not stated:
marotte holds it with a user-scope context/memory deny rule, which every session
evaluates live, so no record is pinned to off. A read_write or learn device mode
stays withheld on load, since stating it would decide such a record explicit and
pin it to memory on through a later Off. An explicit record keeps its own config
whatever a load states (forRecord), so a turn-on reaches new chats only.
TestLoadMemoryRouteMatchesBundle pins these.

An observer pass sends disabled so a read-only pass never injects memories or
learns; the zero spawn sends it too, so a role that does not opt in fails closed.
Never on initialize: KAS would read a connection-door memory as explicit and skip
the device read. TestDeviceMemoryDefaultMatchesBundle pins the three premises.`,
	"setting.userMemoryOptIn": `WITHHELD, and no Settings row: it is no user choice.
It is KAS's legacy veto: chooseSessionMemory takes an explicit request first, then
a userMemoryOptIn false as an opt-out (mode disabled), then the device Memory
choice. Sending false would therefore override the Memory dropdown on every chat,
and true grants nothing, since resolveMemoryEnabled enables memory unless the key
is false. It would also refuse the sessionless _kiro/memory/* calls the Memories
tab makes: without a sessionId KAS resolves memory through the legacy path, which
reads this key, and it would force cloud sync off, since memorySyncDecision wants
sync only through the same gate. KAS's gate has no other term, so absent already
enables memory. TestUserMemoryOptInIsALegacyVeto pins each fact; kept as a row so
the census keeps it claimed.`,
	"capability.streamingShellContent": `SENT true. kiro-cli 2.19.1 added _kiro/tools/content_chunk, an A->C
notification carrying a running shell command's output, gated on this capability.

On a session whose commands marotte hosts (Background jobs off, the default) it
emits ZERO frames: marotte declares terminal:true with no sandbox and no
agentHostsForegroundShell, so KAS builds an ACPTerminal, whose method set has no
onOutputChunk, and the StreamCoalescer is subscribed only behind
if (input.onOutputChunk && term.onOutputChunk). Those sessions keep marotte's own
stream: 4 KiB pipe reads with explicit offsets and a 64 KiB tail ring.

A Background jobs chat sets universalBackgroundTool, so KAS hosts its commands on
its in-process terminal, which implements onOutputChunk. After a long command moves
into a background job, its output reaches the job's card only through
content_chunk, so the capability is declared engine-wide: one engine serves both
kinds of session and the capability is read at initialize. The emit path replaces
the mid-flight tool_call_update for kind === "execute", so the order is the
handler, then the toolCallId-to-card join, then this send; all three land
together.`,
	"capability.nonInteractive": `WITHHELD. kiro-cli 3.1.0 reads _meta.kiro.nonInteractive on session/new and
session/load (=== true) only to add the Default v2 system prompt's "Non-interactive
session" section, which tells the model no user can answer questions or approve, and
that ending its turn ends the session. Every marotte chat has a user at the composer,
and a run step's asks reach the user through its parent, so true would be false here.`,
	"object.shellEnvironment": `WITHHELD. kiro-cli 3.1.0 reads _meta.kiro.shellEnvironment on session/new and
session/load as {workspaceFolder: {VAR: value or null}} and overlays the folder whose
path is the longest prefix of a command's cwd onto the environment of the shells KAS
spawns itself (null unsets). Every agent command reaches marotte as terminal/create
(see capability.agentHostsForegroundShell), which never carries the overlay; only
workflow command watch spawns, which KAS runs itself, read it, and marotte has no
per-folder environment to send.`,
	"capability.agentHostsForegroundShell": `WITHHELD. kiro-cli 2.32.0 reads clientMeta.agentHostsForegroundShell when it
picks a session's terminal host: true runs every FOREGROUND execute_bash on KAS's
in-process terminal even though marotte declares terminal:true, while background
processes stay on marotte's terminal/* handlers (their host ignores the key). Sending
it would move foreground commands off marotte's terminal panel, terminal-id cards,
64 KiB tail ring, systembin bash and marotte's own environment, onto the engine's
screened environment (its NODE_OPTIONS heap cap, when engine_heap_mib is set) and KAS's $SHELL, which
may be /bin/sh while marotte reports bash. What it buys, KAS stopping a cancelled
turn's foreground command and live content_chunk output, needs the
streamingShellContent row's handler first, and would narrow KillForTurn to
background terminals rather than retire it. No shipped client sends it.`,
	"capability.diagrams": `WITHHELD. kiro-cli 2.32.0 reads _meta.kiro.diagrams === true to register the
create_diagram tool. Its only output is a schemaVersion 1 diagram JSON written under
<session>/diagrams/dg_<uuid>.json and named by _meta.kiro.diagram on the tool's
frames; no method or notification delivers the diagram, and marotte, like every
shipped client, has no renderer for it. Declaring it would add roughly 12-15 KB of
tool description and schema to every turn and let the model draw diagrams the user
never sees, while the tool's result tells the model the user sees the drawing.
Sending it needs that renderer, a session-confined read of the file and a card keyed
on _meta.kiro.diagram first.`,
	"capability.approveForMeOption": `WITHHELD. kiro-cli 3.2.1 reads _meta.kiro.approveForMeOption === true and,
with KIRO_TRUST_CLASSIFIER_MODE=enforce, offers an "Approve for me" select (files, on,
off) in every top-level session's configOptions and in the config template.
Its default is "files", and approveForMePolicy's "files" and "off" arms drop the
approve-for-me id from the session's policyPreset, so declaring it would strip the
classifier from every chat on marotte's Approve for me profile until the user picked
"on". Sending it needs a per-chat Approve for me choice in marotte first; until then
the Approve for me profile's approve-for-me preset is the control, and the absent
option leaves it untouched.`,
	"capability.checksAutoApprovals": `WITHHELD. kiro-cli 3.8.0 reads _meta.kiro.checksAutoApprovals === true and,
for a declaring client, turns each trust-classifier allow and each approve-for-me preset
allow into a session/request_permission carrying _meta.kiro.autoApproval {decision:
"allow", by}, for the client to accept or veto, instead of running the call at once.
marotte's approval card does not read autoApproval, so declaring it would ask the user
about every call the classifier already approved on the Approve for me profile.
Sending it needs a card that shows an auto-approval as Kiro's decision with a veto first.`,
	"object.mcpApps": `SENT as {mimeTypes: ["text/html;profile=mcp-app"]}. kiro-cli 3.9.0 reads _meta.kiro.mcpApps
through rendersMcpApps, which matches that MIME type in the mimeTypes array. A declaring client gets
_meta.kiro.mcpApp {serverName, toolName, resourceUri, result?, resultOmitted?} on the tool_call_update
of an MCP tool with a ui:// resource, live and on replay (withoutMcpApp strips it for any other client),
fetches the view's HTML with _kiro/mcp/getResource keyed by appToolCallId, and may run the view's own
tool calls through _kiro/mcp/callTool. marotte hosts the view in the tool card's sandboxed frame and
puts its own consent step and record in front of every app-run call, since KAS asks and records nothing.`,
	"capability.environmentChanges": `SENT true. kiro-cli sends _kiro/environment/changed only to a connection
whose initialize declared _meta.kiro.environmentChanges === true, and its first such connection starts
the watcher that polls the signed-in account's persistent sandboxes. The frame carries the whole list, or
unavailable with a reason, and marotte's Remote environments section (internal/agent/environments.go) shows it.`,
	"capability.subagentSessions": `SENT true, as kiro-cli 3.9.0's own client declares it for every user.
KAS reads _meta.kiro.subagentSessions === true in opensSubagentSessions, together with background
jobs on and a session marotte opened (not server-owned, so never a workflow step): each top-level
invoke_sub_agent run (no spec task, not spec generation, not nested) then becomes a background job
whose id is a child session of role subagent, owned by the parent, with its own frames, promptable
to redirect it. marotte routes the child's frames to its parent chat, writes them to the child's own
log under that chat and lists the child's asks in the chat. With background jobs off, KAS keeps the
agentSubtaskId lane on the parent's frames whatever the declaration.`,
	"setting.codeReview": `SENT on initialize and on both session doors from "Kiro reviewer" (code_review_enabled,
default off, matching KAS's registry row), {"enabled": false} included. The two rows are one gate:
KAS's codeReviewEnabled lets a connection false win and otherwise takes the session value over the
connection one, and _kiro/codeReview/list and get check the connection value alone, so the
connection row is what makes the reviews list answer and the session row restates the value on
session/load over the recorded codeReviewEnabled. While on, the session row also carries launch from
When to review (code_review_launch): KAS 3.9.0 reads settings.codeReview.launch from the session
request alone, stores it at session/new and applies it at session/load only to a session that has
code review, so the codeReviewLaunch heal still sets it when a chat moves into a review mode. On,
KAS adds the code_review tool, which sends the session's redacted change set to the hosted review
service behind an approval, the _kiro/codeReview/changed notification and the codeReviewLaunch
option, and a finished review wakes the session. The engine half applies at restart, the session
half at reload.`,
	"capability.sharedModelPicker": `SENT true. kiro-cli 3.8.0 reads _meta.kiro.sharedModelPicker === true in one place,
pickerForModelOption: with its model_picker experiment on, an undeclaring client's Model select
leaves out every model the account hid in another Kiro client (keeping the default, Auto and the
session's current model), while a declaring client gets every model in the account's order and
is left to apply the hidden list, which marotte's Model menu does from the getState rows
(settings model_picker). marotte reads the select's choices as the models the account can run
(ServedModelIDs, read by ModelServed): a filtered list would refuse an explicit switch to a hidden
model and clear a chat's saved pick of one on resume. With the experiment off the select is
unfiltered either way, so the declaration changes nothing until AWS ramps it.`,
	"capability.inAppNotifications": `SENT true. kiro-cli 3.9.0 reads _meta.kiro.inAppNotifications === true and
then pushes _kiro/inAppNotifications/changed, the whole list of the account's Kiro service notices
(at most four), while its in_app_notifications experiment is on. marotte re-bounds each notice,
shows it as an app-wide dismissible banner and clears the list when the engine ends. With the
experiment off, KAS's default, nothing is sent.`,
	"capability.terminalInput": `WITHHELD. kiro-cli reads _meta.kiro.terminalInput === true to forward a
background process's stdin writes to the client as _kiro/terminal/write. Nothing in
kiro-cli 3.8.0 calls the background manager's writeInput, and terminal/create carries
no interactive flag, so a client cannot tell which terminal would take input, and
opening stdin on every terminal would hang every command that reads it. Sending it
needs a caller and that flag first.`,
	"setting.c2s": `SENT from "Kiro Code Analysis" (code_analysis_enabled, default off,
matching KAS's own registry row kg("c2s","off",{hidden:true})). Value-gated, so
off holds against any provider ramp. KAS reads c2s through its feature proxy to
register the Explore subagent and the code_index tools: about 12.5 KB of tool
description on every model request in every chat while on, since a connection-door
key cannot be scoped to one chat; the hint says so. Without
KIRO_C2S_DEEP_ANALYSIS (not sent) every language, Go included, is analysed
structural-only, KAS's default. Restart-only, like every connection row.`,
	"capability.c2sViews": `WITHHELD, KAS's own default, with setting.c2s sent or not.
True registers the two c2s_show_* architecture views, about 7 KB more per request,
and marotte has no renderer for them; Mermaid fences already draw diagrams. Reopens
when KAS defers the view tools in the mode marotte runs, or a shipped client
renders them from the view tool call's own input.`,
	"setting.semanticReview": `WITHHELD, and withholding it is what turns it ON. semanticReview is the
one settings key KAS does not read through isSettingEnabled: its resolver
is parsed2.data.semanticReview?.enabled ?? persistedDefault ?? true, so an
absent key resolves TRUE where every other settings key resolves false.
marotte therefore gets the semantic-reviewer subagent in autonomous mode
today by saying nothing at all.

This row exists because that was previously unrecordable. A map literal
has no line for a key it omits, so the state marotte relies on read as an
oversight, and the obvious "fix" of adding semanticReview: {enabled: true}
alongside the others would have looked like tightening a gap while
changing nothing. The trap is the opposite direction: sending
{"enabled": false} here is the only way to disable it, and a future row
that sets send:true must carry a value deliberately rather than inherit
the enabled() shape the other settings rows use.`,
	"env.KIRO_FEATURE_AUTH_EXPIRY_RETRY_ENABLED": `Withheld so the arm follows AWS's experiment ramp, as it does in kiro-cli's own TUI
(decision: pin only where a marotte setting owns the behaviour).
Retries a turn once on AccessDeniedError before anything is emitted (default on).`,
	"env.KIRO_FEATURE_BACKGROUND_EXECUTION_ENABLED": `Withheld so the arm follows AWS's experiment ramp, as it does in kiro-cli's own TUI
(decision: pin only where a marotte setting owns the behaviour).
Selects KAS's newer ControlProcess tool class; the backgroundExecution session-door
row already pins it, and a session setting outranks this arm.`,
	"env.KIRO_FEATURE_CGS_DELEGATION_V2_ENABLED": `Withheld so the arm follows AWS's experiment ramp, as it does in kiro-cli's own TUI
(decision: pin only where a marotte setting owns the behaviour).
Subagent delegation v2; no marotte surface depends on which version runs.`,
	"env.KIRO_FEATURE_IN_APP_NOTIFICATIONS_ENABLED": `Withheld so the arm follows AWS's experiment ramp, as it does in kiro-cli's own TUI
(decision: pin only where a marotte setting owns the behaviour).
The in_app_notifications experiment. On, KAS fetches the account's notifications from the control
plane and pushes them as _kiro/inAppNotifications/changed, but only to a client whose initialize
declares clientCapabilities._meta.kiro.inAppNotifications, which marotte does.`,
	"env.KIRO_FEATURE_KIRO_INFRA_SAFETY_MONITOR_ENABLED": `Withheld so the arm follows AWS's experiment ramp, as it does in kiro-cli's own TUI
(decision: pin only where a marotte setting owns the behaviour).
The Infrastructure-Safety monitor arm. The infraSafetyMonitor settings row
carries the user's choice when there is one; the env arm stays with the
experiment, which is what decides when the setting is left at kiro-cli's default.`,
	"env.KIRO_FEATURE_KUTS_TELEMETRY_ENABLED": `Withheld because no marotte setting owns WHERE KAS's agent telemetry goes
(decision: pin only where a marotte setting owns the behaviour). KAS reads this arm from the
environment alone, with no experiment behind it, so unset it is on: exports go to
telemetry.<region>.kiro.dev carrying the signed-in token, profile ARN and machine id. WHETHER
anything is sent is the telemetryEnabled row, which the Data sharing switch drives.`,
	"env.KIRO_FEATURE_MEMORY_SYNC_ENABLED": `Withheld so the arm follows AWS's experiment ramp, as it does in kiro-cli's own TUI
(decision: pin only where a marotte setting owns the behaviour).
The experiment value of the cloudMemory setting (memory_sync_enabled, default off), which
syncs a signed-in user's memories to a cloud store when an endpoint is configured.`,
	"env.KIRO_FEATURE_MODEL_FALLBACK_AUTO_REFUSAL_ENABLED": `Withheld so the arm follows AWS's experiment ramp, as it does in kiro-cli's own TUI
(decision: pin only where a marotte setting owns the behaviour).
The model_fallback_auto_refusal flag (default on in 3.2.0). While "Model fallback" is on, a
refusal on a turn whose model is Auto and has no chain of its own is retried server-side with it
on, and declined (autoRefusalDisabled) with it off.`,
	"env.KIRO_FEATURE_MODEL_FALLBACK_AVAILABILITY_ENABLED": `SENT as "true" or "false" as "Model fallback" (model_fallback_enabled, default on as
in kiro-cli 3.2.0's FEATURES model_fallback_availability) says; off must be explicit, since KAS
reads an absent value as its default, on. Lets a turn whose model is unavailable move to the next model of the chain
getModelFallbacks serves; marotte records the move as a model_fallback entry.`,
	"env.KIRO_FEATURE_MODEL_FALLBACK_REFUSAL_ENABLED": `SENT as "true" or "false" as "Model fallback" (model_fallback_enabled, default on as
in kiro-cli 3.2.0's FEATURES model_fallback_refusal) says; off must be explicit. Lets a turn whose model refused move to the next model of
the chain getModelFallbacks serves, and KAS then pins the chat to that model unless the user
picked a different one explicitly.`,
	"env.KIRO_FEATURE_MODEL_PICKER_ENABLED": `Withheld so the arm follows AWS's experiment ramp, as it does in kiro-cli's own TUI
(decision: pin only where a marotte setting owns the behaviour).
The model_picker experiment (default off). On, KAS applies the account's model picker
choices to the Model select it serves in configOptions: marotte declares sharedModelPicker,
so the select keeps every model and follows the account's order, and KAS lists the account's
modelPickerHidden and modelPickerOrder rows in getState, which marotte's Model menu applies.`,
	"env.KIRO_FEATURE_SANDBOX_ORG_SETTINGS_ENABLED": `Withheld because no marotte setting owns KAS's sandbox. KAS reads this arm from the
environment alone at startup (sandbox_org_settings, default on from kiro-cli 3.8.0). On, client
sandbox writes an org layer locks are refused, and on a governed account (IAM Identity Center)
the first stdio MCP spawn and the first command wait up to 10 s for the organization's sandbox
settings; a Builder ID token reads as ungoverned (organizationMembershipOf), so firstRead
resolves at once and nothing waits. On a governed account, an organization sandbox
requirement, a failed read or a read still pending at 10 s turns the sandbox on, which
marotte's container cannot run, so KAS refuses every command and stdio MCP server with its own
text on the card. marotte sends no sandbox config option, so unset keeps KAS's own default.`,
	"env.KIRO_FEATURE_SANDBOX_UNIFIED_RULES_ENABLED": `Withheld so the arm follows AWS's experiment ramp, as it does in kiro-cli's own TUI
(decision: pin only where a marotte setting owns the behaviour).
The sandbox_unified_rules experiment (default on from kiro-cli 3.8.0), which picks the unified
or the legacy session sandbox rule model and gates the sandboxFsMode config option. Outside a
running sandbox the unified model only names a built-in agent's permission rules
kas-agent-profile, which the sandbox path planner reads; marotte sends no sandbox config option
and opens no sandbox, so the arm changes nothing it drives.`,
	"env.KIRO_FEATURE_SKILL_NAME_QUALIFIERS_ENABLED": `Withheld so the arm follows AWS's experiment ramp, as it does in kiro-cli's own TUI
(decision: pin only where a marotte setting owns the behaviour).
The experiment value of the hidden skillNameQualifiers setting (default off),
which qualifies same-named skills with their layer or owner.`,
	"env.KIRO_FEATURE_STALL_TOOL_CONTINUATION_ENABLED": `Withheld so the arm follows AWS's experiment ramp, as it does in kiro-cli's own TUI
(decision: pin only where a marotte setting owns the behaviour).
Continues a turn stalled after a tool result (default on).`,
	"env.KIRO_FEATURE_STEERING_SUPERVISOR_ENABLED": `Withheld so the arm follows AWS's experiment ramp, as it does in kiro-cli's own TUI
(decision: pin only where a marotte setting owns the behaviour).
The steering supervisor's experiment arm; the steeringSupervisor settings row is
withheld too, so this arm decides for every new chat.`,
	"env.KIRO_FEATURE_STREAM_IDLE_WATCHDOG_ENABLED": `Withheld so the arm follows AWS's experiment ramp, as it does in kiro-cli's own TUI
(decision: pin only where a marotte setting owns the behaviour).
The 60s/300s stream-idle watchdog and its _kiro/system/notify text (default on).`,
	"env.KIRO_FEATURE_UNIVERSAL_BACKGROUND_TOOL_ENABLED": `SENT "false", kiro-cli's own default (universal_background_tool, default off),
so AWS's experiment ramp cannot turn session jobs on for a session that states no
setting. KAS's workflow step sessions never carry the session row, and under a ramp
the tool belt would build the job shell in place of execute_bash for them, with
selectCommandHost answering "agent", taking their process tools away. A chat's
Background jobs switch still decides its own sessions, since KAS's per-session gate
reads setting over persisted over this arm. Not settingOwned, since no Settings
control decides the arm; ChildEnv's value is appended last, so it wins over an
inherited one.`,
	"setting.universalBackgroundTool": `SENT on both session doors from "Background jobs" (background_jobs,
default off, matching kiro-cli), {"enabled": false} included. KAS resolves a
session's jobs gate setting over persisted over the experiment registry
(resolveSessionGate), so stating the value on session/new and session/load keeps
the ramp from deciding, a resumed chat created under a ramp included. On, the tool
belt builds the job shell and selectCommandHost answers "agent": KAS hosts the
chat's commands on its in-process terminal with its own screened environment, a
long command moves into a background job that outlives the turn, and the process
tools go away. Off, the chat's commands stay on marotte's terminal/* handlers.
With jobs on, autoMoveToBackground rides from "Move long commands automatically"
(background_jobs_auto_move, default on, matching kiro-cli): on, a command still
running after 60 s moves into a job and the model may start one in the background;
off, a command stays in the chat until it ends. KAS reads the member only when
enabled is true, persists it per session and takes stated over persisted on load,
so it is stated in both positions, true included, or a chat once loaded with false
would keep false. Pairs with the environment arm of the same name, which pins step
sessions off.`,
	"env.KIRO_FEATURE_USER_AGENT_REFACTORING_ENABLED": `Withheld so the arm follows AWS's experiment ramp, as it does in kiro-cli's own TUI
(decision: pin only where a marotte setting owns the behaviour).
Backend user-agent shape; not pinned by decision.`,
	"env.KIRO_FEATURE_VALIDATION_ENABLED": `Withheld so the arm follows AWS's experiment ramp, as it does in kiro-cli's own TUI
(decision: pin only where a marotte setting owns the behaviour).
The bundled validation reviewer; the validation settings row carries the user's
choice when there is one, and otherwise this arm's experiment decides.`,
	"env.KIRO_FEATURE_VIBE_TO_DEFAULT_V2_ROUTING_ENABLED": `Withheld so the arm follows AWS's experiment ramp, as it does in kiro-cli's own TUI
(decision: pin only where a marotte setting owns the behaviour).
Routes a session asking for the vibe mode to the bundled default-v2 mode; the
"Default v2" setting is marotte's lever, through the session setting of the same
gate, which KAS reads first.`,
	"env.KIRO_DISABLE_EXPERIMENT_CONFIG": `Withheld so the arm follows AWS's experiment ramp, as it does in kiro-cli's own TUI
(decision: pin only where a marotte setting owns the behaviour).
Turning off the experiment service would stop every ramp at once; not pinned by
decision.`,
	"env.KIRO_DISABLE_RECAP": `Withheld so the arm follows AWS's experiment ramp, as it does in kiro-cli's own TUI
(decision: pin only where a marotte setting owns the behaviour).
marotte does not enable sessionRecap, so there is no recap to disable.`,
	"env.KIRO_DISABLE_SUGGESTED_PROMPTS": `Withheld so the arm follows AWS's experiment ramp, as it does in kiro-cli's own TUI
(decision: pin only where a marotte setting owns the behaviour).
The kill switch of the next-message suggestion call. marotte does not enable
_suggestedPrompts, so there is no suggestion call to disable.`,
	"env-raw.KAS_TOOLBOX_TRANSPORT": `Stripped from the inherited environment. Set, it starts KAS's
remote-sandbox engine mode for every session, in which each request must carry a
_meta.kiro.callPayload marotte never produces, so every host operation fails
CALL_PAYLOAD_MISSING, or the engine dies at start on a value other than ssh. The mode
serves Kiro's own host adapter; marotte does not drive it (kiro-cli/cloud-sessions.md
"Remote-sandbox mode").`,
	"env-raw.KAS_TOOLBOX_ADDRESS_ASK": `Stripped from the inherited environment with KAS_TOOLBOX_TRANSPORT: KAS
reads it only inside the remote-sandbox mode that variable opens.`,
	"env-raw.KAS_TOOLBOX_BASE_PATH": `Stripped from the inherited environment with KAS_TOOLBOX_TRANSPORT: KAS
reads it only inside the remote-sandbox mode that variable opens.`,
	"env-raw.KAS_TOOLBOX_IDLE_TIMEOUT_MS": `Stripped from the inherited environment with KAS_TOOLBOX_TRANSPORT: KAS
reads it only inside the remote-sandbox mode that variable opens.`,
	"env-raw.KAS_TOOLBOX_SANDBOX": `Stripped from the inherited environment with KAS_TOOLBOX_TRANSPORT: KAS
reads it only inside the remote-sandbox mode that variable opens.`,
	"env-raw.KAS_TOOLBOX_UNCONFINED_TEST_RUNTIMES": `Stripped from the inherited environment with KAS_TOOLBOX_TRANSPORT: KAS
reads it only inside the remote-sandbox mode that variable opens.`,
	"env-mode.KIRO_TRUST_CLASSIFIER_MODE": `SENT as "enforce" on every engine. It opens KAS's trust classifier, which
answers a tool call no rule settles only where an effect: evaluate rule matches: the
approve-for-me preset of the Approve for me profile, or a user, workspace or organization
evaluate rule, which KAS skips with a warning while the mode is off. Inert without such a rule
(no classifier call is made), and read once per process, so a per-profile value would need an
engine restart on every picker change.`,
	"env-json.KIRO_FEATURE_CASCADE_CONFIG": `SENT only when the user has chosen "Auto model routing" (auto_routing); unset withholds it,
so the cascade_config experiment decides as in kiro-cli's own TUI. Auto routing moves a chat on
Auto up a model category mid-session. The env JSON outranks the experiment and REPLACES its whole
config, so "on" runs KAS's built-in probe schedule and adds the client notification (default off)
that marotte renders as a model_routed entry; "off" is the only veto, because settings.cascade is
ORed with the config and its false cannot turn a ramped experiment off. The same variable is the
first source of KAS's context-overflow hand-off config (lWc: env, then server_cascade_config, then
built-in), so a chosen value also replaces a server-tuned hand-off with KAS's built-in one; no
other door carries the routing choice with the notification, so the two cannot be split.`,
	"setting.cascade": `WITHHELD: KIRO_FEATURE_CASCADE_CONFIG carries the user's choice. KAS ORs this setting with
the config, so {"enabled": false} cannot veto a ramp, and {"enabled": true} turns routing on with
the client notification off, so the chat would move silently.`,
	"env-json.KIRO_FEATURE_DYNAMIC_DELEGATION_CONFIG": `SENT only when the user has chosen "Smart helper models" (auto_delegation); unset withholds
it, so the dynamic_delegation_config experiment decides as in kiro-cli's own TUI. Dynamic delegation
lets an Auto session put a sub-agent or workflow step on a model category. The env JSON outranks
the experiment and replaces its whole config, so "on" runs KAS's default categories and prompts;
"off" is the veto. It acts only for a session whose model is unset, Auto or a category.`,
	"enum.contextBreakdown": `SENT on every chat prompt, never on a run step's (nothing reads a step's breakdown). KAS measures the turn's last model request (categories such as
steering, tool definitions, MCP tools, conversation and tool output, plus their 12 largest items
with names and inclusion kinds under "detailed") and adds it to that turn's turn_completion, which
it also persists on usage_summary so it replays. KAS resets prompt profiling per execution, so a
prompt without the key gets no breakdown; a turn KAS starts on its own takes its mode from
automaticTurnProfiling instead. translate.contextBreakdownFrom keeps it on the turn's
turn_close for the turn footer's info panel.`,
	"object.automaticTurnProfiling": `SENT on both doors of a chat session, never a run host's or an observer's (their turns
render nowhere). KAS gives the turns it starts on its own (a send_message or workflow-complete wake, a notification
re-wake) the profiling the session's clients declared here, and none without it, since no prompt of theirs carries
the per-prompt keys. It carries what a chat prompt carries (TestAutomaticTurnProfiling_MatchesAChatPrompt), so such a
turn's info panel shows the same first output and context breakdown. KAS keys it by session and client and forgets
it on an all-false declaration, so a load without it would withdraw it. A step session never gets it: marotte opens
none, and KAS does not inherit a declaration from the parent.`,
	"capability.ttft": `SENT on every chat prompt, never on a run step's (a step turn renders no info panel). KAS
stamps the turn's first displayed chunk with when the prompt arrived, when the first model request
left, when the model's first token came back and when that chunk left; it persists the stamps and
replays them as turn_timing. translate.firstOutputFrom keeps three spans on turn_close.first_output
for the info panel's Time section. Asked per prompt because KAS resets prompt profiling per execution.`,
	"text.displayText": `SENT on a message to a paused run step (an answer or a resume), carrying the words as typed.
KAS hands it to the step runner, which stores it as the step's user row label (persistStepUserMessage),
so every client of the step session shows the user's words; without it KAS keeps a label only when
its prompt resolver expanded a /name template. SENT on a chat prompt marotte wrote on the user's
behalf (a spec Run, a deferral, a tangent merge) carrying its label: KAS
stores it on the user message and its replay gives the label as the message text, as the TUI's
tangent merge relies on. A typed chat prompt never sends it.`,
	"text.userMessageTag": `SENT on every chat prompt as the marotte turn id the prompt opened, never on a
step message. KAS stores it verbatim on the user row and on the turn_start that runs the prompt
(extractUserMessageTag; 1 to 256 characters) and echoes it on that turn_start live and on replay, so
the bracket names the turn it opens: a turn_start with another tag or none is an agent run and
never binds the waiting prompt, and the replay merge pairs a turn on the tag it echoes.`,
	"text.callerLabel": `SENT on every chat prompt a program sent, carrying its sender: the name a program
gave through marotte's API (/api/command or a notify), or "api" when it gave none. KAS 3.1.0 has no sender field:
session/prompt's _meta.kiro schema is passthrough, so runAdmittedPrompt keeps the key on the user row it
persists and replays, where a client reading the session's transcript tells a typed prompt from one a
program sent. The model reads only the prompt blocks, so the key frames nothing for the agent. The
user's own prompt sends none, and a tangent's summary or merge prompt is marked by displayText instead.`,
	"enum.outputStyle": `SENT on a prompt when the user picked a non-default output style (output_style).
KAS maps the id to a style instruction for THAT turn only (an unknown id reads as default, and a
continuation or agent-initiated prompt gets none), so it rides every user prompt rather than a
session door. The default id is never sent: absent already means default.`,
	"env.KIRO_DISABLE_SESSION_TITLE_LLM": `WITHHELD. From kiro-cli 3.8.0 it is the only gate on kickoffLlmSessionTitle,
which no longer consults the feature registry, so every session gets the fast-model
title call on its first prompt unless this is "true". It is environment-only and
engine-wide, and the one engine serves chats, whose titles name History rows. No
session-level seat exists for it, so the title call on a workflow step's first
prompt is an accepted cost.`,
	"capability.inactiveItems": `SENT beside configurationState on the engine's initialize, so
_kiro/configuration/getState also lists the items another layer displaced or
switched off (agents, workflows, steering docs, MCP servers), each with the
layer that decided it. The Docs tab and MCP cards badge them; without it a
replaced agent looks loaded and a disabled server looks configured.`,
	"capability.sessionScopedMcpStatus": `SENT on the engine's initialize. KAS reads
clientMeta.sessionScopedMcpStatus === true and then sends each session only its own MCP
servers, its subagent scopes included, and its own connect failures, instead of the union
of every session's servers re-sent to all of them on any change. It also stops re-sending
at a session's close, so marotte keeps one view per session and drops it when the session
ends (internal/agent/mcp_registry.go).`,
	"text.overrideSessionId": `SENT on session/new with the id marotte minted (ids.NewSessionID). KAS takes it
as the new session's id (newSessionAdmitted: overrideSessionId ?? a fresh
"sess_" UUID), so every frame it sends for the session, the ones before the
reply included, names an id whose lane already exists. A load names its id
itself and sends none.`,
	"capability.requireExisting": `SENT on session/load only, as a bare true. KAS's load schema takes it as
requireExisting: literal(true), and with it a load of an id that is neither a
settled resident nor on disk throws SessionNotFoundError (-32000 "Session '<id>'
not found") before hydration, instead of creating a blank session under that id
that no reply tells apart from a real load. marotte.SessionRecordGone reads the
refusal as a lost record. session/new names no existing session and sends none.`,
}

// absentTrue is the rows whose key KAS resolves to TRUE when ABSENT, which inverts the reading
// of send: NOT sending the key is what enables the feature, and sending {"enabled": false} is
// what turns it off. TestAbsentTrueMatchesTheBundle checks it against the agent server.
var absentTrue = map[string]bool{"setting.semanticReview": true}

// TestEveryBecauseNamesARow keeps the reasons and the table in step: a reason whose row is
// gone explains nothing.
func TestEveryBecauseNamesARow(t *testing.T) {
	rows := make(map[string]bool, len(table))
	for _, row := range table {
		rows[rowID(row)] = true
	}
	for id := range because {
		if !rows[id] {
			t.Errorf("because names %s, which is not a table row", id)
		}
	}
	for id := range absentTrue {
		if !rows[id] {
			t.Errorf("absentTrue names %s, which is not a table row", id)
		}
	}
}
