package botfile

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rule"
	"github.com/cplieger/marotte/internal/wirenum"
)

// The counts behind maxEncodeBytes's E that no exported bound states: the members an at trigger's payload and a
// trigger's limits hold, a week's days, and the bytes of the members no save sends (format, version).
const (
	daysInWeek        = 7
	atPayloadValues   = 1 + 4 + daysInWeek
	limitsValues      = 1 + 4
	triggerValues     = 3 + limitsValues + atPayloadValues + 1
	groupValues       = 3
	fixedMemberBytes  = 256
	topValues         = 11
	ruleEntryValues   = 3 + 5
	eventLeafOwnValue = 4 + 5
)

// maxSave is one bot_save's bound, maxCommandBody.
const maxSave = int(httpserver.MaxJSONBody)

// maxEncodeBytes is the most Encode writes for a Bot bot_save accepts, E = 2·S + T·(1 + 2·D) + F: S one save's bound,
// doubled because a six-byte escape can double a string sent as raw UTF-8; T the most values a valid Bot holds; D the
// deepest nesting; F the fixed members. Each value adds one byte for the space after its member's colon.
func maxEncodeBytes() int {
	b := rule.NewCatalog().Rule
	leafValues := eventLeafOwnValue + b.MaxOneOfValues
	perRule := ruleEntryValues + b.MaxTriggers*triggerValues + b.MaxLeaves*leafValues +
		b.MaxLeaves*b.MaxGroupDepth*groupValues
	values := topValues + b.MaxRules*perRule
	depth := 4 + 2*b.MaxGroupDepth + 3
	return 2*maxSave + int(values*(2+2*depth)) + fixedMemberBytes
}

func TestMaxFileBytes(t *testing.T) {
	if e := maxEncodeBytes(); e > MaxFileBytes {
		t.Errorf("a Bot bot_save accepts can encode to %d bytes, past MaxFileBytes %d: raise it and bump the minor", e, MaxFileBytes)
	}
}

// largestBot holds every bound at its maximum with one-byte values and its text dense in U+2028, which the encoder
// writes as six bytes.
func largestBot() File {
	b := rule.NewCatalog().Rule
	dense := func(n int) string { return strings.Repeat("\u2028", n/3) }
	values := make([]string, b.MaxOneOfValues)
	for i := range values {
		values[i] = string(rune('a' + i%26))
	}
	leaves := make([]rule.Cond, b.MaxLeaves)
	for i := range leaves {
		leaves[i] = rule.Cond{Leaf: &rule.Leaf{Kind: "event_field", Not: true, Event: &rule.EventLeaf{
			Field: "due_at", Op: "one_of", Values: values, Trigger: "t",
		}}}
	}
	cond := rule.Cond{Op: rule.OpAll, Children: leaves}
	for range b.MaxGroupDepth - 1 {
		cond = rule.Cond{Op: rule.OpAny, Children: []rule.Cond{cond}}
	}
	f := File{
		Format: Format, Version: Version, Name: strings.Repeat("a", marotte.MaxUserChatNameUnits),
		Goal: dense(marotte.MaxBotGoalBytes), Steering: dense(marotte.MaxBotSteeringBytes), Memory: true,
		Model: "m", Effort: "e", Supervised: true,
	}
	for i := range b.MaxRules {
		spec := rule.Spec{Name: "n", Prompt: dense(int(b.MaxPromptBytes)), Enabled: true, Condition: &cond}
		for j := range b.MaxTriggers {
			spec.Triggers = append(spec.Triggers, rule.Trigger{ID: fmt.Sprintf("t%d", j), Kind: rule.KindAt, At: &rule.AtTrigger{
				Days: rule.DaysWeekdays, Time: "09:00", Weekdays: []wirenum.Int{0, 1, 2, 3, 4, 5, 6},
			}})
		}
		f.Rules = append(f.Rules, RuleEntry{ID: fmt.Sprintf("r%d", i), Spec: spec})
	}
	return f
}

func TestEncode_TheLargestBotOneSaveHoldsFitsUnderE(t *testing.T) {
	f := largestBot()
	if n := saveBytes(&f); n == 0 || n > maxSave {
		t.Fatalf("the largest Bot's Create Bot is %d bytes, not one save of at most %d", n, maxSave)
	}
	if n, e := len(encode(f)), maxEncodeBytes(); n == 0 || n > e {
		t.Errorf("the largest Bot encodes to %d bytes, want 1 to E = %d", n, e)
	}
}

// clientBody is the example file's Create Bot as the page's JSON.stringify writes it, with ids of the longest
// shape the client mints and the largest base_version.
const clientBody = `{"type":"bot_save","chat_id":"c-00000000000000000000000000000000","payload":{"name":"CI watcher",` +
	`"goal":"Keep CI green on cplieger/marotte and tell me what breaks.","steering":"Answer in English.",` +
	`"memory":true,"model":"claude-sonnet-4.5","effort":"high","rules":[{"rule_id":"aaaaaaaaaaaaaaaaaaaaaaaaaa",` +
	`"spec":{"name":"Check in on the goal","enabled":true,"prompt":"` + examplePrompt + `","triggers":[{` +
	`"id":"bbbbbbbbbbbbb","kind":"every","every":{"minutes":120,"anchor":"idle"}}]}}],` +
	`"base_version":2147483647,"start":true,"supervised":false}}`

func TestSaveBytes_IsTheCreateBotThePageSends(t *testing.T) {
	f := exampleFile()
	if got := saveBytes(&f); got != len(clientBody) {
		t.Errorf("saveBytes = %d, want the client body's %d", got, len(clientBody))
	}
	short := exampleFile()
	short.Rules[0].ID, short.Rules[0].Spec.Triggers[0].ID = "r", "t"
	if a, b := saveBytes(&f), saveBytes(&short); a != b {
		t.Errorf("saveBytes depends on the file's own ids: %d and %d", a, b)
	}
	dense := exampleFile()
	dense.Rules[0].Spec.Prompt = strings.Repeat("\u2028", 4)
	plain := exampleFile()
	plain.Rules[0].Spec.Prompt = strings.Repeat("abc", 4)
	if a, b := saveBytes(&dense), saveBytes(&plain); a != b {
		t.Errorf("U+2028 counts %d against plain text's %d; JSON.stringify writes it as its 3 raw bytes", a, b)
	}
	typed := exampleFile()
	typed.Rules[0].Spec.Prompt = `\u2028`
	six := exampleFile()
	six.Rules[0].Spec.Prompt = "abcdef"
	if a, b := saveBytes(&typed), saveBytes(&six); a != b+1 {
		t.Errorf("the typed text \\u2028 counts %d against six letters' %d, want one more for its escaped backslash", a, b)
	}
}

func TestCheckSize_RefusesASetupPastOneSave(t *testing.T) {
	const sentence = "This Bot's setup is more than the 1 MB one save holds, so it cannot be created. Remove some rules from the file."
	sized := func(extra int) *File {
		f := exampleFile()
		pad := maxSave - saveBytes(&f) + extra
		f.Rules[0].Spec.Prompt += strings.Repeat("x", pad)
		return &f
	}
	if errs := checkSize(sized(0)); len(errs) > 0 {
		t.Errorf("a setup exactly at one save is refused: %+v", errs)
	}
	want := []rule.FieldError{{Field: "", Error: sentence}}
	if errs := checkSize(sized(1)); !slices.Equal(errs, want) {
		t.Errorf("a setup one byte past one save: %+v, want %+v", errs, want)
	}
}
