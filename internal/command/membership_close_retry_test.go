package command

import (
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// A second delete of the same chat before the first retry fires reaches closeTabsFor again (deleting a missing
// record succeeds). It must join the pending retry: a second timer would clear the count the first one keeps and
// start a fresh schedule, so a tab whose writes keep failing would be retried past the bound.
func TestDeleteChatAndCloseTabs_ASecondDeleteJoinsThePendingRetry(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	mem, flaky, _ := newFlakyMembership(t, store)
	retries := make(chan func(), 4)
	mem.afterFunc = func(_ time.Duration, f func()) { retries <- f }
	opened := createChat(t, mem, "op-a")
	chatID := marotte.ChatID(opened.Chat.ID)
	flaky.openFails(0)
	flaky.setFailCloses(4)

	for _, op := range []string{"op-del-1", "op-del-2"} {
		if err := mem.DeleteChatAndCloseTabs(t.Context(), chatID, op, nil); err != nil {
			t.Fatalf("DeleteChatAndCloseTabs(%s) = %v", op, err)
		}
	}

	if n := len(retries); n != 1 {
		t.Fatalf("%d close retries pending after two deletes, want 1", n)
	}
	(<-retries)()
	if got := tabIDsFor(flaky.Store, chatID); len(got) != 0 {
		t.Fatalf("tabs %v still open after the retry, want %s closed", got, opened.Subject.ID)
	}
	if n := len(retries); n != 0 {
		t.Errorf("%d retries scheduled after the close committed, want none", n)
	}
}

// A delayed close that closes a descendant's tab commits that chat's close, as an immediate close does, and owes
// retention the same wake: without it the purge waits out its idle backoff before it sees the descendant.
func TestDeleteChatAndCloseTabs_ARetryThatClosesADescendantWakesRetention(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	mem, flaky, _ := newFlakyMembership(t, store)
	retries := make(chan func(), 1)
	mem.afterFunc = func(_ time.Duration, f func()) { retries <- f }
	parent := createChat(t, mem, "op-p")
	parentID := marotte.ChatID(parent.Chat.ID)
	openChild(t, mem, store, "c-child", parent.Subject.ID)
	wakes := 0
	mem.SetRetentionWake(func() { wakes++ })
	flaky.openFails(0)
	flaky.setFailCloses(2)

	if err := mem.DeleteChatAndCloseTabs(t.Context(), parentID, "op-del", nil); err != nil {
		t.Fatalf("DeleteChatAndCloseTabs = %v", err)
	}
	if wakes != 0 {
		t.Fatalf("retention woken %d times before any tab closed, want 0", wakes)
	}
	(<-retries)()

	if got := tabIDsFor(flaky.Store, "c-child"); len(got) != 0 {
		t.Fatalf("the descendant's tabs %v are still open after the retry", got)
	}
	if wakes != 1 {
		t.Errorf("retention woken %d times by the retry that closed a descendant, want 1", wakes)
	}
}
