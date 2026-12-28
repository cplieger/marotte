package chat

import (
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

func seedChat(t *testing.T, s *Store, id marotte.ChatID, chain ...string) {
	t.Helper()
	if _, err := s.Mutate(t.Context(), id, func(c *marotte.Chat, _ bool) bool {
		c.Name = string(id)
		for _, sess := range chain {
			c.RecordSession(sess)
		}
		return true
	}); err != nil {
		t.Fatalf("seed %s: %v", id, err)
	}
}

func readChat(t *testing.T, s *Store, id marotte.ChatID) *marotte.Chat {
	t.Helper()
	c, found, err := s.Lookup(t.Context(), id)
	if err != nil || !found {
		t.Fatalf("lookup %s: found=%v err=%v", id, found, err)
	}
	return c
}

func corruptHeader(t *testing.T, s *Store, id marotte.ChatID) (restore func()) {
	t.Helper()
	return testsupport.SpoilChatHead(t, s.dir, string(id))
}
