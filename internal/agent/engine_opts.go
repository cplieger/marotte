package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/marotte/internal/bot"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
)

// The fingerprint keys of the engine values that only a restart applies. A Settings key names its row; the others
// have no row.
const (
	reasonKnowledge         = marotte.EngineReason(settings.KeyKnowledgeEnabled)
	reasonSteeringReminders = marotte.EngineReason(settings.KeySteeringReminders)
	reasonCodeAnalysis      = marotte.EngineReason(settings.KeyCodeAnalysis)
	reasonCodeIntelligence  = marotte.EngineReason(settings.KeyCodeIntelligence)
	reasonCodeReview        = marotte.EngineReason(settings.KeyCodeReview)
	reasonCloudFormation    = marotte.EngineReason(settings.KeyCloudFormationSafety)
	reasonModelFallback     = marotte.EngineReason(settings.KeyModelFallback)
	reasonAutoRouting       = marotte.EngineReason(settings.KeyAutoRouting)
	reasonAutoDelegation    = marotte.EngineReason(settings.KeyAutoDelegation)
	reasonDeliveryLimit     = marotte.EngineReason(settings.KeyChatMessageDeliveryLimit)
	reasonKnowledgeIndex    = marotte.EngineReason(settings.KeyKnowledgeIndexType)
	reasonKnowledgeInclude  = marotte.EngineReason(settings.KeyKnowledgeIncludePatterns)
	reasonKnowledgeExclude  = marotte.EngineReason(settings.KeyKnowledgeExcludePatterns)
	reasonKnowledgeMaxFiles = marotte.EngineReason(settings.KeyKnowledgeMaxFiles)
	reasonKnowledgeChunking = marotte.EngineReason(settings.KeyKnowledgeChunking)
	reasonHeap              = marotte.EngineReason(settings.KeyEngineHeapMiB)
	reasonAgentMemory       = marotte.EngineReason(settings.KeyAgentCommandMemoryMiB)
	reasonDebugLogs         = marotte.EngineReason(settings.KeyDebugLogs)
	reasonHighThroughput    = marotte.EngineReason(settings.KeyHighThroughput)
	reasonWorkspaceTrust    = marotte.EngineReason(settings.KeyWorkspaceTrust)
	reasonTelemetry         = marotte.EngineReason(kiroTelemetryKey)
)

// engineReasonLabels are the user's names for what a restart applies.
var engineReasonLabels = map[marotte.EngineReason]string{
	reasonKnowledge:                      "Knowledge",
	reasonSteeringReminders:              "Steering reminders",
	reasonCodeAnalysis:                   "Kiro Code Analysis",
	reasonCodeIntelligence:               "Code intelligence",
	reasonCodeReview:                     "Kiro reviewer",
	reasonCloudFormation:                 "CloudFormation safety check",
	reasonModelFallback:                  "Model fallback",
	reasonAutoRouting:                    "Auto routing",
	reasonAutoDelegation:                 "Auto delegation",
	reasonDeliveryLimit:                  "Messages per exchange",
	reasonKnowledgeIndex:                 "Knowledge index type",
	reasonKnowledgeInclude:               "Knowledge files to include",
	reasonKnowledgeExclude:               "Knowledge files to skip",
	reasonKnowledgeMaxFiles:              "Knowledge file limit",
	reasonKnowledgeChunking:              "Knowledge passage size",
	reasonHeap:                           "Agent engine memory limit",
	reasonAgentMemory:                    "Agent command memory limit",
	reasonDebugLogs:                      "Debug logs",
	reasonHighThroughput:                 "High throughput optimizations",
	reasonWorkspaceTrust:                 "Workspace trust",
	reasonTelemetry:                      "Usage telemetry",
	marotte.EngineReasonKiroCLIVersion:   "the new kiro-cli version",
	marotte.EngineReasonAccountSwitch:    "the new Kiro account",
	marotte.EngineReasonSignOut:          "the sign-out",
	marotte.EngineReasonIdentityProvider: "the organization provider change",
}

// engineReasonLabel is r's label, or r itself when it has none.
func engineReasonLabel(r marotte.EngineReason) string {
	if label, ok := engineReasonLabels[r]; ok {
		return label
	}
	return string(r)
}

// engineDocument is the config.json part of an engine spawn.
type engineDocument struct {
	// ignoreFiles is floor-led; the floor alone when the key does not decode, which sets ignoreInvalid.
	ignoreFiles       []string
	features          marotte.EngineFeatures
	heapMiB           int
	agentMemoryMiB    int // 0 is off
	knowledge         bool
	debugLogs         bool
	throughput        bool
	untrusted         bool // workspace_trust is untrusted
	trustInvalid      bool // workspace_trust is present and neither value, so untrusted means nothing
	ignoreInvalid     bool
	contentCollection bool // the stored switch, before the organization lock
}

