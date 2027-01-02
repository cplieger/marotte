package agent

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/turnlog"
)

var contEpoch = time.Unix(1_800_000_000, 0)

// throttleClose is a close of a chat turn that failed on the account's rate limit.
var throttleClose = listClose{outcome: marotte.TurnOutcomeFailed, throttled: true, autoContinue: true}

func contWorld() *tableWorld {
	w := newTableWorld()
	w.now = contEpoch
	return w
}

// continueOf is the continue entry on the list, nil with none; a test failing on two names both.
func (w *tableWorld) continueOf(t *testing.T) *runEntry {
	t.Helper()
	var found []*runEntry
	for _, e := range w.l.entries {
		if e.origin == marotte.RunFromThrottle {
			found = append(found, e)
		}
	}
	if len(found) > 1 {
		t.Fatalf("continue entries = %d on %q, want at most one", len(found), w.order())
	}
	if len(found) == 0 {
		return nil
	}
	return found[0]
}

func (w *tableWorld) mustContinue(t *testing.T) *runEntry {
	t.Helper()
	e := w.continueOf(t)
	if e == nil {
		t.Fatalf("no continue entry on %q", w.order())
	}
	return e
}

// throttledHead runs the user's m-a and closes it on a throttle at contEpoch.
func throttledHead(t *testing.T) *tableWorld {
	t.Helper()
	w := contWorld()
	w.user("m-a", marotte.RunWantPrompt)
	w.running("m-a")
	w.closed("m-a", throttleClose)
	return w
}

// at moves the clock to d past contEpoch and lets the list take what is due.
func (w *tableWorld) at(d time.Duration) {
	w.now = contEpoch.Add(d)
	w.advance()
}

// A chat turn that fails on a throttle queues marotte's continue: KAS's own continuation words, sent by marotte,
// never steered, attempt 1 of 6 due a minute after the close, with the taker armed for then.
func TestRunList_AThrottledCloseQueuesTheContinue(t *testing.T) {
	t.Parallel()
	w := contWorld()
	w.user("m-a", marotte.RunWantPrompt)
	w.running("m-a")
	w.closed("m-a", throttleClose)
	e := w.mustContinue(t)
	if e.kind != marotte.RunKindRow || e.state != marotte.RunPending || e.want != marotte.RunWantPrompt {
		t.Errorf("continue = kind %s state %s want %s, want a pending row only ever taken as a turn", e.kind, e.state, e.want)
	}
	if e.row == nil || e.row.Text != continueText || e.row.Caller == nil || e.row.Caller.Kind != marotte.CallerKindMarotte {
		t.Fatalf("continue row = %+v, want continueText sent by marotte", e.row)
	}
	if e.row.ID != e.id {
		t.Errorf("continue row id %q, entry id %q, want one message id", e.row.ID, e.id)
	}
	want := marotte.AutoContinue{Attempt: 1, Attempts: 6, DueAt: contEpoch.Add(time.Minute).UnixMilli()}
	if e.auto == nil || *e.auto != want {
		t.Errorf("continue attempt = %+v, want %+v", e.auto, want)
	}
	if got := w.l.project()[0].AutoContinue; got == nil || *got != want {
		t.Errorf("projected attempt = %+v, want %+v", got, want)
	}
	if !w.l.fx.gateAt.Equal(contEpoch.Add(time.Minute)) {
		t.Errorf("taker armed for %v, want the attempt's due time", w.l.fx.gateAt)
	}
}

// Each attempt waits 1, 5, 10, 20, 40 then 60 minutes after the close that scheduled it, and a throttle on the sixth
// schedules none: the failed turn's notice stands.
func TestRunList_TheContinueBacksOffAndStopsAfterSixAttempts(t *testing.T) {
	t.Parallel()
	w := throttledHead(t)
	since := time.Duration(0)
	delays := []time.Duration{
		time.Minute, 5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 40 * time.Minute, time.Hour,
	}
	for attempt, delay := range delays {
		e := w.mustContinue(t)
		if e.auto.Attempt != attempt+1 {
			t.Fatalf("attempt = %d, want %d", e.auto.Attempt, attempt+1)
		}
		w.at(since + delay - time.Second)
		if e.state != marotte.RunPending {
			t.Fatalf("attempt %d: %s a second before it was due", attempt+1, e.state)
		}
		w.at(since + delay)
		if e.state != marotte.RunStarting {
			t.Fatalf("attempt %d: %s once due, want starting", attempt+1, e.state)
		}
		w.running(e.id)
		since += delay
		w.closed(e.id, throttleClose)
	}
	if e := w.continueOf(t); e != nil {
		t.Errorf("a seventh attempt was queued: %+v", e.auto)
	}
}

