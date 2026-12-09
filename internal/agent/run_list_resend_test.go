package agent

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// remedies are the three remedies an owed resend waits on, by the failure kind that owes it.
var remedies = []struct {
	name   string
	kind   marotte.FailureKind
	remedy resendRemedy
}{
	{name: "gateway key", kind: marotte.FailureKindGatewayKey, remedy: resendGatewayKey},
	{name: "compact", kind: marotte.FailureKindContextLimit, remedy: resendCompact},
	{name: "sign in", kind: marotte.FailureKindSignIn, remedy: resendSignIn},
}

// failedAt is when every test's failed turn closed.
var failedAt = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

func refusedFor(remedy resendRemedy) listClose {
	return listClose{resend: remedy, outcome: marotte.TurnOutcomeFailed, at: failedAt}
}

// soon is a remedy succeeding a minute after the failure.
var soon = failedAt.Add(time.Minute)

var gatewayRefused = refusedFor(resendGatewayKey)

// failedFor is a world whose user prompt m-a failed before it ran, owing remedy its resend, with m-q queued behind it
// and paused by that broken close.
func failedFor(t *testing.T, remedy resendRemedy) *tableWorld {
	t.Helper()
	w := newTableWorld()
	w.send("m-a", marotte.SendPlain, "")
	w.running("m-a")
	w.send("m-q", marotte.SendPlain, marotte.InterruptQueue)
	w.closed("m-a", refusedFor(remedy))
	if got := w.order(); got != "m-q:paused" {
		t.Fatalf("Setup: list = %q, want m-q paused", got)
	}
	return w
}

// A close owes its prompt a resend only when the turn emitted nothing, and only for a failure one of the remedies
// mends.
func TestListCloseOf_OwesAResendOnlyForAPromptThatNeverRan(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		result marotte.TurnResult
		want   resendRemedy
	}{
		{name: "gateway key", result: marotte.TurnResult{FailureKind: marotte.FailureKindGatewayKey, EmittedNothing: true}, want: resendGatewayKey},
		{name: "context limit", result: marotte.TurnResult{FailureKind: marotte.FailureKindContextLimit, EmittedNothing: true}, want: resendCompact},
		{name: "sign in", result: marotte.TurnResult{FailureKind: marotte.FailureKindSignIn, EmittedNothing: true}, want: resendSignIn},
		{name: "sign in unreachable", result: marotte.TurnResult{FailureKind: marotte.FailureKindSignInUnreachable, EmittedNothing: true}, want: resendSignIn},
		{name: "refused after output", result: marotte.TurnResult{FailureKind: marotte.FailureKindGatewayKey}},
		{name: "an API key kiro-cli refused", result: marotte.TurnResult{FailureKind: marotte.FailureKindAPIKeyRefused, EmittedNothing: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at := &activeTurn{ID: "t-1", Chat: "c1", Seq: 7}
			// Interrupted: a failed outcome would read the turn's log for a throttle, which this turn has none of.
			c := listCloseOf(at, closerPromptFailure, &closeFacts{outcome: marotte.TurnOutcomeInterrupted}, &tc.result)
			if c.resend != tc.want {
				t.Errorf("resend = %v, want %v", c.resend, tc.want)
			}
		})
	}
}

// The remedy's success puts the prompt back once, as a new prompt-only row at the head of the waiting entries, so the
// rows the failed close paused go after it and unpause on its clean close; another remedy's success releases nothing.
func TestRunList_AResendIsReleasedOnceByItsRemedy(t *testing.T) {
	t.Parallel()
	for _, r := range remedies {
		t.Run(r.name, func(t *testing.T) {
			w := failedFor(t, r.remedy)
			for _, other := range remedies {
				if other.remedy != r.remedy && w.l.releaseResend(w.facts(), "m-x", other.remedy, soon) {
					t.Fatalf("the %s remedy released a resend owed to %s", other.name, r.name)
				}
			}

			if !w.l.releaseResend(w.facts(), "m-r", r.remedy, soon) {
				t.Fatal("releaseResend = false, want the owed prompt released")
			}
			_, e := w.l.find("m-r")
			if e == nil || e.kind != marotte.RunKindRow || e.origin != marotte.RunFromRetry || e.want != marotte.RunWantPrompt ||
				e.row.ID != "m-r" || e.row.Text != "m-a" || !e.byUser() {
				t.Fatalf("released entry = %+v, want a prompt-only user row m-r carrying m-a's words", e)
			}
			if w.l.releaseResend(w.facts(), "m-r2", r.remedy, soon) {
				t.Error("a second release = true, want nothing owed")
			}
			w.advance()
			if got := w.order(); got != "m-r:starting m-q:paused" {
				t.Fatalf("list = %q, want the resend taken ahead of the paused row", got)
			}
			w.running("m-r")
			w.closed("m-r", listClose{clean: true, outcome: marotte.TurnOutcomeCompleted})
			if got := w.order(); got != "m-q:starting" {
				t.Errorf("list = %q, want m-q taken after the resend's clean close", got)
			}
		})
	}
}

