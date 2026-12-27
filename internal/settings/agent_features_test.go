package settings

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestValidateAgentPatch_RefusesValuesTheUICannotProduce(t *testing.T) {
	tests := []struct {
		name    string
		key     string
		raw     string
		wantErr bool
	}{
		{name: "spec quick", key: KeySpecPlanning, raw: `"quick"`},
		{name: "spec off", key: KeySpecPlanning, raw: `"off"`},
		{name: "spec unknown workflow", key: KeySpecPlanning, raw: `"deep"`, wantErr: true},
		{name: "validation follow kiro", key: KeyWorkValidation, raw: `""`},
		{name: "validation on", key: KeyWorkValidation, raw: `"on"`},
		{name: "validation bool", key: KeyWorkValidation, raw: `true`, wantErr: true},
		{name: "cfn off", key: KeyCloudFormationSafety, raw: `"off"`},
		{name: "auto routing follow kiro", key: KeyAutoRouting, raw: `""`},
		{name: "auto routing on", key: KeyAutoRouting, raw: `"on"`},
		{name: "auto routing bool", key: KeyAutoRouting, raw: `true`, wantErr: true},
		{name: "smart helpers off", key: KeyAutoDelegation, raw: `"off"`},
		{name: "smart helpers unknown", key: KeyAutoDelegation, raw: `"auto"`, wantErr: true},
		{name: "cfn enforce", key: KeyCloudFormationSafety, raw: `"enforce"`},
		{name: "cfn monitor", key: KeyCloudFormationSafety, raw: `"monitor"`, wantErr: true},
		{name: "validation enforce", key: KeyWorkValidation, raw: `"enforce"`, wantErr: true},
		{name: "style concise", key: KeyOutputStyle, raw: `"concise"`},
		{name: "style proactive", key: KeyOutputStyle, raw: `"proactive"`},
		{name: "style learning", key: KeyOutputStyle, raw: `"learning"`},
		{name: "style a later id", key: KeyOutputStyle, raw: `"verbose"`},
		{name: "style with digits dash and underscore", key: KeyOutputStyle, raw: `"terse_v2-beta"`},
		{name: "style 64 bytes", key: KeyOutputStyle, raw: `"` + strings.Repeat("a", 64) + `"`},
		{name: "style empty", key: KeyOutputStyle, raw: `""`, wantErr: true},
		{name: "style upper case", key: KeyOutputStyle, raw: `"Concise"`, wantErr: true},
		{name: "style spaced", key: KeyOutputStyle, raw: `"not a style"`, wantErr: true},
		{name: "style 65 bytes", key: KeyOutputStyle, raw: `"` + strings.Repeat("a", 65) + `"`, wantErr: true},
		{name: "style number", key: KeyOutputStyle, raw: `3`, wantErr: true},
		{name: "timeout unset", key: KeyTerminalCommandTimeoutMs, raw: `0`},
		{name: "timeout floor", key: KeyTerminalCommandTimeoutMs, raw: `1000`},
		{name: "timeout ceiling", key: KeyTerminalCommandTimeoutMs, raw: `1800000`},
		{name: "timeout under floor", key: KeyTerminalCommandTimeoutMs, raw: `999`, wantErr: true},
		{name: "timeout over ceiling", key: KeyTerminalCommandTimeoutMs, raw: `1800001`, wantErr: true},
		{name: "timeout null", key: KeyTerminalCommandTimeoutMs, raw: `null`, wantErr: true},
		{name: "ask first bool", key: KeySpecPlanningAskFirst, raw: `false`},
		{name: "reminders null", key: KeySteeringReminders, raw: `null`, wantErr: true},
		{name: "code analysis on", key: KeyCodeAnalysis, raw: `true`},
		{name: "code analysis null", key: KeyCodeAnalysis, raw: `null`, wantErr: true},
		{name: "code analysis string", key: KeyCodeAnalysis, raw: `"on"`, wantErr: true},
		{name: "code intelligence off", key: KeyCodeIntelligence, raw: `false`},
		{name: "code intelligence null", key: KeyCodeIntelligence, raw: `null`, wantErr: true},
		{name: "code intelligence string", key: KeyCodeIntelligence, raw: `"on"`, wantErr: true},
		{name: "compaction trim on", key: KeyCompactionTrim, raw: `true`},
		{name: "compaction trim null", key: KeyCompactionTrim, raw: `null`, wantErr: true},
		{name: "compaction trim string", key: KeyCompactionTrim, raw: `"on"`, wantErr: true},
		{name: "background jobs on", key: KeyBackgroundJobs, raw: `true`},
		{name: "background jobs null", key: KeyBackgroundJobs, raw: `null`, wantErr: true},
		{name: "background jobs string", key: KeyBackgroundJobs, raw: `"on"`, wantErr: true},
		{name: "auto-move off", key: KeyBackgroundJobsAutoMove, raw: `false`},
		{name: "auto-move null", key: KeyBackgroundJobsAutoMove, raw: `null`, wantErr: true},
		{name: "auto-move string", key: KeyBackgroundJobsAutoMove, raw: `"on"`, wantErr: true},
		{name: "default v2 on", key: KeyDefaultV2, raw: `true`},
		{name: "default v2 null", key: KeyDefaultV2, raw: `null`, wantErr: true},
		{name: "default v2 string", key: KeyDefaultV2, raw: `"on"`, wantErr: true},
		{name: "workflows off", key: KeyWorkflowsEnabled, raw: `false`},
		{name: "workflows string", key: KeyWorkflowsEnabled, raw: `"off"`, wantErr: true},
		{name: "chat messaging on", key: KeyChatMessaging, raw: `true`},
		{name: "chat messaging string", key: KeyChatMessaging, raw: `"on"`, wantErr: true},
		{name: "chat awareness on", key: KeyChatAwareness, raw: `true`},
		{name: "chat awareness string", key: KeyChatAwareness, raw: `"on"`, wantErr: true},
		// KAS's sendMessageDeliveryLimit is a whole number from 1 to 500.
		{name: "delivery limit floor", key: KeyChatMessageDeliveryLimit, raw: `1`},
		{name: "delivery limit ceiling", key: KeyChatMessageDeliveryLimit, raw: `500`},
		{name: "delivery limit zero", key: KeyChatMessageDeliveryLimit, raw: `0`, wantErr: true},
		{name: "delivery limit over ceiling", key: KeyChatMessageDeliveryLimit, raw: `501`, wantErr: true},
		{name: "delivery limit fraction", key: KeyChatMessageDeliveryLimit, raw: `2.5`, wantErr: true},
		// KAS's workflowsCreatorEffort vocabulary, plus unset.
		{name: "creator effort unset", key: KeyWorkflowCreatorEffort, raw: `""`},
		{name: "creator effort low", key: KeyWorkflowCreatorEffort, raw: `"low"`},
		{name: "creator effort xhigh", key: KeyWorkflowCreatorEffort, raw: `"xhigh"`},
		{name: "creator effort max", key: KeyWorkflowCreatorEffort, raw: `"max"`},
		{name: "creator effort unknown", key: KeyWorkflowCreatorEffort, raw: `"extreme"`, wantErr: true},
		{name: "creator effort bool", key: KeyWorkflowCreatorEffort, raw: `true`, wantErr: true},
		{name: "model fallback on", key: KeyModelFallback, raw: `true`},
		{name: "model fallback string", key: KeyModelFallback, raw: `"on"`, wantErr: true},
		{name: "workflow use when asked", key: KeyWorkflowLaunch, raw: `"when-asked"`},
		{name: "workflow use large tasks", key: KeyWorkflowLaunch, raw: `"large-tasks"`},
		{name: "workflow use delegate all", key: KeyWorkflowLaunch, raw: `"delegate-all"`},
		{name: "workflow use unknown", key: KeyWorkflowLaunch, raw: `"sometimes"`, wantErr: true},
		{name: "workflow use empty", key: KeyWorkflowLaunch, raw: `""`, wantErr: true},
		{name: "workflow use bool", key: KeyWorkflowLaunch, raw: `true`, wantErr: true},
		{name: "code review on", key: KeyCodeReview, raw: `true`},
		{name: "code review string", key: KeyCodeReview, raw: `"on"`, wantErr: true},
		{name: "code review when asked", key: KeyCodeReviewLaunch, raw: `"when-asked"`},
		{name: "code review before pr", key: KeyCodeReviewLaunch, raw: `"before-pr"`},
		{name: "code review autofix", key: KeyCodeReviewLaunch, raw: `"autofix"`},
		{name: "code review launch unknown", key: KeyCodeReviewLaunch, raw: `"always"`, wantErr: true},
		{name: "code review launch empty", key: KeyCodeReviewLaunch, raw: `""`, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			patch := map[string]json.RawMessage{tc.key: json.RawMessage(tc.raw)}
			if err := validateAgentPatch(patch); (err != nil) != tc.wantErr {
				t.Errorf("validateAgentPatch(%s: %s) = %v, want error %v", tc.key, tc.raw, err, tc.wantErr)
			}
		})
	}
}

