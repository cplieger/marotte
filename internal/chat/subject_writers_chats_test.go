package chat

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/subject"
	"github.com/cplieger/marotte/internal/subject/subjecttest"
)

const writersChat marotte.ChatID = "c-0000cc01"

// chatsMutations is the chat store's `chats` writer list: create, a header save, a turn opened, its
// counters written and a delete. settle waits out the header coalescer's window after a save.
func chatsMutations(s *Store, settle func()) []subjecttest.Mutation {
	var record marotte.RecordID
	name := func(t *testing.T, v string) {
		t.Helper()
		if _, err := s.Mutate(t.Context(), writersChat, func(c *marotte.Chat, _ bool) bool {
			c.Name = v
			return true
		}); err != nil {
			t.Errorf("Mutate(%q): %v", v, err)
		}
		settle()
	}
	openTurn := func(t *testing.T) {
		if _, err := s.OpenTurn(t.Context(), writersChat, &TurnSpec{
			Source: marotte.TurnOpenNamePrompt, Prompt: &marotte.EntryPrompt{ID: "m-1", Text: "hi"},
		}, nil); err != nil {
			t.Errorf("OpenTurn: %v", err)
		}
		settle()
	}
	counters := func(t *testing.T) {
		if err := s.WriteCounters(t.Context(), writersChat); err != nil {
			t.Errorf("WriteCounters: %v", err)
		}
		settle()
	}
	del := func(t *testing.T) {
		chain, err := s.Delete(t.Context(), writersChat, record)
		if err != nil {
			t.Errorf("Delete: %v", err)
			return
		}
		s.EndTeardown(writersChat, chain)
	}
	return []subjecttest.Mutation{
		{
			Name:   "create",
			Change: func(t *testing.T) { name(t, "created"); record = currentRecord(t, s, writersChat) },
			Same:   func(t *testing.T) { name(t, "created") },
		},
		{
			Name:   "rename",
			Change: func(t *testing.T) { name(t, "renamed") },
			Same:   func(t *testing.T) { name(t, "renamed") },
		},
		{
			Name:   "open a turn",
			Change: openTurn,
			Same:   func(t *testing.T) { name(t, "renamed") },
		},
		{Name: "write the turn counters", Change: counters, Same: counters},
		{
			Name:   "delete",
			Change: del,
			Same: func(t *testing.T) {
				if _, err := s.Delete(t.Context(), writersChat, record); err == nil {
					t.Error("a second delete of the same record succeeded")
				}
			},
		},
	}
}

func TestSubjectWriters_Chats(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, b, _ := newVersionedTestStore(t)
		subjecttest.Writers(t, subject.KindChats, b.snapshot, chatsMutations(s, func() { synctest.Sleep(headerPublishWindow) }))
	})
}

// A GET /api/chats held at its encoder blocks none of the `chats` writer's paths.
func TestBlockedEncoder_Chats(t *testing.T) {
	s, _, _ := newVersionedTestStore(t)
	if _, err := s.Mutate(t.Context(), "c-0000cc02", func(c *marotte.Chat, _ bool) bool {
		c.Name = "listed"
		return true
	}); err != nil {
		t.Fatalf("Setup: seed a listed chat: %v", err)
	}
	mux := http.NewServeMux()
	s.RegisterRoutes(mux)
	subjecttest.BlockedRead(t, mux, func() *http.Request {
		return httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/chats", http.NoBody)
	}, chatsMutations(s, func() {}))
}