// Nothing is owed for a stopped turn, an API caller's row or a door entry.
func TestRunList_AResendIsOwedOnlyForTheUsersUnstoppedRow(t *testing.T) {
	t.Parallel()
	t.Run("stopped", func(t *testing.T) {
		w := newTableWorld()
		w.send("m-a", marotte.SendPlain, "")
		w.running("m-a")
		w.l.stopHead("m-a", 1)
		w.closed("m-a", gatewayRefused)
		if w.l.owed != nil {
			t.Errorf("owed = %+v, want nothing for a stopped turn", w.l.owed)
		}
	})
	for _, origin := range []marotte.RunEntryOrigin{marotte.RunFromPrompt, marotte.RunFromNotify} {
		t.Run("caller "+string(origin), func(t *testing.T) {
			l := &runList{}
			l.insert(0, &runEntry{
				id: "m-1", kind: marotte.RunKindRow, origin: origin, state: marotte.RunRunning, turnID: "t-1",
				row: &marotte.QueuedPrompt{ID: "m-1", Text: "x", Caller: &marotte.Caller{Kind: marotte.CallerKindMarotte}},
			})
			c := gatewayRefused
			c.turnID, c.seq = "t-1", 7
			l.turnClosed(c, &orderFacts{nextSeq: 7})
			if l.owed != nil {
				t.Errorf("owed = %+v, want nothing for a caller's row", l.owed)
			}
		})
	}
}

// The debt dies on the chat's next move, whatever its remedy: a stop at or after the failed turn, a take, a rewind,
// a new send or a wire turn.
func TestRunList_AResendLapsesOnTheChatsNextMove(t *testing.T) {
	t.Parallel()
	moves := []struct {
		move func(w *tableWorld)
		name string
	}{
		{name: "a stop", move: func(w *tableWorld) { w.stopSeq = w.nextSeq }},
		{name: "a take", move: func(w *tableWorld) {
			if _, err := w.l.sendNow("m-q", "", false); err != nil {
				panic(err)
			}
			w.advance()
		}},
		{name: "a rewind", move: func(w *tableWorld) {
			w.l.takeIdle(&runEntry{id: "rv-1", kind: marotte.RunKindRevert, origin: marotte.RunFromRewind}, w.facts(), 0)
		}},
		{name: "a send", move: func(w *tableWorld) { w.send("m-n", marotte.SendPlain, "") }},
		{name: "a wire turn", move: func(w *tableWorld) { w.wireOpen("t-w", true) }},
	}
	for _, r := range remedies {
		for _, tc := range moves {
			t.Run(r.name+" after "+tc.name, func(t *testing.T) {
				w := failedFor(t, r.remedy)
				tc.move(w)
				if w.l.releaseResend(w.facts(), "m-r", r.remedy, soon) {
					t.Errorf("release after %s = true, want the debt lapsed; list %q", tc.name, w.order())
				}
				if _, e := w.l.find("m-r"); e != nil {
					t.Errorf("list = %q, want no resend", w.order())
				}
			})
		}
	}
}

// A released resend a wire turn overtakes before its take is dropped, and one whose launch fails is removed.
func TestRunList_AReleasedResendIsDroppedWhenOvertakenOrRefused(t *testing.T) {
	t.Parallel()
	t.Run("overtaken", func(t *testing.T) {
		w := failedFor(t, resendGatewayKey)
		w.kasRunning = true
		w.l.releaseResend(w.facts(), "m-r", resendGatewayKey, soon)
		w.wireOpen("t-w", true)
		if e := w.l.nextPending(w.facts()); e != nil {
			t.Errorf("nextPending = %s, want none", e.id)
		}
		if _, e := w.l.find("m-r"); e != nil {
			t.Errorf("list = %q, want the overtaken resend dropped", w.order())
		}
	})
	t.Run("refused launch", func(t *testing.T) {
		w := failedFor(t, resendCompact)
		w.l.releaseResend(w.facts(), "m-r", resendCompact, soon)
		w.advance()
		_, e := w.l.find("m-r")
		w.l.launched("m-r", e.res.Token, "", launchFailed, errors.New("no session"))
		if got := w.order(); got != "m-q:paused" {
			t.Errorf("list = %q, want the resend removed and m-q still paused", got)
		}
	})
}

// unreadCarrier is a running Unread lead m-1 that joined m-2, as its take launched them in one prompt.
func unreadCarrier() *runList {
	l := &runList{}
	l.insert(0, &runEntry{
		id: "m-1", kind: marotte.RunKindRow, origin: marotte.RunFromCarried, state: marotte.RunRunning, turnID: "t-1",
		unread: true, retry: true, row: &marotte.QueuedPrompt{ID: "m-1", Text: "first", Typed: true},
		joined: []*runEntry{{id: "m-2", row: &marotte.QueuedPrompt{ID: "m-2", Text: "second", Typed: true}}},
	})
	return l
}

