package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/testsupport"
)

type fakeCLIRunner struct {
	stdout    string
	truncated bool
	runErr    error

	runCalls    int
	cappedCalls int
	gotLimit    int
	gotArgs     []string
}

var _ cliRunner = (*fakeCLIRunner)(nil)

func (f *fakeCLIRunner) Run(context.Context, ...string) ([]byte, error) {
	f.runCalls++
	return []byte(f.stdout), f.runErr
}

func (f *fakeCLIRunner) RunStdoutCapped(_ context.Context, limit int, args ...string) ([]byte, bool, error) {
	f.cappedCalls++
	f.gotLimit = limit
	f.gotArgs = args
	if f.runErr != nil {
		return nil, false, f.runErr
	}
	out := f.stdout
	trunc := f.truncated
	if len(out) > limit {
		out = out[:limit]
		trunc = true
	}
	return []byte(out), trunc, nil
}

func postDiagnostics(t *testing.T, runner cliRunner) *httptest.ResponseRecorder {
	t.Helper()
	s := &Server{cliRunner: runner, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`)}
	req := httptest.NewRequest(http.MethodPost, "/api/diagnostics", nil)
	rec := httptest.NewRecorder()
	s.handleDiagnostics(rec, req)
	return rec
}

// TestHandleDiagnostics_StdoutOnlyAndShape verifies the STDOUT-only capped runner, its args
// and cap, and the {"report": ...} shape.
func TestHandleDiagnostics_StdoutOnlyAndShape(t *testing.T) {
	f := &fakeCLIRunner{stdout: `{"q-details":{"version":"1.2.3"}}`}
	rec := postDiagnostics(t, f)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if f.runCalls != 0 {
		t.Errorf("Run (combined stdout+stderr) called %d times, want 0", f.runCalls)
	}
	if f.cappedCalls != 1 {
		t.Errorf("RunStdoutCapped called %d times, want 1", f.cappedCalls)
	}
	if f.gotLimit != diagnosticsMaxBytes {
		t.Errorf("cap = %d, want %d", f.gotLimit, diagnosticsMaxBytes)
	}
	if got := strings.Join(f.gotArgs, " "); got != "diagnostic --force --format json-pretty" {
		t.Errorf("args = %q, want %q", got, "diagnostic --force --format json-pretty")
	}

	var got map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("body not JSON: %v; body=%s", err, rec.Body.String())
	}
	if !strings.Contains(got["report"], `"version": "1.2.3"`) {
		t.Errorf("report = %q, want the version", got["report"])
	}
	if _, ok := got["error"]; ok {
		t.Errorf("unexpected error key in success response: %v", got)
	}
}

// diagnosticsFixture is kiro-cli 3.10's `diagnostic --format json-pretty` shape, with CANARY planted in every field
// the report leaves out: an env-var value, the working folder, the CLI path and an unknown member.
const diagnosticsFixture = `{
  "q-details": {"version": "3.10.0", "hash": "887e15c", "date": "2026-12-08T17:38:12Z (1d ago)"},
  "system-info": {
    "os": {"linux": {"kernel_version": "6.18", "pretty_name": "Debian GNU/Linux 13 (trixie)", "build_id": null, "x": "CANARY"}},
    "chip": "Intel", "total-cores": 14, "memory": "125.53 GB"
  },
  "environment": {"cwd": "/w/CANARY", "cli-path": "/opt/CANARY/kiro-cli", "install-method": "unknown"},
  "cloud": {"remote-sessions-endpoint-configured": false, "cloud-config-endpoint-configured": true,
    "extracted-kas-versions": ["3.10.0"]},
  "env-vars": {"KIRO_API_KEY": "CANARY", "PATH": "/CANARY/bin"},
  "extra": "CANARY"
}`

// TestHandleDiagnostics_ReportsOnlyTheAllowlistedFields pins the projection: versions, OS, install method, the cloud
// flags and the env-var names, never a value kiro-cli printed elsewhere.
func TestHandleDiagnostics_ReportsOnlyTheAllowlistedFields(t *testing.T) {
	rec := postDiagnostics(t, &fakeCLIRunner{stdout: diagnosticsFixture})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var got map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("body not JSON: %v", err)
	}
	report := got["report"]
	if strings.Contains(report, "CANARY") {
		t.Fatalf("report holds a value outside the allowlist:\n%s", report)
	}
	for _, want := range []string{
		`"3.10.0"`, `"887e15c"`, `"Debian GNU/Linux 13 (trixie)"`, `"total-cores": 14`,
		`"install-method": "unknown"`, `"cloud-config-endpoint-configured": true`, `"KIRO_API_KEY"`, `"PATH"`,
	} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %s:\n%s", want, report)
		}
	}
}

// TestHandleDiagnostics_AnUnreadableReportIsRefused pins that output the projection cannot read (cut at the cap, or
// not JSON) answers 502 with the fixed error, never the output.
func TestHandleDiagnostics_AnUnreadableReportIsRefused(t *testing.T) {
	for name, f := range map[string]*fakeCLIRunner{
		"cut at the cap": {stdout: diagnosticsFixture, truncated: true},
		"not JSON":       {stdout: "Authorization: Bearer CANARY"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := postDiagnostics(t, f)
			if rec.Code != http.StatusBadGateway {
				t.Fatalf("status = %d, want 502", rec.Code)
			}
			if body := rec.Body.String(); strings.Contains(body, "CANARY") || !strings.Contains(body, "diagnostic report could not be read") {
				t.Errorf("body = %s", body)
			}
		})
	}
}

// TestHandleDiagnostics_ExecError verifies a failed spawn is a 502 with the generic error
// envelope: the client classifies by status.
func TestHandleDiagnostics_ExecError(t *testing.T) {
	f := &fakeCLIRunner{runErr: errors.New("boom")}
	rec := postDiagnostics(t, f)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
	var got map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("body not JSON: %v", err)
	}
	if got["error"] != "diagnostic command failed" {
		t.Errorf("error = %q, want %q", got["error"], "diagnostic command failed")
	}
	if _, ok := got["report"]; ok {
		t.Errorf("report key present on error: %v", got)
	}
}

// TestHandleDiagnostics_MethodNotAllowed verifies non-POST is rejected
// before the runner is invoked.
func TestHandleDiagnostics_MethodNotAllowed(t *testing.T) {
	f := &fakeCLIRunner{stdout: "x"}
	s := &Server{cliRunner: f, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`)}
	req := httptest.NewRequest(http.MethodGet, "/api/diagnostics", nil)
	rec := httptest.NewRecorder()
	s.handleDiagnostics(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", rec.Code)
	}
	if f.cappedCalls != 0 {
		t.Errorf("runner invoked on rejected method")
	}
}

