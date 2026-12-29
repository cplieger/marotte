package composition

import (
	"testing"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/chat/chattest"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/tabs"
	"github.com/cplieger/marotte/internal/testsupport"
)

// A chat's read position is known only from an open log, so a start opens the log of every chat a tab shows, and one
// that cannot be read costs only its chat.
func TestWarmChats_OpensTheLogOfEachOpenChat(t *testing.T) {
	dir := t.TempDir()
	writer, err := chattest.Open(t, dir)
	if err != nil {
		t.Fatalf("Setup: chat store: %v", err)
	}
	tabStore, err := tabs.NewStore(t.Context(), testsupport.ChatDB(t, dir), settings.DefaultHistoryWindow)
	if err != nil {
		t.Fatalf("Setup: tab store: %v", err)
	}
	for _, id := range []string{"c-bad", "c-good"} {
		seedChat(t, writer, id, "")
		if _, err := writer.OpenTurn(t.Context(), marotte.ChatID(id), &chat.TurnSpec{
			Source: marotte.TurnOpenNamePrompt, Prompt: &marotte.EntryPrompt{ID: "m-1", Text: "hi"},
		}, nil); err != nil {
			t.Fatalf("Setup: open a turn of %s: %v", id, err)
		}
		if _, _, _, err := tabStore.Open(t.Context(), marotte.OpenTab{Kind: marotte.TabKindChat, Ref: id}, nil); err != nil {
			t.Fatalf("Setup: open the tab of %s: %v", id, err)
		}
	}
	testsupport.SpoilChatLines(t, dir, "c-bad", func(*marotte.Entry) bool { return true })
	chatStore, err := chattest.Open(t, dir)
	if err != nil {
		t.Fatalf("Setup: chat store: %v", err)
	}

	warmChats(t.Context(), tabStore, chatStore)

	headers, err := chatStore.List(t.Context())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, h := range headers {
		if h.ID == "c-good" && h.ReadPosition != 1 {
			t.Errorf("c-good's read_position after a start = %d, want 1", h.ReadPosition)
		}
	}
}
