package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
)

// fromPage marks r as marotte's page sent it, with the Origin a browser puts on every non-GET fetch.
func fromPage(r *http.Request) *http.Request {
	r.Header.Set("Origin", "http://marotte.test")
	return r
}

func patchSettings(ctx context.Context, t *testing.T, s *Server, body string) {
	t.Helper()
	req := fromPage(httptest.NewRequest(http.MethodPatch, "/api/settings", bytes.NewReader([]byte(body))).WithContext(ctx))
	rec := httptest.NewRecorder()
	s.handleSettingsWrite(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH /api/settings = %d, want 200: %s", rec.Code, rec.Body)
	}
}

// The reconcile carries the write to every open chat, so a tab closed mid-PATCH must not cancel
// it after the write has landed.
func TestSettingsWrite_ReconcilesOnADurableContext(t *testing.T) {
	eng := &fakeEngine{}
	s := &Server{agent: eng, push: &testPush{}, configDir: t.TempDir()}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	patchSettings(ctx, t, s, `{"`+settings.KeyMCPWaitForReady+`":true}`)

	if eng.reconciles != 1 {
		t.Fatalf("PATCH %s reconciled %d times, want 1", settings.KeyMCPWaitForReady, eng.reconciles)
	}
	if eng.reconciledOnCancellableCtx {
		t.Error("the reconcile ran on the request's own context: a tab close mid-PATCH cancels the pushes and leaves open chats on the previous value")
	}
}

// The PATCH runs the one after-write rule with its keys, and nothing else after its write.
func TestSettingsPatch_CallsSettingsWrittenWithItsKeys(t *testing.T) {
	eng := &fakeEngine{}
	s := &Server{agent: eng, push: &testPush{}, configDir: t.TempDir()}

	patchSettings(t.Context(), t, s, `{"`+settings.KeySecurityProfile+`":"trusted","`+settings.KeyTheme+`":"dark"}`)

	want := [][]string{{settings.KeySecurityProfile, settings.KeyTheme}}
	if !slices.EqualFunc(eng.written, want, slices.Equal) {
		t.Errorf("SettingsWritten calls = %v, want %v", eng.written, want)
	}
	if eng.reconciles != 1 {
		t.Errorf("reconciles = %d, want 1 (through SettingsWritten only)", eng.reconciles)
	}
}

// A refused additional directory answers 400 with its reason and leaves config.json as it was.
func TestSettingsWrite_AdditionalDirectories(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	work, config, extra := filepath.Join(base, "workspace"), filepath.Join(base, "config"), filepath.Join(base, "data")
	for _, d := range []string{work, config, extra} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	patch := func(t *testing.T, s *Server, entries ...string) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(map[string][]string{settings.KeyAdditionalDirectories: entries})
		if err != nil {
			t.Fatal(err)
		}
		req := fromPage(httptest.NewRequest(http.MethodPatch, "/api/settings", bytes.NewReader(body)).WithContext(t.Context()))
		rec := httptest.NewRecorder()
		s.handleSettingsWrite(rec, req)
		return rec
	}

	t.Run("an accepted directory is stored", func(t *testing.T) {
		s := &Server{agent: &fakeEngine{}, push: &testPush{}, configDir: config, workDir: work}
		if rec := patch(t, s, extra); rec.Code != http.StatusOK {
			t.Fatalf("PATCH = %d, want 200: %s", rec.Code, rec.Body)
		}
		got, _, err := settings.FieldStrict[[]string](t.Context(), config, settings.KeyAdditionalDirectories)
		if err != nil || len(got) != 1 || got[0] != extra {
			t.Errorf("stored %v (%v), want [%s]", got, err, extra)
		}
	})

	for _, refused := range []struct{ name, entry, reason string }{
		{"the config directory", config, "config directory"},
		{"the workspace", work, "the workspace"},
		{"the filesystem root", "/", "filesystem root"},
	} {
		t.Run(refused.name+" is refused with its reason", func(t *testing.T) {
			s := &Server{agent: &fakeEngine{}, push: &testPush{}, configDir: config, workDir: work}
			rec := patch(t, s, extra, refused.entry)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), refused.reason) {
				t.Errorf("PATCH %q = %d %s, want 400 naming %q", refused.entry, rec.Code, rec.Body, refused.reason)
			}
			got, _, err := settings.FieldStrict[[]string](t.Context(), config, settings.KeyAdditionalDirectories)
			if err != nil || len(got) != 1 || got[0] != extra {
				t.Errorf("stored %v (%v) after a refused PATCH, want it unchanged at [%s]", got, err, extra)
			}
		})
	}
}

