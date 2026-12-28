package tabs

import (
	"context"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/testsupport"
)

// testWindow is the History window every store in this package's tests is opened with.
const testWindow = 24 * time.Hour

// testClock is the store's clock under the test's control; a store test runs on one goroutine.
type testClock struct{ at time.Time }

func (c *testClock) Now() time.Time { return c.at }

func (c *testClock) advance(d time.Duration) { c.at = c.at.Add(d) }

// withClock gives s a clock starting at the wall clock's millisecond, so a document the store
// writes is still inside the window when a later NewStore loads it with the real clock.
func withClock(s *Store) *testClock {
	c := &testClock{at: time.UnixMilli(time.Now().UnixMilli())}
	s.now = c.Now
	return c
}

func recentRefs(list []marotte.RecentClose) []string {
	out := make([]string, 0, len(list))
	for _, e := range list {
		out = append(out, e.Ref)
	}
	return out
}

// mustClose closes id as a person's close with nothing unlisted.
func mustClose(t *testing.T, s *Store, id string, facts map[string]RecentFacts) {
	t.Helper()
	if _, _, err := s.Close(t.Context(), id, nil, facts, nil); err != nil {
		t.Fatalf("Setup: Close(%q): %v", id, err)
	}
}

// closedChat opens chat ref and closes it at the clock's time, leaving it listed.
func closedChat(t *testing.T, s *Store, ref string) {
	t.Helper()
	tab := mustOpen(t, s, chatSpec(ref))
	mustClose(t, s, tab.ID, nil)
}

func captureLogs(t *testing.T) *strings.Builder {
	t.Helper()
	buf := &strings.Builder{}
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	return buf
}

func TestClose_ListsAChatWhoseLastTabClosed(t *testing.T) {
	s, db := newTestStore(t)
	clock := withClock(s)
	tab := mustOpen(t, s, chatSpec("c-a"))
	if _, err := s.SetPinned(t.Context(), tab.ID, true, nil); err != nil {
		t.Fatalf("Setup: SetPinned: %v", err)
	}

	_, version, err := s.Close(t.Context(), tab.ID, nil, map[string]RecentFacts{"c-a": {Name: "Alpha"}}, nil)
	if err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := db.PutHead(t.Context(), "c-a", 1, []byte(`{"name":"Alpha"}`)); err != nil {
		t.Fatal(err)
	}
	want := marotte.RecentClose{Ref: "c-a", Name: "Alpha", ClosedAt: clock.at.UnixMilli(), Pinned: true}
	recent := s.Recent()
	if len(recent) != 1 || recent[0] != want {
		t.Fatalf("Recent() after closing c-a = %+v, want [%+v]", recent, want)
	}
	if doc := saved(t, db); len(doc.Recent) != 1 || doc.Recent[0] != want {
		t.Errorf("saved recent %+v, want [%+v] in the close's own write (version %d)", doc.Recent, want, version)
	}
}

func TestClose_ANameNotHandedInIsEmpty(t *testing.T) {
	s, _ := newTestStore(t)
	withClock(s)
	tab := mustOpen(t, s, chatSpec("c-a"))
	mustClose(t, s, tab.ID, map[string]RecentFacts{"c-other": {Name: "Other"}})
	if recent := s.Recent(); len(recent) != 1 || recent[0].Name != "" || recent[0].Pinned {
		t.Errorf("Recent() = %+v, want c-a listed with no name and unpinned", recent)
	}
}

