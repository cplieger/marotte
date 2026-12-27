package command

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/botfile"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rule"
	"github.com/cplieger/marotte/internal/testsupport"
	"github.com/cplieger/marotte/internal/wirenum"
)

// The words of the refusals bot_save answers, as validBotSave and rule.Validate give them.
const (
	sentenceTextLong   = "this text is too long"
	sentenceTextRunes  = "this text holds a character it cannot keep"
	sentenceNotARule   = "This is not a rule"
	sentenceNewerValue = "This file was made by a newer marotte (1.7), and this build does not know this setting"
	sentenceNewerBound = "This file was made by a newer marotte (1.7), which allows more here than this build"
)

func fieldErr(field, msg string) rule.FieldError { return rule.FieldError{Field: field, Error: msg} }

// plain is errs with their server-only class dropped, as the wire carries them.
func plain(errs []rule.FieldError) []rule.FieldError {
	out := make([]rule.FieldError, len(errs))
	for i, e := range errs {
		out[i] = fieldErr(e.Field, e.Error)
	}
	return out
}

func TestValidateBotFields_AnswersWhatBotSaveAnswers(t *testing.T) {
	type fields struct{ name, goal, steering, model, effort string }
	valid := fields{name: "CI watcher", goal: "Keep CI green.\n\tAlways."}
	cases := []struct {
		name string
		edit func(f *fields)
		want []rule.FieldError
	}{
		{"valid fields", func(*fields) {}, nil},
		{"an empty goal, which only a start refuses", func(f *fields) { f.goal = "" }, nil},
		{"thinking off", func(f *fields) { f.effort = string(marotte.SwitchEffortOff) }, nil},
		{"a goal at 8 KiB", func(f *fields) { f.goal = strings.Repeat("g", 8<<10) }, nil},
		{"a goal past 8 KiB", func(f *fields) { f.goal = strings.Repeat("g", 8<<10+1) }, []rule.FieldError{{Field: "goal", Error: sentenceTextLong, Kind: rule.KindOverBound}}},
		{"a goal holding a control character", func(f *fields) { f.goal = "watch\x07CI" }, []rule.FieldError{fieldErr("goal", sentenceTextRunes)}},
		{"steering at 64 KiB", func(f *fields) { f.steering = strings.Repeat("s", 64<<10) }, nil},
		{"steering past 64 KiB", func(f *fields) { f.steering = strings.Repeat("s", 64<<10+1) }, []rule.FieldError{{Field: "steering", Error: sentenceTextLong, Kind: rule.KindOverBound}}},
		{"steering holding a control character", func(f *fields) { f.steering = "a\x00b" }, []rule.FieldError{fieldErr("steering", sentenceTextRunes)}},
		{"an empty name", func(f *fields) { f.name = "   " }, []rule.FieldError{fieldErr("name", "name is empty")}},
		{"a name at the rename cap", func(f *fields) { f.name = strings.Repeat("n", marotte.MaxUserChatNameUnits) }, nil},
		{"a name past the rename cap", func(f *fields) { f.name = strings.Repeat("n", marotte.MaxUserChatNameUnits+1) }, []rule.FieldError{{Field: "name", Error: "name is too long", Kind: rule.KindOverBound}}},
		{"a model that is no identifier", func(f *fields) { f.model = "a model" }, []rule.FieldError{fieldErr("model", "invalid payload")}},
		{"an effort that is no tier id", func(f *fields) { f.effort = "High" }, []rule.FieldError{fieldErr("effort", "invalid payload")}},
		{"every bad field at once", func(f *fields) { f.name = ""; f.goal = "x\x01"; f.steering = "\x02" }, []rule.FieldError{
			fieldErr("name", "name is empty"), fieldErr("goal", sentenceTextRunes), fieldErr("steering", sentenceTextRunes),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := valid
			tc.edit(&f)

			got := ValidateBotFields(f.name, f.goal, f.steering, f.model, f.effort)
			_, bad := validBotSave(&marotte.BotSaveCommand{Name: f.name, Goal: f.goal, Steering: f.steering, Model: f.model, Effort: f.effort})

			if !slices.Equal(got, tc.want) {
				t.Errorf("ValidateBotFields = %+v, want %+v", got, tc.want)
			}
			if saved := botSaveFieldErrors(bad); !slices.Equal(saved, plain(tc.want)) {
				t.Errorf("validBotSave = %+v, want %+v", saved, plain(tc.want))
			}
		})
	}
	t.Run("a start with no goal", func(t *testing.T) {
		if got := ValidateBotFields(valid.name, " \n", "", "", ""); len(got) != 0 {
			t.Errorf("ValidateBotFields = %+v, want none: the start check is bot_save's", got)
		}
		_, bad := validBotSave(&marotte.BotSaveCommand{Name: valid.name, Goal: " \n", Start: true})
		if want := []rule.FieldError{fieldErr("goal", errBotNoGoal.Error())}; !slices.Equal(botSaveFieldErrors(bad), want) {
			t.Errorf("validBotSave = %+v, want %+v", bad, want)
		}
	})
}

