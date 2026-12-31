package rule

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

// The client fills the catalogue's templates by hand; this fixture holds the catalogue and the server's own phrase
// for each case, and the client's rule-summary tests read it, so the two sides cannot drift.
const (
	clientFixturePath = "../../static-src/__fixtures__/rule-phrases.json"
	clientFixtureCmd  = "UPDATE_GOLDEN=1 go test ./internal/rule/ -run TestClientPhraseFixture"
	clientFixtureTest = "static-src/rule-summary.test.ts"
)

type phraseCase struct {
	Trigger *Trigger `json:"trigger,omitempty"`
	Leaf    *Leaf    `json:"leaf,omitempty"`
	Name    string   `json:"name"`
	Phrase  string   `json:"phrase"`
}

type clientFixture struct {
	Catalog  Catalog      `json:"catalog"`
	Triggers []phraseCase `json:"triggers"`
	Leaves   []phraseCase `json:"leaves"`
}

func fixtureTriggers() []phraseCase {
	weekly := func(time string, days ...int) Trigger {
		return atTrigger("t", AtTrigger{Days: DaysWeekdays, Weekdays: days, Time: time})
	}
	monthly := func(day int) Trigger {
		return atTrigger("t", AtTrigger{Days: DaysMonthly, MonthDay: day, Time: "18:00"})
	}
	cases := []struct {
		name string
		trig Trigger
	}{
		{"every, hours", everyAnchored(180, AnchorLast)},
		{"every, no anchor", everyAnchored(180, "")},
		{"every, idle", everyAnchored(120, AnchorIdle)},
		{"every, minutes", everyAnchored(5, AnchorLast)},
		{"every, hours and minutes", everyAnchored(90, AnchorLast)},
		{"every, days and hours", everyAnchored(2160, AnchorLast)},
		{"every, a week", everyAnchored(10080, AnchorIdle)},
		{"daily", atTrigger("t", AtTrigger{Days: DaysDaily, Time: "09:00"})},
		{"Monday to Friday", weekly("09:00", 1, 2, 3, 4, 5)},
		{"one weekday", weekly("14:00", 1)},
		{"all seven days", weekly("09:00", 0, 1, 2, 3, 4, 5, 6)},
		{"a run across Sunday", weekly("09:00", 5, 6, 0)},
		{"the weekend", weekly("10:00", 6, 0)},
		{"scattered days", weekly("08:00", 5, 1, 3)},
		{"the last day", monthly(MonthDayLast)},
		{"the 1st", monthly(1)},
		{"the 2nd", monthly(2)},
		{"the 3rd", monthly(3)},
		{"the 11th", monthly(11)},
		{"the 22nd", monthly(22)},
		{"any git account", reconnectTrigger("t", "")},
		{"one git account", reconnectTrigger("t", "gitea:git.example.com:3000")},
		{"a pull request in a repository", prTrigger("t", nil)},
		{"a pull request at an owner", prTrigger("t", func(g *GitTrigger) { g.Repo, g.Owner = "", "octocat" })},
		{"an issue in a repository", func() Trigger { tr := prTrigger("t", nil); tr.Kind = KindIssueOpened; return tr }()},
		{"a label on a pull request in a repository", labelTrigger("t", KindPRLabeled, nil)},
		{"a label on an issue at an owner", labelTrigger("t", KindIssueLabeled, func(g *GitTrigger) { g.Repo, g.Owner = "", "octocat" })},
		{"a release", releaseTrigger("t", nil)},
		{"any run", runTrigger("t", nil)},
		{"any run at GitLab", runTrigger("t", func(g *GitTrigger) { g.Connection = "gitlab:gitlab.com" })},
		{"a run of one file on one branch, two results", runTrigger("t", func(g *GitTrigger) {
			g.Workflow, g.Branch, g.Results = "weekly.yaml", "main", []RunResult{ResultSuccess, ResultFailure}
		})},
		{"a cancelled or skipped run", runTrigger("t", func(g *GitTrigger) {
			g.Results = []RunResult{ResultCancelled, ResultSkipped}
		})},
	}
	out := make([]phraseCase, len(cases))
	for i, c := range cases {
		out[i] = phraseCase{Name: c.name, Trigger: &c.trig, Phrase: triggerPhrase(c.trig)}
	}
	return out
}

func fixtureLeaves() []phraseCase {
	ev := func(op FieldOp, value string, values ...string) Leaf {
		return Leaf{Kind: leafEventField, Event: &EventLeaf{Field: "trigger_name", Op: op, Value: value, Values: values}}
	}
	cases := []struct {
		name string
		leaf Leaf
	}{
		{"working", Leaf{Kind: LeafBotBusy}},
		{"waiting on you", Leaf{Kind: LeafBotWaiting}},
		{"a time window", Leaf{Kind: leafTimeWindow, Time: &TimeLeaf{From: "08:00", To: "20:00", Weekdays: []int{1, 2, 3, 4, 5}}}},
		{"a time window every day", Leaf{Kind: leafTimeWindow, Time: &TimeLeaf{From: "22:00", To: "06:00", Weekdays: []int{0, 1, 2, 3, 4, 5, 6}}}},
		{"a time window on two days", Leaf{Kind: leafTimeWindow, Time: &TimeLeaf{From: "09:00", To: "12:00", Weekdays: []int{6, 0}}}},
		{"last ran", Leaf{Kind: LeafRuleLastRan, Rule: &LastRanLeaf{Minutes: 360}}},
		{"last ran, days", Leaf{Kind: LeafRuleLastRan, Rule: &LastRanLeaf{Minutes: 2880}}},
		{"field is", ev(fieldIs, "every 2 h")},
		{"field one of", ev(fieldOneOf, "", "every 2 h", "every 6 h")},
		{"field contains", ev(fieldContains, "2 h")},
		{"field starts with", ev(fieldStartsWith, "every")},
		{"field matches", ev(fieldMatches, "every *")},
		{"field above", ev(fieldAbove, "3")},
		{"field below", ev(fieldBelow, "3")},
		{"field is set", ev(fieldIsSet, "")},
	}
	// A skip reason names the state that holds when a leaf is false, the leaf's opposite, so the reason for the
	// flipped leaf is the leaf as written: the summary's phrase. The snapshot holds the field and a last fire, so
	// neither the missing-field nor the never-ran wording applies.
	e := evaluator{s: &Snapshot{LastFire: 1, Event: Event{Fields: map[string]any{"trigger_name": "every 2 h"}}}}
	var out []phraseCase
	for _, c := range cases {
		for _, not := range []bool{false, true} {
			l := c.leaf
			l.Not = not
			flipped := l
			flipped.Not = !not
			name := c.name
			if not {
				name += ", negative"
			}
			out = append(out, phraseCase{Name: name, Leaf: &l, Phrase: e.leafReason(&flipped, False)})
		}
	}
	return out
}

func TestClientPhraseFixture_MatchesTheServersPhrases(t *testing.T) {
	want, err := json.MarshalIndent(clientFixture{Catalog: NewCatalog(), Triggers: fixtureTriggers(), Leaves: fixtureLeaves()}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(clientFixturePath, want, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(clientFixturePath)
	if err != nil {
		t.Fatalf("read %s (run %s, then %s): %v", clientFixturePath, clientFixtureCmd, clientFixtureTest, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is stale: run %s, then %s", clientFixturePath, clientFixtureCmd, clientFixtureTest)
	}
}
