package rule

import (
	"slices"
	"strings"
	"time"
)

// clockSlack is how far ahead of now a saved time may lie; one further ahead was saved before the clock was set back,
// and counting from it would keep a rule silent until the clock has caught up.
const clockSlack = time.Minute

func ahead(ms int64, now time.Time) bool { return ms > now.Add(clockSlack).UnixMilli() }

// TurnEnd is a Bot's last turn end for its idle triggers, zero for one saved before the clock was set back: the chat's
// log holds it, so it is passed over and not rewritten.
func TurnEnd(ms int64, now time.Time) int64 {
	if ahead(ms, now) {
		return 0
	}
	return ms
}

// Ahead reports whether r holds a time saved before the clock was set back.
func (r *Rule) Ahead(now time.Time) bool {
	saved := slices.Clone(r.Status.Sent)
	if r.Status.LastFire != nil {
		saved = append(saved, r.Status.LastFire.At)
	}
	for _, st := range r.Status.Triggers {
		saved = append(append(saved, st.Sent...), st.ArmedAt, st.LastAt)
	}
	return slices.ContainsFunc(saved, func(ms int64) bool { return ahead(ms, now) })
}

// StartOver brings each saved time after now back to it, so every trigger counts from now and no delivery of the old
// clock holds the next one back.
func (r *Rule) StartOver(now time.Time) {
	at := now.UnixMilli()
	back := func(sent []int64) {
		for i := range sent {
			sent[i] = min(sent[i], at)
		}
	}
	back(r.Status.Sent)
	if r.Status.LastFire != nil {
		r.Status.LastFire.At = min(r.Status.LastFire.At, at)
	}
	for id, st := range r.Status.Triggers {
		back(st.Sent)
		st.ArmedAt, st.LastAt = min(st.ArmedAt, at), min(st.LastAt, at)
		r.Status.Triggers[id] = st
	}
	// The clock reaches the slots after now a second time.
	r.Status.Recent = slices.DeleteFunc(r.Status.Recent, func(id string) bool {
		return slices.ContainsFunc(r.Spec.Triggers, func(t Trigger) bool { return strings.HasPrefix(id, timeEventPrefix(t)) })
	})
}
