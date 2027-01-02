package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/testsupport"
)

// fromPage marks r as marotte's page sent it, with the Origin a browser puts on every non-GET fetch.
func fromPage(r *http.Request) *http.Request {
	r.Header.Set("Origin", "http://marotte.test")
	return r
}

// settingsServer is a server over the settings of text, whose engine hears each save.
func settingsServer(t *testing.T, text string) (*Server, *fakeEngine) {
	t.Helper()
	st, eng := testsupport.Settings(t, text), &fakeEngine{}
	st.OnSave(eng.Broadcast)
	return &Server{agent: eng, settings: st}, eng
}

func sendSettings(ctx context.Context, s *Server, page bool, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPatch, "/api/settings", strings.NewReader(body)).WithContext(ctx)
	if page {
		req = fromPage(req)
	}
	rec := httptest.NewRecorder()
	s.handleSettings(rec, req)
	return rec
}

func patchSettings(ctx context.Context, t *testing.T, s *Server, body string) {
	t.Helper()
	if rec := sendSettings(ctx, s, true, body); rec.Code != http.StatusOK {
		t.Fatalf("PATCH /api/settings = %d, want 200: %s", rec.Code, rec.Body)
	}
}

func readSettings(t *testing.T, s *Server) (e marotte.EffectiveSettings, keys map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handleSettings(rec, httptest.NewRequest(http.MethodGet, "/api/settings", http.NoBody))
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("GET /api/settings = %d %s: %v", rec.Code, rec.Body, err)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &keys); err != nil {
		t.Fatal(err)
	}
	return e, keys
}

type openFile struct{ db *sqlitestore.DB }

