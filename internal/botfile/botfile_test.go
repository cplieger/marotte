package botfile

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rule"
)

const goldenPath = "testdata/bot-file.golden.json"

func TestEncode_TheExampleSetupWritesTheGoldenBytes(t *testing.T) {
	got := encode(exampleFile())
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(goldenPath, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read %s: %v (regenerate: UPDATE_GOLDEN=1 go test ./internal/botfile/ -run TestEncode_TheExampleSetupWritesTheGoldenBytes)", goldenPath, err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("Encode =\n%s\nwant %s (regenerate: UPDATE_GOLDEN=1 go test ./internal/botfile/ -run TestEncode_TheExampleSetupWritesTheGoldenBytes)", got, want)
	}
}

func TestEncode_IsByteStableAndKeepsHTMLCharactersRaw(t *testing.T) {
	f := exampleFile()
	f.Rules[0].Spec.Prompt = "Check a & b < c > d\u2028then stop"
	first, second := encode(f), encode(f)
	if !bytes.Equal(first, second) {
		t.Fatalf("two encodes of one setup differ:\n%s\n%s", first, second)
	}
	if !bytes.Contains(first, []byte(`"Check a & b < c > d\u2028then stop"`)) {
		t.Errorf("prompt not written with &, < and > raw and U+2028 escaped:\n%s", first)
	}
	if !bytes.HasSuffix(first, []byte("}\n")) || !bytes.HasPrefix(first, []byte("{\n  \"format\": ")) {
		t.Errorf("file is not two-space indented with a trailing newline:\n%s", first)
	}
}

// fullFile sets every member of the file and of a rule spec the built kinds hold.
func fullFile() File {
	f := exampleFile()
	f.Supervised = true
	f.Rules = append(f.Rules, RuleEntry{ID: "rule-two", Spec: rule.Spec{
		Name: "Weekday digest", Prompt: "Write the digest.", Enabled: false,
		Triggers: []rule.Trigger{
			{ID: "at-1", Kind: rule.KindAt, At: &rule.AtTrigger{Days: rule.DaysWeekdays, Time: "09:30", Weekdays: []int{1, 2, 5}}},
			{ID: "at-2", Kind: rule.KindAt, At: &rule.AtTrigger{Days: rule.DaysMonthly, Time: "18:00", MonthDay: rule.MonthDayLast}},
			{ID: "sec-1", Kind: testSecretKind, Limits: &rule.TriggerLimits{MaxPerHour: 4, MaxPerDay: 9, HoldCap: 3, Hold: rule.HoldFIFO}},
		},
		Condition: &rule.Cond{Op: rule.OpAny, Children: []rule.Cond{
			{Leaf: &rule.Leaf{Kind: rule.LeafTriggeredBy, By: &rule.ByLeaf{Triggers: []string{"at-1", "sec-1"}}}},
			{Op: rule.OpAll, Children: []rule.Cond{
				{Leaf: &rule.Leaf{Kind: rule.LeafBotBusy, Not: true}},
				{Leaf: &rule.Leaf{Kind: rule.LeafRuleLastRan, Rule: &rule.LastRanLeaf{Minutes: 90}}},
				{Leaf: &rule.Leaf{Kind: "time_window", Time: &rule.TimeLeaf{From: "22:00", To: "06:00", Weekdays: []int{0, 6}}}},
				{Leaf: &rule.Leaf{Kind: "event_field", Event: &rule.EventLeaf{Field: "labels", Op: "one_of", Values: []string{"a", "b"}, Trigger: "sec-1"}}},
			}},
		}},
	}})
	return f
}

func TestDecode_ReadsBackEveryMemberEncodeWrote(t *testing.T) {
	withTestSecretKind(t)
	want := fullFile()
	got, errs := Decode(encode(want))
	if len(errs) > 0 {
		t.Fatalf("Decode(encode(x)) refused: %v\n%s", errs, encode(want))
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Decode(encode(x)) =\n%+v\nwant %+v", got, want)
	}
}

func TestEncode_ASecretKindCarriesTheMarkerInPlaceOfItsSecret(t *testing.T) {
	withTestSecretKind(t)
	var doc struct {
		Rules []struct {
			Spec struct {
				Triggers []map[string]json.RawMessage `json:"triggers"`
			} `json:"spec"`
		} `json:"rules"`
	}
	if err := json.Unmarshal(encode(fullFile()), &doc); err != nil {
		t.Fatal(err)
	}
	ts := doc.Rules[1].Spec.Triggers
	if got := string(ts[2]["secret"]); got != `"not_exported"` {
		t.Errorf("the secret kind's secret = %s, want \"not_exported\"", got)
	}
	for _, i := range []int{0, 1} {
		if _, ok := ts[i]["secret"]; ok {
			t.Errorf("trigger %d, of a kind with no secret, carries a secret member", i)
		}
	}
}

