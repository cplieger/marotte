package agent

import (
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// pausedBot is a list whose chat is a paused Bot.
func pausedBot() *tableWorld {
	w := newTableWorld()
	w.l.holdInjected(true, w.facts())
	return w
}

func wantBotHeld(t *testing.T, w *tableWorld, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if e := w.entry(t, id); e.state != marotte.RunHeld || !e.botHeld || e.want != marotte.RunWantPrompt {
			t.Errorf("%s = %s botHeld %v want %s, want held for the Bot as a turn of its own", id, e.state, e.botHeld, e.want)
		}
	}
}

func TestRunList_APausedBotHoldsEveryInjectedMessage(t *testing.T) {
	t.Parallel()
	w := pausedBot()
	w.door("n-g", "1 new")
	w.wake("n-w")
	w.api("m-api", marotte.RunWantEither)
	w.wantOrder(t, "while idle", "n-g:held n-w:held m-api:held")
	wantBotHeld(t, w, "n-g", "n-w", "m-api")
	w.ruleDoor("r", "ev-1")
	w.wantOrder(t, "a rule's prompt", "r:starting n-g:held n-w:held m-api:held")
	w.running("r")
	w.closed("r", listClose{outcome: marotte.TurnOutcomeCompleted, clean: true})
	w.user("m-u", marotte.RunWantPrompt)
	w.wantOrder(t, "the user's send", "m-u:starting n-g:held n-w:held m-api:held")
	if got := w.steered(); got != "" {
		t.Errorf("steered %q, want nothing", got)
	}
}

func TestRunList_APausedBotKeepsOneHeldEntryPerDoorCaller(t *testing.T) {
	t.Parallel()
	w := pausedBot()
	w.door("n-1", "1 new")
	w.doorFrom("n-ci", "build red", &marotte.Caller{Label: "ci"})
	if at, holder := w.doorHolder("n-2", "2 new"); at != doorReplaced || holder != "n-1" {
		t.Errorf("a second grelot send = %v into %q, want replaced into n-1", at, holder)
	}
	w.wantOrder(t, "after the second send", "n-1:held n-ci:held")
	if got := w.entry(t, "n-1").row.Text; got != "2 new" {
		t.Errorf("held text = %q, want the later send's", got)
	}
}

func TestRunList_PausingHoldsTheInjectedRowsAlreadyWaiting(t *testing.T) {
	t.Parallel()
	w := newTableWorld()
	w.mode = marotte.InterruptQueue
	w.head()
	w.door("n-g", "1 new")
	w.api("m-api", marotte.RunWantPrompt)
	w.user("m-u", marotte.RunWantPrompt)
	w.l.holdInjected(true, w.facts())
	wantBotHeld(t, w, "n-g", "m-api")
	if e := w.entry(t, "m-u"); e.state != marotte.RunPending || e.botHeld {
		t.Errorf("the user's row = %s botHeld %v, want pending", e.state, e.botHeld)
	}
}

func TestRunList_NothingButResumeReleasesAHeldRow(t *testing.T) {
	t.Parallel()
	w := pausedBot()
	w.head()
	w.door("n-g", "1 new")
	w.l.releaseHold(true)
	w.l.resumeQueue()
	w.closed("m-a", listClose{outcome: marotte.TurnOutcomeCompleted, clean: true})
	if _, err := w.l.sendNow("n-g", "", false); err == nil {
		t.Error("send-now of a held row was let through")
	}
	w.user("m-u", marotte.RunWantPrompt)
	wantBotHeld(t, w, "n-g")
}

func TestRunList_ResumeSendsTheHeldRowsInOrderAfterTheUsersRows(t *testing.T) {
	t.Parallel()
	w := pausedBot()
	w.mode = marotte.InterruptQueue
	w.door("n-g", "1 new")
	w.api("m-api", marotte.RunWantEither)
	w.head()
	w.user("m-u", marotte.RunWantPrompt)
	w.l.holdInjected(false, w.facts())
	w.wantOrder(t, "released", "m-a:running m-u:pending n-g:pending m-api:pending")
	for _, id := range []string{"n-g", "m-api"} {
		if e := w.entry(t, id); e.botHeld || e.want != marotte.RunWantPrompt {
			t.Errorf("%s botHeld %v want %s, want released as a turn of its own", id, e.botHeld, e.want)
		}
	}
	w.advance()
	if got := w.steered(); got != "" {
		t.Errorf("steered %q, want every released row as its own turn", got)
	}
	for _, id := range []string{"m-a", "m-u", "n-g"} {
		if id != "m-a" {
			w.running(id)
		}
		w.closed(id, listClose{outcome: marotte.TurnOutcomeCompleted, clean: true})
	}
	w.wantOrder(t, "after three turns", "m-api:starting")
}

func TestRunList_AHeldRowCanBeDiscarded(t *testing.T) {
	t.Parallel()
	w := pausedBot()
	w.door("n-g", "1 new")
	if _, err := w.l.unqueue("n-g"); err != nil {
		t.Fatalf("unqueue = %v", err)
	}
	w.wantOrder(t, "after the discard", "")
}

func TestRunList_ALoadedListHoldsForAPausedBotAndReleasesForAnActiveOne(t *testing.T) {
	t.Parallel()
	w := pausedBot()
	w.door("n-g", "1 new")
	stored := marotte.SanitizeRun(w.l.project(), false)

	paused := newTableWorld()
	paused.l.load(stored, stored, 1)
	paused.l.loadBotPause(true)
	wantBotHeld(t, paused, "n-g")
	paused.api("m-api", marotte.RunWantEither)
	wantBotHeld(t, paused, "m-api")

	active := newTableWorld()
	active.l.load(stored, stored, 1)
	active.l.loadBotPause(false)
	active.advance()
	active.wantOrder(t, "an active Bot's loaded list", "n-g:starting")
}

// A restart while Resume Bot's released rows still wait sends each of them once, in order, in the new process: they
// are no longer held, and the notify door's is not dropped as a waiting door message is.
func TestRunList_ARestartMidDrainSendsTheReleasedRowsInOrder(t *testing.T) {
	t.Parallel()
	w := pausedBot()
	w.mode = marotte.InterruptQueue
	w.door("n-g", "1 new")
	w.api("m-api", marotte.RunWantEither)
	w.head()
	w.l.holdInjected(false, w.facts())
	stored := marotte.SanitizeRun(w.l.project(), true)

	again := newTableWorld()
	again.l.load(stored, stored, 1)
	again.l.loadBotPause(false)
	again.advance()
	again.wantOrder(t, "the new process", "n-g:starting m-api:pending")
	again.running("n-g")
	again.closed("n-g", listClose{outcome: marotte.TurnOutcomeCompleted, clean: true})
	again.wantOrder(t, "after n-g's turn", "m-api:starting")
}

// A Bot paused again before its released rows went holds them again after a restart.
func TestRunList_ARePausedBotHoldsItsReleasedRowsAfterARestart(t *testing.T) {
	t.Parallel()
	w := pausedBot()
	w.door("n-g", "1 new")
	w.head()
	w.l.holdInjected(false, w.facts())
	stored := marotte.SanitizeRun(w.l.project(), true)

	again := newTableWorld()
	again.l.load(stored, stored, 1)
	again.l.loadBotPause(true)
	wantBotHeld(t, again, "n-g")
}
