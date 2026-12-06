package command

import (
	"net/http"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// A second press of the same delete before the first retry fires names a record that is gone, so it is refused
// with chat_not_found and schedules nothing: a second timer would clear the count the first one keeps and start a
// fresh schedule, so a tab whose writes keep failing would be retried past the bound.
func TestDeleteChatAndCloseTabs_ASecondDeleteLeavesOnePendingRetry(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	mem, flaky, _ := newFlakyMembership(t, store)
	retries := make(chan func(), 4)
	mem.afterFunc = func(_ time.Duration, f func()) { retries <- f }
	opened := createChat(t, mem, "op-a")
	chatID := marotte.ChatID(opened.Chat.ID)
	flaky.openFails(0)
	flaky.setFailCloses(4)

	press := pressAt(t.Context(), mem, chatID)
	if err := mem.DeleteChatAndCloseTabs(t.Context(), chatID, "op-del-1", nil, press); err != nil {
		t.Fatalf("DeleteChatAndCloseTabs(op-del-1) = %v", err)
	}
	if err := mem.DeleteChatAndCloseTabs(t.Context(), chatID, "op-del-2", nil, press); statusOf(err) != http.StatusConflict || reasonOf(err) != reasonChatGone {
		t.Fatalf("DeleteChatAndCloseTabs(op-del-2) = %d %q (%v), want 409 %s", statusOf(err), reasonOf(err), err, reasonChatGone)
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

	if err := mem.DeleteChatAndCloseTabs(t.Context(), parentID, "op-del", nil, pressAt(t.Context(), mem, parentID)); err != nil {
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
