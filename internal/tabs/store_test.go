package tabs

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// TestOpen_IsIdempotentOnKindAndRef pins created=false and no version bump for an already-open
// (Kind, Ref): no event fires, so the caller resolves from the response.
func TestOpen_IsIdempotentOnKindAndRef(t *testing.T) {
	s, dir := newTestStore(t)
	first, created, v1, err := s.Open(t.Context(), chatSpec("c-a"))
	if err != nil || !created || v1 != 1 {
		t.Fatalf("Open(chat c-a) = (%+v, created %v, v%d, %v), want a new tab at version 1", first, created, v1, err)
	}

	second, created, v2, err := s.Open(t.Context(), chatSpec("c-a"))
	if err != nil {
		t.Fatalf("Open(chat c-a) again: %v", err)
	}
	if created {
		t.Error("Open(chat c-a) again returned created=true, want false: one tab per (kind, ref)")
	}
	if second.ID != first.ID {
		t.Errorf("Open(chat c-a) again = id %q, want the open tab's id %q", second.ID, first.ID)
	}
	if v2 != v1 {
		t.Errorf("Open(chat c-a) again = version %d, want %d unchanged: nothing was mutated", v2, v1)
	}
	if tabs, _ := s.List(); len(tabs) != 1 {
		t.Errorf("List() = %d tabs, want 1", len(tabs))
	}
	if doc := onDisk(t, dir); doc.Version != 1 || len(doc.Tabs) != 1 {
		t.Errorf("tabs.json = %d tabs at version %d, want 1 tab at version 1: an idempotent open must not rewrite the file", len(doc.Tabs), doc.Version)
	}
}

// TestOpen_IsIdempotentPerKind guards the pair rather than the ref alone: a chat
// and an editor could share a ref string, and they are two subjects.
func TestOpen_IsIdempotentPerKind(t *testing.T) {
	s, _ := newTestStore(t)
	chat := mustOpen(t, s, chatSpec("/workspace/a.ts"))
	editor := mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindEditor, Ref: "/workspace/a.ts"})
	if chat.ID == editor.ID {
		t.Fatalf("a chat and an editor with the same ref share id %q; the key is (kind, ref)", chat.ID)
	}
	if tabs, version := s.List(); len(tabs) != 2 || version != 2 {
		t.Errorf("List() = %d tabs at version %d, want 2 tabs at version 2", len(tabs), version)
	}
}

// TestOpen_RefusesASpecItCannotHold asserts the SPECIFIC sentinel per case: the caller answers
// them differently.
func TestOpen_RefusesASpecItCannotHold(t *testing.T) {
	cases := []struct {
		desc string
		spec marotte.OpenTab
		want error
	}{
		{desc: "a kind nobody declared", spec: marotte.OpenTab{Kind: "sidebar", Ref: "x"}, want: ErrBadKind},
		{desc: "the empty kind", spec: marotte.OpenTab{Ref: "x"}, want: ErrBadKind},
		{desc: "plan, deleted from the client on 2026-08-25", spec: marotte.OpenTab{Kind: "plan"}, want: ErrBadKind},
		{desc: "history, the sidebar's foot row and never a tab", spec: marotte.OpenTab{Kind: "history"}, want: ErrBadKind},
		{desc: "a chat with no ref", spec: marotte.OpenTab{Kind: marotte.TabKindChat}, want: ErrBadRef},
		{desc: "an editor with no ref", spec: marotte.OpenTab{Kind: marotte.TabKindEditor}, want: ErrBadRef},
		{desc: "a web preview with no ref", spec: marotte.OpenTab{Kind: marotte.TabKindWeb}, want: ErrBadRef},
		{desc: "a singleton carrying a ref", spec: marotte.OpenTab{Kind: marotte.TabKindSettings, Ref: "general"}, want: ErrBadRef},
		{desc: "a ref one byte over the bound", spec: marotte.OpenTab{Kind: marotte.TabKindEditor, Ref: strings.Repeat("p", maxRefBytes+1)}, want: ErrBadRef},
	}
	for _, tc := range cases {
		t.Run(strings.ReplaceAll(tc.desc, " ", "-"), func(t *testing.T) {
			s, _ := newTestStore(t)
			sub, created, version, err := s.Open(t.Context(), tc.spec)
			if !errors.Is(err, tc.want) {
				t.Errorf("Open(%+v) error = %v, want %v", tc.spec, err, tc.want)
			}
			if created || version != 0 || !reflect.DeepEqual(sub, marotte.TabSubject{}) {
				t.Errorf("Open(%+v) = (%+v, created %v, v%d) on a refusal, want the zero subject, created false and version 0",
					tc.spec, sub, created, version)
			}
			if tabs, v := s.List(); len(tabs) != 0 || v != 0 {
				t.Errorf("Open(%+v) applied something: List() = %d tabs at version %d, want nothing", tc.spec, len(tabs), v)
			}
		})
	}
}