func TestHandleVersion_NamesTheConfigDir(t *testing.T) {
	s := &Server{configDir: "/data/marotte"}
	rec := httptest.NewRecorder()

	s.handleVersion(rec, httptest.NewRequest(http.MethodGet, "/api/version", nil))

	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	if body["config_dir"] != "/data/marotte" {
		t.Errorf("GET /api/version config_dir = %q, want %q", body["config_dir"], "/data/marotte")
	}
}

// modelSettingCLI records each kiro-cli write and answers the settings list from list ("" fails it).
type modelSettingCLI struct {
	runErr error
	list   string
	runOut string
	runs   [][]string
}

var _ cliRunner = (*modelSettingCLI)(nil)

func (f *modelSettingCLI) Run(_ context.Context, args ...string) ([]byte, error) {
	f.runs = append(f.runs, args)
	return []byte(f.runOut), f.runErr
}

func (f *modelSettingCLI) RunStdoutCapped(context.Context, int, ...string) ([]byte, bool, error) {
	if f.list == "" {
		return nil, false, errors.New("modelSettingCLI: no list")
	}
	return []byte(f.list), false, nil
}

// fakeDefaultModels is the workspace's pin and the served model list.
type fakeDefaultModels struct {
	pinModel, pinFile string
	served            []string
	known             bool
}