func TestClose_ListsOnlyAChatTabsOwnClose(t *testing.T) {
	cases := []struct {
		name string
		spec func(chat marotte.TabSubject) marotte.OpenTab
	}{
		{name: "run", spec: func(c marotte.TabSubject) marotte.OpenTab {
			return marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "wf_1", Parent: c.ID, Chat: "c-a"}
		}},
		{name: "editor", spec: func(c marotte.TabSubject) marotte.OpenTab {
			return marotte.OpenTab{Kind: marotte.TabKindEditor, Ref: "/w/a.ts", Parent: c.ID}
		}},
		{name: "files", spec: func(marotte.TabSubject) marotte.OpenTab {
			return marotte.OpenTab{Kind: marotte.TabKindFiles, Ref: "/w"}
		}},
		{name: "git", spec: func(marotte.TabSubject) marotte.OpenTab { return marotte.OpenTab{Kind: marotte.TabKindGit} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newTestStore(t)
			withClock(s)
			chat := mustOpen(t, s, chatSpec("c-a"))
			other := mustOpen(t, s, tc.spec(chat))
			_, version, err := s.Close(t.Context(), other.ID, nil, map[string]RecentFacts{"c-a": {Name: "Alpha"}}, nil)
			if err != nil || version == 0 {
				t.Fatalf("Close(%s) = (v%d, %v), want a committed close", tc.name, version, err)
			}
			if recent := s.Recent(); len(recent) != 0 {
				t.Errorf("Recent() after closing a %s tab = %+v, want nothing: c-a keeps its tab", tc.name, recent)
			}
		})
	}
}

func TestClose_AnUnlistedChatIsNotListed(t *testing.T) {
	s, _ := newTestStore(t)
	withClock(s)
	parent := mustOpen(t, s, chatSpec("c-parent"))
	mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-fork", Parent: parent.ID})

	if _, _, err := s.Close(t.Context(), parent.ID, []string{"c-parent"}, nil, nil); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := recentRefs(s.Recent()); !slices.Equal(got, []string{"c-fork"}) {
		t.Errorf("Recent() = %v, want only c-fork: c-parent was unlisted", got)
	}
}

func TestClose_ASubtreeListsEachChatInTabOrderAtTheHead(t *testing.T) {
	s, _ := newTestStore(t)
	clock := withClock(s)
	closedChat(t, s, "c-older")
	clock.advance(time.Minute)
	parent := mustOpen(t, s, chatSpec("c-parent"))
	mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-fork", Parent: parent.ID})
	mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindEditor, Ref: "/w/a.ts", Parent: parent.ID})

	mustClose(t, s, parent.ID, map[string]RecentFacts{"c-parent": {Name: "Parent"}, "c-fork": {Name: "Fork"}})
	recent := s.Recent()
	if got := recentRefs(recent); !slices.Equal(got, []string{"c-parent", "c-fork", "c-older"}) {
		t.Fatalf("Recent() = %v, want the subtree's chats in tab order ahead of the older close", got)
	}
	if recent[1].Name != "Fork" || recent[1].ClosedAt != clock.at.UnixMilli() {
		t.Errorf("the fork's entry = %+v, want its own name and the close's time", recent[1])
	}
}

func TestClose_ASecondCloseOfAChatReplacesItsEntry(t *testing.T) {
	s, _ := newTestStore(t)
	clock := withClock(s)
	closedChat(t, s, "c-a")
	clock.advance(time.Minute)
	closedChat(t, s, "c-b")
	clock.advance(time.Minute)
	closedChat(t, s, "c-a")

	recent := s.Recent()
	if got := recentRefs(recent); !slices.Equal(got, []string{"c-a", "c-b"}) {
		t.Fatalf("Recent() = %v, want one entry for c-a, at the head", got)
	}
	if recent[0].ClosedAt != clock.at.UnixMilli() {
		t.Errorf("c-a closed_at = %d, want the second close's %d", recent[0].ClosedAt, clock.at.UnixMilli())
	}
}

func TestClose_TheEleventhEntryDropsTheOldest(t *testing.T) {
	s, _ := newTestStore(t)
	clock := withClock(s)
	for i := range maxRecent + 1 {
		closedChat(t, s, "c-"+strconv.Itoa(i))
		clock.advance(time.Second)
	}
	got := recentRefs(s.Recent())
	if len(got) != maxRecent || got[0] != "c-10" || slices.Contains(got, "c-0") {
		t.Errorf("Recent() = %v, want %d entries headed by c-10 and without c-0", got, maxRecent)
	}
}

