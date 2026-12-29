package chat

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/marotte/internal/testsupport"
)

// A list missing a chat that exists must not reach the client as the whole list: the client replaces its sessions
// and their cached turns with whatever GET /api/chats answers.
func TestHandleList_AnIncompleteScanAnswersUnavailable(t *testing.T) {
	s, _ := newTestStore(t)
	seedChats(t, s, "a", "b")
	testsupport.SpoilChatHead(t, s.dir, "b")

	rec := httptest.NewRecorder()
	newRouter(s).handleList(rec, httptest.NewRequest(http.MethodGet, "/api/chats", nil))

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: b exists and was not read; body = %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("Retry-After is empty, want set: the failure is retryable")
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if _, ok := body["chats"]; ok {
		t.Errorf("body carries a chats list, want none: %s", rec.Body.String())
	}
	if _, ok := body[keySubject]; ok {
		t.Errorf("body carries a %s stamp, want none: a partial list is never certified", keySubject)
	}
}

func TestList_AnUnreadChatFailsTheList(t *testing.T) {
	s, _ := newTestStore(t)
	seedChats(t, s, "a", "b")
	restore := testsupport.SpoilChatHead(t, s.dir, "b")
	if headers, err := s.List(t.Context()); !errors.Is(err, errChatsUnread) {
		t.Errorf("List() = %d headers, %v; want errChatsUnread: b exists and was not read", len(headers), err)
	}
	restore()
	if headers, err := s.List(t.Context()); err != nil || len(headers) != 2 {
		t.Errorf("List() = %d headers, %v; want both chats", len(headers), err)
	}

	closeChats(t, s)
	if headers, err := s.List(t.Context()); !errors.Is(err, errChatsUnread) {
		t.Errorf("List() of a store that cannot be read = %d headers, %v; want errChatsUnread", len(headers), err)
	}
}
