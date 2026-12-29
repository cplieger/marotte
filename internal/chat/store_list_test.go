package chat

import (
	"errors"
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

func seedChats(t *testing.T, s *Store, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if _, err := s.Mutate(t.Context(), marotte.ChatID(id), func(c *marotte.Chat, _ bool) bool {
			c.Name = id
			return true
		}); err != nil {
			t.Fatalf("seed chat %s: %v", id, err)
		}
	}
}

// The keep-list built from the chats feeds the session reaper, so it must not leave out a chat that was not read.
func TestHeldSessions_FailsWhenAChatCannotBeRead(t *testing.T) {
	s, _ := newTestStore(t)
	seedChats(t, s, "a", "b")
	restore := testsupport.SpoilChatHead(t, s.dir, "b")
	if held, err := s.HeldSessions(t.Context()); !errors.Is(err, errChatsUnread) {
		t.Errorf("HeldSessions() = %v, %v; want errChatsUnread", held, err)
	}
	restore()
	closeChats(t, s)
	if held, err := s.HeldSessions(t.Context()); !errors.Is(err, errChatsUnread) {
		t.Errorf("HeldSessions() of a store that cannot be read = %v, %v; want errChatsUnread", held, err)
	}
}

// The orphan session sweep reaps any session no holder names, so a chat's PRIOR sessions must be held too.
func TestHeldSessions_AnswersEveryChatsWholeChain(t *testing.T) {
	s, _ := newTestStore(t)
	for id, chain := range map[string][]string{"a": {"sess_a0", "sess_a1"}, "b": {"sess_b0"}} {
		if _, err := s.Mutate(t.Context(), marotte.ChatID(id), func(c *marotte.Chat, _ bool) bool {
			for _, sess := range chain {
				c.RecordSession(sess)
			}
			return true
		}); err != nil {
			t.Fatalf("Setup: seed chat %s: %v", id, err)
		}
	}

	got, err := s.HeldSessions(t.Context())
	if err != nil {
		t.Fatalf("HeldSessions() error = %v, want nil", err)
	}
	slices.Sort(got)
	if want := []string{"sess_a0", "sess_a1", "sess_b0"}; !slices.Equal(got, want) {
		t.Errorf("HeldSessions() = %v, want %v", got, want)
	}
}