// The stored list is the user's intent: an entry refused today stays stored, is shown refused,
// and never blocks a write that keeps it, so a removal always goes through.
func TestSettingsWrite_AStoredRefusedEntryBlocksNoWrite(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	work, config := filepath.Join(base, "workspace"), filepath.Join(base, "config")
	granted, second, gone := filepath.Join(base, "data"), filepath.Join(base, "second"), filepath.Join(base, "gone")
	for _, d := range []string{work, config, granted, second} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	dirs := settings.AgentDirs{Workspace: work, Config: config}
	store := func(t *testing.T, entries ...string) {
		t.Helper()
		data, err := json.Marshal(map[string][]string{settings.KeyAdditionalDirectories: entries})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(config, settings.Filename), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	patch := func(t *testing.T, entries ...string) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(map[string][]string{settings.KeyAdditionalDirectories: entries})
		if err != nil {
			t.Fatal(err)
		}
		s := &Server{agent: &fakeEngine{}, push: &testPush{}, configDir: config, workDir: work}
		req := fromPage(httptest.NewRequest(http.MethodPatch, "/api/settings", bytes.NewReader(body)).WithContext(t.Context()))
		rec := httptest.NewRecorder()
		s.handleSettingsWrite(rec, req)
		return rec
	}
	grant := func(t *testing.T) ([]string, map[string]string) {
		t.Helper()
		entries, _, err := settings.FieldStrict[[]string](t.Context(), config, settings.KeyAdditionalDirectories)
		if err != nil {
			t.Fatal(err)
		}
		return dirs.Assess(entries)
	}

	t.Run("removing a granted entry succeeds and revokes it", func(t *testing.T) {
		store(t, granted, gone, config)
		if rec := patch(t, gone, config); rec.Code != http.StatusOK {
			t.Fatalf("PATCH = %d, want 200: %s", rec.Code, rec.Body)
		}
		g, refused := grant(t)
		if len(g) != 0 {
			t.Errorf("granted = %v after the removal, want none", g)
		}
		if !strings.Contains(refused[config], "config directory") || !strings.Contains(refused[gone], "no such directory") {
			t.Errorf("refused = %v, want the hand-edited config directory and the missing one still refused", refused)
		}
	})
	t.Run("adding a valid entry succeeds and the refused one stays refused", func(t *testing.T) {
		store(t, granted, gone, config)
		if rec := patch(t, granted, gone, config, second); rec.Code != http.StatusOK {
			t.Fatalf("PATCH = %d, want 200: %s", rec.Code, rec.Body)
		}
		g, refused := grant(t)
		if !slices.Equal(g, []string{granted, second}) {
			t.Errorf("granted = %v, want [%s %s]", g, granted, second)
		}
		if _, ok := refused[config]; !ok {
			t.Errorf("refused = %v, want the hand-edited config directory still refused", refused)
		}
	})
	t.Run("an added invalid entry is still refused with its reason", func(t *testing.T) {
		store(t, granted, gone)
		missing := filepath.Join(base, "missing")
		rec := patch(t, granted, gone, missing)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "no such directory") {
			t.Errorf("PATCH = %d %s, want 400 naming the missing directory", rec.Code, rec.Body)
		}
		if g, _ := grant(t); !slices.Equal(g, []string{granted}) {
			t.Errorf("granted = %v after a refused PATCH, want it unchanged at [%s]", g, granted)
		}
	})
	t.Run("removing the last granted entry leaves the refused one stored and grants nothing", func(t *testing.T) {
		store(t, granted, gone)
		if rec := patch(t, gone); rec.Code != http.StatusOK {
			t.Fatalf("PATCH = %d, want 200: %s", rec.Code, rec.Body)
		}
		got, _, err := settings.FieldStrict[[]string](t.Context(), config, settings.KeyAdditionalDirectories)
		if err != nil || !slices.Equal(got, []string{gone}) {
			t.Errorf("stored %v (%v), want [%s]", got, err, gone)
		}
		if g, _ := grant(t); len(g) != 0 {
			t.Errorf("granted = %v, want none", g)
		}
	})
	t.Run("the answer is the settings the write committed, with each refusal's reason", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(config, settings.Filename),
			[]byte(`{"theme":"dark","`+settings.KeyAdditionalDirectories+`":["`+granted+`","`+gone+`"]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		rec := patch(t, gone, second)
		if rec.Code != http.StatusOK {
			t.Fatalf("PATCH = %d, want 200: %s", rec.Code, rec.Body)
		}
		var got marotte.EffectiveSettings
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode answer %s: %v", rec.Body, err)
		}
		if !slices.Equal(got.AdditionalDirectories, []string{gone, second}) || got.Theme != "dark" {
			t.Errorf("answer additional_directories %v, theme %q; want [%s %s] and the stored dark", got.AdditionalDirectories, got.Theme, gone, second)
		}
		if len(got.AdditionalDirectoriesRefused) != 1 || !strings.Contains(got.AdditionalDirectoriesRefused[gone], "no such directory") {
			t.Errorf("answer additional_directories_refused = %v, want only %s, as missing", got.AdditionalDirectoriesRefused, gone)
		}
	})
	t.Run("an added entry overlapping a granted one is refused naming it", func(t *testing.T) {
		store(t, granted)
		inner := filepath.Join(granted, "project")
		if err := os.Mkdir(inner, 0o700); err != nil {
			t.Fatal(err)
		}
		rec := patch(t, granted, inner)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "already granted") {
			t.Errorf("PATCH = %d %s, want 400 naming the granted entry it lies inside", rec.Code, rec.Body)
		}
	})
}

// A fleet cap outside 1 to 100 answers 400 and leaves config.json as it was; one inside is stored.
func TestSettingsWrite_TriggerCaps(t *testing.T) {
	patch := func(t *testing.T, s *Server, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPatch, "/api/settings", strings.NewReader(body)).WithContext(t.Context())
		rec := httptest.NewRecorder()
		s.handleSettingsWrite(rec, req)
		return rec
	}
	config := t.TempDir()
	s := &Server{agent: &fakeEngine{}, push: &testPush{}, configDir: config, workDir: t.TempDir()}
	if rec := patch(t, s, `{"trigger_max_live_runs": 2, "trigger_max_launches_per_hour": 4}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH caps 2 and 4 = %d, want 200: %s", rec.Code, rec.Body)
	}
	for _, body := range []string{
		`{"trigger_max_live_runs": 0}`, `{"trigger_max_launches_per_hour": 101}`, `{"trigger_max_live_runs": "3"}`,
	} {
		if rec := patch(t, s, body); rec.Code != http.StatusBadRequest {
			t.Errorf("PATCH %s = %d %s, want 400", body, rec.Code, rec.Body)
		}
	}
	if live, hourly := settings.TriggerCaps(t.Context(), config); live != 2 || hourly != 4 {
		t.Errorf("stored caps (%d, %d) after the refused PATCHes, want the accepted (2, 4)", live, hourly)
	}
}