func TestRecent_TheBoundsAreTheProductsNumbers(t *testing.T) {
	if RecentHold != 168*time.Hour || maxRecent != 10 {
		t.Errorf("RecentHold, maxRecent = %v, %d, want 168h and 10", RecentHold, maxRecent)
	}
}

func TestRecent_ExpiresOnlyInsideARealChange(t *testing.T) {
	type fixture struct {
		s     *Store
		clock *testClock
		open  marotte.TabSubject
		other marotte.TabSubject
	}
	setup := func(t *testing.T) fixture {
		s, _ := newTestStore(t)
		clock := withClock(s)
		open := mustOpen(t, s, chatSpec("c-open"))
		other := mustOpen(t, s, chatSpec("c-other"))
		closedChat(t, s, "c-a")
		clock.advance(testWindow)
		return fixture{s: s, clock: clock, open: open, other: other}
	}
	noops := []struct {
		name string
		do   func(t *testing.T, f fixture) (uint64, error)
	}{
		{name: "open of a tab already open", do: func(t *testing.T, f fixture) (uint64, error) {
			_, _, v, err := f.s.Open(t.Context(), chatSpec("c-open"), nil)
			return v, err
		}},
		{name: "seen not past the stored one", do: func(t *testing.T, f fixture) (uint64, error) {
			return f.s.SetSeen(t.Context(), f.open.ID, 0)
		}},
		{name: "pin to the flag it has", do: func(t *testing.T, f fixture) (uint64, error) {
			return f.s.SetPinned(t.Context(), f.open.ID, false, nil)
		}},
		{name: "reorder to the same order", do: func(t *testing.T, f fixture) (uint64, error) {
			return f.s.Reorder(t.Context(), []string{f.open.ID, f.other.ID})
		}},
	}
	for _, tc := range noops {
		t.Run("no-op "+strings.ReplaceAll(tc.name, " ", "-"), func(t *testing.T) {
			f := setup(t)
			_, before := f.s.List()
			v, err := tc.do(t, f)
			if err != nil || v != before {
				t.Errorf("%s = (v%d, %v), want version %d unchanged", tc.name, v, err, before)
			}
			if got := recentRefs(f.s.Recent()); !slices.Equal(got, []string{"c-a"}) {
				t.Errorf("Recent() after a no-op %s = %v, want c-a still listed: only a change or the runner drops it", tc.name, got)
			}
		})
	}

	changes := []struct {
		name string
		do   func(t *testing.T, f fixture) (uint64, error)
	}{
		{name: "open of a new tab", do: func(t *testing.T, f fixture) (uint64, error) {
			_, _, v, err := f.s.Open(t.Context(), chatSpec("c-new"), nil)
			return v, err
		}},
		{name: "seen advanced", do: func(t *testing.T, f fixture) (uint64, error) { return f.s.SetSeen(t.Context(), f.open.ID, 3) }},
		{name: "pin", do: func(t *testing.T, f fixture) (uint64, error) { return f.s.SetPinned(t.Context(), f.open.ID, true, nil) }},
		{name: "reorder", do: func(t *testing.T, f fixture) (uint64, error) {
			return f.s.Reorder(t.Context(), []string{f.other.ID, f.open.ID})
		}},
		{name: "reparent", do: func(t *testing.T, f fixture) (uint64, error) {
			return f.s.Reparent(t.Context(), f.other.ID, f.open.ID)
		}},
	}
	for _, tc := range changes {
		t.Run("change "+strings.ReplaceAll(tc.name, " ", "-"), func(t *testing.T) {
			f := setup(t)
			_, before := f.s.List()
			v, err := tc.do(t, f)
			if err != nil || v != before+1 {
				t.Errorf("%s = (v%d, %v), want version %d", tc.name, v, err, before+1)
			}
			if recent := f.s.Recent(); len(recent) != 0 {
				t.Errorf("Recent() after a %s past the window = %+v, want the expired entry dropped in the same version", tc.name, recent)
			}
		})
	}

	t.Run("a change one millisecond inside the window keeps the entry", func(t *testing.T) {
		f := setup(t)
		f.clock.advance(-time.Millisecond)
		if _, err := f.s.SetPinned(t.Context(), f.open.ID, true, nil); err != nil {
			t.Fatalf("SetPinned: %v", err)
		}
		if got := recentRefs(f.s.Recent()); !slices.Equal(got, []string{"c-a"}) {
			t.Errorf("Recent() = %v, want c-a kept until closed_at + the window", got)
		}
	})
}