// A continue that ends clean ends the schedule, and the user's rows the throttled close paused wait behind the
// continue and go after its clean close.
func TestRunList_TheContinueGoesAheadOfPausedRows(t *testing.T) {
	t.Parallel()
	w := contWorld()
	w.user("m-a", marotte.RunWantPrompt)
	w.running("m-a")
	w.user("m-q", marotte.RunWantPrompt)
	w.closed("m-a", throttleClose)
	e := w.mustContinue(t)
	w.wantOrder(t, "after the throttled close", e.id+":pending m-q:paused")
	w.at(time.Minute)
	w.wantOrder(t, "once due", e.id+":starting m-q:paused")
	w.running(e.id)
	w.closed(e.id, listClose{outcome: marotte.TurnOutcomeCompleted, clean: true})
	w.wantOrder(t, "after the continue's clean close", "m-q:starting")
	if w.continueOf(t) != nil {
		t.Error("a clean close queued another continue")
	}
}

// The continue passes the model gate as a wake does: checked once due, held while the gate is shut, and started
// through it.
func TestRunList_TheContinuePassesTheModelGate(t *testing.T) {
	t.Parallel()
	w := throttledHead(t)
	e := w.mustContinue(t)
	shut := contEpoch.Add(75 * time.Second)
	var checked, started []string
	w.gate = func(x *runEntry) (bool, time.Time) {
		checked = append(checked, x.id)
		return !w.now.Before(shut), shut
	}
	w.gateStart = func(x *runEntry) (bool, time.Time) {
		started = append(started, x.id)
		return true, time.Time{}
	}
	w.at(50 * time.Second)
	if len(checked) != 0 {
		t.Errorf("the gate was asked %v before the continue was due", checked)
	}
	w.l.takeEffects()
	w.at(time.Minute)
	if e.state != marotte.RunPending || !w.l.fx.gateAt.Equal(shut) {
		t.Fatalf("due behind a shut gate: %s, taker armed for %v; want pending, armed for %v", e.state, w.l.fx.gateAt, shut)
	}
	w.at(75 * time.Second)
	if e.state != marotte.RunStarting || !slices.Contains(checked, e.id) || !slices.Contains(started, e.id) {
		t.Errorf("once the gate opened: %s, checked %v, started %v; want starting through the gate", e.state, checked, started)
	}
}

// A continue waits for a person's yes to what marotte starts by itself, and goes on after it.
func TestRunList_TheContinueWaitsForTheConfirmation(t *testing.T) {
	t.Parallel()
	w := throttledHead(t)
	e := w.mustContinue(t)
	held := true
	w.continueHeld = func() bool { return held }
	w.l.takeEffects()
	w.at(time.Minute)
	if e.state != marotte.RunPending || !w.l.fx.gateAt.Equal(contEpoch.Add(time.Minute+heldContinue)) {
		t.Fatalf("before the yes: %s, taker armed for %v; want pending and a look %v later", e.state, w.l.fx.gateAt, heldContinue)
	}
	held = false
	w.at(time.Minute + heldContinue)
	if e.state != marotte.RunStarting {
		t.Errorf("after it: %s, want starting", e.state)
	}
}

// A continue the queue across chats releases after its own backoff waits for the release, and its row shows when
// that is.
func TestRunList_TheContinueWaitsForTheQueuesRelease(t *testing.T) {
	t.Parallel()
	w := throttledHead(t)
	release := contEpoch.Add(3 * time.Minute)
	var queued []time.Time
	w.release = func(_ *runEntry, due time.Time) time.Time {
		queued = append(queued, due)
		return release
	}
	e := w.mustContinue(t)
	w.l.takeEffects()
	w.at(time.Minute)
	if e.state != marotte.RunPending || !w.l.fx.gateAt.Equal(release) {
		t.Fatalf("at its own due: %s, taker armed for %v; want pending, armed for the release %v", e.state, w.l.fx.gateAt, release)
	}
	if got := w.l.project()[0].AutoContinue; got == nil || got.DueAt != release.UnixMilli() {
		t.Errorf("row's due = %+v, want the release %d", got, release.UnixMilli())
	}
	if len(queued) == 0 || !queued[0].Equal(contEpoch.Add(time.Minute)) {
		t.Errorf("queued with own due %v, want %v", queued, contEpoch.Add(time.Minute))
	}
	w.at(3 * time.Minute)
	if e.state != marotte.RunStarting {
		t.Errorf("at the release: %s, want starting", e.state)
	}
}

