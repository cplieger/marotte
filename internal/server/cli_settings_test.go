package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/testsupport"
)

// settingsCLI answers the settings list, so a test can count the spawns a read took and see
// the deadline each ran under.
type settingsCLI struct {
	// list is the settings-list document. Empty makes that read fail.
	list string
	// deadlines is the deadline each list spawn saw, the zero time for one with none.
	deadlines []time.Time
	listCalls int
	runCalls  int
}

var _ cliRunner = (*settingsCLI)(nil)

func (f *settingsCLI) Run(_ context.Context, args ...string) ([]byte, error) {
	f.runCalls++
	return nil, fmt.Errorf("settingsCLI: unexpected Run args %v", args)
}

func (f *settingsCLI) RunStdoutCapped(ctx context.Context, limit int, args ...string) ([]byte, bool, error) {
	if !slices.Equal(args, settingsListArgs) {
		return nil, false, fmt.Errorf("settingsCLI: unexpected RunStdoutCapped args %v", args)
	}
	dl, _ := ctx.Deadline()
	f.deadlines = append(f.deadlines, dl)
	f.listCalls++
	if f.list == "" {
		return nil, false, errors.New("settingsCLI: unknown subcommand")
	}
	if len(f.list) > limit {
		return []byte(f.list[:limit]), true, nil
	}
	return []byte(f.list), false, nil
}

// The whole document 2.20.2 answers, verbatim from the measurement.
const settingsListFixture = `{"app.disableAutoupdates":true,` +
	`"chat.disableInheritingDefaultResources":false,"chat.enableCheckpoint":false,` +
	`"chat.enableKnowledge":true,"chat.enablePromptHints":true,"chat.enableSubagent":true,` +
	`"chat.enableTodoList":true,"cleanup.periodDays":0,"hooks.showStatus":true,` +
	`"telemetry.enabled":false,"toolSearch.enabled":false}`