func TestRecent_RealChangesInsideTheWindowLeaveTheList(t *testing.T) {
	s, _ := newTestStore(t)
	withClock(s)
	a := mustOpen(t, s, chatSpec("c-open"))
	b := mustOpen(t, s, chatSpec("c-other"))
	closedChat(t, s, "c-a")
	want := s.Recent()

	steps := []func() error{
		func() error { _, err := s.Reorder(t.Context(), []string{b.ID, a.ID}); return err },
		func() error { _, err := s.SetPinned(t.Context(), a.ID, true, nil); return err },
		func() error { _, err := s.SetSeen(t.Context(), a.ID, 7); return err },
		func() error { _, err := s.Reparent(t.Context(), b.ID, a.ID); return err },
	}
	for i, step := range steps {
		if err := step(); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	if got := s.Recent(); !slices.Equal(got, want) {
		t.Errorf("Recent() after a reorder, pin, ack and reparent = %+v, want %+v unchanged", got, want)
	}
}

func TestExpireRecent_DropsWithAVersionOfItsOwn(t *testing.T) {
	s, db := newTestStore(t)
	clock := withClock(s)
	closedChat(t, s, "c-old")
	clock.advance(time.Hour)
	closedChat(t, s, "c-new")
	_, before := s.List()

	clock.advance(testWindow - time.Hour)
	v, err := s.ExpireRecent(t.Context())
	if err != nil || v != before+1 {
		t.Fatalf("ExpireRecent at c-old's expiry = (v%d, %v), want version %d", v, err, before+1)
	}
	if got := recentRefs(s.Recent()); !slices.Equal(got, []string{"c-new"}) {
		t.Errorf("Recent() = %v, want only c-new", got)
	}
	if doc := saved(t, db); !slices.Equal(recentRefs(doc.Recent), []string{"c-new", "c-old"}) {
		t.Errorf("saved recent %v, want both still held at %d", recentRefs(doc.Recent), v)
	}

	again, err := s.ExpireRecent(t.Context())
	if err != nil || again != v {
		t.Errorf("ExpireRecent with nothing expired = (v%d, %v), want version %d unchanged", again, err, v)
	}
}

func TestOpen_ConsumesTheEntryInTheSameVersion(t *testing.T) {
	s, db := newTestStore(t)
	withClock(s)
	closedChat(t, s, "c-a")
	closedChat(t, s, "c-b")
	_, before := s.List()

	_, created, v, err := s.Open(t.Context(), chatSpec("c-a"), nil)
	if err != nil || !created || v != before+1 {
		t.Fatalf("Open(c-a) = (created %v, v%d, %v), want a new tab at version %d", created, v, err, before+1)
	}
	if got := recentRefs(s.Recent()); !slices.Equal(got, []string{"c-b"}) {
		t.Errorf("Recent() after reopening c-a = %v, want only c-b", got)
	}
	if doc := saved(t, db); len(doc.Recent) != 1 || doc.Recent[0].Ref != "c-b" {
		t.Errorf("saved recent %+v, want only c-b in the open's own write (version %d)", doc.Recent, v)
	}
}

func TestOpen_RestoresPinnedOnlyAtTopLevel(t *testing.T) {
	closedPinned := func(t *testing.T) *Store {
		t.Helper()
		s, _ := newTestStore(t)
		withClock(s)
		tab := mustOpen(t, s, chatSpec("c-a"))
		if _, err := s.SetPinned(t.Context(), tab.ID, true, nil); err != nil {
			t.Fatalf("Setup: SetPinned: %v", err)
		}
		mustClose(t, s, tab.ID, nil)
		return s
	}

	t.Run("top level is pinned", func(t *testing.T) {
		s := closedPinned(t)
		if sub := mustOpen(t, s, chatSpec("c-a")); !sub.Pinned || sub.Parent != "" {
			t.Errorf("Open(c-a) = %+v, want a pinned top-level tab", sub)
		}
	})
	t.Run("under an open parent is a sub-tab, unpinned", func(t *testing.T) {
		s := closedPinned(t)
		parent := mustOpen(t, s, chatSpec("c-parent"))
		sub := mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-a", Parent: parent.ID})
		if sub.Pinned || sub.Parent != parent.ID {
			t.Errorf("Open(c-a under c-parent) = %+v, want an unpinned sub-tab", sub)
		}
		if len(s.Recent()) != 0 {
			t.Errorf("Recent() = %+v, want the entry consumed", s.Recent())
		}
	})
	t.Run("under a parent not open is promoted and pinned", func(t *testing.T) {
		s := closedPinned(t)
		sub := mustOpen(t, s, marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-a", Parent: "t-gone"})
		if !sub.Pinned || sub.Parent != "" {
			t.Errorf("Open(c-a under a closed parent) = %+v, want a pinned top-level tab", sub)
		}
	})
	t.Run("an unpinned entry opens unpinned", func(t *testing.T) {
		s, _ := newTestStore(t)
		withClock(s)
		closedChat(t, s, "c-a")
		if sub := mustOpen(t, s, chatSpec("c-a")); sub.Pinned {
			t.Errorf("Open(c-a) = %+v, want unpinned", sub)
		}
	})
}

func TestOpen_LeavesTheListForOtherSubjects(t *testing.T) {
	cases := []struct {
		name string
		spec marotte.OpenTab
	}{
		{name: "an editor whose ref is a listed chat id", spec: marotte.OpenTab{Kind: marotte.TabKindEditor, Ref: "c-a"}},
		{name: "a run whose ref is a listed chat id", spec: marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "c-a"}},
		{name: "a chat that is not listed", spec: chatSpec("c-other")},
	}
	for _, tc := range cases {
		t.Run(strings.ReplaceAll(tc.name, " ", "-"), func(t *testing.T) {
			s, _ := newTestStore(t)
			withClock(s)
			closedChat(t, s, "c-a")
			mustOpen(t, s, tc.spec)
			if got := recentRefs(s.Recent()); !slices.Equal(got, []string{"c-a"}) {
				t.Errorf("Recent() after opening %s = %v, want c-a still listed", tc.name, got)
			}
		})
	}
}

func TestOpen_RefusedAtTheLimitLeavesTheList(t *testing.T) {
	s, _ := newTestStore(t)
	withClock(s)
	closedChat(t, s, "c-a")
	for i := range MaxOpenTabs {
		mustOpen(t, s, chatSpec("c-fill-"+strconv.Itoa(i)))
	}
	_, before := s.List()

	_, _, v, err := s.Open(t.Context(), chatSpec("c-a"), nil)
	if err == nil || v != 0 {
		t.Fatalf("Open(c-a) at %d tabs = (v%d, %v), want ErrTooMany", MaxOpenTabs, v, err)
	}
	if got := recentRefs(s.Recent()); !slices.Equal(got, []string{"c-a"}) {
		t.Errorf("Recent() after a refused open = %v, want c-a still listed", got)
	}
	if _, after := s.List(); after != before {
		t.Errorf("version %d -> %d after a refused open, want no bump", before, after)
	}
}

func TestForget_DropsAnEntryAndBumpsOnlyWhenThereWasOne(t *testing.T) {
	s, db := newTestStore(t)
	withClock(s)
	closedChat(t, s, "c-a")
	closedChat(t, s, "c-b")
	_, before := s.List()

	v, err := s.Forget(t.Context(), "c-a", nil)
	if err != nil || v != before+1 {
		t.Fatalf("Forget(c-a) = (v%d, %v), want version %d", v, err, before+1)
	}
	if got := recentRefs(s.Recent()); !slices.Equal(got, []string{"c-b"}) {
		t.Errorf("Recent() after Forget(c-a) = %v, want only c-b", got)
	}
	if doc := saved(t, db); len(doc.Recent) != 1 {
		t.Errorf("saved recent %+v, want only c-b at %d", doc.Recent, v)
	}

	again, err := s.Forget(t.Context(), "c-a", nil)
	if err != nil || again != v {
		t.Errorf("Forget(c-a) again = (v%d, %v), want version %d unchanged", again, err, v)
	}
}

func TestSnapshot_ReturnsTabsRecentAndVersionTogether(t *testing.T) {
	s, _ := newTestStore(t)
	withClock(s)
	open := mustOpen(t, s, chatSpec("c-open"))
	closedChat(t, s, "c-a")

	tabs, recent, version := s.Snapshot()
	listed, listedVersion := s.List()
	if !slices.Equal(idsOf(tabs), []string{open.ID}) || !slices.Equal(idsOf(listed), idsOf(tabs)) {
		t.Errorf("Snapshot() tabs = %v, want [%s]", idsOf(tabs), open.ID)
	}
	if !slices.Equal(recentRefs(recent), []string{"c-a"}) || version != listedVersion {
		t.Errorf("Snapshot() = (recent %v, v%d), want ([c-a], v%d)", recentRefs(recent), version, listedVersion)
	}
	recent[0].Name = "forged"
	if s.Recent()[0].Name == "forged" {
		t.Error("a caller's edit of Snapshot's recent reached the store")
	}
}

// TestSnapshot_PairsTheListsWithTheirOwnVersion runs open-then-close cycles: at version v the
// store holds v%2 tabs and min(v/2, maxRecent) entries, so any other pairing is a torn read.
func TestSnapshot_PairsTheListsWithTheirOwnVersion(t *testing.T) {
	const (
		cycles  = 20
		readers = 4
	)
	s, _ := newTestStore(t)
	done := make(chan struct{})

	var wg sync.WaitGroup
	wg.Go(func() {
		defer close(done)
		for i := range cycles {
			sub, _, _, err := s.Open(t.Context(), chatSpec("c-"+strconv.Itoa(i)), nil)
			if err != nil {
				t.Errorf("Open: %v", err)
				return
			}
			if _, _, err := s.Close(t.Context(), sub.ID, nil, nil, nil); err != nil {
				t.Errorf("Close: %v", err)
				return
			}
		}
	})
	for range readers {
		wg.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
				}
				tabs, recent, v := s.Snapshot()
				if uint64(len(tabs)) != v%2 || uint64(len(recent)) != min(v/2, maxRecent) {
					t.Errorf("Snapshot() = %d tabs, %d entries at version %d, want %d and %d",
						len(tabs), len(recent), v, v%2, min(v/2, maxRecent))
					return
				}
			}
		})
	}
	wg.Wait()
}

