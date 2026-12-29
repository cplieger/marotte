package agent

import (
	"context"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/chat/chattest"
	"github.com/cplieger/marotte/internal/marotte"
)

// deletedHook is a store broadcaster that runs onDeleted, under the store's record lock, before relaying chat_deleted.
type deletedHook struct {
	h         *Runtime
	onDeleted func()
}

func (d deletedHook) Broadcast(ctx context.Context, e marotte.ServerEvent) {
	if e.Type == marotte.EventChatDeleted && d.onDeleted != nil {
		d.onDeleted()
	}
	d.h.Broadcast(ctx, e)
}

// TestChatDeleted_TheWiredBroadcastTakesNoLifecycleLock pins that the runtime's chat_deleted path, which the store
// runs under the record lock, never waits on the chat's lifecycle mutex: a holder of that mutex reading the same
// record (the replay's underLifecycle order) would deadlock with it.
func TestChatDeleted_TheWiredBroadcastTakesNoLifecycleLock(t *testing.T) {
	h, _, _ := newTestHub(t)
	h.coord.turns.testLifecycle("c1")
	hook := &deletedHook{h: h}
	st, err := chattest.Open(t, t.TempDir(), chat.WithBroadcaster(hook))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "c1"; return true }); err != nil {
		t.Fatalf("Setup: seed c1: %v", err)
	}
	c, found, err := st.Lookup(t.Context(), "c1")
	if err != nil || !found {
		t.Fatalf("Setup: lookup c1 = %v, %v", found, err)
	}
	holding := make(chan struct{})
	holderDone := make(chan error, 1)
	hook.onDeleted = func() {
		go func() {
			holderDone <- h.coord.turns.withLifecycle(context.Background(), "c1", func(*chatLifecycle) error {
				close(holding)
				_, _, err := st.Lookup(context.Background(), "c1")
				return err
			})
		}()
		<-holding
	}

	deleted := make(chan error, 1)
	go func() {
		_, err := st.Delete(context.Background(), "c1", c.Record)
		deleted <- err
	}()

	select {
	case err := <-deleted:
		if err != nil {
			t.Errorf("Delete = %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Delete did not return: the chat_deleted broadcast waited on the lifecycle mutex its holder keeps")
	}
	select {
	case err := <-holderDone:
		if err != nil {
			t.Errorf("the lifecycle holder's read = %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the lifecycle holder's read did not return")
	}
}