func getKiroSettings(t *testing.T, runner cliRunner, query string) (int, map[string]string) {
	t.Helper()
	s := &Server{cliRunner: runner, cliTimeouts: defaultCLITimeouts(), settings: testsupport.Settings(t, `{}`)}
	req := httptest.NewRequest(http.MethodGet, "/api/kiro-settings"+query, nil)
	rec := httptest.NewRecorder()
	s.handleKiroSettings(rec, req)
	if rec.Code != http.StatusOK {
		return rec.Code, nil
	}
	var body struct {
		Settings map[string]string `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal %q: %v", rec.Body.String(), err)
	}
	return rec.Code, body.Settings
}

// TestReadKiroSettings_OneSubprocessAnswersEveryKey pins one spawn for the whole panel, and
// the value spelling of the document's native JSON.
func TestReadKiroSettings_OneSubprocessAnswersEveryKey(t *testing.T) {
	f := &settingsCLI{list: settingsListFixture}

	code, got := getKiroSettings(t,
		f, "?keys=hooks.showStatus,telemetry.enabled,chat.disableInheritingDefaultResources")

	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	want := map[string]string{
		"hooks.showStatus":                       "true",
		"telemetry.enabled":                      "false",
		"chat.disableInheritingDefaultResources": "false",
	}
	if !maps.Equal(got, want) {
		t.Errorf("settings = %v, want %v", got, want)
	}
	if f.listCalls != 1 {
		t.Errorf("settings list ran %d times, want exactly 1", f.listCalls)
	}
	if f.runCalls != 0 {
		t.Errorf("the read ran %d other spawns, want none: the list answered every key", f.runCalls)
	}
}

// TestReadKiroSettings_AnUnlistableDocumentFailsTheRead pins that a settings list kiro-cli cannot answer is a 502,
// never a 200 reading every key as unset: the page keeps the values it painted.
func TestReadKiroSettings_AnUnlistableDocumentFailsTheRead(t *testing.T) {
	f := &settingsCLI{}

	code, got := getKiroSettings(t, f, "?keys=hooks.showStatus")

	if code != http.StatusBadGateway || got != nil {
		t.Errorf("status = %d, settings = %v; want 502 and none", code, got)
	}
}

// A successful list printing JSON null is no document, a 502; `{}` is a document with no keys, a 200 reading each
// key as unset.
func TestReadKiroSettings_ANullDocumentFailsAndAnEmptyOneAnswers(t *testing.T) {
	code, got := getKiroSettings(t, &settingsCLI{list: "null"}, "?keys=hooks.showStatus")
	if code != http.StatusBadGateway || got != nil {
		t.Errorf("null: status = %d, settings = %v; want 502 and none", code, got)
	}

	code, got = getKiroSettings(t, &settingsCLI{list: "{}"}, "?keys=hooks.showStatus")
	if code != http.StatusOK || !maps.Equal(got, map[string]string{"hooks.showStatus": ""}) {
		t.Errorf("{}: status = %d, settings = %v; want 200 and the key unset", code, got)
	}
}

// No selection means the whole document, still in one spawn.
func TestReadKiroSettings_AbsentKeysAnswersTheWholeAllowlist(t *testing.T) {
	// The measured document plus a set chat.defaultModel, so the list holds every allowlisted key.
	f := &settingsCLI{list: strings.TrimSuffix(settingsListFixture, "}") + `,"chat.defaultModel":"model-a"}`}

	code, got := getKiroSettings(t, f, "")

	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if len(got) != len(allowedKiroSettings) {
		t.Errorf("answered %d keys, want the %d allowlisted ones: %v",
			len(got), len(allowedKiroSettings), got)
	}
	for key := range allowedKiroSettings {
		if _, ok := got[key]; !ok {
			t.Errorf("allowlisted key %q is missing from the answer", key)
		}
	}
	if f.listCalls != 1 || f.runCalls != 0 {
		t.Errorf("list=%d other=%d, want one list read and nothing else", f.listCalls, f.runCalls)
	}
}

// A list that hangs must not hold the panel: the spawn runs under the settings budget.
func TestReadKiroSettings_TheListRunsUnderTheSettingsBudget(t *testing.T) {
	f := &settingsCLI{list: settingsListFixture}
	before := time.Now()

	getKiroSettings(t, f, "")

	if len(f.deadlines) != 1 {
		t.Fatalf("saw %d list spawns, want 1", len(f.deadlines))
	}
	budget := defaultCLITimeouts().Settings
	if dl := f.deadlines[0]; dl.IsZero() || dl.Before(before) || dl.After(time.Now().Add(budget)) {
		t.Errorf("the list ran with deadline %v, want within %s of the read", dl, budget)
	}
}

// TestReadKiroSettings_RefusesARequestNamingNothingAllowed pins that a key outside the
// allowlist is refused.
func TestReadKiroSettings_RefusesARequestNamingNothingAllowed(t *testing.T) {
	f := &settingsCLI{list: settingsListFixture}

	code, _ := getKiroSettings(t, f, "?keys=cleanup.periodDays,nope")

	if code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 for a request naming no allowlisted key", code)
	}
	if f.listCalls != 0 {
		t.Errorf("settings list ran %d times for a refused request, want 0", f.listCalls)
	}
}

// TestReadKiroSettings_RefusesAQueryParameterItDoesNotRead pins that an unread parameter
// is refused, not ignored: ignoring fails OPEN to the whole allowlist.
func TestReadKiroSettings_RefusesAQueryParameterItDoesNotRead(t *testing.T) {
	for _, query := range []string{"?key=telemetry.enabled", "?keys=telemetry.enabled&kyes=x"} {
		t.Run(query, func(t *testing.T) {
			f := &settingsCLI{list: settingsListFixture}

			code, _ := getKiroSettings(t, f, query)

			if code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400: %q names no parameter this endpoint reads, "+
					"and answering the whole allowlist for it fails open", code, query)
			}
			if f.listCalls != 0 {
				t.Errorf("settings list ran %d times for a refused request, want 0", f.listCalls)
			}
		})
	}
}

// TestReadKiroSettings_DropsDocumentKeysOutsideTheAllowlist pins the filter on the way out.
func TestReadKiroSettings_DropsDocumentKeysOutsideTheAllowlist(t *testing.T) {
	f := &settingsCLI{list: settingsListFixture}

	_, got := getKiroSettings(t, f, "")

	for _, key := range []string{"cleanup.periodDays", "toolSearch.enabled", "app.disableAutoupdates"} {
		if _, ok := got[key]; ok {
			t.Errorf("%q reached the client; the allowlist bounds what this endpoint serves", key)
		}
	}
}

func TestRequestedKiroSettings(t *testing.T) {
	tests := map[string]struct {
		spec string
		want []string
	}{
		"a single key": {
			spec: "telemetry.enabled",
			want: []string{"telemetry.enabled"},
		},
		"whitespace around the names is trimmed": {
			spec: " telemetry.enabled , hooks.showStatus ",
			want: []string{"hooks.showStatus", "telemetry.enabled"},
		},
		"a repeated key is asked for once": {
			spec: "telemetry.enabled,telemetry.enabled",
			want: []string{"telemetry.enabled"},
		},
		"an unknown name is dropped, its siblings survive": {
			spec: "telemetry.enabled,nope",
			want: []string{"telemetry.enabled"},
		},
		"nothing allowed answers nothing, which the handler refuses": {
			spec: "nope,cleanup.periodDays",
			want: nil,
		},
		"an empty entry is not a key": {
			spec: ",,",
			want: nil,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := requestedKiroSettings(tc.spec); !slices.Equal(got, tc.want) {
				t.Errorf("requestedKiroSettings(%q) = %v, want %v", tc.spec, got, tc.want)
			}
		})
	}

	// Absent is its own case: every allowlisted key, sorted, so one request over
	// one set always answers the same document.
	got := requestedKiroSettings("")
	want := slices.Sorted(maps.Keys(allowedKiroSettings))
	if !slices.Equal(got, want) {
		t.Errorf("requestedKiroSettings(\"\") = %v, want the sorted allowlist %v", got, want)
	}
}

func TestParseKiroSettingsList(t *testing.T) {
	t.Run("native JSON types become their literal strings", func(t *testing.T) {
		got, err := parseKiroSettingsList([]byte(
			`{"hooks.showStatus":true,"telemetry.enabled":false,"chat.enableKnowledge":"true"}`,
		))
		if err != nil {
			t.Fatalf("parseKiroSettingsList: %v", err)
		}
		want := map[string]string{
			"hooks.showStatus":     "true",
			"telemetry.enabled":    "false",
			"chat.enableKnowledge": "true",
		}
		if !maps.Equal(got, want) {
			t.Errorf("parsed = %v, want %v", got, want)
		}
	})

	t.Run("output that is not a JSON object is an error, not an empty answer", func(t *testing.T) {
		if _, err := parseKiroSettingsList([]byte("error: No such file or directory")); err == nil {
			t.Error("parseKiroSettingsList accepted a non-JSON document; the caller could not " +
				"tell it apart from a document with no keys, and would keep it")
		}
	})
}