func (f openFile) Read(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error {
	return f.db.Read(ctx, fn)
}

func (f openFile) Save(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error {
	return f.db.Save(ctx, fn)
}

func (openFile) Err() error { return nil }

func (f openFile) DB() (*sqlitestore.DB, error) { return f.db, nil }

// testdata/settings_defaults.json is the answer of the last version that had a config.json, for one without it, but for the version and the memory
// of this machine. It is what pages and scripts read, so it changes only by a decision, never by a regeneration.
func TestSettingsGet_AFreshStartAnswersWhatItAlwaysDid(t *testing.T) {
	text, err := os.ReadFile("testdata/settings_defaults.json")
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal(text, &want); err != nil {
		t.Fatal(err)
	}
	for name, st := range map[string]*settings.Store{
		"a new file":         settings.Open(t.Context(), openFile{storetest.DB(t, settings.Parts...)}, settings.AgentDirs{}, settings.Past{}),
		"a file that is out": testsupport.UnreadSettings(t),
	} {
		e, got := readSettings(t, &Server{settings: st})
		if e.SettingsEpoch == 0 || e.AgentCommandMemoryMiB < 1024 || e.AgentCommandMemoryMiB != e.AgentCommandMemoryDefaultMiB {
			t.Errorf("%s: version %d, limit of a command %d, of this machine %d", name, e.SettingsEpoch, e.AgentCommandMemoryMiB, e.AgentCommandMemoryDefaultMiB)
		}
		if got["confirmed"] != (name == "a new file") {
			t.Errorf("%s: confirmed = %v", name, got["confirmed"])
		}
		if want := map[bool]string{true: "", false: "shut"}[name == "a new file"]; got["settings_fault"] != want {
			t.Errorf("%s: settings_fault = %v, want %q", name, got["settings_fault"], want)
		}
		for _, key := range []string{"confirmed", "settings_fault", "time_zone", "server_time_zone", "backup_hour", "backups_nightly", "backups_by_hand", "settings_epoch", "agent_command_memory_mib", "agent_command_memory_default_mib"} {
			delete(got, key)
			delete(want, key)
		}
		a, _ := json.MarshalIndent(got, "", " ")
		b, _ := json.MarshalIndent(want, "", " ")
		if string(a) != string(b) {
			t.Errorf("%s: GET /api/settings = %s\nwant %s", name, a, b)
		}
	}
}

func TestSettingsWrite_TheAnswerIsNoOlderThanItsEvent(t *testing.T) {
	s, eng := settingsServer(t, `{}`)
	for i, body := range []string{`{"theme":"dark"}`, `{"debug_logs":true}`} {
		rec := sendSettings(t.Context(), s, true, body)
		var answer marotte.EffectiveSettings
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatalf("PATCH = %d %s: %v", rec.Code, rec.Body, err)
		}
		if len(eng.events) != i+1 || eng.events[i].Type != marotte.EventSettingsUpdated {
			t.Fatalf("events = %+v, want one for each save", eng.events)
		}
		p, _ := eng.events[i].Payload.(marotte.SettingsUpdatedPayload)
		if p.SettingsRevision != uint64(i+2) || answer.SettingsRevision < p.SettingsRevision || answer.SettingsEpoch != p.SettingsEpoch {
			t.Errorf("the answer has version %d.%d, the event %+v", answer.SettingsEpoch, answer.SettingsRevision, p)
		}
	}
	if e, _ := readSettings(t, s); e.Theme != "dark" || !e.DebugLogs {
		t.Errorf("theme %q, debug logs %v", e.Theme, e.DebugLogs)
	}
}

// What follows a save is not cancelled by a tab that closes, and gets the settings that changed.
func TestSettingsWrite_TellsTheEngineOnceWhatChanged(t *testing.T) {
	s, eng := settingsServer(t, `{"nightly_backup": false}`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	patchSettings(ctx, t, s, `{"security_profile":"trusted","theme":"dark","nightly_backup":false}`)
	if want := [][]string{{"security_profile"}}; !slices.EqualFunc(eng.written, want, slices.Equal) || eng.reconciles != 1 {
		t.Errorf("SettingsWritten = %v, %d reconciles; want %v", eng.written, eng.reconciles, want)
	}
	if eng.reconciledOnCancellableCtx {
		t.Error("a tab that closes would cancel the pushes to open chats")
	}
}

func TestSettingsWrite_Refuses(t *testing.T) {
	for name, tc := range map[string]struct {
		body, want string
		code       int
		program    bool
	}{
		"a value that does not pass":   {body: `{"theme":"light","auto_compact_pct":52}`, want: "auto_compact_pct must be a whole number from 50 to 80 in steps of 5", code: 400},
		"a key that is no setting":     {body: `{"theme":"light","zzz_key":1,"aaa_key":2}`, want: "not a marotte setting: aaa_key, zzz_key", code: 400},
		"what the server remembers":    {body: `{"held_kiro_settings":{},"model_fallback_seeded":[]}`, want: "not a marotte setting: held_kiro_settings, model_fallback_seeded", code: 400},
		"the version":                  {body: `{"theme":"light","settings_revision":99}`, want: "settings_revision is counted by the server and cannot be written", code: 400},
		"the epoch":                    {body: `{"settings_epoch":1}`, want: "settings_epoch is counted by the server and cannot be written", code: 400},
		"two bodies":                   {body: `{"theme":"light"} {"debug_logs":true}`, want: "invalid json", code: 400},
		"a program's security profile": {program: true, body: `{"theme":"light","security_profile":"unrestricted"}`, want: "security_profile can be changed only from marotte's page; a program cannot change them", code: 403},
		"a program's Bots by agents":   {program: true, body: `{"bots_by_agents_enabled":true}`, want: "bots_by_agents_enabled can be changed only", code: 403},
		"a program's bot approval":     {program: true, body: `{"bot_auto_approve":true}`, want: "bot_auto_approve can be changed only", code: 403},
		"a program's review gate":      {program: true, body: `{"supervised_default":false}`, want: "supervised_default can be changed only", code: 403},
		"a program's folders":          {program: true, body: `{"additional_directories":[]}`, want: "additional_directories can be changed only", code: 403},
		"a program's trust":            {program: true, body: `{"workspace_trust":"trusted"}`, want: "workspace_trust can be changed only", code: 403},
	} {
		t.Run(name, func(t *testing.T) {
			s, eng := settingsServer(t, `{"theme":"dark"}`)
			rec := sendSettings(t.Context(), s, !tc.program, tc.body)
			var body struct{ Error, Reason string }
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != tc.code || !strings.HasPrefix(body.Error, tc.want) {
				t.Errorf("PATCH %s = %d %s, want %d %q", tc.body, rec.Code, rec.Body, tc.code, tc.want)
			}
			if tc.program {
				assertOwnerOnly(t, rec)
			}
			if e, _ := readSettings(t, s); e.Theme != "dark" || len(eng.events) != 0 || len(eng.written) != 0 {
				t.Errorf("theme %q, events %v, written %v after a refusal", e.Theme, eng.events, eng.written)
			}
		})
	}
}

func TestSettingsWrite_AProgramMaySetTheRest(t *testing.T) {
	s, _ := settingsServer(t, `{}`)
	if rec := sendSettings(t.Context(), s, false, `{"theme":"dark","debug_logs":true}`); rec.Code != http.StatusOK || !s.settings.Now().DebugLogs {
		t.Errorf("PATCH = %d %s", rec.Code, rec.Body)
	}
}

func TestSettingsCalls_TellTheEngine(t *testing.T) {
	eng := &fakeEngine{}
	set := settings.Open(t.Context(), openFile{storetest.DB(t, settings.Parts...)}, settings.AgentDirs{}, settings.Past{HasData: true})
	calls, err := set.Handler(nil)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{agent: eng, settings: set}
	h := s.tellsTheEngine(calls)
	send := func(page bool, method, path, tag, body string) (int, string) {
		r := httptest.NewRequest(method, "/api/settings/"+path, strings.NewReader(body))
		if page {
			r = fromPage(r)
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if tag != "" {
			r.Header.Set("If-Match", `"`+tag+`"`)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		var got struct{ Tag string }
		_ = json.Unmarshal(rec.Body.Bytes(), &got)
		return rec.Code, got.Tag
	}
	_, tag := send(true, http.MethodGet, "sections", "", "")
	if code, _ := send(false, http.MethodPost, "confirm", tag, ""); code != http.StatusForbidden || eng.reconciles != 0 {
		t.Errorf("a program's yes = %d, the engine told %d times; want 403 and nothing", code, eng.reconciles)
	}
	if code, _ := send(true, http.MethodPost, "confirm", tag, ""); code != http.StatusNoContent || !set.Effective().Confirmed || eng.reconciles != 1 || !slices.Contains(eng.written[0], settings.KeySecurityProfile) {
		t.Errorf("a person's yes = %d, confirmed %v, the engine told %d times of %v", code, set.Effective().Confirmed, eng.reconciles, eng.written)
	}
	_, tag = send(true, http.MethodGet, "engine", "", "")
	if code, _ := send(false, http.MethodPut, "engine", tag, `{"value": {"engine_heap_mib": 0, "high_throughput_optimizations": false}}`); code != http.StatusOK || eng.reconciles != 2 || len(eng.written) != 2 || !slices.Equal(eng.written[1], []string{"high_throughput_optimizations"}) {
		t.Errorf("a save = %d, the engine told %d times of %v", code, eng.reconciles, eng.written)
	}
}

func TestSettingsWrite_SaysWhenNothingCouldBeSaved(t *testing.T) {
	eng := &fakeEngine{}
	s := &Server{agent: eng, settings: testsupport.UnreadSettings(t)}
	rec := sendSettings(t.Context(), s, true, `{"debug_logs":true}`)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "the settings could not be saved") || len(eng.written) != 0 {
		t.Errorf("PATCH = %d %s, written %v; want a 500 that says so", rec.Code, rec.Body, eng.written)
	}
}

func TestSettings_TakesGETAndPATCHAlone(t *testing.T) {
	s, _ := settingsServer(t, `{}`)
	for _, method := range []string{http.MethodPut, http.MethodPost, http.MethodDelete} {
		rec := httptest.NewRecorder()
		s.handleSettings(rec, fromPage(httptest.NewRequest(method, "/api/settings", strings.NewReader(`{}`))))
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, PATCH" {
			t.Errorf("%s = %d, Allow %q", method, rec.Code, rec.Header().Get("Allow"))
		}
	}
}

func TestSettingsGet_NamesEachFolderThatIsNotGranted(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, _ := settingsServer(t, `{}`)
	s.workDir, s.configDir = filepath.Join(base, "workspace"), filepath.Join(base, "config")
	extra := filepath.Join(base, "data")
	for _, d := range []string{s.workDir, s.configDir, extra} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	patchSettings(t.Context(), t, s, `{"additional_directories":["`+extra+`"]}`)
	if e, _ := readSettings(t, s); len(e.AdditionalDirectoriesRefused) != 0 {
		t.Errorf("refused = %v right after the save", e.AdditionalDirectoriesRefused)
	}
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	if e, _ := readSettings(t, s); !slices.Equal(e.AdditionalDirectories, []string{extra}) || e.AdditionalDirectoriesRefused[extra] != "no such directory" {
		t.Errorf("list %v, refused %v; want the folder listed and named as missing", e.AdditionalDirectories, e.AdditionalDirectoriesRefused)
	}
}

// fakeKiroDefaults is what kiro-cli says beside the settings.
type fakeKiroDefaults struct {
	defaults  map[string]marotte.KiroDefault
	efforts   map[string]string
	fallbacks []marotte.ModelFallback
	picker    *marotte.ModelPicker
	memory    *marotte.DeviceMemory
	hooks     bool
}

func (f fakeKiroDefaults) KiroDefaults() map[string]marotte.KiroDefault { return f.defaults }
func (f fakeKiroDefaults) HookStatusShown() bool                        { return f.hooks }
func (f fakeKiroDefaults) ModelFallbacks() []marotte.ModelFallback      { return f.fallbacks }
func (f fakeKiroDefaults) ModelPicker() *marotte.ModelPicker            { return f.picker }
func (f fakeKiroDefaults) DeviceMemory() *marotte.DeviceMemory          { return f.memory }
func (f fakeKiroDefaults) EffortDefaults() map[string]string            { return f.efforts }

func TestSettingsGet_AnswersWhatKiroSays(t *testing.T) {
	on := marotte.KiroDefault{Value: "on", Layer: "kiro-service", LayerName: "Kiro"}
	kiro := fakeKiroDefaults{
		defaults:  map[string]marotte.KiroDefault{"work_validation": on, "spec_planning": on},
		efforts:   map[string]string{"model-a": "high"},
		fallbacks: []marotte.ModelFallback{{Model: "model-a", Configured: "model-b", VendorDefault: "model-k"}},
		picker:    &marotte.ModelPicker{Hidden: []string{"model-c"}, Order: []string{}},
		memory:    &marotte.DeviceMemory{Mode: marotte.DeviceMemoryLearn},
	}
	for name, st := range map[string]*settings.Store{"open": testsupport.Settings(t, `{}`), "not open": testsupport.UnreadSettings(t)} {
		e, _ := readSettings(t, &Server{settings: st, kiroDefaults: kiro})
		if e.HookStatusShown || e.EffortDefaults["model-a"] != "high" || !slices.Equal(e.ModelFallbacks, kiro.fallbacks) ||
			e.ModelPicker == nil || e.ModelPicker.Hidden[0] != "model-c" || e.Memory == nil || e.Memory.Mode != marotte.DeviceMemoryLearn {
			t.Errorf("%s: %+v", name, e)
		}
		if len(e.KiroDefaults) != 1 || e.KiroDefaults["work_validation"] != on {
			t.Errorf("%s: kiro_defaults = %v, want the one of a choice that can follow Kiro", name, e.KiroDefaults)
		}
	}
	e, _ := readSettings(t, &Server{settings: testsupport.Settings(t, `{"work_validation":"off"}`), kiroDefaults: kiro})
	if len(e.KiroDefaults) != 0 {
		t.Errorf("kiro_defaults = %v beside a choice of the user's own", e.KiroDefaults)
	}
}
