package agent

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/botfile"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/keyedrate"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rule"
	"github.com/cplieger/marotte/internal/testsupport"
)

// importModels is the catalog the import tests judge a file's model against: the golden's model with three tiers,
// the drafts' model, a tierless one and a hidden one the account is still offered.
func importModels() []marotte.SessionModel {
	return []marotte.SessionModel{
		{ID: "claude-sonnet-4.5", Name: "Claude Sonnet 4.5", EffortTiers: []string{"low", "medium", "high"}, DefaultEffortLevel: "medium"},
		{ID: "model-a", Name: "Model A", EffortTiers: []string{"low", "medium", "high", "max"}, DefaultEffortLevel: "high"},
		{ID: "flat-model", Name: "Flat"},
		{ID: "old-model", Name: "Old", Description: "[legacy] retiring", EffortTiers: []string{"low", "high"}, DefaultEffortLevel: "low"},
	}
}

// importHub is a runtime whose catalog serves importModels.
func importHub(t *testing.T) (*Runtime, *testChatStore) {
	t.Helper()
	h, cs, _ := newTestHub(t)
	h.coord.catalog.SetModels(importModels())
	return h, cs
}

// seedImportDraft writes the draft id on model at effort, its Supervised switch as given.
func seedImportDraft(t *testing.T, cs *testChatStore, id marotte.ChatID, model, effort string, supervised bool) {
	t.Helper()
	if _, err := cs.Mutate(t.Context(), id, func(c *marotte.Chat, _ bool) bool {
		c.Name, c.NameSetByUser, c.CurrentModeID = marotte.DefaultBotName, true, marotte.BotRoleID
		c.Model, c.Effort, c.SupervisedMode = model, effort, supervised
		c.Bot = &marotte.Bot{SpecVersion: 1}
		return true
	}); err != nil {
		t.Fatalf("Setup: seed the draft: %v", err)
	}
}

