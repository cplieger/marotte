package agent

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/turnlog"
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
			c := listCloseOf(at, closerPromptFailure, &closeFacts{outcome: marotte.TurnOutcomeInterrupted}, &tc.result, func() bool { return false })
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
				if other.remedy != r.remedy && w.l.releaseResend(w.facts(), "m-x", other.remedy, soon, nil) {
					t.Fatalf("the %s remedy released a resend owed to %s", other.name, r.name)
				}
			}

			if !w.l.releaseResend(w.facts(), "m-r", r.remedy, soon, nil) {
				t.Fatal("releaseResend = false, want the owed prompt released")
			}
			_, e := w.l.find("m-r")
			if e == nil || e.kind != marotte.RunKindRow || e.origin != marotte.RunFromRetry || e.want != marotte.RunWantPrompt ||
				e.row.ID != "m-r" || e.row.Text != "m-a" || !e.byUser() {
				t.Fatalf("released entry = %+v, want a prompt-only user row m-r carrying m-a's words", e)
			}
			if w.l.releaseResend(w.facts(), "m-r2", r.remedy, soon, nil) {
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
			l.turnClosed(&c, &orderFacts{nextSeq: 7})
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
				if w.l.releaseResend(w.facts(), "m-r", r.remedy, soon, nil) {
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
		w.l.releaseResend(w.facts(), "m-r", resendGatewayKey, soon, nil)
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
		w.l.releaseResend(w.facts(), "m-r", resendCompact, soon, nil)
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
		l.turnClosed(&c, &orderFacts{nextSeq: 7})
		if l.owed == nil || !carriedBoth(&l.owed.row) {
			t.Errorf("owed = %+v, want both rows' words and parts", l.owed)
		}
	})
	t.Run("empty", func(t *testing.T) {
		l := unreadCarrier()
		l.turnClosed(&listClose{turnID: "t-1", seq: 7, emptyRetry: true, retryID: "retry-t-1", clean: true}, &orderFacts{nextSeq: 7})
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
			if got := w.l.releaseResend(w.facts(), "m-r", resendSignIn, failedAt.Add(tc.after), nil); got != tc.want {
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
	w.l.releaseResend(w.facts(), "m-r", resendSignIn, soon, nil)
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
			w.l.releaseResend(w.facts(), "m-r", resendCompact, soon, nil)
			w.advance()
			tc.move(w)
			if _, e := w.l.find("m-r"); e != nil {
				t.Errorf("list = %q, want the resend dropped once %s was taken", w.order(), tc.name)
			}
		})
	}
}

// A sign-in failure whose prompt never reached kiro-cli owes a resend that remembers the words the client handed back
// to the message box; a bound prompt and the other remedies hand nothing back.
func TestRunList_ASignInResendRemembersTheHandedBackText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		remedy  resendRemedy
		unbound bool
		want    string
	}{
		{name: "sign in, never bound", remedy: resendSignIn, unbound: true, want: "m-a"},
		{name: "sign in, bound", remedy: resendSignIn},
		{name: "gateway key, never bound", remedy: resendGatewayKey, unbound: true},
		{name: "compact, never bound", remedy: resendCompact, unbound: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newTableWorld()
			w.send("m-a", marotte.SendPlain, "")
			w.running("m-a")
			c := refusedFor(tc.remedy)
			c.unbound = tc.unbound
			w.closed("m-a", c)
			if w.l.owed == nil || w.l.owed.handedBack != tc.want {
				t.Errorf("owed = %+v, want handedBack %q", w.l.owed, tc.want)
			}
		})
	}
}

// handedBackFor is a world whose user prompt m-a failed on the sign-in before kiro-cli received it, so its words went
// back to the message box.
func handedBackFor() *tableWorld {
	w := newTableWorld()
	w.send("m-a", marotte.SendPlain, "")
	w.running("m-a")
	c := refusedFor(resendSignIn)
	c.unbound = true
	w.closed("m-a", c)
	return w
}

// A handed-back resend goes when its taker finds the words in the message box, and is dropped when it finds others,
// or finds it emptied after the client saved the words back. An empty box before that save is the send's own clear,
// so the debt waits for the save.
func TestRunList_AHandedBackResendGoesOnlyWhenTheBoxStillHoldsIt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		restored bool
		found    draftFind
		sent     bool
		owed     bool
	}{
		{name: "taken", found: draftTaken, sent: true},
		{name: "moved", found: draftMoved},
		{name: "empty before the save", found: draftEmpty, owed: true},
		{name: "emptied after the save", restored: true, found: draftEmpty},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := handedBackFor()
			if tc.restored {
				w.l.draftSaved(w.facts(), "m-x", "m-a", soon, nil)
			}
			var asked []string
			got := w.l.releaseResend(w.facts(), "m-r", resendSignIn, soon, func(text string) draftFind {
				asked = append(asked, text)
				return tc.found
			})
			if got != tc.sent || !slices.Equal(asked, []string{"m-a"}) || (w.l.owed != nil) != tc.owed {
				t.Errorf("released %v, asked %q, owed %+v; want released %v after one ask for m-a, owed %v",
					got, asked, w.l.owed, tc.sent, tc.owed)
			}
		})
	}
}