// TestOpen_AtTheProductLimitRefusesWithErrTooMany pins the limit as a boundary (at the limit
// New chat stops working, since creating a chat opens a tab).
func TestOpen_AtTheProductLimitRefusesWithErrTooMany(t *testing.T) {
	s, dir := newTestStore(t)
	for i := range MaxOpenTabs {
		if _, _, _, err := s.Open(t.Context(), chatSpec("c-"+strconv.Itoa(i))); err != nil {
			t.Fatalf("Open number %d of %d: %v", i+1, MaxOpenTabs, err)
		}
	}

	_, created, version, err := s.Open(t.Context(), chatSpec("c-one-too-many"))
	if !errors.Is(err, ErrTooMany) {
		t.Errorf("Open number %d = %v, want ErrTooMany", MaxOpenTabs+1, err)
	}
	if created || version != 0 {
		t.Errorf("Open past the limit = (created %v, v%d), want created false and version 0", created, version)
	}
	tabs, v := s.List()
	if len(tabs) != MaxOpenTabs || v != uint64(MaxOpenTabs) {
		t.Errorf("List() = %d tabs at version %d, want %d tabs at version %d", len(tabs), v, MaxOpenTabs, MaxOpenTabs)
	}
	if doc := onDisk(t, dir); len(doc.Tabs) != MaxOpenTabs {
		t.Errorf("tabs.json holds %d tabs, want %d: the refusal must not have written", len(doc.Tabs), MaxOpenTabs)
	}
}

// TestOpen_PlacesAChildAfterItsParentsExistingChildren pins the position rule the client's
// insertSpec must agree with.
func TestOpen_PlacesAChildAfterItsParentsExistingChildren(t *testing.T) {
	s, _ := newTestStore(t)
	parent := mustOpen(t, s, chatSpec("c-parent"))
	other := mustOpen(t, s, chatSpec("c-other"))
	kid1 := mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "wf-1", Parent: parent.ID, Owns: true})
	kid2 := mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "wf-2", Parent: parent.ID, Owns: true})
	grandkid := mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindEditor, Ref: "/w/a.ts", Parent: kid1.ID})

	tabs, _ := s.List()
	want := []string{parent.ID, kid1.ID, grandkid.ID, kid2.ID, other.ID}
	if got := idsOf(tabs); !slices.Equal(got, want) {
		t.Errorf("List() order = %v, want %v (a child after its parent's existing children, a top-level tab at the end)",
			labels(tabs, map[string]string{parent.ID: "parent", other.ID: "other", kid1.ID: "kid1", kid2.ID: "kid2", grandkid.ID: "grandkid"}),
			[]string{"parent", "kid1", "grandkid", "kid2", "other"})
	}
	if !kid2.Owns {
		t.Error("Open with Owns=true returned Owns=false; the authority flag is set at open")
	}
}

// TestOpen_PromotesATabWhoseParentIsNotOpen pins the orphan promotion.
func TestOpen_PromotesATabWhoseParentIsNotOpen(t *testing.T) {
	s, dir := newTestStore(t)
	top := mustOpen(t, s, chatSpec("c-top"))
	orphan := mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "wf-9", Parent: "a-tab-that-closed"})

	if orphan.Parent != "" {
		t.Errorf("Open with an absent parent returned Parent %q, want it cleared", orphan.Parent)
	}
	tabs, _ := s.List()
	if got := idsOf(tabs); !slices.Equal(got, []string{top.ID, orphan.ID}) {
		t.Errorf("List() order = %v, want the promoted tab last", got)
	}
	for _, stored := range onDisk(t, dir).Tabs {
		if stored.ID == orphan.ID && stored.Parent != "" {
			t.Errorf("tabs.json kept Parent %q for the promoted tab; the file would carry a parent that names nothing", stored.Parent)
		}
	}
}

