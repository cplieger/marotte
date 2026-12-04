package command

// A draft's close and its start, from two devices, end as one of the two serial orders would: a start that lands
// after the close sampled the draft keeps a started Bot, closed and listed, never a deleted one.

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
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

func (s *startAfterSample) Get(ctx context.Context, id marotte.ChatID) (*marotte.Chat, bool) {
	c, ok := s.Store.Get(ctx, id)
	if s.start != nil && id == s.id && ok && c.Bot != nil && c.Bot.StartedAt == 0 {
		start := s.start
		s.start = nil
		start()
	}
	return c, ok
}

func TestCloseTab_AStartLandingAfterTheDraftCloseSampledItKeepsTheStartedBot(t *testing.T) {
	store, err := chat.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("Setup: chat.NewStore: %v", err)
	}
	racing := &startAfterSample{Store: store}
	h := newEscalationHost(t, racing, retentionOn)
	draft := createBot(t, h.mem, "op-draft")
	tab := h.mem.tabForChat(draft)
	roles, _ := newBotRoles(t, store)
	var saveErr error
	racing.id = draft
	racing.start = func() {
		_, saveErr = cmdBotSave(t.Context(), roles, botSaveReq(t, draft,
			&marotte.BotSaveCommand{Name: "CI watcher", Goal: "Keep CI green.", Start: true}))
	}
	mark := len(h.bus.frames(t))

	if _, _, err := h.mem.closeTab(t.Context(), tab, "op-close", true, nil); err != nil {
		t.Fatalf("closeTab(draft) = %v", err)
	}

	if racing.start != nil {
		t.Fatal("the start never ran inside the close")
	}
	if saveErr != nil {
		t.Fatalf("the start answered %d %v, want 200: the draft existed when it ran", statusOf(saveErr), saveErr)
	}
	c, ok := store.Get(t.Context(), draft)
	if !ok || c.Bot == nil {
		t.Fatal("the close deleted a Bot whose start answered 200")
	}
	if c.Bot.StartedAt == 0 || c.Bot.ClosedAt == 0 {
		t.Errorf("started_at %d closed_at %d, want a started Bot marked closed", c.Bot.StartedAt, c.Bot.ClosedAt)
	}
	if _, deleted := h.teardown.deletedByChain[draft]; deleted {
		t.Error("the kept Bot's close ran the delete-grade teardown")
	}
	recent := h.st.Recent()
	if i := slices.IndexFunc(recent, func(e marotte.RecentClose) bool { return e.Ref == string(draft) }); i < 0 || !recent[i].Bot {
		t.Errorf("Recent() = %+v, want the kept Bot listed as a Bot", recent)
	}
	listed := false
	for _, f := range h.bus.frames(t)[mark:] {
		if f.Recent != nil && slices.ContainsFunc(f.Recent.Items, func(e marotte.RecentClose) bool { return e.Ref == string(draft) }) {
			listed = true
		}
	}
	if !listed {
		t.Error("no tabs_changed frame listed the kept Bot, so no device shows it closed")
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
	if _, ok := h.chats.Get(t.Context(), draft); ok {
		t.Error("a refused start brought the closed draft back")
	}
	if len(f.kickoffs) != 0 {
		t.Errorf("a refused start sent %d kickoff(s)", len(f.kickoffs))
	}
}

// headerGoneAfterSample is the real chat store removing id's header right after a Get answers its draft, leaving the
// rest of its directory: between the close's sample of the draft and its delete.
type headerGoneAfterSample struct {
	*chat.Store
	t    *testing.T
	id   marotte.ChatID
	done bool
}

func (s *headerGoneAfterSample) Get(ctx context.Context, id marotte.ChatID) (*marotte.Chat, bool) {
	c, ok := s.Store.Get(ctx, id)
	if !s.done && id == s.id && ok && c.Bot != nil && c.Bot.StartedAt == 0 {
		s.done = true
		if err := os.Remove(filepath.Join(s.Dir(), string(id), "chat.json")); err != nil {
			s.t.Fatalf("Setup: remove the header: %v", err)
		}
	}
	return c, ok
}

// A draft whose header went between the close's sample and its delete is already gone, so the close does what a
// delete of a missing header does: the header-less directory is swept, not left beside a chat counted deleted.
func TestCloseTab_ADraftWhoseHeaderWentBeforeTheDeleteIsSwept(t *testing.T) {
	store, err := chat.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("Setup: chat.NewStore: %v", err)
	}
	gone := &headerGoneAfterSample{Store: store, t: t}
	h := newEscalationHost(t, gone, retentionOn)
	draft := createBot(t, h.mem, "op-draft")
	tab := h.mem.tabForChat(draft)
	gone.id = draft

	if _, _, err := h.mem.closeTab(t.Context(), tab, "op-close", true, nil); err != nil {
		t.Fatalf("closeTab(draft) = %v", err)
	}

	if !gone.done {
		t.Fatal("the header was never removed inside the close")
	}
	if _, err := os.Stat(filepath.Join(store.Dir(), string(draft))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the draft's header-less directory survived its close (stat: %v)", err)
	}
}

// createAfterSweep is headerGoneAfterSample creating id's record again right after the close's conditional delete
// of it returns: a create that takes no membership lock (set_mode's) landing once the close found the header gone.
type createAfterSweep struct {
	*headerGoneAfterSample
	created bool
}

func (s *createAfterSweep) recreate(ctx context.Context, id marotte.ChatID) {
	if id != s.id || s.created {
		return
	}
	s.created = true
	if _, err := s.Mutate(ctx, id, func(c *marotte.Chat, _ bool) bool { c.CurrentModeID = "planner"; return true }); err != nil {
		s.t.Fatalf("Setup: recreate: %v", err)
	}
}

func (s *createAfterSweep) DeleteIf(ctx context.Context, id marotte.ChatID, doomed func(*marotte.Chat) bool) ([]string, bool, error) {
	chain, deleted, err := s.Store.DeleteIf(ctx, id, doomed)
	if errors.Is(err, os.ErrNotExist) {
		s.recreate(ctx, id)
	}
	return chain, deleted, err
}

func (s *createAfterSweep) DeleteDoomed(ctx context.Context, id marotte.ChatID, doomed func(*marotte.Chat) bool) ([]string, bool, error) {
	chain, deleted, err := s.Store.DeleteDoomed(ctx, id, doomed)
	s.recreate(ctx, id)
	return chain, deleted, err
}

// The close sweeps a doomed draft whose header went under the lock that found it gone, so a record created at the id
// after that is never removed by the close.
func TestCloseTab_ARecordMadeOnceTheDraftsHeaderWentSurvivesItsClose(t *testing.T) {
	store, err := chat.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("Setup: chat.NewStore: %v", err)
	}
	race := &createAfterSweep{headerGoneAfterSample: &headerGoneAfterSample{Store: store, t: t}}
	h := newEscalationHost(t, race, retentionOn)
	draft := createBot(t, h.mem, "op-draft")
	tab := h.mem.tabForChat(draft)
	race.id = draft

	if _, _, err := h.mem.closeTab(t.Context(), tab, "op-close", true, nil); err != nil {
		t.Fatalf("closeTab(draft) = %v", err)
	}

	if !race.created {
		t.Fatal("the record was never made again inside the close")
	}
	c, ok := store.Get(t.Context(), draft)
	if !ok || c.CurrentModeID != "planner" {
		t.Errorf("the record made after the header went = %+v, %v; want it kept", c, ok)
	}
}
