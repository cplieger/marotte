package rule

import (
	"encoding/json"
	"slices"
	"strconv"
	"time"
)

// Account is one account at a git site as the rules read it.
type Account struct {
	// ID is its connection's id, Forge the kind of site and Login who is signed in.
	ID, Forge, Login string
	// SignInAgain says that only a new sign-in revives it.
	SignInAgain bool
}

// Reconnects compares accounts with st's note, the watched ones that had to sign in again at the last look: it answers
// an event for each that has to now and did not then, and moves the note. A trigger just armed has no note, so its first
// look answers none. moved is false when the note stands.
func Reconnects(spec Spec, t Trigger, st *TriggerState, accounts []Account, now time.Time) (events []QueuedEvent, moved bool) {
	var before []string
	first := json.Unmarshal(st.Cursor, &before) != nil || before == nil
	out := []string{}
	for _, a := range accounts {
		if !a.SignInAgain || (t.Git.Connection != "" && t.Git.Connection != a.ID) {
			continue
		}
		out = append(out, a.ID)
		if !first && !slices.Contains(before, a.ID) {
			events = append(events, reconnectEvent(spec, t, a, now))
		}
	}
	if !first && slices.Equal(before, out) {
		return nil, false
	}
	st.Cursor, _ = json.Marshal(out) // a list of strings always marshals
	if len(events) > 0 {
		Evaluated(st, now)
	}
	return events, true
}

func reconnectEvent(spec Spec, t Trigger, a Account, now time.Time) QueuedEvent {
	id := "reconnect:" + t.ID + ":" + a.ID + ":" + strconv.FormatInt(now.UnixMilli(), 10)
	fields := eventBase(spec, id, string(t.Kind), triggerPhrase(t), now, 0)
	fields[fieldForge], fields[fieldConnection], fields[fieldAccount] = a.Forge, a.ID, a.Login
	return QueuedEvent{Stage: StageNew, Trigger: t.ID, EventID: id, Data: ownEvent(fields), SeenAt: now.UnixMilli(), Depth: 1}
}