// TestClose_RemovesTheSubtreeInOneMutation pins one bump for a subtree and the returned ids.
func TestClose_RemovesTheSubtreeInOneMutation(t *testing.T) {
	s, dir := newTestStore(t)
	parent := mustOpen(t, s, chatSpec("c-parent"))
	kid := mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "wf-1", Parent: parent.ID})
	grandkid := mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindEditor, Ref: "/w/a.ts", Parent: kid.ID})
	survivor := mustOpen(t, s, chatSpec("c-survivor"))
	_, before := s.List()

	closed, _, version, err := s.Close(t.Context(), parent.ID, nil, nil)
	if err != nil {
		t.Fatalf("Close(%q): %v", parent.ID, err)
	}
	if version != before+1 {
		t.Errorf("Close of a parent with two descendants = version %d, want %d: one mutation is one bump", version, before+1)
	}
	gotIDs := idsOf(closed)
	slices.Sort(gotIDs)
	wantIDs := []string{parent.ID, kid.ID, grandkid.ID}
	slices.Sort(wantIDs)
	if !slices.Equal(gotIDs, wantIDs) {
		t.Errorf("Close(parent) removed %d tabs, want the parent, its child and its grandchild (got %v, want %v)", len(closed), gotIDs, wantIDs)
	}
	tabs, _ := s.List()
	if got := idsOf(tabs); !slices.Equal(got, []string{survivor.ID}) {
		t.Errorf("List() after Close = %v, want only the survivor %q", got, survivor.ID)
	}
	if doc := onDisk(t, dir); len(doc.Tabs) != 1 || doc.Version != version {
		t.Errorf("tabs.json = %d tabs at version %d, want 1 tab at version %d", len(doc.Tabs), doc.Version, version)
	}
}

// TestClose_ScattersDoNotEscape pins that closure walks parent POINTERS, so a dragged child
// still closes with its parent.
func TestClose_ScattersDoNotEscape(t *testing.T) {
	s, _ := newTestStore(t)
	parent := mustOpen(t, s, chatSpec("c-parent"))
	kid := mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "wf-1", Parent: parent.ID})
	other := mustOpen(t, s, chatSpec("c-other"))
	if _, err := s.Reorder(t.Context(), []string{kid.ID, other.ID, parent.ID}); err != nil {
		t.Fatalf("Setup: Reorder: %v", err)
	}

	closed, _, _, err := s.Close(t.Context(), parent.ID, nil, nil)
	if err != nil {
		t.Fatalf("Close(%q): %v", parent.ID, err)
	}
	if len(closed) != 2 {
		t.Errorf("Close(parent) after a drag removed %d tabs, want 2: the child is a child wherever it sits", len(closed))
	}
	if tabs, _ := s.List(); len(tabs) != 1 || tabs[0].ID != other.ID {
		t.Errorf("List() = %+v, want only %q", tabs, other.ID)
	}
}

// TestClose_AnIDThatIsNotOpenIsNotAFailure records the decision that there is no
// was-closed bool: two devices can close the same tab, and len(closed) == 0
// already says nothing happened.
func TestClose_AnIDThatIsNotOpenIsNotAFailure(t *testing.T) {
	s, _ := newTestStore(t)
	only := mustOpen(t, s, chatSpec("c-a"))
	if _, _, _, err := s.Close(t.Context(), only.ID, nil, nil); err != nil {
		t.Fatalf("Setup: Close(%q): %v", only.ID, err)
	}
	_, after := s.List()

	closed, _, version, err := s.Close(t.Context(), only.ID, nil, nil)
	if err != nil {
		t.Errorf("Close(%q) twice = %v, want no error", only.ID, err)
	}
	if len(closed) != 0 {
		t.Errorf("Close(%q) twice removed %+v, want nothing", only.ID, closed)
	}
	if version != after {
		t.Errorf("Close(%q) twice = version %d, want %d unchanged: nothing changed, so nothing is broadcast", only.ID, version, after)
	}
}

// TestReorder_RefusesWithItsSentinelAndNamesTheOffender pins ErrOrderMismatch and a message
// naming what was wrong, for each of the three failures.
func TestReorder_RefusesWithItsSentinelAndNamesTheOffender(t *testing.T) {
	s, _ := newTestStore(t)
	a := mustOpen(t, s, chatSpec("c-a"))
	b := mustOpen(t, s, chatSpec("c-b"))
	cee := mustOpen(t, s, chatSpec("c-c"))
	wantOrder, wantVersion := s.List()

	cases := []struct {
		desc     string
		ids      []string
		wantText string
	}{
		{desc: "a short list, which is how a client that dropped a tab would ask", ids: []string{a.ID, b.ID}, wantText: "2 ids for 3 open tabs"},
		{desc: "a long list", ids: []string{a.ID, b.ID, cee.ID, "extra"}, wantText: "4 ids for 3 open tabs"},
		{desc: "an id that is not open", ids: []string{a.ID, b.ID, "not-open"}, wantText: `"not-open" is not open`},
		{desc: "the same id twice", ids: []string{a.ID, b.ID, b.ID}, wantText: fmt.Sprintf("%q appears twice", b.ID)},
	}
	for _, tc := range cases {
		t.Run(strings.ReplaceAll(tc.desc, " ", "-"), func(t *testing.T) {
			version, err := s.Reorder(t.Context(), tc.ids)
			if !errors.Is(err, ErrOrderMismatch) {
				t.Errorf("Reorder(%s) error = %v, want ErrOrderMismatch", tc.desc, err)
			}
			if err != nil && !strings.Contains(err.Error(), tc.wantText) {
				t.Errorf("Reorder(%s) error = %q, want it to name %q", tc.desc, err, tc.wantText)
			}
			if version != 0 {
				t.Errorf("Reorder(%s) = version %d on a refusal, want 0", tc.desc, version)
			}
			tabs, v := s.List()
			if !reflect.DeepEqual(tabs, wantOrder) || v != wantVersion {
				t.Errorf("Reorder(%s) applied something: order %v at version %d, want %v at %d",
					tc.desc, idsOf(tabs), v, idsOf(wantOrder), wantVersion)
			}
		})
	}
}

