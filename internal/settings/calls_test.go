package settings

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/marotte/internal/marotte"
)

type answer struct {
	Value    map[string]any `json:"value"`
	Tag      string         `json:"tag"`
	Code     string         `json:"code"`
	Reason   string         `json:"reason"`
	Fields   json.RawMessage
	Warnings []struct {
		Code, Field string
		Count       int
		OldestAt    time.Time `json:"oldest_at"`
	}
	Waits     []settingsapi.Effect
	Sections  json.RawMessage
	Confirmed bool
	Items     []struct {
		By, Section string
		Fields      []string
	}
}

// call sends one to s, from marotte's page or from a program.
func call(t *testing.T, s *Store, page bool, method, path, tag, body string) (int, answer, string) {
	t.Helper()
	h, err := s.Handler(sealed.New([32]byte{1}))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), method, "/api/settings/"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if body == "" {
		r.Header.Del("Content-Type")
	}
	if page {
		r.Header.Set("Origin", "http://marotte.test")
	}
	if tag != "" {
		r.Header.Set("If-Match", `"`+tag+`"`)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	var a answer
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
			t.Fatalf("%s %s = %d %s: %v", method, path, rec.Code, rec.Body, err)
		}
	}
	return rec.Code, a, rec.Body.String()
}

func tagOf(t *testing.T, s *Store, path string) string {
	t.Helper()
	status, a, body := call(t, s, true, http.MethodGet, path, "", "")
	if status != http.StatusOK || a.Tag == "" {
		t.Fatalf("GET %s = %d %s", path, status, body)
	}
	return a.Tag
}

func confirm(t *testing.T, s *Store) {
	t.Helper()
	if status, _, body := call(t, s, true, http.MethodPost, "confirm", tagOf(t, s, "sections"), ""); status != http.StatusNoContent {
		t.Fatalf("confirm = %d %s", status, body)
	}
}

// A section is saved whole, by its own call or by a PATCH, and both go by the same values at once.
func TestCalls_SaveWhatAPatchReads(t *testing.T) {
	s := Open(t.Context(), newFile(t), AgentDirs{}, Past{})
	for _, sec := range all.Names() {
		status, a, body := call(t, s, false, http.MethodGet, sec, "", "")
		if status != http.StatusOK {
			t.Fatalf("GET %s = %d %s", sec, status, body)
		}
		whole, err := json.Marshal(map[string]any{"value": a.Value})
		if err != nil {
			t.Fatal(err)
		}
		if status, _, body := call(t, s, true, http.MethodPut, sec, a.Tag, string(whole)); status != http.StatusOK {
			t.Errorf("PUT %s with what it answered = %d %s", sec, status, body)
		}
	}
	s.TakeLanded()

	mustPatch(t, s, `{"debug_logs": true}`)
	_, a, _ := call(t, s, false, http.MethodGet, "app", "", "")
	a.Value["interrupt_mode"] = "queue"
	whole, _ := json.Marshal(map[string]any{"value": a.Value})
	if status, _, body := call(t, s, false, http.MethodPut, "app", a.Tag, string(whole)); status != http.StatusOK {
		t.Fatalf("PUT app = %d %s", status, body)
	}
	if v := s.Now(); !v.DebugLogs || v.InterruptMode != "queue" {
		t.Errorf("after a PATCH and a PUT: debug_logs %v, interrupt_mode %q", v.DebugLogs, v.InterruptMode)
	}
	if changed, saved := s.TakeLanded(); !saved || !slices.Equal(changed, []string{"interrupt_mode"}) {
		t.Errorf("TakeLanded = %v, %v; want interrupt_mode", changed, saved)
	}
	if _, saved := s.TakeLanded(); saved {
		t.Error("TakeLanded says it twice")
	}
	other := strings.Replace(string(whole), `"debug_logs":true`, `"debug_logs":false`, 1)
	if status, a, _ := call(t, s, false, http.MethodPut, "app", a.Tag, other); status != http.StatusPreconditionFailed || a.Code != "stale_version" {
		t.Errorf("PUT under an old tag = %d %s", status, a.Code)
	}
	_, a, body := call(t, s, false, http.MethodGet, "changes", "", "")
	if len(a.Items) == 0 || a.Items[0].By != ByProgram || a.Items[0].Section != "app" || !slices.Equal(a.Items[0].Fields, []string{"interrupt_mode"}) {
		t.Errorf("changes = %s", body)
	}
}

