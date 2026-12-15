// Package wirespec is the single source of truth for marotte's wire contract: the
// registered wire types, the enums, their TypeScript names, and the SSE
// events cmd/wire-codegen feeds into wiregen to emit static-src/wire/*.gen.ts.
//
// Build-time only: imported by cmd/wire-codegen and tests, never the server, or
// go/packages would enter the binary. No endpoint table: the server's routes are not built
// from one, so a table here would be an unverified copy of the routing.
package wirespec

import (
	"github.com/cplieger/go/wiregen/v3"
	"github.com/cplieger/marotte/internal/auth"
	"github.com/cplieger/marotte/internal/botfile"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/forges"
	"github.com/cplieger/marotte/internal/git"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/mcp"
	"github.com/cplieger/marotte/internal/rule"
	"github.com/cplieger/marotte/internal/server"
	"github.com/cplieger/marotte/internal/sshhosts"
)

// wireTypes lists the types no event reaches; wiregen generates every struct or named map an event or a
// listed type reaches as if it were listed.
var wireTypes = []wiregen.Type{
	wiregen.TypeRef[marotte.HookRefusal](),
	// The MCP App mount's request and REST response. No `Payload` suffix.
	wiregen.TypeRef[marotte.McpAppMountRequest](),
	wiregen.TypeRef[marotte.McpAppMount](),
	wiregen.TypeRef[marotte.McpAppData](),
	// A view call's request, its NDJSON answer lines and an ask's answer. No `Payload` suffix.
	wiregen.TypeRef[marotte.McpAppCallRequest](),
	wiregen.TypeRef[marotte.McpAppCallLine](),
	wiregen.TypeRef[marotte.McpAppCallError](),
	wiregen.TypeRef[marotte.McpAppAskAnswer](),
	wiregen.TypeRef[marotte.ToolInteraction](),
	wiregen.TypeRef[marotte.ToolTruncation](),
	wiregen.TypeRef[marotte.ToolCall](),
	// A REST response. No `Payload` suffix, so the SSE-binding test exempts it.
	wiregen.TypeRef[marotte.ToolCallBulk](),
	wiregen.TypeRef[marotte.PlanEntry](),
	// The turn entry log: the envelope, the open-entry shape and the payloads. No `Payload` suffix.
	wiregen.TypeRef[marotte.EntryPrompt](),
	wiregen.TypeRef[marotte.EntryTurnOpen](),
	wiregen.TypeRef[marotte.EntryTurnBind](),
	wiregen.TypeRef[marotte.WakeSteer](),
	wiregen.TypeRef[marotte.EntryTurnWake](),
	wiregen.TypeRef[marotte.EntryRunNamed](),
	wiregen.TypeRef[marotte.EntryText](),
	wiregen.TypeRef[marotte.EntryThinking](),
	wiregen.TypeRef[marotte.EntryToolCall](),
	wiregen.TypeRef[marotte.EntryToolResult](),
	wiregen.TypeRef[marotte.EntryToolRan](),
	wiregen.TypeRef[marotte.EntryAppCall](),
	wiregen.TypeRef[marotte.EntrySteer](),
	wiregen.TypeRef[marotte.EntrySteerAck](),
	wiregen.TypeRef[marotte.EntrySteerDelivered](),
	wiregen.TypeRef[marotte.EntrySteerCleared](),
	wiregen.TypeRef[marotte.EntryPlan](),
	wiregen.TypeRef[marotte.EntryCompaction](),
	wiregen.TypeRef[marotte.EntryCompactionFailed](),
	wiregen.TypeRef[marotte.EntrySafetyBlocked](),
	wiregen.TypeRef[marotte.EntryModelSwitched](),
	wiregen.TypeRef[marotte.EntryModelRouted](),
	wiregen.TypeRef[marotte.EntryModelFallback](),
	wiregen.TypeRef[marotte.EntryModeSwitched](),
	wiregen.TypeRef[marotte.EntryProfileSwitched](),
	wiregen.TypeRef[marotte.EntryTurnRevert](),
	wiregen.TypeRef[marotte.EntryContextReset](),
	wiregen.TypeRef[marotte.EntryReconciled](),
	wiregen.TypeRef[marotte.SessionMode](),
	wiregen.TypeRef[marotte.SessionModel](),
	wiregen.TypeRef[marotte.OutputStyle](),
	// Registered so the pre-session catalog fetch reads a generated decoder, not a cast.
	wiregen.TypeRef[marotte.ConfigTemplateResponse](),
	// Listed because RunEntryView embeds it, and wiregen flattens an embedded struct without generating it.
	wiregen.TypeRef[marotte.RunEntry](),
	// GET /api/bots/{id}/setup and /memory. No `Payload` suffix, so the SSE-binding test exempts them.
	wiregen.TypeRef[marotte.Bot](),
	wiregen.TypeRef[marotte.BotPauseHold](),
	wiregen.TypeRef[marotte.BotMemoryStat](),
	wiregen.TypeRef[marotte.BotSetup](),
	wiregen.TypeRef[marotte.BotMemoryText](),
	wiregen.TypeRef[marotte.BotEngine](),
	// A Bot's rules, as the setup reads them; POST /api/bots/{id}/rules/test's answer; GET /api/bots/rule-catalog.
	wiregen.TypeRef[rule.Rule](),
	wiregen.TypeRef[rule.Spec](),
	wiregen.TypeRef[rule.Trigger](),
	wiregen.TypeRef[rule.TriggerLimits](),
	wiregen.TypeRef[rule.EveryTrigger](),
	wiregen.TypeRef[rule.AtTrigger](),
	wiregen.TypeRef[rule.Cond](),
	wiregen.TypeRef[rule.Leaf](),
	wiregen.TypeRef[rule.EventLeaf](),
	wiregen.TypeRef[rule.TimeLeaf](),
	wiregen.TypeRef[rule.LastRanLeaf](),
	wiregen.TypeRef[rule.ByLeaf](),
	wiregen.TypeRef[rule.Status](),
	wiregen.TypeRef[rule.Mark](),
	wiregen.TypeRef[rule.Press](),
	wiregen.TypeRef[rule.QueuedEvent](),
	wiregen.TypeRef[rule.TriggerState](),
	wiregen.TypeRef[rule.DayCount](),
	wiregen.TypeRef[marotte.RuleTestLeaf](),
	// The Bot file, as POST /api/bots/{id}/import answers it.
	wiregen.TypeRef[botfile.File](),
	wiregen.TypeRef[botfile.RuleEntry](),
	wiregen.TypeRef[botfile.ImportAnswer](),
	wiregen.TypeRef[botfile.Notice](),
	wiregen.TypeRef[botfile.ImportError](),
	wiregen.TypeRef[marotte.RuleTestWait](),
	wiregen.TypeRef[marotte.RuleTestAnswer](),
	wiregen.TypeRef[rule.Words](),
	wiregen.TypeRef[rule.Bounds](),
	wiregen.TypeRef[rule.Param](),
	wiregen.TypeRef[rule.KindEntry](),
	wiregen.TypeRef[rule.LeafEntry](),
	wiregen.TypeRef[rule.OpEntry](),
	wiregen.TypeRef[rule.LimitBounds](),
	wiregen.TypeRef[rule.Catalog](),
	wiregen.TypeRef[marotte.FileChange](),
	wiregen.TypeRef[marotte.TurnFirstOutput](),
	wiregen.TypeRef[marotte.ContextPart](),
	wiregen.TypeRef[marotte.ContextItem](),
	wiregen.TypeRef[marotte.ContextMedia](),
	wiregen.TypeRef[marotte.ContextCategory](),
	wiregen.TypeRef[marotte.ContextBreakdown](),
	wiregen.TypeRef[marotte.EntryTurnClose](),
	wiregen.TypeRef[marotte.EntryStepGraded](),
	wiregen.TypeRef[marotte.EntryJobEnded](),
	wiregen.TypeRef[marotte.EntryCodeReviewNotice](),
	wiregen.TypeRef[marotte.SubjectStamp](),
	wiregen.TypeRef[marotte.EnvironmentCreateRequest](),
	wiregen.TypeRef[marotte.EnvironmentUpdateRequest](),
	wiregen.TypeRef[marotte.EnvironmentNetwork](),
	wiregen.TypeRef[marotte.TabList](),
	// A close_tab or delete_chat confirmation, and the impact a close_impact_changed refusal answers.
	wiregen.TypeRef[marotte.ChatWork](),
	wiregen.TypeRef[marotte.CloseImpact](),
	wiregen.TypeRef[marotte.PreviewGrantRequest](),
	wiregen.TypeRef[marotte.PreviewHint](),
	wiregen.TypeRef[marotte.PreviewGrant](),
	wiregen.TypeRef[marotte.PreviewStamp](),
	wiregen.TypeRef[marotte.SpecProgress](),
	wiregen.TypeRef[marotte.SpecTruncated](),
	wiregen.TypeRef[marotte.SpecTaskNode](),
	wiregen.TypeRef[marotte.SpecDoc](),
	wiregen.TypeRef[marotte.SpecApproval](),
	wiregen.TypeRef[marotte.SpecDir](),
	wiregen.TypeRef[marotte.MCPStatusResponse](),
	wiregen.TypeRef[marotte.AccountUsageBreakdown](),
	wiregen.TypeRef[marotte.AccountUsage](),
	wiregen.TypeRef[marotte.PolicyRuleCore](),
	wiregen.TypeRef[marotte.PolicyRule](),
	wiregen.TypeRef[marotte.SecurityProfile](),
	wiregen.TypeRef[marotte.SecurityProfileView](),
	wiregen.TypeRef[marotte.PolicyView](),
	wiregen.TypeRef[marotte.PolicyExplainResult](),
	wiregen.TypeRef[marotte.CodeIndexView](),
	wiregen.TypeRef[marotte.SubagentTranscript](),
	wiregen.TypeRef[marotte.SubagentPromptRequest](),
	wiregen.TypeRef[marotte.BackgroundJobsView](),
	wiregen.TypeRef[marotte.BackgroundJobOutput](),
	wiregen.TypeRef[marotte.ToolInfo](),
	wiregen.TypeRef[marotte.SystemTool](),
	wiregen.TypeRef[marotte.AptPackage](),
	wiregen.TypeRef[marotte.ToolsList](),
	wiregen.TypeRef[marotte.ToolCatalogHit](),
	wiregen.TypeRef[marotte.ToolsSearchResponse](),
	wiregen.TypeRef[marotte.ToolJobAccepted](),
	wiregen.TypeRef[marotte.ToolRemoveResponse](),
	wiregen.TypeRef[marotte.ToolsJobsResponse](),
	wiregen.TypeRef[marotte.ToolCatalogInfo](),
	// GET /api/slash-commands (one chat's list with ?chat_id=) and GET /api/steering/issues.
	wiregen.TypeRef[marotte.SlashArgument](),
	wiregen.TypeRef[marotte.SlashCommand](),
	wiregen.TypeRef[marotte.SlashCommandsResponse](),
	wiregen.TypeRef[marotte.SteeringIssue](),
	wiregen.TypeRef[marotte.SteeringIssuesResponse](),
	wiregen.TypeRef[marotte.Recipe](),
	wiregen.TypeRef[marotte.RecipesResponse](),
	// GET /api/sessions, so the History picker can tell "nothing to resume" from a failed read.
	wiregen.TypeRef[marotte.ResumableSession](),
	wiregen.TypeRef[marotte.WorkflowRun](),
	wiregen.TypeRef[marotte.RunStanding](),
	wiregen.TypeRef[marotte.SessionListResponse](),
	wiregen.TypeRef[marotte.LiveRunsResponse](),
	// GET /api/runs/health, an agent's read; no page decodes it yet.
	wiregen.TypeRef[marotte.OpenToolCall](),
	wiregen.TypeRef[marotte.StepHealthRow](),
	wiregen.TypeRef[marotte.RunHealthRow](),
	wiregen.TypeRef[marotte.RunsHealthResponse](),
	// REST replies; no `Payload` suffix, so the SSE-binding test exempts them.
	wiregen.TypeRef[marotte.RunControlsResponse](),
	wiregen.TypeRef[marotte.RunRetriedResponse](),
	wiregen.TypeRef[marotte.RunLaunchRequest](),
	wiregen.TypeRef[marotte.RunLaunchedResponse](),
	// A request the client composes, generated so a rename cannot land on one side only.
	wiregen.TypeRef[marotte.RunAnswerRequest](),
	wiregen.TypeRef[marotte.RunStepMessageRequest](),
	wiregen.TypeRef[marotte.RunStepMessageResponse](),
	wiregen.TypeRef[marotte.RunStepSteerRequest](),
	wiregen.TypeRef[marotte.RunExtendRequest](),
	wiregen.TypeRef[marotte.RunFinishLoopRequest](),
	wiregen.TypeRef[marotte.RunStepEndRequest](),
	// The edit_context command's reply.
	wiregen.TypeRef[marotte.ContextFileEntry](),
	wiregen.TypeRef[marotte.ContextFileLine](),
	wiregen.TypeRef[marotte.EditContextResult](),
	// Requests a page composes: its view and what it did with a notice.
	wiregen.TypeRef[marotte.TabRef](),
	wiregen.TypeRef[marotte.PageView](),
	wiregen.TypeRef[marotte.NoticeReport](),
	// GET /api/runs/{id}'s `plan_update`, a read reply too.
	wiregen.TypeRef[marotte.RunPlanUpdate](),
	// GET /api/runs/{id}'s `step_ends`, a read reply like `open_asks`.
	wiregen.TypeRef[marotte.RunStepEnd](),
	wiregen.TypeRef[marotte.RunStepStart](),
	// GET /api/runs/{id}/steps/{path}. No omitempty, so `state` is REQUIRED in TypeScript.
	wiregen.TypeRef[marotte.RunStepTranscript](),
	// GET /api/runs/{id}/steps/{path}/capture.
	wiregen.TypeRef[marotte.RunStepCapture](),
	// GET /api/config/standing.
	wiregen.TypeRef[marotte.ConfigStanding](),
	wiregen.TypeRef[marotte.AgentLoadError](),
	wiregen.TypeRef[marotte.LoadedFiles](),
	wiregen.TypeRef[marotte.ConfigStandingResponse](),
	// GET /api/settings. No omitempty, so the client holds no defaults of its own.
	wiregen.TypeRef[marotte.KiroDefault](),
	wiregen.TypeRef[marotte.ModelFallback](),
	wiregen.TypeRef[marotte.ModelPicker](),
	wiregen.TypeRef[marotte.PctRange](),
	wiregen.TypeRef[marotte.KnowledgeChunking](),
	wiregen.TypeRef[marotte.SettingLock](),
	wiregen.TypeRef[marotte.DeviceMemory](),
	wiregen.TypeRef[marotte.EffectiveSettings](),
	wiregen.TypeRef[forges.ForgeError](),
	wiregen.TypeRef[forges.ConfiguredForge](),
	wiregen.TypeRef[forges.RepoSuccessor](),
	wiregen.TypeRef[forges.Affordance](),
	wiregen.TypeRef[forges.RepoAffordances](),
	// GET /api/forges/{id}/capabilities, both scopes keyed by capability.
	wiregen.TypeRef[forges.Capabilities](),
	wiregen.TypeRef[forges.Repo](),
	wiregen.TypeRef[forges.RepoList](),
	wiregen.TypeRef[forges.PRList](),
	wiregen.TypeRef[forges.Issue](),
	wiregen.TypeRef[forges.IssueList](),
	wiregen.TypeRef[forges.Check](),
	wiregen.TypeRef[forges.CommitChecks](),
	wiregen.TypeRef[forges.PRDetail](),
	wiregen.TypeRef[forges.MergeOutcome](),
	wiregen.TypeRef[forges.MergeResult](),
	wiregen.TypeRef[forges.PRChanged](),
	wiregen.TypeRef[forges.MergeStatus](),
	wiregen.TypeRef[forges.InventoryList](),
	wiregen.TypeRef[forges.InventoryRefresh](),
	wiregen.TypeRef[forges.OwnerScopes](),
	wiregen.TypeRef[forges.ProbeResult](),
	wiregen.TypeRef[forges.Release](),
	wiregen.TypeRef[forges.ReleaseList](),
	wiregen.TypeRef[forges.Label](),
	wiregen.TypeRef[forges.LabelList](),
	wiregen.TypeRef[forges.DeviceFlowResponse](),
	wiregen.TypeRef[forges.PollResult](),
	// POST /api/forges/login's 200 answer.
	wiregen.TypeRef[forges.LoginResult](),
	wiregen.TypeRef[forges.Detection](),
	wiregen.TypeRef[auth.LoginChoice](),
	wiregen.TypeRef[auth.WhoamiResponse](),
	// POST /api/login's 200 answer: the attempt the login poll waits on.
	wiregen.TypeRef[auth.LoginResponse](),
	// POST /api/login/choice's body: the pick for one of whoami's loginChoices.
	wiregen.TypeRef[auth.LoginChoiceRequest](),
	wiregen.TypeRef[auth.LoginOptions](),
	// The search replies embed textsearch.Tally, which wiregen flattens, so
	// `scanned`/`matched`/`truncated` are REQUIRED on every one.
	wiregen.TypeRef[chat.Hit](),
	wiregen.TypeRef[chat.SubagentHit](),
	wiregen.TypeRef[chat.SearchResult](),
	wiregen.TypeRef[chat.Match](),
	wiregen.TypeRef[chat.SearchAllResult](),
	// GET /api/files/search, the third search reply on the same tally.
	wiregen.TypeRef[filebrowse.MatchRange](),
	wiregen.TypeRef[filebrowse.FileMatch](),
	wiregen.TypeRef[filebrowse.FileSearchResult](),
	// The file viewer: stat, the whole read, the save reply and their refusal body.
	wiregen.TypeRef[filebrowse.FileStat](),
	wiregen.TypeRef[filebrowse.FileRead](),
	wiregen.TypeRef[filebrowse.FileWriteResult](),
	wiregen.TypeRef[filebrowse.FileRefusal](),
	// GET /api/git/show, the diff view's base side, and its refusal.
	wiregen.TypeRef[git.ShowResponse](),
	wiregen.TypeRef[git.ShowRefusal](),
	// GET /api/git/local-work, what removing a local copy loses, which the remove presents.
	wiregen.TypeRef[git.LocalWork](),
	// GET /api/mcp/registry/search and its entry family.
	wiregen.TypeRef[mcp.RegistryEnvVar](),
	wiregen.TypeRef[mcp.RegistryHeader](),
	wiregen.TypeRef[mcp.RegistryPackage](),
	wiregen.TypeRef[mcp.RegistryRemote](),
	wiregen.TypeRef[mcp.RegistryEntry](),
	wiregen.TypeRef[mcp.RegistrySearchResult](),
	wiregen.TypeRef[mcp.RegistrySearchFailure](),
	wiregen.TypeRef[mcp.IdentityProvider](),
	wiregen.TypeRef[mcp.IdentityProviderResponse](),
	// GET /api/workspace/kiro-docs.
	wiregen.TypeRef[server.KiroDoc](),
	wiregen.TypeRef[server.KiroDocsResponse](),
	// The /api/ssh answers, the host save body and the coded refusal.
	wiregen.TypeRef[sshhosts.View](),
	wiregen.TypeRef[sshhosts.Save](),
	wiregen.TypeRef[sshhosts.Verification](),
	wiregen.TypeRef[sshhosts.Key](),
	wiregen.TypeRef[sshhosts.Host](),
	wiregen.TypeRef[sshhosts.Problem](),
	wiregen.TypeRef[sshhosts.Backup](),
	wiregen.TypeRef[sshhosts.Scan](),
	wiregen.TypeRef[sshhosts.HostKey](),
	wiregen.TypeRef[sshhosts.CheckResult](),
	wiregen.TypeRef[sshhosts.HostInput](),
	wiregen.TypeRef[sshhosts.Refusal](),
	wiregen.TypeRef[sshhosts.FieldError](),
}

