package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// A record that exists but could not be read answers a 5xx on every route that reads it, never the 404 a page
// takes for the chat's deletion; once the read recovers the same route answers from the record.
func TestRoutes_AnUnreadRecordIsAServerErrorNeverNotFound(t *testing.T) {
	t.Parallel()
	cs := newTestChatStore(t)
	store := &unreadableOnce{testChatStore: cs, chatID: "c1"}
	h := newRuntimeOn(context.Background(), t.TempDir(), fakeEngineOf(func() engineSession { return newFakeBridge() }, nil), store)
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })
	cs.seed(t, "c1", func(c *marotte.Chat) {
		c.Name = "A"
		c.Bot = &marotte.Bot{Goal: "keep the docs tidy", StartedAt: 1, Memory: true}
	})

	get := func(path string, serve http.HandlerFunc) int {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.SetPathValue("id", "c1")
		rec := httptest.NewRecorder()
		serve(rec, req)
		return rec.Code
	}
	routes := map[string]func() int{
		"switch_model": func() int {
			return postCmd(t, h, marotte.ClientCommand{Type: marotte.CmdSwitchModel, ChatID: "c1", Payload: []byte(`{"model":"m-new"}`)}).Code
		},
		"kiro-session": func() int { return get("/api/chats/c1/kiro-session", h.handleKiroSessionExport) },
		"bot memory":   func() int { return get("/api/bots/c1/memory", h.handleBotMemory) },
	}

	store.failing.Store(true)
	for name, call := range routes {
		if code := call(); code < 500 {
			t.Errorf("%s with an unread record = %d, want a 5xx", name, code)
		}
	}
	store.failing.Store(false)
	if _, found, err := cs.Lookup(t.Context(), "c1"); err != nil || !found {
		t.Fatalf("the record after the unread routes: found %v, err %v; want it intact", found, err)
	}
	if code := routes["bot memory"](); code == http.StatusNotFound || code >= 500 {
		t.Errorf("bot memory once the record reads again = %d, want an answer from the record", code)
	}
}