func botSaveFieldErrors(bad []fieldError) []rule.FieldError {
	out := make([]rule.FieldError, len(bad))
	for i, b := range bad {
		out[i] = fieldErr(b.Field, b.Error)
	}
	return out
}

func refusedFields(t *testing.T, err error) []rule.FieldError {
	t.Helper()
	se, ok := errors.AsType[*statusError](err)
	if !ok {
		t.Fatalf("error %v (%T), want a status error", err, err)
	}
	return botSaveFieldErrors(se.fields)
}

func TestCmdBotSave_RefusesARawInvalidByteInARulePromptAtTheRule(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedBot(t, store, "c-bot", "New Bot", &marotte.Bot{})
	roles, _ := newRuleRoles(t, store)
	req := botSaveReq(t, "c-bot", &marotte.BotSaveCommand{Name: "Watcher", Goal: "Watch.", Rules: []marotte.BotRuleSave{
		ruleSave(t, "r-bad", everyRule("Fine", "t-bad", 60)),
	}})
	req.Payload = bytes.Replace(req.Payload, []byte("open pull requests."), []byte("open pull requests.\xff"), 1)

	_, err := cmdBotSave(t.Context(), roles, req)

	if statusOf(err) != http.StatusBadRequest {
		t.Fatalf("bot_save = %d %v, want 400", statusOf(err), err)
	}
	if got, want := refusedFields(t, err), []rule.FieldError{fieldErr("rules[0]", sentenceNotARule)}; !slices.Equal(got, want) {
		t.Errorf("fields = %+v, want %+v", got, want)
	}
	if c := botOf(t, store, "c-bot"); len(c.Bot.Rules) != 0 {
		t.Errorf("rules = %+v, want none saved", c.Bot.Rules)
	}
}

// exampleBotFile is docs/bot-file.md's example Bot file.
func exampleBotFile() botfile.File {
	return botfile.File{
		Format: botfile.Format, Version: "1.0", Name: "CI watcher",
		Goal:     "Keep CI green on cplieger/marotte and tell me what breaks.",
		Steering: "Answer in English.", Memory: true, Model: "claude-sonnet-4.5", Effort: "high",
		Rules: []botfile.RuleEntry{{ID: "r7k2mq4xwz3a5b6c7d8e9f0g1h", Spec: rule.Spec{
			Name: "Check in on the goal", Enabled: true,
			Prompt: "Re-read your goal and your memory file, check the workflows you launched, then take the next step " +
				"toward the goal. If nothing is due, answer in one line and stop.",
			Triggers: []rule.Trigger{{
				ID: "t3n5p7r9s2u4w", Kind: rule.KindEvery,
				Every: &rule.EveryTrigger{Minutes: 120, Anchor: rule.AnchorIdle},
			}},
		}}},
	}
}

// saveOf is the bot_save a Create Bot of f sends.
func saveOf(t *testing.T, f *botfile.File, start bool) *marotte.BotSaveCommand {
	t.Helper()
	supervised := f.Supervised
	p := &marotte.BotSaveCommand{
		Name: f.Name, Goal: f.Goal, Steering: f.Steering, Model: f.Model, Effort: f.Effort, Memory: f.Memory,
		Supervised: &supervised, Start: start, Rules: make([]marotte.BotRuleSave, len(f.Rules)),
	}
	for i, r := range f.Rules {
		p.Rules[i] = ruleSave(t, r.ID, r.Spec)
	}
	return p
}

// botSaveErrors is every refusal bot_save's checks give f's fields and rules.
func botSaveErrors(t *testing.T, f *botfile.File) []rule.FieldError {
	t.Helper()
	s, bad := validBotSave(saveOf(t, f, false))
	_, ruleBad := planRules(s.rules)
	return botSaveFieldErrors(append(bad, ruleBad...))
}

func checkOf(f *botfile.File) []rule.FieldError {
	return botfile.Check(f, ValidateBotFields, ValidateRuleSpec)
}

func busyLeaf() rule.Cond { return rule.Cond{Leaf: &rule.Leaf{Kind: rule.LeafBotBusy}} }

