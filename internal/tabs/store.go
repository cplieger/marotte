package tabs

import (
	"context"
	"fmt"
	"slices"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/wirenum"
)

// state is the ordered set, the Recently closed list and the version they describe, travelling
// together because they are ONE fact, plus the releases closes still owe. recent is what tabs.json
// holds; shown is its part inside the window at the last change, and moves only with a version.
// Owed, recent and shown entries are never mutated in place.
type state struct {
	tabs    []marotte.TabSubject
	owed    []OwedRelease
	recent  []marotte.RecentClose
	shown   []marotte.RecentClose
	version uint64
}

// mutate is the ONE write path, holding the package doc's lock ordering. apply gets the clock's
// Unix ms, read under writeMu so closes list in commit order, and reports whether it CHANGED
// anything; false means no bump, no write, no publish. A change also drops the entries past
// RecentHold and recomputes the shown list: every version is announced, so the shown list may only
// move with a change (or ExpireRecent, SetRecentWindow). On error nothing is applied and the
// version is 0. A failed persist needs no rollback: the clone was
// mutated, so the published state is untouched.
func (s *Store) mutate(ctx context.Context, apply func(st *state, now int64) (bool, error)) (uint64, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.mutateLocked(ctx, apply)
}

// mutateLocked is mutate for a caller already holding writeMu.
func (s *Store) mutateLocked(ctx context.Context, apply func(st *state, now int64) (bool, error)) (uint64, error) {
	now := s.now().UnixMilli()
	next := s.snapshot()
	changed, err := apply(&next, now)
	if err != nil {
		return 0, err
	}
	if !changed {
		return next.version, nil
	}
	next.recent = dropPastHold(next.recent, now)
	next.shown = shownAt(next.recent, s.window, now)
	next.version++
	if err := s.persist(ctx, &next); err != nil {
		return 0, err
	}
	s.publish(&next)
	return next.version, nil
}

// snapshot clones the state under stateMu. Owed, recent and shown entries are never mutated in place, so their clones are shallow.
func (s *Store) snapshot() state {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return state{
		tabs: cloneTabs(s.tabs), owed: slices.Clone(s.owed), recent: slices.Clone(s.recent),
		shown: slices.Clone(s.shown), version: s.version,
	}
}

// cloneTabs copies tabs deeply: a caller's edit of a returned LaunchChats must not reach the published state.
func cloneTabs(tabs []marotte.TabSubject) []marotte.TabSubject {
	out := slices.Clone(tabs)
	for i := range out {
		out[i].LaunchChats = slices.Clone(out[i].LaunchChats)
	}
	return out
}

// Called only after the clone is durable, so what a reader sees is always what is on disk.
func (s *Store) publish(st *state) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.tabs, s.owed, s.recent, s.shown, s.version = st.tabs, st.owed, st.recent, st.shown, st.version
}

// Open adds a tab for spec, or returns the one already open for its (Kind, Ref). created is
// false then, and nothing is emitted, so the caller resolves from the response. The id is
// minted here; the position follows the client's insertSpec. A spec naming an unopened parent
// is PROMOTED to top level, so use the returned subject. A chat listed as recently closed leaves
// the list in the same version and, opened top level, gets its closed tab's Pinned back, whether
// the entry is shown or only held. Returns
// ErrBadKind, ErrBadRef or ErrTooMany (at MaxOpenTabs, or MaxTabs with OverCap); on any error nothing is applied and
// the version is 0.
func (s *Store) Open(ctx context.Context, spec marotte.OpenTab) (subject marotte.TabSubject, created bool, version uint64, err error) {
	err = checkSubject(spec.Kind, spec.Ref)
	if err != nil {
		return marotte.TabSubject{}, false, 0, err
	}
	version, err = s.mutate(ctx, func(st *state, _ int64) (bool, error) {
		if i := indexOfSubject(st.tabs, spec.Kind, spec.Ref); i >= 0 {
			subject = st.tabs[i]
			return false, nil
		}
		limit := MaxOpenTabs
		if spec.OverCap {
			limit = MaxTabs
		}
		if len(st.tabs) >= limit {
			return false, fmt.Errorf("%w: %d open, limit %d", ErrTooMany, len(st.tabs), limit)
		}
		subject = marotte.TabSubject{
			ID:     newID(),
			Kind:   spec.Kind,
			Ref:    spec.Ref,
			Parent: spec.Parent,
			Owns:   spec.Owns,
		}
		if spec.Kind == marotte.TabKindChat {
			subject.Bot = spec.Bot
			var entry marotte.RecentClose
			st.recent, entry, _ = takeRecent(st.recent, spec.Ref)
			// A pinned sub-tab is a state the client refuses to create; insert promotes an unopened parent.
			subject.Pinned = entry.Pinned && (spec.Parent == "" || indexOfID(st.tabs, spec.Parent) < 0)
		}
		if spec.Kind == marotte.TabKindRun && spec.Launch != nil {
			subject.LaunchChats = slices.Clone(spec.Launch.Chats)
			subject.LaunchResolved = true
		}
		st.tabs = insert(st.tabs, &subject)
		created = true
		return true, nil
	})
	if err != nil {
		return marotte.TabSubject{}, false, 0, err
	}
	return subject, created, version, nil
}