func TestSettingsWrite_HistoryWindow(t *testing.T) {
	patch := func(t *testing.T, s *Server, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPatch, "/api/settings", strings.NewReader(body)).WithContext(t.Context())
		rec := httptest.NewRecorder()
		s.handleSettingsWrite(rec, req)
		return rec
	}
	config := t.TempDir()
	s := &Server{agent: &fakeEngine{}, push: &testPush{}, configDir: config, workDir: t.TempDir()}
	if rec := patch(t, s, `{"history_window_hours": 6}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH history_window_hours 6 = %d, want 200: %s", rec.Code, rec.Body)
	}
	if got := settings.HistoryWindow(t.Context(), config); got != 6*time.Hour {
		t.Errorf("HistoryWindow after the PATCH of 6 = %v, want 6h", got)
	}
	if rec := patch(t, s, `{"chat_retention_days": 1}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH chat_retention_days 1 = %d, want 200: %s", rec.Code, rec.Body)
	}
	if rec := patch(t, s, `{"history_window_hours": 168}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH history_window_hours 168 while Days kept is 1 = %d, want 200: %s", rec.Code, rec.Body)
	}
	for _, body := range []string{
		`{"history_window_hours": 0}`, `{"history_window_hours": 5}`, `{"history_window_hours": "24"}`, `{"history_window_hours": null}`,
	} {
		if rec := patch(t, s, body); rec.Code != http.StatusBadRequest {
			t.Errorf("PATCH %s = %d %s, want 400", body, rec.Code, rec.Body)
		}
	}
	if stored, ok := settings.Field[int](t.Context(), config, settings.KeyHistoryWindowHours); !ok || stored != 168 {
		t.Errorf("stored history_window_hours = (%d, %v) after the refused PATCHes, want the accepted 168", stored, ok)
	}
	if got := settings.HistoryWindow(t.Context(), config); got != 24*time.Hour {
		t.Errorf("HistoryWindow of a stored week under Days kept 1 = %v, want 24h", got)
	}
}

// programPatch sends body to the settings write with no page headers, as curl does.
func programPatch(t *testing.T, s *Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPatch, "/api/settings", strings.NewReader(body)).WithContext(t.Context())
	rec := httptest.NewRecorder()
	s.handleSettingsWrite(rec, req)
	return rec
}

func TestSettingsWrite_ProgramOwnerKeyRefused(t *testing.T) {
	config := t.TempDir()
	s := &Server{agent: &fakeEngine{}, push: &testPush{}, configDir: config, workDir: t.TempDir()}
	patchSettings(t.Context(), t, s, `{"`+settings.KeyTheme+`":"dark"}`)
	path := filepath.Join(config, settings.Filename)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		settings.KeySecurityProfile, settings.KeyScheduledAutoApprove, settings.KeyBotAutoApprove,
		settings.KeySupervisedDefault, settings.KeyAdditionalDirectories, settings.KeyWorkspaceTrust,
	} {
		t.Run(key, func(t *testing.T) {
			value := `true`
			switch key {
			case settings.KeySecurityProfile:
				value = `"unrestricted"`
			case settings.KeyWorkspaceTrust:
				value = `"trusted"`
			case settings.KeyAdditionalDirectories:
				value = `["/"]`
			}
			rec := programPatch(t, s, `{"`+key+`":`+value+`,"`+settings.KeyTheme+`":"light"}`)
			assertOwnerOnly(t, rec)
			if !strings.Contains(rec.Body.String(), key) {
				t.Errorf("body %s does not name %s", rec.Body, key)
			}
			if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, before) {
				t.Errorf("config.json = %q (%v), want it byte-identical to %q", after, err, before)
			}
		})
	}
}

// A PATCH naming a key marotte does not manage answers 400 naming it and writes nothing, the
// known keys beside it included.
func TestSettingsWrite_RefusesAnUnknownKey(t *testing.T) {
	config := t.TempDir()
	s := &Server{agent: &fakeEngine{}, push: &testPush{}, configDir: config, workDir: t.TempDir()}
	patchSettings(t.Context(), t, s, `{"theme":"dark"}`)
	path := filepath.Join(config, settings.Filename)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	for _, tc := range []struct{ name, body, want string }{
		{"retired", `{"chat_awareness_mode":"consult"}`, "chat_awareness_mode"},
		{"beside a known key", `{"theme":"light","typo_key":1}`, "typo_key"},
		{"two unknown", `{"zzz_key":1,"aaa_key":2}`, "aaa_key, zzz_key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPatch, "/api/settings", strings.NewReader(tc.body)).WithContext(t.Context())
			rec := httptest.NewRecorder()
			s.handleSettingsWrite(rec, req)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tc.want) {
				t.Errorf("PATCH %s = %d %s, want 400 naming %s", tc.body, rec.Code, rec.Body, tc.want)
			}
			if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, before) {
				t.Errorf("config.json after the refused PATCH = %q (%v), want it unchanged %q", after, err, before)
			}
		})
	}
}

func TestSettingsWrite_ProgramOtherKeyLands(t *testing.T) {
	config := t.TempDir()
	s := &Server{agent: &fakeEngine{}, push: &testPush{}, configDir: config, workDir: t.TempDir()}
	if rec := programPatch(t, s, `{"`+settings.KeyTheme+`":"dark"}`); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
	}
	var theme string
	if !settings.FieldInto(t.Context(), config, settings.KeyTheme, &theme) || theme != "dark" {
		t.Errorf("stored theme = %q, want dark", theme)
	}
}

// A body holding a second JSON value after the patch is malformed: nothing of it is written, and
// the 400 echoes neither value.
func TestSettingsWrite_RefusesDataAfterThePatch(t *testing.T) {
	config := t.TempDir()
	s := &Server{agent: &fakeEngine{}, push: &testPush{}, configDir: config, workDir: t.TempDir()}
	patchSettings(t.Context(), t, s, `{"theme":"dark"}`)
	path := filepath.Join(config, settings.Filename)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	for _, tc := range []struct{ name, body string }{
		{"a second object", `{"theme":"light"} {"chat_awareness_mode":"consult"}`},
		{"stray bytes", `{"theme":"light"} consult`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPatch, "/api/settings", strings.NewReader(tc.body)).WithContext(t.Context())
			rec := httptest.NewRecorder()
			s.handleSettingsWrite(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("PATCH %s = %d %s, want 400", tc.body, rec.Code, rec.Body)
			}
			if body := rec.Body.String(); strings.Contains(body, "light") || strings.Contains(body, "consult") {
				t.Errorf("PATCH %s answered %s, want an error echoing neither value", tc.body, body)
			}
			if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, before) {
				t.Errorf("config.json after the refused PATCH = %q (%v), want it unchanged %q", after, err, before)
			}
		})
	}
}
