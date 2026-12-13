package rule

import (
	"fmt"
	"strings"
	"testing"
)

func specWithTrigger(t Trigger) Spec {
	s := validSpec()
	s.Triggers = []Trigger{t}
	return s
}

func withCondition(c Cond, triggers ...Trigger) Spec {
	s := validSpec()
	if len(triggers) > 0 {
		s.Triggers = triggers
	}
	s.Condition = &c
	return s
}

func nested(groups int) Cond {
	c := busy()
	for range groups {
		c = all(c)
	}
	return c
}

func TestFieldError_KindClassesEachRefusal(t *testing.T) {
	withTestEventKind(t)
	event := eventTrigger("e1", 10)
	limits := func(edit func(l *TriggerLimits)) Trigger {
		tr := eventTrigger("e1", 10)
		l := *tr.Limits
		edit(&l)
		tr.Limits = &l
		return tr
	}
	eventLeaf := func(e EventLeaf) Cond { return leaf(Leaf{Kind: leafEventField, Event: &e}) }
	nine := make([]Trigger, maxTriggers+1)
	for i := range nine {
		nine[i] = everyTrigger(fmt.Sprintf("t-%d", i), 60)
	}
	cases := []struct {
		name string
		spec Spec
		path string
		kind ErrorKind
	}{
		{"a name past its bound", func() Spec { s := validSpec(); s.Name = strings.Repeat("n", maxNameRunes+1); return s }(), "name", KindOverBound},
		{"an empty name", func() Spec { s := validSpec(); s.Name = " "; return s }(), "name", KindOther},
		{"a prompt past its bound", func() Spec { s := validSpec(); s.Prompt = strings.Repeat("p", maxPromptBytes+1); return s }(), "prompt", KindOverBound},
		{"an empty prompt", func() Spec { s := validSpec(); s.Prompt = ""; return s }(), "prompt", KindOther},
		{"more triggers than a rule holds", func() Spec { s := validSpec(); s.Triggers = nine; return s }(), "triggers", KindOverBound},
		{"an unknown trigger kind", specWithTrigger(Trigger{ID: "t1", Kind: "hourly"}), "triggers[0].kind", KindUnknownValue},
		{"an interval below its bound", specWithTrigger(everyTrigger("t1", MinEveryMinutes-1)), "triggers[0].every.minutes", KindOverBound},
		{"an interval past its bound", specWithTrigger(everyTrigger("t1", MaxEveryMinutes+1)), "triggers[0].every.minutes", KindOverBound},
		{"an unknown anchor", specWithTrigger(Trigger{ID: "t1", Kind: KindEvery, Every: &EveryTrigger{Minutes: 60, Anchor: "zqx"}}), "triggers[0].every.anchor", KindUnknownValue},
		{"an unknown day choice", specWithTrigger(atTrigger("t1", AtTrigger{Days: "hourly", Time: "09:00"})), "triggers[0].at.days", KindUnknownValue},
		{"a time off the clock", specWithTrigger(atTrigger("t1", AtTrigger{Days: DaysDaily, Time: "24:00"})), "triggers[0].at.time", KindOther},
		{"a trigger id that is no id", specWithTrigger(everyTrigger("t 1", 60)), "triggers[0].id", KindOther},
		{"an unknown hold", specWithTrigger(limits(func(l *TriggerLimits) { l.Hold = "zqx" })), "triggers[0].limits.hold", KindUnknownValue},
		{"a pace past its hourly bound", specWithTrigger(limits(func(l *TriggerLimits) { l.MaxPerHour = maxPerHour + 1 })), "triggers[0].limits.max_per_hour", KindOverBound},
		{"a pace past its daily bound", specWithTrigger(limits(func(l *TriggerLimits) { l.MaxPerDay = maxPerDay + 1 })), "triggers[0].limits.max_per_day", KindOverBound},
		{"a hold cap past its bound", specWithTrigger(limits(func(l *TriggerLimits) { l.HoldCap = maxHoldCap + 1 })), "triggers[0].limits.hold_cap", KindOverBound},
		{"an unknown group join", withCondition(Cond{Op: "xor", Children: []Cond{busy()}}), "condition.op", KindUnknownValue},
		{"a NOT group", withCondition(Cond{Op: opNotGroup, Children: []Cond{busy()}}), "condition.op", KindOther},
		{"an unknown item kind", withCondition(leaf(Leaf{Kind: "zqx"})), "condition.leaf.kind", KindUnknownValue},
		{"groups nested past their bound", withCondition(nested(maxGroupDepth + 2)), "condition" + strings.Repeat(".children[0]", maxGroupDepth+1), KindOverBound},
		{"a group past its children", withCondition(all(busyN(maxGroupChildren + 1)...)), "condition.children", KindOverBound},
		{"items past a rule's bound", withCondition(all(all(busyN(12)...), all(busyN(12)...), busy())), "condition.children[2]", KindOverBound},
		{"a last-ran below its bound", withCondition(leaf(Leaf{Kind: LeafRuleLastRan, Rule: &LastRanLeaf{Minutes: minLastRanMinutes - 1}})), "condition.leaf.rule.minutes", KindOverBound},
		{"an unknown field operator", withCondition(eventLeaf(EventLeaf{Field: "author", Op: "zqx", Value: "x"}), event), "condition.leaf.event.op", KindUnknownValue},
		{"a value past its bound", withCondition(eventLeaf(EventLeaf{Field: "author", Op: fieldIs, Value: strings.Repeat("v", maxValueBytes+1)}), event), "condition.leaf.event.value", KindOverBound},
		{"a value that is no number", withCondition(eventLeaf(EventLeaf{Field: "number", Op: fieldAbove, Value: "many"}), event), "condition.leaf.event.value", KindOther},
		{"more values than a list holds", withCondition(eventLeaf(EventLeaf{Field: "author", Op: fieldOneOf, Values: make([]string, maxOneOfValues+1)}), event), "condition.leaf.event.values", KindOverBound},
		{"a dangling trigger reference", withCondition(eventLeaf(EventLeaf{Field: "author", Op: fieldIs, Value: "x", Trigger: "gone"}), event), "condition.leaf.event.trigger", KindOther},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := wantOnly(t, Validate(tc.spec), tc.path)
			if e.Kind != tc.kind {
				t.Errorf("%q: kind %d, want %d", e.Error, e.Kind, tc.kind)
			}
		})
	}
}