// A door row listed while attempt 5 counts down its 40 minutes brings the continue forward: it goes 5 minutes after the
// row was listed, or a minute after another chat's release when that is later, and the row goes after it.
func TestRunList_AWaitingSenderBringsTheContinueForward(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		// other is when another chat's continue is due, past the row's listing; zero for none.
		other time.Duration
		want  time.Duration
	}{
		{name: "alone in the queue", want: 5 * time.Minute},
		{name: "behind another chat's release", other: 4*time.Minute + 30*time.Second, want: 5*time.Minute + 30*time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := throttledHead(t)
			g := newModelGate()
			g.now = func() time.Time { return w.now }
			w.release = func(e *runEntry, due time.Time) time.Time {
				g.queueContinue(e.id, due, nil)
				return g.release(e.id)
			}
			since := time.Duration(0)
			for _, delay := range []time.Duration{time.Minute, 5 * time.Minute, 10 * time.Minute, 20 * time.Minute} {
				e := w.mustContinue(t)
				w.at(since + delay)
				w.running(e.id)
				since += delay
				w.closed(e.id, throttleClose)
			}
			e := w.mustContinue(t)
			if e.auto.Attempt != 5 {
				t.Fatalf("Setup: attempt = %d, want 5", e.auto.Attempt)
			}
			listed := since + 10*time.Minute
			if tc.other != 0 {
				g.queueContinue("m-other", contEpoch.Add(listed+tc.other), nil)
			}
			w.now = contEpoch.Add(listed)
			w.door("x", "1 new")
			w.at(listed + tc.want - time.Second)
			w.wantOrder(t, "a second before the row brings it forward", e.id+":pending x:pending")
			if got, want := e.auto.DueAt, contEpoch.Add(listed+tc.want).UnixMilli(); got != want {
				t.Errorf("row's due = %d, want %d", got, want)
			}
			w.at(listed + tc.want)
			w.wantOrder(t, "once the row has waited", e.id+":starting x:pending")
			w.running(e.id)
			w.closed(e.id, listClose{outcome: marotte.TurnOutcomeCompleted, clean: true})
			w.wantOrder(t, "after the continue's clean close", "x:starting")
		})
	}
}

// A continue the row brought forward that throttles again leaves the row waiting behind the next attempt, which it
// brings forward 5 minutes after that attempt was scheduled, not at once.
func TestRunList_ARowCountsAgainFromTheNextAttempt(t *testing.T) {
	t.Parallel()
	w := throttledHead(t)
	e := w.mustContinue(t)
	w.at(time.Minute)
	w.running(e.id)
	w.closed(e.id, throttleClose)
	w.now = contEpoch.Add(time.Minute + 10*time.Second)
	w.door("x", "1 new")
	e = w.mustContinue(t)
	w.at(6*time.Minute + 10*time.Second)
	w.wantOrder(t, "once the row has waited", e.id+":starting x:pending")
	w.running(e.id)
	w.closed(e.id, throttleClose)
	next := w.mustContinue(t)
	w.at(11*time.Minute + 10*time.Second - time.Second)
	w.wantOrder(t, "a second before the next attempt's 5 minutes", next.id+":pending x:pending")
	w.at(11*time.Minute + 10*time.Second)
	w.wantOrder(t, "5 minutes after the next attempt was scheduled", next.id+":starting x:pending")
}

