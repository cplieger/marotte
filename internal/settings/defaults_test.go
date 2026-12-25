package settings

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/marotte/internal/marotte"
)

func TestEffectiveKeys_AreAllKnown(t *testing.T) {
	// Every effective key must be in KnownKeys, or a GET round-tripped as a PATCH would warn.
	for _, k := range effectiveKeys() {
		if _, ok := KnownKeys[k]; !ok {
			t.Errorf("effectiveKeys includes %q but it is not in KnownKeys", k)
		}
	}
}

// TestEffectiveSettings_EveryFieldIsSettable pins a setter for every field (reflected off the
// json tags, not a second list): an unsettable field would serve its default forever.
func TestEffectiveSettings_EveryFieldIsSettable(t *testing.T) {
	settable := make(map[string]struct{}, len(effectiveKeys()))
	for _, k := range effectiveKeys() {
		settable[k] = struct{}{}
	}
	// Resolved per GET, never stored: from kiro-cli's own view (the server's fillKiroDefaults), from the
	// filesystem (AgentDirs.Assess), from the stored document's misfits, from the range and choice constants and from
	// the machine's memory.
	resolved := map[string]struct{}{
		"kiro_defaults": {}, "additional_directories_refused": {}, "hook_status_shown": {}, "agent_command_memory_default_mib": {},
		"rejected_keys": {}, "rejected_values": {}, "auto_compact_pct_range": {}, "compaction_instructions_max": {}, "model_fallbacks": {}, "history_window_choices": {},
		"memory": {}, "model_picker": {}, "effort_defaults": {},
	}
	rt := reflect.TypeFor[marotte.EffectiveSettings]()
	for f := range rt.Fields() {
		tag, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if tag == "" || tag == "-" {
			t.Errorf("EffectiveSettings.%s has no json tag; every field is part of the wire", f.Name)
			continue
		}
		_, isResolved := resolved[tag]
		if _, ok := settable[tag]; !ok && !isResolved {
			t.Errorf("EffectiveSettings.%s (json %q) has no setter, so a stored value for it is ignored", f.Name, tag)
		}
		// No omitempty: wiregen would emit an OPTIONAL field, letting a client invent a fallback.
		if strings.Contains(f.Tag.Get("json"), "omitempty") {
			t.Errorf("EffectiveSettings.%s carries omitempty; that generates an optional TS field and reopens the client-fallback class", f.Name)
		}
	}
	if got, want := rt.NumField(), len(effectiveKeys())+len(resolved); got != want {
		t.Errorf("EffectiveSettings has %d fields but %d setters; one side gained a key alone", got, want)
	}
}

func TestGuardPayloadLinks_DefaultsOnAndAStoredOffIsHonoured(t *testing.T) {
	if got := EffectiveDefaults().GuardPayloadLinks; !got {
		t.Errorf("EffectiveDefaults().GuardPayloadLinks = %v, want true", got)
	}
	tests := []struct {
		name   string
		stored map[string]json.RawMessage
		want   bool
	}{
		{name: "absent", stored: nil, want: true},
		{name: "stored_false", stored: map[string]json.RawMessage{KeyGuardPayloadLinks: json.RawMessage(`false`)}, want: false},
		{name: "stored_null", stored: map[string]json.RawMessage{KeyGuardPayloadLinks: json.RawMessage(`null`)}, want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := EffectiveFrom(tc.stored)
			if got.GuardPayloadLinks != tc.want {
				t.Errorf("EffectiveFrom(%s).GuardPayloadLinks = %v, want %v", tc.name, got.GuardPayloadLinks, tc.want)
			}
		})
	}
}

func TestPruneStepLogs_DefaultsOnAndRoundTrips(t *testing.T) {
	if !EffectiveDefaults().PruneStepLogs {
		t.Error("EffectiveDefaults().PruneStepLogs = false, want true")
	}
	dir := t.TempDir()
	if _, err := Update(t.Context(), dir, setRaw(KeyPruneStepLogs, "false"), nil); err != nil {
		t.Fatalf("Update(%s=false): %v", KeyPruneStepLogs, err)
	}
	on, found, err := FieldStrict[bool](t.Context(), dir, KeyPruneStepLogs)
	if err != nil || !found || on {
		t.Errorf("FieldStrict after a stored false = (%v, %v, %v), want (false, true, nil)", on, found, err)
	}
	got, rejected := EffectiveFrom(map[string]json.RawMessage{KeyPruneStepLogs: json.RawMessage(`false`)})
	if got.PruneStepLogs || len(rejected) != 0 {
		t.Errorf("EffectiveFrom(false) = %v rejected %v, want false and nothing rejected", got.PruneStepLogs, rejected)
	}
	got, rejected = EffectiveFrom(map[string]json.RawMessage{KeyPruneStepLogs: json.RawMessage(`"off"`)})
	if !got.PruneStepLogs || !slices.Contains(rejected, KeyPruneStepLogs) {
		t.Errorf("EffectiveFrom(\"off\") = %v rejected %v, want the default and the key rejected", got.PruneStepLogs, rejected)
	}
}

