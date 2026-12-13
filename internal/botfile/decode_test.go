package botfile

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/rule"
)

// The sentences the decoder's refusals show.
const (
	notBotFile      = "This is not a Bot file. Export one from a Bot's Advanced page."
	versionSentence = "This must be a version such as 1.0"
	repeatSentence  = "This file names one setting twice in the same place. Export the file again, or remove the repeat."
	neverSecret     = "A Bot file never holds a secret"
	mustSet         = "A Bot file must set this"
	badRuleID       = "A rule's id is 1 to 32 letters, digits, - or _"
	ruleTwice       = "This rule is listed twice"
)

func newerMajor(v string) string {
	return "This file was made by a newer marotte (file version " + v + "). Update marotte to import it."
}

func newerSetting(v string) string {
	return "This file was made by a newer marotte (" + v + "), and this build does not know this setting"
}

// baseFile is a valid file with every required member and one rule; each case edits it by replacement.
const baseFile = `{"format":"marotte-bot","version":"1.0","name":"CI watcher","goal":"g","memory":true,"model":"",` +
	`"supervised":false,"rules":[{"id":"r1","spec":{"name":"n","enabled":true,"prompt":"p",` +
	`"triggers":[{"id":"t1","kind":"every","every":{"minutes":120}}]}}]}`

func edit(pairs ...string) string {
	return strings.NewReplacer(pairs...).Replace(baseFile)
}

func fe(field, msg string) rule.FieldError { return rule.FieldError{Field: field, Error: msg} }

// plain is errs as the wire carries them, without their server-only class.
func plain(errs []rule.FieldError) []rule.FieldError {
	out := make([]rule.FieldError, len(errs))
	for i, e := range errs {
		out[i] = fe(e.Field, e.Error)
	}
	return out
}