// A handed-back resend whose sign-in came back before the client saved the words back goes once that save lands, and
// is dropped when the user saved other words first; a save before the sign-in releases nothing.
func TestRunList_AHandedBackResendGoesOnTheRestoredDraftsSave(t *testing.T) {
	t.Parallel()
	empty := func(string) draftFind { return draftEmpty }
	w := handedBackFor()
	if w.l.draftSaved(w.facts(), "m-x", "m-a", soon, empty) || w.l.owed == nil {
		t.Fatalf("a save before the remedy released or dropped the debt: owed %+v, list %q", w.l.owed, w.order())
	}

	for _, tc := range []struct {
		name  string
		found draftFind
		sent  bool
	}{
		{name: "the words", found: draftTaken, sent: true},
		{name: "other words", found: draftMoved},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := handedBackFor()
			if w.l.releaseResend(w.facts(), "m-x", resendSignIn, soon, empty) || w.l.owed == nil {
				t.Fatalf("Setup: release on an empty draft = owed %+v, want the debt kept", w.l.owed)
			}
			got := w.l.draftSaved(w.facts(), "m-r", "typed", soon, func(string) draftFind { return tc.found })
			if _, e := w.l.find("m-r"); got != tc.sent || (e != nil) != tc.sent || w.l.owed != nil {
				t.Errorf("released %v, list %q, owed %+v; want released %v and nothing owed", got, w.order(), w.l.owed, tc.sent)
			}
		})
	}
}

// A handed-back resend's turn open claims its words: they stay the resend's after its turn closed, until
// resendWindow has passed or other words are saved; an emptied box or the same words keep the claim.
func TestRunList_AHandedBackResendsWordsStayClaimedPastItsTurn(t *testing.T) {
	t.Parallel()
	w := handedBackFor()
	if !w.l.releaseResend(w.facts(), "m-r", resendSignIn, soon, func(string) draftFind { return draftTaken }) {
		t.Fatal("Setup: the handed-back resend was not released")
	}
	w.advance()
	_, e := w.l.find("m-r")
	w.nextSeq++
	w.l.turnOpened(openFacts{at: soon, turnID: "t-m-r", admission: e.res.Token, seq: w.nextSeq})
	w.l.turnSent("t-m-r")
	w.closed("m-r", listClose{clean: true, outcome: marotte.TurnOutcomeCompleted})
	if _, e := w.l.find("m-r"); e != nil {
		t.Fatalf("Setup: the resend is still on the list: %q", w.order())
	}

	if !w.l.resending(" m-a ", soon) || w.l.takenDraft(soon) != "m-a" {
		t.Errorf("after its turn, resending = %v, taken %q; want m-a claimed", w.l.resending("m-a", soon), w.l.takenDraft(soon))
	}
	if w.l.resending("m-a", soon.Add(resendWindow+time.Second)) {
		t.Error("the claim outlived resendWindow")
	}
	w.l.draftWritten("")
	w.l.draftWritten("m-a")
	if !w.l.resending("m-a", soon) {
		t.Error("an emptied box or the same words ended the claim")
	}
	w.l.draftWritten("typed")
	if w.l.resending("m-a", soon) {
		t.Error("other words saved left the claim")
	}
}

// A resend released while the failed turn's close tail still holds the list is overtaken by a send made before the
// tail ends: the new message goes first and the resend is dropped.
func TestRunList_AWaitingResendIsDroppedByALaterSend(t *testing.T) {
	t.Parallel()
	w := newTableWorld()
	w.send("m-a", marotte.SendPlain, "")
	w.running("m-a")
	_, e := w.l.find("m-a")
	c := refusedFor(resendGatewayKey)
	c.turnID, c.seq = e.turnID, w.nextSeq
	token := e.res.Token
	w.l.turnClosed(&c, w.facts())
	if !w.l.releaseResend(w.facts(), "m-r", resendGatewayKey, soon, nil) {
		t.Fatal("Setup: the remedy released nothing")
	}
	w.advance()
	if got := w.order(); got != "m-a:closing m-r:pending" {
		t.Fatalf("Setup: list = %q, want the resend waiting behind the closing turn", got)
	}

	w.send("m-n", marotte.SendPlain, "")
	w.l.tailEnded("m-a", false)
	w.held = false
	w.l.reservationReleased(token)
	w.advance()
	if got := w.order(); got != "m-n:starting" {
		t.Errorf("list = %q, want only the new send, taken", got)
	}
}