func TestEffective_MCPWaitForReadyDefaultsOffAndDecodes(t *testing.T) {
	if EffectiveDefaults().MCPWaitForReady {
		t.Error("EffectiveDefaults().MCPWaitForReady = true, want false")
	}
	got, rejected := EffectiveFrom(map[string]json.RawMessage{KeyMCPWaitForReady: json.RawMessage(`true`)})
	if !got.MCPWaitForReady || len(rejected) != 0 {
		t.Errorf("EffectiveFrom(stored true) = %v, rejected %v; want true and nothing rejected", got.MCPWaitForReady, rejected)
	}
	if unknown := WarnUnknownKeys([]string{KeyMCPWaitForReady}, "test"); len(unknown) != 0 {
		t.Errorf("WarnUnknownKeys(%q) = %v, want it known", KeyMCPWaitForReady, unknown)
	}
}

// An automatic Bot turn's tool request is refused unless the user turned approval on.
func TestEffective_BotAutoApproveDefaultsOffAndDecodes(t *testing.T) {
	if EffectiveDefaults().BotAutoApprove {
		t.Error("EffectiveDefaults().BotAutoApprove = true, want false")
	}
	got, rejected := EffectiveFrom(map[string]json.RawMessage{KeyBotAutoApprove: json.RawMessage(`true`)})
	if !got.BotAutoApprove || len(rejected) != 0 {
		t.Errorf("EffectiveFrom(stored true) = %v, rejected %v; want true and nothing rejected", got.BotAutoApprove, rejected)
	}
	if KeyBotAutoApprove != "bot_auto_approve" {
		t.Errorf("KeyBotAutoApprove = %q, want bot_auto_approve", KeyBotAutoApprove)
	}
	if unknown := WarnUnknownKeys([]string{KeyBotAutoApprove}, "test"); len(unknown) != 0 {
		t.Errorf("WarnUnknownKeys(%q) = %v, want it known", KeyBotAutoApprove, unknown)
	}
}

// A clean automatic Bot turn pushes only when the user asked for it.
func TestEffective_NotifyBotRuleDefaultsOffAndDecodes(t *testing.T) {
	if EffectiveDefaults().NotifyBotRule {
		t.Error("EffectiveDefaults().NotifyBotRule = true, want false")
	}
	got, rejected := EffectiveFrom(map[string]json.RawMessage{KeyNotifyBotRule: json.RawMessage(`true`)})
	if !got.NotifyBotRule || len(rejected) != 0 {
		t.Errorf("EffectiveFrom(stored true) = %v, rejected %v; want true and nothing rejected", got.NotifyBotRule, rejected)
	}
	if KeyNotifyBotRule != "notify_bot_rule" {
		t.Errorf("KeyNotifyBotRule = %q, want notify_bot_rule", KeyNotifyBotRule)
	}
	if unknown := WarnUnknownKeys([]string{KeyNotifyBotRule}, "test"); len(unknown) != 0 {
		t.Errorf("WarnUnknownKeys(%q) = %v, want it known", KeyNotifyBotRule, unknown)
	}
}