// sessionDocument is the config.json part of a session door. profile and dirEntries are kept as stored and mapped at
// the door, whose mapping logs.
type sessionDocument struct {
	profile string
	// compactInstruction, autoCompactPct and autoCompactEnabled are the compaction policy every chat door sends.
	compactInstruction string
	// botsByAgents words what a chat's steering says of Bots.
	botsByAgents       bool
	dirEntries         []string
	features           marotte.SessionFeatures // before any administrator lock
	autoCompactPct     int
	dirsInvalid        bool // additional_directories is present and does not decode: the door grants nothing
	autoCompactEnabled bool
}

// engineHeapMiB reads the heap limit; an absent or invalid value is 0, kiro-cli's default.
func engineHeapMiB(d settings.Document) int {
	var n int
	if d.Into(settings.KeyEngineHeapMiB, &n) && n >= 0 {
		return n
	}
	return 0
}

// resolveEngine reads the engine options a spawn at path starts with, and the fingerprint of their restart-only part.
// Its config.json values come from the configDoc owner, so over an unreadable document they are the last readable
// ones and source says so.
func (rt *Runtime) resolveEngine(ctx context.Context, path string) engineSpec {
	doc, src := rt.configDocument(ctx)
	e := doc.engine
	telemetryOff := rt.lifecycle.telemetryDisabled(rt.config.GovernanceLocks)
	k := e.features.Knowledge
	opts := &marotte.EngineOpts{
		Lifetime:          rt.lifecycle.shutdownCtx,
		Background:        rt.lifecycle.goUnlessDraining,
		ReapSession:       func(id marotte.SessionID) { rt.reapSessions([]string{string(id)}) },
		IgnoreFiles:       rt.spawnIgnoreFiles,
		TerminalTimeout:   rt.terminalTimeout,
		ContentCollection: rt.contentCollection,
		ExtraArgs:         rt.acpArgs,
		AuthArgs:          rt.signin.spawnArgs(),
		Features:          e.features,
		HeapMiB:           e.heapMiB,
		AgentMemoryMiB:    e.agentMemoryMiB,
		SecretStorage:     rt.inbound.secrets != nil,
		Knowledge:         e.knowledge,
		DisableTelemetry:  telemetryOff,
		DebugLogs:         e.debugLogs,
		HighThroughput:    e.throughput,
		Untrusted:         e.untrusted,
		StateDir:          rt.lifecycle.configDir,
		AgentShell:        rt.lifecycle.agentShell,
	}
	fp := map[marotte.EngineReason]string{
		reasonKnowledge:                      strconv.FormatBool(e.knowledge),
		reasonSteeringReminders:              strconv.FormatBool(e.features.SteeringReminders),
		reasonCodeAnalysis:                   strconv.FormatBool(e.features.CodeAnalysis),
		reasonCodeIntelligence:               strconv.FormatBool(e.features.CodeIntelligence),
		reasonCodeReview:                     strconv.FormatBool(e.features.CodeReview),
		reasonCloudFormation:                 e.features.InfraSafety,
		reasonModelFallback:                  strconv.FormatBool(e.features.ModelFallback),
		reasonAutoRouting:                    e.features.AutoRouting,
		reasonAutoDelegation:                 e.features.AutoDelegation,
		reasonDeliveryLimit:                  strconv.Itoa(e.features.MessageDeliveryLimit),
		reasonKnowledgeIndex:                 k.IndexType,
		reasonKnowledgeInclude:               strings.Join(k.IncludePatterns, "\x00"),
		reasonKnowledgeExclude:               strings.Join(k.ExcludePatterns, "\x00"),
		reasonKnowledgeMaxFiles:              strconv.Itoa(k.MaxFiles),
		reasonKnowledgeChunking:              fmt.Sprintf("%d/%d", k.Chunking.Size, k.Chunking.Overlap),
		reasonHeap:                           strconv.Itoa(e.heapMiB),
		reasonAgentMemory:                    strconv.Itoa(e.agentMemoryMiB),
		reasonDebugLogs:                      strconv.FormatBool(e.debugLogs),
		reasonHighThroughput:                 strconv.FormatBool(e.throughput),
		reasonWorkspaceTrust:                 strconv.FormatBool(e.untrusted),
		reasonTelemetry:                      strconv.FormatBool(telemetryOff),
		marotte.EngineReasonKiroCLIVersion:   path,
		marotte.EngineReasonAccountSwitch:    strconv.FormatBool(rt.signin.accountPending()),
		marotte.EngineReasonSignOut:          strconv.FormatBool(rt.signin.signOutPending()),
		marotte.EngineReasonIdentityProvider: strconv.FormatBool(rt.identityProviderFenced()),
	}
	return engineSpec{opts: opts, fingerprint: fp, source: src, trustUnknown: src == fromDefaults || e.trustInvalid}
}

// terminalTimeout is EngineOpts.TerminalTimeout: the configDoc owner's shell timeout.
func (rt *Runtime) terminalTimeout(ctx context.Context) int {
	doc, _ := rt.configDocument(ctx)
	return doc.engine.features.TerminalCommandTimeoutMs
}