// Close removes the tab and its descendants as ONE mutation and returns everything removed, with the keep-fact
// releases the close owes, recorded in the same write (Owed lists them until Settle). Each chat whose last tab
// closed goes to the head of the Recently closed list with its facts, unless unlisted names it. An id not open
// yields an empty slice and no error (two devices can close one tab), and bumps nothing. Its only error is a
// failed write.
func (s *Store) Close(ctx context.Context, id string, unlisted []string, facts map[string]RecentFacts) (closed []marotte.TabSubject, owed []OwedRelease, version uint64, err error) {
	version, err = s.mutate(ctx, func(st *state, now int64) (bool, error) {
		doomed := closure(st.tabs, id)
		if len(doomed) == 0 {
			return false, nil
		}
		closed = make([]marotte.TabSubject, 0, len(doomed))
		for _, t := range st.tabs {
			if _, gone := doomed[t.ID]; gone {
				closed = append(closed, t)
			}
		}
		st.tabs = slices.DeleteFunc(st.tabs, func(t marotte.TabSubject) bool {
			_, gone := doomed[t.ID]
			return gone
		})
		owed = owedFor(closed, st.tabs, now)
		st.owed = appendOwed(st.owed, owed)
		st.recent = listClosed(st.recent, closed, owed, unlisted, facts)
		return true, nil
	})
	if err != nil {
		return nil, nil, 0, err
	}
	return closed, owed, version, nil
}

// Reorder replaces the order. ids must name every open tab EXACTLY ONCE, or ErrOrderMismatch
// and nothing is applied: that exact-set check is the whole precondition. No base-version
// precondition (it would discard a valid drag after an unrelated pin). An unchanged order
// bumps nothing. The pinned partition is the client's rendering rule, not applied here.
func (s *Store) Reorder(ctx context.Context, ids []string) (uint64, error) {
	return s.mutate(ctx, func(st *state, _ int64) (bool, error) {
		return reorder(st, ids)
	})
}

// SetPinned pins or unpins one tab, idempotent both ways, and with a non-nil order places it in
// the same write: order is checked and applied as Reorder's, and a mismatch applies nothing, the
// pin included. An id not open is not an error (a pin racing a close). A nil order keeps the
// order as it is.
func (s *Store) SetPinned(ctx context.Context, id string, pinned bool, order []string) (uint64, error) {
	return s.mutate(ctx, func(st *state, _ int64) (bool, error) {
		moved := false
		if order != nil {
			var err error
			if moved, err = reorder(st, order); err != nil {
				return false, err
			}
		}
		i := indexOfID(st.tabs, id)
		if i < 0 || st.tabs[i].Pinned == pinned {
			return moved, nil
		}
		st.tabs[i].Pinned = pinned
		return true, nil
	})
}