// What PATCH refuses a program, these calls refuse as well, and a file of settings is no way around it.
func TestCalls_WhatTakesAPerson(t *testing.T) {
	s := Open(t.Context(), newFile(t), AgentDirs{}, Past{HasData: true})
	_, sec, _ := call(t, s, false, http.MethodGet, "security", "", "")
	sec.Value["workspace_trust"] = "untrusted"
	whole, _ := json.Marshal(map[string]any{"value": sec.Value})
	_, _, file := call(t, s, false, http.MethodGet, "export", "", "")
	for name, c := range map[string]struct{ method, path, tag, body string }{
		"the security settings": {http.MethodPut, "security", sec.Tag, string(whole)},
		"a file":                {http.MethodPost, "import", "", file},
		"a yes":                 {http.MethodPost, "confirm", tagOf(t, s, "sections"), ""},
	} {
		if status, a, body := call(t, s, false, c.method, c.path, c.tag, c.body); status != http.StatusForbidden {
			t.Errorf("%s from a program = %d %s (%s)", name, status, a.Code, body)
		}
	}
	if s.Effective().Confirmed || s.Chosen().WorkspaceTrust != "trusted" {
		t.Errorf("a program's calls did something: confirmed %v, trust %q", s.Effective().Confirmed, s.Chosen().WorkspaceTrust)
	}
	if status, _, body := call(t, s, true, http.MethodPut, "security", sec.Tag, string(whole)); status != http.StatusOK || s.Now().WorkspaceTrust != "untrusted" {
		t.Errorf("a person's save = %d %s", status, body)
	}
}

func TestCalls_AFileOutAndIn(t *testing.T) {
	from := Open(t.Context(), newFile(t), AgentDirs{}, Past{})
	for name := range ruleCases {
		if i := len(ruleCases[name].good); i > 0 {
			mustPatch(t, from, `{"`+name+`": `+ruleCases[name].good[0]+`}`)
		}
	}
	mustPatch(t, from, `{"theme": "dark", "last_merge_method": "squash"}`)
	status, _, file := call(t, from, true, http.MethodGet, "export", "", "")
	if status != http.StatusOK || strings.Contains(file, "held_kiro_settings") {
		t.Fatalf("export = %d %s", status, file)
	}

	to := Open(t.Context(), newFile(t), AgentDirs{}, Past{})
	before := valuesJSON(t, to)
	for name, bad := range map[string]string{
		"a value that does not pass": strings.Replace(file, `"nightly_backup": false`, `"nightly_backup": "no"`, 1),
		"a number out of its bounds": strings.Replace(file, `"chat_retention_days": -1`, `"chat_retention_days": 99999`, 1),
		"something nobody remembers": strings.Replace(file, `"last_merge_method"`, `"held_kiro_settings"`, 1),
		"no file of settings":        `{"a": 1}`,
	} {
		if bad == file {
			t.Fatalf("%s: the file holds nothing to spoil:\n%s", name, file)
		}
		if status, _, body := call(t, to, true, http.MethodPost, "import", "", bad); status < 400 || valuesJSON(t, to) != before {
			t.Errorf("%s = %d %s, or something of it was taken", name, status, body)
		}
	}
	if status, _, body := call(t, to, true, http.MethodPost, "import", "", file); status != http.StatusOK {
		t.Fatalf("import = %d %s", status, body)
	}
	if a, b := valuesJSON(t, from), valuesJSON(t, to); a != b {
		t.Errorf("a file out and in gives\n%s\nwant\n%s", b, a)
	}
	if to.Effective().Confirmed || to.Now().May(settingsapi.Deletes) || to.Now().May(settingsapi.Trusts) {
		t.Error("what a file changed counts without a yes")
	}
	confirm(t, to)
	if !to.Effective().Confirmed {
		t.Error("the yes does not count")
	}
}