// TestReorder_AppliesTheGestureAndBumpsOnce is the accepted path, plus the
// no-change case: a tab dragged back where it started is not news, so it emits
// nothing.
func TestReorder_AppliesTheGestureAndBumpsOnce(t *testing.T) {
	s, dir := newTestStore(t)
	a := mustOpen(t, s, chatSpec("c-a"))
	b := mustOpen(t, s, chatSpec("c-b"))
	cee := mustOpen(t, s, chatSpec("c-c"))

	want := []string{cee.ID, a.ID, b.ID}
	version, err := s.Reorder(t.Context(), want)
	if err != nil {
		t.Fatalf("Reorder(%v): %v", want, err)
	}
	if version != 4 {
		t.Errorf("Reorder after three opens = version %d, want 4", version)
	}
	tabs, _ := s.List()
	if got := idsOf(tabs); !slices.Equal(got, want) {
		t.Errorf("List() order = %v, want %v", got, want)
	}
	if got := idsOf(onDisk(t, dir).Tabs); !slices.Equal(got, want) {
		t.Errorf("tabs.json order = %v, want %v", got, want)
	}

	same, err := s.Reorder(t.Context(), want)
	if err != nil {
		t.Fatalf("Reorder to the same order: %v", err)
	}
	if same != version {
		t.Errorf("Reorder to the same order = version %d, want %d unchanged", same, version)
	}
}

// TestReorder_IsAcceptedAfterAnUnrelatedPinBumpedTheVersion pins the drag a base-version
// precondition would discard.
func TestReorder_IsAcceptedAfterAnUnrelatedPinBumpedTheVersion(t *testing.T) {
	s, _ := newTestStore(t)
	a := mustOpen(t, s, chatSpec("c-a"))
	b := mustOpen(t, s, chatSpec("c-b"))

	// The client reads the order it is about to publish...
	before, seen := s.List()
	want := []string{b.ID, a.ID}

	// ...and another device pins something in between.
	pinned, err := s.SetPinned(t.Context(), a.ID, true, nil)
	if err != nil {
		t.Fatalf("Setup: SetPinned(%q, true): %v", a.ID, err)
	}
	if pinned <= seen {
		t.Fatalf("Setup: SetPinned left version %d, want it above the %d the drag was derived from", pinned, seen)
	}

	version, err := s.Reorder(t.Context(), want)
	if err != nil {
		t.Fatalf("Reorder(%v) after an unrelated pin = %v, want it accepted", want, err)
	}
	if version != pinned+1 {
		t.Errorf("Reorder after an unrelated pin = version %d, want %d", version, pinned+1)
	}
	tabs, _ := s.List()
	if got := idsOf(tabs); !slices.Equal(got, want) {
		t.Errorf("List() order = %v, want %v (the gesture, not the order it was derived from: %v)", got, want, idsOf(before))
	}
	if !tabs[1].Pinned {
		t.Error("the pin was lost by the reorder; a reorder moves rows, it does not rewrite them")
	}
}

// TestSetPinned_BumpsOnceAndIsIdempotent covers both no-change cases, because the
// version increments only on a real state change and a repeated pin is the one a
// double click produces.
func TestSetPinned_BumpsOnceAndIsIdempotent(t *testing.T) {
	s, _ := newTestStore(t)
	a := mustOpen(t, s, chatSpec("c-a"))

	v1, err := s.SetPinned(t.Context(), a.ID, true, nil)
	if err != nil || v1 != 2 {
		t.Fatalf("SetPinned(%q, true) = (v%d, %v), want version 2", a.ID, v1, err)
	}
	if tabs, _ := s.List(); !tabs[0].Pinned {
		t.Errorf("List()[0].Pinned = false after SetPinned(true)")
	}

	v2, err := s.SetPinned(t.Context(), a.ID, true, nil)
	if err != nil {
		t.Fatalf("SetPinned(%q, true) again: %v", a.ID, err)
	}
	if v2 != v1 {
		t.Errorf("SetPinned(%q, true) again = version %d, want %d unchanged", a.ID, v2, v1)
	}

	v3, err := s.SetPinned(t.Context(), "not-open", true, nil)
	if err != nil {
		t.Errorf("SetPinned on a tab that is not open = %v, want no error: a pin racing a close is not a failure", err)
	}
	if v3 != v1 {
		t.Errorf("SetPinned on a tab that is not open = version %d, want %d unchanged", v3, v1)
	}

	v4, err := s.SetPinned(t.Context(), a.ID, false, nil)
	if err != nil || v4 != v1+1 {
		t.Errorf("SetPinned(%q, false) = (v%d, %v), want version %d", a.ID, v4, err, v1+1)
	}
}