// Every way the schedule ends removes the waiting continue, and nothing brings it back.
func TestRunList_TheContinueEnds(t *testing.T) {
	t.Parallel()
	gone := func(t *testing.T, w *tableWorld) {
		t.Helper()
		if e := w.continueOf(t); e != nil {
			t.Fatalf("the continue stayed on %q", w.order())
		}
		w.at(3 * time.Hour)
		if e := w.continueOf(t); e != nil {
			t.Errorf("the continue came back on %q", w.order())
		}
	}
	t.Run("the user sends a message", func(t *testing.T) {
		w := throttledHead(t)
		w.user("m-b", marotte.RunWantPrompt)
		w.wantOrder(t, "after the send", "m-b:starting")
		gone(t, w)
	})
	t.Run("the user sends a queued row now", func(t *testing.T) {
		w := contWorld()
		w.user("m-a", marotte.RunWantPrompt)
		w.running("m-a")
		w.user("m-q", marotte.RunWantPrompt)
		w.closed("m-a", throttleClose)
		if _, err := w.l.sendNow("m-q", "", false); err != nil {
			t.Fatalf("sendNow: %v", err)
		}
		w.advance()
		w.wantOrder(t, "after the press", "m-q:starting")
		gone(t, w)
	})
	t.Run("the user discards it", func(t *testing.T) {
		w := throttledHead(t)
		if _, err := w.l.unqueue(w.mustContinue(t).id); err != nil {
			t.Fatalf("unqueue: %v", err)
		}
		gone(t, w)
	})
	t.Run("the user presses Stop", func(t *testing.T) {
		w := throttledHead(t)
		w.l.readerStop("", 9)
		gone(t, w)
	})
	t.Run("the user presses Stop while kiro-cli's own turn runs", func(t *testing.T) {
		w := throttledHead(t)
		w.wireOpen("w-1", true)
		w.l.readerStop("w-1", 9)
		w.closed("w-1", listClose{outcome: marotte.TurnOutcomeCancelled})
		gone(t, w)
	})
	t.Run("its launch fails", func(t *testing.T) {
		w := throttledHead(t)
		e := w.mustContinue(t)
		w.at(time.Minute)
		w.failLaunch(t, e.id)
		gone(t, w)
	})
	t.Run("the engine ends", func(t *testing.T) {
		w := throttledHead(t)
		if !w.l.endAutoContinue() {
			t.Error("endAutoContinue reports no change, want the waiting continue removed")
		}
		gone(t, w)
		if w.l.endAutoContinue() {
			t.Error("endAutoContinue with no continue left reports a change, want none")
		}
	})
	t.Run("the user rewinds", func(t *testing.T) {
		w := throttledHead(t)
		if a := w.l.takeIdle(&runEntry{id: "r-1", kind: marotte.RunKindRevert}, w.facts(), 1); a != idleGranted {
			t.Fatalf("takeIdle = %d, want granted", a)
		}
		gone(t, w)
	})
	t.Run("the user cancels it while it starts", func(t *testing.T) {
		w := throttledHead(t)
		e := w.mustContinue(t)
		w.at(time.Minute)
		token := e.res.Token
		res, err := w.l.unqueue(e.id)
		if err != nil || res.Token != token {
			t.Fatalf("unqueue of the starting continue = %+v, %v; want its reservation %d given back", res, err, token)
		}
		w.held = false
		w.l.reservationReleased(token)
		w.l.launched(e.id, token, "", launchWithdrawn, nil)
		gone(t, w)
	})
}

// A tangent summary taken while the continue waits keeps the schedule: it adds to the history the continue picks up.
func TestRunList_ATangentSummaryKeepsTheContinue(t *testing.T) {
	t.Parallel()
	w := throttledHead(t)
	e := w.mustContinue(t)
	summary := &runEntry{id: "s-1", kind: marotte.RunKindTurn, origin: marotte.RunFromSummary}
	if a := w.l.takeIdle(summary, w.facts(), 1); a != idleGranted {
		t.Fatalf("takeIdle = %d, want granted", a)
	}
	if w.continueOf(t) != e {
		t.Errorf("the summary ended the continue on %q", w.order())
	}
}

// A waiting continue holds every entry behind it, whoever sent it: a door row, an API caller's prompt or a wake that
// arrives while it counts down or while the model gate holds it goes only after the continue's clean close, so the
// continue's words follow the turn they continue.
func TestRunList_TheContinueHoldsWhatWaitsBehindIt(t *testing.T) {
	t.Parallel()
	senders := []struct {
		name  string
		place func(w *tableWorld)
	}{
		{"a door row", func(w *tableWorld) { w.door("x", "1 new") }},
		{"an API caller's prompt", func(w *tableWorld) { w.api("x", marotte.RunWantPrompt) }},
		{"a wake", func(w *tableWorld) { w.wake("x") }},
	}
	gates := []struct {
		name  string
		shut  func(w *tableWorld, until time.Time)
		until time.Duration
	}{
		{name: "counting down"},
		{name: "behind a shut gate", until: 75 * time.Second, shut: func(w *tableWorld, until time.Time) {
			w.gate = func(*runEntry) (bool, time.Time) { return !w.now.Before(until), until }
		}},
		{name: "behind a start the gate refuses", until: 75 * time.Second, shut: func(w *tableWorld, until time.Time) {
			w.gateStart = func(*runEntry) (bool, time.Time) { return !w.now.Before(until), until }
		}},
	}
	for _, s := range senders {
		for _, g := range gates {
			t.Run(s.name+" "+g.name, func(t *testing.T) {
				t.Parallel()
				w := throttledHead(t)
				e := w.mustContinue(t)
				due := time.Minute
				if g.shut != nil {
					g.shut(w, contEpoch.Add(g.until))
					due = g.until
				}
				w.now = contEpoch.Add(5 * time.Second)
				s.place(w)
				w.at(due - time.Second)
				w.wantOrder(t, "while the continue waits", e.id+":pending x:pending")
				w.at(due)
				w.wantOrder(t, "once the continue goes", e.id+":starting x:pending")
				w.running(e.id)
				w.closed(e.id, listClose{outcome: marotte.TurnOutcomeCompleted, clean: true})
				w.wantOrder(t, "after the continue's clean close", "x:starting")
			})
		}
	}
}

