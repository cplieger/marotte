package command

// A draft's close and its start, from two devices: a start that lands after the close read the draft refuses the close,
// which would have deleted a started Bot, and one that lands after the close finds no draft.

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
)

// startAfterSample is the real chat store running start once, right after a Get answers id's draft: between the
// close's sample of the draft and its delete.
type startAfterSample struct {
	*chat.Store
	start func()
	id    marotte.ChatID
}

func (s *startAfterSample) Lookup(ctx context.Context, id marotte.ChatID) (*marotte.Chat, bool, error) {
	c, ok, err := s.Store.Lookup(ctx, id)
	if s.start != nil && id == s.id && ok && c.Bot != nil && c.Bot.StartedAt == 0 {
		start := s.start
		s.start = nil
		start()
	}
	return c, ok, err
}

func TestCloseTab_AStartLandingAfterTheDraftCloseSampledItRefusesTheClose(t *testing.T) {
	racing := &startAfterSample{Store: newChats(t)}
	h := newEscalationHost(t, racing, retentionOn)
	draft := createBot(t, h.mem, "op-draft")
	tab := h.mem.tabForChat(draft)
	roles, _ := newBotRoles(t, racing.Store)
	var saveErr error
	racing.id = draft
	racing.start = func() {
		_, saveErr = cmdBotSave(t.Context(), roles, botSaveReq(t, draft,
			&marotte.BotSaveCommand{Name: "CI watcher", Goal: "Keep CI green.", Start: true}))
	}

	_, _, err := h.mem.closeTab(t.Context(), tab, "op-close", true, nil)

	if racing.start != nil {
		t.Fatal("the start never ran inside the close")
	}
	if saveErr != nil {
		t.Fatalf("the start answered %d %v, want 200: the draft existed when it ran", statusOf(saveErr), saveErr)
	}
	if statusOf(err) != http.StatusConflict || !errors.Is(err, errCloseRaced) {
		t.Errorf("closeTab(draft) = %d %v, want 409: it would have deleted a started Bot", statusOf(err), err)
	}
	c, ok, _ := racing.Store.Lookup(t.Context(), draft)
	if !ok || c.Bot == nil || c.Bot.StartedAt == 0 || c.Bot.ClosedAt != 0 {
		t.Errorf("the Bot = %+v (found %v), want it started and open", c, ok)
	}
	if !h.mem.tabOpen(tab) {
		t.Error("the refused close took the Bot's tab")
	}
	if len(h.teardown.deletedByChain) != 0 || len(h.teardown.closed) != 0 {
		t.Error("the refused close tore the Bot down")
	}
}

func TestCloseTab_ADraftClosedBeforeItsStartIsRefusedAndGone(t *testing.T) {
	h := newBotHost(t, retentionOn)
	draft := createBot(t, h.mem, "op-draft")
	if _, _, err := h.mem.closeTab(t.Context(), h.mem.tabForChat(draft), "op-close", true, nil); err != nil {
		t.Fatalf("closeTab(draft) = %v", err)
	}
	roles, f := newBotRoles(t, h.chats)

	_, err := cmdBotSave(t.Context(), roles, botSaveReq(t, draft,
		&marotte.BotSaveCommand{Name: "CI watcher", Goal: "Keep CI green.", Start: true}))

	if statusOf(err) != http.StatusConflict || reasonOf(err) != reasonBotNotFound {
		t.Errorf("start after the close = %d %q, want 409 bot_not_found", statusOf(err), reasonOf(err))
	}
	if _, ok, _ := h.chats.Lookup(t.Context(), draft); ok {
		t.Error("a refused start brought the closed draft back")
	}
	if len(f.kickoffs) != 0 {
		t.Errorf("a refused start sent %d kickoff(s)", len(f.kickoffs))
	}
}
