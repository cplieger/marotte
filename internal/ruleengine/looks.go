package ruleengine

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rule"
)

const (
	// looksAtOnce bounds the looks at git sites under way, over every Bot.
	looksAtOnce = 4
	// lookTimeout ends a look a site does not answer.
	lookTimeout = 2 * time.Minute

	looksFail = "a Bot's looks at a git site fail; they go on and tell later what they miss now"
	looksWork = "a Bot's looks at a git site work again"
)

// LookProblem is a trigger whose looks at its git site fail.
type LookProblem struct {
	// Since is the first of the looks that failed one after the other.
	Since         time.Time
	Rule, Trigger string
	Reason        string
}

// lookKey names one trigger of a chat's rules.
type lookKey struct{ rule, trigger string }

// siteLook is what the engine holds in memory about the looks of one trigger. Engine.mu guards it.
type siteLook struct {
	// next is when the next look is due.
	next time.Time
	// failingSince and problem are LookProblem's, zero after a look that was finished; fails counts the looks since.
	failingSince time.Time
	problem      string
	fails        int
	// found is a finished look not yet written to the record, with the note it began with.
	found   *rule.Found
	began   json.RawMessage
	armedAt int64
	running bool
	// shown says that the open pages were told of the failing looks.
	shown bool
}

// failing reports looks that fail one after the other. A single failure is often a passing one, as while the accounts
// connect after a start: it is tried again soon, and nobody is told.
func (s *siteLook) failing() bool { return s.fails > 1 }

// eachLook calls f for every armed trigger of c that watches a git site.
func eachLook(c *marotte.Chat, f func(r *rule.Rule, t *rule.Trigger, st *rule.TriggerState)) {
	for i := range c.Bot.Rules {
		r := &c.Bot.Rules[i]
		if !r.Spec.Enabled {
			continue
		}
		for j := range r.Spec.Triggers {
			t := &r.Spec.Triggers[j]
			if st, ok := r.Status.Triggers[t.ID]; ok && st.ArmedAt != 0 && t.Look() != nil {
				f(r, t, &st)
			}
		}
	}
}

// startLooks starts the looks of c's triggers that are due at now, and drops what it holds of any other trigger. A
// trigger armed again begins at once, and a look under way for its last life is not awaited.
func (e *Engine) startLooks(ctx context.Context, chatID marotte.ChatID, c *marotte.Chat, now time.Time) {
	live := map[lookKey]*siteLook{}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.deps.Look != nil && rulesArmed(c.Bot) {
		eachLook(c, func(r *rule.Rule, t *rule.Trigger, st *rule.TriggerState) {
			key := lookKey{r.ID, t.ID}
			s := e.looks[chatID][key]
			if s == nil || s.armedAt != st.ArmedAt {
				s = &siteLook{armedAt: st.ArmedAt}
			}
			live[key] = s
			if s.running || s.found != nil || s.next.After(now) {
				return
			}
			s.running, s.began = true, bytes.Clone(st.Cursor)
			spec, trigger := r.Spec, *t
			e.looking.Go(func() { e.runLook(ctx, chatID, s, &spec, &trigger) })
		})
	}
	if len(live) == 0 {
		delete(e.looks, chatID)
		return
	}
	e.looks[chatID] = live
}

func pauseOf(t *rule.Trigger) time.Duration { return time.Duration(t.Look().Minutes) * time.Minute }

