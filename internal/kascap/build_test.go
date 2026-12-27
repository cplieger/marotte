package kascap

import (
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// Golden fixtures for the two projections. No agent-server bundle is required, so
// these run in CI as they stand.
// The bundle-dependent census is census_test.go and skips when it is absent.
const (
	initializeGoldenPath  = "testdata/initialize.golden"
	sessionGoldenPath     = "testdata/session.golden"
	environmentGoldenPath = "testdata/environment.golden"
	promptGoldenPath      = "testdata/prompt.golden"
	steerGoldenPath       = "testdata/steer.golden"
	botRoleGoldenPath     = "testdata/bot_role.golden"
	updateGoldenCmd       = "UPDATE_GOLDEN=1 go test ./internal/kascap/ -run 'TestInitializeDeclaresExactly|TestSessionDoorDeclaresExactly|TestEnvironmentDoorDeclaresExactly|TestPromptDoorDeclaresExactly|TestSteerDoorDeclaresExactly|TestBotRoleDeclaresExactly'"
)

// Exhaustive is what makes the golden a contract rather than a sample. One matrix per spawn type: a door reads only
// its own.
var engineMatrix = []struct {
	name  string
	spawn EngineSpawn
}{
	{"gates off", EngineSpawn{}},
	{"secret storage", EngineSpawn{SecretStorage: true}},
	// Knowledge is value-gated across TWO keys, the capability (`=== true`) and settings.knowledge
	// (isSettingEnabled).
	{"knowledge on", EngineSpawn{Knowledge: true}},
	{"steering reminders on", EngineSpawn{SteeringReminders: true}},
	{"code analysis on", EngineSpawn{CodeAnalysis: true}},
	{"code intelligence on", EngineSpawn{CodeIntelligence: true}},
	{"code review on", EngineSpawn{CodeReview: true}},
	{"safety check on", EngineSpawn{InfraSafety: "on"}},
	{"safety check off", EngineSpawn{InfraSafety: "off"}},
	{"safety check enforce", EngineSpawn{InfraSafety: "enforce"}},
	{"auto routing and smart helpers on", EngineSpawn{AutoRouting: "on", AutoDelegation: "on"}},
	{"auto routing and smart helpers off", EngineSpawn{AutoRouting: "off", AutoDelegation: "off"}},
	{"shell timeout set", EngineSpawn{TerminalCommandTimeoutMs: 300000}},
	{"model fallback on", EngineSpawn{ModelFallback: true}},
	{"message delivery limit set", EngineSpawn{MessageDeliveryLimit: 12}},
	// The knowledge index config rides settings.knowledge in either state of the switch.
	{"knowledge tuning set, knowledge off", EngineSpawn{KnowledgeTuning: marotte.KnowledgeTuning{
		IndexType: "fast", IncludePatterns: []string{"**/*.md"}, ExcludePatterns: []string{"drafts/**"},
		MaxFiles: 200, Chunking: marotte.KnowledgeChunking{Size: 256, Overlap: 32},
	}}},
	{"telemetry off", EngineSpawn{DisableTelemetry: true}},
	{"content collection on", EngineSpawn{ContentCollection: marotte.ContentCollection{Enabled: true, OptIn: true}}},
	{"content collection on, opt-in withdrawn", EngineSpawn{ContentCollection: marotte.ContentCollection{Enabled: true}}},
	{"every gate on", EngineSpawn{
		SecretStorage: true, Knowledge: true, InfraSafety: "enforce", ContentCollection: marotte.ContentCollection{Enabled: true, OptIn: true},
		AutoRouting: "on", AutoDelegation: "on",
		TerminalCommandTimeoutMs: 300000, SteeringReminders: true, CodeAnalysis: true, CodeIntelligence: true,
		CodeReview: true, DisableTelemetry: true, ModelFallback: true, MessageDeliveryLimit: 12,
		KnowledgeTuning: marotte.KnowledgeTuning{
			IndexType: "fast", IncludePatterns: []string{"**/*.md"}, ExcludePatterns: []string{"drafts/**"},
			MaxFiles: 200, Chunking: marotte.KnowledgeChunking{Size: 256, Overlap: 32},
		},
	}},
}

var sessionMatrix = []struct {
	name  string
	spawn SessionSpawn
}{
	{"gates off", SessionSpawn{}},
	{"a minted id", SessionSpawn{OverrideSessionID: "sess_00000000-0000-4000-8000-000000000000"}},
	{"a load", SessionSpawn{RequireExisting: true}},
	// Presets need both states: an empty set withholds the policyPreset key entirely (the Custom
	// profile).
	{"one preset", SessionSpawn{Presets: []string{"read-workspace"}}},
	{"several presets", SessionSpawn{Presets: []string{"read-workspace", "read-only-shell", "read-all"}}},
	{"memory from the device", SessionSpawn{MemoryFromDevice: true}},
	{"background jobs on", SessionSpawn{BackgroundJobs: true, BackgroundJobsAutoMove: true}},
	{"background jobs on, auto-move off", SessionSpawn{BackgroundJobs: true}},
	{"default v2 on", SessionSpawn{DefaultV2: true}},
	{"code review on", SessionSpawn{CodeReview: true}},
	{"code review on, launch autofix", SessionSpawn{CodeReview: true, CodeReviewLaunch: "autofix"}},
	{"auto compaction off", SessionSpawn{DisableAutoCompaction: true}},
	{"auto compaction at 65", SessionSpawn{AutoCompactionThreshold: 65}},
	{"spec planning quick", SessionSpawn{SpecPlan: "quick"}},
	{"spec planning full, ask first", SessionSpawn{SpecPlan: "full", SpecAskClarification: true}},
	{"work validation on", SessionSpawn{WorkValidation: "on"}},
	{"work validation off", SessionSpawn{WorkValidation: "off"}},
	{"workflows on", SessionSpawn{Workflows: true}},
	{"workflows on, planning effort high", SessionSpawn{Workflows: true, WorkflowCreatorEffort: "high"}},
	{"messages between chats on", SessionSpawn{Messaging: true}},
	{"search other chats on", SessionSpawn{Awareness: true}},
	{"chats can start chats on", SessionSpawn{LocalSessions: true}},
	{"a chat session", SessionSpawn{ProfileAgentTurns: true}},
	{"a Bot's chat session", SessionSpawn{ProfileAgentTurns: true, CustomAgents: []marotte.ClientCustomAgent{probeAgent}}},
	{"every gate on", SessionSpawn{
		OverrideSessionID: "sess_00000000-0000-4000-8000-000000000000",
		Presets:           []string{"read-workspace"},
		MemoryFromDevice:  true, BackgroundJobs: true, BackgroundJobsAutoMove: true, DefaultV2: true, CodeReview: true,
		CodeReviewLaunch:      "before-pr",
		DisableAutoCompaction: true, AutoCompactionThreshold: 80, SpecPlan: "full", SpecAskClarification: true,
		WorkValidation: "on", Workflows: true, WorkflowCreatorEffort: "max", Messaging: true, Awareness: true,
		LocalSessions: true, ProfileAgentTurns: true, CustomAgents: []marotte.ClientCustomAgent{probeAgent},
	}},
}

// probeAgent is a minimal client custom agent: the session door's bytes for it, not the Bot role's, which
// TestBotRoleDeclaresExactly pins.
var probeAgent = marotte.ClientCustomAgent{ID: "probe-agent", Prompt: "probe", Tools: "*"}

func engineNames() []string {
	names := make([]string, len(engineMatrix))
	for i := range engineMatrix {
		names[i] = engineMatrix[i].name
	}
	return names
}

func sessionNames() []string {
	names := make([]string, len(sessionMatrix))
	for i := range sessionMatrix {
		names[i] = sessionMatrix[i].name
	}
	return names
}

// renderLines marshals one value per line; encoding/json sorts map keys, so the output is deterministic.
func renderLines[T any](t *testing.T, names []string, build func(i int) T) string {
	t.Helper()
	var out strings.Builder
	for i, name := range names {
		raw, err := json.Marshal(build(i))
		if err != nil {
			t.Fatalf("%s: marshal: %v", name, err)
		}
		out.Write(raw)
		out.WriteString("\n")
	}
	return out.String()
}

// checkGolden writes the fixture under UPDATE_GOLDEN=1 and compares in every
// case, so one code path both regenerates and asserts; `names` labels each line.
func checkGolden(t *testing.T, path, got string, names []string) {
	t.Helper()
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatalf("create testdata dir: %v", err)
		}
		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			t.Fatalf("write golden: %v", err)
		}
		t.Logf("wrote %s (%d bytes)", path, len(got))
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s (regenerate with: %s): %v", path, updateGoldenCmd, err)
	}
	if string(want) == got {
		return
	}
	wantLines := strings.Split(strings.TrimSuffix(string(want), "\n"), "\n")
	gotLines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	if len(wantLines) != len(gotLines) {
		t.Fatalf(`%s holds %d payload(s), the table produced %d.
A row or a spawnMatrix case changed. Regenerate with: %s`,
			path, len(wantLines), len(gotLines), updateGoldenCmd)
	}
	for i := range wantLines {
		if wantLines[i] == gotLines[i] {
			continue
		}
		name := "case " + strconv.Itoa(i)
		if i < len(names) {
			name = names[i]
		}
		t.Errorf(`%s changed for %q.
A capability was added, removed, renamed, or reshaped. If that is deliberate,
regenerate with:
  %s
--- want
%s
+++ got
%s`, path, name, updateGoldenCmd, wantLines[i], gotLines[i])
	}
}

