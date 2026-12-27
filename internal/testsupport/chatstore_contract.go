package testsupport

import (
	"context"
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// ChatStoreContract is the subject of ChatStoreContractTest: the 5 HEADER methods this suite
// exercises. Log operations are the real store's alone; the fakes hold headers only. SetDraft
// is here for its version contract only.
type ChatStoreContract interface {
	Lookup(ctx context.Context, id marotte.ChatID) (*marotte.Chat, bool, error)
	List(ctx context.Context) ([]marotte.ChatHeader, error)
	Mutate(ctx context.Context, id marotte.ChatID, mutate func(c *marotte.Chat, exists bool) bool) (string, error)
	Delete(ctx context.Context, id marotte.ChatID, record marotte.RecordID) (sessionChain []string, err error)
	SetDraft(ctx context.Context, id marotte.ChatID, text string) (*marotte.ComposerState, error)
	SuggestDraft(ctx context.Context, id marotte.ChatID, text, source string) (*marotte.ComposerState, bool, error)
}

// ChatStoreContractTest exercises the behaviour any chat store must hold, against fakes and
// the real store; each behaviour is its own helper.
func ChatStoreContractTest(t *testing.T, newStore func(t *testing.T) ChatStoreContract) {
	t.Helper()

	t.Run("Lookup_missing_returns_false", func(t *testing.T) { testLookupMissingReturnsFalse(t, newStore(t)) })
	t.Run("Lookup_returns_an_independent_copy", func(t *testing.T) { testLookupReturnsIndependentCopy(t, newStore(t)) })
	t.Run("Mutate_creates_new_chat", func(t *testing.T) { testMutateCreatesNewChat(t, newStore(t)) })
	t.Run("Mutate_updates_existing_chat", func(t *testing.T) { testMutateUpdatesExistingChat(t, newStore(t)) })
	t.Run("Mutate_noop_when_false_returned", func(t *testing.T) { testMutateNoopWhenFalseReturned(t, newStore(t)) })
	t.Run("Mutate_noop_when_nothing_changed", func(t *testing.T) { testMutateNoopWhenNothingChanged(t, newStore(t)) })
	t.Run("Mutate_returns_a_version_that_moves_per_save", func(t *testing.T) {
		testMutateVersionMovesPerSave(t, newStore(t))
	})
	t.Run("SetDraft_fills_ComposerState_Version", func(t *testing.T) { testSetDraftFillsVersion(t, newStore(t)) })
	t.Run("SuggestDraft_fills_only_an_empty_draft", func(t *testing.T) { testSuggestDraftFillsOnlyAnEmptyDraft(t, newStore(t)) })
	t.Run("Delete_removes_chat", func(t *testing.T) { testDeleteRemovesChat(t, newStore(t)) })
	t.Run("List_returns_created_chats", func(t *testing.T) { testListReturnsCreatedChats(t, newStore(t)) })
}

func testLookupMissingReturnsFalse(t *testing.T, s ChatStoreContract) {
	t.Helper()
	_, ok, err := s.Lookup(context.Background(), "nonexistent")
	if ok || err != nil {
		t.Errorf("Lookup(missing) = %v, %v; want false, nil (a missing record is not an error)", ok, err)
	}
}

// testLookupReturnsIndependentCopy pins that a Lookup result shares nothing with the stored record
// (or Mutate is not the only write path), on a scalar and a slice field.
func testLookupReturnsIndependentCopy(t *testing.T, s ChatStoreContract) {
	t.Helper()
	const tampered = "tampered"
	ctx := context.Background()
	_, _ = s.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "keep"
		c.Attachments = []string{"a.txt"}
		return true
	})

	got, ok, _ := s.Lookup(ctx, "c1")
	if !ok {
		t.Fatal("Lookup returned false for a chat that was just created")
	}
	if len(got.Attachments) != 1 {
		t.Fatalf("fixture did not store what this case mutates: %+v", got.Attachments)
	}
	got.Name = tampered
	got.Attachments[0] = tampered
	got.Attachments = append(got.Attachments, "b.txt")

	after, _, _ := s.Lookup(ctx, "c1")
	if after.Name != "keep" {
		t.Errorf("Chat.Name = %q after a caller edited a Lookup result, want %q", after.Name, "keep")
	}
	if len(after.Attachments) != 1 || after.Attachments[0] != "a.txt" {
		t.Errorf("Chat.Attachments = %v after a caller edited a Lookup result, want [a.txt]", after.Attachments)
	}
}