// botRecord is a started Bot with every runtime member set, each runtime string holding marker.
func botRecord(marker string) *marotte.Chat {
	f := fullFile()
	mark := &rule.Mark{Trigger: "at-1", EventID: marker, Summary: marker, Reason: marker, At: 7}
	rules := []rule.Rule{
		{ID: f.Rules[0].ID, Spec: f.Rules[0].Spec},
		{ID: f.Rules[1].ID, Spec: f.Rules[1].Spec, Status: rule.Status{
			LastFire: mark, LastSkip: mark, LastFailure: mark, Sent: []int64{1, 2}, Recent: []string{marker},
			Presses: []rule.Press{{EventID: marker, Outcome: rule.PressFired, Reason: marker}},
			Queue: []rule.QueuedEvent{{
				Stage: rule.StageNew, Trigger: "at-1", EventID: marker, MessageID: marker,
				Data: json.RawMessage(`{"` + marker + `":1}`), SeenAt: 3, Depth: 1,
			}},
			Dropped: 2,
			Triggers: map[string]rule.TriggerState{"at-1": {
				Day: &rule.DayCount{Date: "2026-12-01", N: 2}, Cursor: json.RawMessage(`"` + marker + `"`),
				LastEvent: json.RawMessage(`"` + marker + `"`), Sent: []int64{5}, ArmedAt: 9, LastAt: 10,
			}},
		}},
	}
	return &marotte.Chat{
		ID: "c-0123456789abcdef0123456789abcdef", Name: f.Name, Model: "claude-opus-4.1", PendingModel: f.Model,
		Effort: "low", PendingEffort: f.Effort, SupervisedMode: f.Supervised, ACPSessionID: marker,
		Draft: marker, CompactionWatermark: marker, Attachments: []string{marker}, CreatedAt: 1, UpdatedAt: 2,
		Bot: &marotte.Bot{
			Goal: f.Goal, Steering: f.Steering, Memory: f.Memory, Rules: rules,
			StartedAt: 11, ClosedAt: 12, SpecVersion: 13, RulesVersion: 14, Paused: true,
			MadeBy: &marotte.BotAgent{ChatID: "c-1", Name: marker, At: 15}, ChangedBy: &marotte.BotAgent{ChatID: "c-2", Name: marker, At: 16},
		},
	}
}

func TestFromRecord_IsTheSetupAndNothingTheBotDid(t *testing.T) {
	withTestSecretKind(t)
	const marker = "zz-runtime-marker"
	rec := botRecord(marker)
	got := FromRecord(rec)
	if want := fullFile(); !reflect.DeepEqual(got, want) {
		t.Fatalf("FromRecord =\n%+v\nwant %+v", got, want)
	}
	enc := encode(got)
	if bytes.Contains(enc, []byte(marker)) {
		t.Errorf("the file holds a runtime value:\n%s", enc)
	}
	var doc any
	if err := json.Unmarshal(enc, &doc); err != nil {
		t.Fatal(err)
	}
	forbidden := runtimeKeys()
	walkKeys(doc, func(key string, value any) {
		switch {
		case key == "secret" && value == "not_exported":
		case key == "id": // a rule's or trigger's id is the file's own label
		case slices.Contains(rule.ServerFields(), key):
			t.Errorf("the file holds the server-held member %q", key)
		case forbidden[key]:
			t.Errorf("the file holds the runtime member %q", key)
		}
	})
}

func TestFromRecord_ADraftAndAStartedBotWithOneSetupGiveOneFile(t *testing.T) {
	withTestSecretKind(t)
	started := botRecord("x")
	draft := botRecord("y")
	b := *draft.Bot
	b.StartedAt, b.ClosedAt, b.Paused, b.SpecVersion, b.RulesVersion = 0, 0, false, 1, 0
	for i := range b.Rules {
		b.Rules[i].Status = rule.Status{}
	}
	draft.Bot = &b
	if a, d := encode(FromRecord(started)), encode(FromRecord(draft)); !bytes.Equal(a, d) {
		t.Errorf("started and draft files differ:\n%s\n%s", a, d)
	}
}

func TestFromRecord_NamesTheNextTurnsModelAndEffort(t *testing.T) {
	rec := botRecord("x")
	rec.PendingModel, rec.PendingEffort, rec.Thinking = "", "", marotte.ThinkingOff
	got := FromRecord(rec)
	if got.Model != "claude-opus-4.1" || got.Effort != string(marotte.SwitchEffortOff) {
		t.Errorf("model %q effort %q, want the record's claude-opus-4.1 and off", got.Model, got.Effort)
	}
}

// runtimeKeys are the JSON names of every record and rule-status member that no File member shares.
func runtimeKeys() map[string]bool {
	keep := map[string]bool{}
	collectNames(reflect.TypeFor[File](), keep, map[reflect.Type]bool{})
	out := map[string]bool{}
	for _, typ := range []reflect.Type{
		reflect.TypeFor[marotte.Chat](), reflect.TypeFor[rule.Status](), reflect.TypeFor[rule.Rule](),
	} {
		names := map[string]bool{}
		collectNames(typ, names, map[reflect.Type]bool{})
		for n := range names {
			if !keep[n] {
				out[n] = true
			}
		}
	}
	return out
}

func collectNames(typ reflect.Type, into map[string]bool, seen map[reflect.Type]bool) {
	for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Map {
		typ = typ.Elem()
	}
	if typ.Kind() != reflect.Struct || seen[typ] {
		return
	}
	seen[typ] = true
	for f := range typ.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "-" {
			continue
		}
		if name != "" {
			into[name] = true
		}
		collectNames(f.Type, into, seen)
	}
}

func walkKeys(v any, visit func(key string, value any)) {
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			visit(k, x)
			walkKeys(x, visit)
		}
	case []any:
		for _, x := range v {
			walkKeys(x, visit)
		}
	}
}