func TestValidateAgentPatch_PassesAPatchWithNoAgentKeys(t *testing.T) {
	if err := validateAgentPatch(map[string]json.RawMessage{KeyTheme: json.RawMessage(`"dark"`)}); err != nil {
		t.Errorf("validateAgentPatch(theme only) = %v, want nil", err)
	}
}

func TestEffective_AgentCapabilityDefaults(t *testing.T) {
	d := EffectiveDefaults()
	checks := []struct {
		field     string
		got, want any
	}{
		{"SpecPlanning", d.SpecPlanning, defaultSpecPlanning},
		{"SpecPlanningAskFirst", d.SpecPlanningAskFirst, defaultSpecPlanningAskFirst},
		{"SteeringReminders", d.SteeringReminders, defaultSteeringReminders},
		{"CodeAnalysis", d.CodeAnalysis, defaultCodeAnalysis},
		{"CodeIntelligence", d.CodeIntelligence, defaultCodeIntelligence},
		{"BackgroundJobs", d.BackgroundJobs, DefaultBackgroundJobs},
		{"BackgroundJobsAutoMove", d.BackgroundJobsAutoMove, DefaultBackgroundJobsAutoMove},
		{"DefaultV2Enabled", d.DefaultV2Enabled, defaultDefaultV2},
		{"WorkflowsEnabled", d.WorkflowsEnabled, DefaultWorkflowsEnabled},
		{"WorkValidation", d.WorkValidation, defaultWorkValidation},
		{"CloudFormationSafetyCheck", d.CloudFormationSafetyCheck, defaultCloudFormationSafety},
		{"AutoRouting", d.AutoRouting, FeatureFollowKiro},
		{"AutoDelegation", d.AutoDelegation, FeatureFollowKiro},
		{"OutputStyle", d.OutputStyle, defaultOutputStyle},
		{"TerminalCommandTimeoutMs", d.TerminalCommandTimeoutMs, defaultTerminalCommandTimeoutMs},
		{"ModelFallback", d.ModelFallback, defaultModelFallback},
		{"WorkflowLaunch", d.WorkflowLaunch, DefaultWorkflowLaunch},
		{"CodeReviewEnabled", d.CodeReviewEnabled, defaultCodeReview},
		{"CodeReviewLaunch", d.CodeReviewLaunch, DefaultCodeReviewLaunch},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("EffectiveDefaults().%s = %v, want %v", c.field, c.got, c.want)
		}
	}
}

