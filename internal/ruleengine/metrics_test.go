package ruleengine

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/rule"
	"github.com/cplieger/marotte/internal/testsupport"
)

// Every trigger label the engine counts under is on the page before its first evaluation: each built kind and Run
// now's.
func TestEngine_TheEvaluationSeriesPresetEveryKind(t *testing.T) {
	want := []string{manualKind}
	for _, k := range rule.NewCatalog().Kinds {
		want = append(want, string(k.Kind))
	}
	slices.Sort(want)
	got := slices.Compact(slices.Sorted(slices.Values(testsupport.PresetLabelValues("marotte_rule_evaluations_total", "trigger"))))
	if !slices.Equal(got, want) {
		t.Errorf("preset trigger labels %v, want %v", got, want)
	}
}

// MarotteRulesStalled reads when the rules were last looked through: within a minute while the loop turns, whether or not
// a Bot has anything to do, and no later than the last whole pass while the chats cannot be read or a record cannot be
// written.
func TestEngine_TheLastPassIsOnThePage(t *testing.T) {
	const series = "marotte_rule_engine_last_pass_timestamp_seconds"
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.seedBot("b1", armedRule("r1", specOf("Tidy", nil, everyT("t1", 15, "")), h.at(0)))
		h.start()
		h.advance(5*time.Minute + 30*time.Second)
		passed := testsupport.MetricValue(t, series)
		if age := float64(time.Now().Unix()) - passed; age < 0 || age > 60 {
			t.Errorf("the last pass was %v s ago with nothing due, want at most a minute", age)
		}

		h.fs.failing.Store(true)
		h.advance(30 * time.Minute)
		if age := float64(time.Now().Unix()) - testsupport.MetricValue(t, series); age < 15*60 {
			t.Errorf("the last pass was %v s ago although no record can be written, want the one before the fault", age)
		}
	})
}

// Chats that cannot be read at the start leave the time of the last look where it was, and the first list that can be read
// moves it, also when no Bot is in it.
func TestEngine_ChatsThatCannotBeReadAreNoPass(t *testing.T) {
	const series = "marotte_rule_engine_last_pass_timestamp_seconds"
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.fs.unread.Store(true)
		before := testsupport.MetricValue(t, series)
		h.start()
		h.advance(20 * time.Minute)
		if got := testsupport.MetricValue(t, series); got != before {
			t.Errorf("the last pass = %v after 20 minutes without a readable chat, want %v as before", got, before)
		}
		h.fs.unread.Store(false)
		h.advance(time.Minute + time.Second)
		if age := float64(time.Now().Unix()) - testsupport.MetricValue(t, series); age < 0 || age > 60 {
			t.Errorf("the last pass was %v s ago once the chats can be read, want at most a minute", age)
		}
	})
}