// sessionSettings are a chat session door's inputs; a move reloads resident chat sessions (markSessionsForReload).
// Live settings (ignore files, the shell timeout, content collection, messages between chats) are pushed instead. Presets is the Settings
// profile's, which a chat takes only at its first door (pinSecurityProfile), so it is outside the fingerprint.
type sessionSettings struct {
	Presets                []string                `json:"-"`
	AdditionalDirectories  []string                `json:"additional_directories"`
	CompactionInstructions string                  `json:"compaction_instructions"`
	Features               marotte.SessionFeatures `json:"features"`
	AutoCompactPct         int                     `json:"auto_compact_pct"`
	AutoCompaction         bool                    `json:"auto_compaction"`
	BotsByAgents           bool                    `json:"bots_by_agents"`
}

// readSessionSettings is every session door's inputs, from the configDoc owner with the administrator locks applied
// live.
func (rt *Runtime) readSessionSettings(ctx context.Context) sessionSettings {
	doc, src := rt.configDocument(ctx)
	s := doc.session
	features := s.features
	features.Workflows = lockedBool(currentLocks(rt.config.GovernanceLocks), marotte.LockWorkflows, features.Workflows)
	// A lock that turns workflows off leaves no launch mode, so a change with them off reloads no chat.
	if !features.Workflows {
		features.WorkflowLaunch = ""
	}
	return sessionSettings{
		Presets:                securityPresets(s.profile),
		AdditionalDirectories:  rt.lifecycle.sessionDirs(s.dirEntries, src == fromDefaults || s.dirsInvalid),
		Features:               features,
		AutoCompactPct:         s.autoCompactPct,
		AutoCompaction:         s.autoCompactEnabled,
		CompactionInstructions: s.compactInstruction,
		BotsByAgents:           s.botsByAgents,
	}
}

// sessionFingerprint is a chat session door's fingerprint; ok is false when it could not be computed.
func (rt *Runtime) sessionFingerprint(ctx context.Context) (string, bool) {
	raw, err := json.Marshal(rt.readSessionSettings(ctx))
	if err != nil {
		slog.Error("session settings could not be fingerprinted; this change does not reach open chats", "error", err)
		return "", false
	}
	return string(raw), true
}

// chatSessionOpts is what a chat's session door sends.
func (rt *Runtime) chatSessionOpts(ctx context.Context, rec *marotte.Chat, ask *sessionAsk, steering []marotte.ClientSteeringDoc) *marotte.SessionOpts {
	s := rt.readSessionSettings(ctx)
	if rec.SecurityProfile != "" {
		s.Presets = securityPresets(rec.SecurityProfile)
	}
	opts := &marotte.SessionOpts{
		Role:                    marotte.SessionRoleChat,
		Model:                   ask.model,
		Effort:                  ask.effort,
		Mode:                    doorMode(rec),
		Thinking:                ask.thinking,
		Presets:                 s.Presets,
		AdditionalDirectories:   s.AdditionalDirectories,
		Steering:                steering,
		Features:                s.Features,
		Supervised:              rec.SupervisedMode,
		DisableAutoCompaction:   !s.AutoCompaction,
		AutoCompactionThreshold: s.AutoCompactPct,
		CompactionInstructions:  s.CompactionInstructions,
		// A Bot's memory is its own file. KAS's store is every chat's, and the runs and forks a session starts copy
		// its memory config.
		MemoryFromDevice: !rec.IsStartedBot(),
	}
	if opts.MemoryFromDevice {
		opts.DeviceMemoryMode = rt.config.deviceMemoryMode()
	}
	opts.Features.Messaging = chatMessagingOn(s.Features.Messaging, rec)
	if rec.IsStartedBot() {
		// A session a Bot created would run outside the Bot's profile, pause and budgets.
		opts.Features.LocalSessions = false
		opts.CustomAgents = []marotte.ClientCustomAgent{bot.Role(rec, rt.coord.botPaths, s.Presets)}
		if doc, ok := bot.SteeringDoc(rec); ok {
			opts.Steering = append(slices.Clone(steering), doc)
		}
		// A root, so KAS's own checks treat the memory file as the session's; marotte's grant is confineBotDir.
		if dir, ok := bot.Dir(rec.ID, rt.coord.botPaths); ok && rec.Bot.Memory {
			opts.AdditionalDirectories = append(slices.Clone(s.AdditionalDirectories), dir)
		}
	}
	return opts
}

// doorMode is the mode a chat's door asks for. Only a started Bot's door registers the role, so it asks for the role
// whatever its record was left on, and any other record naming the role (a draft's, which marotte.Chat.AdoptMode holds
// there) asks for the default mode.
func doorMode(rec *marotte.Chat) string {
	switch {
	case rec.IsStartedBot():
		return marotte.BotRoleID
	case rec.CurrentModeID == marotte.BotRoleID:
		return marotte.DefaultModeID
	}
	return rec.CurrentModeID
}
