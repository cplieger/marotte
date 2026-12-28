package chat

import (
	"context"
	"errors"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

func TestChatGone_TellsAFaultFromAnAbsence(t *testing.T) {
	s, _ := newTestStore(t)
	if _, err := s.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "A"; return true }); err != nil {
		t.Fatalf("Setup: seed c1: %v", err)
	}
	if _, err := s.Mutate(t.Context(), "c2", func(c *marotte.Chat, _ bool) bool { c.Name = "B"; return true }); err != nil {
		t.Fatalf("Setup: seed c2: %v", err)
	}
	if _, err := deleteCurrent(t, s, "c2"); err != nil {
		t.Fatalf("Setup: delete c2: %v", err)
	}

	for _, tc := range []struct {
		id   marotte.ChatID
		want bool
	}{{"c1", false}, {"c2", true}, {"never", true}} {
		if gone, err := s.ChatGone(t.Context(), tc.id); gone != tc.want || err != nil {
			t.Errorf("ChatGone(%s) = %v, %v; want %v, nil", tc.id, gone, err, tc.want)
		}
	}
	closeChats(t, s)
	if gone, err := s.ChatGone(t.Context(), "c1"); gone || err == nil {
		t.Errorf("ChatGone(c1) of a store that cannot be read = %v, %v; want false and the fault", gone, err)
	}
}

// A turn read that fails is an error, never a turn the log does not hold, which the digest
// answers as gone.
func TestTurnSeq_AnUnreadLogIsAnError(t *testing.T) {
	s, _ := newTestStore(t)
	if _, err := s.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "A"; return true }); err != nil {
		t.Fatalf("Setup: seed c1: %v", err)
	}
	closeChats(t, s)
	if _, held, err := s.TurnSeq(t.Context(), "c1", "t1"); held || err == nil || errors.Is(err, ErrChatNotFound) {
		t.Errorf("TurnSeq(c1) of a store that cannot be read = held %v, %v; want the storage fault", held, err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, held, err := s.TurnSeq(ctx, "c1", "t1"); held || !errors.Is(err, context.Canceled) {
		t.Errorf("TurnSeq(c1) on a cancelled ctx = held %v, %v; want context.Canceled", held, err)
	}
}

// A log read of a store that cannot be read reports the fault, never ErrChatNotFound, which its
// callers read as the chat's deletion.
func TestPromptReceipt_AnUnreadableHeaderIsNotChatNotFound(t *testing.T) {
	s, _ := newTestStore(t)
	if _, err := s.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "A"; return true }); err != nil {
		t.Fatalf("Setup: seed c1: %v", err)
	}
	closeChats(t, s)

	_, err := s.PromptReceipt(t.Context(), "c1", "p1")
	if err == nil || errors.Is(err, ErrChatNotFound) || errors.Is(err, ErrTombstoned) {
		t.Errorf("PromptReceipt(c1) of a store that cannot be read = %v, want the storage fault", err)
	}
}

func TestPublishIfPresent_PublishesOnlyAPresentRecordAndUnderItsLock(t *testing.T) {
	s, _ := newTestStore(t)
	if _, err := s.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "A"; return true }); err != nil {
		t.Fatalf("Setup: seed c1: %v", err)
	}

	published, lockHeld := false, false
	got := s.PublishIfPresent(t.Context(), "c1", func() {
		published = true
		m := s.lock("c1")
		if lockHeld = !m.TryLock(); !lockHeld {
			m.Unlock()
		}
	})
	if got != PresencePresent || !published {
		t.Fatalf("PublishIfPresent(c1) = %v, published %v; want present and published", got, published)
	}
	if !lockHeld {
		t.Error("PublishIfPresent(c1) published without the chat's lock, so a delete could land between its verdict and the publication")
	}

	if _, err := deleteCurrent(t, s, "c1"); err != nil {
		t.Fatalf("Setup: delete c1: %v", err)
	}
	published = false
	if got := s.PublishIfPresent(t.Context(), "c1", func() { published = true }); got != PresenceAbsent || published {
		t.Errorf("PublishIfPresent(c1) after its delete = %v, published %v; want absent and nothing published", got, published)
	}
}

// A record that exists but does not decode is none to publish over.
func TestPublishIfPresent_AHeaderThatDoesNotDecodeIsUnreadable(t *testing.T) {
	s, _ := newTestStore(t)
	if _, err := s.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "A"; return true }); err != nil {
		t.Fatalf("Setup: seed c1: %v", err)
	}
	testsupport.SpoilChatHead(t, s.dir, "c1")

	published := false
	if got := s.PublishIfPresent(t.Context(), "c1", func() { published = true }); got != PresenceUnreadable || published {
		t.Errorf("PublishIfPresent(c1) over a malformed header = %v, published %v; want unreadable and nothing published",
			got, published)
	}
}

// Lookup keeps a missing record apart from one that exists and does not decode: a caller deciding
// something permanent on "gone" must not decide it on a read fault.
func TestLookup_KeepsMissingApartFromUnreadable(t *testing.T) {
	s, _ := newTestStore(t)
	for _, id := range []marotte.ChatID{"c1", "c2"} {
		if _, err := s.Mutate(t.Context(), id, func(c *marotte.Chat, _ bool) bool { c.Name = "A"; return true }); err != nil {
			t.Fatalf("Setup: seed %s: %v", id, err)
		}
	}
	testsupport.SpoilChatHead(t, s.dir, "c2")

	if c, found, err := s.Lookup(t.Context(), "c1"); err != nil || !found || c.Name != "A" {
		t.Errorf("Lookup(c1) = %+v, %v, %v; want the record", c, found, err)
	}
	if c, found, err := s.Lookup(t.Context(), "c-missing"); err != nil || found || c != nil {
		t.Errorf("Lookup(c-missing) = %+v, %v, %v; want not found and no error", c, found, err)
	}
	if c, found, err := s.Lookup(t.Context(), "c2"); err == nil || found || c != nil {
		t.Errorf("Lookup(c2) over a malformed header = %+v, %v, %v; want an error", c, found, err)
	}
}