// bindSink files every entry, enough for a turn's turn_bind to land.
type bindSink struct{}

func (bindSink) Append(context.Context, *marotte.Entry) error { return nil }
func (bindSink) NoteRan(context.Context, string, string, string) (*marotte.Entry, error) {
	return nil, nil
}
func (bindSink) Ran(string, string) bool                    { return false }
func (bindSink) Owner(string) (turn string, final, ok bool) { return "", false, false }

// A close is unbound until kiro-cli's turn_bind lands, and with no log at all.
func TestListCloseOf_UnboundUntilTheTurnBinds(t *testing.T) {
	t.Parallel()
	result := marotte.TurnResult{FailureKind: marotte.FailureKindSignIn, EmittedNothing: true}
	closeOf := func(at *activeTurn) *listClose {
		return listCloseOf(at, closerPromptFailure, &closeFacts{outcome: marotte.TurnOutcomeInterrupted}, &result, func() bool { return false })
	}
	if c := closeOf(&activeTurn{ID: "t-1"}); !c.unbound {
		t.Error("a turn with no log reads bound")
	}
	at := &activeTurn{ID: "t-1", Log: turnlog.Open("t-1", bindSink{})}
	if c := closeOf(at); !c.unbound {
		t.Error("a turn before its turn_bind reads bound")
	}
	if _, err := at.Log.TurnBind(t.Context(), marotte.EntryTurnBind{KASMessageID: "k-1"}); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if c := closeOf(at); c.unbound {
		t.Error("a bound turn reads unbound")
	}
}

// A turn that showed a plan before it failed ran: the reader saw it act, so its prompt is owed no resend.
func TestListCloseOf_APlanBeforeTheFailureOwesNoResend(t *testing.T) {
	t.Parallel()
	result := marotte.TurnResult{FailureKind: marotte.FailureKindGatewayKey, EmittedNothing: true}
	at := &activeTurn{ID: "t-1", Log: turnlog.Open("t-1", bindSink{})}
	if _, err := at.Log.Plan(t.Context(), marotte.EntryPlan{Entries: []marotte.PlanEntry{{Content: "read the spec"}}}); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if c := listCloseOf(at, closerPromptFailure, &closeFacts{outcome: marotte.TurnOutcomeInterrupted}, &result, func() bool { return false }); c.resend != resendNone {
		t.Errorf("resend = %v, want none after a plan", c.resend)
	}
}

// A prompt that read a file when it was sent, through an attachment or a `#` reference, is never owed: the file may
// have changed by the time the remedy succeeds.
func TestRunList_APromptReadingAFileIsNeverOwed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		row  marotte.QueuedPrompt
		name string
	}{
		{name: "an attachment", row: marotte.QueuedPrompt{ID: "m-1", Text: "look", Attachments: []marotte.Attachment{{Path: "shot.png"}}}},
		{name: "a file reference", row: marotte.QueuedPrompt{ID: "m-1", Text: "read #[[file:report.md]] please"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := &runList{}
			row := tc.row
			l.insert(0, &runEntry{
				id: "m-1", kind: marotte.RunKindRow, origin: marotte.RunFromPrompt, state: marotte.RunRunning, turnID: "t-1", row: &row,
			})
			c := gatewayRefused
			c.turnID, c.seq = "t-1", 7
			l.turnClosed(&c, &orderFacts{nextSeq: 7})
			if l.owed != nil {
				t.Errorf("owed = %+v, want nothing for a prompt with %s", l.owed, tc.name)
			}
		})
	}
}