// TestSetPinned_WithAnOrderPinsAndPlacesInOneBump is the drop between sections: the pin and the
// order it lands in are one write, on disk too, so no device ever sees one without the other.
func TestSetPinned_WithAnOrderPinsAndPlacesInOneBump(t *testing.T) {
	s, dir := newTestStore(t)
	a := mustOpen(t, s, chatSpec("c-a"))
	b := mustOpen(t, s, chatSpec("c-b"))
	cee := mustOpen(t, s, chatSpec("c-c"))
	_, before := s.List()

	want := []string{a.ID, cee.ID, b.ID}
	version, err := s.SetPinned(t.Context(), cee.ID, true, want)
	if err != nil {
		t.Fatalf("SetPinned(%q, true, %v): %v", cee.ID, want, err)
	}
	if version != before+1 {
		t.Errorf("SetPinned with an order = version %d, want %d (one bump)", version, before+1)
	}
	tabs, _ := s.List()
	if got := idsOf(tabs); !slices.Equal(got, want) {
		t.Errorf("List() order = %v, want %v", got, want)
	}
	if !tabs[1].Pinned || tabs[0].Pinned || tabs[2].Pinned {
		t.Errorf("pinned = %v %v %v, want only %q pinned", tabs[0].Pinned, tabs[1].Pinned, tabs[2].Pinned, cee.ID)
	}
	disk := onDisk(t, dir).Tabs
	if got := idsOf(disk); !slices.Equal(got, want) || !disk[1].Pinned {
		t.Errorf("tabs.json = %v (pinned %v), want %v with %q pinned", got, disk[1].Pinned, want, cee.ID)
	}

	// An unpin back to where it started is the mirror, again one bump.
	back := []string{a.ID, b.ID, cee.ID}
	unpinned, err := s.SetPinned(t.Context(), cee.ID, false, back)
	if err != nil || unpinned != version+1 {
		t.Fatalf("SetPinned(%q, false, %v) = (v%d, %v), want version %d", cee.ID, back, unpinned, err, version+1)
	}
	if tabs, _ := s.List(); !slices.Equal(idsOf(tabs), back) || tabs[2].Pinned {
		t.Errorf("after the unpin: order %v pinned %v, want %v unpinned", idsOf(tabs), tabs[2].Pinned, back)
	}

	// The same pin and the same order again is no news.
	same, err := s.SetPinned(t.Context(), cee.ID, false, back)
	if err != nil || same != unpinned {
		t.Errorf("a repeat = (v%d, %v), want version %d unchanged", same, err, unpinned)
	}
}

// TestSetPinned_WithAnOrderThatIsNotTheOpenSetAppliesNothing: the order carries the exact-set
// precondition Reorder has, and a refusal leaves the pin unapplied too.
func TestSetPinned_WithAnOrderThatIsNotTheOpenSetAppliesNothing(t *testing.T) {
	s, _ := newTestStore(t)
	a := mustOpen(t, s, chatSpec("c-a"))
	b := mustOpen(t, s, chatSpec("c-b"))
	wantOrder, wantVersion := s.List()

	for _, ids := range [][]string{{b.ID}, {b.ID, a.ID, "not-open"}, {b.ID, b.ID}, {}} {
		version, err := s.SetPinned(t.Context(), b.ID, true, ids)
		if !errors.Is(err, ErrOrderMismatch) {
			t.Errorf("SetPinned(%v) error = %v, want ErrOrderMismatch", ids, err)
		}
		if version != 0 {
			t.Errorf("SetPinned(%v) = version %d on a refusal, want 0", ids, version)
		}
		if tabs, v := s.List(); !reflect.DeepEqual(tabs, wantOrder) || v != wantVersion {
			t.Errorf("SetPinned(%v) applied something: %v at version %d", ids, idsOf(tabs), v)
		}
	}
}

