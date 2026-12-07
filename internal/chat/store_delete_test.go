package chat

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// A session a concurrent writer records while the chat is deleted is either in the chain the
// delete answers, so its teardown removes it, or refused: never recorded and missed.
func TestDelete_ASessionRecordedConcurrentlyIsInItsChainOrRefused(t *testing.T) {
	s, _ := newTestStore(t)
	for i := range 40 {
		chatID := marotte.ChatID("c" + strconv.Itoa(i))
		if _, err := s.Mutate(t.Context(), chatID, func(c *marotte.Chat, _ bool) bool {
			c.RecordSession("s0")
			return true
		}); err != nil {
			t.Fatalf("Setup: seed %s: %v", chatID, err)
		}

		var (
			mu       sync.Mutex
			recorded = []string{"s0"}
			wg       sync.WaitGroup
		)
		start := make(chan struct{})
		wg.Go(func() {
			<-start
			for n := 1; ; n++ {
				sid := "s" + strconv.Itoa(n)
				version, err := s.Mutate(t.Context(), chatID, func(c *marotte.Chat, exists bool) bool {
					if !exists {
						return false
					}
					c.RecordSession(sid)
					return true
				})
				if err != nil || version == "" {
					if err != nil && !errors.Is(err, ErrTombstoned) {
						t.Errorf("Mutate(%s) record %s = %v, want success or ErrTombstoned", chatID, sid, err)
					}
					return
				}
				mu.Lock()
				recorded = append(recorded, sid)
				mu.Unlock()
			}
		})
		close(start)
		chain, err := deleteCurrent(t, s, chatID)
		wg.Wait()
		if err != nil {
			t.Fatalf("Delete(%s) = %v", chatID, err)
		}
		for _, sid := range recorded {
			if !slices.Contains(chain, sid) {
				t.Fatalf("Delete(%s) chain = %v, missing %s that a concurrent write recorded (recorded %v)", chatID, chain, sid, recorded)
			}
		}
	}
}

// A conditional delete names a record its caller read; with no header at the id there is no such record, so it
// removes nothing, not even the files a header-less directory holds, and says the record is absent.
func TestDeleteIf_AMissingHeaderRemovesNothingAndAnswersAbsent(t *testing.T) {
	s, b := newTestStore(t)
	dir, err := s.pathFor("c1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	survivor := filepath.Join(dir, "transcript.jsonl")
	if err := os.WriteFile(survivor, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b.reset()

	_, deleted, err := s.DeleteIf(t.Context(), "c1", "r-sampled", func(*marotte.Chat) bool { return true })

	if deleted || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("DeleteIf = deleted %v, %v; want not deleted and os.ErrNotExist", deleted, err)
	}
	if _, err := os.Stat(survivor); err != nil {
		t.Errorf("the header-less directory's file was removed: %v", err)
	}
	if len(b.events) != 0 {
		t.Errorf("a refused delete broadcast %+v", b.events)
	}
}

// A record's identity is minted at creation and kept by every write, so a record made later at a deleted id has
// another, whatever the clock says.
func TestMutate_MintsARecordIdentityNoWriteMoves(t *testing.T) {
	s, _ := newTestStore(t)
	if _, err := s.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "A"; return true }); err != nil {
		t.Fatal(err)
	}
	first, _, _ := s.Lookup(t.Context(), "c1")
	if first.Record == "" {
		t.Fatal("a created record has no identity")
	}
	if _, err := s.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.Record = "r-forged"; return true }); err != nil {
		t.Fatal(err)
	}
	if again, _, _ := s.Lookup(t.Context(), "c1"); again.Record != first.Record {
		t.Errorf("a write moved the identity to %q, want %q", again.Record, first.Record)
	}
	if _, err := s.Mutate(t.Context(), "c2", func(c *marotte.Chat, _ bool) bool { c.Name = "B"; return true }); err != nil {
		t.Fatal(err)
	}
	if other, _, _ := s.Lookup(t.Context(), "c2"); other.Record == first.Record {
		t.Errorf("two records share the identity %q", first.Record)
	}
}

