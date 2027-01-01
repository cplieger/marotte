package agent

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/policyfile"
)

// A sub-agent and a workflow step work for the chat that launched them.
func TestBotAgents_TheChatOfASession(t *testing.T) {
	t.Parallel()
	g := newAttnRig(t, nil)
	const run = "wf_00000000000000b1"
	g.launch(t, run, "nightly")
	g.h.router.seedSteps(run, []string{"sess_step"})
	if _, err := g.h.chatStore.RecordSubagent(t.Context(), parkChat, &chat.SubagentChild{Session: "sess_child"}); err != nil {
		t.Fatal(err)
	}
	for session, want := range map[string]marotte.ChatID{
		parkSession: parkChat, "sess_child": parkChat, "sess_step": parkChat, "sess_nobody": "", "../x": "",
	} {
		if got, err := (botAgentRole{rt: g.h}).ChatOfSession(t.Context(), session); err != nil || got != want {
			t.Errorf("%s = %q (%v), want %q", session, got, err, want)
		}
	}
}

// The way an agent goes: a program's request, its own session, and the Bot's first message from the agent.
func TestBotSave_AnAgentStartsABotOnceThePersonAllowsIt(t *testing.T) {
	br := reporting(marotte.BotRoleID, marotte.DefaultModeID, marotte.BotRoleID)
	h, cs := botRuntimeWith(t, []Option{WithConfigDir(t.TempDir())}, br)
	seedBotDraft(t, cs, "c-bot")
	if _, err := cs.Mutate(t.Context(), "c-own", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.ACPSessionID, c.SecurityProfile = "Plan", "sess_own", policyfile.ProfileGuarded
		return true
	}); err != nil {
		t.Fatal(err)
	}
	send := func() *httptest.ResponseRecorder {
		t.Helper()
		body := mustJSON(t, botSaveCmd(t, "c-bot", marotte.BotSaveCommand{Name: "CI watcher", Goal: "Keep CI green.", Session: "sess_own", Start: true}))
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/command", strings.NewReader(string(body)))
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.handleCommand(rec, r)
		return rec
	}
	if rec := send(); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "owner_only") {
		t.Fatalf("with the switch off = %d %s, want 403 owner_only", rec.Code, rec.Body)
	}
	if err := os.WriteFile(filepath.Join(h.lifecycle.configDir, "config.json"), []byte(`{"bots_by_agents_enabled":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := send(); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "kickoff_error") {
		t.Fatalf("with it on = %d %s", rec.Code, rec.Body)
	}
	waitFor(t, func() bool { return len(closesOf(t, logOf(t, cs, "c-bot"))) == 1 })
	opens := opensOf(t, logOf(t, cs, "c-bot"))
	if len(opens) != 1 || opens[0].Prompt == nil || opens[0].Prompt.Caller == nil || opens[0].Prompt.Caller.Label != "an agent in Plan" {
		t.Errorf("the first message = %+v, want it from the agent", opens)
	}
	if opts := br.lastSessionOpts(); opts == nil || len(opts.Presets) != 1 || opts.Presets[0] != policyfile.PresetReadWorkspace {
		t.Errorf("the Bot's session opens with %+v, want the presets of the agent's own Guarded", opts)
	}
}
