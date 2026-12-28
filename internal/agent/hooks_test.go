package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/steering"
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
	work := t.TempDir()
	file, entry := writeHookFile(t, work, "lint.json", hookDocOne)
	h, _, br := newTestHubIn(t, work, withAnswerBudget(50*time.Millisecond))
	t.Cleanup(func() { shutdownHub(t, h) })
	br.setCallResult(methodKiroHooksSetEnabled, json.RawMessage(`{"success":true}`))
	release := holdCall(t, br, methodKiroHooksSetEnabled)
	before := len(eventsOfType(h, marotte.EventHooksChanged))

	id := encodeHookID(file + "#hook-0")
	req := httptest.NewRequest(http.MethodPost, "/api/hooks/"+id+"/enabled",
		strings.NewReader(`{"enabled":false,"entry":`+strconv.Quote(entry)+`}`))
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

const hookDocOne = `{"version":"v1","hooks":[{"name":"greet","trigger":"Manual","action":{"type":"command","command":"echo one"}}]}`

// writeHookFile writes doc as work/.kiro/hooks/name and answers its path and entry 0's identity.
func writeHookFile(t *testing.T, work, name, doc string) (file, entry0 string) {
	t.Helper()
	dir := filepath.Join(work, ".kiro", "hooks")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	file = filepath.Join(dir, name)
	if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return file, steering.HookDefinitions([]byte(doc))[0].ID
}

// postToggle posts a toggle for entry index of file, claiming entry, and answers the recorder.
func postToggle(t *testing.T, h *Runtime, file string, index int, entry string) *httptest.ResponseRecorder {
	t.Helper()
	id := encodeHookID(fmt.Sprintf("%s#hook-%d", file, index))
	req := httptest.NewRequest(http.MethodPost, "/api/hooks/"+id+"/enabled",
		strings.NewReader(`{"enabled":false,"entry":`+strconv.Quote(entry)+`}`))
	req.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	h.config.handleHookSetEnabled(rec, req)
	return rec
}

