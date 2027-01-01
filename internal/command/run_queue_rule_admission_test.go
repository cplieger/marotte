package command

import (
	"errors"
	"sync/atomic"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rule"
)

// releaseCountingHost counts the reservations given back.
type releaseCountingHost struct {
	*resendHost
	released atomic.Int32
}

func (h *releaseCountingHost) ReleaseTurnReservation(Reservation) { h.released.Add(1) }

// A queued row a rule's event sent opens its turn only while that event is still due: its Bot is not paused and its
// rule is on (a Run now press excepted) and the event is still in its rule's queue. A refused row opens nothing and gives its
// reservation back.
func TestLaunchQueuedRow_AnAutomaticRowOpensOnlyWhileItsEventIsDue(t *testing.T) {
	timed := rule.QueuedEvent{EventID: "every:t1:300000", Trigger: "t1", Stage: rule.StageFired, Queued: true, MessageID: "m-1"}
	press := rule.QueuedEvent{EventID: "manual:op-1", Stage: rule.StageFired, Queued: true, MessageID: "m-1"}
	ruleCaller := func(event string) *marotte.Caller {
		return &marotte.Caller{Kind: marotte.CallerKindRule, Label: "Tidy", Rule: "r1", Event: event, Depth: 1}
	}
	cases := []struct {
		caller *marotte.Caller
		name   string
		queue  []rule.QueuedEvent
		paused bool
		off    bool
		opens  bool
		noBot  bool
	}{
		{name: "a row whose chat is no longer a Bot", noBot: true, caller: ruleCaller(timed.EventID)},
		{name: "a paused Bot's automatic row", paused: true, queue: []rule.QueuedEvent{timed}, caller: ruleCaller(timed.EventID)},
		{name: "a switched-off rule's automatic row", off: true, queue: []rule.QueuedEvent{timed}, caller: ruleCaller(timed.EventID)},
		{name: "a switched-off rule's Run now press", off: true, queue: []rule.QueuedEvent{press}, caller: ruleCaller(press.EventID), opens: true},
		{name: "a row whose event left its rule's queue", caller: ruleCaller(timed.EventID)},
		{name: "a row whose rule is gone", queue: []rule.QueuedEvent{timed}, caller: &marotte.Caller{
			Kind: marotte.CallerKindRule, Label: "Gone", Rule: "r9", Event: timed.EventID, Depth: 1,
		}},
		{name: "a paused Bot's Run now press", paused: true, queue: []rule.QueuedEvent{press}, caller: ruleCaller(press.EventID), opens: true},
		{name: "a running Bot's automatic row", queue: []rule.QueuedEvent{timed}, caller: ruleCaller(timed.EventID), opens: true},
		{name: "a person's row in a paused Bot", paused: true, opens: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := &releaseCountingHost{resendHost: newResendHost(t, newSteerBridge(), AdmissionAcquired, 0, false)}
			r := rule.Rule{
				ID:     "r1",
				Spec:   rule.Spec{Name: "Tidy", Prompt: "Check.", Enabled: !c.off, Triggers: []rule.Trigger{{ID: "t1", Kind: rule.KindEvery, Every: &rule.EveryTrigger{Minutes: 5}}}},
				Status: rule.Status{Queue: c.queue},
			}
			b := &marotte.Bot{Goal: "Watch.", StartedAt: 1, Paused: c.paused, Rules: []rule.Rule{r}}
			if c.noBot {
				b = nil
			}
			seedBot(t, h.store, "c1", "Watcher", b)
			row := marotte.QueuedPrompt{ID: "m-1", Text: "Check.", Label: "Tidy", Caller: c.caller}

			turnID, err := launchQueuedRow(t.Context(), drainRoles(h, newStubSteerQueue()), &EntryLaunch{
				Kind: marotte.RunKindRow, Row: row, Res: testReservation("c1", true),
			})

			if !c.opens {
				if turnID != "" || !errors.Is(err, ErrRuleEventWithdrawn) {
					t.Errorf("launch = %q, %v; want no turn and ErrRuleEventWithdrawn", turnID, err)
				}
				if len(h.opened) != 0 || h.released.Load() != 1 {
					t.Errorf("opened %d turns, released %d reservations; want none opened and the reservation given back", len(h.opened), h.released.Load())
				}
				return
			}
			if err != nil || turnID == "" {
				t.Fatalf("launch = %q, %v; want its turn opened", turnID, err)
			}
			h.waitInflight(t)
			if len(h.opened) != 1 || h.opened[0].Text != "Check." {
				t.Errorf("opened %+v, want the row's prompt", h.opened)
			}
		})
	}
}

// The one retry of a rule's empty turn re-checks its Bot's pause before it recreates the session: a paused Bot's
// automatic retry sends nothing, while a Run now press and a person's prompt still retry.
func TestLaunchRetry_APausedBotsAutomaticRetrySendsNothing(t *testing.T) {
	ruleCaller := func(event string) *marotte.Caller {
		return &marotte.Caller{Kind: marotte.CallerKindRule, Label: "Tidy", Rule: "r1", Event: event, Depth: 1}
	}
	cases := []struct {
		caller  *marotte.Caller
		name    string
		paused  bool
		retries bool
	}{
		{name: "a paused Bot's automatic retry", paused: true, caller: ruleCaller("every:t1:300000")},
		{name: "a paused Bot's Run now retry", paused: true, caller: ruleCaller("manual:op-1"), retries: true},
		{name: "a running Bot's automatic retry", caller: ruleCaller("every:t1:300000"), retries: true},
		{name: "a person's retry in a paused Bot", paused: true, retries: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			outcome := &recoveryOutcome{}
			bridges := &recoveryBridges{benchDeps: newBenchDeps()}
			roles := promptRolesOf(bridges)
			roles.admission = outcome
			roles.turnOutcome = outcome
			store := newChats(t)
			roles.chats = store
			seedBot(t, store, "c1", "Watcher", &marotte.Bot{Goal: "Watch.", StartedAt: 1, Paused: c.paused})

			_, err := launchRetry(t.Context(), roles, "c1", &EntryLaunch{
				Kind: marotte.RunKindRetry, Row: marotte.QueuedPrompt{ID: "m1", Text: "q", Caller: c.caller},
				Replaces: "t-0", Res: testReservation("c1", true),
			})

			if !c.retries {
				if !errors.Is(err, ErrRuleEventWithdrawn) || bridges.closed != 0 {
					t.Errorf("launch = %v after %d session refreshes; want ErrRuleEventWithdrawn and none", err, bridges.closed)
				}
				return
			}
			if errors.Is(err, ErrRuleEventWithdrawn) || bridges.closed != 1 {
				t.Errorf("launch = %v after %d session refreshes; want the retry's one refresh", err, bridges.closed)
			}
		})
	}
}
