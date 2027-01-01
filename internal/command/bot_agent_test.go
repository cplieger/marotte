package command

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/apicaller"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/policyfile"
)

// fakeAgents holds new chats' profile and what the person was told.
type fakeAgents struct {
	profile string
	told    []string
}

func (f *fakeAgents) NewChatProfile(context.Context) string { return f.profile }

func (f *fakeAgents) Tell(_ context.Context, _ marotte.ChatID, n *marotte.NotificationPayload) {
	f.told = append(f.told, n.Title+": "+n.Body)
}

// agentWorld is a chat c-own, a Bot c-other and the draft c-bot, over the
// settings in config.
func agentWorld(t *testing.T, config string) (roles *botRoles, fakes *botFakes, agents *fakeAgents) {
	t.Helper()
	store := newChats(t)
	if _, err := store.Mutate(t.Context(), "c-own", func(c *marotte.Chat, _ bool) bool {
		c.ID, c.Name, c.SecurityProfile = "c-own", "Plan the week", policyfile.ProfileDelegated
		return true
	}); err != nil {
		t.Fatal(err)
	}
	seedBot(t, store, "c-other", "Other", &marotte.Bot{StartedAt: 1})
	seedBot(t, store, "c-bot", "New Bot", &marotte.Bot{})
	roles, fakes = newBotRoles(t, store)
	agents = &fakeAgents{
		profile: policyfile.ProfileDelegated,
	}
	roles.agents, roles.configDir = agents, t.TempDir()
	if config != "" {
		if err := os.WriteFile(filepath.Join(roles.configDir, "config.json"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return roles, fakes, agents
}

const allowed = `{"bots_by_agents_enabled": true}`

// byAgent is a save of p that a program sends.
func byAgent(t *testing.T, roles *botRoles, p marotte.BotSaveCommand) error {
	t.Helper()
	cmd := botSaveReq(t, "c-bot", &p)
	cmd.From = &marotte.Caller{}
	_, err := cmdBotSave(t.Context(), roles, cmd)
	return err
}

func agentSave(base int) marotte.BotSaveCommand {
	return marotte.BotSaveCommand{Name: "CI watcher", Goal: "Keep CI green.", Memory: true, Chat: "c-own", BaseVersion: base}
}

func TestCmdBotSave_AnAgentNeedsThePersonsSwitch(t *testing.T) {
	for name, config := range map[string]string{
		"never chosen": "", "off": `{"bots_by_agents_enabled": false}`, "no boolean": `{"bots_by_agents_enabled": "true"}`,
		"unreadable": `{"bots_by_agents_enabled": true`,
	} {
		roles, _, _ := agentWorld(t, config)
		err := byAgent(t, roles, agentSave(0))
		if code, reason, _ := StatusOf(err); code != http.StatusForbidden || reason != apicaller.ReasonOwnerOnly || !strings.Contains(err.Error(), "Settings, Permissions, Agents may set up Bots") {
			t.Errorf("%s: %d %s %v, want 403 owner_only and where the switch is", name, code, reason, err)
		}
		if c := botOf(t, roles.chats, "c-bot"); c.Name != "New Bot" || c.Bot.Goal != "" {
			t.Errorf("%s: saved %q all the same", name, c.Name)
		}
		saveBot(t, roles, "c-bot", new(marotte.BotSaveCommand{Name: "By hand", Goal: "g"}))
	}
}

func TestCmdBotSave_AnAgentSaysWhoItIs(t *testing.T) {
	for name, tc := range map[string]struct {
		chat marotte.ChatID
		code int
		says string
	}{
		"no chat":         {"", http.StatusBadRequest, "no chat has the id"},
		"no id":           {"../c-own", http.StatusBadRequest, "no chat has the id"},
		"one that is not": {"c-gone", http.StatusBadRequest, "no chat has the id"},
		"another Bot":     {"c-other", http.StatusForbidden, "a Bot cannot set up"},
		"the Bot itself":  {"c-bot", http.StatusForbidden, "itself included"},
	} {
		roles, _, _ := agentWorld(t, allowed)
		p := agentSave(0)
		p.Chat = tc.chat
		if err := byAgent(t, roles, p); statusOf(err) != tc.code || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: %d %v, want %d saying %q", name, statusOf(err), err, tc.code, tc.says)
		}
		if c := botOf(t, roles.chats, "c-bot"); c.Bot.Goal != "" {
			t.Errorf("%s: it was saved all the same", name)
		}
	}
}

func setChat(t *testing.T, roles *botRoles, id marotte.ChatID, edit func(c *marotte.Chat)) {
	t.Helper()
	if _, err := roles.chats.Mutate(t.Context(), id, func(c *marotte.Chat, _ bool) bool { edit(c); return true }); err != nil {
		t.Fatal(err)
	}
}

func TestCmdBotSave_ABotOfAnAgentGetsTheNarrowestRights(t *testing.T) {
	const (
		guarded, readOnly, trusted = policyfile.ProfileGuarded, policyfile.ProfileReadOnly, policyfile.ProfileTrusted
		delegated, all, custom     = policyfile.ProfileDelegated, policyfile.ProfileUnrestricted, policyfile.ProfileCustom
	)
	for _, tc := range []struct{ newChats, own, draft, want string }{
		{delegated, all, "", delegated},
		{delegated, guarded, "", guarded},
		{readOnly, trusted, "", readOnly},
		{all, all, "", all},
		{all, all, trusted, trusted},
		{guarded, all, all, guarded},
		{delegated, custom, guarded, custom},
		{trusted, "", "", trusted},
	} {
		roles, _, agents := agentWorld(t, allowed)
		agents.profile = tc.newChats
		setChat(t, roles, "c-own", func(c *marotte.Chat) { c.SecurityProfile = tc.own })
		setChat(t, roles, "c-bot", func(c *marotte.Chat) { c.SecurityProfile = tc.draft })
		p := agentSave(0)
		p.Start = true
		if err := byAgent(t, roles, p); err != nil {
			t.Fatal(err)
		}
		if got := botOf(t, roles.chats, "c-bot").SecurityProfile; got != tc.want {
			t.Errorf("new chats %q, the agent's %q, the draft %q: the Bot has %q, want %q", tc.newChats, tc.own, tc.draft, got, tc.want)
		}
	}
}

func TestCmdBotSave_AnAgentNeverTurnsSupervisedOff(t *testing.T) {
	off, on := false, true
	for name, tc := range map[string]struct {
		config     string
		own, draft bool
		want       bool
	}{
		"by nothing":         {allowed, false, false, false},
		"by new chats":       {`{"bots_by_agents_enabled": true, "supervised_default": true}`, false, false, true},
		"by the agent's own": {allowed, true, false, true},
		"by the draft":       {allowed, false, true, true},
	} {
		for _, sent := range []*bool{nil, &off, &on} {
			roles, _, _ := agentWorld(t, tc.config)
			setChat(t, roles, "c-own", func(c *marotte.Chat) { c.SupervisedMode = tc.own })
			setChat(t, roles, "c-bot", func(c *marotte.Chat) { c.SupervisedMode = tc.draft })
			p := agentSave(0)
			p.Supervised, p.Start = sent, true
			err := byAgent(t, roles, p)
			c := botOf(t, roles.chats, "c-bot")
			if sent == &off && tc.want {
				if statusOf(err) != http.StatusForbidden || !slices.Equal(fieldsOf(err), []string{"supervised"}) || c.Bot.StartedAt != 0 {
					t.Errorf("%s, off: %v, fields %v, started %v; want the field refused alone and nothing saved", name, err, fieldsOf(err), c.Bot.StartedAt != 0)
				}
				continue
			}
			if want := tc.want || sent == &on; err != nil || c.SupervisedMode != want {
				t.Errorf("%s: %v, supervised %v, want %v", name, err, c.SupervisedMode, want)
			}
		}
	}

	roles, _, _ := agentWorld(t, allowed)
	seedBot(t, roles.chats, "c-bot", "Watcher", &marotte.Bot{StartedAt: 5, Goal: "old"})
	setChat(t, roles, "c-bot", func(c *marotte.Chat) { c.SupervisedMode, c.SecurityProfile = true, policyfile.ProfileUnrestricted })
	setChat(t, roles, "c-own", func(c *marotte.Chat) { c.SecurityProfile = policyfile.ProfileUnrestricted })
	p := agentSave(0)
	p.Supervised = &off
	if err := byAgent(t, roles, p); statusOf(err) != http.StatusForbidden || !slices.Equal(fieldsOf(err), []string{"supervised"}) {
		t.Errorf("off on a started Bot = %v, want the field refused", err)
	}
	p.Supervised = nil
	if err := byAgent(t, roles, p); err != nil {
		t.Fatal(err)
	}
	if c := botOf(t, roles.chats, "c-bot"); !c.SupervisedMode || c.SecurityProfile != policyfile.ProfileUnrestricted || c.Bot.Goal != "Keep CI green." {
		t.Errorf("after an agent's change: supervised %v, profile %q, goal %q; want both rights as they were", c.SupervisedMode, c.SecurityProfile, c.Bot.Goal)
	}
}

func TestCmdBotSave_AnAgentChangesNoBotThatMayDoMoreThanItsChat(t *testing.T) {
	const (
		guarded, trusted       = policyfile.ProfileGuarded, policyfile.ProfileTrusted
		delegated, all, custom = policyfile.ProfileDelegated, policyfile.ProfileUnrestricted, policyfile.ProfileCustom
	)
	for _, tc := range []struct {
		newChats, own, bot     string
		ownChecked, botChecked bool
		says                   []string
	}{
		{trusted, trusted, trusted, false, false, nil},
		{trusted, all, guarded, true, true, nil},
		{trusted, guarded, custom, false, true, nil},
		{trusted, delegated, all, false, true, []string{"is Unrestricted,", "is Approve for me.", "on its page", "wider profile"}},
		{all, guarded, "", false, false, []string{"is Unrestricted,", "is Guarded."}},
		{guarded, "", trusted, false, false, []string{"is Trusted,", "is Guarded."}},
		{trusted, custom, guarded, false, false, []string{"is Guarded,", "is Custom."}},
		{trusted, trusted, guarded, true, false, []string{"your chat is supervised and the Bot is not", "on its page"}},
	} {
		roles, _, agents := agentWorld(t, allowed)
		agents.profile = tc.newChats
		seedBot(t, roles.chats, "c-bot", "Watcher", &marotte.Bot{StartedAt: 5, Goal: "old"})
		setChat(t, roles, "c-own", func(c *marotte.Chat) { c.SecurityProfile, c.SupervisedMode = tc.own, tc.ownChecked })
		setChat(t, roles, "c-bot", func(c *marotte.Chat) { c.SecurityProfile, c.SupervisedMode = tc.bot, tc.botChecked })
		err := byAgent(t, roles, agentSave(0))
		goal := botOf(t, roles.chats, "c-bot").Bot.Goal
		if tc.says == nil {
			if err != nil || goal != "Keep CI green." {
				t.Errorf("%+v: %v, goal %q; want it changed", tc, err, goal)
			}
			continue
		}
		if statusOf(err) != http.StatusForbidden || goal != "old" || len(agents.told) != 0 {
			t.Errorf("%+v: %v, goal %q, told %q; want it refused and the Bot as it was", tc, err, goal, agents.told)
			continue
		}
		for _, words := range tc.says {
			if !strings.Contains(err.Error(), words) {
				t.Errorf("%+v: %q lacks %q", tc, err, words)
			}
		}
	}
}

func TestCmdBotSave_TheRecordAndThePersonKnowTheAgent(t *testing.T) {
	roles, fakes, agents := agentWorld(t, allowed)
	look := func(when, made, changed string, told ...string) *marotte.Bot {
		t.Helper()
		b := botOf(t, roles.chats, "c-bot").Bot
		name := func(a *marotte.BotAgent) string {
			if a == nil {
				return ""
			}
			if a.ChatID != "c-own" || a.At == 0 {
				t.Errorf("%s: %+v, want the agent's chat and the time", when, a)
			}
			return a.Name
		}
		if name(b.MadeBy) != made || name(b.ChangedBy) != changed {
			t.Errorf("%s: made by %q, changed by %q; want %q and %q", when, name(b.MadeBy), name(b.ChangedBy), made, changed)
		}
		if !slices.Equal(agents.told, told) {
			t.Errorf("%s: told %q, want %q", when, agents.told, told)
		}
		agents.told = nil
		return b
	}
	save := func(edit func(p *marotte.BotSaveCommand)) {
		t.Helper()
		p := agentSave(botOf(t, roles.chats, "c-bot").Bot.SpecVersion)
		edit(&p)
		if err := byAgent(t, roles, p); err != nil {
			t.Fatal(err)
		}
	}
	const own = "Plan the week"
	save(func(*marotte.BotSaveCommand) {})
	look("a draft", own, own)
	setChat(t, roles, "c-own", func(c *marotte.Chat) { c.Name = "Renamed" })
	save(func(p *marotte.BotSaveCommand) { p.Start = true })
	look("the start", own, "Renamed", "CI watcher: An agent in \u201cRenamed\u201d started this Bot")
	if n := len(fakes.kickoffs); n != 1 || fakes.kickoffs[0].Caller == nil || fakes.kickoffs[0].Caller.Label != "an agent in Renamed" {
		t.Errorf("the first message: %d, %+v; want it sent by the agent", n, fakes.kickoffs)
	}
	save(func(*marotte.BotSaveCommand) {})
	look("a save of the same", own, "Renamed")
	byHand := func() {
		t.Helper()
		b := botOf(t, roles.chats, "c-bot").Bot
		saveBot(t, roles, "c-bot", new(marotte.BotSaveCommand{Name: "CI watcher", Goal: b.Goal, Steering: b.Steering, Memory: b.Memory, BaseVersion: b.SpecVersion}))
		if got := botOf(t, roles.chats, "c-bot").Bot.SpecVersion; got != b.SpecVersion+1 {
			t.Errorf("a person's save of what an agent saved moved the version from %d to %d, want one on", b.SpecVersion, got)
		}
	}
	byHand()
	look("a person's save of the same", own, "")
	save(func(*marotte.BotSaveCommand) {})
	look("an agent's save of what the person saved", own, "")
	save(func(p *marotte.BotSaveCommand) { p.Goal, p.Steering, p.Memory = "New", "s", false })
	look("a change", own, "Renamed", "CI watcher: An agent in \u201cRenamed\u201d changed its goal, steering and memory")

	byHand()
	look("a person's save of the change", own, "")
}
