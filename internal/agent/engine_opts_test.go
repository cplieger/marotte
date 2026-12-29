package agent

import (
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// localSessionsRuntime is a runtime whose config directory holds body.
func localSessionsRuntime(t *testing.T, body string) (*Runtime, string) {
	t.Helper()
	dir := t.TempDir()
	cs := newTestChatStore(t)
	h := newRuntimeOn(t.Context(), t.TempDir(), fakeEngineOf(func() engineSession { return newFakeBridge() }, nil), cs,
		WithConfigDir(dir))
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })
	writeAgentSettings(t, dir, body)
	settleConfig(t, dir)
	return h, dir
}

// TestChatSessionOpts_LocalSessionsFollowTheSettingButNotBots pins Chats can start chats onto a chat's door, and off
// on a started Bot's whatever the setting says: a session a Bot created would run outside the Bot's profile, pause and
// budgets.
func TestChatSessionOpts_LocalSessionsFollowTheSettingButNotBots(t *testing.T) {
	t.Parallel()
	bot := &marotte.Bot{Goal: "Answer the weekly questions.", StartedAt: 1}
	for _, tc := range []struct {
		name string
		body string
		rec  *marotte.Chat
		want bool
	}{
		{"a chat with the setting on", `{"chat_local_sessions_enabled": true}`, &marotte.Chat{ID: "c1"}, true},
		{"a chat with the setting off", `{"chat_local_sessions_enabled": false}`, &marotte.Chat{ID: "c1"}, false},
		{"a chat with the setting absent", `{}`, &marotte.Chat{ID: "c1"}, false},
		{"a started Bot with the setting on", `{"chat_local_sessions_enabled": true}`, &marotte.Chat{ID: "c1", Bot: bot}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, _ := localSessionsRuntime(t, tc.body)
			if got := h.chatSessionOpts(t.Context(), tc.rec, &sessionAsk{}, nil).Features.LocalSessions; got != tc.want {
				t.Errorf("chatSessionOpts(%s).Features.LocalSessions = %v, want %v", tc.body, got, tc.want)
			}
		})
	}
}

// KAS reads sessionToolsLocal only on session/new and session/load, so a flip must move the chat door's fingerprint
// for resident chats to reload onto it.
func TestSessionFingerprint_LocalSessionsFlipChangesIt(t *testing.T) {
	t.Parallel()
	h, dir := localSessionsRuntime(t, `{"chat_local_sessions_enabled": false}`)
	off, ok := h.sessionFingerprint(t.Context())
	if !ok {
		t.Fatal("no session fingerprint")
	}
	writeAgentSettings(t, dir, `{"chat_local_sessions_enabled": true}`)
	settleConfig(t, dir)
	on, ok := h.sessionFingerprint(t.Context())
	if !ok {
		t.Fatal("no session fingerprint")
	}
	if on == off {
		t.Error("turning Chats can start chats on left the fingerprint unchanged, so open chats keep the old switch")
	}
}

// Every chat door carries Compaction instructions, "" included, since KAS keeps a resident value when the key is
// absent.
func TestChatSessionOpts_CarriesCompactionInstructions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ body, want string }{
		{`{"compaction_instructions": "keep file paths"}`, "keep file paths"},
		{`{"compaction_instructions": 7}`, ""},
		{`{}`, ""},
	} {
		h, _ := localSessionsRuntime(t, tc.body)
		if got := h.chatSessionOpts(t.Context(), &marotte.Chat{ID: "c1"}, &sessionAsk{}, nil).CompactionInstructions; got != tc.want {
			t.Errorf("chatSessionOpts(%s).CompactionInstructions = %q, want %q", tc.body, got, tc.want)
		}
	}
}
