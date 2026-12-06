package chat

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat/archive"
	"github.com/cplieger/marotte/internal/marotte"
)

// recordOf answers id's persisted record identity.
func recordOf(t *testing.T, s *Store, id marotte.ChatID) marotte.RecordID {
	t.Helper()
	c, found, err := s.Lookup(t.Context(), id)
	if err != nil || !found {
		t.Fatalf("Lookup(%s) = %v, %v", id, found, err)
	}
	return c.Record
}

// replaceRecord deletes id's record and creates another at the same id, answering both identities.
func replaceRecord(t *testing.T, s *Store, id marotte.ChatID) (old, replacement marotte.RecordID) {
	t.Helper()
	seedChat(t, s, id, "sess_old")
	old = recordOf(t, s, id)
	if _, err := s.Delete(t.Context(), id, old); err != nil {
		t.Fatalf("Delete(%s): %v", id, err)
	}
	s.EndTeardown(id, []string{"sess_old"})
	forgetTombstone(s, id)
	seedChat(t, s, id, "sess_new")
	return old, recordOf(t, s, id)
}

// currentRecord is the record at id now, "" when there is none.
func currentRecord(t *testing.T, s *Store, id marotte.ChatID) marotte.RecordID {
	t.Helper()
	if c, found, err := s.Lookup(t.Context(), id); err == nil && found {
		return c.Record
	}
	return ""
}

// deleteCurrent deletes whatever record holds id now, as a press that read it would, then ends the fence as the
// teardown job does when it returns.
func deleteCurrent(t *testing.T, s *Store, id marotte.ChatID) ([]string, error) {
	t.Helper()
	chain, err := s.Delete(t.Context(), id, currentRecord(t, s, id))
	if err == nil {
		s.EndTeardown(id, chain)
	}
	return chain, err
}

func forgetTombstone(s *Store, id marotte.ChatID) {
	s.tombMu.Lock()
	delete(s.tombstone, id)
	s.tombMu.Unlock()
}

// Every guarded delete names a record: an identity that is not the one at the id, the empty one included, removes
// nothing and announces nothing.
func TestDeleteIf_ARecordThatIsNotTheOneAtTheIdRemovesNothing(t *testing.T) {
	for name, stale := range map[string]func(old marotte.RecordID) marotte.RecordID{
		"the replaced record": func(old marotte.RecordID) marotte.RecordID { return old },
		"the empty identity":  func(marotte.RecordID) marotte.RecordID { return "" },
	} {
		t.Run(name, func(t *testing.T) {
			s, b := newTestStore(t)
			old, replacement := replaceRecord(t, s, "c1")
			b.reset()

			_, deleted, err := s.DeleteIf(t.Context(), "c1", stale(old), func(*marotte.Chat) bool { return true })

			if deleted || !errors.Is(err, ErrRecordReplaced) {
				t.Errorf("DeleteIf = deleted %v, %v; want not deleted and ErrRecordReplaced", deleted, err)
			}
			if got := recordOf(t, s, "c1"); got != replacement {
				t.Errorf("record at the id = %q, want the replacement %q kept", got, replacement)
			}
			if frames := b.snapshot(); len(frames) != 0 {
				t.Errorf("a refused delete broadcast %+v", frames)
			}
		})
	}
}

// A delete fences the id until the teardown that follows it ends: a create at the id is refused with ErrInTeardown
// until EndTeardown, and a session of the removed chain cannot be bound to another record meanwhile.
func TestDelete_FencesTheIdUntilEndTeardown(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1", "sess_a")
	record := recordOf(t, s, "c1")

	chain, err := s.Delete(t.Context(), "c1", record)
	if err != nil {
		t.Fatalf("Delete = %v", err)
	}
	forgetTombstone(s, "c1")

	if _, err := s.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "B"; return true }); !errors.Is(err, ErrInTeardown) {
		t.Errorf("a create during the teardown = %v, want ErrInTeardown", err)
	}
	if !s.SessionInTeardown("sess_a") {
		t.Error("the removed chain's session is not in teardown")
	}

	s.EndTeardown("c1", chain)

	if _, err := s.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "B"; return true }); err != nil {
		t.Errorf("a create after EndTeardown = %v, want it made", err)
	}
}