// exampleBytes is the botfile golden, docs/bot-file.md's example file.
func exampleBytes(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "botfile", "testdata", "bot-file.golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// editExample is the example with old replaced by repl, which must be in it.
func editExample(t *testing.T, old, repl string) []byte {
	t.Helper()
	b := exampleBytes(t)
	if !bytes.Contains(b, []byte(old)) {
		t.Fatalf("Setup: the example holds no %q", old)
	}
	return bytes.Replace(b, []byte(old), []byte(repl), 1)
}

func importRoute(t *testing.T, rt *Runtime, id string, body []byte, contentType string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	rt.RegisterRoutes(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/bots/"+id+"/import", bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func importOK(t *testing.T, rt *Runtime, id string, body []byte) botfile.ImportAnswer {
	t.Helper()
	rec := importRoute(t, rt, id, body, "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("import = %d %s, want 200", rec.Code, rec.Body)
	}
	return decodeBody[botfile.ImportAnswer](t, rec)
}

// refusalBody is a refusal's body: its sentence, its code and the fields a 400 names.
type refusalBody struct {
	Error  string           `json:"error"`
	Code   string           `json:"code"`
	Fields []fieldErrorBody `json:"fields"`
}

// recordBytes is id's saved record and whether its bot.json exists, so a test can tell the import wrote nothing.
func recordBytes(t *testing.T, cs *testChatStore, id marotte.ChatID) (record []byte, botFile bool) {
	t.Helper()
	_, err := os.Lstat(filepath.Join(cs.Dir(), string(id), "bot.json"))
	return []byte(testsupport.ChatHead(t, cs.Dir(), string(id))), err == nil
}

func TestBotExportRoute_AnswersTheBotsFile(t *testing.T) {
	tempHome(t)
	h, cs, _ := newTestHub(t)
	seedSetupBot(t, cs, true)
	const marker = "zqx-memory-marker"
	writeBotNotes(t, cs, "- "+marker+"\n", time.UnixMilli(1_700_000_456_000))

	rec := getRoute(t, h, "/api/bots/c1/export")

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/bots/c1/export = %d %s, want 200", rec.Code, rec.Body)
	}
	copyOnDisk, err := os.ReadFile(filepath.Join(cs.Dir(), "c1", "bot.json"))
	if err != nil {
		t.Fatalf("bot.json: %v", err)
	}
	if !bytes.Equal(rec.Body.Bytes(), copyOnDisk) {
		t.Errorf("body =\n%s\nwant the Bot's bot.json\n%s", rec.Body, copyOnDisk)
	}
	if got := decodeBody[botfile.File](t, rec); got.Format != botfile.Format || got.Goal != "Keep CI green." || got.Model != "model-a" {
		t.Errorf("file = %+v, want the Bot's setup", got)
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
	if got, want := rec.Header().Get("Content-Disposition"), chat.ExportDisposition("CI watcher", "c1", ".marotte-bot.json"); got != want {
		t.Errorf("Content-Disposition = %q, want %q", got, want)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	for name, b := range map[string][]byte{"the export": rec.Body.Bytes(), "bot.json": copyOnDisk} {
		if bytes.Contains(b, []byte(marker)) || bytes.Contains(b, []byte("memory_notes")) {
			t.Errorf("%s holds the memory notes:\n%s", name, b)
		}
	}
}

func TestBotExportRoute_RefusesAQuery(t *testing.T) {
	tempHome(t)
	h, cs, _ := newTestHub(t)
	seedSetupBot(t, cs, false)
	for _, q := range []string{"?memory=1", "?x", "?="} {
		if rec := getRoute(t, h, "/api/bots/c1/export"+q); rec.Code != http.StatusBadRequest {
			t.Errorf("GET export%s = %d, want 400", q, rec.Code)
		}
	}
}

func TestBotExportRoute_RefusesADraft(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	seedImportDraft(t, cs, "c1", "model-a", "high", true)

	rec := getRoute(t, h, "/api/bots/c1/export")

	if rec.Code != http.StatusConflict {
		t.Fatalf("GET export of a draft = %d %s, want 409", rec.Code, rec.Body)
	}
	if got := decodeBody[refusalBody](t, rec); got.Code != "bot_draft" || got.Error != "Create the Bot first to export it" {
		t.Errorf("body = %+v, want bot_draft with its sentence", got)
	}
}

func TestBotExportRoute_IsNotFoundForAChatThatIsNoBot(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	seedChain(t, cs, "c-plain", "sess_a")
	for _, path := range []string{"/api/bots/c-plain/export", "/api/bots/c-gone/export"} {
		rec := getRoute(t, h, path)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, rec.Code)
			continue
		}
		if got := decodeBody[refusalBody](t, rec); got.Code != "bot_not_found" || got.Error != "This chat is not a Bot." {
			t.Errorf("GET %s body = %+v, want bot_not_found with its sentence", path, got)
		}
	}
}

// The refusals that need no file come before the body is read, each with its own status.
func TestBotImportRoute_RefusesBeforeReadingTheFile(t *testing.T) {
	t.Parallel()
	h, cs := importHub(t)
	seedChain(t, cs, "c-plain", "sess_a")
	seedRulesBot(t, cs, "c-started", everyRule("R1", "T1", 15))
	seedImportDraft(t, cs, "c1", "model-a", "high", false)
	file := exampleBytes(t)

	cases := []struct {
		name, id, contentType string
		body                  []byte
		status                int
		code, text            string
	}{
		{"an unknown chat", "c-gone", "application/json", file, http.StatusNotFound, "bot_not_found", "This chat is not a Bot."},
		{"a chat that is no Bot", "c-plain", "application/json", file, http.StatusNotFound, "bot_not_found", "This chat is not a Bot."},
		{"a started Bot", "c-started", "application/json", file, http.StatusConflict, "bot_not_draft", ""},
		{"another content type", "c1", "text/plain", file, http.StatusUnsupportedMediaType, "", ""},
		{"no content type", "c1", "", file, http.StatusUnsupportedMediaType, "", ""},
		{
			"a file over the bound", "c1", "application/json", bytes.Repeat([]byte(" "), botfile.MaxFileBytes+1),
			http.StatusRequestEntityTooLarge, "", "This file is over 4 MB, more than this marotte imports.",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := importRoute(t, h, tc.id, tc.body, tc.contentType)
			if rec.Code != tc.status {
				t.Fatalf("import = %d %s, want %d", rec.Code, rec.Body, tc.status)
			}
			got := decodeBody[refusalBody](t, rec)
			if tc.code != "" && got.Code != tc.code {
				t.Errorf("code = %q, want %q", got.Code, tc.code)
			}
			if tc.text != "" && got.Error != tc.text {
				t.Errorf("error = %q, want %q", got.Error, tc.text)
			}
		})
	}

	t.Run("a file at the bound is read", func(t *testing.T) {
		body := append(bytes.Repeat([]byte(" "), botfile.MaxFileBytes-len(file)), file...)
		if rec := importRoute(t, h, "c1", body, "application/json"); rec.Code != http.StatusOK {
			t.Errorf("import of %d bytes = %d %s, want 200", len(body), rec.Code, rec.Body)
		}
	})
	t.Run("a JSON content type with a charset", func(t *testing.T) {
		if rec := importRoute(t, h, "c1", file, "application/json; charset=utf-8"); rec.Code != http.StatusOK {
			t.Errorf("import = %d %s, want 200", rec.Code, rec.Body)
		}
	})
}