// A close's delete of a doomed record whose header is gone sweeps what the directory still holds under the same
// lock that found it gone, and answers deleted.
func TestDeleteDoomed_AMissingHeaderSweepsTheDirectory(t *testing.T) {
	s, b := newTestStore(t)
	dir, err := s.pathFor("c1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "transcript.jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b.reset()
	logs := captureStoreSlog(t)

	outcome, _, err := s.DeleteDoomed(t.Context(), DoomedSample{Chat: "c1", Record: "r-sampled"}, func(*marotte.Chat) bool { return true })

	if outcome != DoomedSwept || err != nil {
		t.Fatalf("DeleteDoomed = %v, %v; want swept", outcome, err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the header-less directory survived (stat: %v)", err)
	}
	if len(b.events) != 1 || b.events[0].Type != "chat_deleted" {
		t.Errorf("events = %+v, want one chat_deleted", b.events)
	}
	if got := logs.String(); !strings.Contains(got, "swept a header-less directory") || strings.Contains(got, "no-op") {
		t.Errorf("log = %q, want the sweep logged and no no-op", got)
	}
}

// createOnDelete records the frames it is handed and, at the first chat_deleted, starts a create of the same id and
// gives it time to run: a create that was waiting on the chat's lock.
type createOnDelete struct {
	s       *Store
	mu      sync.Mutex
	order   []marotte.EventType
	held    bool
	created chan error
}

func (p *createOnDelete) Broadcast(ctx context.Context, e marotte.ServerEvent) {
	if e.Type == marotte.EventChatDeleted && p.created == nil {
		lock := p.s.lock(e.ChatID)
		p.held = !lock.TryLock()
		if !p.held {
			lock.Unlock()
		}
		p.created = make(chan error, 1)
		go func() {
			_, err := p.s.Mutate(context.WithoutCancel(ctx), e.ChatID, func(c *marotte.Chat, _ bool) bool {
				c.Name = "new"
				return true
			})
			p.created <- err
		}()
		time.Sleep(50 * time.Millisecond)
	}
	p.mu.Lock()
	p.order = append(p.order, e.Type)
	p.mu.Unlock()
}

// The sweep announces chat_deleted before the chat's lock drops and fences the id, so a create waiting on that lock is
// refused until the teardown ends, and one after EndTeardown is a new record announced after the delete.
func TestDeleteDoomed_AnnouncesTheSweepBeforeACreateWaitingOnTheLock(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	probe := &createOnDelete{s: s}
	WithBroadcaster(probe)(s)
	dir, err := s.pathFor("c1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	outcome, chain, err := s.DeleteDoomed(t.Context(), DoomedSample{Chat: "c1", Record: "r-sampled"}, func(*marotte.Chat) bool { return true })
	if outcome != DoomedSwept || err != nil {
		t.Fatalf("DeleteDoomed = %v, %v; want swept", outcome, err)
	}
	if probe.created == nil {
		t.Fatal("no chat_deleted was announced")
	}
	if err := <-probe.created; !errors.Is(err, ErrInTeardown) {
		t.Fatalf("the create waiting on the lock = %v, want ErrInTeardown", err)
	}
	s.EndTeardown("c1", chain)
	if _, err := s.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "new"; return true }); err != nil {
		t.Fatalf("a create after EndTeardown: %v", err)
	}

	if !probe.held {
		t.Error("chat_deleted was announced after the chat's lock dropped")
	}
	probe.mu.Lock()
	defer probe.mu.Unlock()
	if want := []marotte.EventType{marotte.EventChatDeleted, marotte.EventChatCreated}; !slices.Equal(probe.order, want) {
		t.Errorf("frames = %v, want %v", probe.order, want)
	}
	if c, ok, _ := s.Lookup(t.Context(), "c1"); !ok || c.Name != "new" {
		t.Errorf("the record created after the sweep = %+v, %v; want it kept", c, ok)
	}
}