// A remove that fails leaves no fence behind: the same hold that installed the marker ends it.
func TestDeleteIf_AFailedRemoveEndsTheMarkerItInstalled(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1", "sess_a")
	record := recordOf(t, s, "c1")
	fault := errors.New("injected remove fault")
	prev := removeDirFault
	removeDirFault = func(marotte.ChatID) error { return fault }
	t.Cleanup(func() { removeDirFault = prev })

	_, deleted, err := s.DeleteIf(t.Context(), "c1", record, nil)

	if deleted || !errors.Is(err, fault) {
		t.Fatalf("DeleteIf = deleted %v, %v; want the remove's error", deleted, err)
	}
	if s.inTeardown("c1") || s.SessionInTeardown("sess_a") {
		t.Error("a failed remove left its teardown marker standing")
	}
}

// A close's doomed delete acts only on the record it sampled: a replacement that won the lock is reported replaced
// and keeps its header, its directory and its sessions, and nothing is announced or fenced.
func TestDeleteDoomed_AReplacementThatWonTheLockIsKept(t *testing.T) {
	s, b := newTestStore(t)
	old, replacement := replaceRecord(t, s, "c1")
	b.reset()

	outcome, chain, err := s.DeleteDoomed(t.Context(), DoomedSample{Chat: "c1", Record: old, Chain: []string{"sess_old"}},
		func(*marotte.Chat) bool { return true })

	if err != nil || outcome != DoomedReplaced || chain != nil {
		t.Fatalf("DeleteDoomed = %v, %v, %v; want DoomedReplaced, no chain, nil", outcome, chain, err)
	}
	if got := recordOf(t, s, "c1"); got != replacement {
		t.Errorf("record at the id = %q, want the replacement %q", got, replacement)
	}
	if frames := b.snapshot(); len(frames) != 0 {
		t.Errorf("a replaced outcome broadcast %+v", frames)
	}
	if s.inTeardown("c1") || s.SessionInTeardown("sess_new") {
		t.Error("a replaced outcome installed a teardown marker")
	}
}

// The sweep of a sampled record whose header went keeps the sample's facts: it answers the sampled chain, fences the
// id and its sessions until EndTeardown, and its chat_deleted carries a chats stamp like any other deletion.
func TestDeleteDoomed_TheSweepOfASampledRecordKeepsItsFacts(t *testing.T) {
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
	sample := DoomedSample{Chat: "c1", Record: "r-sampled", Chain: []string{"sess_a"}}

	outcome, chain, err := s.DeleteDoomed(t.Context(), sample, func(*marotte.Chat) bool { return true })

	if err != nil || outcome != DoomedSwept {
		t.Fatalf("DeleteDoomed = %v, %v; want DoomedSwept", outcome, err)
	}
	if len(chain) != 1 || chain[0] != "sess_a" {
		t.Errorf("chain = %v, want the sample's [sess_a]", chain)
	}
	frames := b.snapshot()
	if len(frames) != 1 || frames[0].Type != marotte.EventChatDeleted || frames[0].Subject == nil ||
		frames[0].Subject.Kind != "chats" || frames[0].Subject.Version == "" {
		t.Errorf("broadcast %+v, want one chat_deleted with a chats stamp", frames)
	}
	if !s.inTeardown("c1") || !s.SessionInTeardown("sess_a") {
		t.Error("the sweep installed no teardown marker for the id and the sampled chain")
	}
}

// The retention purge removes only the record its scan listed: one recreated at the id afterwards is kept, and the
// empty identity matches no record.
func TestPurgeIdle_ARecordRecreatedAfterTheScanIsKept(t *testing.T) {
	for name, stale := range map[string]func(old marotte.RecordID) marotte.RecordID{
		"the replaced record": func(old marotte.RecordID) marotte.RecordID { return old },
		"the empty identity":  func(marotte.RecordID) marotte.RecordID { return "" },
	} {
		t.Run(name, func(t *testing.T) {
			s, b := newTestStore(t)
			old, replacement := replaceRecord(t, s, "c1")
			ageChat(t, s, "c1", 3*purgeWindow)
			b.reset()

			v, err := s.PurgeIdle(t.Context(), "c1", stale(old), time.Now().Add(-purgeWindow))

			if err != nil || v.Outcome == archive.PurgePurged {
				t.Fatalf("PurgeIdle = %+v, %v; want not purged", v, err)
			}
			if got := recordOf(t, s, "c1"); got != replacement {
				t.Errorf("record at the id = %q, want the replacement %q", got, replacement)
			}
			if frames := b.snapshot(); len(frames) != 0 {
				t.Errorf("a refused purge broadcast %+v", frames)
			}
		})
	}
}
