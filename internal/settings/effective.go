package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/wirenum"
)

// errStoredNull marks a key whose stored value is the JSON literal null. It is
// package-private because no caller branches on it: EffectiveFrom reports the KEY,
// and why that key was refused is the same answer either way.
var errStoredNull = errors.New("settings: stored value is null")

// defaultKnowledgeEnabled is TRUE, unlike kiro-cli, and shared with internal/agent's knowledgeEnabled: the agent
// searches only folders the user indexed under Knowledge bases, so indexing one is the opt-in.
const defaultKnowledgeEnabled = true

// DefaultContentCollectionEnabled follows kiro-cli's default, on. A stored false and an
// organization lock still decide.
const DefaultContentCollectionEnabled = true

// defaultGuardPayloadLinks is TRUE because the guard closes the one channel that
// moves workspace data off the box on a single click with no ask; off is a choice
// the user makes, never the reading of an absent key.
const defaultGuardPayloadLinks = true

// DefaultAutoCompactPct is KAS's own default threshold, which is why an invalid stored value
// reads as it.
const (
	DefaultAutoCompactionEnabled = true
	DefaultAutoCompactPct        = 80
)

// The auto_compact_pct range, the one statement the validator, the PATCH check and the slider (served as
// marotte.EffectiveSettings.AutoCompactPctRange) read. The top is kiro-cli's own: KAS refuses an
// autoCompactionThreshold over 80 with -32602 at the session door, failing the chat's session.
const (
	autoCompactPctMin  = 50
	autoCompactPctMax  = 80
	autoCompactPctStep = 5
)

// ValidAutoCompactPct reports whether pct is a value the slider can produce.
func ValidAutoCompactPct(pct int) bool {
	return pct >= autoCompactPctMin && pct <= autoCompactPctMax && pct%autoCompactPctStep == 0
}

// AutoCompactPctRange is the range the settings page draws its slider from.
func AutoCompactPctRange() marotte.PctRange {
	return marotte.PctRange{Min: autoCompactPctMin, Max: autoCompactPctMax, Step: autoCompactPctStep}
}

// errAutoCompactPctRange is the one sentence for a pct outside the range, answered to a PATCH.
var errAutoCompactPctRange = fmt.Errorf("%s must be a whole number from %d to %d in steps of %d",
	KeyAutoCompactPct, autoCompactPctMin, autoCompactPctMax, autoCompactPctStep)

// DefaultNotifyPRStatus and DefaultNotifyBotRule are OFF while their siblings are ON: a PR's CI verdict is already
// on the forge, and a Bot's rules may start a turn every few minutes, whose failures push under agent_finished. The
// others report unobserved work or a sign-in that stops every chat and run.
const (
	DefaultNotifyAgentFinished = true
	DefaultNotifyPRStatus      = false
	DefaultNotifyRunOutcome    = true
	DefaultNotifySignIn        = true
	DefaultNotifyBotRule       = false
)

// defaultHighThroughput is ON because the flags carry 3 to 4 times the prompt load on one engine.
const defaultHighThroughput = true