func TestNewStore_RoundTripsTheRecentList(t *testing.T) {
	s, db := newTestStore(t)
	clock := withClock(s)
	tab := mustOpen(t, s, chatSpec("c-a"))
	if _, err := s.SetPinned(t.Context(), tab.ID, true, nil); err != nil {
		t.Fatalf("Setup: SetPinned: %v", err)
	}
	mustClose(t, s, tab.ID, map[string]RecentFacts{"c-a": {Name: "Alpha"}})
	if err := db.PutHead(t.Context(), "c-a", 1, []byte(`{"name":"Alpha"}`)); err != nil {
		t.Fatal(err)
	}
	clock.advance(time.Second)
	closedChat(t, s, "c-b")
	want := s.Recent()

	reopened := again(t, db, testWindow)
	if got := reopened.Recent(); !slices.Equal(got, want) {
		t.Errorf("Recent() after a restart = %+v, want %+v", got, want)
	}
}

func TestNewStore_ShowsTheHeldEntriesInsideItsWindow(t *testing.T) {
	now := time.Now()
	ago := func(ref string, d time.Duration) marotte.RecentClose {
		return marotte.RecentClose{Ref: ref, ClosedAt: now.Add(-d).UnixMilli()}
	}
	db := testsupport.ChatDB(t, t.TempDir())
	held := []marotte.RecentClose{
		ago("c-1h", time.Hour), ago("c-12h", 12*time.Hour), ago("c-30h", 30*time.Hour), ago("c-200h", 200*time.Hour),
	}
	if err := db.Save(t.Context(), func(ctx context.Context, c *store.Change) error {
		for _, e := range held {
			if err := c.PutHead(ctx, e.Ref, 1, []byte(`{}`)); err != nil {
				return err
			}
		}
		return c.PutTabs(ctx, nil, held)
	}); err != nil {
		t.Fatal(err)
	}

	day := again(t, db, 24*time.Hour)
	if got := recentRefs(day.Recent()); !slices.Equal(got, []string{"c-1h", "c-12h"}) {
		t.Errorf("Recent() under 24h = %v, want [c-1h c-12h]", got)
	}

	threeDays := again(t, db, 72*time.Hour)
	if got := recentRefs(threeDays.Recent()); !slices.Equal(got, []string{"c-1h", "c-12h", "c-30h"}) {
		t.Errorf("Recent() of the same file under 72h = %v, want [c-1h c-12h c-30h]", got)
	}
	mustOpen(t, threeDays, chatSpec("c-other"))
	if got := recentRefs(saved(t, db).Recent); !slices.Equal(got, []string{"c-1h", "c-12h", "c-30h"}) {
		t.Errorf("the database recent after the next write = %v, want the entry past the hold gone", got)
	}
}