func TestEffective_AutoCompactionDefaultsAndInvalidPctReadsAsDefault(t *testing.T) {
	d := EffectiveDefaults()
	if !d.AutoCompactionEnabled || d.AutoCompactPct != 80 {
		t.Errorf("EffectiveDefaults() compaction = (%v, %d), want (true, 80)", d.AutoCompactionEnabled, d.AutoCompactPct)
	}
	tests := []struct {
		stored string
		want   int
		reject bool
	}{
		{stored: `50`, want: 50},
		{stored: `65`, want: 65},
		{stored: `80`, want: 80},
		{stored: `85`, want: 80, reject: true},
		{stored: `90`, want: 80, reject: true},
		{stored: `95`, want: 80, reject: true},
		{stored: `47`, want: 80, reject: true},
		{stored: `92`, want: 80, reject: true},
		{stored: `83`, want: 80, reject: true},
		{stored: `82.5`, want: 80, reject: true},
		{stored: `"85"`, want: 80, reject: true},
	}
	for _, tc := range tests {
		t.Run(tc.stored, func(t *testing.T) {
			got, rejected := EffectiveFrom(map[string]json.RawMessage{
				KeyAutoCompactPct:        json.RawMessage(tc.stored),
				KeyAutoCompactionEnabled: json.RawMessage(`false`),
			})
			if got.AutoCompactPct != tc.want {
				t.Errorf("EffectiveFrom(auto_compact_pct %s).AutoCompactPct = %d, want %d", tc.stored, got.AutoCompactPct, tc.want)
			}
			if got.AutoCompactionEnabled {
				t.Errorf("EffectiveFrom(auto_compaction_enabled false).AutoCompactionEnabled = true, want false")
			}
			if gotReject := slices.Contains(rejected, KeyAutoCompactPct); gotReject != tc.reject {
				t.Errorf("EffectiveFrom(auto_compact_pct %s) rejected = %v, want rejected %v", tc.stored, rejected, tc.reject)
			}
			if served := slices.Contains(got.RejectedKeys, KeyAutoCompactPct); served != tc.reject {
				t.Errorf("EffectiveFrom(auto_compact_pct %s).RejectedKeys = %v, want it listed %v", tc.stored, got.RejectedKeys, tc.reject)
			}
		})
	}
}

// The slider's range is served with the settings, from the constants the validator reads, and a pct the page
// cannot produce is refused there too. Its top is kiro-cli's own: KAS refuses an autoCompactionThreshold over 80
// with -32602 at the session door.
func TestEffective_ServesTheAutoCompactPctRange(t *testing.T) {
	want := marotte.PctRange{Min: 50, Max: 80, Step: 5}
	if got := EffectiveDefaults().AutoCompactPctRange; got != want {
		t.Errorf("EffectiveDefaults().AutoCompactPctRange = %+v, want %+v", got, want)
	}
	if got := EffectiveDefaults().RejectedKeys; got == nil || len(got) != 0 {
		t.Errorf("EffectiveDefaults().RejectedKeys = %#v, want an empty list (null is not a list)", got)
	}
	for pct := want.Min - want.Step; pct <= want.Max+want.Step; pct++ {
		inRange := pct >= want.Min && pct <= want.Max && (pct-want.Min)%want.Step == 0
		if got := ValidAutoCompactPct(pct); got != inRange {
			t.Errorf("ValidAutoCompactPct(%d) = %v, want %v", pct, got, inRange)
		}
	}
}

// A stored compaction_instructions that KAS would refuse at the session door reads as "" and is listed, so the door
// never fails on it.
func TestEffectiveFrom_CompactionInstructions(t *testing.T) {
	if got := EffectiveDefaults(); got.CompactionInstructions != "" || got.CompactionInstructionsMax != 4000 {
		t.Errorf("EffectiveDefaults() compaction instructions = (%q, %d), want (\"\", 4000)",
			got.CompactionInstructions, got.CompactionInstructionsMax)
	}
	overlong, _ := json.Marshal(strings.Repeat("a", marotte.MaxCompactInstructionUnits+1))
	tests := []struct {
		name   string
		stored map[string]json.RawMessage
		want   string
		reject bool
	}{
		{name: "absent", stored: nil, want: ""},
		{name: "text", stored: map[string]json.RawMessage{KeyCompactionInstructions: json.RawMessage(`"keep paths"`)}, want: "keep paths"},
		{name: "number", stored: map[string]json.RawMessage{KeyCompactionInstructions: json.RawMessage(`7`)}, reject: true},
		{name: "null", stored: map[string]json.RawMessage{KeyCompactionInstructions: json.RawMessage(`null`)}, reject: true},
		{name: "overlong", stored: map[string]json.RawMessage{KeyCompactionInstructions: overlong}, reject: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, rejected := EffectiveFrom(tc.stored)
			if got.CompactionInstructions != tc.want {
				t.Errorf("EffectiveFrom(%s).CompactionInstructions = %q, want %q", tc.name, got.CompactionInstructions, tc.want)
			}
			if listed := slices.Contains(rejected, KeyCompactionInstructions); listed != tc.reject {
				t.Errorf("EffectiveFrom(%s) rejected = %v, want it listed %v", tc.name, rejected, tc.reject)
			}
		})
	}
}