func TestFieldError_ValidateBotClassesItsBounds(t *testing.T) {
	withTestEventKind(t)
	t.Run("more rules than a Bot holds", func(t *testing.T) {
		specs := make([]Spec, MaxRules+1)
		for i := range specs {
			specs[i] = eventSpec(everyTrigger(fmt.Sprintf("t-%d", i), 60))
		}
		if e := wantOnly(t, ValidateBot(sent(specs...)), "rules"); e.Kind != KindOverBound {
			t.Errorf("kind %d, want KindOverBound", e.Kind)
		}
	})
	t.Run("rules past a Bot's size", func(t *testing.T) {
		big := make([]Spec, MaxRules)
		for i := range big {
			big[i] = eventSpec(eventTrigger(fmt.Sprintf("t-%02d", i), maxHoldCap))
		}
		if e := wantOnly(t, ValidateBot(sent(big...)), "rules[0].triggers[0].limits.hold_cap"); e.Kind != KindOverBound {
			t.Errorf("kind %d, want KindOverBound", e.Kind)
		}
	})
	t.Run("a trigger id two rules share", func(t *testing.T) {
		shared := []Spec{eventSpec(everyTrigger("t-a", 60)), eventSpec(everyTrigger("t-a", 60))}
		if e := wantOnly(t, ValidateBot(sent(shared...)), "rules[1].triggers[0].id"); e.Kind != KindOther {
			t.Errorf("kind %d, want KindOther", e.Kind)
		}
	})
}

func TestFieldError_DecodeClassesItsShapeRefusals(t *testing.T) {
	const spec = `{"name":"n","prompt":"p","enabled":true,"triggers":[]`
	cases := []struct {
		name string
		body string
		path string
		kind ErrorKind
	}{
		{"an unknown member", spec + `,"zqx":1}`, "", KindUnknownMember},
		{"an unknown member in a trigger", `{"name":"n","prompt":"p","triggers":[{"id":"t","kind":"every","zqx":1}]}`, "triggers[0]", KindUnknownMember},
		{"a server-held member", spec + `,"status":{}}`, "status", KindOther},
		{"a mistyped member", `{"name":5,"prompt":"p","triggers":[]}`, "name", KindOther},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, errs := Decode([]byte(tc.body))
			if e := wantOnly(t, errs, tc.path); e.Kind != tc.kind {
				t.Errorf("%q: kind %d, want %d", e.Error, e.Kind, tc.kind)
			}
		})
	}
}

func TestDecode_RefusesInvalidUTF8AtTheEmptyPath(t *testing.T) {
	body := "{\"name\":\"n\",\"prompt\":\"p\xff\",\"enabled\":true,\"triggers\":[{\"id\":\"t\",\"kind\":\"every\",\"every\":{\"minutes\":60}}]}"
	_, errs := Decode([]byte(body))
	if e := wantOnly(t, errs, ""); e.Error != "This is not a rule" {
		t.Errorf("error %q, want \"This is not a rule\"", e.Error)
	}
}