// TestInitializeDeclaresExactly pins the exact _meta.kiro payload of the initialize handshake for
// every spawn combination.
func TestInitializeDeclaresExactly(t *testing.T) {
	got := renderLines(t, engineNames(), func(i int) map[string]any { return Capabilities(&engineMatrix[i].spawn) })
	checkGolden(t, initializeGoldenPath, got, engineNames())
}

// TestSessionDoorDeclaresExactly pins the payload session/new and session/load carry for every
// session combination.
func TestSessionDoorDeclaresExactly(t *testing.T) {
	got := renderLines(t, sessionNames(), func(i int) map[string]any { return SessionMeta(&sessionMatrix[i].spawn) })
	checkGolden(t, sessionGoldenPath, got, sessionNames())
}

// TestEnvironmentDoorDeclaresExactly pins the KIRO_* assignments ChildEnv hands
// the engine spawn for every engine combination, one JSON array per line.
func TestEnvironmentDoorDeclaresExactly(t *testing.T) {
	got := renderLines(t, engineNames(), func(i int) []string { return ChildEnv(&engineMatrix[i].spawn) })
	checkGolden(t, environmentGoldenPath, got, engineNames())
}

// promptMatrix is every per-prompt state; its order is prompt.golden's line order.
var promptMatrix = []struct {
	name   string
	prompt Prompt
}{
	{"default style", Prompt{Tag: "t-0000000000000001"}},
	{"concise", Prompt{OutputStyle: "concise", Tag: "t-0000000000000002"}},
	{"step message", Prompt{StepMessage: "continue with the plan"}},
	{"labelled chat prompt", Prompt{Label: "Merging findings from a tangent", Tag: "t-0000000000000003"}},
	{"caller-sent chat prompt", Prompt{Caller: "grelot", Tag: "t-0000000000000004"}},
}

// TestPromptDoorDeclaresExactly pins the _meta.kiro payload session/prompt carries for every
// per-prompt state, one JSON object per line.
func TestPromptDoorDeclaresExactly(t *testing.T) {
	var out strings.Builder
	names := make([]string, len(promptMatrix))
	for i, tc := range promptMatrix {
		raw, err := json.Marshal(PromptMeta(&tc.prompt))
		if err != nil {
			t.Fatalf("%s: marshal: %v", tc.name, err)
		}
		out.Write(raw)
		out.WriteString("\n")
		names[i] = tc.name
	}
	checkGolden(t, promptGoldenPath, out.String(), names)
}

// steerMatrix is every per-steer state; its order is steer.golden's line order.
var steerMatrix = []struct {
	name  string
	steer Steer
}{
	{"unlabelled steer", Steer{Message: "also check the tests"}},
	{"label equal to the message", Steer{Message: "also check the tests", Label: "also check the tests"}},
	{"labelled steer", Steer{Message: "the rendered rule text", Label: "Rule: Weekly"}},
}

// TestSteerDoorDeclaresExactly pins the _meta.kiro payload _session/steer carries for every per-steer state, one JSON
// object per line.
func TestSteerDoorDeclaresExactly(t *testing.T) {
	var out strings.Builder
	names := make([]string, len(steerMatrix))
	for i, tc := range steerMatrix {
		raw, err := json.Marshal(SteerMeta(&tc.steer))
		if err != nil {
			t.Fatalf("%s: marshal: %v", tc.name, err)
		}
		out.Write(raw)
		out.WriteString("\n")
		names[i] = tc.name
	}
	checkGolden(t, steerGoldenPath, out.String(), names)
}