func TestValidateCompactionPatch(t *testing.T) {
	overlong, _ := json.Marshal(strings.Repeat("a", marotte.MaxCompactInstructionUnits+1))
	full, _ := json.Marshal(strings.Repeat("😀", marotte.MaxCompactInstructionUnits/2))
	tests := []struct {
		name    string
		patch   map[string]json.RawMessage
		wantErr bool
	}{
		{name: "neither key", patch: map[string]json.RawMessage{KeyTheme: json.RawMessage(`"dark"`)}},
		{name: "valid pct", patch: map[string]json.RawMessage{KeyAutoCompactPct: json.RawMessage(`75`)}},
		{name: "pct 80", patch: map[string]json.RawMessage{KeyAutoCompactPct: json.RawMessage(`80`)}},
		{name: "pct 85", patch: map[string]json.RawMessage{KeyAutoCompactPct: json.RawMessage(`85`)}, wantErr: true},
		{name: "pct 90", patch: map[string]json.RawMessage{KeyAutoCompactPct: json.RawMessage(`90`)}, wantErr: true},
		{name: "pct 45", patch: map[string]json.RawMessage{KeyAutoCompactPct: json.RawMessage(`45`)}, wantErr: true},
		{name: "valid switch", patch: map[string]json.RawMessage{KeyAutoCompactionEnabled: json.RawMessage(`false`)}},
		{name: "pct 95", patch: map[string]json.RawMessage{KeyAutoCompactPct: json.RawMessage(`95`)}, wantErr: true},
		{name: "pct 83", patch: map[string]json.RawMessage{KeyAutoCompactPct: json.RawMessage(`83`)}, wantErr: true},
		{name: "pct null", patch: map[string]json.RawMessage{KeyAutoCompactPct: json.RawMessage(`null`)}, wantErr: true},
		{name: "switch string", patch: map[string]json.RawMessage{KeyAutoCompactionEnabled: json.RawMessage(`"no"`)}, wantErr: true},
		{name: "instructions", patch: map[string]json.RawMessage{KeyCompactionInstructions: json.RawMessage(`"keep paths"`)}},
		{name: "instructions empty", patch: map[string]json.RawMessage{KeyCompactionInstructions: json.RawMessage(`""`)}},
		{name: "instructions at the cap", patch: map[string]json.RawMessage{KeyCompactionInstructions: full}},
		{name: "instructions over the cap", patch: map[string]json.RawMessage{KeyCompactionInstructions: overlong}, wantErr: true},
		{name: "instructions number", patch: map[string]json.RawMessage{KeyCompactionInstructions: json.RawMessage(`7`)}, wantErr: true},
		{name: "instructions null", patch: map[string]json.RawMessage{KeyCompactionInstructions: json.RawMessage(`null`)}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateCompactionPatch(tc.patch); (err != nil) != tc.wantErr {
				t.Errorf("validateCompactionPatch(%s) = %v, want error %v", tc.name, err, tc.wantErr)
			}
		})
	}
}

func TestWarnUnknownKeys(t *testing.T) {
	tests := []struct {
		name string
		keys []string
		want []string
	}{
		{
			name: "all known returns nil",
			keys: []string{"debug_logs", "chat_retention_days", "supervised_default"},
			want: nil,
		},
		{
			name: "single unknown surfaces",
			keys: []string{"debug_logs", "typo_key"},
			want: []string{"typo_key"},
		},
		{
			name: "multiple unknowns preserve input order",
			keys: []string{"debug_logs", "zzz_typo", "aaa_typo"},
			want: []string{"zzz_typo", "aaa_typo"},
		},
		{
			name: "all unknown",
			keys: []string{"foo", "bar"},
			want: []string{"foo", "bar"},
		},
		{
			name: "empty input returns nil",
			keys: nil,
			want: nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := WarnUnknownKeys(tc.keys, "test")
			if !slices.Equal(got, tc.want) {
				t.Errorf("WarnUnknownKeys(%v) = %v, want %v", tc.keys, got, tc.want)
			}
		})
	}
}