// A file from before a setting existed says nothing about it.
func TestCalls_AFileLeavesWhatItDoesNotName(t *testing.T) {
	s := Open(t.Context(), newFile(t), AgentDirs{}, Past{})
	mustPatch(t, s, `{"supervised_default": true, "bot_auto_approve": false, "agent_ignore_files": [".secretignore"]}`)
	_, _, file := call(t, s, true, http.MethodGet, "export", "", "")
	for _, gone := range []string{`"supervised_default": true,`, `"agent_ignore_files": [
        ".secretignore"
      ],`} {
		if !strings.Contains(file, gone) {
			t.Fatalf("no %s in\n%s", gone, file)
		}
		file = strings.Replace(file, gone, "", 1)
	}
	if status, _, body := call(t, s, true, http.MethodPost, "import", "", file); status != http.StatusOK {
		t.Fatalf("import = %d %s", status, body)
	}
	if v := s.Chosen(); !v.SupervisedDefault || !slices.Equal(v.AgentIgnoreFiles, []string{".secretignore"}) {
		t.Errorf("after it: supervised %v, ignores %v; want both as they were", v.SupervisedDefault, v.AgentIgnoreFiles)
	}
}

// Whoever brings a file in can be shown what it changes first, and then brings in exactly that.
func TestCalls_AFileIsTakenInAsItWasChecked(t *testing.T) {
	from := Open(t.Context(), newFile(t), AgentDirs{}, Past{})
	mustPatch(t, from, `{"chat_retention_days": 3, "theme": "light"}`)
	_, _, file := call(t, from, true, http.MethodGet, "export", "", "")
	s := Open(t.Context(), newFile(t), AgentDirs{}, Past{})
	s.CountsLosses(func(context.Context, int) (settingsapi.Loss, error) { return settingsapi.Loss{Count: 12}, nil })
	check := func() (body, tag string) {
		t.Helper()
		status, a, body := call(t, s, true, http.MethodPost, "import/check", "", file)
		if status != http.StatusOK {
			t.Fatalf("the check = %d %s", status, body)
		}
		return body, a.Tag
	}
	before := valuesJSON(t, s)
	body, tag := check()
	for _, want := range []string{`"changed":{"chats":["chat_retention_days"]}`, `"chat_retention_days":3`, `"tables":[{"name":"remembered","removed":0,"added":1}]`, `"field":"chats.chat_retention_days","count":12`} {
		if !strings.Contains(body, want) {
			t.Errorf("the check = %s, want %s in it", body, want)
		}
	}
	if valuesJSON(t, s) != before {
		t.Error("the check changed something")
	}

	mustPatch(t, s, `{"debug_logs": true}`)
	if status, a, _ := call(t, s, true, http.MethodPost, "import?tag="+tag, "", file); a.Code != "stale_version" || valuesJSON(t, s) == before {
		t.Errorf("after another save = %d %s, want stale_version", status, a.Code)
	}
	if s.Chosen().ChatRetentionDays != 7 {
		t.Error("the file was taken in all the same")
	}
	_, tag = check()
	if status, _, body := call(t, s, true, http.MethodPost, "import?tag="+tag, "", file); status != http.StatusOK || s.Chosen().ChatRetentionDays != 3 {
		t.Errorf("import = %d %s, %d days", status, body, s.Chosen().ChatRetentionDays)
	}
}

