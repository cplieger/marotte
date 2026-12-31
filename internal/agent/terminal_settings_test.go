package agent

import (
	"reflect"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/testsupport"
)

func TestFeatures_CarryWhatIsChosenAndDefaultTheRest(t *testing.T) {
	t.Parallel()
	set := testsupport.Settings(t, `{}`)
	testsupport.Set(t, set, `{
		"spec_planning": "quick",
		"spec_planning_ask_first": true,
		"work_validation": "off",
		"auto_routing": "on",
		"auto_delegation": "off",
		"model_fallback_enabled": true,
		"terminal_command_timeout_ms": 5000
	}`)

	session := sessionFeatures(set.Now())
	wantSession := marotte.SessionFeatures{
		SpecPlan:             settings.SpecPlanningQuick,
		SpecAskClarification: true,
		WorkValidation:       settings.FeatureOff,
		// Absent: workflows and background jobs default on, at kiro-cli's own workflow use and auto-move.
		Workflows:              true,
		WorkflowLaunch:         marotte.WorkflowLaunchWhenAsked,
		BackgroundJobs:         true,
		BackgroundJobsAutoMove: true,
	}
	if session != wantSession {
		t.Errorf("sessionFeatures() = %+v, want %+v", session, wantSession)
	}
	engine := engineFeatures(set.Now())
	wantEngine := marotte.EngineFeatures{
		AutoRouting:              settings.FeatureOn,
		AutoDelegation:           settings.FeatureOff,
		TerminalCommandTimeoutMs: 5000,
		ModelFallback:            true,
		// Absent: Code intelligence defaults on, as kiro-cli's own client sends it.
		CodeIntelligence: true,
	}
	if !reflect.DeepEqual(engine, wantEngine) {
		t.Errorf("engineFeatures() = %+v, want %+v", engine, wantEngine)
	}
}

func TestFeatures_WorkflowsFollowsTheToggle(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		body string
		want bool
	}{
		{`{}`, true},
		{`{"workflows_enabled": false}`, false},
	} {
		set := testsupport.Settings(t, `{}`)
		testsupport.Set(t, set, tc.body)
		if got := sessionFeatures(set.Now()).Workflows; got != tc.want {
			t.Errorf("sessionFeatures(%s).Workflows = %v, want %v", tc.body, got, tc.want)
		}
	}
}

// Background jobs reach the session door on unless the user turns them off, the default Settings shows.
func TestSessionFeatures_BackgroundJobsDefaultsOn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name               string
		body               string
		wantJobs, wantMove bool
	}{
		{"absent", `{}`, true, true},
		{"off", `{"background_jobs": false, "background_jobs_auto_move": true}`, false, false},
		{"on", `{"background_jobs": true}`, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			set := testsupport.Settings(t, `{}`)
			testsupport.Set(t, set, tc.body)
			got := sessionFeatures(set.Now())
			if got.BackgroundJobs != tc.wantJobs || got.BackgroundJobsAutoMove != tc.wantMove {
				t.Errorf("sessionFeatures(%s) BackgroundJobs, BackgroundJobsAutoMove = %v, %v, want %v, %v",
					tc.body, got.BackgroundJobs, got.BackgroundJobsAutoMove, tc.wantJobs, tc.wantMove)
			}
		})
	}
}

// Messages between chats is off unless the user turns it on, kiro-cli's own sessionToolsMessaging default.
func TestFeatures_MessagingFollowsTheToggle(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		body string
		want bool
	}{
		{"absent", `{}`, false},
		{"on", `{"chat_messaging_enabled": true}`, true},
		{"off", `{"chat_messaging_enabled": false}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			set := testsupport.Settings(t, `{}`)
			testsupport.Set(t, set, tc.body)
			if got := sessionFeatures(set.Now()).Messaging; got != tc.want {
				t.Errorf("sessionFeatures(%s).Messaging = %v, want %v", tc.body, got, tc.want)
			}
		})
	}
}

// Model fallback defaults on, as in kiro-cli, so an absent or invalid value spawns the engine with it on.
func TestEngineFeatures_ModelFallbackDefaultsOn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		body string
		want bool
	}{
		{`{}`, true},
		{`{"model_fallback_enabled": false}`, false},
	} {
		set := testsupport.Settings(t, `{}`)
		testsupport.Set(t, set, tc.body)
		if got := engineFeatures(set.Now()).ModelFallback; got != tc.want {
			t.Errorf("engineFeatures(%s).ModelFallback = %v, want %v", tc.body, got, tc.want)
		}
	}
}

// Search other chats is off unless the user turns it on, kiro-cli's own sessionToolsAwareness default.
func TestFeatures_AwarenessFollowsTheToggle(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		body string
		want bool
	}{
		{"absent", `{}`, false},
		{"on", `{"chat_awareness_enabled": true}`, true},
		{"off", `{"chat_awareness_enabled": false}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			set := testsupport.Settings(t, `{}`)
			testsupport.Set(t, set, tc.body)
			if got := sessionFeatures(set.Now()).Awareness; got != tc.want {
				t.Errorf("sessionFeatures(%s).Awareness = %v, want %v", tc.body, got, tc.want)
			}
		})
	}
}