func TestSetRecentWindow_NarrowsAndWidensFromWhatTheStoreHolds(t *testing.T) {
	s, db := newTestStore(t)
	clock := withClock(s)
	closedChat(t, s, "c-30h")
	clock.advance(20 * time.Hour)
	closedChat(t, s, "c-10h")
	clock.advance(9 * time.Hour)
	closedChat(t, s, "c-1h")
	clock.advance(time.Hour)
	all := []string{"c-1h", "c-10h", "c-30h"}
	if got := recentRefs(s.Recent()); !slices.Equal(got, []string{"c-1h", "c-10h"}) {
		t.Fatalf("Setup: Recent() under 24h = %v, want [c-1h c-10h]", got)
	}
	_, before := s.List()

	narrow, err := s.SetRecentWindow(t.Context(), 6*time.Hour)
	if err != nil || narrow != before+1 {
		t.Fatalf("SetRecentWindow(6h) = (v%d, %v), want version %d", narrow, err, before+1)
	}
	if got := recentRefs(s.Recent()); !slices.Equal(got, []string{"c-1h"}) {
		t.Errorf("Recent() under 6h = %v, want [c-1h]", got)
	}
	if doc := saved(t, db); !slices.Equal(recentRefs(doc.Recent), all) {
		t.Errorf("saved recent %v after narrowing, want %v at %d", recentRefs(doc.Recent), all, narrow)
	}

	wide, err := s.SetRecentWindow(t.Context(), 72*time.Hour)
	if err != nil || wide != narrow+1 {
		t.Fatalf("SetRecentWindow(72h) = (v%d, %v), want version %d", wide, err, narrow+1)
	}
	_, recent, version := s.Snapshot()
	if got := recentRefs(recent); !slices.Equal(got, all) || version != wide {
		t.Errorf("Snapshot() under 72h = (%v, v%d), want (%v, v%d)", got, version, all, wide)
	}
	if doc := saved(t, db); !slices.Equal(recentRefs(doc.Recent), all) {
		t.Errorf("saved recent %v after widening, want %v at %d", recentRefs(doc.Recent), all, wide)
	}

	if again, err := s.SetRecentWindow(t.Context(), 72*time.Hour); err != nil || again != wide {
		t.Errorf("SetRecentWindow(72h) again = (v%d, %v), want version %d unchanged", again, err, wide)
	}
}

