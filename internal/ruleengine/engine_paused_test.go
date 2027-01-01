package ruleengine

import (
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rule"
)

// setPaused writes chatID's Paused as bot_set_paused does and reindexes it; a resume arms every trigger afresh at
// now. The waiting events a pause drops are each test's to seed.
func (h *harness) setPaused(chatID marotte.ChatID, paused bool) {
	h.t.Helper()
	h.mutate(chatID, func(c *marotte.Chat) {
		c.Bot.Paused = paused
		if paused {
			return
		}
		for i := range c.Bot.Rules {
			st := &c.Bot.Rules[i].Status
			for id, ts := range st.Triggers {
				st.Triggers[id] = rule.TriggerState{ArmedAt: max(time.Now().UnixMilli(), ts.ArmedAt+1)}
			}
		}
	})
	h.eng.Reindex(chatID)
	synctest.Wait()
}

// wantDropped fails unless rule r1 of b1 holds nothing, sent nothing and dropped n.
func (h *harness) wantDropped(label string, n int) {
	h.t.Helper()
	r := h.rule("b1", "r1")
	if len(r.Status.Queue) != 0 || len(r.Status.Sent) != 0 || r.Status.Dropped != n || r.Status.LastFailure != nil {
		h.t.Errorf("%s: queue %v sent %v dropped %d failure %+v, want nothing queued or sent, %d dropped and no failure",
			label, eventIDs(r.Status.Queue), r.Status.Sent, r.Status.Dropped, r.Status.LastFailure, n)
	}
	if rows := h.runRows("b1"); len(rows) != 0 {
		h.t.Errorf("%s: run rows %+v, want none left", label, rows)
	}
}

// A pause takes back an automatic prompt still waiting on the run list and drops its event: no turn starts from it.
func TestEngine_APauseTakesBackAQueuedAutomaticPrompt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		seedQueued(h)
		h.setPaused("b1", true)
		if got := h.notes.unqueuedRows(); !slices.Equal(got, []string{"m-1"}) {
			t.Errorf("unqueued %v, want the queued row m-1 taken back", got)
		}
		h.wantDropped("after the pause", 1)
		h.advance(time.Hour)
		h.wantSent("an hour into the pause", 1)
	})
}

// Switching a rule off takes its queued automatic prompt back, as a pause of its Bot does.
func TestEngine_ASwitchedOffRuleTakesBackItsQueuedPrompt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		seedQueued(h)
		h.mutate("b1", func(c *marotte.Chat) { c.Bot.Rules[0].Spec.Enabled = false })
		h.eng.Reindex("b1")
		synctest.Wait()
		if got := h.notes.unqueuedRows(); !slices.Equal(got, []string{"m-1"}) {
			t.Errorf("unqueued %v, want the queued row m-1 taken back", got)
		}
		h.wantDropped("after the rule was switched off", 1)
		h.advance(time.Hour)
		h.wantSent("an hour later", 1)
	})
}

// A Run now press a paused Bot still delivers keeps its row: the pause takes nothing back, and its turn counts it.
func TestEngine_APauseKeepsAQueuedRunNowPress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.seedBot("b1", weekly(h))
		h.notes.place = queuedOnce
		h.start()
		if ans := h.runNow("op-1"); ans.Outcome != command.RunNowFired {
			t.Fatalf("the press answered %+v, want fired", ans)
		}
		h.wantSent("the press", 1)
		h.setPaused("b1", true)
		if got := h.notes.unqueuedRows(); len(got) != 0 {
			t.Errorf("unqueued %v, want the press's row kept", got)
		}
		if rows := h.runRows("b1"); len(rows) != 1 {
			t.Fatalf("run rows %+v, want the press's row", rows)
		}
		h.takeQueuedRow("b1", true)
		r := h.rule("b1", "r1")
		if len(r.Status.Queue) != 0 || len(r.Status.Sent) != 1 || r.Status.Dropped != 0 {
			t.Errorf("queue %v sent %v dropped %d, want the press delivered and counted", eventIDs(r.Status.Queue), r.Status.Sent, r.Status.Dropped)
		}
	})
}

