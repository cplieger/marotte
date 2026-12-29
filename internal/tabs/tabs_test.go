package tabs

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/testsupport"
)

func chatSpec(ref string) marotte.OpenTab {
	return marotte.OpenTab{Kind: marotte.TabKindChat, Ref: ref}
}

// newTestStore opens a store on a fresh database and returns both: what is saved is asked of the database.
func newTestStore(t *testing.T) (*Store, *store.DB) {
	t.Helper()
	db := testsupport.ChatDB(t, t.TempDir())
	return again(t, db, testWindow), db
}

// again is the store a next process opens on db.
func again(t *testing.T, db *store.DB, window time.Duration) *Store {
	t.Helper()
	s, err := NewStore(t.Context(), db, window)
	if err != nil {
		t.Fatalf("Setup: NewStore: %v", err)
	}
	return s
}

// document is what db holds: the durable half of "not lost from memory OR disk".
type document struct {
	Tabs   []marotte.TabSubject
	Recent []marotte.RecentClose
}

func saved(t *testing.T, db *store.DB) (doc document) {
	t.Helper()
	var err error
	if doc.Tabs, doc.Recent, err = db.Tabs(t.Context()); err != nil {
		t.Fatalf("Tabs: %v", err)
	}
	return doc
}

// mustOpen opens a tab and fails the test if it could not, so a case that is
// about something else does not spend three lines establishing its fixture.
func mustOpen(t *testing.T, s *Store, spec marotte.OpenTab) marotte.TabSubject {
	t.Helper()
	if spec.Kind == marotte.TabKindChat {
		if err := s.db.PutHead(t.Context(), spec.Ref, 1, []byte(`{}`)); err != nil {
			t.Fatalf("Setup: %v", err)
		}
	}
	sub, created, _, err := s.Open(t.Context(), spec, nil)
	if err != nil {
		t.Fatalf("Setup: Open(%+v): %v", spec, err)
	}
	if !created {
		t.Fatalf("Setup: Open(%+v) returned created=false; the fixture expected a new tab", spec)
	}
	return sub
}

func idsOf(tabs []marotte.TabSubject) []string {
	out := make([]string, 0, len(tabs))
	for _, t := range tabs {
		out = append(out, t.ID)
	}
	return out
}

func refsOf(tabs []marotte.TabSubject) []string {
	out := make([]string, 0, len(tabs))
	for _, t := range tabs {
		out = append(out, string(t.Kind)+":"+t.Ref)
	}
	return out
}

func TestNewStore_FirstRunIsEmptyAndSilent(t *testing.T) {
	s, _ := newTestStore(t)
	tabs, version := s.List()
	if len(tabs) != 0 || version != 0 {
		t.Errorf("List() on a fresh store = %d tabs at version %d, want 0 tabs at version 0", len(tabs), version)
	}
}

func TestStore_RoundTripsAcrossProcesses(t *testing.T) {
	first, db := newTestStore(t)
	a := mustOpen(t, first, chatSpec("c-a"))
	b := mustOpen(t, first, marotte.OpenTab{Kind: marotte.TabKindEditor, Ref: "/workspace/a.ts"})
	mustOpen(t, first, marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "wf_1", Parent: a.ID, Chat: "c-a"})
	if _, err := first.SetPinned(t.Context(), b.ID, true, nil); err != nil {
		t.Fatalf("Setup: SetPinned(%q, true): %v", b.ID, err)
	}
	want, _ := first.List()

	got, version := again(t, db, testWindow).List()

	if !slices.Equal(got, want) {
		t.Errorf("List() after a restart = %+v, want %+v", got, want)
	}
	if version != 0 {
		t.Errorf("version after a restart = %d, want 0: a page compares versions of one process only", version)
	}
	if len(want) != 3 || want[1].Chat != "c-a" || want[0].Chat != "c-a" {
		t.Errorf("the chat's tab and its run's = %+v, want both to keep the chat", want)
	}
}

