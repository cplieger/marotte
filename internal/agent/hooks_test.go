package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

func TestHookIDRoundTrip(t *testing.T) {
	t.Parallel()
	// The base64url handle must survive the '/' and '#' of a KAS id.
	cases := []string{
		"/workspace/.kiro/hooks/greet.json#hook-0",
		"/a b/c.json#hook-12",
		"simple",
	}
	for _, kasID := range cases {
		enc := encodeHookID(kasID)
		if strings.ContainsAny(enc, "/#? ") {
			t.Errorf("encoded id %q is not path-safe", enc)
		}
		got, err := decodeHookID(enc)
		if err != nil {
			t.Fatalf("decode(%q): %v", enc, err)
		}
		if got != kasID {
			t.Errorf("round-trip: got %q want %q", got, kasID)
		}
	}
}

func TestDecodeHookIDInvalid(t *testing.T) {
	t.Parallel()
	if _, err := decodeHookID("not base64!!"); err == nil {
		t.Error("expected error decoding invalid base64url")
	}
}

func TestParseHookResult(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		raw     string
		success bool
		code    string
	}{
		{"success", `{"success":true}`, true, ""},
		{"failure", `{"success":false,"code":"hook_not_found","error":"nope"}`, false, "hook_not_found"},
		{"empty", ``, false, ""},
		{"garbage", `not json`, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := parseHookResult(json.RawMessage(tt.raw))
			if res.Success != tt.success {
				t.Errorf("Success: got %v want %v", res.Success, tt.success)
			}
			if res.Code != tt.code {
				t.Errorf("Code: got %q want %q", res.Code, tt.code)
			}
		})
	}
}

func TestHookScopeAndPath(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("home dir: %v", err)
	}
	h := &Settings{lifecycle: &lifetime{workDir: work}}
	tests := []struct {
		name      string
		abs       string
		wantScope string
		wantPath  string
	}{
		{"under workdir", filepath.Join(work, ".kiro", "hooks", "g.json"), hookScopeWorkspace, ".kiro/hooks/g.json"},
		{"empty", "", hookScopeWorkspace, ""},
		// A directory name beginning with two dots is not a traversal.
		{"dotdot-prefixed dir under workdir", filepath.Join(work, "..drafts", "g.kiro.hook"), hookScopeWorkspace, "..drafts/g.kiro.hook"},
		// kiro-cli 2.13 global hooks: global scope with a ~-display path.
		{"global under home", filepath.Join(home, ".kiro", "hooks", "g.json"), hookScopeGlobal, "~/.kiro/hooks/g.json"},
		{"outside both", "/etc/passwd", hookScopeGlobal, "/etc/passwd"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scope, path := h.hookScopeAndPath(tt.abs)
			if scope != tt.wantScope || path != tt.wantPath {
				t.Errorf("hookScopeAndPath(%q): got (%q, %q) want (%q, %q)",
					tt.abs, scope, path, tt.wantScope, tt.wantPath)
			}
		})
	}
}

func TestHookScopeRankOrdersWorkspaceFirst(t *testing.T) {
	t.Parallel()
	if hookScopeRank(hookScopeWorkspace) >= hookScopeRank(hookScopeGlobal) {
		t.Error("workspace hooks must sort before global hooks")
	}
}

func TestToHookInfo(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	h := &Settings{lifecycle: &lifetime{workDir: work}}
	fp := filepath.Join(work, ".kiro", "hooks", "greet.json")

	// No timeout: KAS's list projection emits {type, command} only.
	cmd := h.toHookInfo(&kasHook{
		ID:     fp + "#hook-0",
		Name:   "greet",
		Action: kasHookAction{Type: actionRunCommand, Command: "echo hi"},
		Meta:   kasHookMeta{Trigger: "Manual", Matcher: ".*", FilePath: fp, Enabled: true},
	})
	if cmd.ActionType != actionRunCommand || cmd.Command != "echo hi" {
		t.Errorf("runCommand flatten wrong: %+v", cmd)
	}
	if cmd.Prompt != "" {
		t.Errorf("runCommand should not carry a prompt: %q", cmd.Prompt)
	}
	if cmd.Trigger != "Manual" || cmd.Matcher != ".*" || !cmd.Enabled {
		t.Errorf("meta flatten wrong: %+v", cmd)
	}
	// A Manual hook with a matcher is ineffective; hand-written files make the read surface report it.
	if cmd.MatcherWarning != "ineffective" {
		t.Errorf("a Manual hook with a matcher should be badged ineffective; got %q", cmd.MatcherWarning)
	}
	if cmd.FilePath != ".kiro/hooks/greet.json" {
		t.Errorf("file path not workspace-relative: %q", cmd.FilePath)
	}
	if cmd.Scope != hookScopeWorkspace {
		t.Errorf("workspace hook scope: got %q", cmd.Scope)
	}
	if decoded, _ := decodeHookID(cmd.ID); decoded != fp+"#hook-0" {
		t.Errorf("id not the encoded KAS id: decoded %q", decoded)
	}

	// A kiro-cli 2.13 global hook: global scope plus ~-display path.
	if home, err := os.UserHomeDir(); err == nil {
		gfp := filepath.Join(home, ".kiro", "hooks", "global.json")
		global := h.toHookInfo(&kasHook{
			ID:     gfp + "#hook-0",
			Name:   "global",
			Action: kasHookAction{Type: actionRunCommand, Command: "true"},
			Meta:   kasHookMeta{Trigger: "SessionStart", FilePath: gfp, Enabled: true},
		})
		if global.Scope != hookScopeGlobal {
			t.Errorf("global hook scope: got %q", global.Scope)
		}
		if global.FilePath != "~/.kiro/hooks/global.json" {
			t.Errorf("global hook display path: got %q", global.FilePath)
		}
	}

	agent := h.toHookInfo(&kasHook{
		ID:     fp + "#hook-1",
		Name:   "ask",
		Action: kasHookAction{Type: actionAskAgent, Prompt: "do it"},
		Meta:   kasHookMeta{Trigger: "Manual", Enabled: false, DisabledReason: "untrusted-workspace"},
	})
	if agent.ActionType != actionAskAgent || agent.Prompt != "do it" || agent.Command != "" {
		t.Errorf("askAgent flatten wrong: %+v", agent)
	}
	if agent.Enabled || agent.DisabledReason != "untrusted-workspace" {
		t.Errorf("askAgent meta wrong: %+v", agent)
	}
}