// reorder is Reorder's mutation: it reports whether the order changed, and on ErrOrderMismatch
// leaves st untouched.
func reorder(st *state, ids []string) (bool, error) {
	if len(ids) != len(st.tabs) {
		return false, fmt.Errorf("%w: %d ids for %d open tabs", ErrOrderMismatch, len(ids), len(st.tabs))
	}
	open := make(map[string]marotte.TabSubject, len(st.tabs))
	for _, t := range st.tabs {
		open[t.ID] = t
	}
	next := make([]marotte.TabSubject, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, dup := seen[id]; dup {
			return false, fmt.Errorf("%w: %q appears twice", ErrOrderMismatch, id)
		}
		t, isOpen := open[id]
		if !isOpen {
			return false, fmt.Errorf("%w: %q is not open", ErrOrderMismatch, id)
		}
		seen[id] = struct{}{}
		next = append(next, t)
	}
	if slices.EqualFunc(st.tabs, next, func(a, b marotte.TabSubject) bool { return a.ID == b.ID }) {
		return false, nil
	}
	st.tabs = next
	return true, nil
}

// SetSeen advances the tab's Seen to seen, the field's only writer, so it never moves backward: a
// value not past the stored one, or an id that is not open, changes nothing and bumps no version.
// Nothing is applied on error.
func (s *Store) SetSeen(ctx context.Context, id string, seen uint64) (uint64, error) {
	return s.mutate(ctx, func(st *state, _ int64) (bool, error) {
		i := indexOfID(st.tabs, id)
		if i < 0 || seen <= st.tabs[i].Seen.Uint64() {
			return false, nil
		}
		st.tabs[i].Seen = wirenum.CounterOf(seen)
		return true, nil
	})
}

// Reparent hangs the tab under parent and moves its row behind parent's existing
// children by insert's rule. The row travels alone: its own descendants keep
// their positions and their Parent, because the one caller reparents leaves.
// Idempotent when Parent already equals parent (no version bump).
//
// Returns errNotOpen when id is not open and ErrCycle when parent is id or one
// of its descendants; a parent that is not open is promoted to top level like
// Open. Nothing is applied on error.
func (s *Store) Reparent(ctx context.Context, id, parent string) (uint64, error) {
	return s.mutate(ctx, func(st *state, _ int64) (bool, error) {
		i := indexOfID(st.tabs, id)
		if i < 0 {
			return false, fmt.Errorf("%w: %q", errNotOpen, id)
		}
		if st.tabs[i].Parent == parent {
			return false, nil
		}
		if _, cycle := closure(st.tabs, id)[parent]; cycle {
			return false, fmt.Errorf("%w: %q is %q or descends from it", ErrCycle, parent, id)
		}
		sub := st.tabs[i]
		sub.Parent = parent
		st.tabs = insert(slices.Delete(st.tabs, i, i+1), &sub)
		return true, nil
	})
}

// Retarget moves one tab to another ref of its own kind, keeping its id, position, pin and
// parent. An unchanged ref or an id not open changes nothing (a retarget racing a close). Returns
// ErrBadRef for a ref its kind cannot hold and an error when another tab of the kind holds ref;
// nothing is applied on error.
func (s *Store) Retarget(ctx context.Context, id, ref string) (uint64, error) {
	return s.mutate(ctx, func(st *state, _ int64) (bool, error) {
		i := indexOfID(st.tabs, id)
		if i < 0 || st.tabs[i].Ref == ref {
			return false, nil
		}
		kind := st.tabs[i].Kind
		if err := checkSubject(kind, ref); err != nil {
			return false, err
		}
		if indexOfSubject(st.tabs, kind, ref) >= 0 {
			return false, fmt.Errorf("%w: %s %q", errRefTaken, kind, ref)
		}
		st.tabs[i].Ref = ref
		return true, nil
	})
}

// List returns a copy of the set in order plus the version it reflects, from ONE critical section.
// A reader that also needs the Recently closed list uses Snapshot.
func (s *Store) List() (tabs []marotte.TabSubject, version uint64) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return cloneTabs(s.tabs), s.version
}

// Subtree returns the tab with this id plus every descendant, in order, or nil when id is not
// open: the same closure Close removes, so a caller predicting a close cannot disagree with it.
func (s *Store) Subtree(id string) []marotte.TabSubject {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	doomed := closure(s.tabs, id)
	if len(doomed) == 0 {
		return nil
	}
	out := make([]marotte.TabSubject, 0, len(doomed))
	for _, t := range s.tabs {
		if _, gone := doomed[t.ID]; gone {
			out = append(out, t)
		}
	}
	return cloneTabs(out)
}