func (f fakeDefaultModels) DefaultModel() (model, file string) { return f.pinModel, f.pinFile }

func (f fakeDefaultModels) ServedModelIDs(context.Context) ([]string, bool) { return f.served, f.known }

func TestWriteKiroSetting_DefaultModel(t *testing.T) {
	served := fakeDefaultModels{served: []string{"m-served"}, known: true}
	cases := map[string]struct {
		models   fakeDefaultModels
		list     string
		value    string
		wantCode int
		wantRuns [][]string
	}{
		"a served id is written": {
			models: served, value: "m-served", wantCode: http.StatusOK,
			wantRuns: [][]string{{"settings", "chat.defaultModel", "m-served"}},
		},
		"an id the served list lacks is refused": {
			models: served, value: "m-gone", wantCode: http.StatusBadRequest,
		},
		"an id is written over a known empty list": {
			models: fakeDefaultModels{known: true}, value: "m-any", wantCode: http.StatusOK,
			wantRuns: [][]string{{"settings", "chat.defaultModel", "m-any"}},
		},
		"an id is written when no list is known": {
			value: "m-any", wantCode: http.StatusOK,
			wantRuns: [][]string{{"settings", "chat.defaultModel", "m-any"}},
		},
		"a value that is no model id is refused": {
			models: served, value: "../m", wantCode: http.StatusBadRequest,
		},
		"Kiro default deletes a set key": {
			models: served, list: `{"chat.defaultModel":"m-served"}`, wantCode: http.StatusOK,
			wantRuns: [][]string{{"settings", "--delete", "chat.defaultModel"}},
		},
		"Kiro default over an unset key writes nothing": {
			models: served, list: `{"telemetry.enabled":true}`, wantCode: http.StatusOK,
		},
		"a workspace pin refuses the write": {
			models:   fakeDefaultModels{pinModel: "m-ws", pinFile: ".kiro/settings/cli.json", served: []string{"m-served"}, known: true},
			value:    "m-served",
			wantCode: http.StatusConflict,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cli := &modelSettingCLI{list: tc.list}
			s := &Server{cliRunner: cli, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`), defaultModels: tc.models}
			body := strings.NewReader(fmt.Sprintf(`{"key":"chat.defaultModel","value":%q}`, tc.value))
			rec := httptest.NewRecorder()
			s.handleKiroSettings(rec, httptest.NewRequest(http.MethodPut, "/api/kiro-settings", body))

			if rec.Code != tc.wantCode {
				t.Fatalf("PUT = %d, want %d; body %s", rec.Code, tc.wantCode, rec.Body)
			}
			if fmt.Sprint(cli.runs) != fmt.Sprint(tc.wantRuns) {
				t.Errorf("kiro-cli writes = %v, want %v", cli.runs, tc.wantRuns)
			}
			if tc.wantCode == http.StatusConflict && !strings.Contains(rec.Body.String(), ".kiro/settings/cli.json") {
				t.Errorf("409 body = %s, want it to name .kiro/settings/cli.json", rec.Body)
			}
		})
	}
}

// An omitted or null value is no "Kiro default": it is refused, and nothing is deleted.
func TestWriteKiroSetting_AMissingValueIsRefused(t *testing.T) {
	for name, body := range map[string]string{
		"omitted": `{"key":"chat.defaultModel"}`,
		"null":    `{"key":"chat.defaultModel","value":null}`,
	} {
		t.Run(name, func(t *testing.T) {
			cli := &modelSettingCLI{list: `{"chat.defaultModel":"m-served"}`}
			s := &Server{cliRunner: cli, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`)}
			rec := httptest.NewRecorder()
			s.handleKiroSettings(rec, httptest.NewRequest(http.MethodPut, "/api/kiro-settings", strings.NewReader(body)))
			if rec.Code != http.StatusBadRequest || len(cli.runs) != 0 {
				t.Errorf("PUT %s = %d with writes %v, want 400 and none", body, rec.Code, cli.runs)
			}
		})
	}
}