func allOf(children ...rule.Cond) rule.Cond { return rule.Cond{Op: rule.OpAll, Children: children} }

func busyLeaves(n int) []rule.Cond {
	out := make([]rule.Cond, n)
	for i := range out {
		out[i] = busyLeaf()
	}
	return out
}

func nestedGroups(n int) rule.Cond {
	c := busyLeaf()
	for range n {
		c = allOf(c)
	}
	return c
}

// rulesOf is n rules of the example's shape, each with its own rule and trigger id.
func rulesOf(n int) []botfile.RuleEntry {
	out := make([]botfile.RuleEntry, n)
	for i := range out {
		out[i] = botfile.RuleEntry{ID: fmt.Sprintf("r%02d", i), Spec: everyRule(fmt.Sprintf("Rule %d", i), fmt.Sprintf("t%02d", i), 60)}
	}
	return out
}

func everyTriggers(n int) []rule.Trigger {
	out := make([]rule.Trigger, n)
	for i := range out {
		out[i] = rule.Trigger{ID: fmt.Sprintf("t%02d", i), Kind: rule.KindEvery, Every: &rule.EveryTrigger{Minutes: 60}}
	}
	return out
}

type fileEdit struct {
	name    string
	edit    func(f *botfile.File)
	refused bool
}

// fileEdits are the file's bounds at their edges and the refusals the decoder leaves to bot_save's checks.
func fileEdits() []fileEdit {
	spec := func(edit func(s *rule.Spec)) func(f *botfile.File) {
		return func(f *botfile.File) { edit(&f.Rules[0].Spec) }
	}
	minutes := func(m int) func(f *botfile.File) {
		return spec(func(s *rule.Spec) { s.Triggers[0].Every.Minutes = wirenum.Int(m) })
	}
	return []fileEdit{
		{"the example", func(*botfile.File) {}, false},
		{"a name at its bound", func(f *botfile.File) { f.Name = strings.Repeat("n", marotte.MaxUserChatNameUnits) }, false},
		{"a name past its bound", func(f *botfile.File) { f.Name = strings.Repeat("n", marotte.MaxUserChatNameUnits+1) }, true},
		{"an empty name", func(f *botfile.File) { f.Name = "" }, true},
		{"an empty goal", func(f *botfile.File) { f.Goal = "" }, false},
		{"a goal at its bound", func(f *botfile.File) { f.Goal = strings.Repeat("g", marotte.MaxBotGoalBytes) }, false},
		{"a goal past its bound", func(f *botfile.File) { f.Goal = strings.Repeat("g", marotte.MaxBotGoalBytes+1) }, true},
		{"a goal holding a control character", func(f *botfile.File) { f.Goal = "a\x07b" }, true},
		{"steering at its bound", func(f *botfile.File) { f.Steering = strings.Repeat("s", marotte.MaxBotSteeringBytes) }, false},
		{"steering past its bound", func(f *botfile.File) { f.Steering = strings.Repeat("s", marotte.MaxBotSteeringBytes+1) }, true},
		{"a model that is no identifier", func(f *botfile.File) { f.Model = "a model" }, true},
		{"an effort that is no tier id", func(f *botfile.File) { f.Effort = "High" }, true},
		{"thinking off", func(f *botfile.File) { f.Effort = string(marotte.SwitchEffortOff) }, false},
		{"no rules", func(f *botfile.File) { f.Rules = []botfile.RuleEntry{} }, false},
		{"twenty rules", func(f *botfile.File) { f.Rules = rulesOf(rule.MaxRules) }, false},
		{"twenty-one rules", func(f *botfile.File) { f.Rules = rulesOf(rule.MaxRules + 1) }, true},
		{"a rule name at its bound", spec(func(s *rule.Spec) { s.Name = strings.Repeat("é", 80) }), false},
		{"a rule name past its bound", spec(func(s *rule.Spec) { s.Name = strings.Repeat("é", 81) }), true},
		{"a prompt at its bound", spec(func(s *rule.Spec) { s.Prompt = strings.Repeat("p", 8<<10) }), false},
		{"a prompt past its bound", spec(func(s *rule.Spec) { s.Prompt = strings.Repeat("p", 8<<10+1) }), true},
		{"an empty prompt", spec(func(s *rule.Spec) { s.Prompt = "" }), true},
		{"eight triggers", spec(func(s *rule.Spec) { s.Triggers = everyTriggers(8) }), false},
		{"nine triggers", spec(func(s *rule.Spec) { s.Triggers = everyTriggers(9) }), true},
		{"the shortest interval", minutes(rule.MinEveryMinutes), false},
		{"an interval below its bound", minutes(rule.MinEveryMinutes - 1), true},
		{"the longest interval", minutes(rule.MaxEveryMinutes), false},
		{"an interval past its bound", minutes(rule.MaxEveryMinutes + 1), true},
		{"twenty-four items", spec(func(s *rule.Spec) { s.Condition = new(allOf(allOf(busyLeaves(12)...), allOf(busyLeaves(12)...))) }), false},
		{"twenty-five items", spec(func(s *rule.Spec) {
			s.Condition = new(allOf(allOf(busyLeaves(12)...), allOf(busyLeaves(12)...), busyLeaf()))
		}), true},
		{"a group of twelve", spec(func(s *rule.Spec) { s.Condition = new(allOf(busyLeaves(12)...)) }), false},
		{"a group of thirteen", spec(func(s *rule.Spec) { s.Condition = new(allOf(busyLeaves(13)...)) }), true},
		{"groups at their deepest", spec(func(s *rule.Spec) { s.Condition = new(nestedGroups(5)) }), false},
		{"groups past their deepest", spec(func(s *rule.Spec) { s.Condition = new(nestedGroups(6)) }), true},
		{"a trigger id two rules share", func(f *botfile.File) {
			f.Rules = rulesOf(2)
			f.Rules[1].Spec.Triggers[0].ID = f.Rules[0].Spec.Triggers[0].ID
		}, true},
		{"a dangling triggered_by", spec(func(s *rule.Spec) {
			s.Condition = new(rule.Cond{Op: rule.OpAny, Children: []rule.Cond{allOf(
				rule.Cond{Leaf: &rule.Leaf{Kind: rule.LeafTriggeredBy, By: &rule.ByLeaf{Triggers: []string{"t-gone"}}}}, busyLeaf(),
			)}})
		}), true},
		{"an unknown trigger kind", spec(func(s *rule.Spec) { s.Triggers = []rule.Trigger{{ID: "t1", Kind: "hourly"}} }), true},
		{"an unknown group join", spec(func(s *rule.Spec) { s.Condition = new(rule.Cond{Op: "xor", Children: busyLeaves(1)}) }), true},
	}
}