// A resend is bound to the account signed in when its prompt failed: the remedy releases it only under that account,
// and a change of account drops it, owed or released and waiting. With none signed in it binds to none.
func TestRunList_AResendGoesOnlyUnderTheAccountItFailedUnder(t *testing.T) {
	t.Parallel()
	alice, bob := resendAccount("alice"), resendAccount("bob")
	failedUnder := func(t *testing.T) *tableWorld {
		t.Helper()
		w := newTableWorld()
		w.send("m-a", marotte.SendPlain, "")
		w.running("m-a")
		c := refusedFor(resendSignIn)
		c.account = alice
		w.closed("m-a", c)
		return w
	}
	under := func(w *tableWorld, now resendAccount) *orderFacts {
		f := w.facts()
		f.account = func() resendAccount { return now }
		return f
	}
	for _, other := range []struct {
		now  resendAccount
		name string
	}{{name: "another account", now: bob}, {name: "no account", now: ""}} {
		t.Run("released under "+other.name, func(t *testing.T) {
			w := failedUnder(t)
			if w.l.releaseResend(under(w, other.now), "m-r", resendSignIn, soon, nil) {
				t.Fatalf("release under %s = true, want dropped; list %q", other.name, w.order())
			}
			if w.l.releaseResend(under(w, alice), "m-r", resendSignIn, soon, nil) {
				t.Error("a release under alice after the drop = true, want nothing owed")
			}
		})
	}
	t.Run("failed with no account, released under the one signed in", func(t *testing.T) {
		w := newTableWorld()
		w.send("m-a", marotte.SendPlain, "")
		w.running("m-a")
		w.closed("m-a", refusedFor(resendSignIn))
		if w.l.dropForeignResends(bob) || !w.l.releaseResend(under(w, bob), "m-r", resendSignIn, soon, nil) {
			t.Error("a prompt that failed signed out was not resent under the first sign-in")
		}
	})
	t.Run("released under the same account", func(t *testing.T) {
		w := failedUnder(t)
		if !w.l.releaseResend(under(w, alice), "m-r", resendSignIn, soon, nil) {
			t.Fatal("release under alice = false, want released")
		}
	})
	t.Run("owed, then the account changes", func(t *testing.T) {
		w := failedUnder(t)
		if w.l.dropForeignResends(alice) || w.l.owed == nil {
			t.Fatal("the same account dropped the debt")
		}
		if !w.l.dropForeignResends(bob) || w.l.owed != nil {
			t.Errorf("owed after a switch to bob = %+v, want dropped", w.l.owed)
		}
	})
	t.Run("released and waiting, then the account changes", func(t *testing.T) {
		w := failedUnder(t)
		if !w.l.releaseResend(under(w, alice), "m-r", resendSignIn, soon, nil) {
			t.Fatal("Setup: release under alice = false")
		}
		if _, e := w.l.find("m-r"); e == nil || e.live() {
			t.Fatalf("Setup: list = %q, want m-r waiting", w.order())
		}
		if !w.l.dropForeignResends(bob) {
			t.Error("dropForeignResends(bob) = false, want the waiting resend dropped")
		}
		if _, e := w.l.find("m-r"); e != nil {
			t.Errorf("list = %q, want no resend after the switch", w.order())
		}
	})
}

// A resend stopped after its take but before its turn opened is gone, where another take goes back paused.
func TestRunList_AResendStoppedBeforeItsTurnOpenedIsDropped(t *testing.T) {
	t.Parallel()
	w := failedFor(t, resendGatewayKey)
	if !w.l.releaseResend(w.facts(), "m-r", resendGatewayKey, soon, nil) {
		t.Fatal("Setup: release = false")
	}
	w.advance()
	if _, e := w.l.find("m-r"); e == nil || e.state != marotte.RunStarting {
		t.Fatalf("Setup: list = %q, want m-r taken", w.order())
	}
	w.stopSeq = w.nextSeq + 1
	if plan := w.l.stopHead("m-r", 1); plan.arm != stopWithdraw {
		t.Fatalf("stop plan = %+v, want the take withdrawn", plan)
	}
	if _, e := w.l.find("m-r"); e != nil {
		t.Errorf("list = %q, want the stopped resend gone, so no Resume sends it", w.order())
	}
}

// A stop between the turn's opening and its prompt sends nothing. What a program sent comes back with the words of every
// row the prompt joined.
func TestRunList_AnUnsentJoinedPromptComesBackWhole(t *testing.T) {
	t.Parallel()
	l := unreadCarrier()
	lead := l.entries[0]
	lead.origin, lead.row.Caller = marotte.RunFromNotify, &marotte.Caller{Label: "grelot"}
	l.remove(lead)
	l.requeueUnsent(lead, 7)
	if len(l.entries) != 1 || !carriedBoth(l.entries[0].row) || l.entries[0].id == "m-1" {
		t.Fatalf("the list = %+v, want one new row with both messages", l.project())
	}

	newer := &runEntry{id: "m-9", kind: marotte.RunKindRow, origin: marotte.RunFromNotify, row: &marotte.QueuedPrompt{ID: "m-9", Text: "3 new"}}
	l.doorOnto(l.entries[0], newer, &orderFacts{}, false)
	if row := l.entries[0].row; row.Text != "3 new" || len(row.Parts) != 0 {
		t.Errorf("after the program's next notice the row = %+v, want its words alone", row)
	}
}