// TestReparent_MovesTheRowBehindTheNewParentsChildren pins that a reparented tab sits where an
// open under that parent would have put it, on disk too.
func TestReparent_MovesTheRowBehindTheNewParentsChildren(t *testing.T) {
	s, dir := newTestStore(t)
	parent := mustOpen(t, s, chatSpec("c-parent"))
	kid := mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "wf-1", Parent: parent.ID})
	other := mustOpen(t, s, chatSpec("c-other"))
	spec := mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindSpec, Ref: ".kiro/specs/x"})
	_, before := s.List()

	version, err := s.Reparent(t.Context(), spec.ID, parent.ID)
	if err != nil {
		t.Fatalf("Reparent(%q, %q) = %v", spec.ID, parent.ID, err)
	}
	if version != before+1 {
		t.Errorf("Reparent(%q, %q) = version %d, want %d: one mutation, one bump", spec.ID, parent.ID, version, before+1)
	}
	tabs, _ := s.List()
	names := map[string]string{parent.ID: "parent", kid.ID: "kid", other.ID: "other", spec.ID: "spec"}
	if got := idsOf(tabs); !slices.Equal(got, []string{parent.ID, kid.ID, spec.ID, other.ID}) {
		t.Errorf("List() order after Reparent = %v, want %v", labels(tabs, names), []string{"parent", "kid", "spec", "other"})
	}
	if i := indexOfID(tabs, spec.ID); i < 0 {
		t.Fatalf("List() lost %q after Reparent", spec.ID)
	} else if tabs[i].Parent != parent.ID {
		t.Errorf("List()[spec].Parent = %q, want %q", tabs[i].Parent, parent.ID)
	}

	reloaded, err := NewStore(dir, testWindow)
	if err != nil {
		t.Fatalf("NewStore(%q) after Reparent: %v", dir, err)
	}
	stored, storedVersion := reloaded.List()
	if storedVersion != version {
		t.Errorf("reloaded version = %d, want %d", storedVersion, version)
	}
	if i := indexOfID(stored, spec.ID); i < 0 || stored[i].Parent != parent.ID || i != 2 {
		t.Errorf("reloaded List() = %v with spec at %d, want spec at 2 under %q", labels(stored, names), i, parent.ID)
	}
}

// TestReparent_IsIdempotentAndRefusesWhatItCannotDo covers the three no-change
// cases in one store: an unchanged parent bumps nothing, an id that is not
// open is errNotOpen (a reparent is a statement about a tab, unlike a pin), and
// a parent inside the tab's own closure is ErrCycle.
func TestReparent_IsIdempotentAndRefusesWhatItCannotDo(t *testing.T) {
	s, _ := newTestStore(t)
	parent := mustOpen(t, s, chatSpec("c-parent"))
	kid := mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindSpec, Ref: ".kiro/specs/x", Parent: parent.ID})
	grandkid := mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindEditor, Ref: "/w/a.ts", Parent: kid.ID})
	_, before := s.List()

	same, err := s.Reparent(t.Context(), kid.ID, parent.ID)
	if err != nil || same != before {
		t.Errorf("Reparent to the current parent = (v%d, %v), want (v%d, nil) unchanged", same, err, before)
	}

	_, err = s.Reparent(t.Context(), "not-open", parent.ID)
	if !errors.Is(err, errNotOpen) {
		t.Errorf("Reparent(not-open) = %v, want ErrNotOpen", err)
	}

	cycles := map[string]string{"itself": kid.ID, "its own child": grandkid.ID}
	for desc, target := range cycles {
		_, err = s.Reparent(t.Context(), kid.ID, target)
		if !errors.Is(err, ErrCycle) {
			t.Errorf("Reparent(kid under %s) = %v, want ErrCycle", desc, err)
		}
	}

	tabs, after := s.List()
	if after != before {
		t.Errorf("version went %d -> %d across three refusals and one no-op, want it unchanged", before, after)
	}
	if got := idsOf(tabs); !slices.Equal(got, []string{parent.ID, kid.ID, grandkid.ID}) {
		t.Errorf("List() order = %v, want the fixture untouched", got)
	}
}

// TestRetarget_MovesTheRefAndKeepsTheRow pins that a retarget changes the ref alone: the id,
// position, pin and parent stay, one version is bumped, and the file carries the new ref.
func TestRetarget_MovesTheRefAndKeepsTheRow(t *testing.T) {
	s, dir := newTestStore(t)
	parent := mustOpen(t, s, chatSpec("c-parent"))
	editor := mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindEditor, Ref: "/w/a.md", Parent: parent.ID})
	other := mustOpen(t, s, chatSpec("c-other"))
	if _, err := s.SetPinned(t.Context(), editor.ID, true, nil); err != nil {
		t.Fatalf("Setup: SetPinned = %v", err)
	}
	_, before := s.List()

	version, err := s.Retarget(t.Context(), editor.ID, "/w/b.md")
	if err != nil {
		t.Fatalf("Retarget = %v", err)
	}
	if version != before+1 {
		t.Errorf("Retarget = version %d, want %d: one mutation, one bump", version, before+1)
	}
	tabs, _ := s.List()
	if got := idsOf(tabs); !slices.Equal(got, []string{parent.ID, editor.ID, other.ID}) {
		t.Errorf("List() order = %v, want the row where it was", got)
	}
	moved := tabs[1]
	if moved.Ref != "/w/b.md" || moved.Kind != marotte.TabKindEditor || moved.Parent != parent.ID || !moved.Pinned {
		t.Errorf("List()[1] = %+v, want the editor tab at /w/b.md, pinned, under %q", moved, parent.ID)
	}
	doc := onDisk(t, dir)
	if doc.Version != version || len(doc.Tabs) != 3 || doc.Tabs[1].Ref != "/w/b.md" {
		t.Errorf("tabs.json = %+v at v%d, want the new ref at v%d", doc.Tabs, doc.Version, version)
	}
}