// A refused write answers a fixed sentence: kiro-cli's output, which can hold anything, reaches neither the page nor
// the log at any level.
func TestWriteKiroSetting_ARefusalKeepsKiroCLIsOutput(t *testing.T) {
	const marker = "SECRET-MARKER-7f3a"
	for name, body := range map[string]string{
		"model":  `{"key":"chat.defaultModel","value":"m-any"}`,
		"switch": `{"key":"telemetry.enabled","value":"false"}`,
	} {
		t.Run(name, func(t *testing.T) {
			logs := captureLogs(t)
			cli := &modelSettingCLI{runOut: marker, runErr: errors.New("exit status 1: " + marker)}
			s := &Server{cliRunner: cli, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`)}
			rec := httptest.NewRecorder()
			s.handleKiroSettings(rec, httptest.NewRequest(http.MethodPut, "/api/kiro-settings", strings.NewReader(body)))
			if rec.Code != http.StatusBadGateway {
				t.Fatalf("PUT = %d, want 502; body %s", rec.Code, rec.Body)
			}
			if strings.Contains(rec.Body.String(), marker) {
				t.Errorf("502 body = %s, want no kiro-cli output", rec.Body)
			}
			if strings.Contains(logs.String(), marker) {
				t.Errorf("kiro-cli output reached the log at Debug or above:\n%s", logs)
			}
		})
	}
}

// A workspace pin is what a new chat opens on, so the read reports its value and the file holding it.
// A saved default the account's advertised list lacks is reported, so Settings says new chats use Kiro's default.
func TestReadKiroSettings_AnUnofferedDefaultIsReported(t *testing.T) {
	for name, tc := range map[string]struct {
		models fakeDefaultModels
		want   bool
	}{
		"not offered":   {fakeDefaultModels{pinModel: "m-gone", served: []string{"m-served"}, known: true}, true},
		"offered":       {fakeDefaultModels{pinModel: "m-served", served: []string{"m-served"}, known: true}, false},
		"no list known": {fakeDefaultModels{pinModel: "m-gone"}, false},
		// The door allows any model on an empty advertised set (marotte.ModelServed), so Settings says so too.
		"a known empty list": {fakeDefaultModels{pinModel: "m-any", known: true}, false},
		"Kiro default":       {fakeDefaultModels{served: []string{"m-served"}, known: true}, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := &Server{cliRunner: &modelSettingCLI{list: `{}`}, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`), defaultModels: tc.models}
			rec := httptest.NewRecorder()
			s.handleKiroSettings(rec, httptest.NewRequest(http.MethodGet, "/api/kiro-settings?keys=chat.defaultModel", nil))
			var body struct {
				Unavailable []string `json:"unavailable"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("unmarshal %q: %v", rec.Body.String(), err)
			}
			if got := slices.Contains(body.Unavailable, "chat.defaultModel"); got != tc.want {
				t.Errorf("unavailable = %v, want chat.defaultModel listed %v", body.Unavailable, tc.want)
			}
		})
	}
}

func TestReadKiroSettings_AWorkspacePinIsReported(t *testing.T) {
	cli := &modelSettingCLI{list: `{"chat.defaultModel":"m-global"}`}
	s := &Server{
		cliRunner: cli, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`),
		defaultModels: fakeDefaultModels{pinModel: "m-ws", pinFile: ".kiro/settings/cli.json"},
	}
	rec := httptest.NewRecorder()
	s.handleKiroSettings(rec, httptest.NewRequest(http.MethodGet, "/api/kiro-settings?keys=chat.defaultModel", nil))

	var body struct {
		Settings map[string]string `json:"settings"`
		Pinned   map[string]string `json:"pinned"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal %q: %v", rec.Body.String(), err)
	}
	if got := body.Settings["chat.defaultModel"]; got != "m-ws" {
		t.Errorf("chat.defaultModel = %q, want the workspace's m-ws", got)
	}
	if got := body.Pinned["chat.defaultModel"]; got != ".kiro/settings/cli.json" {
		t.Errorf("pinned chat.defaultModel = %q, want .kiro/settings/cli.json", got)
	}
}