// Members are the type's constants in its own package. Each is a vocabulary a client branch or
// wording table must cover TOTALLY, so one generated union makes a missing arm a compile error in
// both languages.
var wireEnums = []wiregen.EnumRef{
	wiregen.StringEnum[marotte.ToolKind](),
	wiregen.StringEnum[marotte.ToolStatus](),
	// The load card's glyph is picked by it, so the icon table must be total.
	wiregen.StringEnum[marotte.LoadedType](),
	// The denial block words each basis, so its Record must be total.
	wiregen.StringEnum[marotte.DenialBasis](),
	wiregen.StringEnum[marotte.PlanStatus](),
	wiregen.StringEnum[marotte.StopReason](),
	wiregen.StringEnum[marotte.ErrorCode](),
	wiregen.StringEnum[forges.Kind](),
	// Settings → Integrations, the PR tab and the merge dialog each switch over it.
	wiregen.StringEnum[forges.ForgeStatus](),
	// The rule producing it is implemented in BOTH languages.
	wiregen.StringEnum[marotte.TurnOutcome](),
	// turn_close.failure_kind; the turn notice's remedy button branches on it.
	wiregen.StringEnum[marotte.FailureKind](),
	// The sign-in banner, the account button and the status card branch on both.
	wiregen.StringEnum[marotte.SignInState](),
	wiregen.StringEnum[marotte.SignInCause](),
	// The notice banner's level is mapped from it, so the decoder refuses any other value.
	wiregen.StringEnum[marotte.KiroNoticeSeverity](),
	// Five client surfaces branch on it.
	wiregen.StringEnum[marotte.TurnSeverity](),
	// The entry dispatcher's switch; the decoder rejects a kind with no arm.
	wiregen.StringEnum[marotte.EntryKind](),
	// The card's app call rows word each.
	wiregen.StringEnum[marotte.AppCallDecider](),
	wiregen.StringEnum[marotte.AppCallStatus](),
	// The revert's cause, keying the client's wording record.
	wiregen.StringEnum[marotte.TurnRevertCause](),
	// The reset row words each cause, keying the client's wording record.
	wiregen.StringEnum[marotte.ContextResetCause](),
	// The job card's end line words each state.
	wiregen.StringEnum[marotte.BackgroundJobState](),
	// The turn header words each wake reason and note, so both tables must be total.
	wiregen.StringEnum[marotte.WakeReason](),
	wiregen.StringEnum[marotte.WakeNote](),
	// The banner says who switched the mode.
	wiregen.StringEnum[marotte.ModeSwitchSource](),
	// The client words a KAS repin's reason, so its wording table must be total.
	wiregen.StringEnum[marotte.ModelSwitchReason](),
	// turn_open.source, spelled once for both languages.
	wiregen.StringEnum[marotte.TurnOpenSourceName](),
	wiregen.StringEnum[marotte.SafetyStatus](),
	wiregen.StringEnum[marotte.KnowledgeIndexingPhase](),
	wiregen.StringEnum[marotte.KnowledgeIndexingStatus](),
	// The client's label switch over it must be TOTAL.
	wiregen.StringEnum[marotte.SteerOrigin](),
	// The renderer branches on it, and absence is a third answer.
	wiregen.StringEnum[marotte.SteerState](),
	// Worded, not branched on: `Record<SteerReason, string>` fails on an unworded reason.
	wiregen.StringEnum[marotte.SteerReason](),
	// The dock's row controls branch on it, so the branch must be total.
	wiregen.StringEnum[marotte.SteerRowState](),
	// The toast colour is chosen by it, so the client fold must be total.
	wiregen.StringEnum[marotte.NoticeLevel](),
	// A notification's kind picks its Settings switch on the page.
	wiregen.StringEnum[marotte.PushKind](),
	wiregen.StringEnum[marotte.NoticeOutcome](),
	wiregen.StringEnum[marotte.RunProgressKind](),
	// The client folds over both status vocabularies.
	wiregen.StringEnum[marotte.RunStatus](),
	wiregen.StringEnum[marotte.RunNodeStatus](),
	// History words each standing, so the fold must be total.
	wiregen.StringEnum[marotte.RunStandingKind](),
	// The run composer words the delivery and each refusal, so both folds must be total.
	wiregen.StringEnum[marotte.RunStepMessageVerb](),
	wiregen.StringEnum[marotte.RunStepMessageRefusal](),
	// The run tab sends one of these, so the client cannot spell a status KAS refuses.
	wiregen.StringEnum[marotte.RunStepEndStatus](),
	wiregen.StringEnum[marotte.RunStepEndRefusal](),
	// A card labels its text and words its blocker from these, and the answer's refusal from the code.
	wiregen.StringEnum[marotte.RunAskText](),
	wiregen.StringEnum[marotte.RunAskBlocker](),
	wiregen.StringEnum[marotte.RunAskRefusal](),
	// POST /api/runs's refusals, so a script launching runs branches on one spelling of each code.
	wiregen.StringEnum[marotte.RunLaunchRefusal](),
	// Registered for CatalogState's reason below.
	wiregen.StringEnum[marotte.RunStepTranscriptState](),
	wiregen.StringEnum[marotte.DecisionKind](),
	wiregen.StringEnum[marotte.SettledBy](),
	wiregen.StringEnum[marotte.AlwaysAllowBlock](),
	wiregen.StringEnum[marotte.RejectionNote](),
	// The permission card labels each reach, so its label table must be total.
	wiregen.StringEnum[marotte.AlwaysReach](),
	// One definition of the tab kinds; TabSubject.kind fails the decoder on an unknown one.
	wiregen.StringEnum[marotte.TabKind](),
	// BotSummary.state fails the decoder on an unknown one; the Bot row's meta branches on it.
	wiregen.StringEnum[marotte.BotState](),
	// The Rules block's notice, the dry run's words and the editor's pickers branch on these.
	wiregen.StringEnum[marotte.BotEngineState](),
	wiregen.StringEnum[marotte.RuleTestOutcome](),
	wiregen.StringEnum[marotte.RuleTestValue](),
	wiregen.StringEnum[marotte.RuleWaitReason](),
	wiregen.StringEnum[rule.TriggerKind](),
	wiregen.StringEnum[rule.HoldPolicy](),
	wiregen.StringEnum[rule.Anchor](),
	wiregen.StringEnum[rule.AtDays](),
	wiregen.StringEnum[rule.CondOp](),
	wiregen.StringEnum[rule.LeafKind](),
	wiregen.StringEnum[rule.FieldOp](),
	wiregen.StringEnum[botfile.NoticeCode](),
	wiregen.StringEnum[rule.FieldType](),
	wiregen.StringEnum[rule.PressOutcome](),
	// The composer's placeholder and the chat-options menu's radio branch on it.
	wiregen.StringEnum[marotte.InterruptMode](),
	// The dock and the composer draw the run order from these, and branch on each.
	wiregen.StringEnum[marotte.RunEntryKind](),
	wiregen.StringEnum[marotte.RunEntryState](),
	wiregen.StringEnum[marotte.RunEntryOrigin](),
	wiregen.StringEnum[marotte.RunWant](),
	wiregen.StringEnum[marotte.RunWaitAfter](),
	wiregen.StringEnum[marotte.SendVerb](),
	wiregen.StringEnum[marotte.SendNowKind](),
	// The spec page labels a segment by its role.
	wiregen.StringEnum[marotte.SpecDocRole](),
	// The client branches on the verdict to decide whether to retry and what to say.
	wiregen.StringEnum[marotte.CatalogState](),
	wiregen.StringEnum[marotte.CatalogReason](),
	// Registered for CatalogState's reason: the History picker branches on it.
	wiregen.StringEnum[marotte.ReadState](),
	// "marotte could not ask" must render a retry, not a sign-in prompt.
	wiregen.StringEnum[auth.WhoamiState](),
	wiregen.StringEnum[mcp.Transport](),
	// The badge shows any state but installing as a failed install, so an unknown one is refused.
	wiregen.StringEnum[marotte.MCPPrewarmState](),
	// The engine banner and the Settings restart control branch on it.
	wiregen.StringEnum[marotte.EngineState](),
	// Each kind resolves to a different rendered surface; the decoder is strict.
	wiregen.StringEnum[chat.SegmentKind](),
	// A hit's item kind picks the element find-in-chat lands on; the decoder is strict.
	wiregen.StringEnum[chat.ItemKind](),
	// The client branches on it to say "wait" or "narrow the query".
	wiregen.StringEnum[mcp.RegistryFailureReason](),
	// Directory, name and content rows open differently; the decoder is strict.
	wiregen.StringEnum[filebrowse.FileMatchKind](),
	// The MCP panel treats "user" as marotte's own row and words every other origin.
	wiregen.StringEnum[marotte.Origin](),
	// The preview toolbar maps a hint onto its width radios, so the map is total.
	wiregen.StringEnum[marotte.PreviewPreset](),
	wiregen.StringEnum[marotte.PreviewHintSource](),
	// The slash menu disables prompt and steering rows mid-turn.
	wiregen.StringEnum[marotte.SlashCommandKind](),
	// The viewer's refusal arms and the stale-save surface branch on these.
	wiregen.StringEnum[filebrowse.RefusalCode](),
	wiregen.StringEnum[filebrowse.ContentKind](),
	wiregen.StringEnum[filebrowse.ReadOnlyReason](),
	// The diff view names the view a refused base gets from it.
	wiregen.StringEnum[git.ShowRefusalCode](),
	// The SSH hosts section words each state, code and refusal, so its tables must be total.
	wiregen.StringEnum[sshhosts.ProblemCode](),
	wiregen.StringEnum[sshhosts.ScanState](),
	wiregen.StringEnum[sshhosts.CheckCode](),
	wiregen.StringEnum[sshhosts.Reason](),
	wiregen.StringEnum[sshhosts.KeyStatus](),
	wiregen.StringEnum[sshhosts.BackupState](),
	wiregen.StringEnum[sshhosts.VerificationState](),
	wiregen.StringEnum[sshhosts.MappingState](),
	wiregen.StringEnum[sshhosts.VerificationReason](),
}

