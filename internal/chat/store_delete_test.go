package chat

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"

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
		chain, err := s.Delete(t.Context(), chatID)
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

	_, deleted, err := s.DeleteIf(t.Context(), "c1", func(*marotte.Chat) bool { return true })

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
	first, _ := s.Get(t.Context(), "c1")
	if first.Record == "" {
		t.Fatal("a created record has no identity")
	}
	if _, err := s.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.Record = "r-forged"; return true }); err != nil {
		t.Fatal(err)
	}
	if again, _ := s.Get(t.Context(), "c1"); again.Record != first.Record {
		t.Errorf("a write moved the identity to %q, want %q", again.Record, first.Record)
	}
	if _, err := s.Mutate(t.Context(), "c2", func(c *marotte.Chat, _ bool) bool { c.Name = "B"; return true }); err != nil {
		t.Fatal(err)
	}
	if other, _ := s.Get(t.Context(), "c2"); other.Record == first.Record {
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

	_, deleted, err := s.DeleteDoomed(t.Context(), "c1", func(*marotte.Chat) bool { return true })

	if !deleted || err != nil {
		t.Fatalf("DeleteDoomed = deleted %v, %v; want deleted", deleted, err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the header-less directory survived (stat: %v)", err)
	}
	if len(b.events) != 1 || b.events[0].Type != "chat_deleted" {
		t.Errorf("events = %+v, want one chat_deleted", b.events)
	}
}