// TestKnownKeys_CoversTheClientSurface pins that KnownKeys covers every key of the generated
// client type.
func TestKnownKeys_CoversTheClientSurface(t *testing.T) {
	for _, k := range effectiveKeys() {
		if _, ok := KnownKeys[k]; !ok {
			t.Errorf("KnownKeys missing %q, which the generated client type reads", k)
		}
	}
	// security_profile is read through /api/permissions, not this payload.
	if _, ok := KnownKeys[KeySecurityProfile]; !ok {
		t.Errorf("KnownKeys missing %q", KeySecurityProfile)
	}
	if slices.Contains(effectiveKeys(), KeySecurityProfile) {
		t.Errorf("%q is in the effective view; it is owned by the permissions endpoints, not this payload", KeySecurityProfile)
	}
	// model_effort stays absent: effort is per chat.
	if _, ok := KnownKeys["model_effort"]; ok {
		t.Error("KnownKeys still declares model_effort; effort moved to the chat record")
	}
}

// TestDefaultAgentIgnoreFiles_EmptyAndTheFloorCarriesEnforcement pins the empty default and
// the floor that still enforces, as one test.
func TestDefaultAgentIgnoreFiles_EmptyAndTheFloorCarriesEnforcement(t *testing.T) {
	got := DefaultAgentIgnoreFiles()
	if len(got) != 0 {
		t.Errorf("DefaultAgentIgnoreFiles() = %v, want it empty; a seeded entry filters reads nobody asked to filter", got)
	}
	// Non-nil: nil marshals as null.
	if got == nil {
		t.Error("DefaultAgentIgnoreFiles() returned nil; it marshals as null and the client cannot decode it")
	}

	if list := EffectiveDefaults().AgentIgnoreFiles; !slices.Equal(list, DefaultAgentIgnoreFiles()) {
		t.Errorf("EffectiveDefaults().AgentIgnoreFiles = %v, want %v", list, DefaultAgentIgnoreFiles())
	}

	if list := AgentIgnoreList(DefaultAgentIgnoreFiles()); !slices.Equal(list, []string{AgentIgnoreFloor}) {
		t.Errorf("AgentIgnoreList(default) = %v, want just the floor %q", list, AgentIgnoreFloor)
	}
}

// The default is process-wide, so a test using it must not run in parallel.
func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	return &buf
}

// TestWarnUnknownKeys_LogsOnlyWhenUnknownPresent pins one warn iff a key is unknown.
func TestWarnUnknownKeys_LogsOnlyWhenUnknownPresent(t *testing.T) {
	const msg = "settings: unknown keys in write"

	t.Run("all_known_no_warn", func(t *testing.T) {
		buf := captureSlog(t)
		got := WarnUnknownKeys([]string{KeySupervisedDefault, KeyDebugLogs}, "test-src")
		if len(got) != 0 {
			t.Errorf("WarnUnknownKeys(all known) = %v, want empty", got)
		}
		if strings.Contains(buf.String(), msg) {
			t.Errorf("warned with zero unknown keys; log=%q", buf.String())
		}
	})

	t.Run("one_unknown_warns", func(t *testing.T) {
		buf := captureSlog(t)
		got := WarnUnknownKeys([]string{"bogus_key"}, "test-src")
		if len(got) != 1 || got[0] != "bogus_key" {
			t.Errorf("WarnUnknownKeys(one unknown) = %v, want [bogus_key]", got)
		}
		if !strings.Contains(buf.String(), msg) {
			t.Errorf("did not warn for an unknown key; log=%q", buf.String())
		}
	})

	// An unknown key is the writer's own text: the warning counts the keys and never names one.
	t.Run("the_warning_counts_and_names_no_key", func(t *testing.T) {
		buf := captureSlog(t)
		WarnUnknownKeys([]string{KeyDebugLogs, "review-marker-a", "review-marker-b"}, "test-src")
		if strings.Contains(buf.String(), "review") {
			t.Errorf("the warning names an unknown key; log=%q", buf.String())
		}
		if !strings.Contains(buf.String(), "unknown_count=2") {
			t.Errorf("the warning does not count the unknown keys; log=%q", buf.String())
		}
	})
}

// effectiveKeys is every key EffectiveSettings decodes, sorted.
func effectiveKeys() []string {
	var out marotte.EffectiveSettings
	return slices.Sorted(maps.Keys(effectiveSetters(&out)))
}