func TestBotImportRoute_LimitsEachBotToTenAMinute(t *testing.T) {
	t.Parallel()
	h, cs := importHub(t)
	now := time.Unix(1_700_000_000, 0)
	h.botImports = keyedrate.New(keyedrate.Config{Burst: 10, Every: 6 * time.Second, Now: func() time.Time { return now }})
	seedImportDraft(t, cs, "c1", "model-a", "high", false)
	seedImportDraft(t, cs, "c2", "model-a", "high", false)
	file := exampleBytes(t)

	for i := range 10 {
		if rec := importRoute(t, h, "c1", file, "application/json"); rec.Code != http.StatusOK {
			t.Fatalf("import #%d = %d %s, want 200", i+1, rec.Code, rec.Body)
		}
	}
	rec := importRoute(t, h, "c1", file, "application/json")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("the 11th import = %d, want 429", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "6" {
		t.Errorf("Retry-After = %q, want 6", got)
	}
	if rec := importRoute(t, h, "c2", file, "application/json"); rec.Code != http.StatusOK {
		t.Errorf("another Bot's import = %d, want 200: its bucket is its own", rec.Code)
	}
}

func TestBotImportRoute_WaitsForTheModelList(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	if ids := h.coord.catalog.servedIDs(); len(ids) != 0 {
		t.Fatalf("Setup: the catalog serves %v, want none", ids)
	}
	seedImportDraft(t, cs, "c1", "model-a", "high", false)

	rec := importRoute(t, h, "c1", exampleBytes(t), "application/json")

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("import before any model list = %d %s, want 503", rec.Code, rec.Body)
	}
	if got := decodeBody[refusalBody](t, rec); got.Code != "no_models" || got.Error != "The agent engine is starting. Try again in a moment." {
		t.Errorf("body = %+v, want no_models with its sentence", got)
	}
}

// Before any session has opened, the engine's pre-session template is the model list, as the session door and
// Settings judge a model by it: a fresh install's first import is not refused.
func TestBotImportRoute_JudgesTheModelByTheTemplateBeforeAnySession(t *testing.T) {
	t.Parallel()
	h, cs, br := newTestHub(t)
	br.setCallResult(methodKiroConfigTemplate, json.RawMessage(`{
	  "modes": {"currentModeId": "vibe", "availableModes": [{"id": "vibe", "name": "Default"}]},
	  "configOptions": [{"id": "model", "currentValue": "model-a", "options": [
	    {"value": "model-a", "name": "Model A"},
	    {"value": "claude-sonnet-4.5", "name": "Claude Sonnet 4.5"}
	  ]}]
	}`))
	if ids := h.coord.catalog.servedIDs(); len(ids) != 0 {
		t.Fatalf("Setup: a session advertised %v, want none", ids)
	}
	seedImportDraft(t, cs, "c1", "model-a", "", false)

	got := importOK(t, h, "c1", exampleBytes(t))

	if got.File.Model != "claude-sonnet-4.5" {
		t.Errorf("model = %q, want the file's, which the template serves", got.File.Model)
	}
	for _, n := range got.Notices {
		if n.Code == botfile.NoticeModel {
			t.Errorf("notice %+v, want none: the template serves the file's model", n)
		}
	}
}