func testMutateCreatesNewChat(t *testing.T, s ChatStoreContract) {
	t.Helper()
	_, err := s.Mutate(context.Background(), "c1", func(c *marotte.Chat, exists bool) bool {
		if exists {
			t.Error("exists should be false for new chat")
		}
		c.Name = "hello"
		return true
	})
	if err != nil {
		t.Fatalf("Mutate: %v", err)
	}
	c, ok, _ := s.Lookup(context.Background(), "c1")
	if !ok {
		t.Fatal("Lookup returned false after Mutate create")
	}
	if c.Name != "hello" {
		t.Errorf("Name = %q, want hello", c.Name)
	}
}

func testMutateUpdatesExistingChat(t *testing.T, s ChatStoreContract) {
	t.Helper()
	_, _ = s.Mutate(context.Background(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "first"
		return true
	})
	_, _ = s.Mutate(context.Background(), "c1", func(c *marotte.Chat, exists bool) bool {
		if !exists {
			t.Error("exists should be true for existing chat")
		}
		c.Name = "second"
		return true
	})
	c, _, _ := s.Lookup(context.Background(), "c1")
	if c.Name != "second" {
		t.Errorf("Name = %q, want second", c.Name)
	}
}

func testMutateNoopWhenFalseReturned(t *testing.T, s ChatStoreContract) {
	t.Helper()
	_, _ = s.Mutate(context.Background(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "created"
		return true
	})
	_, _ = s.Mutate(context.Background(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "should-not-persist"
		return false
	})
	c, _, _ := s.Lookup(context.Background(), "c1")
	if c.Name != "created" {
		t.Errorf("Name = %q, want created (mutate returned false)", c.Name)
	}
}

func testDeleteRemovesChat(t *testing.T, s ChatStoreContract) {
	t.Helper()
	_, _ = s.Mutate(context.Background(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "doomed"
		c.RecordSession("s1")
		c.RecordSession("s2")
		return true
	})
	c, _, _ := s.Lookup(context.Background(), "c1")
	chain, err := s.Delete(context.Background(), "c1", c.Record)
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if want := []string{"s1", "s2"}; !slices.Equal(chain, want) {
		t.Errorf("Delete(c1) chain = %v, want the removed record's %v", chain, want)
	}
	_, ok, _ := s.Lookup(context.Background(), "c1")
	if ok {
		t.Error("Lookup returned true after Delete")
	}
}

func testListReturnsCreatedChats(t *testing.T, s ChatStoreContract) {
	t.Helper()
	_, _ = s.Mutate(context.Background(), "a", func(c *marotte.Chat, _ bool) bool {
		c.Name = "alpha"
		return true
	})
	_, _ = s.Mutate(context.Background(), "b", func(c *marotte.Chat, _ bool) bool {
		c.Name = "beta"
		return true
	})
	headers, err := s.List(context.Background())
	if err != nil {
		t.Fatalf("List error = %v, want nil", err)
	}
	if len(headers) != 2 {
		t.Fatalf("List len = %d, want 2", len(headers))
	}
}

