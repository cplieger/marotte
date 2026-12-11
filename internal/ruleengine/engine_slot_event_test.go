package ruleengine

import (
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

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
		h.scan()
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
				h.scan()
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