// TestKascapSteerDoor pins that a steer carries displayText only for a label KAS would store (one that differs from
// the message), and that the key is declared on the steer door.
func TestKascapSteerDoor(t *testing.T) {
	declared := false
	for i := range table {
		if table[i].door == doorSteer && table[i].key == "displayText" && table[i].send {
			declared = true
		}
	}
	if !declared {
		t.Fatal("displayText is not declared on the steer door")
	}
	for _, s := range []Steer{{Message: "m"}, {Message: "m", Label: "m"}} {
		if got := SteerMeta(&s); len(got) != 0 {
			t.Errorf("SteerMeta(%+v) = %v, want nothing", s, got)
		}
	}
	if got := SteerMeta(&Steer{Message: "m", Label: "Rule: Weekly"}); got["displayText"] != "Rule: Weekly" || len(got) != 1 {
		t.Errorf("SteerMeta(labelled) = %v, want only displayText", got)
	}
}

// TestInitialize_InactiveItemsRidesConfigurationState pins that the one engine declares both halves of u4's
// configuration view on every spawn: configurationState makes KAS push the view, inactiveItems adds the items another
// layer displaced or switched off. Neither is a session key.
func TestInitialize_InactiveItemsRidesConfigurationState(t *testing.T) {
	for _, tc := range engineMatrix {
		caps := Capabilities(&tc.spawn)
		for _, key := range []string{"configurationState", "inactiveItems"} {
			if got := caps[key]; got != true {
				t.Errorf("%s: Capabilities()[%q] = %#v, want true", tc.name, key, got)
			}
		}
	}
	for _, tc := range sessionMatrix {
		meta := SessionMeta(&tc.spawn)
		for _, key := range []string{"configurationState", "inactiveItems"} {
			if _, present := meta[key]; present {
				t.Errorf("%s: SessionMeta carries %s; KAS reads it at initialize only", tc.name, key)
			}
		}
	}
}

// TestSessionDoor_OverrideSessionIDOnlyWhenMinted pins that a minted id rides session/new's door and a load, which
// names its id itself, sends no override.
func TestSessionDoor_OverrideSessionIDOnlyWhenMinted(t *testing.T) {
	const id = "sess_00000000-0000-4000-8000-000000000000"
	if got := SessionMeta(&SessionSpawn{OverrideSessionID: id})["overrideSessionId"]; got != id {
		t.Errorf("SessionMeta(minted) overrideSessionId = %#v, want %q", got, id)
	}
	if got, present := SessionMeta(&SessionSpawn{})["overrideSessionId"]; present {
		t.Errorf("SessionMeta(load) carries overrideSessionId = %#v, want it absent", got)
	}
}

// TestSessionDoor_RequireExistingOnlyOnLoad pins that a load asks KAS to refuse a missing record with a bare true, and
// that session/new, which names no existing session, never carries the key.
func TestSessionDoor_RequireExistingOnlyOnLoad(t *testing.T) {
	if got := SessionMeta(&SessionSpawn{RequireExisting: true})["requireExisting"]; got != true {
		t.Errorf("SessionMeta(load) requireExisting = %#v, want true", got)
	}
	minted := &SessionSpawn{OverrideSessionID: "sess_00000000-0000-4000-8000-000000000000"}
	if got, present := SessionMeta(minted)["requireExisting"]; present {
		t.Errorf("SessionMeta(new) carries requireExisting = %#v, want it absent", got)
	}
}

// TestMemoryRow_WithheldOnlyForADeviceDoor pins the memory row's load-bearing facts: a spawn with MemoryFromDevice
// sends no memory key on session/new, so KAS's chooseSessionMemory reads the device rows, and on session/load states
// only a read_only device mode; the zero spawn sends mode disabled; and userMemoryOptIn and memory ride no other
// door, since KAS would read an initialize memory as explicit
// and skip the device read. Which doors set the flag is internal/agent's.
func TestMemoryRow_WithheldOnlyForADeviceDoor(t *testing.T) {
	settings, _ := SessionMeta(&SessionSpawn{})[settingsKey].(map[string]any)
	want := map[string]any{"mode": "disabled", "reflection": false}
	if got := settings["memory"]; !reflect.DeepEqual(got, want) {
		t.Errorf("SessionMeta(&SessionSpawn{}) memory = %#v, want %#v", got, want)
	}
	newID := "sess_00000000-0000-4000-8000-000000000000"
	for name, spawn := range map[string]*SessionSpawn{
		"new":             {MemoryFromDevice: true, OverrideSessionID: newID},
		"new off":         {MemoryFromDevice: true, OverrideSessionID: newID, DeviceMemoryMode: "disabled"},
		"load unread":     {MemoryFromDevice: true, RequireExisting: true},
		"load disabled":   {MemoryFromDevice: true, RequireExisting: true, DeviceMemoryMode: "disabled"},
		"load read_write": {MemoryFromDevice: true, RequireExisting: true, DeviceMemoryMode: "read_write"},
	} {
		s, _ := SessionMeta(spawn)[settingsKey].(map[string]any)
		if got, present := s["memory"]; present {
			t.Errorf("%s door with MemoryFromDevice: memory = %#v, want it absent", name, got)
		}
	}
	s, _ := SessionMeta(&SessionSpawn{MemoryFromDevice: true, RequireExisting: true, DeviceMemoryMode: "read_only"})[settingsKey].(map[string]any)
	if want := map[string]any{"mode": "read_only", "reflection": false}; !reflect.DeepEqual(s["memory"], want) {
		t.Errorf("load door with device mode read_only: memory = %#v, want %#v", s["memory"], want)
	}
	for _, tc := range sessionMatrix {
		s, _ := SessionMeta(&tc.spawn)[settingsKey].(map[string]any)
		if _, present := s["userMemoryOptIn"]; present {
			t.Errorf("session %s: userMemoryOptIn is sent; want it withheld on every door", tc.name)
		}
	}
	for _, tc := range engineMatrix {
		s, _ := Capabilities(&tc.spawn)[settingsKey].(map[string]any)
		if _, present := s["userMemoryOptIn"]; present {
			t.Errorf("engine %s: userMemoryOptIn is sent; want it withheld on every door", tc.name)
		}
		if _, present := s["memory"]; present {
			t.Errorf("engine %s: memory rides initialize; want the session door only", tc.name)
		}
	}
}

