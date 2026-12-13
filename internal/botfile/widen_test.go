package botfile

import (
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/rule"
)

// testWideningKind is a trigger kind whose rule an import turns off when its trigger's Limits.Hold is "newest", so
// the imported-off class is tested before the kinds that widen ship.
const testWideningKind rule.TriggerKind = "test_widening"

const lineTestWidening = "Imported turned off: this test rule widens what the Bot does. Turn it on once you have checked it."

// withTestWideningKind adds testWideningKind to the imported-off table for t. Tests that call it never run in
// parallel.
func withTestWideningKind(t *testing.T) {
	t.Helper()
	importedOff[testWideningKind] = func(tr *rule.Trigger) string {
		if tr.Limits != nil && tr.Limits.Hold == "newest" {
			return lineTestWidening
		}
		return ""
	}
	t.Cleanup(func() { delete(importedOff, testWideningKind) })
}

func wideningRule(id string, enabled bool, holds ...rule.HoldPolicy) RuleEntry {
	spec := rule.Spec{Name: id, Prompt: "p", Enabled: enabled}
	for i, h := range holds {
		spec.Triggers = append(spec.Triggers, rule.Trigger{
			ID: id + "-t" + string(rune('0'+i)), Kind: testWideningKind, Limits: &rule.TriggerLimits{Hold: h, MaxPerHour: 1, HoldCap: 1},
		})
	}
	return RuleEntry{ID: id, Spec: spec}
}

func TestTurnOffWidening_TurnsOffEachEnabledRuleThatWidensWithANotice(t *testing.T) {
	withTestWideningKind(t)
	f := exampleFile()
	f.Rules = append(f.Rules,
		wideningRule("wide", true, rule.HoldFIFO, "newest"),
		wideningRule("wide-twice", true, "newest", "newest"),
		wideningRule("already-off", false, "newest"),
		wideningRule("narrow", true, rule.HoldFIFO),
	)

	notices := TurnOffWidening(&f)

	want := []Notice{
		{Field: "rules[1].enabled", Code: NoticeImportedOff, Text: lineTestWidening},
		{Field: "rules[2].enabled", Code: NoticeImportedOff, Text: lineTestWidening},
	}
	if !slices.Equal(notices, want) {
		t.Errorf("notices = %+v, want %+v", notices, want)
	}
	for i, on := range []bool{true, false, false, false, true} {
		if got := f.Rules[i].Spec.Enabled; got != on {
			t.Errorf("rule %d (%s) enabled = %v, want %v", i, f.Rules[i].ID, got, on)
		}
	}
}

func TestTurnOffWidening_LeavesAFileOfTheBuiltKindsAsItIs(t *testing.T) {
	f := fullFile()
	f.Rules[1].Spec.Enabled = true
	if notices := TurnOffWidening(&f); len(notices) != 0 {
		t.Errorf("notices = %+v, want none", notices)
	}
	if !f.Rules[0].Spec.Enabled || !f.Rules[1].Spec.Enabled {
		t.Errorf("a rule of the built kinds was turned off: %+v", f.Rules)
	}
}