func TestCheck_RefusesAtBotSavesPathsInItsWords(t *testing.T) {
	for _, tc := range fileEdits() {
		t.Run(tc.name, func(t *testing.T) {
			f := exampleBotFile()
			tc.edit(&f)

			got, want := plain(checkOf(&f)), botSaveErrors(t, &f)

			if refused := len(want) > 0; refused != tc.refused {
				t.Fatalf("bot_save refused %v (%+v), want %v", refused, want, tc.refused)
			}
			if !slices.Equal(got, want) {
				t.Errorf("Check = %+v, want bot_save's %+v", got, want)
			}
		})
	}
}

func TestCheck_TheExampleFileDecodesAndPasses(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "botfile", "testdata", "bot-file.golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	f, errs := botfile.Decode(data)
	if len(errs) > 0 {
		t.Fatalf("Decode refused the example: %+v", errs)
	}
	if want := exampleBotFile(); f.Name != want.Name || len(f.Rules) != 1 {
		t.Fatalf("Decode = %+v, want the example", f)
	}
	if errs := checkOf(&f); len(errs) > 0 {
		t.Errorf("Check refused the example: %+v", errs)
	}
}

func TestCheck_ANewerMinorNamesWhatThisBuildLacks(t *testing.T) {
	spec := func(edit func(s *rule.Spec)) func(f *botfile.File) {
		return func(f *botfile.File) { edit(&f.Rules[0].Spec) }
	}
	cases := []struct {
		name string
		edit func(f *botfile.File)
		want []rule.FieldError
	}{
		{
			"an unknown trigger kind", spec(func(s *rule.Spec) { s.Triggers = []rule.Trigger{{ID: "t1", Kind: "hourly"}} }),
			[]rule.FieldError{fieldErr("rules[0].triggers[0].kind", sentenceNewerValue)},
		},
		{
			"an unknown group join", spec(func(s *rule.Spec) { s.Condition = new(rule.Cond{Op: "xor", Children: busyLeaves(1)}) }),
			[]rule.FieldError{fieldErr("rules[0].condition.op", sentenceNewerValue)},
		},
		{
			"an unknown item kind", spec(func(s *rule.Spec) { s.Condition = new(rule.Cond{Leaf: &rule.Leaf{Kind: "zqx"}}) }),
			[]rule.FieldError{fieldErr("rules[0].condition.leaf.kind", sentenceNewerValue)},
		},
		{
			"an interval past this build's bound", spec(func(s *rule.Spec) { s.Triggers[0].Every.Minutes = rule.MaxEveryMinutes + 1 }),
			[]rule.FieldError{fieldErr("rules[0].triggers[0].every.minutes", sentenceNewerBound)},
		},
		{
			"a name past this build's bound", func(f *botfile.File) { f.Name = strings.Repeat("n", marotte.MaxUserChatNameUnits+1) },
			[]rule.FieldError{fieldErr("name", sentenceNewerBound)},
		},
		{
			"more rules than this build holds", func(f *botfile.File) { f.Rules = rulesOf(rule.MaxRules + 1) },
			[]rule.FieldError{fieldErr("rules", sentenceNewerBound)},
		},
		{
			"an empty prompt keeps its own words", spec(func(s *rule.Spec) { s.Prompt = "" }),
			[]rule.FieldError{fieldErr("rules[0].prompt", "Write what the Bot should do")},
		},
		{
			"a NOT group keeps its own words", spec(func(s *rule.Spec) { s.Condition = new(rule.Cond{Op: "not", Children: busyLeaves(1)}) }),
			[]rule.FieldError{fieldErr("rules[0].condition.op", "Use the item's own negative, such as “is off” or “does not match”")},
		},
		{"a file using nothing new", func(*botfile.File) {}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := exampleBotFile()
			tc.edit(&f)
			f.Version = "1.7"

			if got := plain(checkOf(&f)); !slices.Equal(got, tc.want) {
				t.Errorf("Check under 1.7 = %+v, want %+v", got, tc.want)
			}
			f.Version = "1.0"
			if got, want := plain(checkOf(&f)), botSaveErrors(t, &f); !slices.Equal(got, want) {
				t.Errorf("Check under 1.0 = %+v, want bot_save's %+v", got, want)
			}
		})
	}
}