// testMutateNoopWhenNothingChanged pins that a mutator which leaves an existing chat as it was saves
// nothing: no version, so no event, and no new UpdatedAt.
func testMutateNoopWhenNothingChanged(t *testing.T, s ChatStoreContract) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "same"
		return true
	}); err != nil {
		t.Fatalf("Setup: Mutate: %v", err)
	}
	saved, _, err := s.Lookup(ctx, "c1")
	if err != nil || saved == nil {
		t.Fatalf("Setup: Lookup = (%v, %v)", saved, err)
	}
	version, err := s.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "same"
		return true
	})
	if err != nil {
		t.Fatalf("Mutate: %v", err)
	}
	if version != "" {
		t.Errorf("an unchanged save returned version %q, want \"\"", version)
	}
	if again, _, _ := s.Lookup(ctx, "c1"); again == nil || again.UpdatedAt != saved.UpdatedAt {
		t.Errorf("an unchanged save moved UpdatedAt from %d to %+v", saved.UpdatedAt, again)
	}
}

// testMutateVersionMovesPerSave pins the `chat` version contract every store
// and double must hold: a saved mutation returns a non-empty version that
// differs from the previous save's, and a declined mutator returns "".
func testMutateVersionMovesPerSave(t *testing.T, s ChatStoreContract) {
	t.Helper()
	first, err := s.Mutate(context.Background(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "one"
		return true
	})
	if err != nil {
		t.Fatalf("Mutate: %v", err)
	}
	if first == "" {
		t.Fatal("a saved Mutate returned an empty version")
	}
	second, err := s.Mutate(context.Background(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "two"
		return true
	})
	if err != nil {
		t.Fatalf("second Mutate: %v", err)
	}
	if second == "" || second == first {
		t.Errorf("second Mutate returned %q after %q, want a different non-empty version", second, first)
	}
	declined, err := s.Mutate(context.Background(), "c1", func(*marotte.Chat, bool) bool { return false })
	if err != nil {
		t.Fatalf("declined Mutate: %v", err)
	}
	if declined != "" {
		t.Errorf("a declined Mutate returned %q, want \"\"", declined)
	}
}

// testSetDraftFillsVersion pins that the composer write mints a `chat` version
// onto the returned state, so the draft_changed broadcast has a stamp under
// the real store and both doubles alike.
func testSetDraftFillsVersion(t *testing.T, s ChatStoreContract) {
	t.Helper()
	if _, err := s.Mutate(context.Background(), "c1", func(*marotte.Chat, bool) bool { return true }); err != nil {
		t.Fatalf("Setup: Mutate: %v", err)
	}
	state, err := s.SetDraft(context.Background(), "c1", "draft")
	if err != nil || state == nil {
		t.Fatalf("SetDraft = (%v, %v), want a state", state, err)
	}
	if state.Version == "" {
		t.Error("ComposerState.Version is empty after a composer write")
	}
	again, err := s.SetDraft(context.Background(), "c1", "draft two")
	if err != nil || again == nil {
		t.Fatalf("second SetDraft = (%v, %v), want a state", again, err)
	}
	if again.Version == state.Version {
		t.Errorf("second composer write returned version %q, same as the first", again.Version)
	}
}

// testSuggestDraftFillsOnlyAnEmptyDraft pins the compare-and-set an app's suggestion relies on: another device's
// saved draft is never replaced, and an edit clears the source.
func testSuggestDraftFillsOnlyAnEmptyDraft(t *testing.T, s ChatStoreContract) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.Mutate(ctx, "c1", func(*marotte.Chat, bool) bool { return true }); err != nil {
		t.Fatalf("Setup: Mutate: %v", err)
	}
	state, placed, err := s.SuggestDraft(ctx, "c1", "from the app", "weather")
	if err != nil || !placed || state == nil || state.Text != "from the app" || state.Source != "weather" || state.Version == "" {
		t.Fatalf("SuggestDraft on an empty draft = (%+v, %v, %v), want it placed with its source and a version", state, placed, err)
	}
	if _, again, againErr := s.SuggestDraft(ctx, "c1", "again", "files"); againErr != nil || again {
		t.Errorf("SuggestDraft over a draft = (%v, %v), want not placed", again, againErr)
	}
	edited, err := s.SetDraft(ctx, "c1", "from the app, edited")
	if err != nil || edited == nil || edited.Source != "" {
		t.Errorf("SetDraft after a suggestion = (%+v, %v), want the source cleared", edited, err)
	}
}