// Prune is LOAD-TIME crash recovery, not the live integrity mechanism (the membership
// coordinator's ordering is). It drops tabs whose subject no longer resolves (nil exists
// resolves everything), promotes tabs whose parent is absent, and drops Recently closed entries
// whose chat no longer resolves, in one mutation. dropped names the tabs only.
func (s *Store) Prune(ctx context.Context, exists func(marotte.TabSubject) bool) ([]marotte.TabSubject, uint64, error) {
	var dropped []marotte.TabSubject
	version, err := s.mutate(ctx, func(st *state, _ int64) (bool, error) {
		kept, gone := partitionByExistence(st.tabs, exists)
		promoted := promoteOrphans(kept)
		var forgot bool
		st.recent, forgot = pruneRecent(st.recent, exists)
		if len(gone) == 0 && promoted == 0 && !forgot {
			return false, nil
		}
		dropped = gone
		st.tabs = kept
		return true, nil
	})
	if err != nil {
		return nil, 0, err
	}
	return dropped, version, nil
}

// partitionByExistence splits tabs into the ones exists still resolves and the
// ones it does not. A nil exists resolves everything.
func partitionByExistence(tabs []marotte.TabSubject, exists func(marotte.TabSubject) bool) (kept, gone []marotte.TabSubject) {
	if exists == nil {
		return tabs, nil
	}
	kept = make([]marotte.TabSubject, 0, len(tabs))
	for _, t := range tabs {
		if !exists(t) {
			gone = append(gone, t)
			continue
		}
		kept = append(kept, t)
	}
	return kept, gone
}

// promoteOrphans clears the Parent of every tab whose parent is not in the set and reports
// how many. Not transitive: a tab whose own parent survives keeps it.
func promoteOrphans(tabs []marotte.TabSubject) int {
	open := make(map[string]struct{}, len(tabs))
	for _, t := range tabs {
		open[t.ID] = struct{}{}
	}
	promoted := 0
	for i := range tabs {
		if tabs[i].Parent == "" {
			continue
		}
		if _, ok := open[tabs[i].Parent]; !ok {
			tabs[i].Parent = ""
			promoted++
		}
	}
	return promoted
}

// insert places sub at its canonical position, the client's insertSpec rule exactly: a
// top-level tab at the end, a child after the CONTIGUOUS run of its parent's children (a
// reorder may separate them). A parent that is not open promotes sub to top level.
func insert(tabs []marotte.TabSubject, sub *marotte.TabSubject) []marotte.TabSubject {
	at := -1
	if sub.Parent != "" {
		at = indexOfID(tabs, sub.Parent)
	}
	if at < 0 {
		sub.Parent = ""
		return append(tabs, *sub)
	}
	at++
	for at < len(tabs) && tabs[at].Parent == sub.Parent {
		at++
	}
	return slices.Insert(tabs, at, *sub)
}

// closure returns id plus every descendant, as a set, or nil when id is not open. Iterative
// and marking, so a hand-edited parent cycle cannot exhaust the stack. The child index is
// rebuilt per call: a persistent one could desync from the parent pointers.
func closure(tabs []marotte.TabSubject, id string) map[string]struct{} {
	if indexOfID(tabs, id) < 0 {
		return nil
	}
	children := make(map[string][]string, len(tabs))
	for _, t := range tabs {
		if t.Parent != "" {
			children[t.Parent] = append(children[t.Parent], t.ID)
		}
	}
	out := map[string]struct{}{id: {}}
	pending := []string{id}
	for len(pending) > 0 {
		cur := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		for _, kid := range children[cur] {
			if _, seen := out[kid]; seen {
				continue
			}
			out[kid] = struct{}{}
			pending = append(pending, kid)
		}
	}
	return out
}

func indexOfID(tabs []marotte.TabSubject, id string) int {
	return slices.IndexFunc(tabs, func(t marotte.TabSubject) bool { return t.ID == id })
}

// indexOfSubject returns the position of the tab open for this (Kind, Ref), or -1: the
// uniqueness rule that makes Open idempotent.
func indexOfSubject(tabs []marotte.TabSubject, kind marotte.TabKind, ref string) int {
	return slices.IndexFunc(tabs, func(t marotte.TabSubject) bool {
		return t.Kind == kind && t.Ref == ref
	})
}