// EffectiveDefaults is the ONE statement of every client-rendered preference's value when
// config.json is SILENT. It is not a consumer's answer for an UNREADABLE file, which differs
// per consumer (composition's chatRetention purges nothing then), so the two must not merge.
func EffectiveDefaults() marotte.EffectiveSettings {
	return marotte.EffectiveSettings{
		AgentIgnoreFiles:      DefaultAgentIgnoreFiles(),
		AdditionalDirectories: defaultAdditionalDirectories(),
		AutoCompactionEnabled: DefaultAutoCompactionEnabled,
		AutoCompactPct:        DefaultAutoCompactPct,
		AutoCompactPctRange:   AutoCompactPctRange(),
		RejectedKeys:          []string{},
		RejectedValues:        map[string]string{},
		ChatRetentionDays:     DefaultChatRetentionDays,
		PruneStepLogs:         DefaultPruneStepLogs,
		HistoryWindowHours:    defaultHistoryWindowHours,
		HistoryWindowChoices:  wireInts(historyWindowChoices),
		GuardPayloadLinks:     defaultGuardPayloadLinks,
		HighThroughput:        defaultHighThroughput,
		WorkspaceTrust:        workspaceTrustTrusted,
		// kiro-cli's own default for hooks.showStatus, until a reader says otherwise.
		HookStatusShown:   true,
		InterruptMode:     defaultInterruptMode,
		KnowledgeEnabled:  defaultKnowledgeEnabled,
		ContentCollection: DefaultContentCollectionEnabled,
		// The agent-capability defaults are kiro-cli's own; "" on a follow-kiro
		// choice sends nothing, so kiro-cli's experiment decides.
		SpecPlanning:                 defaultSpecPlanning,
		SpecPlanningAskFirst:         defaultSpecPlanningAskFirst,
		SteeringReminders:            defaultSteeringReminders,
		CodeAnalysis:                 defaultCodeAnalysis,
		CodeIntelligence:             defaultCodeIntelligence,
		CodeReviewEnabled:            defaultCodeReview,
		BackgroundJobs:               DefaultBackgroundJobs,
		BackgroundJobsAutoMove:       DefaultBackgroundJobsAutoMove,
		DefaultV2Enabled:             defaultDefaultV2,
		WorkflowsEnabled:             DefaultWorkflowsEnabled,
		ChatMessaging:                defaultChatMessaging,
		ChatAwareness:                defaultChatAwareness,
		ChatLocalSessions:            defaultChatLocalSessions,
		ChatMessageDeliveryLimit:     DefaultChatMessageDeliveryLimit,
		WorkflowCreatorEffort:        defaultWorkflowCreatorEffort,
		KnowledgeIncludePatterns:     []string{},
		KnowledgeExcludePatterns:     []string{},
		KnowledgeMaxFiles:            DefaultKnowledgeMaxFiles,
		KnowledgeChunking:            DefaultKnowledgeChunking(),
		WorkflowLaunch:               DefaultWorkflowLaunch,
		CodeReviewLaunch:             DefaultCodeReviewLaunch,
		ModelFallback:                defaultModelFallback,
		RateLimitRetry:               defaultRateLimitRetry,
		WorkValidation:               defaultWorkValidation,
		CloudFormationSafetyCheck:    defaultCloudFormationSafety,
		AutoRouting:                  defaultAutoRouting,
		AutoDelegation:               defaultAutoDelegation,
		OutputStyle:                  defaultOutputStyle,
		TerminalCommandTimeoutMs:     defaultTerminalCommandTimeoutMs,
		AgentCommandMemoryMiB:        wirenum.Int(DefaultAgentCommandMemoryMiB()),
		AgentCommandMemoryDefaultMiB: wirenum.Int(DefaultAgentCommandMemoryMiB()),
		TriggerMaxLiveRuns:           defaultTriggerMaxLiveRuns,
		TriggerMaxLaunchesPerHour:    defaultTriggerMaxLaunchesPerHour,
		// Empty objects, not nil: nil marshals as null and no field here is optional.
		EffortDefaults: map[string]string{},
		KiroDefaults:   map[string]marotte.KiroDefault{},
		ModelFallbacks: []marotte.ModelFallback{},
		// Resolved per GET against the filesystem (AgentDirs.Assess); nothing stored is refused.
		AdditionalDirectoriesRefused: map[string]string{},
		// The per-kind push defaults are not uniform; no polarity is safe for a client to guess.
		NotifyAgentFinished: DefaultNotifyAgentFinished,
		NotifyPRStatus:      DefaultNotifyPRStatus,
		NotifyRunOutcome:    DefaultNotifyRunOutcome,
		NotifySignIn:        DefaultNotifySignIn,
		NotifyBotRule:       DefaultNotifyBotRule,
		// Everything else is its zero value deliberately (scheduled auto-approve fail-closed).
	}
}

// RetentionEnabled reports whether chat retention keeps a closed chat's record. It FAILS
// TOWARD KEEPING: a config.json that cannot be read, or a value RetentionDays refuses, answers ON,
// one the config watch settled as absent takes the default, only 0 answers OFF. It must
// never share a reader with the purge, whose 0-sentinel's safe direction is the inverse.
func RetentionEnabled(ctx context.Context, configDir string) bool {
	days, refused, err := ReadRetentionDays(ctx, configDir)
	if err != nil {
		if !readStopped(err) {
			slog.Error("chat retention: config.json cannot be read; treating retention as ON so this close deletes nothing",
				"key", KeyChatRetentionDays, "error", err)
		}
		return true
	}
	return refused != "" || days != 0
}

// MCPWaitForReady reports whether KAS's rendered MCP file carries waitForReady; anything but a
// stored true is off. readable is false over an unreadable config.json, where off is no answer.
func MCPWaitForReady(ctx context.Context, configDir string) (on, readable bool) {
	return fieldOr(ctx, configDir, KeyMCPWaitForReady, false)
}