func TestEffective_AgentCapabilityDefaultsAreKiroCLIs(t *testing.T) {
	// kiro-cli's own spec planning skips the clarifying questions by default.
	if defaultSpecPlanning != SpecPlanningOff || defaultSpecPlanningAskFirst {
		t.Errorf("spec planning defaults = (%q, ask %v), want (off, false)", defaultSpecPlanning, defaultSpecPlanningAskFirst)
	}
	if defaultWorkValidation != FeatureFollowKiro || defaultCloudFormationSafety != FeatureFollowKiro {
		t.Errorf("follow-kiro defaults = (%q, %q), want both empty", defaultWorkValidation, defaultCloudFormationSafety)
	}
	// Workflows is the one departure from kiro-cli: on, by the user's choice.
	if !DefaultWorkflowsEnabled {
		t.Error("DefaultWorkflowsEnabled = false, want true")
	}
	// kiro-cli's sessionToolsMessaging and sessionToolsAwareness default off, and the user kept them off.
	d := EffectiveDefaults()
	if d.ChatMessaging || d.ChatAwareness {
		t.Errorf("EffectiveDefaults() ChatMessaging, ChatAwareness = %v, %v, want both false", d.ChatMessaging, d.ChatAwareness)
	}
	// KAS's sendMessageDeliveryLimit defaults to 50 (Koi), and workflowsCreatorEffort has no default.
	if d.ChatMessageDeliveryLimit != 50 || d.WorkflowCreatorEffort != "" {
		t.Errorf("EffectiveDefaults() ChatMessageDeliveryLimit, WorkflowCreatorEffort = %d, %q, want 50, \"\"",
			d.ChatMessageDeliveryLimit, d.WorkflowCreatorEffort)
	}
	// kiro-cli 3.2.0 ships the refusal and availability fallback flags on (FEATURES model_fallback_*).
	if !defaultModelFallback {
		t.Error("defaultModelFallback = false, want true")
	}
	// KAS's c2s registry row ships off.
	if defaultCodeAnalysis {
		t.Error("defaultCodeAnalysis = true, want false")
	}
	// kiro-cli's own client sends codeIntelligence on unless chat.enableCodeIntelligence is false; KAS's own default is
	// off, and marotte follows the client.
	if !defaultCodeIntelligence || !EffectiveDefaults().CodeIntelligence {
		t.Error("defaultCodeIntelligence = false, want true (kiro-cli's client default)")
	}
	// kiro-cli's own client (the TUI, from 3.9.0) sends universalBackgroundTool {enabled: true}
	// for every user; KAS's engine flag still defaults off, and marotte follows the client.
	if !DefaultBackgroundJobs || !EffectiveDefaults().BackgroundJobs {
		t.Error("DefaultBackgroundJobs = false, want true (kiro-cli's client default)")
	}
	// The job shell moves a command into the background unless autoMoveToBackground is stated false.
	if !DefaultBackgroundJobsAutoMove {
		t.Error("DefaultBackgroundJobsAutoMove = false, want true")
	}
	// Off sends nothing, leaving the routing gate to Kiro's experiment as in its own TUI.
	if defaultDefaultV2 {
		t.Error("defaultDefaultV2 = true, want false")
	}
	// KAS's codeReview registry row ships off, and its codeReviewLaunch default is when-asked.
	if defaultCodeReview || DefaultCodeReviewLaunch != "when-asked" {
		t.Errorf("defaultCodeReview, DefaultCodeReviewLaunch = %v, %q, want false, when-asked", defaultCodeReview, DefaultCodeReviewLaunch)
	}
	// KAS's own workflowLaunch default for a new session.
	if DefaultWorkflowLaunch != "when-asked" {
		t.Errorf("DefaultWorkflowLaunch = %q, want when-asked", DefaultWorkflowLaunch)
	}
	if defaultOutputStyle != OutputStyleDefault || defaultTerminalCommandTimeoutMs != 0 {
		t.Errorf("style/timeout defaults = (%q, %d), want (default, 0)", defaultOutputStyle, defaultTerminalCommandTimeoutMs)
	}
}