func TestRecentExpiry_IsTheOldestShownCloseAndTheWindow(t *testing.T) {
	s, _ := newTestStore(t)
	clock := withClock(s)
	if at, ok := s.RecentExpiry(); ok {
		t.Errorf("RecentExpiry() on an empty list = (%v, true), want false", at)
	}
	closedChat(t, s, "c-old")
	oldAt := clock.at
	clock.advance(time.Hour)
	closedChat(t, s, "c-new")
	newAt := clock.at

	if at, ok := s.RecentExpiry(); !ok || !at.Equal(oldAt.Add(testWindow)) {
		t.Errorf("RecentExpiry() = (%v, %v), want (%v, true): c-old's close plus the window", at, ok, oldAt.Add(testWindow))
	}
	if _, err := s.SetRecentWindow(t.Context(), 6*time.Hour); err != nil {
		t.Fatalf("SetRecentWindow(6h): %v", err)
	}
	if at, ok := s.RecentExpiry(); !ok || !at.Equal(oldAt.Add(6*time.Hour)) {
		t.Errorf("RecentExpiry() under 6h = (%v, %v), want (%v, true)", at, ok, oldAt.Add(6*time.Hour))
	}
	clock.advance(5 * time.Hour)
	if _, err := s.ExpireRecent(t.Context()); err != nil {
		t.Fatalf("ExpireRecent: %v", err)
	}
	if at, ok := s.RecentExpiry(); !ok || !at.Equal(newAt.Add(6*time.Hour)) {
		t.Errorf("RecentExpiry() once c-old is hidden = (%v, %v), want (%v, true): the oldest SHOWN close", at, ok, newAt.Add(6*time.Hour))
	}
}