// classifierEnv is on every engine whatever the spawn: KAS reads it once per process, and it is inert
// without an evaluate rule.
const classifierEnv = "KIRO_TRUST_CLASSIFIER_MODE=enforce"

// TestChildEnv_PinsNoArmByDefault pins that a zero EngineSpawn writes no KIRO_FEATURE_* or KIRO_DISABLE_*
// variable beyond the model fallback pair, which its switch decides in both positions, and the session-jobs pin,
// so every other arm follows the experiment ramp unless a Settings control decides it.
func TestChildEnv_PinsNoArmByDefault(t *testing.T) {
	want := []string{
		"KIRO_FEATURE_MODEL_FALLBACK_AVAILABILITY_ENABLED=false",
		"KIRO_FEATURE_MODEL_FALLBACK_REFUSAL_ENABLED=false",
		universalBackgroundToolOff,
		classifierEnv,
	}
	if got := ChildEnv(&EngineSpawn{}); !reflect.DeepEqual(got, want) {
		t.Errorf("ChildEnv(&EngineSpawn{}) = %q, want %q", got, want)
	}
	for _, tc := range engineMatrix {
		for _, kv := range ChildEnv(&tc.spawn) {
			if strings.HasPrefix(kv, "KIRO_DISABLE_SESSION_TITLE_LLM=") {
				t.Errorf("%s: ChildEnv writes %q; the switch has no per-session seat on one engine", tc.name, kv)
			}
		}
	}
}

const universalBackgroundToolOff = "KIRO_FEATURE_UNIVERSAL_BACKGROUND_TOOL_ENABLED=false"

// TestSessionJobs_EnginePinnedOffAndSessionsFollowTheSetting pins session jobs at both of KAS's gates: the
// environment arm is off on every engine, so a ramp cannot reach the step sessions that never carry the setting, and
// the session setting, which KAS reads first, follows the Background jobs switch on both doors, off included.
func TestSessionJobs_EnginePinnedOffAndSessionsFollowTheSetting(t *testing.T) {
	spawns := map[string]*EngineSpawn{"zero": {}}
	for i := range engineMatrix {
		spawns[engineMatrix[i].name] = &engineMatrix[i].spawn
	}
	for name, spawn := range spawns {
		if got := ChildEnv(spawn); !slices.Contains(got, universalBackgroundToolOff) {
			t.Errorf("engine %s: ChildEnv = %q, want %q", name, got, universalBackgroundToolOff)
		}
	}
	if OwnsEnv(universalBackgroundToolOff) {
		t.Errorf("OwnsEnv(%q) = true; no setting decides the arm", universalBackgroundToolOff)
	}
	for _, on := range []bool{false, true} {
		for door, spawn := range map[string]SessionSpawn{
			"new":  {OverrideSessionID: "sess_00000000-0000-4000-8000-000000000000", BackgroundJobs: on, BackgroundJobsAutoMove: true},
			"load": {RequireExisting: true, BackgroundJobs: on, BackgroundJobsAutoMove: true},
		} {
			want := enabledIf(on)
			if on {
				want["autoMoveToBackground"] = true
			}
			settings, _ := SessionMeta(&spawn)[settingsKey].(map[string]any)
			if got := settings["universalBackgroundTool"]; !reflect.DeepEqual(got, want) {
				t.Errorf("%s door, BackgroundJobs %v: universalBackgroundTool = %#v, want %#v", door, on, got, want)
			}
		}
	}
}

// TestSessionJobs_AutoMoveRidesOnlyWithJobsOn pins autoMoveToBackground: stated in both positions while jobs are on,
// since KAS takes stated over persisted on load, and absent while they are off, where KAS never reads it.
func TestSessionJobs_AutoMoveRidesOnlyWithJobsOn(t *testing.T) {
	for _, c := range []struct {
		jobs, autoMove bool
		want           map[string]any
	}{
		{true, true, map[string]any{"enabled": true, "autoMoveToBackground": true}},
		{true, false, map[string]any{"enabled": true, "autoMoveToBackground": false}},
		{false, true, map[string]any{"enabled": false}},
		{false, false, map[string]any{"enabled": false}},
	} {
		for door, spawn := range map[string]SessionSpawn{
			"new":  {OverrideSessionID: "sess_00000000-0000-4000-8000-000000000000", BackgroundJobs: c.jobs, BackgroundJobsAutoMove: c.autoMove},
			"load": {RequireExisting: true, BackgroundJobs: c.jobs, BackgroundJobsAutoMove: c.autoMove},
		} {
			settings, _ := SessionMeta(&spawn)[settingsKey].(map[string]any)
			if got := settings["universalBackgroundTool"]; !reflect.DeepEqual(got, c.want) {
				t.Errorf("%s door, jobs %v, auto-move %v: universalBackgroundTool = %#v, want %#v",
					door, c.jobs, c.autoMove, got, c.want)
			}
		}
	}
}

// TestDefaultV2_SendsRoutingOnlyWhenOn pins vibeToDefaultV2Routing on both session doors: {enabled:true} while the
// setting is on, and absent while it is off, so AWS's ramp decides rather than a stated false.
func TestDefaultV2_SendsRoutingOnlyWhenOn(t *testing.T) {
	for _, on := range []bool{false, true} {
		for door, spawn := range map[string]SessionSpawn{
			"new":  {OverrideSessionID: "sess_00000000-0000-4000-8000-000000000000", DefaultV2: on},
			"load": {RequireExisting: true, DefaultV2: on},
		} {
			settings, _ := SessionMeta(&spawn)[settingsKey].(map[string]any)
			got, sent := settings["vibeToDefaultV2Routing"]
			switch {
			case on && !reflect.DeepEqual(got, enabledIf(true)):
				t.Errorf("%s door, on: vibeToDefaultV2Routing = %#v, want {enabled:true}", door, got)
			case !on && sent:
				t.Errorf("%s door, off: vibeToDefaultV2Routing = %#v, want absent", door, got)
			}
		}
	}
}