// RateLimitRetry reports whether marotte continues a chat turn that failed on a model throttle; a config.json that
// cannot be read, or a value that is not a boolean, answers the default, on.
func RateLimitRetry(ctx context.Context, configDir string) bool {
	on, _ := fieldOr(ctx, configDir, KeyRateLimitRetry, defaultRateLimitRetry)
	return on
}

// DebugLogs reports whether the process logs at debug level; anything but a readable true is
// info, so a broken settings file never drops into debug.
func DebugLogs(ctx context.Context, configDir string) bool {
	on, ok := Field[bool](ctx, configDir, KeyDebugLogs)
	return ok && on
}

// EffectiveFrom resolves the stored document into the client's view: EffectiveDefaults with
// every stored value that FITS ITS TYPE overlaid, plus the keys that did not fit, sorted and also
// served as RejectedKeys with each one's reason in RejectedValues. Value validity is the client's
// (theme "purple" passes). A nil or empty map yields the defaults.
func EffectiveFrom(stored map[string]json.RawMessage) (effective marotte.EffectiveSettings, rejected []string) {
	out := EffectiveDefaults()
	for key, set := range effectiveSetters(&out) {
		raw, ok := stored[key]
		if !ok {
			continue
		}
		if err := set(raw); err != nil {
			rejected = append(rejected, key)
			out.RejectedValues[key] = rejectedReason(key)
		}
	}
	slices.Sort(rejected)
	if len(rejected) > 0 {
		out.RejectedKeys = rejected
	}
	return out, rejected
}

