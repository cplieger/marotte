package chat

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// logRoutes are the chat routes that read the log behind the header check, each with its path past the chat id.
func logRoutes(turn string) []struct{ name, path string } {
	return []struct{ name, path string }{
		{"range", "/turns/" + turn},
		{"rail", "/turns"},
		{"search", "/search?q=thing"},
		{"tool call", "/turns/" + turn + "/tools/call-1"},
	}
}

func getChatRoute(t *testing.T, s *Store, id marotte.ChatID, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/chats/"+string(id)+path, nil)
	rec := httptest.NewRecorder()
	newRouter(s).handleOne(rec, req)
	return rec
}

// A store that cannot be read is a fault: a 404 would tell the client a chat is gone.
func TestLogRoutes_AStoreThatCannotBeReadIsAServerError(t *testing.T) {
	s, err := openStore(t, t.TempDir())
	if err != nil {
		t.Fatalf("Setup: NewStore: %v", err)
	}
	const id marotte.ChatID = "c-dangle"
	turn := openPromptTurn(t, s, id, "m-1")
	closeChats(t, s)
	for _, rc := range logRoutes(turn) {
		t.Run(rc.name, func(t *testing.T) {
			rec := getChatRoute(t, s, id, rc.path)
			if rec.Code < 500 || rec.Code > 599 {
				t.Errorf("GET %s of a store that cannot be read = %d, want a retryable 5xx; body = %s",
					rc.path, rec.Code, rec.Body.String())
			}
		})
	}
}

// A chat deleted inside the tombstone window is proven absent: 404, the answer a client may act on, never a 500 it
// retries for ten minutes.
func TestLogRoutes_ATombstonedChatIsNotFound(t *testing.T) {
	s, err := openStore(t, t.TempDir())
	if err != nil {
		t.Fatalf("Setup: NewStore: %v", err)
	}
	const id marotte.ChatID = "c-gone"
	turn := openPromptTurn(t, s, id, "m-1")
	if _, err := s.Delete(t.Context(), id, currentRecord(t, s, id)); err != nil {
		t.Fatalf("Setup: Delete: %v", err)
	}
	for _, rc := range logRoutes(turn) {
		t.Run(rc.name, func(t *testing.T) {
			rec := getChatRoute(t, s, id, rc.path)
			if rec.Code != http.StatusNotFound {
				t.Errorf("GET %s on a tombstoned chat = %d, want 404; body = %s", rc.path, rec.Code, rec.Body.String())
			}
		})
	}
}

// A log that cannot be read is a fault in a chat that exists, so the cross-chat search reports it unread (truncated),
// never a covered skip that claims the chat holds no match.
func TestSearchAll_ALogThatCannotBeReadIsUnread(t *testing.T) {
	s, _ := newTestStore(t)
	seedChatEntries(t, s, "c-aaaaaaaa", "Redis migration", "we moved the cache to redis today")
	seedChatEntries(t, s, "c-bbbbbbbb", "Redis again", "redis is still the cache")
	testsupport.SpoilChatLines(t, s.dir, "c-bbbbbbbb", func(*marotte.Entry) bool { return true })

	got := s.searchAll(t.Context(), "redis")

	if !got.Truncated {
		t.Error("Truncated = false with a chat's log unreadable, want true")
	}
	if got.Matched != 1 || len(got.Matches) != 1 || got.Matches[0].ID != "c-aaaaaaaa" {
		t.Errorf("Matched = %d, Matches = %+v, want the one readable match", got.Matched, got.Matches)
	}
}
