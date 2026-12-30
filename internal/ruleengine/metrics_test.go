package ruleengine

import (
	"log/slog"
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
	const series = "marotte_rule_engine_last_success_timestamp_seconds"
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
// moves it, also when no Bot is in it. The deadline moves on all the while, since the loop itself runs.
func TestEngine_ChatsThatCannotBeReadAreNoPass(t *testing.T) {
	const series = "marotte_rule_engine_last_success_timestamp_seconds"
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.fs.unread.Store(true)
		before := testsupport.MetricValue(t, series)
		h.start()
		h.advance(20 * time.Minute)
		if got := testsupport.MetricValue(t, series); got != before {
			t.Errorf("the last pass = %v after 20 minutes without a readable chat, want %v as before", got, before)
		}
		if due := testsupport.MetricValue(t, "marotte_rule_engine_deadline_timestamp_seconds"); due < float64(time.Now().Unix()) {
			t.Errorf("the next look was due %v s ago while the loop runs", float64(time.Now().Unix())-due)
		}
		h.fs.unread.Store(false)
		h.advance(time.Minute + time.Second)
		if age := float64(time.Now().Unix()) - testsupport.MetricValue(t, series); age < 0 || age > 60 {
			t.Errorf("the last pass was %v s ago once the chats can be read, want at most a minute", age)
		}
	})
}

// The same later on: a Bot whose record can no longer be read does not wake, also while other passes go through, and the
// time of the last look stands still until it can be read again.
func TestEngine_ABotThatCannotBeReadIsNoPass(t *testing.T) {
	const series = "marotte_rule_engine_last_success_timestamp_seconds"
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.seedBot("b1", armedRule("r1", specOf("Tidy", nil, everyT("t1", 15, "")), h.at(0)))
		h.start()
		h.advance(5 * time.Minute)
		age := func() float64 { return float64(time.Now().Unix()) - testsupport.MetricValue(t, series) }

		h.fs.damaged.Store(true)
		h.advance(30 * time.Minute)
		if got := age(); got < 19*60 {
			t.Errorf("the last look was %v s ago although the Bot due 20 minutes ago cannot be read, want the one before", got)
		}
		h.fs.damaged.Store(false)
		h.advance(2 * time.Minute)
		if got := age(); got > 60 {
			t.Errorf("after the repair the last look was %v s ago, want at most a minute", got)
		}
		h.wantSent("after the repair", 1)
	})
}

// A Bot is as asleep when its record was damaged before marotte started, or when its log cannot be read for a prompt that
// may have been sent: the time of the last look stands still, the log names the chat once, and other Bots go on.
func TestEngine_ABotThatCannotBeReadFromTheStartIsNoPass(t *testing.T) {
	const series = "marotte_rule_engine_last_success_timestamp_seconds"
	cases := map[string]func(h *harness) (repair func()){
		"its record": func(h *harness) func() {
			h.seedBot("b1", armedRule("r1", specOf("Tidy", nil, everyT("t1", 15, "")), h.at(0)))
			return testsupport.SpoilChatHead(h.t, h.dir, "b1")
		},
		"its log": func(h *harness) func() {
			r := armedRule("r1", specOf("Tidy", nil, everyT("t1", 15, "")), h.at(0))
			r.Status.Queue = []rule.QueuedEvent{{EventID: "every:t1:1", Trigger: "t1", Stage: rule.StageFired}}
			h.seedBot("b1", r)
			h.fs.logless.Store(true)
			return func() { h.fs.logless.Store(false) }
		},
	}
	for name, damage := range cases {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				h.seedBot("b2", armedRule("r2", specOf("Sort", nil, everyT("t2", 15, "")), h.at(0)))
				repair := damage(h)
				before := testsupport.MetricValue(t, series)
				h.start()
				h.advance(20 * time.Minute)
				if got := testsupport.MetricValue(t, series); got != before {
					t.Errorf("the last look = %v after 20 minutes with an unreadable Bot, want %v as before", got, before)
				}
				if n := h.logs.lines(slog.LevelWarn, "a chat's rules cannot be read, so none of them wakes it; trying again every minute"); n != 1 {
					t.Errorf("the log names the Bot %d times, want once", n)
				}
				h.wantSent("the other Bot", 1)

				repair()
				h.advance(2 * time.Minute)
				if age := float64(time.Now().Unix()) - testsupport.MetricValue(t, series); age < 0 || age > 60 {
					t.Errorf("after the repair the last look was %v s ago, want at most a minute", age)
				}
			})
		})
	}
}