// effectiveSetters maps each key to the one decode-and-assign for its field, bound to the
// caller's struct.
func effectiveSetters(out *marotte.EffectiveSettings) map[string]func(json.RawMessage) error {
	return map[string]func(json.RawMessage) error{
		KeyAgentIgnoreFiles:      func(r json.RawMessage) error { return decodeInto(&out.AgentIgnoreFiles, r) },
		KeyAdditionalDirectories: func(r json.RawMessage) error { return decodeInto(&out.AdditionalDirectories, r) },
		KeyAutoCompactionEnabled: func(r json.RawMessage) error { return decodeInto(&out.AutoCompactionEnabled, r) },
		KeyAutoCompactPct:        func(r json.RawMessage) error { return decodeAutoCompactPct(&out.AutoCompactPct, r) },
		KeyChatRetentionDays:     func(r json.RawMessage) error { return decodeRetentionDays(&out.ChatRetentionDays, r) },
		KeyPruneStepLogs:         func(r json.RawMessage) error { return decodeInto(&out.PruneStepLogs, r) },
		KeyHistoryWindowHours: func(r json.RawMessage) error {
			return decodeChecked(&out.HistoryWindowHours, r, KeyHistoryWindowHours, wireInt(validHistoryWindowHours))
		},
		KeyTheme:            func(r json.RawMessage) error { return decodeInto(&out.Theme, r) },
		KeyLastMergeMethod:  func(r json.RawMessage) error { return decodeInto(&out.LastMergeMethod, r) },
		KeyKnowledgeEnabled: func(r json.RawMessage) error { return decodeInto(&out.KnowledgeEnabled, r) },
		KeyContentCollectionEnabled: func(r json.RawMessage) error {
			return decodeInto(&out.ContentCollection, r)
		},
		KeyGuardPayloadLinks:    func(r json.RawMessage) error { return decodeInto(&out.GuardPayloadLinks, r) },
		KeyInterruptMode:        func(r json.RawMessage) error { return decodeInterruptMode(&out.InterruptMode, r) },
		KeyMCPWaitForReady:      func(r json.RawMessage) error { return decodeInto(&out.MCPWaitForReady, r) },
		KeyNotificationsEnabled: func(r json.RawMessage) error { return decodeInto(&out.NotificationsEnabled, r) },
		KeyNotifyAgentFinished:  func(r json.RawMessage) error { return decodeInto(&out.NotifyAgentFinished, r) },
		KeyNotifyPRStatus:       func(r json.RawMessage) error { return decodeInto(&out.NotifyPRStatus, r) },
		KeyNotifyRunOutcome:     func(r json.RawMessage) error { return decodeInto(&out.NotifyRunOutcome, r) },
		KeyNotifySignIn:         func(r json.RawMessage) error { return decodeInto(&out.NotifySignIn, r) },
		KeyNotifyBotRule:        func(r json.RawMessage) error { return decodeInto(&out.NotifyBotRule, r) },
		KeySupervisedDefault:    func(r json.RawMessage) error { return decodeInto(&out.SupervisedDefault, r) },
		KeyScheduledAutoApprove: func(r json.RawMessage) error { return decodeInto(&out.ScheduledAutoApprove, r) },
		KeyBotAutoApprove:       func(r json.RawMessage) error { return decodeInto(&out.BotAutoApprove, r) },
		KeyDebugLogs:            func(r json.RawMessage) error { return decodeInto(&out.DebugLogs, r) },
		KeySpecPlanning: func(r json.RawMessage) error {
			return decodeChecked(&out.SpecPlanning, r, KeySpecPlanning, ValidSpecPlanning)
		},
		KeySpecPlanningAskFirst:   func(r json.RawMessage) error { return decodeInto(&out.SpecPlanningAskFirst, r) },
		KeySteeringReminders:      func(r json.RawMessage) error { return decodeInto(&out.SteeringReminders, r) },
		KeyCodeAnalysis:           func(r json.RawMessage) error { return decodeInto(&out.CodeAnalysis, r) },
		KeyCodeIntelligence:       func(r json.RawMessage) error { return decodeInto(&out.CodeIntelligence, r) },
		KeyCodeReview:             func(r json.RawMessage) error { return decodeInto(&out.CodeReviewEnabled, r) },
		KeyBackgroundJobs:         func(r json.RawMessage) error { return decodeInto(&out.BackgroundJobs, r) },
		KeyBackgroundJobsAutoMove: func(r json.RawMessage) error { return decodeInto(&out.BackgroundJobsAutoMove, r) },
		KeyDefaultV2:              func(r json.RawMessage) error { return decodeInto(&out.DefaultV2Enabled, r) },
		KeyWorkflowsEnabled:       func(r json.RawMessage) error { return decodeInto(&out.WorkflowsEnabled, r) },
		KeyChatMessaging:          func(r json.RawMessage) error { return decodeInto(&out.ChatMessaging, r) },
		KeyChatAwareness:          func(r json.RawMessage) error { return decodeInto(&out.ChatAwareness, r) },
		KeyChatLocalSessions:      func(r json.RawMessage) error { return decodeInto(&out.ChatLocalSessions, r) },
		KeyChatMessageDeliveryLimit: func(r json.RawMessage) error {
			return decodeChecked(&out.ChatMessageDeliveryLimit, r, KeyChatMessageDeliveryLimit, wireInt(ValidChatMessageDeliveryLimit))
		},
		KeyWorkflowCreatorEffort: func(r json.RawMessage) error {
			return decodeChecked(&out.WorkflowCreatorEffort, r, KeyWorkflowCreatorEffort, ValidWorkflowCreatorEffort)
		},
		KeyKnowledgeIndexType: func(r json.RawMessage) error {
			return decodeChecked(&out.KnowledgeIndexType, r, KeyKnowledgeIndexType, ValidKnowledgeIndexType)
		},
		KeyKnowledgeIncludePatterns: func(r json.RawMessage) error {
			return decodeChecked(&out.KnowledgeIncludePatterns, r, KeyKnowledgeIncludePatterns, ValidKnowledgePatterns)
		},
		KeyKnowledgeExcludePatterns: func(r json.RawMessage) error {
			return decodeChecked(&out.KnowledgeExcludePatterns, r, KeyKnowledgeExcludePatterns, ValidKnowledgePatterns)
		},
		KeyKnowledgeMaxFiles: func(r json.RawMessage) error {
			return decodeChecked(&out.KnowledgeMaxFiles, r, KeyKnowledgeMaxFiles, wireInt(ValidKnowledgeMaxFiles))
		},
		KeyKnowledgeChunking: func(r json.RawMessage) error { return decodeKnowledgeChunking(&out.KnowledgeChunking, r) },
		KeyModelFallback:     func(r json.RawMessage) error { return decodeInto(&out.ModelFallback, r) },
		KeyRateLimitRetry:    func(r json.RawMessage) error { return decodeInto(&out.RateLimitRetry, r) },
		KeyWorkValidation: func(r json.RawMessage) error {
			return decodeChecked(&out.WorkValidation, r, KeyWorkValidation, ValidFeatureChoice)
		},
		KeyCloudFormationSafety: func(r json.RawMessage) error {
			return decodeChecked(&out.CloudFormationSafetyCheck, r, KeyCloudFormationSafety, ValidCloudFormationChoice)
		},
		KeyAutoRouting: func(r json.RawMessage) error {
			return decodeChecked(&out.AutoRouting, r, KeyAutoRouting, ValidFeatureChoice)
		},
		KeyAutoDelegation: func(r json.RawMessage) error {
			return decodeChecked(&out.AutoDelegation, r, KeyAutoDelegation, ValidFeatureChoice)
		},
		KeyWorkflowLaunch: func(r json.RawMessage) error {
			return decodeChecked(&out.WorkflowLaunch, r, KeyWorkflowLaunch, ValidWorkflowLaunch)
		},
		KeyCodeReviewLaunch: func(r json.RawMessage) error {
			return decodeChecked(&out.CodeReviewLaunch, r, KeyCodeReviewLaunch, ValidCodeReviewLaunch)
		},
		KeyOutputStyle: func(r json.RawMessage) error {
			return decodeChecked(&out.OutputStyle, r, KeyOutputStyle, ValidOutputStyle)
		},
		KeyTerminalCommandTimeoutMs: func(r json.RawMessage) error {
			return decodeChecked(&out.TerminalCommandTimeoutMs, r, KeyTerminalCommandTimeoutMs, wireInt(ValidTerminalCommandTimeoutMs))
		},
		keyTriggerMaxLiveRuns: func(r json.RawMessage) error {
			return decodeChecked(&out.TriggerMaxLiveRuns, r, keyTriggerMaxLiveRuns, wireInt(validTriggerCap))
		},
		keyTriggerMaxLaunchesPerHour: func(r json.RawMessage) error {
			return decodeChecked(&out.TriggerMaxLaunchesPerHour, r, keyTriggerMaxLaunchesPerHour, wireInt(validTriggerCap))
		},
		KeyEngineHeapMiB: func(r json.RawMessage) error { return decodeInto(&out.EngineHeapMiB, r) },
		KeyAgentCommandMemoryMiB: func(r json.RawMessage) error {
			return decodeChecked(&out.AgentCommandMemoryMiB, r, KeyAgentCommandMemoryMiB, wireInt(validAgentCommandMemoryMiB))
		},
		KeyHighThroughput:   func(r json.RawMessage) error { return decodeInto(&out.HighThroughput, r) },
		KeyWorkspaceTrust:   func(r json.RawMessage) error { return decodeWorkspaceTrust(&out.WorkspaceTrust, r) },
		KeySettingsEpoch:    func(r json.RawMessage) error { return decodeStampCounter(&out.SettingsEpoch, r) },
		KeySettingsRevision: func(r json.RawMessage) error { return decodeStampCounter(&out.SettingsRevision, r) },
	}
}