// The user's steer kiro-cli hands back unread at the throttled close is the user's own next prompt: it ends the
// schedule, whether it comes back before the close or after it, and goes at once.
func TestRunList_AnUnreadUserSteerEndsTheSchedule(t *testing.T) {
	t.Parallel()
	steering := func(t *testing.T) *tableWorld {
		t.Helper()
		w := contWorld()
		w.head()
		w.user("u", marotte.RunWantEither)
		w.queued("u")
		w.wantOrder(t, "the user's steer in kiro-cli", "m-a:running u:in_kas")
		return w
	}
	t.Run("returned before the close", func(t *testing.T) {
		w := steering(t)
		w.l.turnEnded([]string{"u"})
		w.closed("m-a", throttleClose)
		w.wantOrder(t, "after the throttled close", "u:starting")
	})
	t.Run("returned after the close", func(t *testing.T) {
		w := steering(t)
		w.closed("m-a", throttleClose)
		w.l.turnEnded([]string{"u"})
		w.advance()
		w.wantOrder(t, "after the turn end", "u:starting")
	})
}

// A user's message sent while the continue runs ends the schedule: the continue's own throttled close queues no next
// attempt.
func TestRunList_AUserSendDuringTheContinueEndsTheSchedule(t *testing.T) {
	t.Parallel()
	w := throttledHead(t)
	e := w.mustContinue(t)
	w.at(time.Minute)
	w.running(e.id)
	w.user("m-b", marotte.RunWantPrompt)
	w.closed(e.id, throttleClose)
	if c := w.continueOf(t); c != nil {
		t.Errorf("the continue's close queued attempt %d after the user's send", c.auto.Attempt)
	}
}

// A chat close, a reopen and a process restart all drop the waiting continue: the next life starts with none.
func TestRunList_ALifeEndDropsTheContinue(t *testing.T) {
	t.Parallel()
	t.Run("restart", func(t *testing.T) {
		w := throttledHead(t)
		if next, _ := w.restart(); next != "" {
			t.Errorf("a restart keeps %q, want nothing", next)
		}
	})
	t.Run("reopen", func(t *testing.T) {
		w := throttledHead(t)
		w.reopen()
		if e := w.continueOf(t); e != nil {
			t.Errorf("the reopened chat lists the continue on %q", w.order())
		}
	})
	t.Run("close", func(t *testing.T) {
		w := throttledHead(t)
		if next, _ := w.closeChat(); next != "" {
			t.Errorf("a close keeps %q, want nothing", next)
		}
	})
}

// No continue: a close not marked for one (a Bot turn, a run's chat session), a stopped turn, a wake's own turn,
// whose ledger re-delivers it, and a queue the reader's stop holds.
func TestRunList_NoContinueWhereItDoesNotBelong(t *testing.T) {
	t.Parallel()
	none := func(t *testing.T, w *tableWorld) {
		t.Helper()
		if e := w.continueOf(t); e != nil {
			t.Errorf("a continue was queued on %q", w.order())
		}
	}
	t.Run("a close not marked for a continue", func(t *testing.T) {
		w := contWorld()
		w.user("m-a", marotte.RunWantPrompt)
		w.running("m-a")
		w.closed("m-a", listClose{outcome: marotte.TurnOutcomeFailed, throttled: true})
		none(t, w)
	})
	t.Run("a stopped turn", func(t *testing.T) {
		w := contWorld()
		w.user("m-a", marotte.RunWantPrompt)
		w.running("m-a")
		w.l.readerStop("m-a", 9)
		w.closed("m-a", throttleClose)
		none(t, w)
	})
	t.Run("a wake's turn", func(t *testing.T) {
		w := contWorld()
		w.wake("d")
		w.running("d")
		w.closed("d", throttleClose)
		none(t, w)
	})
	t.Run("a queue the reader's stop holds", func(t *testing.T) {
		w := contWorld()
		w.user("m-a", marotte.RunWantPrompt)
		w.running("m-a")
		w.user("m-q", marotte.RunWantPrompt)
		w.l.readerStop("m-a", 9)
		w.closed("m-a", listClose{outcome: marotte.TurnOutcomeCancelled})
		w.wireOpen("w-1", true)
		w.closed("w-1", throttleClose)
		none(t, w)
	})
}