// A valid file answers what the draft would take, and the read writes nothing: not the record, not its version and
// no chat_updated.
func TestBotImportRoute_AnswersTheFileAndWritesNothing(t *testing.T) {
	t.Parallel()
	h, cs := importHub(t)
	seedImportDraft(t, cs, "c1", "model-a", "high", false)
	before, hadBotFile := recordBytes(t, cs, "c1")
	updates := len(eventsOfType(h, marotte.EventChatUpdated))

	got := importOK(t, h, "c1", exampleBytes(t))

	want, errs := botfile.Decode(exampleBytes(t))
	if len(errs) > 0 {
		t.Fatalf("Setup: the example decodes with %+v", errs)
	}
	if !reflect.DeepEqual(got.File, want) {
		t.Errorf("file = %+v, want the example as it is %+v", got.File, want)
	}
	if len(got.Notices) != 0 || len(got.Errors) != 0 {
		t.Errorf("notices %+v errors %+v, want none", got.Notices, got.Errors)
	}
	after, hasBotFile := recordBytes(t, cs, "c1")
	if !bytes.Equal(after, before) || hasBotFile != hadBotFile {
		t.Errorf("the import wrote the chat:\n%s\nwant\n%s", after, before)
	}
	if c, _, _ := cs.Lookup(t.Context(), "c1"); c.Bot.SpecVersion != 1 {
		t.Errorf("spec_version = %d, want 1", c.Bot.SpecVersion)
	}
	if n := len(eventsOfType(h, marotte.EventChatUpdated)); n != updates {
		t.Errorf("chat_updated frames = %d, want %d: the import writes nothing", n, updates)
	}
}

func TestBotImportRoute_KeepsAServedModelAndNamesAnotherOne(t *testing.T) {
	t.Parallel()
	h, cs := importHub(t)
	seedImportDraft(t, cs, "c1", "model-a", "high", false)

	t.Run("a model the plan does not offer", func(t *testing.T) {
		got := importOK(t, h, "c1", editExample(t, `"model": "claude-sonnet-4.5"`, `"model": "claude-opus-4.1"`))
		if got.File.Model != "model-a" {
			t.Errorf("model = %q, want the draft's model-a", got.File.Model)
		}
		want := []botfile.Notice{{
			Field: "model", Code: botfile.NoticeModel,
			Text: "This file's model, claude-opus-4.1, is not on your plan here, so this Bot uses Model A. Pick another above.",
		}}
		if !slices.Equal(got.Notices, want) {
			t.Errorf("notices = %+v, want %+v", got.Notices, want)
		}
	})
	t.Run("a hidden model the plan still offers", func(t *testing.T) {
		got := importOK(t, h, "c1", editExample(t, `"model": "claude-sonnet-4.5"`, `"model": "old-model"`))
		if got.File.Model != "old-model" || len(got.Notices) != 0 {
			t.Errorf("model %q notices %+v, want old-model kept with no notice", got.File.Model, got.Notices)
		}
	})
	t.Run("a model the plan does not offer on a draft that names none", func(t *testing.T) {
		seedImportDraft(t, cs, "c-default", "", "", false)
		got := importOK(t, h, "c-default", editExample(t, `"model": "claude-sonnet-4.5"`, `"model": "claude-opus-4.1"`))
		want := "This file's model, claude-opus-4.1, is not on your plan here, so this Bot uses the default model. Pick another above."
		if got.File.Model != "" || len(got.Notices) == 0 || got.Notices[0].Text != want {
			t.Errorf("model %q notices %+v, want no model with %q", got.File.Model, got.Notices, want)
		}
	})
	t.Run("no model", func(t *testing.T) {
		got := importOK(t, h, "c1", editExample(t, `"model": "claude-sonnet-4.5"`, `"model": ""`))
		if got.File.Model != "model-a" || len(got.Notices) != 0 {
			t.Errorf("model %q notices %+v, want the draft's model-a with no notice", got.File.Model, got.Notices)
		}
	})
}

// The effort is decided as a model switch landing on the answer's model decides it.
func TestBotImportRoute_DecidesTheEffortAsAModelSwitchLands(t *testing.T) {
	t.Parallel()
	h, cs := importHub(t)
	seedImportDraft(t, cs, "c1", "model-a", "high", false)
	draft, _, _ := cs.Lookup(t.Context(), "c1")

	cases := []struct {
		name, model, effort, wantEffort, wantNotice string
	}{
		{"an effort the model offers", "claude-sonnet-4.5", "high", "high", ""},
		{"an effort the model lacks", "claude-sonnet-4.5", "max", "medium", "This model does not offer the file's effort, max, so it uses medium."},
		{"a model with no effort setting", "flat-model", "high", "", "This model does not offer the file's effort, high, so it uses no effort setting."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file := editExample(t, `"model": "claude-sonnet-4.5"`, `"model": "`+tc.model+`"`)
			file = bytes.Replace(file, []byte(`"effort": "high"`), []byte(`"effort": "`+tc.effort+`"`), 1)
			got := importOK(t, h, "c1", file)

			in := h.coord.effortInputFor(draft, tc.model, marotte.EffortLevel(tc.effort))
			if d := resolveEffort(&in); d.pref != tc.wantEffort {
				t.Fatalf("Setup: the switch's decision is %q, the case wants %q", d.pref, tc.wantEffort)
			}
			if got.File.Effort != tc.wantEffort {
				t.Errorf("effort = %q, want %q", got.File.Effort, tc.wantEffort)
			}
			var want []botfile.Notice
			if tc.wantNotice != "" {
				want = []botfile.Notice{{Field: "effort", Code: botfile.NoticeEffort, Text: tc.wantNotice}}
			}
			if !slices.Equal(got.Notices, want) {
				t.Errorf("notices = %+v, want %+v", got.Notices, want)
			}
		})
	}
}

