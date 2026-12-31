package botfile

import (
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/rule"
)

func TestMissingAccounts_NamesEachTriggerOnAnAccountThatIsNotHereAndKeepsIt(t *testing.T) {
	watch := func(id, connection string) rule.Trigger {
		return rule.Trigger{ID: id, Kind: rule.KindForgeReconnect, Git: &rule.GitTrigger{Connection: connection}}
	}
	f := exampleFile()
	f.Rules = append(f.Rules, RuleEntry{ID: "r2", Spec: rule.Spec{Triggers: []rule.Trigger{
		watch("t1", ""), watch("t2", "github:github.com"), watch("t3", "gitea:git.example.com:3000"),
	}}})

	got := MissingAccounts(&f, []rule.Account{{ID: "github:github.com"}})

	want := []Notice{{
		Field: "rules[1].triggers[2].git.connection", Code: noticeAccount,
		Text: "This rule watches the account at git.example.com:3000, which this marotte does not have. " +
			"Connect it under Integrations in Settings, or pick another account.",
	}}
	if !slices.Equal(got, want) {
		t.Errorf("notices = %+v, want %+v", got, want)
	}
	if c := f.Rules[1].Spec.Triggers[2].Git.Connection; c != "gitea:git.example.com:3000" {
		t.Errorf("the trigger watches %q now, want it as the file has it", c)
	}
}