func carriedBoth(row *marotte.QueuedPrompt) bool {
	return row.Text == joinSteers([]string{"first", "second"}) && row.Typed &&
		slices.Equal(row.Parts, []marotte.PromptPart{{ID: "m-1", Text: "first", Typed: true}, {ID: "m-2", Text: "second", Typed: true}})
}

// An Unread carrier's resend, owed or empty, carries every row it launched, never its lead's words alone.
func TestRunList_AnUnreadCarriersResendCarriesEveryRow(t *testing.T) {
	t.Parallel()
	t.Run("owed", func(t *testing.T) {
		l := unreadCarrier()
		c := refusedFor(resendSignIn)
		c.turnID, c.seq = "t-1", 7
		l.turnClosed(c, &orderFacts{nextSeq: 7})
		if l.owed == nil || !carriedBoth(&l.owed.row) {
			t.Errorf("owed = %+v, want both rows' words and parts", l.owed)
		}
	})
	t.Run("empty", func(t *testing.T) {
		l := unreadCarrier()
		l.turnClosed(listClose{turnID: "t-1", seq: 7, emptyRetry: true, retryID: "retry-t-1", clean: true}, &orderFacts{nextSeq: 7})
		_, e := l.find("retry-t-1")
		if e == nil || !carriedBoth(e.row) {
			t.Errorf("retry = %+v, want both rows' words and parts", e)
		}
	})
}

// A remedy succeeding more than 15 minutes after the failure sends nothing: its sender has moved on, and the failed
// turn's notice still stands.
func TestRunList_AResendOlderThanItsWindowIsDropped(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		after time.Duration
		want  bool
	}{
		{name: "inside the window", after: 15 * time.Minute, want: true},
		{name: "past the window", after: 15*time.Minute + time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := failedFor(t, resendSignIn)
			if got := w.l.releaseResend(w.facts(), "m-r", resendSignIn, failedAt.Add(tc.after)); got != tc.want {
				t.Errorf("releaseResend = %v, want %v; list %q", got, tc.want, w.order())
			}
			if w.l.owed != nil {
				t.Errorf("owed = %+v, want the debt spent either way", w.l.owed)
			}
		})
	}
}

// A released resend is a turn marotte starts on its own, so it waits on the model gate as a run-attention wake does,
// and records its start there to space the next.
func TestRunList_AReleasedResendPassesTheModelGate(t *testing.T) {
	t.Parallel()
	w := failedFor(t, resendSignIn)
	opens := failedAt.Add(10 * time.Second)
	w.gate = func(*runEntry) (bool, time.Time) { return false, opens }
	w.l.releaseResend(w.facts(), "m-r", resendSignIn, soon)
	w.advance()
	if got := w.order(); got != "m-r:pending m-q:paused" {
		t.Fatalf("list = %q, want the resend held at the gate", got)
	}
	if fx := w.l.takeEffects(); !fx.gateAt.Equal(opens) {
		t.Errorf("gateAt = %v, want the taker re-run when the gate opens at %v", fx.gateAt, opens)
	}

	var started []string
	w.gate = nil
	w.gateStart = func(e *runEntry) (bool, time.Time) { started = append(started, e.id); return true, time.Time{} }
	w.advance()
	if got := w.order(); got != "m-r:starting m-q:paused" || !slices.Equal(started, []string{"m-r"}) {
		t.Errorf("list = %q, gate starts = %v, want m-r taken with its start recorded", got, started)
	}
}

// A released resend still waiting when another entry is taken is dropped: the newer send or the rewind went first.
func TestRunList_AReleasedResendIsDroppedByAnotherTake(t *testing.T) {
	t.Parallel()
	held := func(*runEntry) (bool, time.Time) { return false, failedAt.Add(time.Hour) }
	for _, tc := range []struct {
		move func(w *tableWorld)
		name string
	}{
		{name: "a send", move: func(w *tableWorld) { w.send("m-n", marotte.SendPlain, "") }},
		{name: "a rewind", move: func(w *tableWorld) {
			w.l.takeIdle(&runEntry{id: "rv-1", kind: marotte.RunKindRevert, origin: marotte.RunFromRewind}, w.facts(), 0)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := failedFor(t, resendCompact)
			w.gate = held
			w.l.releaseResend(w.facts(), "m-r", resendCompact, soon)
			w.advance()
			tc.move(w)
			if _, e := w.l.find("m-r"); e != nil {
				t.Errorf("list = %q, want the resend dropped once %s was taken", w.order(), tc.name)
			}
		})
	}
}