// A file never turns Supervised off by itself; it can turn it on.
func TestBotImportRoute_KeepsSupervisedOn(t *testing.T) {
	t.Parallel()
	h, cs := importHub(t)
	seedImportDraft(t, cs, "c-on", "model-a", "high", true)
	seedImportDraft(t, cs, "c-off", "model-a", "high", false)
	off := exampleBytes(t)
	on := editExample(t, `"supervised": false`, `"supervised": true`)
	kept := []botfile.Notice{{
		Field: "supervised", Code: botfile.NoticeSupervised,
		Text: "This file turns Supervised off. It stays on until you turn it off here.",
	}}

	cases := []struct {
		name, draft string
		file        []byte
		want        bool
		notices     []botfile.Notice
	}{
		{"a file turning it off on a draft with it on", "c-on", off, true, kept},
		{"a file turning it off on a draft with it off", "c-off", off, false, nil},
		{"a file turning it on", "c-off", on, true, nil},
		{"a file keeping it on", "c-on", on, true, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := importOK(t, h, tc.draft, tc.file)
			if got.File.Supervised != tc.want || !slices.Equal(got.Notices, tc.notices) {
				t.Errorf("supervised %v notices %+v, want %v %+v", got.File.Supervised, got.Notices, tc.want, tc.notices)
			}
		})
	}
}

// No built kind widens what a Bot does, so a time rule arrives as the file has it, enabled and with no notice.
func TestBotImportRoute_ATimeRuleArrivesEnabled(t *testing.T) {
	t.Parallel()
	h, cs := importHub(t)
	seedImportDraft(t, cs, "c1", "model-a", "high", false)

	got := importOK(t, h, "c1", exampleBytes(t))

	if len(got.File.Rules) != 1 || !got.File.Rules[0].Spec.Enabled || len(got.Notices) != 0 {
		t.Errorf("rules %+v notices %+v, want the every rule enabled with no notice", got.File.Rules, got.Notices)
	}
}

// The answer says which account is missing only when the accounts could be read.
func TestBotImportRoute_SaysWhichGitAccountIsNotHere(t *testing.T) {
	t.Parallel()
	body := editExample(t, `"kind": "every",
            "every": {
              "anchor": "idle",
              "minutes": 120
            }`, `"kind": "forge_reconnect", "git": {"connection": "gitea:git.example.com"},
            "limits": {"hold": "fifo", "max_per_hour": 12, "hold_cap": 10}`)
	for _, tc := range []struct {
		name string
		read bool
		want []string
	}{
		{"the accounts are read", true, []string{"rules[0].triggers[0].git.connection"}},
		{"the accounts cannot be read", false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, cs := importHub(t)
			h.SetGitAccounts(func() ([]rule.Account, bool) { return nil, tc.read })
			seedImportDraft(t, cs, "c1", "model-a", "high", false)

			got := importOK(t, h, "c1", body)

			var fields []string
			for _, n := range got.Notices {
				fields = append(fields, n.Field)
			}
			if !slices.Equal(fields, tc.want) {
				t.Errorf("notices at %v, want at %v", fields, tc.want)
			}
			if tr := got.File.Rules[0].Spec.Triggers[0]; tr.Git == nil || tr.Git.Connection != "gitea:git.example.com" {
				t.Errorf("trigger %+v, want it as the file has it", tr)
			}
		})
	}
}