// TestToHookInfo_MatcherWarning pins the badge: a tool trigger without matcher runs on every tool
// call, which upstream only logs. Computed server-side so the table exists once.
func TestToHookInfo_MatcherWarning(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	h := &Settings{lifecycle: &lifetime{workDir: work}}
	fp := filepath.Join(work, ".kiro", "hooks", "h.json")

	info := func(trigger, matcher string) hookInfo {
		return h.toHookInfo(&kasHook{
			ID:     fp + "#hook-0",
			Name:   "h",
			Action: kasHookAction{Type: actionRunCommand, Command: "true"},
			Meta:   kasHookMeta{Trigger: trigger, Matcher: matcher, FilePath: fp, Enabled: true},
		})
	}

	for _, tc := range []struct {
		name    string
		trigger string
		matcher string
		want    string
	}{
		{"pre tool use with no matcher is badged", "PreToolUse", "", "missing_tool_matcher"},
		{"post tool use with no matcher is badged", "PostToolUse", "", "missing_tool_matcher"},
		{"a tool matcher clears it", "PreToolUse", "fsWrite", ""},
		{"a matcher on a none-subject trigger is badged", "SessionStart", `\.go$`, "ineffective"},
		{"an alias spelling is badged too", "userTriggered", "x", "ineffective"},
		// A path matcher is effective, and a path trigger without one means every file.
		{"file save with a matcher is silent", "PostFileSave", `\.go$`, ""},
		{"file save with no matcher is silent", "PostFileSave", "", ""},
		{"session start with no matcher is silent", "SessionStart", "", ""},
		// An unknown trigger produces no matcher diagnostic.
		{"an unknown trigger is silent", "SomeFutureTrigger", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := info(tc.trigger, tc.matcher).MatcherWarning; got != tc.want {
				t.Errorf("MatcherWarning for trigger %q matcher %q = %q, want %q",
					tc.trigger, tc.matcher, got, tc.want)
			}
		})
	}
}

// TestHookSetEnabled_AStalledEngineAnswersStillApplying pins that a toggle the engine has not answered within the
// browser's budget is reported as still applying, never as failed, and that the late answer refreshes the list.
func TestHookSetEnabled_AStalledEngineAnswersStillApplying(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(withAnswerBudget(50 * time.Millisecond))
	t.Cleanup(func() { shutdownHub(t, h) })
	br.setCallResult(methodKiroHooksSetEnabled, json.RawMessage(`{"success":true}`))
	release := holdCall(t, br, methodKiroHooksSetEnabled)
	before := len(eventsOfType(h, marotte.EventHooksChanged))

	id := encodeHookID("/w/.kiro/hooks/lint.json")
	req := httptest.NewRequest(http.MethodPost, "/api/hooks/"+id+"/enabled", strings.NewReader(`{"enabled":false}`))
	req.SetPathValue("id", id)
	rec := answeredWithin(t, func(w http.ResponseWriter) { h.config.handleHookSetEnabled(w, req) })

	assertStillApplying(t, rec)
	if got := len(eventsOfType(h, marotte.EventHooksChanged)); got != before {
		t.Errorf("hooks_changed events = %d before the engine answered, want %d", got, before)
	}
	release()
	awaitEventCount(t, h, marotte.EventHooksChanged, before+1)
}

// The index KAS's id carries is what a docs row joins on beside the file.
func TestHookIndexOf(t *testing.T) {
	t.Parallel()
	for id, want := range map[string]int{
		"/workspace/.kiro/hooks/a.json#hook-0":  0,
		"/workspace/.kiro/hooks/a.json#hook-12": 12,
		"kiro_default#hook-1":                   1,
		"/workspace/.kiro/hooks/a.json#hook-x":  -1,
		"/workspace/.kiro/hooks/a.json#hook-":   -1,
		"/workspace/.kiro/hooks/a.json#hook--1": -1,
		"no-index":                              -1,
	} {
		if got := hookIndexOf(id); got != want {
			t.Errorf("hookIndexOf(%q) = %d, want %d", id, got, want)
		}
	}
}

// The scan name is the one the docs row shows: defused, or the file's stem for an unnamed hook.
func TestToHookInfo_CarriesTheScanName(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	h := &Settings{lifecycle: &lifetime{workDir: work}}
	fp := filepath.Join(work, ".kiro", "hooks", "greet.json")
	for name, want := range map[string]string{"Run\tchecks": "Run checks", "": "greet"} {
		got := h.toHookInfo(&kasHook{ID: fp + "#hook-0", Name: name, Meta: kasHookMeta{FilePath: fp}})
		if got.ScanName != want {
			t.Errorf("name %q: ScanName = %q, want %q", name, got.ScanName, want)
		}
	}
}