// Another turn failing on a throttle while the continue waits (kiro-cli's own) keeps the one continue and its
// attempt: the broken close neither pauses it nor moves it behind the user's rows.
func TestRunList_ALaterThrottleKeepsTheOneContinue(t *testing.T) {
	t.Parallel()
	w := contWorld()
	w.user("m-a", marotte.RunWantPrompt)
	w.running("m-a")
	w.user("m-q", marotte.RunWantPrompt)
	w.closed("m-a", throttleClose)
	e := w.mustContinue(t)
	w.wireOpen("w-1", true)
	w.closed("w-1", throttleClose)
	if got := w.mustContinue(t); got != e || got.auto.Attempt != 1 || got.state != marotte.RunPending {
		t.Errorf("continue after kiro-cli's throttle = %+v in %s, want the same attempt 1 pending", got.auto, got.state)
	}
	w.wantOrder(t, "after kiro-cli's close", e.id+":pending m-q:paused")
	// A turn end moves the waiting door entries behind the user's; the continue is not one of them.
	w.l.turnEnded(nil)
	w.wantOrder(t, "after a turn end's reordering", e.id+":pending m-q:paused")
}

// The composer's verb ignores a waiting continue, which the send ends: a plain send on an otherwise idle chat is a
// prompt, and a message queued now goes next.
func TestRunView_AWaitingContinueIsNotQueuedAhead(t *testing.T) {
	t.Parallel()
	w := throttledHead(t)
	entries := w.l.project()
	if got := marotte.VerbFor(entries, "", marotte.SendPlain); got != marotte.SendPrompt {
		t.Errorf("VerbFor = %s, want prompt", got)
	}
	if v := marotte.RunViewOf(entries, 1); v.NextWait.After != "next" {
		t.Errorf("next_wait = %+v, want next", v.NextWait)
	}
}

// listCloseOf marks a close for a continue only when the turn failed on a throttle class and it is a chat turn a
// person started: not a Bot turn (startsUnattended) and not a run's chat session.
func TestListCloseOf_MarksTheThrottledChatTurnForAContinue(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		errorType string
		retry     string
		outcome   marotte.TurnOutcome
		automatic bool
		want      bool
	}{
		{name: "the account's request rate", errorType: "ClientThrottleError", outcome: marotte.TurnOutcomeFailed, want: true},
		{name: "the service's throttle", errorType: "ServiceThrottleError", outcome: marotte.TurnOutcomeFailed, want: true},
		{name: "the model's capacity", errorType: "ModelThrottleError", outcome: marotte.TurnOutcomeFailed, want: true},
		{name: "a throttling retry class", errorType: "lEe", retry: "THROTTLING", outcome: marotte.TurnOutcomeFailed, want: true},
		{name: "a network error", errorType: "ClientNetworkError", outcome: marotte.TurnOutcomeFailed},
		{name: "a throttle on a turn that did not fail", errorType: "ClientThrottleError", outcome: marotte.TurnOutcomeInterrupted},
		{name: "a Bot turn", errorType: "ClientThrottleError", outcome: marotte.TurnOutcomeFailed, automatic: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			log := turnlog.Open("t-1", nil)
			log.SetEngineError(marotte.EngineError{ErrorType: tc.errorType, RetryErrorType: tc.retry})
			at := &activeTurn{ID: "t-1", Chat: "c1", Log: log, automatic: tc.automatic}
			c := listCloseOf(at, closerWireEnd, &closeFacts{outcome: tc.outcome}, &marotte.TurnResult{Stop: marotte.StopReasonError}, func() bool { return true })
			if c.autoContinue != tc.want {
				t.Errorf("autoContinue = %v, want %v", c.autoContinue, tc.want)
			}
		})
	}
}