// ClosedAt is wall-clock time, so a clock stepped back between two closes leaves an older close at the head.
func TestRecentExpiry_IsTheOldestCloseWhereverItIsListed(t *testing.T) {
	s, _ := newTestStore(t)
	clock := withClock(s)
	closedChat(t, s, "c-new")
	clock.advance(-2 * time.Hour)
	olderAt := clock.at
	closedChat(t, s, "c-older")
	if got := recentRefs(s.Recent()); !slices.Equal(got, []string{"c-older", "c-new"}) {
		t.Fatalf("Recent() = %v, want c-older at the head", got)
	}

	if at, ok := s.RecentExpiry(); !ok || !at.Equal(olderAt.Add(testWindow)) {
		t.Errorf("RecentExpiry() = (%v, %v), want (%v, true): c-older's close plus the window", at, ok, olderAt.Add(testWindow))
	}
}

func TestExpireRecent_HidesAnEntryAndKeepsItInTheFile(t *testing.T) {
	s, db := newTestStore(t)
	clock := withClock(s)
	clock.advance(-30 * time.Hour)
	closedChat(t, s, "c-a")
	_, before := s.List()

	clock.advance(testWindow)
	v, err := s.ExpireRecent(t.Context())
	if err != nil || v != before+1 {
		t.Fatalf("ExpireRecent at the window's end = (v%d, %v), want version %d", v, err, before+1)
	}
	if recent := s.Recent(); len(recent) != 0 {
		t.Errorf("Recent() = %v, want nothing shown", recentRefs(recent))
	}
	if doc := saved(t, db); !slices.Equal(recentRefs(doc.Recent), []string{"c-a"}) {
		t.Errorf("saved recent %v, want c-a still held at %d", recentRefs(doc.Recent), v)
	}

	day := again(t, db, testWindow)
	if recent := day.Recent(); len(recent) != 0 {
		t.Errorf("Recent() after a restart under %v of a close 30h old = %v, want nothing", testWindow, recentRefs(recent))
	}
	threeDays := again(t, db, 72*time.Hour)
	if got := recentRefs(threeDays.Recent()); !slices.Equal(got, []string{"c-a"}) {
		t.Errorf("Recent() after a restart under 72h = %v, want c-a shown again", got)
	}
}