// TestChildEnv_TrustClassifierEnforce pins the classifier gate on every engine: withheld, a profile's
// approve-for-me preset and every evaluate rule are skipped with a warning.
func TestChildEnv_TrustClassifierEnforce(t *testing.T) {
	spawns := map[string]*EngineSpawn{"zero": {}}
	for i := range engineMatrix {
		spawns[engineMatrix[i].name] = &engineMatrix[i].spawn
	}
	for name, spawn := range spawns {
		got := ChildEnv(spawn)
		n := 0
		for _, kv := range got {
			if strings.HasPrefix(kv, "KIRO_TRUST_CLASSIFIER_MODE=") {
				n++
			}
		}
		if n != 1 || !strings.Contains(strings.Join(got, "\n"), classifierEnv) {
			t.Errorf("engine %s: ChildEnv = %q, want %q exactly once", name, got, classifierEnv)
		}
	}
	if OwnsEnv(classifierEnv) {
		t.Errorf("OwnsEnv(%q) = true; no setting decides the gate", classifierEnv)
	}
}

// TestChildEnv_AutoModelChoicesFollowTheirSwitches pins the two _CONFIG arms: unset withholds the
// variable so the experiment decides, and each explicit choice writes the JSON KAS parses.
func TestChildEnv_AutoModelChoicesFollowTheirSwitches(t *testing.T) {
	for _, tc := range []struct {
		choice string
		want   []string
	}{
		{"", []string{
			"KIRO_FEATURE_MODEL_FALLBACK_AVAILABILITY_ENABLED=true",
			"KIRO_FEATURE_MODEL_FALLBACK_REFUSAL_ENABLED=true",
			universalBackgroundToolOff,
			classifierEnv,
		}},
		{"on", []string{
			`KIRO_FEATURE_CASCADE_CONFIG={"cascadeClientNotificationEnabled":true,"cascadeEnabled":true}`,
			`KIRO_FEATURE_DYNAMIC_DELEGATION_CONFIG={"delegationEnabled":true}`,
			"KIRO_FEATURE_MODEL_FALLBACK_AVAILABILITY_ENABLED=true",
			"KIRO_FEATURE_MODEL_FALLBACK_REFUSAL_ENABLED=true",
			universalBackgroundToolOff,
			classifierEnv,
		}},
		{"off", []string{
			`KIRO_FEATURE_CASCADE_CONFIG={"cascadeEnabled":false}`,
			`KIRO_FEATURE_DYNAMIC_DELEGATION_CONFIG={"delegationEnabled":false}`,
			"KIRO_FEATURE_MODEL_FALLBACK_AVAILABILITY_ENABLED=true",
			"KIRO_FEATURE_MODEL_FALLBACK_REFUSAL_ENABLED=true",
			universalBackgroundToolOff,
			classifierEnv,
		}},
	} {
		got := ChildEnv(&EngineSpawn{AutoRouting: tc.choice, AutoDelegation: tc.choice, ModelFallback: true})
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ChildEnv(AutoRouting=AutoDelegation=%q) = %q, want %q", tc.choice, got, tc.want)
		}
	}
	if got := ChildEnv(&EngineSpawn{AutoRouting: "on", ModelFallback: true}); len(got) != 5 || got[0] != `KIRO_FEATURE_CASCADE_CONFIG={"cascadeClientNotificationEnabled":true,"cascadeEnabled":true}` {
		t.Errorf("ChildEnv(AutoRouting=on alone) = %q, want the cascade arm, the fallback pair, the session-jobs pin and the classifier gate", got)
	}
	for _, tc := range sessionMatrix {
		if settings, _ := SessionMeta(&tc.spawn)[settingsKey].(map[string]any); settings["cascade"] != nil {
			t.Errorf("%s: SessionMeta sends settings.cascade = %#v; the env arm carries the choice", tc.name, settings["cascade"])
		}
	}
}

// TestChildEnv_ModelFallbackWritesBothFlagsEitherWay pins that the switch decides both flags in
// both positions: kiro-cli 3.2.0 defaults them on, so an off that wrote nothing would leave fallback live.
func TestChildEnv_ModelFallbackWritesBothFlagsEitherWay(t *testing.T) {
	for _, tc := range []struct {
		want []string
		on   bool
	}{
		{on: false, want: []string{
			"KIRO_FEATURE_MODEL_FALLBACK_AVAILABILITY_ENABLED=false",
			"KIRO_FEATURE_MODEL_FALLBACK_REFUSAL_ENABLED=false",
			universalBackgroundToolOff,
			classifierEnv,
		}},
		{on: true, want: []string{
			"KIRO_FEATURE_MODEL_FALLBACK_AVAILABILITY_ENABLED=true",
			"KIRO_FEATURE_MODEL_FALLBACK_REFUSAL_ENABLED=true",
			universalBackgroundToolOff,
			classifierEnv,
		}},
	} {
		if got := ChildEnv(&EngineSpawn{ModelFallback: tc.on}); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ChildEnv(ModelFallback=%v) = %q, want %q", tc.on, got, tc.want)
		}
	}
}

// OwnsEnv claims the environment rows a Settings control decides, a withheld arm included, and
// leaves a row marotte never sends and every other name to the operator.
func TestOwnsEnv_ClaimsOnlyTheSettingOwnedRows(t *testing.T) {
	for _, tc := range []struct {
		kv   string
		want bool
	}{
		{kv: "KIRO_FEATURE_MODEL_FALLBACK_REFUSAL_ENABLED=true", want: true},
		{kv: "KIRO_FEATURE_MODEL_FALLBACK_AVAILABILITY_ENABLED=", want: true},
		{kv: `KIRO_FEATURE_CASCADE_CONFIG={"cascadeEnabled":true}`, want: true},
		{kv: `KIRO_FEATURE_DYNAMIC_DELEGATION_CONFIG={}`, want: true},
		{kv: "KIRO_DISABLE_SESSION_TITLE_LLM=true", want: false},
		{kv: "KIRO_FEATURE_VALIDATION_ENABLED=true", want: false},
		{kv: "KIRO_FEATURE_MODEL_FALLBACK_REFUSAL_ENABLED_X=true", want: false},
		{kv: "telemetryEnabled=true", want: false},
		{kv: "PATH=/usr/bin", want: false},
	} {
		if got := OwnsEnv(tc.kv); got != tc.want {
			t.Errorf("OwnsEnv(%q) = %v, want %v", tc.kv, got, tc.want)
		}
	}
}

