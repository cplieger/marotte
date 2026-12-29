package command

// The coordinator under concurrency: each case asserts an INVARIANT, not an outcome, because who
// wins legitimately varies. Run under -race.

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/tabs"
)

// TestMembership_ConcurrentCreateAndDeleteOfOneChat asserts a biconditional rather than a winner:
// the chat exists if and only if it has a tab.
func TestMembership_ConcurrentCreateAndDeleteOfOneChat(t *testing.T) {
	for i := range 40 {
		store := newChats(t)
		mem, st := newRacedMembership(t, store)
		first := createChat(t, mem, "op-race")
		chatID := marotte.ChatID(first.Chat.ID)

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = mem.CreateChatAndOpen(t.Context(), &ChatCreate{
				OpID: "op-race", Init: func(c *marotte.Chat) { c.Name = "racer" },
			})
		}()
		go func() {
			defer wg.Done()
			_ = mem.DeleteChatAndCloseTabs(t.Context(), chatID, "op-del", nil, pressAt(t.Context(), mem, chatID))
		}()
		wg.Wait()

		_, chatExists, _ := store.Lookup(t.Context(), chatID)
		hasTab := len(tabIDsFor(st, chatID)) > 0
		if chatExists != hasTab {
			t.Fatalf("iteration %d: chat exists = %v but has a tab = %v; the two stores must agree",
				i, chatExists, hasTab)
		}
	}
}

// TestMembership_TwoOpensRaceForTheFinalSlot: exactly one wins, the loser gets the 409, and the set
// lands EXACTLY at MaxOpenTabs, which catches a check-then-act reservation.
func TestMembership_TwoOpensRaceForTheFinalSlot(t *testing.T) {
	store := newChats(t)
	mem, st := newRacedMembership(t, store)
	fillTabs(t, mem, tabs.MaxOpenTabs-1)
	seedRecord(t, store, "c-alpha")
	seedRecord(t, store, "c-beta")
	for i := range 20 {
		var wg sync.WaitGroup
		opened, errs := make([]TabOpened, 2), make([]error, 2)
		for j, ref := range []string{"c-alpha", "c-beta"} {
			wg.Go(func() {
				opened[j], errs[j] = mem.OpenTab(t.Context(),
					marotte.OpenTab{Kind: marotte.TabKindChat, Ref: ref}, "op-race")
			})
		}
		wg.Wait()

		winner := ""
		for j, err := range errs {
			switch {
			case err == nil && winner == "":
				winner = opened[j].Subject.ID
			case errors.Is(err, errTabsFull):
			default:
				t.Fatalf("iteration %d: the opens answered %v, want one of them opened and errTabsFull", i, errs)
			}
		}
		if open, _ := st.List(); winner == "" || len(open) != tabs.MaxOpenTabs {
			t.Fatalf("iteration %d: the set holds %d tabs, want exactly %d: the limit is the limit",
				i, len(open), tabs.MaxOpenTabs)
		}
		if _, _, err := mem.closeTab(t.Context(), winner, "op-close", true, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func newRacedMembership(t *testing.T, chats testChats) (*Membership, *tabs.Store) {
	t.Helper()
	st := openTabs(t, chats)
	bus := &tabBus{}
	return newMembership(&membershipDeps{
		Chats: chats, Tabs: st, Bus: bus, Teardown: &recordingTeardown{},
	}), st
}

// hookedChats runs a hook the first time Lookup is called for a chat, inside the coordinator's
// critical section, so the lock's effect is observed rather than sampled.
type hookedChats struct {
	*chat.Store
	hook func()
	on   marotte.ChatID
	once sync.Once
}

func (h *hookedChats) Lookup(ctx context.Context, id marotte.ChatID) (*marotte.Chat, bool, error) {
	c, ok, err := h.Store.Lookup(ctx, id)
	if id == h.on {
		h.once.Do(h.hook)
	}
	return c, ok, err
}

// TestMembership_ADeleteCannotInterleaveWithACreate fires the hook inside CreateChatAndOpen,
// between its record read and its tab write, the one window a delete could split.
func TestMembership_ADeleteCannotInterleaveWithACreate(t *testing.T) {
	inner := newChats(t)
	chats := &hookedChats{Store: inner}
	st := openTabs(t, chats)
	mem := newMembership(&membershipDeps{
		Chats: chats, Tabs: st, Bus: &tabBus{}, Teardown: &recordingTeardown{},
	})
	first := createChat(t, mem, "op-race")
	chatID := marotte.ChatID(first.Chat.ID)

	deleted := make(chan struct{})
	chats.on = chatID
	chats.hook = func() {
		go func() {
			defer close(deleted)
			_ = mem.DeleteChatAndCloseTabs(context.Background(), chatID, "op-del", nil, pressAt(context.Background(), mem, chatID))
		}()
		select {
		case <-deleted:
		case <-time.After(300 * time.Millisecond):
		}
	}

	opened, err := mem.CreateChatAndOpen(t.Context(), &ChatCreate{
		OpID: "op-race", Init: func(c *marotte.Chat) { c.Name = "racer" },
	})
	if err != nil {
		t.Fatalf("the replayed create = %v, want it to succeed", err)
	}
	<-deleted

	if _, ok, _ := inner.Lookup(t.Context(), chatID); ok {
		t.Fatal("the chat record survived its delete")
	}
	if got := tabIDsFor(st, chatID); len(got) != 0 {
		t.Errorf("tabs %v survived for a deleted chat (the create returned subject %q); the operation "+
			"lock is what stops a delete landing between a create's record read and its tab write",
			got, opened.Subject.ID)
	}
}
