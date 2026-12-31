package agent

import (
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
)

// Settings whose value must reach the agent, resolved into EngineOpts per spawn or SessionOpts per door. KAS's ACP path
// never reads kiro-cli's settings store (2.19.2), so these ride levers it does read.

// sessionFeatures are the Agent-capabilities settings a session door sends KAS. readSessionSettings applies the
// administrator locks.
func sessionFeatures(v *settings.Values) marotte.SessionFeatures {
	f := marotte.SessionFeatures{
		Workflows:      v.WorkflowsEnabled,
		Messaging:      v.ChatMessaging,
		Awareness:      v.ChatAwareness,
		LocalSessions:  v.ChatLocalSessions,
		WorkValidation: v.WorkValidation,
		BackgroundJobs: v.BackgroundJobs,
		DefaultV2:      v.DefaultV2,
		CodeReview:     v.CodeReviewEnabled,
	}
	// What depends on a switch is sent only while that is on, so a change with it off reloads no chat.
	if v.SpecPlanning != settings.SpecPlanningOff {
		f.SpecPlan, f.SpecAskClarification = v.SpecPlanning, v.SpecPlanningAskFirst
	}
	if f.Workflows {
		f.WorkflowLaunch, f.WorkflowCreatorEffort = v.WorkflowLaunch, v.WorkflowCreatorEffort
	}
	if f.CodeReview {
		f.CodeReviewLaunch = v.CodeReviewLaunch
	}
	if f.BackgroundJobs {
		f.BackgroundJobsAutoMove = v.BackgroundJobsAutoMove
	}
	return f
}

// engineFeatures are the Agent-capabilities settings the engine is spawned with.
func engineFeatures(v *settings.Values) marotte.EngineFeatures {
	f := marotte.EngineFeatures{
		SteeringReminders:        v.SteeringReminders,
		CodeAnalysis:             v.CodeAnalysis,
		CodeIntelligence:         v.CodeIntelligence,
		CodeReview:               v.CodeReviewEnabled,
		InfraSafety:              v.CloudFormationSafetyCheck,
		AutoRouting:              v.AutoRouting,
		AutoDelegation:           v.AutoDelegation,
		ModelFallback:            v.ModelFallback,
		TerminalCommandTimeoutMs: v.TerminalCommandTimeoutMs,
		MessageDeliveryLimit:     v.ChatMessageDeliveryLimit,
		Knowledge:                knowledgeTuning(v),
	}
	if f.MessageDeliveryLimit == settings.DefaultChatMessageDeliveryLimit {
		f.MessageDeliveryLimit = 0 // withheld, so saving kiro-cli's own value asks for no restart
	}
	return f
}

// knowledgeTuning are the Knowledge base indexing settings. kiro-cli's own value is the zero member, which withholds it,
// so saving it asks for no restart. An empty include list is withheld too: KAS includes nothing for one, where an absent
// list includes every file it indexes.
func knowledgeTuning(v *settings.Values) marotte.KnowledgeTuning {
	t := marotte.KnowledgeTuning{IndexType: v.KnowledgeIndexType}
	if len(v.KnowledgeIncludePatterns) > 0 {
		t.IncludePatterns = v.KnowledgeIncludePatterns
	}
	if len(v.KnowledgeExcludePatterns) > 0 {
		t.ExcludePatterns = v.KnowledgeExcludePatterns
	}
	if v.KnowledgeMaxFiles != settings.DefaultKnowledgeMaxFiles {
		t.MaxFiles = v.KnowledgeMaxFiles
	}
	if v.KnowledgeChunking != settings.DefaultKnowledgeChunking {
		t.Chunking = v.KnowledgeChunking
	}
	return t
}

// kiroTelemetryKey is the kiro-cli setting the Data sharing switch writes. Nothing seeds it, so
// unset reads kiroTelemetryDefault, kiro-cli's own default, as the switch shows it.
const (
	kiroTelemetryKey     = "telemetry.enabled"
	kiroTelemetryDefault = true
)

// telemetryDisabled resolves the engine's telemetryEnabled: kiro-cli's own setting, overridden by the LockTelemetry
// lock, which the organization or kiro-cli's opt-out variable in marotte's environment sets. KAS reads neither the
// setting nor the variable, so the engine spawn carries it.
func (lt *lifetime) telemetryDisabled(locks func() map[string]marotte.GovernanceLock) bool {
	return !lockedBool(currentLocks(locks), marotte.LockTelemetry, lt.kiroTelemetry.get())
}