// TestRetarget_RefusesARefAnotherTabHolds keeps (kind, ref) unique: the caller closes the holder first.
func TestRetarget_RefusesARefAnotherTabHolds(t *testing.T) {
	s, _ := newTestStore(t)
	a := mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindEditor, Ref: "/w/a.md"})
	mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindEditor, Ref: "/w/b.md"})
	mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindWeb, Ref: "/w/c.md"})
	_, before := s.List()

	if _, err := s.Retarget(t.Context(), a.ID, "/w/b.md"); !errors.Is(err, errRefTaken) {
		t.Errorf("Retarget onto another editor's ref = %v, want errRefTaken", err)
	}
	if _, err := s.Retarget(t.Context(), a.ID, ""); !errors.Is(err, ErrBadRef) {
		t.Errorf("Retarget to an empty ref = %v, want ErrBadRef", err)
	}
	if _, err := s.Retarget(t.Context(), a.ID, "/w/c.md"); err != nil {
		t.Errorf("Retarget onto a web tab's ref = %v, want nil: the key is (kind, ref)", err)
	}
	if _, after := s.List(); after != before+1 {
		t.Errorf("version went %d -> %d, want one bump for the one retarget that applied", before, after)
	}
}

// TestRetarget_IsSilentOnTheSameRefOrAnUnknownId mirrors SetPinned: a retarget racing a close is not a failure.
func TestRetarget_IsSilentOnTheSameRefOrAnUnknownId(t *testing.T) {
	s, _ := newTestStore(t)
	a := mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindEditor, Ref: "/w/a.md"})
	_, before := s.List()

	same, err := s.Retarget(t.Context(), a.ID, "/w/a.md")
	if err != nil || same != before {
		t.Errorf("Retarget to the same ref = (v%d, %v), want (v%d, nil)", same, err, before)
	}
	gone, err := s.Retarget(t.Context(), "not-open", "/w/b.md")
	if err != nil || gone != before {
		t.Errorf("Retarget of an id not open = (v%d, %v), want (v%d, nil)", gone, err, before)
	}
}

func TestList_ReturnsACopy(t *testing.T) {
	s, _ := newTestStore(t)
	a := mustOpen(t, s, chatSpec("c-a"))
	b := mustOpen(t, s, chatSpec("c-b"))

	tabs, _ := s.List()
	slices.Reverse(tabs)
	tabs[0].Pinned = true

	again, _ := s.List()
	if got := idsOf(again); !slices.Equal(got, []string{a.ID, b.ID}) {
		t.Errorf("List() = %v after a caller reversed a previous result, want %v", got, []string{a.ID, b.ID})
	}
	if again[0].Pinned {
		t.Error("a caller's write reached the store's own subject; the clone is not doing its job")
	}
}

// TestPrune_DropsWhatNoLongerResolvesAndPromotesTheOrphans pins load-time recovery as ONE mutation.
func TestPrune_DropsWhatNoLongerResolvesAndPromotesTheOrphans(t *testing.T) {
	s, dir := newTestStore(t)
	gone := mustOpen(t, s, chatSpec("c-gone"))
	kid := mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "wf-1", Parent: gone.ID})
	grandkid := mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindEditor, Ref: "/w/a.ts", Parent: kid.ID})
	stays := mustOpen(t, s, chatSpec("c-stays"))
	_, before := s.List()

	dropped, version, err := s.Prune(t.Context(), func(sub marotte.TabSubject) bool {
		return sub.Kind != marotte.TabKindChat || sub.Ref != "c-gone"
	})
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if version != before+1 {
		t.Errorf("Prune = version %d, want %d: a drop and two promotions are one mutation", version, before+1)
	}
	if got := idsOf(dropped); !slices.Equal(got, []string{gone.ID}) {
		t.Errorf("Prune dropped %v, want only the chat tab whose chat is gone (%q)", got, gone.ID)
	}

	tabs, _ := s.List()
	if got := idsOf(tabs); !slices.Equal(got, []string{kid.ID, grandkid.ID, stays.ID}) {
		t.Errorf("List() after Prune = %v, want the promoted child, its own child, and the survivor", got)
	}
	byID := map[string]marotte.TabSubject{}
	for _, tab := range tabs {
		byID[tab.ID] = tab
	}
	if got := byID[kid.ID].Parent; got != "" {
		t.Errorf("the child of the dropped tab has Parent %q, want it promoted to top level", got)
	}
	if got := byID[grandkid.ID].Parent; got != kid.ID {
		t.Errorf("the grandchild has Parent %q, want %q: its own parent is still open, so it is not an orphan", got, kid.ID)
	}
	if doc := onDisk(t, dir); len(doc.Tabs) != 3 || doc.Version != version {
		t.Errorf("tabs.json = %d tabs at version %d, want 3 at %d", len(doc.Tabs), doc.Version, version)
	}
}