// TestSessionDoor_WorkflowsFollowsTheSetting pins that the workflows row is
// value-gated on both states: a resumed chat drops its workflow tools only when
// false is SENT, because an absent key falls back to KAS's persisted value.
func TestSessionDoor_WorkflowsFollowsTheSetting(t *testing.T) {
	for _, on := range []bool{false, true} {
		settings, _ := SessionMeta(&SessionSpawn{Workflows: on})[settingsKey].(map[string]any)
		if got, want := settings["workflows"], enabledIf(on); !reflect.DeepEqual(got, want) {
			t.Errorf("SessionMeta(Workflows=%v) workflows = %#v, want %#v", on, got, want)
		}
	}
	for _, tc := range engineMatrix {
		connection, _ := Capabilities(&tc.spawn)[settingsKey].(map[string]any)
		if _, present := connection["workflows"]; present {
			t.Errorf("%s: Capabilities carries workflows; KAS reads it on the session door only", tc.name)
		}
	}
}

// TestSessionDoor_WithholdsSteeringSupervisor pins that no session carries
// steeringSupervisor, so kiro-cli resolves it from the AB_STEERING_SUPERVISOR
// experiment (or a resumed chat's persisted record), as it does for its own TUI.
func TestSessionDoor_WithholdsSteeringSupervisor(t *testing.T) {
	for _, tc := range sessionMatrix {
		settings, _ := SessionMeta(&tc.spawn)[settingsKey].(map[string]any)
		if got, present := settings["steeringSupervisor"]; present {
			t.Errorf("%s: SessionMeta carries steeringSupervisor = %#v; it is withheld so kiro-cli's value applies", tc.name, got)
		}
	}
	for _, tc := range engineMatrix {
		connection, _ := Capabilities(&tc.spawn)[settingsKey].(map[string]any)
		if _, present := connection["steeringSupervisor"]; present {
			t.Errorf("%s: Capabilities carries steeringSupervisor", tc.name)
		}
	}
}

// TestSessionDoor_SessionToolsFollowTheSettings pins settings.sessionTools.messaging, .awareness and .local in every
// state, the shape KAS's session-tools reader takes (`keys:["sessionTools"]`, then `.<switch>.enabled` as a boolean):
// on load a stated false clears the persisted sessionMessagingEnabled, sessionAwarenessEnabled or
// localSessionsEnabled, so off is sent too. cloud is false in every state, which clears a persisted
// cloudSessionsEnabled whatever layer set it.
func TestSessionDoor_SessionToolsFollowTheSettings(t *testing.T) {
	for _, messaging := range []bool{false, true} {
		for _, awareness := range []bool{false, true} {
			for _, local := range []bool{false, true} {
				spawn := SessionSpawn{Messaging: messaging, Awareness: awareness, LocalSessions: local}
				settings, _ := SessionMeta(&spawn)[settingsKey].(map[string]any)
				want := map[string]any{
					"messaging": map[string]any{"enabled": messaging},
					"awareness": map[string]any{"enabled": awareness},
					"cloud":     map[string]any{"enabled": false},
					"local":     map[string]any{"enabled": local},
				}
				if got := settings["sessionTools"]; !reflect.DeepEqual(got, want) {
					t.Errorf("SessionMeta(Messaging=%v, Awareness=%v, LocalSessions=%v) sessionTools = %#v, want %#v",
						messaging, awareness, local, got, want)
				}
			}
		}
	}
	for _, tc := range engineMatrix {
		connection, _ := Capabilities(&tc.spawn)[settingsKey].(map[string]any)
		if _, present := connection["sessionTools"]; present {
			t.Errorf("%s: Capabilities carries sessionTools; KAS reads it on session/new and session/load only", tc.name)
		}
	}
}

// TestSessionDoor_CreatorEffortRidesWorkflowsWhenStated pins settings.workflows.creatorEffort: stated only with
// workflows on and an effort chosen, since KAS reads a workflows object without the member as no effort.
func TestSessionDoor_CreatorEffortRidesWorkflowsWhenStated(t *testing.T) {
	for _, tc := range []struct {
		name  string
		spawn SessionSpawn
		want  map[string]any
	}{
		{"unset", SessionSpawn{Workflows: true}, map[string]any{"enabled": true}},
		{"stated", SessionSpawn{Workflows: true, WorkflowCreatorEffort: "xhigh"}, map[string]any{"enabled": true, "creatorEffort": "xhigh"}},
		{"workflows off", SessionSpawn{WorkflowCreatorEffort: "xhigh"}, map[string]any{"enabled": false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings, _ := SessionMeta(&tc.spawn)[settingsKey].(map[string]any)
			if got := settings["workflows"]; !reflect.DeepEqual(got, tc.want) {
				t.Errorf("workflows = %#v, want %#v", got, tc.want)
			}
		})
	}
}

// TestSessionDoor_CodeReviewLaunchRidesCodeReviewWhenOn pins settings.codeReview.launch: KAS reads it from the
// session request alone (clientCodeReviewLaunch), so it rides only the session doors and only with the switch on.
func TestSessionDoor_CodeReviewLaunchRidesCodeReviewWhenOn(t *testing.T) {
	for _, tc := range []struct {
		name  string
		spawn SessionSpawn
		want  map[string]any
	}{
		{"stated", SessionSpawn{CodeReview: true, CodeReviewLaunch: "autofix"}, map[string]any{"enabled": true, "launch": "autofix"}},
		{"unset", SessionSpawn{CodeReview: true}, map[string]any{"enabled": true}},
		{"code review off", SessionSpawn{CodeReviewLaunch: "autofix"}, map[string]any{"enabled": false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings, _ := SessionMeta(&tc.spawn)[settingsKey].(map[string]any)
			if got := settings["codeReview"]; !reflect.DeepEqual(got, tc.want) {
				t.Errorf("codeReview = %#v, want %#v", got, tc.want)
			}
		})
	}
	engine, _ := Capabilities(&EngineSpawn{CodeReview: true})[settingsKey].(map[string]any)
	if got := engine["codeReview"]; !reflect.DeepEqual(got, map[string]any{"enabled": true}) {
		t.Errorf("initialize codeReview = %#v, want {enabled: true} with no launch", got)
	}
}