// A config.json an older build wrote still loads: the key has no setter now, so it is inert.
func TestEffective_IgnoresAStoredInlineAgentsKey(t *testing.T) {
	got, rejected := EffectiveFrom(map[string]json.RawMessage{"inline_agents_enabled": json.RawMessage(`true`)})
	if len(rejected) != 0 {
		t.Errorf("rejected = %v, want none", rejected)
	}
	if !reflect.DeepEqual(got, EffectiveDefaults()) {
		t.Error("a stored inline_agents_enabled changed the effective settings")
	}
	if _, known := KnownKeys["inline_agents_enabled"]; known {
		t.Error("inline_agents_enabled is still a known key")
	}
	if err := validateAgentPatch(map[string]json.RawMessage{"inline_agents_enabled": json.RawMessage(`"yes"`)}); err != nil {
		t.Errorf("validateAgentPatch(inline_agents_enabled) = %v, want the client's patch tolerated", err)
	}
}

func TestEffective_ReadsAStoredLaterStyle(t *testing.T) {
	got, rejected := EffectiveFrom(map[string]json.RawMessage{KeyOutputStyle: json.RawMessage(`"learning"`)})
	if len(rejected) != 0 || got.OutputStyle != "learning" {
		t.Errorf("EffectiveFrom(output_style: learning) = %q, rejected %v; want learning, none", got.OutputStyle, rejected)
	}
	got, rejected = EffectiveFrom(map[string]json.RawMessage{KeyOutputStyle: json.RawMessage(`"Not A Style"`)})
	if !slices.Contains(rejected, KeyOutputStyle) || got.OutputStyle != OutputStyleDefault {
		t.Errorf("EffectiveFrom(output_style: Not A Style) = %q, rejected %v; want default, output_style rejected", got.OutputStyle, rejected)
	}
}

func TestEffective_ReadsAStoredModelFallback(t *testing.T) {
	got, rejected := EffectiveFrom(map[string]json.RawMessage{KeyModelFallback: json.RawMessage(`true`)})
	if len(rejected) != 0 || !got.ModelFallback {
		t.Errorf("EffectiveFrom(model_fallback_enabled: true) = %t, rejected %v; want true, none", got.ModelFallback, rejected)
	}
}