// Only what a file changed waits for the next yes.
func TestCalls_AFileHoldsBackWhatItChanged(t *testing.T) {
	folder := t.TempDir()
	for name, c := range map[string]struct {
		patch string
		waits settingsapi.Effect
	}{
		"trust": {`{"additional_directories": ["` + folder + `"]}`, settingsapi.Trusts},
		"start": {`{"workflows_enabled": false}`, settingsapi.Starts},
	} {
		from, f := Open(t.Context(), newFile(t), AgentDirs{}, Past{}), newFile(t)
		mustPatch(t, from, c.patch)
		_, _, file := call(t, from, true, http.MethodGet, "export", "", "")
		s := Open(t.Context(), f, AgentDirs{}, Past{})
		if status, _, body := call(t, s, true, http.MethodPost, "import", "", file); status != http.StatusOK {
			t.Fatalf("%s: import = %d %s", name, status, body)
		}
		for when, s := range map[string]*Store{"at once": s, "at the next start": Open(t.Context(), f, AgentDirs{}, Past{HasData: true})} {
			if s.Now().May(c.waits) || !s.Now().May(settingsapi.Deletes) || len(s.Now().AdditionalDirectories) != 0 {
				t.Errorf("%s, %s: may %v, may delete %v, folders %v; want it held back alone", name, when, s.Now().May(c.waits), s.Now().May(settingsapi.Deletes), s.Now().AdditionalDirectories)
			}
		}
		s = Open(t.Context(), f, AgentDirs{}, Past{HasData: true})
		if isClosed(s.WhenStarted()) {
			t.Errorf("%s: a start before the yes lets the agent begin", name)
		}
		confirm(t, s)
		if want := len(from.Now().AdditionalDirectories); !isClosed(s.WhenStarted()) || !s.Now().May(c.waits) || len(s.Now().AdditionalDirectories) != want {
			t.Errorf("%s: after the yes started %v, folders %v", name, isClosed(s.WhenStarted()), s.Now().AdditionalDirectories)
		}
	}
}

// At 0 nothing goes by its age: what was closed under "for ever" lies there still.
func TestShortens_IsWhereMoreGoesByAgeThanBefore(t *testing.T) {
	for _, tc := range []struct {
		was, now int
		want     bool
	}{
		{-1, 0, true},
		{-1, 7, true},
		{0, 7, true},
		{30, 7, true},
		{7, 0, true},
		{7, 30, false},
		{7, 7, false},
		{0, 0, false},
		{-1, -1, false},
		{0, -1, false},
		{7, -1, false},
	} {
		if got := len(shortens(marotte.ChatSettings{ChatRetentionDays: tc.was}, marotte.ChatSettings{ChatRetentionDays: tc.now})) > 0; got != tc.want {
			t.Errorf("%d to %d days = %v, want %v", tc.was, tc.now, got, tc.want)
		}
	}
	s := Open(t.Context(), newFile(t), AgentDirs{}, Past{})
	mustPatch(t, s, `{"chat_retention_days": -1}`)
	mustPatch(t, s, `{"chat_retention_days": 0}`)
	s.file.(openFile).run(t, "delete from settingsapi_shorter")
	mustPatch(t, s, `{"chat_retention_days": 7}`)
	if _, ok := s.DaysKept(t.Context()); ok {
		t.Error("from 0 to 7 days there is no day to think again")
	}
}

// The question says that nothing is deleted before tomorrow, so nothing is.
func TestMayDelete_NothingGoesForADayAfterAYes(t *testing.T) {
	f := newFile(t)
	s := Open(t.Context(), f, AgentDirs{}, Past{HasData: true})
	confirm(t, s)
	if _, days := s.DaysKept(t.Context()); days || s.PrunesStepLogs(t.Context()) || s.MayDelete(t.Context()) || !s.Now().NightlyBackup {
		t.Errorf("right after the yes: by days %v, step logs %v, an old backup %v; want none, and a backup made", days, s.PrunesStepLogs(t.Context()), s.MayDelete(t.Context()))
	}
	f.run(t, "update settingsapi_shorter set again_at = saved_at - 86400000, saved_at = saved_at - 172800000")
	if _, days := s.DaysKept(t.Context()); !days || !s.PrunesStepLogs(t.Context()) || !s.MayDelete(t.Context()) {
		t.Errorf("a day later: by days %v, step logs %v, an old backup %v; want all", days, s.PrunesStepLogs(t.Context()), s.MayDelete(t.Context()))
	}
}