// Through the runtime: a chat turn closing on a throttle lists the continue in the chat's run view, a Bot turn's does
// not, and the engine's end drops it.
func TestThrottledChatTurn_QueuesTheContinueUntilTheEngineEnds(t *testing.T) {
	t.Parallel()
	throttle := func(t *testing.T, h *Runtime, from *marotte.Caller) {
		t.Helper()
		id, log := h.stagePromptTurnFrom(t, "c1", from, nil)
		h.coord.WireTurnStart(t.Context(), "c1", translate.TurnStartFrame{Tag: id})
		log.SetEngineError(marotte.EngineError{Message: "You're sending requests faster than your rate limit allows.", ErrorType: "ClientThrottleError"})
		h.coord.WireTurnEnd(t.Context(), "c1", marotte.StopReasonError)
	}
	listed := func(h *Runtime) []string {
		var ids []string
		for _, e := range h.coord.RunView(context.Background(), "c1").Entries {
			if e.Origin == marotte.RunFromThrottle && e.AutoContinue != nil && e.AutoContinue.Attempt == 1 {
				ids = append(ids, e.ID)
			}
		}
		return ids
	}
	continues := func(h *Runtime) int { return len(listed(h)) }
	t.Run("a person's turn", func(t *testing.T) {
		h, _, _ := newTestHub(t)
		throttle(t, h, nil)
		ids := listed(h)
		if len(ids) != 1 {
			t.Fatalf("continues listed = %d, want 1", len(ids))
		}
		if h.coord.turns.gate.release(ids[0]).IsZero() {
			t.Error("the continue is not in the queue across chats")
		}
		h.coord.closeTurnOnBridgeDeath(t.Context(), "c1", marotte.TurnOutcomeInterrupted)
		if n := continues(h); n != 0 {
			t.Errorf("continues listed after the engine ended = %d, want 0", n)
		}
		if at := h.coord.turns.gate.release(ids[0]); !at.IsZero() {
			t.Errorf("the ended continue stays in the queue across chats, released at %v", at)
		}
	})
	t.Run("the switch is off", func(t *testing.T) {
		set := testsupport.Settings(t, `{}`)
		writeSetting(t, set, "rate_limit_retry_enabled", false)
		h, _, _ := newTestHub(t, WithSettings(set))
		throttle(t, h, nil)
		if n := continues(h); n != 0 {
			t.Errorf("continues listed = %d, want 0", n)
		}
	})
	t.Run("the switch is turned off while it waits", func(t *testing.T) {
		set := testsupport.Settings(t, `{}`)
		h, _, _ := newTestHub(t, WithSettings(set))
		throttle(t, h, nil)
		ids := listed(h)
		if len(ids) != 1 {
			t.Fatalf("continues listed = %d, want 1", len(ids))
		}
		if err := wakeWith(t, h, "c1", grelotWake); err != nil {
			t.Fatalf("Setup: wake = %v, want accepted", err)
		}
		if waiting, _ := grelotRows(h, "c1"); len(waiting) != 1 {
			t.Fatalf("Setup: door rows waiting behind the continue = %v, want 1", waiting)
		}
		// Once kiro-cli admits a take and the close's tail ran, only the continue holds the door row.
		waitFor(t, func() bool {
			lc, _ := h.coord.turns.lookup("c1")
			lc.mu.Lock()
			defer lc.mu.Unlock()
			return lc.kas.may().admit
		})
		joinInflight(h)
		writeSetting(t, set, "rate_limit_retry_enabled", false)
		h.ReconcileSessionSettings(t.Context())
		if n := continues(h); n != 0 {
			t.Errorf("continues listed after the switch went off = %d, want 0", n)
		}
		if at := h.coord.turns.gate.release(ids[0]); !at.IsZero() {
			t.Errorf("the ended continue stays in the queue across chats, released at %v", at)
		}
		if waiting, _ := grelotRows(h, "c1"); len(waiting) != 0 {
			t.Errorf("door rows still waiting after the switch went off = %v, want the row taken", waiting)
		}
	})
	t.Run("the switch is turned off while a messaging push hangs", func(t *testing.T) {
		set := testsupport.Settings(t, `{}`)
		h, _, _ := newTestHub(t, WithSettings(set))
		throttle(t, h, nil)
		sb, err := h.coord.openReleased(t.Context(), "c1", "")
		if err != nil {
			t.Fatalf("Setup: open c1: %v", err)
		}
		br := fakeOf(sb)
		if n := continues(h); n != 1 {
			t.Fatalf("continues listed = %d, want 1", n)
		}
		waitFor(t, func() bool {
			lc, _ := h.coord.turns.lookup("c1")
			lc.mu.Lock()
			defer lc.mu.Unlock()
			return lc.kas.may().admit
		})
		br.mu.Lock()
		br.messagingHang = true
		before := len(br.messagingEnsures)
		br.mu.Unlock()
		writeSetting(t, set, "rate_limit_retry_enabled", false)
		h.reconcileSessionSettings(t.Context(), "session settings", time.Now().Add(100*time.Millisecond))
		br.mu.Lock()
		br.messagingHang = false
		br.mu.Unlock()
		if asks := br.messagingAsks(); len(asks) == before {
			t.Fatal("Setup: the reconcile pushed no messaging value, so nothing spent its deadline")
		}
		if n := continues(h); n != 0 {
			t.Errorf("continues listed after the switch went off = %d, want 0", n)
		}
	})
	t.Run("a Bot rule's turn", func(t *testing.T) {
		h, _, _ := newTestHub(t)
		throttle(t, h, &marotte.Caller{Kind: marotte.CallerKindRule, Label: "nightly"})
		if n := continues(h); n != 0 {
			t.Errorf("continues listed = %d, want 0", n)
		}
	})
}

