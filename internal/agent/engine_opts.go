package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/go/storewire/settingsapi"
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
	reasonACPArgs           = marotte.EngineReason(settings.KeyACPArgs)
	reasonBridgeEnv         = marotte.EngineReason(settings.KeyBridgeEnv)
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
	reasonACPArgs:                        "Flags for kiro-cli",
	reasonBridgeEnv:                      "Variables that pass through",
	reasonTelemetry:                      "Usage telemetry",
	marotte.EngineReasonKiroCLIVersion:   "the new kiro-cli version",
	marotte.EngineReasonAccountSwitch:    "the new Kiro account",
	marotte.EngineReasonSignOut:          "the sign-out",
	marotte.EngineReasonAPIKey:           "the API key",
	marotte.EngineReasonIdentityProvider: "the organization provider change",
	marotte.EngineReasonSecretStore:      "the key file",
}

// engineReasonLabel is r's label, or r itself when it has none.
func engineReasonLabel(r marotte.EngineReason) string {
	if label, ok := engineReasonLabels[r]; ok {
		return label
	}
	return string(r)
}

// resolveEngine reads the engine options a spawn at path starts with, and the fingerprint of their restart-only part.
func (rt *Runtime) resolveEngine(_ context.Context, path string) engineSpec {
	v := rt.lifecycle.settings.Now()
	trustUnknown := !v.May(settingsapi.Trusts) || v.Invalid(settings.KeyWorkspaceTrust)
	features, untrusted, commandMemory := engineFeatures(v), v.WorkspaceTrust == settings.WorkspaceTrustUntrusted, v.CommandMemoryMiB()
	telemetryOff := rt.lifecycle.telemetryDisabled(rt.config.GovernanceLocks)
	k := features.Knowledge
	secrets := rt.inbound.secrets.Load() != nil
	opts := &marotte.EngineOpts{
		Lifetime:          rt.lifecycle.shutdownCtx,
		Background:        rt.lifecycle.goUnlessDraining,
		ReapSession:       func(id marotte.SessionID) { rt.reapSessions([]string{string(id)}) },
		IgnoreFiles:       rt.spawnIgnoreFiles,
		TerminalTimeout:   rt.terminalTimeout,
		ContentCollection: rt.contentCollection,
		ExtraArgs:         rt.engine.flagsToTry(v.ACPArgs),
		AuthArgs:          rt.signin.spawnArgs(),
		Features:          features,
		HeapMiB:           v.EngineHeapMiB,
		AgentMemoryMiB:    commandMemory,
		SecretStorage:     secrets,
		Knowledge:         v.KnowledgeEnabled,
		DisableTelemetry:  telemetryOff,
		DebugLogs:         v.DebugLogs,
		HighThroughput:    v.HighThroughput,
		Untrusted:         untrusted,
		StateDir:          rt.lifecycle.configDir,
		AgentShell:        rt.lifecycle.agentShell,
	}
	fp := map[marotte.EngineReason]string{
		reasonKnowledge:                      strconv.FormatBool(v.KnowledgeEnabled),
		reasonSteeringReminders:              strconv.FormatBool(features.SteeringReminders),
		reasonCodeAnalysis:                   strconv.FormatBool(features.CodeAnalysis),
		reasonCodeIntelligence:               strconv.FormatBool(features.CodeIntelligence),
		reasonCodeReview:                     strconv.FormatBool(features.CodeReview),
		reasonCloudFormation:                 features.InfraSafety,
		reasonModelFallback:                  strconv.FormatBool(features.ModelFallback),
		reasonAutoRouting:                    features.AutoRouting,
		reasonAutoDelegation:                 features.AutoDelegation,
		reasonDeliveryLimit:                  strconv.Itoa(features.MessageDeliveryLimit),
		reasonKnowledgeIndex:                 k.IndexType,
		reasonKnowledgeInclude:               strings.Join(k.IncludePatterns, "\x00"),
		reasonKnowledgeExclude:               strings.Join(k.ExcludePatterns, "\x00"),
		reasonKnowledgeMaxFiles:              strconv.Itoa(k.MaxFiles),
		reasonKnowledgeChunking:              fmt.Sprintf("%d/%d", k.Chunking.Size, k.Chunking.Overlap),
		reasonHeap:                           strconv.Itoa(v.EngineHeapMiB),
		reasonAgentMemory:                    strconv.Itoa(commandMemory),
		reasonDebugLogs:                      strconv.FormatBool(v.DebugLogs),
		reasonHighThroughput:                 strconv.FormatBool(v.HighThroughput),
		reasonWorkspaceTrust:                 strconv.FormatBool(untrusted),
		reasonACPArgs:                        v.ACPArgs,
		reasonBridgeEnv:                      strings.Join(v.BridgeEnv, ","),
		reasonTelemetry:                      strconv.FormatBool(telemetryOff),
		marotte.EngineReasonKiroCLIVersion:   path,
		marotte.EngineReasonAccountSwitch:    strconv.FormatBool(rt.signin.accountPending()),
		marotte.EngineReasonSignOut:          strconv.FormatBool(rt.signin.signOutPending()),
		marotte.EngineReasonAPIKey:           strconv.FormatBool(rt.signin.apiKeyPending()),
		marotte.EngineReasonIdentityProvider: strconv.FormatBool(rt.identityProviderFenced()),
		marotte.EngineReasonSecretStore:      strconv.FormatBool(secrets),
	}
	return engineSpec{opts: opts, env: rt.signin.env(), fingerprint: fp, trustUnknown: trustUnknown}
}

// terminalTimeout is EngineOpts.TerminalTimeout.
func (rt *Runtime) terminalTimeout(context.Context) int {
	return rt.lifecycle.settings.Now().TerminalCommandTimeoutMs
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
}

// readSessionSettings is every session door's inputs, with the administrator locks applied.
func (rt *Runtime) readSessionSettings() sessionSettings {
	v := rt.lifecycle.settings.Now()
	features := sessionFeatures(v)
	features.Workflows = lockedBool(currentLocks(rt.config.GovernanceLocks), marotte.LockWorkflows, features.Workflows)
	// A lock that turns workflows off leaves no launch mode, so a change with them off reloads no chat.
	if !features.Workflows {
		features.WorkflowLaunch = ""
	}
	return sessionSettings{
		Presets:                securityPresets(v.SecurityProfile),
		AdditionalDirectories:  rt.lifecycle.sessionDirs(v.AdditionalDirectories),
		Features:               features,
		AutoCompactPct:         v.AutoCompactPct,
		AutoCompaction:         v.AutoCompactionEnabled,
		CompactionInstructions: v.CompactionInstructions,
	}
}

// sessionFingerprint is a chat session door's fingerprint; ok is false when it could not be computed.
func (rt *Runtime) sessionFingerprint() (string, bool) {
	raw, err := json.Marshal(rt.readSessionSettings())
	if err != nil {
		slog.Error("session settings could not be fingerprinted; this change does not reach open chats", "error", err)
		return "", false
	}
	return string(raw), true
}

// chatSessionOpts is what a chat's session door sends.
func (rt *Runtime) chatSessionOpts(rec *marotte.Chat, ask *sessionAsk, steering []marotte.ClientSteeringDoc) *marotte.SessionOpts {
	s := rt.readSessionSettings()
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