// A toggle writes only the entry the page showed: a file changed since, a missing claim, or an id
// naming no hook file never reaches KAS.
func TestHookSetEnabled_WritesOnlyTheEntryThePageShowed(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	file, shown := writeHookFile(t, work, "greet.json", hookDocOne)
	h, _, br := newTestHubIn(t, work)
	t.Cleanup(func() { shutdownHub(t, h) })
	kasWritesTheFlag(t, br, func([]byte) {})

	// Another definition now sits at index 0 (a timeout differs, which KAS's list leaves out).
	if err := os.WriteFile(file, []byte(strings.Replace(hookDocOne, `"trigger"`, `"timeout":60,"trigger"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, claim := range map[string]string{"changed": shown, "missing": ""} {
		if rec := postToggle(t, h, file, 0, claim); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), codeHookChanged) {
			t.Errorf("%s claim: %d %s, want 409 %s", name, rec.Code, rec.Body.String(), codeHookChanged)
		}
	}
	if n := br.callCount(methodKiroHooksSetEnabled); n != 0 {
		t.Errorf("KAS setEnabled called %d times, want 0", n)
	}
	_, current := writeHookFile(t, work, "greet.json", hookDocOne)
	if rec := postToggle(t, h, file, 0, current); rec.Code != http.StatusOK {
		t.Errorf("current claim: %d %s, want 200", rec.Code, rec.Body.String())
	}
	outside := filepath.Join(t.TempDir(), "x.json")
	if err := os.WriteFile(outside, []byte(hookDocOne), 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := postToggle(t, h, outside, 0, current); rec.Code != http.StatusConflict {
		t.Errorf("file outside the hook folders: %d, want 409", rec.Code)
	}
}

// Both reads name an entry the same way: /api/hooks reads each listed hook's file for its identity.
func TestHandleHooksList_CarriesEachEntrysIdentityFromItsFile(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	file, want := writeHookFile(t, work, "greet.json", hookDocOne)
	h, _, br := newTestHubIn(t, work)
	t.Cleanup(func() { shutdownHub(t, h) })
	br.setCallResult(methodKiroHooksList, json.RawMessage(`{"hooks":[{"id":`+strconv.Quote(file+"#hook-0")+
		`,"name":"greet","action":{"type":"runCommand","command":"echo one"},"_meta":{"trigger":"Manual","filePath":`+strconv.Quote(file)+`,"enabled":true}}]}`))
	rec := httptest.NewRecorder()
	h.config.handleHooksList(rec, httptest.NewRequest(http.MethodGet, "/api/hooks", nil))
	var body hooksListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Hooks) != 1 {
		t.Fatalf("GET /api/hooks = %d %s", rec.Code, rec.Body.String())
	}
	if body.Hooks[0].Entry != want {
		t.Errorf("entry = %q, want %q", body.Hooks[0].Entry, want)
	}
}

// The list shows each hook as its file holds it, from the read its identity comes from: when KAS's
// listing at that place is another entry, the row shows the file's and offers no toggle.
func TestHandleHooksList_ShowsTheFileEntryAndWithholdsAMismatchedToggle(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	file, want := writeHookFile(t, work, "greet.json", hookDocOne)
	h, _, br := newTestHubIn(t, work)
	t.Cleanup(func() { shutdownHub(t, h) })
	list := func(name, command string) {
		br.setCallResult(methodKiroHooksList, json.RawMessage(`{"hooks":[{"id":`+strconv.Quote(file+"#hook-0")+
			`,"name":`+strconv.Quote(name)+`,"action":{"type":"runCommand","command":`+strconv.Quote(command)+
			`},"_meta":{"trigger":"Manual","filePath":`+strconv.Quote(file)+`,"enabled":true}}]}`))
	}
	get := func() hookInfo {
		t.Helper()
		rec := httptest.NewRecorder()
		h.config.handleHooksList(rec, httptest.NewRequest(http.MethodGet, "/api/hooks", nil))
		var body hooksListResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Hooks) != 1 {
			t.Fatalf("GET /api/hooks = %d %s", rec.Code, rec.Body.String())
		}
		return body.Hooks[0]
	}
	list("greet", "echo one")
	if got := get(); got.Entry != want || got.Command != "echo one" {
		t.Errorf("matching listing: %+v, want entry %q", got, want)
	}
	// KAS listed the hook before the file changed: the row shows the file, without a toggle.
	list("old", "echo old")
	if got := get(); got.Entry != "" || got.Name != "greet" || got.Command != "echo one" {
		t.Errorf("stale listing: %+v, want the file's entry and no identity", got)
	}
}

// callCount is how many times method was called.
func (b *fakeBridge) callCount(method string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls.count(method)
}

// kasWritesTheFlag has the fake engine answer setEnabled as KAS does: it sets hooks[N].enabled in
// the file the id names, after before has run on the file's bytes as another writer would.
func kasWritesTheFlag(t *testing.T, br *fakeBridge, before func(data []byte)) {
	t.Helper()
	br.onCall = func(method string, params map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		if method != methodKiroHooksSetEnabled {
			return nil, nil, false
		}
		id, _ := params["hookId"].(string)
		file, index, ok := hookFileOf(id)
		data, err := os.ReadFile(file)
		if !ok || err != nil {
			return json.RawMessage(`{"success":false,"code":"write_error"}`), nil, true
		}
		before(data)
		data, _ = os.ReadFile(file)
		var doc map[string]any
		if json.Unmarshal(data, &doc) != nil {
			return json.RawMessage(`{"success":false,"code":"write_error"}`), nil, true
		}
		hooks, _ := doc["hooks"].([]any)
		entry, _ := hooks[index].(map[string]any)
		entry["enabled"] = params["enabled"]
		out, _ := json.Marshal(doc)
		if err := os.WriteFile(file, out, 0o600); err != nil {
			t.Error(err)
		}
		return json.RawMessage(`{"success":true}`), nil, true
	}
}

// A writer outside marotte that swaps the entries between the check and KAS's write leaves the
// toggled flag on another entry: the server reads the file again and says the hook changed.
func TestHookSetEnabled_ReportsASwapBetweenTheCheckAndTheWrite(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	two := `{"version":"v1","hooks":[` +
		`{"name":"a","trigger":"Manual","action":{"type":"command","command":"x"}},` +
		`{"name":"b","trigger":"Manual","action":{"type":"command","command":"y"}}]}`
	file, shown := writeHookFile(t, work, "two.json", two)
	h, _, br := newTestHubIn(t, work)
	t.Cleanup(func() { shutdownHub(t, h) })
	swapped := `{"version":"v1","hooks":[` +
		`{"name":"b","trigger":"Manual","action":{"type":"command","command":"y"}},` +
		`{"name":"a","trigger":"Manual","action":{"type":"command","command":"x"}}]}`
	kasWritesTheFlag(t, br, func([]byte) {
		if err := os.WriteFile(file, []byte(swapped), 0o600); err != nil {
			t.Error(err)
		}
	})
	if rec := postToggle(t, h, file, 0, shown); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), codeHookChanged) {
		t.Errorf("swap during the write: %d %s, want 409 %s", rec.Code, rec.Body.String(), codeHookChanged)
	}
}

// After the engine answers, the entry must carry the flag asked for: a writer that sets it back
// right after the engine's write leaves the page's toggle wrong, so the server says the hook changed.
func TestHookSetEnabled_ReportsAFlagSetBackAfterTheWrite(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	file, shown := writeHookFile(t, work, "greet.json", hookDocOne)
	h, _, br := newTestHubIn(t, work)
	t.Cleanup(func() { shutdownHub(t, h) })
	inner := func([]byte) {}
	kasWritesTheFlag(t, br, inner)
	hook := br.onCall
	br.onCall = func(method string, params map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		res, frames, ok := hook(method, params)
		if ok && method == methodKiroHooksSetEnabled {
			// Another writer puts the file back as it was, enabled.
			if err := os.WriteFile(file, []byte(hookDocOne), 0o600); err != nil {
				t.Error(err)
			}
		}
		return res, frames, ok
	}
	if rec := postToggle(t, h, file, 0, shown); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), codeHookChanged) {
		t.Errorf("flag set back: %d %s, want 409 %s", rec.Code, rec.Body.String(), codeHookChanged)
	}
}

// KAS rewrites the whole file through JSON.parse and JSON.stringify, which respells a number such
// as 30.0 as 30: the entry it wrote is still the one shown, so the toggle answers 200.
func TestHookSetEnabled_AcceptsKASRespellingANumber(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	doc := `{"version":"v1","hooks":[{"name":"greet","timeout":30.0,"trigger":"Manual","action":{"type":"command","command":"echo one"}}]}`
	file, shown := writeHookFile(t, work, "greet.json", doc)
	h, _, br := newTestHubIn(t, work)
	t.Cleanup(func() { shutdownHub(t, h) })
	kasWritesTheFlag(t, br, func([]byte) {})
	if rec := postToggle(t, h, file, 0, shown); rec.Code != http.StatusOK {
		t.Errorf("toggle: %d %s, want 200", rec.Code, rec.Body.String())
	}
	if data, _ := os.ReadFile(file); !strings.Contains(string(data), `"timeout":30,`) {
		t.Fatalf("Setup: the fake KAS write kept the number's spelling: %s", data)
	}
}