// The boot's settle of a paused Bot drops the held automatic prompt the last process left, never sends it again.
func TestEngine_TheBootDropsAPausedBotsHeldAutomaticPrompt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		seedQueued(h)
		h.restart(func() { h.mutate("b1", func(c *marotte.Chat) { c.Bot.Paused = true }) })
		if got := h.notes.unqueuedRows(); !slices.Equal(got, []string{"m-1"}) {
			t.Errorf("unqueued %v, want the held row m-1 taken back", got)
		}
		h.wantSent("the boot pass", 0)
		h.wantDropped("after the boot", 1)
		h.advance(time.Hour)
		h.wantSent("an hour on", 0)
	})
}

// An automatic prompt whose turn failed to open while the Bot was paused is dropped, never relaunched.
func TestEngine_APausedBotsFailedLaunchIsDropped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.seedBot("b1", armedRule("r1", specOf("Tidy", nil, everyT("t1", 5, "")), h.at(0)))
		h.notes.place = launchFailsFirst
		var paused atomic.Bool
		h.notes.after = func() {
			if paused.CompareAndSwap(false, true) {
				h.mutate("b1", func(c *marotte.Chat) { c.Bot.Paused = true })
				h.eng.Reindex("b1")
			}
		}
		h.start()
		h.advance(5*time.Minute + 30*time.Second)
		h.wantSent("the failed launch", 1)
		if got := h.notes.unqueuedRows(); !slices.Equal(got, []string{"m-1"}) {
			t.Errorf("unqueued %v, want the failed row m-1 taken back", got)
		}
		h.wantDropped("after the failed launch", 1)
		h.advance(time.Hour)
		h.wantSent("an hour on", 1)
	})
}

// A paused Bot is sent no automatic event, one waiting from before the pause included, and a resume delivers its
// next slot.
func TestEngine_APausedBotIsSentNoAutomaticEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.seedBot("b1", armedRule("r1", specOf("Tidy", nil, everyT("t1", 5, "")), h.at(0)))
		h.turns.setLive("b1", true)
		h.start()
		h.advance(5 * time.Minute)
		if q := h.rule("b1", "r1").Status.Queue; len(q) != 1 || q[0].Queued {
			t.Fatalf("queue %v, want the 5 min event waiting on the busy Bot", eventIDs(q))
		}
		h.setPaused("b1", true)
		h.endTurn("b1")
		h.advance(time.Minute)
		h.wantSent("a minute into the pause", 0)
		h.wantDropped("in the pause", 1)

		h.setPaused("b1", false)
		h.advance(5 * time.Minute)
		h.wantSent("5 min after the resume", 1)
	})
}

// A pause while an automatic prompt's turn runs leaves its row alone and counts the prompt sent.
func TestEngine_APauseCountsAnAutomaticPromptWhoseTurnRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		seedQueued(h)
		h.mutate("b1", func(c *marotte.Chat) {
			i := slices.IndexFunc(c.Run, func(e marotte.RunEntry) bool { return e.Origin == marotte.RunFromNotify })
			c.Run[i].Turn, c.Run[i].State = "turn-1", marotte.RunRunning
		})
		h.setPaused("b1", true)
		if got := h.notes.unqueuedRows(); len(got) != 0 {
			t.Errorf("unqueued %v, want the running row kept", got)
		}
		r := h.rule("b1", "r1")
		if len(r.Status.Queue) != 0 || len(r.Status.Sent) != 1 || r.Status.Dropped != 0 {
			t.Errorf("queue %v sent %v dropped %d, want the prompt counted sent", eventIDs(r.Status.Queue), r.Status.Sent, r.Status.Dropped)
		}
	})
}

// A pause after an automatic prompt's turn opened unheard (its row gone, the turn in the log) counts it sent from
// the log, never drops it.
func TestEngine_APauseReadsTheLogForAPromptWhoseTurnOpened(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		seedQueued(h)
		h.takeQueuedRow("b1", false)
		h.setPaused("b1", true)
		r := h.rule("b1", "r1")
		if len(r.Status.Queue) != 0 || len(r.Status.Sent) != 1 || r.Status.Dropped != 0 {
			t.Errorf("queue %v sent %v dropped %d, want the logged prompt counted sent", eventIDs(r.Status.Queue), r.Status.Sent, r.Status.Dropped)
		}
	})
}