// tsNames gives a type the TypeScript name it takes in place of its Go name, where the bare name would
// clash or read ambiguously in TypeScript's one namespace.
var tsNames = map[wiregen.Type]string{
	wiregen.TypeRef[forges.Kind]():        "ForgeKind",
	wiregen.TypeRef[marotte.Origin]():     "MCPOrigin",
	wiregen.TypeRef[rule.Anchor]():        "RuleAnchor",
	wiregen.TypeRef[botfile.NoticeCode](): "BotImportNoticeCode",

	wiregen.TypeRef[sshhosts.ProblemCode]():        "SSHProblemCode",
	wiregen.TypeRef[sshhosts.ScanState]():          "SSHScanState",
	wiregen.TypeRef[sshhosts.CheckCode]():          "SSHCheckCode",
	wiregen.TypeRef[sshhosts.Reason]():             "SSHRefusalCode",
	wiregen.TypeRef[sshhosts.KeyStatus]():          "SSHKeyStatus",
	wiregen.TypeRef[sshhosts.BackupState]():        "SSHBackupState",
	wiregen.TypeRef[sshhosts.VerificationState]():  "SSHVerificationState",
	wiregen.TypeRef[sshhosts.MappingState]():       "SSHMappingState",
	wiregen.TypeRef[sshhosts.VerificationReason](): "SSHVerificationReason",

	wiregen.TypeRef[rule.Spec]():        "RuleSpec",
	wiregen.TypeRef[rule.Trigger]():     "RuleTrigger",
	wiregen.TypeRef[rule.Cond]():        "RuleCond",
	wiregen.TypeRef[rule.Leaf]():        "RuleLeaf",
	wiregen.TypeRef[rule.Status]():      "RuleStatus",
	wiregen.TypeRef[rule.Mark]():        "RuleMark",
	wiregen.TypeRef[rule.QueuedEvent](): "RuleQueuedEvent",
	wiregen.TypeRef[rule.DayCount]():    "RuleDayCount",
	wiregen.TypeRef[rule.Catalog]():     "RuleCatalog",
	wiregen.TypeRef[rule.Words]():       "RuleWords",
	wiregen.TypeRef[rule.Bounds]():      "RuleBounds",
	wiregen.TypeRef[rule.Param]():       "RuleParam",
	wiregen.TypeRef[rule.KindEntry]():   "RuleKindEntry",
	wiregen.TypeRef[rule.LeafEntry]():   "RuleLeafEntry",
	wiregen.TypeRef[rule.OpEntry]():     "RuleOpEntry",
	wiregen.TypeRef[rule.LimitBounds](): "RuleLimitBounds",

	wiregen.TypeRef[botfile.File]():         "BotFile",
	wiregen.TypeRef[botfile.RuleEntry]():    "BotFileRule",
	wiregen.TypeRef[botfile.ImportAnswer](): "BotImportAnswer",
	wiregen.TypeRef[botfile.Notice]():       "BotImportNotice",
	wiregen.TypeRef[botfile.ImportError]():  "BotImportError",

	wiregen.TypeRef[sshhosts.View]():         "SSHView",
	wiregen.TypeRef[sshhosts.Key]():          "SSHKey",
	wiregen.TypeRef[sshhosts.Host]():         "SSHHost",
	wiregen.TypeRef[sshhosts.Problem]():      "SSHProblem",
	wiregen.TypeRef[sshhosts.Scan]():         "SSHScan",
	wiregen.TypeRef[sshhosts.HostKey]():      "SSHHostKey",
	wiregen.TypeRef[sshhosts.CheckResult]():  "SSHCheck",
	wiregen.TypeRef[sshhosts.HostInput]():    "SSHHostInput",
	wiregen.TypeRef[sshhosts.Refusal]():      "SSHRefusal",
	wiregen.TypeRef[sshhosts.FieldError]():   "SSHFieldError",
	wiregen.TypeRef[sshhosts.Save]():         "SSHSave",
	wiregen.TypeRef[sshhosts.Verification](): "SSHVerification",
	wiregen.TypeRef[sshhosts.Backup]():       "SSHBackup",
}

