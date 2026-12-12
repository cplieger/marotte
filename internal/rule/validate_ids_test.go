package rule

import (
	"strings"
	"testing"
)

func TestValidate_ATriggerIDIsOneToThirtyTwoLettersDigitsDashesOrUnderscores(t *testing.T) {
	for _, tc := range []struct {
		name, id string
	}{
		{"empty", ""},
		{"a space", "a b"},
		{"a colon", "new:a"},
		{"33 characters", strings.Repeat("a", 33)},
	} {
		t.Run("refuses "+tc.name, func(t *testing.T) {
			wantOnly(t, Validate(eventSpec(everyTrigger(tc.id, 60))), "triggers[0].id")
		})
	}
	t.Run("accepts the client's minted shape and 32 characters", func(t *testing.T) {
		wantNone(t, Validate(eventSpec(everyTrigger("abcdefgh234567", 60), everyTrigger(strings.Repeat("Z", 32), 30))))
	})
	t.Run("refuses one id twice", func(t *testing.T) {
		wantOnly(t, Validate(eventSpec(everyTrigger("t-a", 60), everyTrigger("t-a", 30))), "triggers[1].id")
	})
}

func TestValidateBot_RefusesATriggerIDTwoRulesShare(t *testing.T) {
	a, b := validSpec(), validSpec()
	a.Triggers = []Trigger{everyTrigger("shared", 60)}
	b.Triggers = []Trigger{everyTrigger("own", 30), everyTrigger("shared", 15)}
	wantOnly(t, ValidateBot(sent(a, b)), "rules[1].triggers[1].id")
}