// Whoever types a smaller number has a day to set it right, whichever way it was saved.
func TestDaysKept_ShorterDeletesNothingForADay(t *testing.T) {
	for name, save := range map[string]func(*Store){
		"a PATCH": func(s *Store) { mustPatch(t, s, `{"chat_retention_days": 3}`) },
		"a call": func(s *Store) {
			_, a, _ := call(t, s, false, http.MethodGet, "chats", "", "")
			a.Value["chat_retention_days"] = 3
			whole, _ := json.Marshal(map[string]any{"value": a.Value})
			if status, _, body := call(t, s, false, http.MethodPut, "chats", a.Tag, string(whole)); status != http.StatusOK {
				t.Fatalf("PUT chats = %d %s", status, body)
			}
		},
	} {
		f := newFile(t)
		s := Open(t.Context(), f, AgentDirs{}, Past{})
		mustPatch(t, s, `{"chat_retention_days": 30}`)
		if _, ok := s.DaysKept(t.Context()); !ok {
			t.Errorf("%s: more days than before spare something", name)
		}
		save(s)
		for when, s := range map[string]*Store{"at once": s, "at the next start": Open(t.Context(), f, AgentDirs{}, Past{HasData: true})} {
			if days, ok := s.DaysKept(t.Context()); ok || days != 3 {
				t.Errorf("%s, %s: DaysKept = %d, %v; want nothing deleted yet", name, when, days, ok)
			}
		}
		f.run(t, "update settingsapi_shorter set saved_at = saved_at - 86400000")
		s = Open(t.Context(), f, AgentDirs{}, Past{HasData: true})
		if days, ok := s.DaysKept(t.Context()); ok {
			t.Errorf("%s, at a start a day later: DaysKept = %d, %v; want one more day, since marotte can have been off", name, days, ok)
		}
		f.run(t, "update settingsapi_shorter set again_at = again_at - 86400000")
		for when, s := range map[string]*Store{"while marotte runs": s, "at a start": Open(t.Context(), f, AgentDirs{}, Past{HasData: true})} {
			if days, ok := s.DaysKept(t.Context()); !ok || days != 3 {
				t.Errorf("%s, a day later %s: DaysKept = %d, %v; want 3 days in force", name, when, days, ok)
			}
		}
	}
	s := Open(t.Context(), newFile(t), AgentDirs{}, Past{})
	mustPatch(t, s, `{"chat_retention_days": 0}`)
	if s.KeepsClosed() {
		t.Error("a chat that a person closes with 0 days stays")
	}
}

func TestCalls_TheCheckSaysWhatFewerDaysDelete(t *testing.T) {
	s := Open(t.Context(), newFile(t), AgentDirs{}, Past{})
	oldest := time.Date(2026, 3, 3, 0, 0, 0, 0, time.UTC)
	s.CountsLosses(func(_ context.Context, days int) (settingsapi.Loss, error) {
		return settingsapi.Loss{Count: 200 + days, OldestAt: oldest}, nil
	})
	_, a, _ := call(t, s, false, http.MethodGet, "chats", "", "")
	same, _ := json.Marshal(map[string]any{"value": a.Value})
	if _, checked, body := call(t, s, false, http.MethodPost, "chats/check", "", string(same)); len(checked.Warnings) != 0 {
		t.Errorf("the days of now delete something more: %s", body)
	}
	waiting := Open(t.Context(), newFile(t), AgentDirs{}, Past{HasData: true})
	waiting.CountsLosses(s.losses)
	if _, _, body := call(t, waiting, false, http.MethodGet, "sections", "", ""); !strings.Contains(body, `"deletes":[{"oldest_at":"2026-03-03T00:00:00Z","field":"chat_retention_days","count":207}]`) {
		t.Errorf("the list before a yes = %s, want what the 7 days of now will delete", body)
	}
	waiting.CountsLosses(func(context.Context, int) (settingsapi.Loss, error) {
		return settingsapi.Loss{}, errors.New("a made-up fault")
	})
	if _, _, body := call(t, waiting, false, http.MethodGet, "sections", "", ""); !strings.Contains(body, `"field":"chat_retention_days","count":2147483647}]`) {
		t.Errorf("the list where nobody could count = %s, want it to say so", body)
	}
	confirm(t, waiting) // a person can say yes all the same
	a.Value["chat_retention_days"] = 3
	whole, _ := json.Marshal(map[string]any{"value": a.Value})
	status, checked, body := call(t, s, false, http.MethodPost, "chats/check", "", string(whole))
	if status != http.StatusOK || len(checked.Warnings) != 1 || checked.Warnings[0].Code != "save_deletes" || checked.Warnings[0].Count != 203 || !checked.Warnings[0].OldestAt.Equal(oldest) {
		t.Errorf("check = %d %s; want one warning of 203 since March", status, body)
	}
}