// Both directions are asserted by TestRegistry_EveryRegisteredPayloadHasAnSSEBinding.
var wireEvents = []wiregen.Event{
	{Name: "chat_created", Data: wiregen.TypeRef[marotte.ChatHeader]()},
	{Name: "chat_deleted", Data: wiregen.TypeRef[marotte.ChatDeletedPayload]()},
	{Name: "chat_updated", Data: wiregen.TypeRef[marotte.ChatHeader]()},
	{Name: "code_references", Data: wiregen.TypeRef[marotte.CodeReferencesPayload]()},
	{Name: "connected", Data: wiregen.TypeRef[marotte.ConnectedPayload]()},
	{Name: "decision_settled", Data: wiregen.TypeRef[marotte.DecisionSettledPayload]()},
	{Name: "draft_changed", Data: wiregen.TypeRef[marotte.DraftChangedPayload]()},
	{Name: "pending_snapshot", Data: wiregen.TypeRef[marotte.PendingSnapshotPayload]()},
	{Name: "status_snapshot", Data: wiregen.TypeRef[marotte.StatusSnapshotPayload]()},
	{Name: "elicitation_needed", Data: wiregen.TypeRef[marotte.ElicitationNeededPayload]()},
	{Name: "user_input_needed", Data: wiregen.TypeRef[marotte.UserInputNeededPayload]()},
	{Name: "error", Data: wiregen.TypeRef[marotte.ErrorPayload]()},
	{Name: "governance_state", Data: wiregen.TypeRef[marotte.GovernanceStatePayload]()},
	{Name: "mcp_status", Data: wiregen.TypeRef[marotte.MCPStatusPayload]()},
	{Name: "mcp_prewarm", Data: wiregen.TypeRef[marotte.MCPPrewarmPayload]()},
	{Name: "mcp_sign_in_closed", Data: wiregen.TypeRef[marotte.MCPSignInClosedPayload]()},
	{Name: "mcp_identity_provider", Data: wiregen.TypeRef[marotte.MCPIdentityProviderPayload]()},
	{Name: "open_external_url", Data: wiregen.TypeRef[marotte.OpenExternalURLPayload]()},
	{Name: "notification", Data: wiregen.TypeRef[marotte.NotificationPayload]()},
	{Name: "permission_needed", Data: wiregen.TypeRef[marotte.PermissionNeededPayload]()},
	{Name: "policy_error", Data: wiregen.TypeRef[marotte.PolicyErrorPayload]()},
	{Name: "run_started", Data: wiregen.TypeRef[marotte.RunStartedPayload]()},
	{Name: "run_progress", Data: wiregen.TypeRef[marotte.RunProgressPayload]()},
	{Name: "run_finished", Data: wiregen.TypeRef[marotte.RunFinishedPayload]()},
	{Name: "live_run", Data: wiregen.TypeRef[marotte.LiveRunPayload]()},
	{Name: "run_asks", Data: wiregen.TypeRef[marotte.RunAsksPayload]()},
	{Name: "run_rev", Data: wiregen.TypeRef[marotte.RunRevPayload]()},
	{Name: "safety_properties", Data: wiregen.TypeRef[marotte.SafetyPropertiesPayload]()},
	{Name: "safety_status", Data: wiregen.TypeRef[marotte.SafetyStatusPayload]()},
	{Name: "knowledge_indexing", Data: wiregen.TypeRef[marotte.KnowledgeIndexingPayload]()},
	{Name: "code_index_status", Data: wiregen.TypeRef[marotte.CodeIndexStatusPayload]()},
	{Name: "job_update", Data: wiregen.TypeRef[marotte.BackgroundJobPayload]()},
	{Name: "subagent_log", Data: wiregen.TypeRef[marotte.SubagentLogPayload]()},
	{Name: "tool_job_changed", Data: wiregen.TypeRef[marotte.ToolJobChangedPayload]()},
	{Name: "tool_job_output", Data: wiregen.TypeRef[marotte.ToolJobOutputPayload]()},
	{Name: "steer_queued", Data: wiregen.TypeRef[marotte.SteerQueuedPayload]()},
	{Name: "app_call_state", Data: wiregen.TypeRef[marotte.AppCallStatePayload]()},
	{Name: "tangent_merged", Data: wiregen.TypeRef[marotte.TangentMergedPayload]()},
	{Name: "settings_updated", Data: wiregen.TypeRef[marotte.SettingsUpdatedPayload]()},
	{Name: "agent_notice", Data: wiregen.TypeRef[marotte.AgentNoticePayload]()},
	{Name: "system_notice", Data: wiregen.TypeRef[marotte.SystemNoticePayload]()},
	{Name: "code_review_changed", Data: wiregen.TypeRef[marotte.CodeReviewChangedPayload]()},
	{Name: "environments_changed", Data: wiregen.TypeRef[marotte.EnvironmentsView]()},
	// The agent-terminal trio.
	{Name: "terminal_created", Data: wiregen.TypeRef[marotte.TerminalCreatedPayload]()},
	{Name: "terminal_output", Data: wiregen.TypeRef[marotte.TerminalOutputPayload]()},
	{Name: "terminal_exited", Data: wiregen.TypeRef[marotte.TerminalExitedPayload]()},
	// The entry-log set: one turn, its lanes' entries, and the turn_close.
	{Name: "turn_opened", Data: wiregen.TypeRef[marotte.TurnOpenedPayload]()},
	{Name: "entry_opened", Data: wiregen.TypeRef[marotte.EntryOpenedPayload]()},
	{Name: "entry_delta", Data: wiregen.TypeRef[marotte.EntryDeltaPayload]()},
	{Name: "entry_sealed", Data: wiregen.TypeRef[marotte.EntrySealedPayload]()},
	{Name: "entry_appended", Data: wiregen.TypeRef[marotte.EntryAppendedPayload]()},
	{Name: "tool_progress", Data: wiregen.TypeRef[marotte.ToolProgressPayload]()},
	{Name: "turn_closed", Data: wiregen.TypeRef[marotte.TurnClosedPayload]()},
	{Name: "turn_idle", Data: wiregen.TypeRef[marotte.TurnIdlePayload]()},
	{Name: "tabs_changed", Data: wiregen.TypeRef[marotte.TabsChangedPayload]()},
	{Name: "spec_changed", Data: wiregen.TypeRef[marotte.SpecChangedPayload]()},
	{Name: "files_changed", Data: wiregen.TypeRef[marotte.FilesChangedPayload]()},
	{Name: "spec_approved", Data: wiregen.TypeRef[marotte.SpecApprovedPayload]()},
	{Name: "forge_inventory", Data: wiregen.TypeRef[forges.InventoryChangedPayload]()},
	{Name: "engine_status", Data: wiregen.TypeRef[marotte.EngineStatus]()},
	{Name: "signin_health", Data: wiregen.TypeRef[marotte.SignInHealth]()},
	{Name: "kiro_notices", Data: wiregen.TypeRef[marotte.KiroNoticesPayload]()},
}

// Registry returns marotte's wire contract. It holds no output layout: cmd/wire-codegen
// owns where the files go.
func Registry() *wiregen.Registry {
	return &wiregen.Registry{
		Types:   wireTypes,
		Enums:   wireEnums,
		TSNames: tsNames,
		Events:  wireEvents,
	}
}