func TestCheck_RefusesASetupPastOneSaveBesideItsOtherErrors(t *testing.T) {
	const sentenceTooLarge = "This Bot's setup is more than the 1 MB one save holds, so it cannot be created. Remove some rules from the file."
	f := exampleBotFile()
	f.Rules[0].Spec.Prompt = strings.Repeat("p", 1<<20)

	got := plain(checkOf(&f))

	want := []rule.FieldError{fieldErr("rules[0].prompt", "Use at most 8 KiB"), fieldErr("", sentenceTooLarge)}
	if !slices.Equal(got, want) {
		t.Errorf("Check = %+v, want %+v", got, want)
	}
}

func TestCmdBotSave_ABotCreatedFromAnImportedFileStartsWithTheStartingText(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "botfile", "testdata", "bot-file.golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	f, errs := botfile.Decode(data)
	if len(errs) > 0 || f.Name == "" {
		t.Fatalf("Decode = %+v %+v, want the example", f, errs)
	}
	for _, stray := range []bool{false, true} {
		t.Run(fmt.Sprintf("a stray memory_notes member %v", stray), func(t *testing.T) {
			store := testsupport.NewInMemoryChatStore()
			seedBot(t, store, "c-bot", "New Bot", &marotte.Bot{Memory: true})
			roles, _ := newBotRoles(t, store)
			if err := os.Mkdir(filepath.Join(roles.paths.ChatsDir, "c-bot"), 0o700); err != nil {
				t.Fatal(err)
			}
			req := botSaveReq(t, "c-bot", saveOf(t, &f, true))
			if stray {
				var m map[string]json.RawMessage
				if err := json.Unmarshal(req.Payload, &m); err != nil {
					t.Fatal(err)
				}
				m["memory_notes"] = json.RawMessage(`"- the old Bot's notes zqx-notes\n"`)
				if req.Payload, err = json.Marshal(m); err != nil {
					t.Fatal(err)
				}
			}

			if _, err := cmdBotSave(t.Context(), roles, req); err != nil {
				t.Fatalf("bot_save = %d %v, want 200", statusOf(err), err)
			}

			file := filepath.Join(roles.paths.ChatsDir, "c-bot", "memory", "memory.md")
			if got := memoryText(t, file); got != startingMemoryText {
				t.Errorf("memory.md = %q, want the starting text", got)
			}
			rec, err := json.Marshal(botOf(t, store, "c-bot"))
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(rec, []byte("zqx-notes")) {
				t.Errorf("the record holds the stray notes: %s", rec)
			}
		})
	}
}