// A save that fails changes nothing a reader sees, and the store goes on once it works again.
func TestStore_ASaveThatFailsLeavesNothingBehind(t *testing.T) {
	s, db := newTestStore(t)
	mustOpen(t, s, chatSpec("c-a"))
	before, was := s.List()
	refused := errors.New("disk full")
	fail := func(context.Context, func(context.Context, *store.Change) error) error { return refused }

	if _, _, version, err := s.Open(t.Context(), chatSpec("c-b"), fail); !errors.Is(err, refused) || version != 0 {
		t.Errorf("Open = version %d, %v; want the refusal and no version", version, err)
	}

	now, version := s.List()
	if doc := saved(t, db); !slices.Equal(now, before) || version != was || !slices.Equal(doc.Tabs, before) {
		t.Errorf("after the refusal: %+v at %d, saved %+v; want %+v at %d", now, version, doc.Tabs, before, was)
	}
	mustOpen(t, s, chatSpec("c-b"))
}

// What a caller saves beside the tabs lands with them, also when no tab changes.
func TestStore_ACommitHoldsTheTabsAndWhatBelongsToThem(t *testing.T) {
	s, db := newTestStore(t)
	with := func(ctx context.Context, write func(context.Context, *store.Change) error) error {
		return db.Save(ctx, func(ctx context.Context, c *store.Change) error {
			return errors.Join(c.PutHead(ctx, "c-a", 1, []byte(`{}`)), write(ctx, c))
		})
	}

	if _, created, version, err := s.Open(t.Context(), chatSpec("c-a"), with); err != nil || !created || version != 1 {
		t.Fatalf("Open = %v at %d, %v", created, version, err)
	}
	if _, found, err := db.Head(t.Context(), "c-a"); err != nil || !found {
		t.Errorf("the chat saved with its tab is there = %v, %v", found, err)
	}
	drop := func(ctx context.Context, write func(context.Context, *store.Change) error) error {
		return db.Save(ctx, func(ctx context.Context, c *store.Change) error {
			_, err := c.DropChat(ctx, "c-a")
			return errors.Join(err, write(ctx, c))
		})
	}
	if version, err := s.Forget(t.Context(), "c-a", drop); err != nil || version != 1 {
		t.Errorf("Forget of a chat with no line = %d, %v; want version 1 still", version, err)
	}
	if _, found, err := db.Head(t.Context(), "c-a"); err != nil || found {
		t.Errorf("the chat deleted beside a change of nothing is there = %v, %v", found, err)
	}
}

// TestNewID_IsOpaqueHexAndUnique pins 32 lowercase hex characters (the alphabet, not only the length).
func TestNewID_IsOpaqueHexAndUnique(t *testing.T) {
	const draws = 4096
	seen := make(map[string]struct{}, draws)
	for range draws {
		id := newID()
		if len(id) != 32 {
			t.Fatalf("newID() = %q, want 32 characters (16 bytes of hex)", id)
		}
		for i, r := range id {
			if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
				t.Fatalf("newID() = %q: byte %d is %q, want a lowercase hex digit", id, i, r)
			}
		}
		if _, dup := seen[id]; dup {
			t.Fatalf("newID() minted %q twice in %d draws", id, draws)
		}
		seen[id] = struct{}{}
	}
}

func TestErrorsAreComparableWithIs(t *testing.T) {
	s, _ := newTestStore(t)
	_, _, _, err := s.Open(t.Context(), marotte.OpenTab{Kind: "plan", Ref: "x"}, nil)
	if !errors.Is(err, ErrBadKind) {
		t.Errorf("Open with kind %q = %v, want ErrBadKind", "plan", err)
	}
}

// Tabs that could not be read are never written over: what a start that could not read them does changes nothing.
func TestStore_TabsNobodyReadAreNotWrittenOver(t *testing.T) {
	before, db := newTestStore(t)
	if _, _, _, err := before.Open(t.Context(), marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-kept"}, nil); err != nil {
		t.Fatal(err)
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	s, err := NewStore(ended, db, time.Hour)
	if err == nil {
		t.Fatal("Setup: the tabs were read")
	}

	_, _, _, openErr := s.Open(t.Context(), marotte.OpenTab{Kind: marotte.TabKindGit}, nil)

	if openErr == nil || s.Err() == nil {
		t.Errorf("Open = %v, Err = %v; want both to say why the tabs are not known", openErr, s.Err())
	}
	if open, _ := again(t, db, time.Hour).List(); len(open) != 1 || open[0].Ref != "c-kept" {
		t.Errorf("the saved tabs = %+v, want c-kept's alone", open)
	}
}