// TestInitialize_CloudFormationChoiceDrivesMonitorAndEnforce pins the CloudFormation check's four choices on the
// initialize settings: enforce turns both keys on, and every other choice withholds infraSafetyEnforce, which KAS
// reads as off, so the value stays kiro-cli's.
func TestInitialize_CloudFormationChoiceDrivesMonitorAndEnforce(t *testing.T) {
	on, off := map[string]any{"enabled": true}, map[string]any{"enabled": false}
	for _, tc := range []struct {
		choice           string
		monitor, enforce any
	}{
		{"", nil, nil},
		{"on", on, nil},
		{"off", off, nil},
		{"enforce", on, on},
	} {
		t.Run("choice "+cmp.Or(tc.choice, "unset"), func(t *testing.T) {
			settings, _ := Capabilities(&EngineSpawn{InfraSafety: tc.choice})[settingsKey].(map[string]any)
			for key, want := range map[string]any{"infraSafetyMonitor": tc.monitor, "infraSafetyEnforce": tc.enforce} {
				got, present := settings[key]
				if want == nil && present {
					t.Errorf("%s = %#v, want the key withheld", key, got)
				}
				if want != nil && !reflect.DeepEqual(got, want) {
					t.Errorf("%s = %#v, want %#v", key, got, want)
				}
			}
		})
	}
}

// TestInitialize_KnowledgeTuningMembers pins settings.knowledge's index members under KAS's names: each stated
// member rides beside enabled whatever its value, an overlap of 0 included, and an unset member is withheld.
func TestInitialize_KnowledgeTuningMembers(t *testing.T) {
	settings, _ := Capabilities(&EngineSpawn{Knowledge: true})[settingsKey].(map[string]any)
	if got, want := settings["knowledge"], map[string]any{"enabled": true}; !reflect.DeepEqual(got, want) {
		t.Errorf("unset tuning: knowledge = %#v, want %#v", got, want)
	}
	settings, _ = Capabilities(&EngineSpawn{KnowledgeTuning: marotte.KnowledgeTuning{
		IndexType: "best", IncludePatterns: []string{"**/*.md"}, ExcludePatterns: []string{"a/**", "b/**"},
		MaxFiles: 9, Chunking: marotte.KnowledgeChunking{Size: 64},
	}})[settingsKey].(map[string]any)
	want := map[string]any{
		"enabled": false, "indexType": "best", "includePatterns": []string{"**/*.md"},
		"excludePatterns": []string{"a/**", "b/**"}, "maxFiles": 9, "chunkSize": 64, "chunkOverlap": 0,
	}
	if got := settings["knowledge"]; !reflect.DeepEqual(got, want) {
		t.Errorf("knowledge = %#v, want %#v", got, want)
	}
}

// TestInitialize_DeliveryLimitOnlyWhenSet pins settings.sendMessage.deliveryLimit on initialize: withheld at zero,
// where kiro-cli's own default applies, and never on a session door, which KAS does not read it from.
func TestInitialize_DeliveryLimitOnlyWhenSet(t *testing.T) {
	settings, _ := Capabilities(&EngineSpawn{})[settingsKey].(map[string]any)
	if got, present := settings["sendMessage"]; present {
		t.Errorf("an unset limit sent sendMessage = %#v", got)
	}
	settings, _ = Capabilities(&EngineSpawn{MessageDeliveryLimit: 7})[settingsKey].(map[string]any)
	if got, want := settings["sendMessage"], map[string]any{"deliveryLimit": 7}; !reflect.DeepEqual(got, want) {
		t.Errorf("sendMessage = %#v, want %#v", got, want)
	}
	for _, tc := range sessionMatrix {
		session, _ := SessionMeta(&tc.spawn)[settingsKey].(map[string]any)
		if _, present := session["sendMessage"]; present {
			t.Errorf("%s: SessionMeta carries sendMessage", tc.name)
		}
	}
}

// TestSessionDoor_BackgroundExecutionAndShellTypeAreUngated pins the two rows
// every session carries whatever the spawn: the control_process class as an
// {enabled} object (a bare true resolves undefined) and the shell type.
func TestSessionDoor_BackgroundExecutionAndShellTypeAreUngated(t *testing.T) {
	for _, tc := range sessionMatrix {
		meta := SessionMeta(&tc.spawn)
		settings, _ := meta[settingsKey].(map[string]any)
		if got, want := settings["backgroundExecution"], enabled(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: backgroundExecution = %#v, want %#v", tc.name, got, want)
		}
		if got := meta["shellType"]; got != "bash" {
			t.Errorf("%s: shellType = %#v, want \"bash\"", tc.name, got)
		}
	}
	if _, present := Capabilities(&EngineSpawn{})["backgroundProcesses"]; !present {
		t.Error("backgroundProcesses left initialize; it is the fallback for sessions resolving backgroundExecution false")
	}
}

// TestDisableAutoCompaction_ValueGatedOnSessionDoorOnly pins the three door facts
// the compaction policy depends on: false is sent (absence would keep a
// persisted true), true is sent as an object (a bare true resolves undefined),
// and the key never reaches initialize, where step sessions would inherit it.
func TestDisableAutoCompaction_ValueGatedOnSessionDoorOnly(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		settings, _ := SessionMeta(&SessionSpawn{DisableAutoCompaction: disabled})[settingsKey].(map[string]any)
		if got, want := settings["disableAutoCompaction"], enabledIf(disabled); !reflect.DeepEqual(got, want) {
			t.Errorf("SessionMeta(DisableAutoCompaction=%v) disableAutoCompaction = %#v, want %#v", disabled, got, want)
		}
	}
	for _, tc := range engineMatrix {
		connection, _ := Capabilities(&tc.spawn)[settingsKey].(map[string]any)
		if _, present := connection["disableAutoCompaction"]; present {
			t.Errorf("%s: Capabilities carries disableAutoCompaction; want it on the session door only", tc.name)
		}
	}
}

// TestCompactionThreshold_SentWithEnabledOnTheSessionDoor pins the threshold's shape: KAS ignores
// autoCompactionThreshold unless the same object says enabled true (resolveSessionAutoCompactionThreshold), so the
// pair rides together; zero withholds the key, and initialize never carries it (kiro-cli acp applies no global one).
func TestCompactionThreshold_SentWithEnabledOnTheSessionDoor(t *testing.T) {
	settings, _ := SessionMeta(&SessionSpawn{AutoCompactionThreshold: 65})[settingsKey].(map[string]any)
	want := map[string]any{"enabled": true, "autoCompactionThreshold": 65}
	if got := settings["compaction"]; !reflect.DeepEqual(got, want) {
		t.Errorf("SessionMeta(AutoCompactionThreshold=65) compaction = %#v, want %#v", got, want)
	}
	settings, _ = SessionMeta(&SessionSpawn{})[settingsKey].(map[string]any)
	if got, present := settings["compaction"]; present {
		t.Errorf("SessionMeta with no threshold carries compaction %#v; want it withheld", got)
	}
	for _, tc := range engineMatrix {
		connection, _ := Capabilities(&tc.spawn)[settingsKey].(map[string]any)
		if _, present := connection["compaction"]; present {
			t.Errorf("%s: Capabilities carries compaction; want it withheld", tc.name)
		}
	}
}