func TestEffective_AStoredValueOutsideTheVocabularyReadsAsTheDefault(t *testing.T) {
	got, rejected := EffectiveFrom(map[string]json.RawMessage{
		KeySpecPlanning:             json.RawMessage(`"deep"`),
		KeyWorkValidation:           json.RawMessage(`"maybe"`),
		KeyAutoRouting:              json.RawMessage(`true`),
		KeyAutoDelegation:           json.RawMessage(`"on"`),
		KeyOutputStyle:              json.RawMessage(`"concise"`),
		KeyTerminalCommandTimeoutMs: json.RawMessage(`500`),
		KeyWorkflowLaunch:           json.RawMessage(`"sometimes"`),
	})
	if got.WorkflowLaunch != DefaultWorkflowLaunch {
		t.Errorf("WorkflowLaunch = %q, want the default %q", got.WorkflowLaunch, DefaultWorkflowLaunch)
	}
	if got.SpecPlanning != SpecPlanningOff {
		t.Errorf("SpecPlanning = %q, want the default off", got.SpecPlanning)
	}
	if got.WorkValidation != FeatureFollowKiro {
		t.Errorf("WorkValidation = %q, want the follow-kiro default", got.WorkValidation)
	}
	if got.AutoRouting != FeatureFollowKiro {
		t.Errorf("AutoRouting = %q, want the follow-kiro default for a bool", got.AutoRouting)
	}
	if got.AutoDelegation != FeatureOn {
		t.Errorf("AutoDelegation = %q, want the stored on", got.AutoDelegation)
	}
	if got.OutputStyle != "concise" {
		t.Errorf("OutputStyle = %q, want the stored concise", got.OutputStyle)
	}
	if got.TerminalCommandTimeoutMs != 0 {
		t.Errorf("TerminalCommandTimeoutMs = %d, want 0 for a value under KAS's floor", got.TerminalCommandTimeoutMs)
	}
	for _, k := range []string{KeySpecPlanning, KeyWorkValidation, KeyAutoRouting, KeyTerminalCommandTimeoutMs, KeyWorkflowLaunch} {
		if !slices.Contains(rejected, k) {
			t.Errorf("rejected = %v, want it to name %s", rejected, k)
		}
	}
	if slices.Contains(rejected, KeyOutputStyle) {
		t.Errorf("rejected = %v, want the valid output_style accepted", rejected)
	}
}

func TestEffective_ContentCollectionDefaultsOnAsKiroCLI(t *testing.T) {
	if got, _ := EffectiveFrom(nil); !got.ContentCollection {
		t.Error("EffectiveFrom(no content_collection_enabled key).ContentCollection = false, want kiro-cli's default, true")
	}
	if !DefaultContentCollectionEnabled {
		t.Error("DefaultContentCollectionEnabled = false, want true, kiro-cli's own default")
	}
}

// A user who turned sharing off keeps it off: the stored false reads false, and a write of another key keeps it.
func TestEffective_AnExplicitOffSurvivesTheDefaultChange(t *testing.T) {
	dir := t.TempDir()
	if _, err := Update(t.Context(), dir, setRaw(KeyContentCollectionEnabled, "false"), nil); err != nil {
		t.Fatalf("Setup: store content_collection_enabled false: %v", err)
	}
	if _, err := Update(t.Context(), dir, setKey(KeyTheme, "dark"), nil); err != nil {
		t.Fatalf("write theme: %v", err)
	}
	stored, err := Stored(dir)
	if err != nil {
		t.Fatalf("Stored: %v", err)
	}
	if got := string(stored[KeyContentCollectionEnabled]); got != "false" {
		t.Errorf("after a theme write config.json holds content_collection_enabled %q, want false", got)
	}
	if got, rejected := EffectiveFrom(stored); got.ContentCollection || len(rejected) != 0 {
		t.Errorf("EffectiveFrom(stored off).ContentCollection = %v, rejected %v; want false, none", got.ContentCollection, rejected)
	}
}

// Retry after the rate limit is on by default, takes a stored boolean and refuses anything else.
func TestRateLimitRetry_DefaultsOnAndTakesABoolean(t *testing.T) {
	t.Parallel()
	if !EffectiveDefaults().RateLimitRetry {
		t.Error("RateLimitRetry defaults off, want on")
	}
	got, rejected := EffectiveFrom(map[string]json.RawMessage{KeyRateLimitRetry: json.RawMessage(`false`)})
	if len(rejected) != 0 || got.RateLimitRetry {
		t.Errorf("EffectiveFrom(rate_limit_retry_enabled: false) = %t, rejected %v; want false, none", got.RateLimitRetry, rejected)
	}
	if err := validateAgentPatch(map[string]json.RawMessage{KeyRateLimitRetry: json.RawMessage(`"off"`)}); err == nil {
		t.Error("a string value was accepted")
	}
	dir := t.TempDir()
	if !RateLimitRetry(t.Context(), dir) {
		t.Error("RateLimitRetry over no config.json = off, want the default on")
	}
}
