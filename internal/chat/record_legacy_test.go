package chat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// legacyChat rewrites id's header as one written before Record existed, last used at updatedAt.
func legacyChat(t *testing.T, s *Store, id marotte.ChatID, updatedAt int64) {
	t.Helper()
	rewriteChat(t, s, id, func(c *marotte.Chat) {
		c.Record = ""
		c.UpdatedAt = updatedAt
	})
}

// onDiskChat reads id's header straight from its file.
func onDiskChat(t *testing.T, s *Store, id marotte.ChatID) marotte.Chat {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.dir, string(id), headerFileName))
	if err != nil {
		t.Fatalf("read chat %s: %v", id, err)
	}
	var c marotte.Chat
	if err := json.Unmarshal(data, &c); err != nil {
		t.Fatalf("unmarshal chat %s: %v", id, err)
	}
	return c
}

// A header written before Record existed is served by List alone, with no earlier Lookup, carrying an identity the
// store persisted, and the mint leaves UpdatedAt as it was, so the chat neither moves in History nor restarts its
// retention clock.
func TestList_ServesALegacyHeaderWithAPersistedRecord(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1")
	const updatedAt = int64(1_700_000_000_000)
	legacyChat(t, s, "c1", updatedAt)

	rows, err := s.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if len(rows) != 1 || rows[0].Record == "" {
		t.Fatalf("List = %+v, want one row with a record", rows)
	}
	disk := onDiskChat(t, s, "c1")
	if disk.Record != rows[0].Record {
		t.Errorf("persisted record %q, served %q; want the served one persisted", disk.Record, rows[0].Record)
	}
	if disk.UpdatedAt != updatedAt || int64(rows[0].UpdatedAt) != updatedAt {
		t.Errorf("UpdatedAt on disk %d, served %d; want %d kept", disk.UpdatedAt, rows[0].UpdatedAt, updatedAt)
	}
	if again, err := s.List(t.Context()); err != nil || len(again) != 1 || again[0].Record != rows[0].Record {
		t.Errorf("a second List = %+v, want the same record %q", again, rows[0].Record)
	}
}

// Two first reads of a legacy header at once persist one identity: both run under the record lock, and the second
// re-reads the first's write.
func TestLookup_ConcurrentFirstReadsOfALegacyHeaderPersistOneRecord(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1")
	legacyChat(t, s, "c1", 1_700_000_000_000)

	const readers = 16
	got := make([]string, readers)
	var wg sync.WaitGroup
	for i := range readers {
		wg.Go(func() {
			c, found, err := s.Lookup(t.Context(), "c1")
			if err != nil || !found {
				t.Errorf("Lookup = %v, %v", found, err)
				return
			}
			got[i] = string(c.Record)
		})
	}
	wg.Wait()

	disk := onDiskChat(t, s, "c1")
	if disk.Record == "" {
		t.Fatal("no record was persisted")
	}
	for i, r := range got {
		if r != string(disk.Record) {
			t.Errorf("reader %d got %q, persisted %q", i, r, disk.Record)
		}
	}
}

// The list scan never serves a legacy row it could not give a record: when the chat is gone by the time of its
// Lookup, the row is dropped from this answer.
func TestList_DropsALegacyRowWhoseChatIsGoneAtItsLookup(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1")
	seedChat(t, s, "c2")
	legacyChat(t, s, "c1", 1_700_000_000_000)
	prev := beforeLegacyLookup
	beforeLegacyLookup = func(id marotte.ChatID) {
		if err := os.RemoveAll(filepath.Join(s.dir, string(id))); err != nil {
			t.Errorf("remove %s: %v", id, err)
		}
	}
	t.Cleanup(func() { beforeLegacyLookup = prev })

	rows, err := s.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if len(rows) != 1 || rows[0].ID != "c2" || rows[0].Record == "" {
		t.Errorf("List = %+v, want only c2 with its record", rows)
	}
}