// The planning effort reaches a session only while workflows are on, so a change with them off reloads no chat.
func TestSessionFeatures_CreatorEffortOnlyWithWorkflows(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"absent", `{}`, ""},
		{"stated", `{"workflow_creator_effort": "high"}`, "high"},
		{"workflows off", `{"workflow_creator_effort": "high", "workflows_enabled": false}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			set := testsupport.Settings(t, `{}`)
			testsupport.Set(t, set, tc.body)
			if got := sessionFeatures(set.Now()).WorkflowCreatorEffort; got != tc.want {
				t.Errorf("sessionFeatures(%s).WorkflowCreatorEffort = %q, want %q", tc.body, got, tc.want)
			}
		})
	}
}

// The delivery limit reaches the engine only away from kiro-cli's own 50, so saving the default restarts nothing.
func TestEngineFeatures_MessageDeliveryLimitWithholdsTheDefault(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{"absent", `{}`, 0},
		{"kiro-cli's default", `{"chat_message_delivery_limit": 50}`, 0},
		{"set", `{"chat_message_delivery_limit": 12}`, 12},
		{"ceiling", `{"chat_message_delivery_limit": 500}`, 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			set := testsupport.Settings(t, `{}`)
			testsupport.Set(t, set, tc.body)
			if got := engineFeatures(set.Now()).MessageDeliveryLimit; got != tc.want {
				t.Errorf("engineFeatures(%s).MessageDeliveryLimit = %d, want %d", tc.body, got, tc.want)
			}
		})
	}
}

// The Knowledge base indexing rows reach the engine only away from kiro-cli's own values (best, every file, 10000
// files, 512/128 words).
func TestEngineFeatures_KnowledgeTuningWithholdsDefaults(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		body string
		want marotte.KnowledgeTuning
	}{
		{"absent", `{}`, marotte.KnowledgeTuning{}},
		{"kiro-cli's defaults", `{"knowledge_index_type": "", "knowledge_include_patterns": [],
			"knowledge_exclude_patterns": [], "knowledge_max_files": 10000,
			"knowledge_chunking": {"size": 512, "overlap": 128}}`, marotte.KnowledgeTuning{}},
		{"set", `{"knowledge_index_type": "fast", "knowledge_include_patterns": ["**/*.md"],
			"knowledge_exclude_patterns": ["drafts/**", "**/*.{tmp,bak}"], "knowledge_max_files": 200,
			"knowledge_chunking": {"size": 256, "overlap": 0}}`, marotte.KnowledgeTuning{
			IndexType:       settings.KnowledgeIndexFast,
			IncludePatterns: []string{"**/*.md"},
			ExcludePatterns: []string{"drafts/**", "**/*.{tmp,bak}"},
			MaxFiles:        200,
			Chunking:        marotte.KnowledgeChunking{Size: 256, Overlap: 0},
		}},
		{"best stated", `{"knowledge_index_type": "best"}`, marotte.KnowledgeTuning{IndexType: settings.KnowledgeIndexBest}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			set := testsupport.Settings(t, `{}`)
			testsupport.Set(t, set, tc.body)
			if got := engineFeatures(set.Now()).Knowledge; !reflect.DeepEqual(got, tc.want) {
				t.Errorf("engineFeatures(%s).Knowledge = %+v, want %+v", tc.body, got, tc.want)
			}
		})
	}
}

// The CloudFormation check's fourth choice, enforce, reaches the engine as itself.
func TestEngineFeatures_CloudFormationTakesEnforce(t *testing.T) {
	t.Parallel()
	set := testsupport.Settings(t, `{}`)
	testsupport.Set(t, set, `{"cloudformation_safety_check": "enforce"}`)
	if got := engineFeatures(set.Now()).InfraSafety; got != settings.FeatureEnforce {
		t.Errorf("engineFeatures().InfraSafety = %q, want %q", got, settings.FeatureEnforce)
	}
}

func TestSessionFeatures_WorkflowLaunchFollowsTheSetting(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"absent", `{}`, marotte.WorkflowLaunchWhenAsked},
		{"stored", `{"workflow_launch": "delegate-all"}`, marotte.WorkflowLaunchDelegateAll},
		{"workflows off", `{"workflows_enabled": false, "workflow_launch": "large-tasks"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			set := testsupport.Settings(t, `{}`)
			testsupport.Set(t, set, tc.body)
			if got := sessionFeatures(set.Now()).WorkflowLaunch; got != tc.want {
				t.Errorf("sessionFeatures(%s).WorkflowLaunch = %q, want %q", tc.body, got, tc.want)
			}
		})
	}
}

func TestFeatures_SpecPlanningOffSendsNoWorkflow(t *testing.T) {
	t.Parallel()
	set := testsupport.Settings(t, `{}`)
	testsupport.Set(t, set, `{"spec_planning": "off"}`)

	if got := sessionFeatures(set.Now()).SpecPlan; got != "" {
		t.Errorf("sessionFeatures().SpecPlan = %q, want empty for off", got)
	}
}