// promptProfilingKeys are the session/prompt _meta.kiro keys KAS reads as a turn's profiling, the same three
// automaticTurnProfiling declares for the turns KAS starts on its own.
var promptProfilingKeys = []string{"ttft", "perf", "contextBreakdown"}

// TestAutomaticTurnProfiling_MatchesAChatPrompt pins that a turn KAS starts on its own asks for what a typed chat
// prompt asks for, so a change to one door's profiling cannot leave the other behind.
func TestAutomaticTurnProfiling_MatchesAChatPrompt(t *testing.T) {
	declared, ok := SessionMeta(&SessionSpawn{ProfileAgentTurns: true})["automaticTurnProfiling"].(map[string]any)
	if !ok {
		t.Fatal("a chat session's door carries no automaticTurnProfiling object")
	}
	prompt := PromptMeta(&Prompt{})
	want := map[string]any{}
	for _, k := range promptProfilingKeys {
		if v, ok := prompt[k]; ok {
			want[k] = v
		}
	}
	if !reflect.DeepEqual(declared, want) {
		t.Errorf("automaticTurnProfiling = %v, want a chat prompt's profiling %v", declared, want)
	}
	if got, ok := SessionMeta(&SessionSpawn{})["automaticTurnProfiling"]; ok {
		t.Errorf("a session that is not a chat's declared automaticTurnProfiling = %v, want none", got)
	}
}

// TestInitialize_ContentCollectionAlwaysSent pins that initialize states both members in every combination, as the
// object KAS reads, and that no session door carries it: KAS holds it per process.
func TestInitialize_ContentCollectionAlwaysSent(t *testing.T) {
	for _, c := range []marotte.ContentCollection{{}, {Enabled: true}, {OptIn: true}, {Enabled: true, OptIn: true}} {
		settings, ok := Capabilities(&EngineSpawn{ContentCollection: c})[settingsKey].(map[string]any)
		if !ok {
			t.Fatalf("Capabilities(ContentCollection: %+v) carries no settings object", c)
		}
		cc, ok := settings["contentCollection"].(map[string]any)
		if !ok || cc["enabled"] != c.Enabled || cc["isContentCollectionOptIn"] != c.OptIn || len(cc) != 2 {
			t.Errorf("Capabilities(ContentCollection: %+v) settings.contentCollection = %#v, want {enabled: %v, isContentCollectionOptIn: %v}",
				c, settings["contentCollection"], c.Enabled, c.OptIn)
		}
	}
	for _, tc := range sessionMatrix {
		if settings, ok := SessionMeta(&tc.spawn)[settingsKey].(map[string]any); ok {
			if _, present := settings["contentCollection"]; present {
				t.Errorf("%s: SessionMeta carries settings.contentCollection; KAS takes it at initialize", tc.name)
			}
		}
	}
}

// TestInitialize_DeclaresSharedModelPicker pins the declaration that keeps KAS's Model select the account's full
// served set: undeclared, its model_picker experiment drops models hidden elsewhere, and ModelServed and
// dropUnservedModel would refuse or clear a model the account runs.
func TestInitialize_DeclaresSharedModelPicker(t *testing.T) {
	for _, tc := range engineMatrix {
		if got := Capabilities(&tc.spawn)["sharedModelPicker"]; got != true {
			t.Errorf("%s: Capabilities()[sharedModelPicker] = %#v, want true", tc.name, got)
		}
	}
	for _, tc := range sessionMatrix {
		if _, present := SessionMeta(&tc.spawn)["sharedModelPicker"]; present {
			t.Errorf("%s: SessionMeta carries sharedModelPicker; KAS reads it at initialize only", tc.name)
		}
	}
}

// TestTable_CodeReviewRowsFollowTheSetting pins codeReview as one gate on two doors: both always carry the setting's
// boolean, since KAS lets a connection false win and the reviews list reads the connection value alone.
func TestTable_CodeReviewRowsFollowTheSetting(t *testing.T) {
	for _, on := range []bool{false, true} {
		engine, _ := Capabilities(&EngineSpawn{CodeReview: on})[settingsKey].(map[string]any)
		if got := engine["codeReview"]; !reflect.DeepEqual(got, enabledIf(on)) {
			t.Errorf("initialize, CodeReview %v: codeReview = %#v, want %#v", on, got, enabledIf(on))
		}
		for door, spawn := range map[string]SessionSpawn{
			"new":  {OverrideSessionID: "sess_00000000-0000-4000-8000-000000000000", CodeReview: on},
			"load": {RequireExisting: true, CodeReview: on},
		} {
			settings, _ := SessionMeta(&spawn)[settingsKey].(map[string]any)
			if got := settings["codeReview"]; !reflect.DeepEqual(got, enabledIf(on)) {
				t.Errorf("%s door, CodeReview %v: codeReview = %#v, want %#v", door, on, got, enabledIf(on))
			}
		}
	}
}

// TestInitialize_DeclaresSubagentSessions pins the declaration kiro-cli's own client makes for every user from
// 3.9.0: with background jobs on, KAS opens each top-level sub-agent as its own child session.
func TestInitialize_DeclaresSubagentSessions(t *testing.T) {
	for _, tc := range engineMatrix {
		if got := Capabilities(&tc.spawn)["subagentSessions"]; got != true {
			t.Errorf("%s: Capabilities()[subagentSessions] = %#v, want true", tc.name, got)
		}
	}
}

// The engine spawn drops every OwnsEnv name it inherits; the identity mapping ssh needs is no setting's.
func TestOwnsEnv_LeavesTheIdentityMapping(t *testing.T) {
	for _, kv := range []string{"LD_PRELOAD=/opt/marotte/libnss_wrapper.so", "NSS_WRAPPER_PASSWD=/h/passwd", "NSS_WRAPPER_GROUP=/h/group"} {
		if OwnsEnv(kv) {
			t.Errorf("OwnsEnv(%q) = true, want the inherited mapping kept", kv)
		}
	}
	for _, kv := range ChildEnv(&EngineSpawn{}) {
		name, _, _ := strings.Cut(kv, "=")
		if name == "LD_PRELOAD" || strings.HasPrefix(name, "NSS_WRAPPER_") {
			t.Errorf("ChildEnv sets %q, which would replace the inherited mapping", kv)
		}
	}
}
