package chat

import (
	"errors"
	"slices"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

func seedBotChat(t *testing.T, s *Store, id marotte.ChatID, bot *marotte.Bot) {
	t.Helper()
	if _, err := s.Mutate(t.Context(), id, func(c *marotte.Chat, _ bool) bool {
		c.Name = string(id)
		c.Bot = bot
		return true
	}); err != nil {
		t.Fatalf("seed bot %s: %v", id, err)
	}
}

func wantBotIDs(t *testing.T, s *Store, want ...marotte.ChatID) {
	t.Helper()
	got, err := s.BotIDs(t.Context())
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("BotIDs() = %v, %v; want %v", got, err, want)
	}
}

// reopenStore opens a second store over s's database: a restarted process.
func reopenStore(t *testing.T, s *Store) *Store {
	t.Helper()
	next, err := openStore(t, s.dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return next
}

// The rule engine indexes Bots from this answer: a damaged chat may be one and is named, and chats that cannot be read at
// all are no answer, since it asks again then.
func TestBotIDs_NamesADamagedRecordAndFailsWithoutTheChats(t *testing.T) {
	s, _ := newTestStore(t)
	seedBotChat(t, s, "b1", &marotte.Bot{})
	seedChats(t, s, "broken", "plain")
	testsupport.SpoilChatHead(t, s.dir, "broken")
	wantBotIDs(t, s, "b1", "broken")

	if err := s.db.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if ids, err := s.BotIDs(t.Context()); !errors.Is(err, errChatsUnread) {
		t.Errorf("BotIDs() of a closed store = %v, %v; want errChatsUnread", ids, err)
	}
}

// A write that makes a chat a Bot adds it, a delete or a purge removes it, and a regular chat is none.
func TestBotIDs_FollowsTheStoresWrites(t *testing.T) {
	s, _ := newTestStore(t)
	wantBotIDs(t, s)

	seedChats(t, s, "plain")
	if _, err := s.Mutate(t.Context(), "plain", func(c *marotte.Chat, _ bool) bool { c.Name = "renamed"; return true }); err != nil {
		t.Fatalf("rename: %v", err)
	}
	wantBotIDs(t, s)

	seedBotChat(t, s, "b1", &marotte.Bot{Goal: "g", StartedAt: 1})
	wantBotIDs(t, s, "b1")

	seedChats(t, s, "later")
	if _, err := s.Mutate(t.Context(), "later", func(c *marotte.Chat, _ bool) bool { c.Bot = &marotte.Bot{}; return true }); err != nil {
		t.Fatalf("make a Bot: %v", err)
	}
	wantBotIDs(t, s, "b1", "later")

	if _, err := deleteCurrent(t, s, "b1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	wantBotIDs(t, s, "later")

	ageChat(t, s, "later", 3*purgeWindow)
	if _, err := deleteByAge(t, s, "later", currentRecord(t, s, "later")); err != nil {
		t.Fatalf("Setup: the draft's deletion by age: %v", err)
	}
	wantBotIDs(t, s)
}