// The chat queues its continue across chats at the due the list computed, which a waiting row can bring before the
// continue's own backoff's end.
func TestQueueContinueLocked_QueuesAtTheListsDue(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	h.stagePromptTurn(t, "c1")
	lc, _ := h.coord.turns.lookup("c1")
	own, due := contEpoch.Add(40*time.Minute), contEpoch.Add(5*time.Minute)
	lc.mu.Lock()
	got := lc.queueContinueLocked(&runEntry{id: "m-cont", autoDue: own}, due)
	lc.mu.Unlock()
	if !got.Equal(due) || !h.coord.turns.gate.release("m-cont").Equal(due) {
		t.Errorf("release = %v, gate's = %v, want the list's due %v", got, h.coord.turns.gate.release("m-cont"), due)
	}
}

// Through the runtime, two chats throttled together: the second's row shows the queue's release a minute after the
// first's, and cancelling the first's continue moves the second's row to its own backoff's end.
func TestThrottledChatTurns_ACancelledContinueMovesTheNextChatsRelease(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	h.bridge.mgr.orInsertNow("c2")
	throttle := func(chatID marotte.ChatID) {
		id, log := h.stagePromptTurnFrom(t, chatID, nil, nil)
		h.coord.WireTurnStart(t.Context(), chatID, translate.TurnStartFrame{Tag: id})
		log.SetEngineError(marotte.EngineError{Message: "You're sending requests faster than your rate limit allows.", ErrorType: "ClientThrottleError"})
		h.coord.WireTurnEnd(t.Context(), chatID, marotte.StopReasonError)
	}
	continueIn := func(chatID marotte.ChatID) marotte.RunEntryView {
		for _, e := range h.coord.RunView(context.Background(), chatID).Entries {
			if e.Origin == marotte.RunFromThrottle && e.AutoContinue != nil {
				return e
			}
		}
		t.Fatalf("no continue listed in %s", chatID)
		return marotte.RunEntryView{}
	}
	throttle("c1")
	throttle("c2")
	// Once both closes' tails ran, only the queue's wake runs c2's taker again.
	joinInflight(h)
	first, second := continueIn("c1"), continueIn("c2")
	spaced := first.AutoContinue.DueAt + continueSpacing.Milliseconds()
	if second.AutoContinue.DueAt != spaced {
		t.Fatalf("c2's row due_at = %d, want c1's release plus a minute, %d", second.AutoContinue.DueAt, spaced)
	}
	if err := h.coord.Unqueue(t.Context(), "c1", first.ID); err != nil {
		t.Fatalf("Unqueue(c1's continue) = %v, want nil", err)
	}
	waitFor(t, func() bool { return continueIn("c2").AutoContinue.DueAt < spaced })
	if due := continueIn("c2").AutoContinue.DueAt; due < first.AutoContinue.DueAt {
		t.Errorf("c2's row due_at = %d, before its own backoff could end (c1's, %d)", due, first.AutoContinue.DueAt)
	}
}