// A refused file answers every error where bot_save would answer it, and leaves the draft as it was.
func TestBotImportRoute_RefusesAtBotSavesPaths(t *testing.T) {
	t.Parallel()
	h, cs := importHub(t)
	seedImportDraft(t, cs, "c1", "model-a", "high", false)
	seedImportDraft(t, cs, "c2", "model-a", "high", false)
	before, _ := recordBytes(t, cs, "c1")
	file := editExample(t, `"minutes": 120`, `"minutes": 1`)

	rec := importRoute(t, h, "c1", file, "application/json")

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("import = %d %s, want 400", rec.Code, rec.Body)
	}
	got := decodeBody[refusalBody](t, rec)
	f, _ := botfile.Decode(exampleBytes(t))
	spec, err := json.Marshal(f.Rules[0].Spec)
	if err != nil {
		t.Fatal(err)
	}
	spec = bytes.Replace(spec, []byte(`"minutes":120`), []byte(`"minutes":1`), 1)
	save := postCmd(t, h, botSaveCmd(t, "c2", marotte.BotSaveCommand{
		Name: f.Name, Goal: f.Goal, Steering: f.Steering, Memory: f.Memory, Start: true, BaseVersion: 1,
		Rules: []marotte.BotRuleSave{{RuleID: f.Rules[0].ID, Spec: spec}},
	}))
	if save.Code != http.StatusBadRequest {
		t.Fatalf("Setup: bot_save of the same rule = %d %s, want 400", save.Code, save.Body)
	}
	saved := decodeBody[refusalBody](t, save)
	if len(got.Fields) == 0 || !slices.Equal(got.Fields, saved.Fields) {
		t.Errorf("import fields = %+v, want bot_save's %+v", got.Fields, saved.Fields)
	}
	if after, _ := recordBytes(t, cs, "c1"); !bytes.Equal(after, before) {
		t.Errorf("the refused import wrote the draft")
	}
}

// A file with memory notes is refused at the top by position, naming no byte of the key, and the draft is left;
// the same file without them imports.
func TestBotImportRoute_RefusesMemoryNotes(t *testing.T) {
	t.Parallel()
	h, cs := importHub(t)
	seedImportDraft(t, cs, "c1", "model-a", "high", false)
	before, _ := recordBytes(t, cs, "c1")

	rec := importRoute(t, h, "c1", editExample(t, `"memory": true,`, `"memory": true, "memory_notes": "zqx notes",`), "application/json")

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("import with memory notes = %d %s, want 400", rec.Code, rec.Body)
	}
	got := decodeBody[refusalBody](t, rec)
	position := regexp.MustCompile(`^Field \d+ of this object is not part of a Bot file$`)
	if len(got.Fields) != 1 || got.Fields[0].Field != "" || !position.MatchString(got.Fields[0].Error) {
		t.Errorf("fields = %+v, want one top-level refusal by position", got.Fields)
	}
	if strings.Contains(rec.Body.String(), "memory_notes") || strings.Contains(rec.Body.String(), "zqx") {
		t.Errorf("body %s quotes the file", rec.Body)
	}
	if after, _ := recordBytes(t, cs, "c1"); !bytes.Equal(after, before) {
		t.Errorf("the refused import wrote the draft")
	}
	importOK(t, h, "c1", exampleBytes(t))
}

// An import's log lines name the chat and the refusal, never the file's text.
func TestBotImportRoute_LogsNoFileText(t *testing.T) {
	logs := captureLogs(t) // not parallel: swaps the slog default
	h, cs := importHub(t)
	seedImportDraft(t, cs, "c1", "model-a", "high", false)
	const marker = "zqx-goal-marker"
	withGoal := editExample(t, `"goal": "Keep CI green`, `"goal": "`+marker+` Keep CI green`)

	importOK(t, h, "c1", withGoal)
	refused := bytes.Replace(withGoal, []byte(`"minutes": 120`), []byte(`"minutes": 1`), 1)
	if rec := importRoute(t, h, "c1", refused, "application/json"); rec.Code != http.StatusBadRequest {
		t.Fatalf("Setup: the refused import = %d, want 400", rec.Code)
	}
	if rec := importRoute(t, h, "c1", []byte(`{"format": "marotte-bot", "`+marker), "application/json"); rec.Code != http.StatusBadRequest {
		t.Fatalf("Setup: the broken import = %d, want 400", rec.Code)
	}

	out := logs.String()
	if strings.Contains(out, marker) {
		t.Errorf("the log holds the file's text:\n%s", out)
	}
	if n := strings.Count(out, `"msg":"bot import refused"`); n != 2 || !strings.Contains(out, `"chat_id":"c1"`) {
		t.Errorf("log =\n%s\nwant two bot import refused lines naming c1", out)
	}
}
