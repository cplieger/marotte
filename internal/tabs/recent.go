package tabs

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// RecentHold is how long the store holds a close whatever the window: a wider window brings back
// only what is still held.
const RecentHold = 7 * 24 * time.Hour

// maxRecent caps the list: one close of a chat with tangents lists each of them, so a smaller cap
// would let one close push every earlier entry out.
const maxRecent = 10

// RecentFacts is what a closed chat's entry carries from its record, which the store cannot read.
type RecentFacts struct {
	Name   string
	Record marotte.RecordID
	Bot    bool
}

// now and ClosedAt are Unix milliseconds.
func pastWindow(e *marotte.RecentClose, now int64, d time.Duration) bool {
	return e.ClosedAt+d.Milliseconds() <= now
}

func dropPastHold(recent []marotte.RecentClose, now int64) []marotte.RecentClose {
	return slices.DeleteFunc(recent, func(e marotte.RecentClose) bool { return pastWindow(&e, now, RecentHold) })
}

// shownAt returns, in a new slice, the entries of recent inside window at now: what every reader gets.
func shownAt(recent []marotte.RecentClose, window time.Duration, now int64) []marotte.RecentClose {
	out := make([]marotte.RecentClose, 0, len(recent))
	for _, e := range recent {
		if !pastWindow(&e, now, window) {
			out = append(out, e)
		}
	}
	return out
}

// listClosed puts each chat of closed at the head of recent, in tab order, unless unlisted names it, and cuts the list
// to maxRecent.
func listClosed(recent []marotte.RecentClose, closed []marotte.TabSubject, now int64,
	unlisted []string, facts map[string]RecentFacts,
) []marotte.RecentClose {
	var head []marotte.RecentClose
	for _, t := range closed {
		if t.Kind != marotte.TabKindChat || slices.Contains(unlisted, t.Ref) {
			continue
		}
		f := facts[t.Ref]
		head = append(head, marotte.RecentClose{
			Ref: t.Ref, Name: f.Name, ClosedAt: now, Pinned: t.Pinned, Bot: f.Bot, Record: f.Record,
		})
	}
	if len(head) == 0 {
		return recent
	}
	// No dedupe: a listed chat has no open tab (Open consumes its entry).
	head = append(head, recent...)
	return head[:min(len(head), maxRecent)]
}

// takeRecent removes ref's entry and returns it, with false when ref is not listed.
func takeRecent(recent []marotte.RecentClose, ref string) (rest []marotte.RecentClose, taken marotte.RecentClose, found bool) {
	i := slices.IndexFunc(recent, func(e marotte.RecentClose) bool { return e.Ref == ref })
	if i < 0 {
		return recent, marotte.RecentClose{}, false
	}
	taken = recent[i]
	return slices.Delete(recent, i, i+1), taken, true
}

// Forget drops ref's entry, for a chat being deleted or purged, shown or not, so no wider window
// brings it back. A ref not held bumps nothing.
func (s *Store) Forget(ctx context.Context, ref string, commit Commit) (uint64, error) {
	return s.mutate(ctx, commit, func(st *state, _ int64) (bool, error) {
		var found bool
		st.recent, _, found = takeRecent(st.recent, ref)
		return found, nil
	})
}

// ExpireRecent hides every shown entry whose window has ended by the store's clock, with a version
// of its own, and bumps nothing when none has. A hidden entry is still held until RecentHold.
func (s *Store) ExpireRecent(ctx context.Context) (uint64, error) {
	return s.mutate(ctx, nil, s.reshow)
}

// SetRecentWindow makes window the store's History window and shows the held entries inside it with
// a version of its own. A shown list it leaves unchanged bumps nothing, but the window still moves
// RecentExpiry. On error the window is set and the shown list is not.
func (s *Store) SetRecentWindow(ctx context.Context, window time.Duration) (uint64, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.stateMu.Lock()
	s.window = window
	s.stateMu.Unlock()
	return s.mutateLocked(ctx, nil, s.reshow)
}

// reshow is the apply of a change to the shown list alone: it reports whether the held entries
// inside the window at now differ from the shown ones, and mutateLocked shows them. Callers hold writeMu.
func (s *Store) reshow(st *state, now int64) (bool, error) {
	return !slices.Equal(shownAt(st.recent, s.window, now), st.shown), nil
}

// RecentExpiry returns when the oldest shown entry's window ends, with false when none is shown.
func (s *Store) RecentExpiry() (time.Time, bool) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if len(s.shown) == 0 {
		return time.Time{}, false
	}
	oldest := slices.MinFunc(s.shown, func(a, b marotte.RecentClose) int { return cmp.Compare(a.ClosedAt, b.ClosedAt) })
	return time.UnixMilli(oldest.ClosedAt + s.window.Milliseconds()), true
}

// Recent returns a copy of the Recently closed list the sidebar shows, newest first.
func (s *Store) Recent() []marotte.RecentClose {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return slices.Clone(s.shown)
}

// Snapshot returns the set, the shown Recently closed list and the version both reflect, from ONE
// critical section, so a reader never pairs one mutation's list with another's version.
func (s *Store) Snapshot() (tabs []marotte.TabSubject, recent []marotte.RecentClose, version uint64) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return slices.Clone(s.tabs), slices.Clone(s.shown), s.version
}
