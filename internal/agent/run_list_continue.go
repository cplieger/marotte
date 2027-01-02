package agent

import (
	"slices"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rule"
)

// autoContinueDelays is how long attempt n of the continue waits after the throttled close that scheduled it, at
// index n-1; a throttled close of the last attempt schedules none.
var autoContinueDelays = [...]time.Duration{
	time.Minute, 5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 40 * time.Minute, time.Hour,
}

// heldContinue is how soon a continue looks again whether a person has said yes.
const heldContinue = 10 * time.Second

// autoContinue reports marotte's continue of a chat turn that failed on a model throttle.
func (e *runEntry) autoContinue() bool { return e.origin == marotte.RunFromThrottle }

// gated reports an entry whose take passes the model gate: a turn marotte starts on its own, a run-attention wake,
// a rule's prompt (a Run now press is the person's), a continue or a released resend.
func (e *runEntry) gated() bool {
	return e.attention() || e.ruleTurn() || e.autoContinue() || e.resend()
}

// ruleTurn reports a rule's prompt that a trigger fired, not a Run now press.
func (e *runEntry) ruleTurn() bool {
	return e.row != nil && e.row.FromRule() && !rule.IsManualEvent(e.row.Caller.Event)
}

// gateCheck is the model gate's answer for a gated entry, which holds a continue until the queue across chats
// releases it, the release shown on its row.
func (l *runList) gateCheck(e *runEntry, f *orderFacts) (bool, time.Time) {
	if e.auto != nil {
		if due := l.queueContinue(e, f); f.now.Before(due) {
			return false, due
		}
		if f.continueHeld != nil && f.continueHeld() {
			return false, f.now.Add(heldContinue)
		}
	}
	if f.gate == nil {
		return true, time.Time{}
	}
	return f.gate(e)
}

// queueContinue puts continue e in the queue across chats and answers its release, which its row shows.
func (l *runList) queueContinue(e *runEntry, f *orderFacts) time.Time {
	due := l.continueDue(e)
	if f.queueContinue != nil {
		due = later(due, f.queueContinue(e, due))
	}
	if ms := due.UnixMilli(); ms != e.auto.DueAt {
		a := *e.auto
		a.DueAt = ms
		e.auto = &a
		l.touch()
	}
	return due
}

// continueDue is when continue e may go in this chat: its own backoff's end, or modelGateCap after another sender's
// entry began waiting behind it, which the continue holds (pickPastGate) and the longer backoffs would hold for up to
// an hour.
func (l *runList) continueDue(e *runEntry) time.Time {
	due := e.autoDue
	scheduled := e.autoDue.Add(-autoContinueDelays[e.auto.Attempt-1])
	for _, x := range l.entries[l.liveLen():] {
		if x.state == marotte.RunPending && !x.byUser() && !x.autoContinue() {
			due = earlier(due, later(x.listedAt, scheduled).Add(modelGateCap))
		}
	}
	return due
}

// scheduleContinue queues the next attempt after head's close c, when c is marked for one (listCloseOf) and head is
// no wake, whose ledger re-delivers it. One continue waits at a time, at the front of the pending entries: the user's
// rows the broken close paused go after its clean close. A queue the reader's stop holds gets none, nor does a list
// where a row of the user's still waits pending, a steer kiro-cli handed back (returned) or send-now's lead: that row
// is the user's own next prompt.
func (l *runList) scheduleContinue(head *runEntry, c *listClose, f *orderFacts) {
	attempt := 1
	if head.auto != nil {
		attempt = head.auto.Attempt + 1
	}
	if !c.autoContinue || head.autoEnded || head.attention() || attempt > len(autoContinueDelays) || l.held() ||
		slices.ContainsFunc(l.entries[l.liveLen():], (*runEntry).blocksContinue) {
		return
	}
	id := "m-" + newMessageID()
	caller := *healCaller
	due := f.now.Add(autoContinueDelays[attempt-1])
	e := &runEntry{
		id: id, kind: marotte.RunKindRow, origin: marotte.RunFromThrottle, state: marotte.RunPending,
		want: marotte.RunWantPrompt, row: &marotte.QueuedPrompt{ID: id, Text: continueText, Caller: &caller},
		auto:    &marotte.AutoContinue{Attempt: attempt, Attempts: len(autoContinueDelays), DueAt: due.UnixMilli()},
		autoDue: due,
	}
	l.insert(l.liveLen(), e)
	l.queueContinue(e, f)
}

// blocksContinue reports a waiting entry no continue is scheduled beside: another continue, or a pending row of the
// user's.
func (e *runEntry) blocksContinue() bool {
	if e.autoContinue() {
		return true
	}
	return e.state == marotte.RunPending && e.kind == marotte.RunKindRow && e.row != nil && e.byUser()
}

// endAutoContinue ends the chat's continue schedule: a waiting continue goes, and a live one's close schedules no
// next attempt. It reports whether that changed the list.
func (l *runList) endAutoContinue() bool {
	ended := false
	for _, e := range slices.Clone(l.entries) {
		switch {
		case !e.autoContinue():
		case e.live():
			ended = ended || !e.autoEnded
			e.autoEnded = true
		default:
			l.remove(e)
			ended = true
		}
	}
	return ended
}
