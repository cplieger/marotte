package ruleengine

import (
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rule"
)

// A calendar slot marotte was down for is evaluated late, with late_by in seconds, so a bound on lateness skips it.
func TestEngine_ALateCalendarSlotSkipsABoundOnLateness(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		due := h.t0.Add(time.Hour)
		atMost5 := leafCond(rule.Leaf{
			Kind: rule.LeafKind("event_field"), Not: true,
			Event: &rule.EventLeaf{Field: "late_by", Op: rule.FieldOp("above"), Value: "5"},
		})
		daily := rule.Trigger{ID: "t1", Kind: rule.KindAt, At: &rule.AtTrigger{Days: rule.DaysDaily, Time: due.Format("15:04")}}
		h.seedBot("b1", armedRule("r1", specOf("Tidy", atMost5, daily), h.at(0)))
		h.start()
		h.advance(30 * time.Minute)
		h.stop()
		h.advance(40 * time.Minute)
		h.restart()

		h.wantSent("after the restart", 0)
		r := h.rule("b1", "r1")
		id := "at:t1:" + strconv.FormatInt(due.UnixMilli(), 10)
		if r.Status.LastSkip == nil || r.Status.LastSkip.EventID != id ||
			r.Status.LastSkip.Reason != "Skipped: the event's late_by is above 5" {
			t.Errorf("last skip %+v, want %s skipped: the event's late_by is above 5", r.Status.LastSkip, id)
		}
		if len(r.Status.Queue) != 0 || r.Status.LastFire != nil {
			t.Errorf("queue %v last fire %+v, want nothing fired", eventIDs(r.Status.Queue), r.Status.LastFire)
		}
	})
}

// Every evaluated slot, fired or skipped, is its trigger's last real event, which Test this rule then reads.
func TestEngine_AnEvaluatedSlotIsItsTriggersLastEvent(t *testing.T) {
	cases := []struct {
		name string
		cond *rule.Cond
	}{
		{"fired", nil},
		{"skipped", leafCond(rule.Leaf{Kind: rule.LeafBotWaiting})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				h.seedBot("b1", armedRule("r1", specOf("Tidy", tc.cond, everyT("t1", 5, "")), h.at(0)))
				h.start()
				h.advance(5 * time.Minute)

				r := h.rule("b1", "r1")
				last := r.Status.Triggers["t1"].LastEvent
				ev, err := rule.DecodeEvent(last)
				if err != nil {
					t.Fatalf("last event %s: %v", last, err)
				}
				dueAt := time.UnixMilli(h.at(5 * time.Minute)).Format(time.RFC3339)
				if id := dueID("t1", h.at(5*time.Minute)); ev.Fields["event_id"] != id || ev.Fields["due_at"] != dueAt {
					t.Errorf("last event %v, want the 5 min slot %s due at %s", ev.Fields, id, dueAt)
				}

				c, _, err := h.store.Lookup(t.Context(), "b1")
				if err != nil {
					t.Fatal(err)
				}
				got, err := Test(&DryRun{Now: time.Now(), Chat: c, Spec: r.Spec, Saved: 0, Trigger: "t1", Data: last, Ready: true})
				if err != nil {
					t.Fatalf("Test over the last event: %v", err)
				}
				if !strings.Contains(got.Text, dueAt) {
					t.Errorf("text %q, want the slot's due_at %s", got.Text, dueAt)
				}
			})
		})
	}
}

// atT is a daily at trigger.
func atT(id, clock string) rule.Trigger {
	return rule.Trigger{ID: id, Kind: rule.KindAt, At: &rule.AtTrigger{Time: clock, Days: rule.DaysDaily}}
}

// A clock set back by three hours leaves every saved instant ahead of now: each trigger starts over from now instead
// of waiting until the clock has caught up.
func TestEngine_AClockSetBackStartsEachTriggerOver(t *testing.T) {
	for _, c := range []struct {
		name    string
		trigger rule.Trigger
		cond    *rule.Cond
		// want is the due time after the correction, from the correction on.
		want time.Duration
	}{
		{"every 30 minutes", everyT("t1", 30, ""), nil, 30 * time.Minute},
		{"30 minutes after the last turn", everyT("t1", 30, rule.AnchorIdle), nil, 30 * time.Minute},
		{
			"every 30 minutes, when it last ran more than 20 minutes ago", everyT("t1", 30, ""),
			leafCond(rule.Leaf{Kind: rule.LeafRuleLastRan, Rule: &rule.LastRanLeaf{Minutes: 20}}), 30 * time.Minute,
		},
		// The bubble starts at midnight UTC, which the trigger reads in the server's zone.
		{"two hours on, already fired on the old clock", atT("t1", time.Date(2000, 1, 1, 2, 0, 0, 0, time.UTC).Local().Format("15:04")), nil, 2 * time.Hour},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				old := h.at(3 * time.Hour)
				r := armedRule("r1", specOf("Tidy", c.cond, c.trigger), old)
				r.Status.Triggers["t1"] = rule.TriggerState{ArmedAt: h.at(-time.Hour), LastAt: old, Sent: []int64{old}}
				r.Status.Sent, r.Status.LastFire = []int64{old}, &rule.Mark{Trigger: "t1", At: old}
				event := string(c.trigger.Kind) + ":t1:" + strconv.FormatInt(h.at(c.want), 10)
				r.Status.Recent = []string{event}
				h.seedBot("b1", r)
				h.mutate("b1", func(c *marotte.Chat) { c.LastTurnEndedAt = old })
				h.start()

				h.advance(c.want - time.Second)
				h.wantSent("before the due time", 0)
				h.advance(time.Second)
				if got := eventIDOf(h.wantSent("at the due time", 1)[0]); got != event {
					t.Errorf("sent %q, want %q", got, event)
				}
			})
		})
	}
}

// A saved instant a few seconds ahead is ordinary clock drift, which moves no schedule.
func TestEngine_AnAnchorWithinAMinuteAheadStays(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.seedBot("b1", armedRule("r1", specOf("Tidy", nil, everyT("t1", 5, "")), h.at(50*time.Second)))
		h.start()
		h.advance(5*time.Minute + 49*time.Second)
		h.wantSent("before the due time", 0)
		h.advance(time.Second)
		h.wantSent("at the due time", 1)
	})
}

// The running engine sleeps until due times it reckoned on the old clock, so a pass that finds the clock set back
// takes every Bot.
func TestEngine_APassAfterTheClockWentBackTakesEveryBot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.seedBot("b1", armedRule("r1", specOf("Tidy", nil, everyT("t1", 300, "")), h.at(0)))
		h.start()
		h.stop()
		// The bubble's clock only goes forward, so the passes take their now from the test.
		h.eng.pass(t.Context(), h.t0.Add(3*time.Hour))
		h.mutate("b1", func(c *marotte.Chat) {
			c.Bot.Rules[0].Status.Triggers["t1"] = rule.TriggerState{ArmedAt: h.at(3 * time.Hour)}
		})
		h.eng.pass(t.Context(), h.t0)
		if got := h.rule("b1", "r1").Status.Triggers["t1"].ArmedAt; got != h.at(0) {
			t.Errorf("armed_at after the clock went back = %d, want now, %d", got, h.at(0))
		}
	})
}