func TestDecode_RefusesEachBadFileAtItsPathInBotSavesWords(t *testing.T) {
	withTestSecretKind(t)
	secretTrigger := `"triggers":[{"id":"t1","kind":"test_secret","limits":{"hold":"fifo","max_per_hour":1,"hold_cap":1}SECRET}]`
	withSecret := func(member string) string {
		return edit(`"triggers":[{"id":"t1","kind":"every","every":{"minutes":120}}]`, strings.Replace(secretTrigger, "SECRET", member, 1))
	}
	cases := []struct {
		name string
		body string
		want []rule.FieldError
	}{
		{"invalid JSON", `{"format":`, []rule.FieldError{fe("", notBotFile)}},
		{"a raw 0xFF byte in a rule prompt", edit(`"prompt":"p"`, "\"prompt\":\"p\xff\""), []rule.FieldError{fe("", notBotFile)}},
		{"not an object", `[1]`, []rule.FieldError{fe("", notBotFile)}},
		{"format absent", edit(`"format":"marotte-bot",`, ""), []rule.FieldError{fe("", notBotFile)}},
		{"a chat's export", edit(`"marotte-bot"`, `"marotte-chat"`), []rule.FieldError{fe("", notBotFile)}},
		{"version 0.4, with no other check run", edit(`"1.0"`, `"0.4"`, `"memory":true`, `"memory":"yes"`), []rule.FieldError{fe("version", versionSentence)}},
		{"version 2.0, with no other check run", edit(`"1.0"`, `"2.0"`, `"memory":true`, `"memory":"yes"`), []rule.FieldError{fe("", newerMajor("2.0"))}},
		{"version 1", edit(`"1.0"`, `"1"`), []rule.FieldError{fe("version", versionSentence)}},
		{"version 1.x", edit(`"1.0"`, `"1.x"`), []rule.FieldError{fe("version", versionSentence)}},
		{"version 1.1000", edit(`"1.0"`, `"1.1000"`), []rule.FieldError{fe("version", versionSentence)}},
		{"version as a number", edit(`"1.0"`, `1.0`), []rule.FieldError{fe("version", versionSentence)}},
		{"version absent", edit(`"version":"1.0",`, ""), []rule.FieldError{fe("version", versionSentence)}},
		{"a repeated name", edit(`"goal":"g"`, `"goal":"g","goal":"h"`), []rule.FieldError{fe("", repeatSentence)}},
		{"a repeated name in a trigger", edit(`"minutes":120`, `"minutes":120,"minutes":60`), []rule.FieldError{fe("", repeatSentence)}},
		{"an unknown member at the top", edit(`"supervised":false,`, `"supervised":false,"zqx-member":1,`), []rule.FieldError{fe("", "Field 8 of this object is not part of a Bot file")}},
		{"memory notes at the top", edit(`"memory":true,`, `"memory":true,"memory_notes":"my notes",`), []rule.FieldError{fe("", "Field 6 of this object is not part of a Bot file")}},
		{"an unknown member in a rule entry", edit(`{"id":"r1",`, `{"id":"r1","zqx-member":1,`), []rule.FieldError{fe("rules[0]", "Field 2 of this object is not part of a Bot file")}},
		{"an unknown member in a spec", edit(`"prompt":"p",`, `"prompt":"p","zqx-member":1,`), []rule.FieldError{fe("rules[0]", "Field 4 of this object is not part of a rule")}},
		{"an unknown member in a trigger", edit(`"every":{"minutes":120}`, `"every":{"minutes":120},"zqx-member":1`), []rule.FieldError{fe("rules[0].triggers[0]", "Field 4 of this object is not part of a rule")}},
		{"rule status", edit(`"prompt":"p",`, `"prompt":"p","status":{},`), []rule.FieldError{fe("rules[0].status", "The server writes this field")}},
		{"a trigger's hook id", edit(`"kind":"every",`, `"kind":"every","hook_id":"h",`), []rule.FieldError{fe("rules[0].triggers[0].hook_id", "The server writes this field")}},
		{"a mistyped name", edit(`"name":"CI watcher"`, `"name":5`), []rule.FieldError{fe("name", "This must be text")}},
		{"a mistyped memory", edit(`"memory":true`, `"memory":"yes"`), []rule.FieldError{fe("memory", "This must be true or false")}},
		{"rules not a list", edit(`"rules":[{"id":"r1","spec":{"name":"n","enabled":true,"prompt":"p","triggers":[{"id":"t1","kind":"every","every":{"minutes":120}}]}}]`, `"rules":{}`), []rule.FieldError{fe("rules", "This must be a list")}},
		{"a mistyped prompt", edit(`"prompt":"p"`, `"prompt":5`), []rule.FieldError{fe("rules[0].prompt", "This must be text")}},
		{"memory absent", edit(`"memory":true,`, ""), []rule.FieldError{fe("memory", mustSet)}},
		{"supervised absent", edit(`"supervised":false,`, ""), []rule.FieldError{fe("supervised", mustSet)}},
		{"name absent", edit(`"name":"CI watcher",`, ""), []rule.FieldError{fe("name", mustSet)}},
		{"a spec absent", edit(`,"spec":{"name":"n","enabled":true,"prompt":"p","triggers":[{"id":"t1","kind":"every","every":{"minutes":120}}]}`, ""), []rule.FieldError{fe("rules[0]", "This is not a rule")}},
		{"a rule id of 33 bytes", edit(`"id":"r1"`, `"id":"`+strings.Repeat("r", 33)+`"`), []rule.FieldError{fe("rules[0]", badRuleID)}},
		{"a rule id with a space", edit(`"id":"r1"`, `"id":"r 1"`), []rule.FieldError{fe("rules[0]", badRuleID)}},
		{"a rule id absent", edit(`"id":"r1",`, ""), []rule.FieldError{fe("rules[0]", badRuleID)}},
		{"two rules with one id", edit(`}}]}}]}`, `}}]}},{"id":"r1","spec":{"name":"m","enabled":true,"prompt":"q","triggers":[{"id":"t2","kind":"every","every":{"minutes":60}}]}}]}`), []rule.FieldError{fe("rules[1]", ruleTwice)}},
		{"a secret beside the marker's kind", withSecret(`,"secret":"s3cr3t-value"`), []rule.FieldError{fe("rules[0].triggers[0].secret", neverSecret)}},
		{"a secret that is not text", withSecret(`,"secret":5`), []rule.FieldError{fe("rules[0].triggers[0].secret", neverSecret)}},
		{"a secret kind with no marker", withSecret(""), []rule.FieldError{fe("rules[0].triggers[0]", sentenceTestSecret)}},
		{"an unknown member after the marker", strings.Replace(withSecret(""), `"kind":"test_secret",`, `"kind":"test_secret","secret":"not_exported","zqx-member":1,`, 1), []rule.FieldError{fe("rules[0].triggers[0]", "Field 4 of this object is not part of a rule")}},
		{"an unknown member before the marker", strings.Replace(withSecret(""), `"kind":"test_secret",`, `"kind":"test_secret","zqx-member":1,"secret":"not_exported",`, 1), []rule.FieldError{fe("rules[0].triggers[0]", "Field 3 of this object is not part of a rule")}},
		{"the marker on a kind with no secret", edit(`"kind":"every",`, `"kind":"every","secret":"not_exported",`), []rule.FieldError{fe("rules[0].triggers[0].secret", neverSecret)}},
		{"a newer minor's member at the top", edit(`"1.0"`, `"1.7"`, `"supervised":false,`, `"supervised":false,"zqx-member":1,`), []rule.FieldError{fe("", newerSetting("1.7"))}},
		{"a newer minor's member in a spec", edit(`"1.0"`, `"1.7"`, `"prompt":"p",`, `"prompt":"p","zqx-member":1,`), []rule.FieldError{fe("rules[0]", newerSetting("1.7"))}},
		{"a newer minor's member in a trigger", edit(`"1.0"`, `"1.7"`, `"every":{"minutes":120}`, `"every":{"minutes":120},"zqx-member":{}`), []rule.FieldError{fe("rules[0].triggers[0]", newerSetting("1.7"))}},
		{"a newer minor's mistyped member keeps its own words", edit(`"1.0"`, `"1.7"`, `"memory":true`, `"memory":"yes"`), []rule.FieldError{fe("memory", "This must be true or false")}},
		{"every refusal at once", edit(`"supervised":false,`, `"supervised":false,"zqx-member":1,`, `"prompt":"p",`, `"prompt":"p","zqx-member":1,`, `"id":"r1"`, `"id":"r 1"`), []rule.FieldError{
			fe("", "Field 8 of this object is not part of a Bot file"), fe("rules[0]", badRuleID),
			fe("rules[0]", "Field 4 of this object is not part of a rule"),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, errs := Decode([]byte(tc.body))
			if errs = plain(errs); !slices.Equal(errs, tc.want) {
				t.Errorf("Decode errors = %+v, want %+v", errs, tc.want)
			}
			for _, e := range errs {
				if strings.Contains(e.Error, "zqx") || strings.Contains(e.Error, "memory_notes") || strings.Contains(e.Error, "s3cr3t") {
					t.Errorf("error %+v quotes the file's own text", e)
				}
			}
		})
	}
}