// TestPrune_ChangesNothingWhenEverythingResolves pins no bump on an ordinary boot.
func TestPrune_ChangesNothingWhenEverythingResolves(t *testing.T) {
	s, _ := newTestStore(t)
	mustOpen(t, s, chatSpec("c-a"))
	mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindDocs})
	before, beforeVersion := s.List()

	dropped, version, err := s.Prune(t.Context(), func(marotte.TabSubject) bool { return true })
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if len(dropped) != 0 || version != beforeVersion {
		t.Errorf("Prune over a clean set = (%d dropped, v%d), want nothing at version %d", len(dropped), version, beforeVersion)
	}
	after, _ := s.List()
	if !reflect.DeepEqual(after, before) {
		t.Errorf("Prune over a clean set changed the set: %v -> %v", idsOf(before), idsOf(after))
	}
}

// TestPrune_ANilPredicateResolvesEverything documents the seam's one degenerate
// input, which a caller with nothing to check against would otherwise have to fake
// with a function that always returns true. It reduces Prune to the orphan
// promotion, which on a set built through Open has nothing to do.
func TestPrune_ANilPredicateResolvesEverything(t *testing.T) {
	s, _ := newTestStore(t)
	parent := mustOpen(t, s, chatSpec("c-a"))
	kid := mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "wf-1", Parent: parent.ID})
	before, beforeVersion := s.List()

	dropped, version, err := s.Prune(t.Context(), nil)
	if err != nil {
		t.Fatalf("Prune(nil): %v", err)
	}
	if len(dropped) != 0 || version != beforeVersion {
		t.Errorf("Prune(nil) = (%d dropped, v%d), want nothing at version %d", len(dropped), version, beforeVersion)
	}
	after, _ := s.List()
	if !reflect.DeepEqual(after, before) {
		t.Errorf("Prune(nil) changed the set: %v -> %v", idsOf(before), idsOf(after))
	}
	if after[1].Parent != parent.ID {
		t.Errorf("Prune(nil) promoted %q, whose parent %q is open", kid.ID, parent.ID)
	}
}

// TestClosure_TerminatesOnACycle pins termination on a hand-edited parent cycle.
func TestClosure_TerminatesOnACycle(t *testing.T) {
	tabs := []marotte.TabSubject{
		{ID: "a", Kind: marotte.TabKindChat, Ref: "c-a", Parent: "b"},
		{ID: "b", Kind: marotte.TabKindChat, Ref: "c-b", Parent: "a"},
		{ID: "c", Kind: marotte.TabKindChat, Ref: "c-c"},
	}
	got := closure(tabs, "a")
	if len(got) != 2 {
		t.Errorf("closure over a cycle = %d ids, want 2 (a and b, each visited once)", len(got))
	}
	if _, ok := got["c"]; ok {
		t.Error("closure over a cycle reached an unrelated tab")
	}
	if closure(tabs, "not-open") != nil {
		t.Error("closure of an id that is not open = non-nil, want nil")
	}
}

// labels renders ids as the names a failure message can be read with, because a
// list of two hex ids says nothing about which tab was in the wrong place.
func labels(tabs []marotte.TabSubject, names map[string]string) []string {
	out := make([]string, 0, len(tabs))
	for _, t := range tabs {
		if name, ok := names[t.ID]; ok {
			out = append(out, name)
			continue
		}
		out = append(out, t.ID)
	}
	return out
}

func TestOpen_AcceptsAWebPreviewByPath(t *testing.T) {
	s, _ := newTestStore(t)
	sub := mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindWeb, Ref: "/workspace/demo/index.html"})
	if sub.Kind != marotte.TabKindWeb || sub.Ref != "/workspace/demo/index.html" {
		t.Errorf("Open(web) = %+v, want kind web with the page path as its ref", sub)
	}
}