// runLook makes one look and owes chatID a pass for what it brought.
func (e *Engine) runLook(ctx context.Context, chatID marotte.ChatID, s *siteLook, spec *rule.Spec, t *rule.Trigger) {
	select {
	case e.lookSlots <- struct{}{}:
		defer func() { <-e.lookSlots }()
	case <-ctx.Done():
		return
	}
	lctx, cancel := context.WithTimeout(ctx, lookTimeout)
	defer cancel()
	now := rule.Now()
	found, err := e.deps.Look(lctx, spec, t, s.began, now)
	if ctx.Err() != nil {
		return
	}
	e.mu.Lock()
	failed := s.fails
	s.running, s.next = false, now.Add(pauseOf(t))
	switch {
	case err == nil:
		s.found, s.problem, s.fails, s.failingSince = &found, "", 0, time.Time{}
	case failed == 0:
		s.problem, s.fails, s.failingSince, s.next = err.Error(), 1, now, now.Add(tick)
	default:
		s.problem, s.fails = err.Error(), failed+1
	}
	e.mu.Unlock()
	args := []any{keyChatID, chatID, keyTrigger, string(t.Kind), "trigger_id", t.ID}
	switch {
	case err != nil && failed == 1:
		e.log.Warn(looksFail, append(args, "error", err)...)
	case err == nil && failed > 1:
		e.log.Info(looksWork, args...)
	}
	e.Reindex(chatID)
}

// foundBy answers the finished looks of chatID not yet written.
func (e *Engine) foundBy(chatID marotte.ChatID) map[lookKey]siteLook {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out map[lookKey]siteLook
	for key, s := range e.looks[chatID] {
		if s.found == nil {
			continue
		}
		if out == nil {
			out = map[lookKey]siteLook{}
		}
		out[key] = *s
	}
	return out
}

// takeFound drops the finished looks a pass has written, or could not use since the trigger's note is another by now.
func (e *Engine) takeFound(chatID marotte.ChatID, done map[lookKey]siteLook) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for key, d := range done {
		if s := e.looks[chatID][key]; s != nil && s.found == d.found {
			s.found = nil
		}
	}
}

// tellLooks moves the version of chatID's rules once its looks begin to fail or work again, since an open page reads
// Status again only then.
func (e *Engine) tellLooks(ctx context.Context, chatID marotte.ChatID) error {
	news := map[*siteLook]bool{}
	e.mu.Lock()
	for _, s := range e.looks[chatID] {
		if s.shown != s.failing() {
			news[s] = s.failing()
		}
	}
	e.mu.Unlock()
	if len(news) == 0 {
		return nil
	}
	if _, err := e.write(ctx, chatID, func(*marotte.Chat) bool { return true }); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for s, failing := range news {
		s.shown = failing
	}
	return nil
}

// forgetLookTimes makes every look due, for a clock that was set back.
func (e *Engine) forgetLookTimes() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, looks := range e.looks {
		for _, s := range looks {
			s.next = time.Time{}
		}
	}
}

// nextLook is when the next look of chatID is due, zero while none is owed: one under way owes a pass itself.
func (e *Engine) nextLook(chatID marotte.ChatID) time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out time.Time
	for _, s := range e.looks[chatID] {
		if !s.running {
			out = earliest(out, s.next)
		}
	}
	return out
}

// lookProblemsLocked answers chatID's triggers whose last look failed. The caller holds mu.
func (e *Engine) lookProblemsLocked(chatID marotte.ChatID) []LookProblem {
	var out []LookProblem
	for key, s := range e.looks[chatID] {
		if s.failing() {
			out = append(out, LookProblem{Rule: key.rule, Trigger: key.trigger, Reason: s.problem, Since: s.failingSince})
		}
	}
	return out
}

func (e *Engine) looksFailing() (n int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, looks := range e.looks {
		for _, s := range looks {
			if s.failing() {
				n++
			}
		}
	}
	return n
}

// take answers what the look s brought to the trigger in state st, and moves st to its note. moved is false when it
// brought nothing new, or when the trigger was armed again or written since the look began.
func (s *siteLook) take(st *rule.TriggerState) (evs []rule.QueuedEvent, anew string, moved bool) {
	if s.armedAt != st.ArmedAt || !bytes.Equal(s.began, st.Cursor) || (s.found.Anew == "" && bytes.Equal(s.found.Note, st.Cursor)) {
		return nil, "", false
	}
	st.Cursor = s.found.Note
	return s.found.Events, s.found.Anew, true
}
