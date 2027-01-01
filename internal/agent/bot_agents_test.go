package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/policyfile"
	"github.com/cplieger/marotte/internal/steering"
)

// The way an agent goes, with the guide's own examples: a rule tried, the Bot saved and started, and its first message
// from the agent.
func TestBotSave_AnAgentStartsABotOnceThePersonAllowsIt(t *testing.T) {
	br := reporting(marotte.BotRoleID, marotte.DefaultModeID, marotte.BotRoleID)
	h, cs := botRuntimeWith(t, []Option{WithConfigDir(t.TempDir())}, br)
	seedBotDraft(t, cs, "c-bot")
	if _, err := cs.Mutate(t.Context(), "c-own", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.SecurityProfile = "Plan", policyfile.ProfileGuarded
		return true
	}); err != nil {
		t.Fatal(err)
	}
	guide := steering.New(steering.Config{ConfigDir: h.lifecycle.configDir})
	allow := func(on string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(h.lifecycle.configDir, "config.json"), []byte(`{"bots_by_agents_enabled":`+on+`}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	allow("true")
	_, rest, _ := strings.Cut(guide.BotGuide(t.Context(), "c-own"), "<<'JSON'\n")
	try, rest, _ := strings.Cut(rest, "\nJSON\n")
	_, rest, _ = strings.Cut(rest, "<<'JSON'\n")
	save, _, _ := strings.Cut(rest, "\nJSON\n")
	save = strings.ReplaceAll(save, "BOT_ID", "c-bot")
	_, event, _ := strings.Cut(guide.BotGuide(t.Context(), "c-own"), "such as an issue that opens:\n\n")
	event, _, _ = strings.Cut(event, "\n")
	save = strings.Replace(save, `}],"start"`, `},{"rule_id":"r2","spec":`+event+`}],"start"`, 1)
	send := func() *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/command", strings.NewReader(save))
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.handleCommand(rec, r)
		return rec
	}
	allow("false")
	if rec := send(); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "owner_only") {
		t.Fatalf("with the switch off = %d %s, want 403 owner_only", rec.Code, rec.Body)
	}
	allow("true")
	if rec := postJSONRoute(t, h, "/api/bots/c-bot/rules/test", json.RawMessage(try)); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"fire"`) {
		t.Fatalf("the rule tried = %d %s", rec.Code, rec.Body)
	}
	if rec := send(); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "kickoff_error") {
		t.Fatalf("with it on = %d %s", rec.Code, rec.Body)
	}
	if c, _, _ := cs.Lookup(t.Context(), "c-bot"); c.Name != "Morning plan" || len(c.Bot.Rules) != 2 || c.Bot.Rules[1].Spec.Triggers[0].Git.Authors[0] != "octocat" {
		t.Errorf("the guide's save made %q with %+v", c.Name, c.Bot.Rules)
	}
	waitFor(t, func() bool { return len(closesOf(t, logOf(t, cs, "c-bot"))) == 1 })
	opens := opensOf(t, logOf(t, cs, "c-bot"))
	if len(opens) != 1 || opens[0].Prompt == nil || opens[0].Prompt.Caller == nil || opens[0].Prompt.Caller.Label != "an agent in Plan" {
		t.Errorf("the first message = %+v, want it from the agent", opens)
	}
	if opts := br.lastSessionOpts(); opts == nil || len(opts.Presets) != 1 || opts.Presets[0] != policyfile.PresetReadWorkspace {
		t.Errorf("the Bot's session opens with %+v, want the presets of the agent's own Guarded", opts)
	}
	c, _, _ := cs.Lookup(t.Context(), "c-bot")
	for _, line := range []string{`{"type":"bot_set_paused"`, `{"type":"delete_chat"`} {
		_, rest, _ := strings.Cut(guide.BotGuide(t.Context(), "c-own"), line)
		rest, _, _ = strings.Cut(rest, "\n")
		save = strings.NewReplacer("BOT_ID", "c-bot", "RECORD", string(c.Record)).Replace(line + rest)
		if rec := send(); rec.Code != http.StatusOK {
			t.Errorf("the guide's %s = %d %s", line, rec.Code, rec.Body)
		}
	}
	if _, found, _ := cs.Lookup(t.Context(), "c-bot"); found {
		t.Error("the Bot is still there after the guide's delete")
	}
}