func decodeRetentionDays(dst *wirenum.Int, raw json.RawMessage) error {
	days, ok := retentionDays(raw)
	if !ok {
		return errRetentionDays
	}
	*dst = wirenum.Int(days)
	return nil
}

// decodeAutoCompactPct is decodeInto plus the value check the effective view
// otherwise leaves to the client: a well-typed pct the slider cannot produce
// keeps the default, because the agent's policy reads the same value.
func decodeAutoCompactPct[T ~int](dst *T, raw json.RawMessage) error {
	var pct T
	if err := decodeInto(&pct, raw); err != nil {
		return err
	}
	if !ValidAutoCompactPct(int(pct)) {
		return errAutoCompactPctRange
	}
	*dst = pct
	return nil
}

// decodeInto decodes raw into a scratch T and assigns it only on success. A stored JSON null
// is refused: encoding/json treats it as a no-op for most targets, which would assign the
// scratch's zero (0 retention days, "delete on close").
func decodeInto[T any](dst *T, raw json.RawMessage) error {
	if string(raw) == "null" {
		return errStoredNull
	}
	var scratch T
	if err := json.Unmarshal(raw, &scratch); err != nil {
		return err
	}
	*dst = scratch
	return nil
}

// wireInt adapts an int validator to the wirenum.Int field it checks.
func wireInt(valid func(int) bool) func(wirenum.Int) bool {
	return func(n wirenum.Int) bool { return valid(int(n)) }
}

// wireInts is xs as wire integers, in a fresh slice.
func wireInts(xs []int) []wirenum.Int {
	out := make([]wirenum.Int, len(xs))
	for i, x := range xs {
		out[i] = wirenum.Int(x)
	}
	return out
}
