package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/agent"
	"github.com/cplieger/marotte/internal/chat/chattest"
	"github.com/cplieger/marotte/internal/marotte"
)

// A Bot save whose answer was lost, retried under its key once the replay entry is gone (the window passed, or
// marotte restarted), is refused 409 bot_changed against the version its first attempt moved, never saved twice.
func TestBotSave_ARetryPastItsReplayEntryIsAConflictNotASecondSave(t *testing.T) {
	for name, forget := range map[string]func(c *idempotencyCache) *idempotencyCache{
		"past the replay window": func(c *idempotencyCache) *idempotencyCache {
			c.sweep(time.Now().Add(idempotencyTTL))
			return c
		},
		"after a restart": func(c *idempotencyCache) *idempotencyCache {
			c.stop()
			return newIdempotencyCache(idempotencyTTL)
		},
	} {
		t.Run(name, func(t *testing.T) {
			chats, err := chattest.Open(t, filepath.Join(t.TempDir(), "chats"))
			if err != nil {
				t.Fatalf("Setup: chat store: %v", err)
			}
			if _, err := chats.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
				c.Name, c.NameSetByUser = marotte.DefaultBotName, true
				c.CurrentModeID = marotte.BotRoleID
				c.Bot = &marotte.Bot{}
				return true
			}); err != nil {
				t.Fatalf("Setup: seed the Bot: %v", err)
			}
			rt := agent.New(t.Context(), t.TempDir(), nil, chats)
			t.Cleanup(func() {
				if err := rt.Shutdown(context.Background()); err != nil {
					t.Errorf("runtime shutdown: %v", err)
				}
			})
			mux := http.NewServeMux()
			rt.RegisterRoutes(mux)
			payload, err := json.Marshal(marotte.BotSaveCommand{Name: marotte.DefaultBotName, Goal: "Watch CI."})
			if err != nil {
				t.Fatal(err)
			}
			body, err := json.Marshal(marotte.ClientCommand{Type: marotte.CmdBotSave, ChatID: "c1", Payload: payload})
			if err != nil {
				t.Fatal(err)
			}
			idem := newIdempotencyCache(idempotencyTTL)
			t.Cleanup(func() { idem.stop() })
			save := func() *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodPost, "http://example.com/api/command", strings.NewReader(string(body)))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Sec-Fetch-Site", "same-origin")
				req.Header.Set(idempotencyHeader, "save-1")
				rec := httptest.NewRecorder()
				idem.middleware(mux).ServeHTTP(rec, req)
				return rec
			}
			version := func() int {
				c, ok, err := chats.Lookup(t.Context(), "c1")
				if err != nil || !ok || c.Bot == nil {
					t.Fatalf("the Bot's record = %v %v, want it", ok, err)
				}
				return c.Bot.SpecVersion
			}

			first := save()
			if first.Code != http.StatusOK {
				t.Fatalf("the first save = %d %s, want 200", first.Code, first.Body.String())
			}
			saved := version()
			if replay := save(); replay.Code != http.StatusOK || replay.Body.String() != first.Body.String() {
				t.Errorf("a retry inside the window = %d %s, want the first answer replayed", replay.Code, replay.Body.String())
			}

			idem = forget(idem)
			retry := save()
			var got struct {
				Reason string `json:"reason"`
			}
			_ = json.Unmarshal(retry.Body.Bytes(), &got)
			if retry.Code != http.StatusConflict || got.Reason != "bot_changed" {
				t.Errorf("a retry once its entry is gone = %d %s, want 409 bot_changed", retry.Code, retry.Body.String())
			}
			if v := version(); v != saved {
				t.Errorf("spec_version after the retry = %d, want %d, the first save's", v, saved)
			}
		})
	}
}
