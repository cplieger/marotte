package command

import (
	"net/http"
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rule"
	"github.com/cplieger/marotte/internal/testsupport"
)

// The client mints a rule's and a trigger's id when the item is made; a save stores each as sent, mints none and
// answers the saved Bot as the setup read gives it.
func TestCmdBotSave_KeepsTheIDsTheClientMinted(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedBot(t, store, "c-bot", "Watcher", &marotte.Bot{
		Goal: "Watch.", StartedAt: 1, SpecVersion: 2, Rules: []rule.Rule{storedRule("kept", 1, 2)},
	})
	roles, _ := newRuleRoles(t, store)
	kept := everyRule("kept", "t-kept", 60)
	kept.Triggers = append(kept.Triggers, rule.Trigger{
		ID: "addedtrigger2", Kind: rule.KindAt, At: &rule.AtTrigger{Days: rule.DaysDaily, Time: "09:00"},
	})

	body := saveBot(t, roles, "c-bot", &marotte.BotSaveCommand{
		Name: "Watcher", Goal: "Watch.", BaseVersion: 2,
		Rules: []marotte.BotRuleSave{
			ruleSave(t, "r-kept", kept),
			ruleSave(t, "newruleabcdefghijklmnopq2", everyRule("New", "newtriggerab2", 30)),
		},
	})

	c := botOf(t, store, "c-bot")
	if got := ruleIDsOf(c); !slices.Equal(got, []string{"r-kept", "newruleabcdefghijklmnopq2"}) {
		t.Fatalf("stored rules %v, want the sent ids in the sent order", got)
	}
	var tids []string
	for _, r := range c.Bot.Rules {
		for _, tr := range r.Spec.Triggers {
			tids = append(tids, tr.ID)
		}
	}
	if want := []string{"t-kept", "addedtrigger2", "newtriggerab2"}; !slices.Equal(tids, want) {
		t.Errorf("stored trigger ids %v, want the sent %v", tids, want)
	}
	if _, ok := body["rule_ids"]; ok {
		t.Errorf("answer carries rule_ids %v, want none: the client named every id", body["rule_ids"])
	}
	setup, ok := body["setup"].(marotte.BotSetup)
	if !ok {
		t.Fatalf("answer setup = %T, want the saved Bot as a BotSetup", body["setup"])
	}
	if setup.Bot == nil || setup.Bot.SpecVersion != c.Bot.SpecVersion || body["spec_version"] != int(c.Bot.SpecVersion) {
		t.Errorf("answer setup %+v at spec_version %v, want the record at %d", setup.Bot, body["spec_version"], c.Bot.SpecVersion)
	}
	if setup.Bot != nil && len(setup.Bot.Rules) != 2 {
		t.Errorf("answer setup holds %d rules, want the 2 saved", len(setup.Bot.Rules))
	}
}

func TestCmdBotSave_RefusesAMissingMalformedOrRepeatedID(t *testing.T) {
	two := func(a, b string) []marotte.BotRuleSave {
		return []marotte.BotRuleSave{
			{RuleID: a, Spec: ruleSave(t, a, everyRule("A", "trigger-a", 60)).Spec},
			{RuleID: b, Spec: ruleSave(t, b, everyRule("B", "trigger-b", 60)).Spec},
		}
	}
	cases := []struct {
		name  string
		rules []marotte.BotRuleSave
		want  string
	}{
		{"no rule id", []marotte.BotRuleSave{ruleSave(t, "", everyRule("New", "trigger-a", 60))}, "rules[0].rule_id"},
		{"a rule id with a space", []marotte.BotRuleSave{ruleSave(t, "rule a", everyRule("New", "trigger-a", 60))}, "rules[0].rule_id"},
		{"one rule id twice", two("rule-a", "rule-a"), "rules[1].rule_id"},
		{"no trigger id", []marotte.BotRuleSave{ruleSave(t, "rule-a", everyRule("New", "", 60))}, "rules[0].triggers[0].id"},
		{"a trigger id with a slash", []marotte.BotRuleSave{ruleSave(t, "rule-a", everyRule("New", "a/b", 60))}, "rules[0].triggers[0].id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := testsupport.NewInMemoryChatStore()
			seedBot(t, store, "c-bot", "Watcher", &marotte.Bot{Goal: "Watch.", StartedAt: 1})
			roles, _ := newRuleRoles(t, store)

			_, err := cmdBotSave(t.Context(), roles, botSaveReq(t, "c-bot",
				&marotte.BotSaveCommand{Name: "Watcher", Goal: "Watch.", Rules: tc.rules}))

			if statusOf(err) != http.StatusBadRequest || !slices.Contains(fieldsOf(err), tc.want) {
				t.Errorf("bot_save = %d at %v, want 400 at %s", statusOf(err), fieldsOf(err), tc.want)
			}
			if c := botOf(t, store, "c-bot"); len(c.Bot.Rules) != 0 {
				t.Errorf("a refused save stored %d rules", len(c.Bot.Rules))
			}
		})
	}
}

// Two rules naming one trigger id would make an event's source ambiguous across the Bot.
func TestCmdBotSave_RefusesATriggerIDTwoRulesShare(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedBot(t, store, "c-bot", "Watcher", &marotte.Bot{Goal: "Watch.", StartedAt: 1})
	roles, _ := newRuleRoles(t, store)

	_, err := cmdBotSave(t.Context(), roles, botSaveReq(t, "c-bot", &marotte.BotSaveCommand{
		Name: "Watcher", Goal: "Watch.",
		Rules: []marotte.BotRuleSave{
			ruleSave(t, "rule-a", everyRule("A", "shared", 60)), ruleSave(t, "rule-b", everyRule("B", "shared", 30)),
		},
	}))

	if statusOf(err) != http.StatusBadRequest || !slices.Contains(fieldsOf(err), "rules[1].triggers[0].id") {
		t.Errorf("bot_save = %d at %v, want 400 at rules[1].triggers[0].id", statusOf(err), fieldsOf(err))
	}
}
