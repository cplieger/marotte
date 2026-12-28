package chat

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

func getTurnRange(t *testing.T, s *Store, id marotte.ChatID, turn string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/chats/"+string(id)+"/turns/"+turn, nil)
	rec := httptest.NewRecorder()
	newRouter(s).handleOne(rec, req)
	return rec
}

// A missing turn is the caller's 404; an unreadable log the server's 500. One 404 for both told clients real turns
// did not exist.
func TestTurnRangeRoute_404sAnUnknownTurnAnd500sAnUnreadableLog(t *testing.T) {
	dir := t.TempDir()
	s, err := openStore(t, dir)
	if err != nil {
		t.Fatalf("Setup: NewStore: %v", err)
	}
	turn := openPromptTurn(t, s, "c1", "m-1")
	closeTurn(t, s, "c1", turn, marotte.TurnOutcomeCompleted)

	if code := getTurnRange(t, s, "c1", turn).Code; code != http.StatusOK {
		t.Fatalf("Setup: the turn's own range read = %d, want 200", code)
	}
	if code := getTurnRange(t, s, "c1", "t-nosuchturn").Code; code != http.StatusNotFound {
		t.Errorf("unknown turn = %d, want 404", code)
	}
	if code := getTurnRange(t, s, "c-nosuchchat", turn).Code; code != http.StatusNotFound {
		t.Errorf("unknown chat = %d, want 404", code)
	}

	testsupport.SpoilChatLines(t, dir, "c1", func(*marotte.Entry) bool { return true })
	if code := getTurnRange(t, s, "c1", turn).Code; code != http.StatusInternalServerError {
		t.Errorf("undecodable log = %d, want 500", code)
	}
}