// The fleet caps on triggered runs default to 3 live and 6 an hour, and a stored value the setting cannot hold
// keeps its default in the effective view, in TriggerCaps and at the PATCH.
func TestTriggerCaps_DefaultsAndBounds(t *testing.T) {
	if d := EffectiveDefaults(); d.TriggerMaxLiveRuns != 3 || d.TriggerMaxLaunchesPerHour != 6 {
		t.Errorf("EffectiveDefaults() caps = (%d, %d), want (3, 6)", d.TriggerMaxLiveRuns, d.TriggerMaxLaunchesPerHour)
	}
	tests := []struct {
		stored     string
		wantLive   int
		wantHourly int
		reject     bool
	}{
		{stored: `1`, wantLive: 1, wantHourly: 1},
		{stored: `100`, wantLive: 100, wantHourly: 100},
		{stored: `0`, wantLive: 3, wantHourly: 6, reject: true},
		{stored: `101`, wantLive: 3, wantHourly: 6, reject: true},
		{stored: `-2`, wantLive: 3, wantHourly: 6, reject: true},
		{stored: `2.5`, wantLive: 3, wantHourly: 6, reject: true},
		{stored: `"4"`, wantLive: 3, wantHourly: 6, reject: true},
		{stored: `null`, wantLive: 3, wantHourly: 6, reject: true},
	}
	for _, tc := range tests {
		t.Run(tc.stored, func(t *testing.T) {
			doc := map[string]json.RawMessage{
				keyTriggerMaxLiveRuns: json.RawMessage(tc.stored), keyTriggerMaxLaunchesPerHour: json.RawMessage(tc.stored),
			}
			got, rejected := EffectiveFrom(doc)
			if got.TriggerMaxLiveRuns != tc.wantLive || got.TriggerMaxLaunchesPerHour != tc.wantHourly {
				t.Errorf("EffectiveFrom(%s) caps = (%d, %d), want (%d, %d)", tc.stored,
					got.TriggerMaxLiveRuns, got.TriggerMaxLaunchesPerHour, tc.wantLive, tc.wantHourly)
			}
			if gotReject := len(rejected) == 2; gotReject != tc.reject {
				t.Errorf("EffectiveFrom(%s) rejected = %v, want both rejected %v", tc.stored, rejected, tc.reject)
			}
			dir := t.TempDir()
			body, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, Filename), body, 0o600); err != nil {
				t.Fatal(err)
			}
			if live, hourly := TriggerCaps(t.Context(), dir); live != tc.wantLive || hourly != tc.wantHourly {
				t.Errorf("TriggerCaps over %s = (%d, %d), want (%d, %d)", tc.stored, live, hourly, tc.wantLive, tc.wantHourly)
			}
			if err := validateTriggerCapsPatch(doc); (err != nil) != tc.reject {
				t.Errorf("validateTriggerCapsPatch(%s) = %v, want error %v", tc.stored, err, tc.reject)
			}
		})
	}
	t.Run("absent keys and no file", func(t *testing.T) {
		if live, hourly := TriggerCaps(t.Context(), t.TempDir()); live != 3 || hourly != 6 {
			t.Errorf("TriggerCaps with no config.json = (%d, %d), want (3, 6)", live, hourly)
		}
		if err := validateTriggerCapsPatch(map[string]json.RawMessage{KeyTheme: json.RawMessage(`"dark"`)}); err != nil {
			t.Errorf("validateTriggerCapsPatch(no cap key) = %v, want nil", err)
		}
	})
}

// The file browser keeps no workspace-wide folder: a closed browser's folder is forgotten on every device, so a
// config.json an older build wrote with `fb_path` loads with the key inert and unknown.
func TestEffective_IgnoresAStoredBrowserPath(t *testing.T) {
	got, rejected := EffectiveFrom(map[string]json.RawMessage{"fb_path": json.RawMessage(`"/workspace/marotte/x"`)})
	if len(rejected) != 0 {
		t.Errorf("rejected = %v, want none", rejected)
	}
	if !reflect.DeepEqual(got, EffectiveDefaults()) {
		t.Error("a stored fb_path changed the effective settings")
	}
	if _, known := KnownKeys["fb_path"]; known {
		t.Error("fb_path is still a known key")
	}
	body, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if bytes.Contains(body, []byte(`"fb_path"`)) {
		t.Errorf("the settings document still carries fb_path: %s", body)
	}
}
