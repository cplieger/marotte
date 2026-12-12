package chat

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// unreadableHeader turns id's chat.json into a symlink to itself: stat and open both fail with ELOOP, an error that
// is not ENOENT, as a transient I/O fault does, and root cannot read past it. The returned func makes it readable.
func unreadableHeader(t *testing.T, dir string, id marotte.ChatID) (restore func()) {
	t.Helper()
	path := filepath.Join(dir, string(id), headerFileName)
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("Setup: read header: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("Setup: remove header: %v", err)
	}
	if err := os.Symlink(headerFileName, path); err != nil {
		t.Fatalf("Setup: plant unreadable header: %v", err)
	}
	return func() {
		if err := os.Remove(path); err != nil {
			t.Fatalf("restore header: %v", err)
		}
		if err := os.WriteFile(path, saved, 0o600); err != nil {
			t.Fatalf("restore header: %v", err)
		}
	}
}

// Every chat read route answers an unreadable header as the server's failure, never as a chat that is gone: a
// client deletes local state on a 404, so a transient read fault answered 404 loses a persisted chat.
func TestChatRoutes_AnUnreadableHeaderIsAServerErrorNeverNotFound(t *testing.T) {
	routes := []struct{ name, path string }{
		{"page", ""},
		{"export", "/export"},
		{"rail", "/turns"},
		{"search", "/search?q=thing"},
		{"tool call", "/turns/t-1/tools/call-1"},
	}
	for _, rc := range routes {
		t.Run(rc.name, func(t *testing.T) {
			dir := t.TempDir()
			s, err := NewStore(dir)
			if err != nil {
				t.Fatalf("Setup: NewStore: %v", err)
			}
			const id marotte.ChatID = "c-unread"
			openPromptTurn(t, s, id, "m-1")
			restore := unreadableHeader(t, dir, id)

			req := httptest.NewRequest(http.MethodGet, "/api/chats/"+string(id)+rc.path, nil)
			rec := httptest.NewRecorder()
			newRouter(s).handleOne(rec, req)
			if rec.Code < 500 || rec.Code > 599 {
				t.Errorf("GET %s with an unreadable header = %d, want a retryable 5xx; body = %s",
					rc.path, rec.Code, rec.Body.String())
			}

			restore()
			if c, found, err := s.Lookup(t.Context(), id); err != nil || !found || c.Name != string(id) {
				t.Errorf("after the fault cleared: Lookup = %+v, found %v, err %v; want the chat intact", c, found, err)
			}
		})
	}
}

// An older-page read over an unreadable header is the server's failure too: only a cursor the log does not hold is
// the caller's 400, so a transient fault never ends the client's scroll.
func TestChatRoutes_AnOlderPageOverAnUnreadableHeaderIsAServerError(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatalf("Setup: NewStore: %v", err)
	}
	const id marotte.ChatID = "c-unread"
	turn := openPromptTurn(t, s, id, "m-1")
	restore := unreadableHeader(t, dir, id)
	defer restore()

	req := httptest.NewRequest(http.MethodGet, "/api/chats/"+string(id)+"?before="+turn, nil)
	rec := httptest.NewRecorder()
	newRouter(s).handleOne(rec, req)
	if rec.Code < 500 || rec.Code > 599 {
		t.Errorf("GET ?before=%s with an unreadable header = %d, want a retryable 5xx; body = %s",
			turn, rec.Code, rec.Body.String())
	}
}

func TestChatRoutes_ACursorTheLogDoesNotHoldIsABadRequest(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("Setup: NewStore: %v", err)
	}
	const id marotte.ChatID = "c-held"
	openPromptTurn(t, s, id, "m-1")

	req := httptest.NewRequest(http.MethodGet, "/api/chats/"+string(id)+"?before=m-unheld", nil)
	rec := httptest.NewRecorder()
	newRouter(s).handleOne(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "unknown before turn id") {
		t.Errorf("GET ?before=m-unheld = %d %s, want 400 unknown before turn id", rec.Code, rec.Body.String())
	}
}
