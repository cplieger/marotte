package chat

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// A list missing a chat that exists must not reach the client as the whole list: the client replaces its sessions
// and their cached turns with whatever GET /api/chats answers.
func TestHandleList_AnIncompleteScanAnswersUnavailable(t *testing.T) {
	s, _ := newTestStore(t)
	seedChats(t, s, "a", "b")
	loopHeader(t, s, "b")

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
	cases := map[string]func(t *testing.T, s *Store){
		"an unstattable header": func(t *testing.T, s *Store) { loopHeader(t, s, "b") },
		"a malformed header": func(t *testing.T, s *Store) {
			if err := os.WriteFile(filepath.Join(s.dir, "b", headerFileName), []byte("{not json"), fileMode); err != nil {
				t.Fatalf("Setup: %v", err)
			}
		},
	}
	for name, breakB := range cases {
		t.Run(name, func(t *testing.T) {
			s, _ := newTestStore(t)
			seedChats(t, s, "a", "b")
			breakB(t, s)

			if headers, err := s.List(t.Context()); !errors.Is(err, errChatsUnread) {
				t.Errorf("List() = %d headers, %v; want errChatsUnread: b exists and was not read", len(headers), err)
			}
		})
	}
}

// A chat directory with no header yet is a create holding the chat's lock before its first header rename. Absence is
// proven only under that lock, so the list waits for the create and lists the chat.
func TestList_AChatMidCreateIsListedNotDropped(t *testing.T) {
	s, _ := newTestStore(t)
	seedChats(t, s, "a")
	m := s.lock("b")
	m.Lock()
	if err := os.Mkdir(filepath.Join(s.dir, "b"), dirMode); err != nil {
		m.Unlock()
		t.Fatalf("Setup: mkdir: %v", err)
	}
	type answer struct {
		headers []marotte.ChatHeader
		err     error
	}
	got := make(chan answer, 1)
	go func() {
		h, err := s.List(t.Context())
		got <- answer{h, err}
	}()
	select {
	case a := <-got:
		m.Unlock()
		t.Fatalf("List() answered %d headers while b's create held its lock, want it to wait for the create", len(a.headers))
	case <-time.After(100 * time.Millisecond):
	}
	if err := s.header("b").write(t.Context(), &marotte.Chat{ID: "b", Name: "b"}); err != nil {
		m.Unlock()
		t.Fatalf("Setup: write header: %v", err)
	}
	m.Unlock()

	a := <-got
	if a.err != nil {
		t.Fatalf("List() error = %v, want nil", a.err)
	}
	if len(a.headers) != 2 {
		t.Errorf("List() = %d headers, want 2: b was created under its lock", len(a.headers))
	}
}