func TestDecode_ReadsAValidFile(t *testing.T) {
	withTestSecretKind(t)
	want := File{
		Format: Format, Version: "1.0", Name: "CI watcher", Goal: "g", Memory: true,
		Rules: []RuleEntry{{ID: "r1", Spec: rule.Spec{
			Name: "n", Enabled: true, Prompt: "p",
			Triggers: []rule.Trigger{{ID: "t1", Kind: rule.KindEvery, Every: &rule.EveryTrigger{Minutes: 120}}},
		}}},
	}
	marker := `"triggers":[{"id":"t1","kind":"test_secret","secret":"not_exported","limits":{"hold":"fifo","max_per_hour":1,"hold_cap":1}}]`
	withMarker := want
	withMarker.Rules = []RuleEntry{{ID: "r1", Spec: rule.Spec{Name: "n", Enabled: true, Prompt: "p", Triggers: []rule.Trigger{{
		ID: "t1", Kind: testSecretKind, Limits: &rule.TriggerLimits{Hold: rule.HoldFIFO, MaxPerHour: 1, HoldCap: 1},
	}}}}}
	newer := want
	newer.Version = "1.7"
	cases := []struct {
		name string
		body string
		want File
	}{
		{"as written", baseFile, want},
		{"after a byte order mark", "\xef\xbb\xbf" + baseFile, want},
		{"with the marker in its secret's place", edit(`"triggers":[{"id":"t1","kind":"every","every":{"minutes":120}}]`, marker), withMarker},
		{"under a newer minor that adds nothing it uses", edit(`"1.0"`, `"1.7"`), newer},
		{"with no rules", edit(`[{"id":"r1","spec":{"name":"n","enabled":true,"prompt":"p","triggers":[{"id":"t1","kind":"every","every":{"minutes":120}}]}}]`, `[]`), func() File { f := want; f.Rules = []RuleEntry{}; return f }()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, errs := Decode([]byte(tc.body))
			if len(errs) > 0 {
				t.Fatalf("Decode refused: %+v", errs)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Decode = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func FuzzDecode_roundtrip(f *testing.F) {
	f.Add([]byte(baseFile))
	f.Add(encode(exampleFile()))
	f.Add([]byte(edit(`"prompt":"p"`, `"prompt":"a\u2028<b>&"`)))
	f.Add([]byte(edit(`"supervised":false,`, `"supervised":false,"x":1,`)))
	f.Fuzz(func(t *testing.T, data []byte) {
		file, errs := Decode(data)
		if len(errs) > 0 {
			return
		}
		enc := encode(file)
		again, errs := Decode(enc)
		if len(errs) > 0 {
			t.Fatalf("an accepted file's encoding is refused: %+v\n%s", errs, enc)
		}
		if reenc := encode(again); string(reenc) != string(enc) {
			t.Fatalf("encode(Decode(encode(f))) =\n%s\nwant %s", reenc, enc)
		}
	})
}
