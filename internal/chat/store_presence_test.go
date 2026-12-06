package chat

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// breakHeader makes chatID's header unstattable without root by putting a file where its
// directory was (ENOTDIR), and answers the repair that puts the directory back.
func breakHeader(t *testing.T, s *Store, chatID marotte.ChatID) (repair func()) {
	t.Helper()
	dir := filepath.Join(s.Dir(), string(chatID))
	aside := dir + ".aside"
	if err := os.Rename(dir, aside); err != nil {
		t.Fatalf("Setup: move %s aside: %v", dir, err)
	}
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatalf("Setup: file in place of %s: %v", dir, err)
	}
	return func() {
		if err := os.Remove(dir); err != nil {
			t.Fatalf("repair: remove %s: %v", dir, err)
		}
		if err := os.Rename(aside, dir); err != nil {
			t.Fatalf("repair: restore %s: %v", dir, err)
		}
	}
}

func TestChatGone_TellsAFaultFromAnAbsence(t *testing.T) {
	s, _ := newTestStore(t)
	if _, err := s.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "A"; return true }); err != nil {
		t.Fatalf("Setup: seed c1: %v", err)
	}
	if _, err := s.Mutate(t.Context(), "c2", func(c *marotte.Chat, _ bool) bool { c.Name = "B"; return true }); err != nil {
		t.Fatalf("Setup: seed c2: %v", err)
	}
	if _, err := s.Delete(t.Context(), "c2"); err != nil {
		t.Fatalf("Setup: delete c2: %v", err)
	}

	for _, tc := range []struct {
		id   marotte.ChatID
		want bool
	}{{"c1", false}, {"c2", true}, {"never", true}} {
		if gone, err := s.ChatGone(t.Context(), tc.id); gone != tc.want || err != nil {
			t.Errorf("ChatGone(%s) = %v, %v; want %v, nil", tc.id, gone, err, tc.want)
		}
	}
	repair := breakHeader(t, s, "c1")
	if gone, err := s.ChatGone(t.Context(), "c1"); gone || err == nil {
		t.Errorf("ChatGone(c1) with its header unstattable = %v, %v; want false and the fault", gone, err)
	}
	repair()
	if gone, err := s.ChatGone(t.Context(), "c1"); gone || err != nil {
		t.Errorf("ChatGone(c1) once storage recovered = %v, %v; want false, nil", gone, err)
	}
}

// A chat directory with no header yet is a create holding the chat's lock before its first header
// rename: absence is proven only under that lock, so the verdict waits for the create.
func TestChatGone_AChatMidCreateIsNotGone(t *testing.T) {
	s, _ := newTestStore(t)
	m := s.lock("b")
	m.Lock()
	if err := os.Mkdir(filepath.Join(s.dir, "b"), dirMode); err != nil {
		m.Unlock()
		t.Fatalf("Setup: mkdir: %v", err)
	}
	type answer struct {
		gone bool
		err  error
	}
	got := make(chan answer, 1)
	go func() {
		gone, err := s.ChatGone(t.Context(), "b")
		got <- answer{gone, err}
	}()
	select {
	case a := <-got:
		m.Unlock()
		t.Fatalf("ChatGone(b) = %v, %v while b's create held its lock, want it to wait for the create", a.gone, a.err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := s.header("b").write(t.Context(), &marotte.Chat{ID: "b", Name: "b"}); err != nil {
		m.Unlock()
		t.Fatalf("Setup: write header: %v", err)
	}
	m.Unlock()
	if a := <-got; a.gone || a.err != nil {
		t.Errorf("ChatGone(b) = %v, %v after its create, want false, nil", a.gone, a.err)
	}
}

// A turn read that fails is an error, never a turn the log does not hold, which the digest
// answers as gone.
func TestTurnSeq_AnUnreadLogIsAnError(t *testing.T) {
	s, _ := newTestStore(t)
	if _, err := s.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "A"; return true }); err != nil {
		t.Fatalf("Setup: seed c1: %v", err)
	}
	repair := breakHeader(t, s, "c1")
	defer repair()
	if _, held, err := s.TurnSeq(t.Context(), "c1", "t1"); held || err == nil || errors.Is(err, ErrChatNotFound) {
		t.Errorf("TurnSeq(c1) with its header unstattable = held %v, %v; want the storage fault", held, err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, held, err := s.TurnSeq(ctx, "c1", "t1"); held || !errors.Is(err, context.Canceled) {
		t.Errorf("TurnSeq(c1) on a cancelled ctx = held %v, %v; want context.Canceled", held, err)
	}
}

// A log read on an unstattable header reports the fault, never ErrChatNotFound, which its
// callers read as the chat's deletion.
func TestPromptReceipt_AnUnreadableHeaderIsNotChatNotFound(t *testing.T) {
	s, _ := newTestStore(t)
	if _, err := s.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "A"; return true }); err != nil {
		t.Fatalf("Setup: seed c1: %v", err)
	}
	repair := breakHeader(t, s, "c1")
	defer repair()

	_, err := s.PromptReceipt(t.Context(), "c1", "p1")
	if err == nil || errors.Is(err, ErrChatNotFound) || errors.Is(err, ErrTombstoned) {
		t.Errorf("PromptReceipt(c1) with its header unstattable = %v, want the storage fault", err)
	}
}

func TestPublishIfPresent_PublishesOnlyAPresentRecordAndUnderItsLock(t *testing.T) {
	s, _ := newTestStore(t)
	if _, err := s.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "A"; return true }); err != nil {
		t.Fatalf("Setup: seed c1: %v", err)
	}

	published, lockHeld := false, false
	got := s.PublishIfPresent(t.Context(), "c1", func() {
		published = true
		m := s.lock("c1")
		if lockHeld = !m.TryLock(); !lockHeld {
			m.Unlock()
		}
	})
	if got != PresencePresent || !published {
		t.Fatalf("PublishIfPresent(c1) = %v, published %v; want present and published", got, published)
	}
	if !lockHeld {
		t.Error("PublishIfPresent(c1) published without the chat's lock, so a delete could land between its verdict and the publication")
	}

	if _, err := s.Delete(t.Context(), "c1"); err != nil {
		t.Fatalf("Setup: delete c1: %v", err)
	}
	published = false
	if got := s.PublishIfPresent(t.Context(), "c1", func() { published = true }); got != PresenceAbsent || published {
		t.Errorf("PublishIfPresent(c1) after its delete = %v, published %v; want absent and nothing published", got, published)
	}
}

// A header that exists but does not decode is no record to publish over: the stat that Presence answers is not
// the record a ready generation stands on.
func TestPublishIfPresent_AHeaderThatDoesNotDecodeIsUnreadable(t *testing.T) {
	s, _ := newTestStore(t)
	if _, err := s.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "A"; return true }); err != nil {
		t.Fatalf("Setup: seed c1: %v", err)
	}
	if err := os.WriteFile(filepath.Join(s.Dir(), "c1", headerFileName), []byte("{"), 0o600); err != nil {
		t.Fatalf("Setup: malformed header: %v", err)
	}

	published := false
	if got := s.PublishIfPresent(t.Context(), "c1", func() { published = true }); got != PresenceUnreadable || published {
		t.Errorf("PublishIfPresent(c1) over a malformed header = %v, published %v; want unreadable and nothing published",
			got, published)
	}
}

// Lookup keeps a missing record apart from one that exists and does not decode: a caller deciding
// something permanent on "gone" must not decide it on a read fault.
func TestLookup_KeepsMissingApartFromUnreadable(t *testing.T) {
	s, _ := newTestStore(t)
	for _, id := range []marotte.ChatID{"c1", "c2"} {
		if _, err := s.Mutate(t.Context(), id, func(c *marotte.Chat, _ bool) bool { c.Name = "A"; return true }); err != nil {
			t.Fatalf("Setup: seed %s: %v", id, err)
		}
	}
	if err := os.WriteFile(filepath.Join(s.Dir(), "c2", headerFileName), []byte("{"), 0o600); err != nil {
		t.Fatalf("Setup: malformed header: %v", err)
	}

	if c, found, err := s.Lookup(t.Context(), "c1"); err != nil || !found || c.Name != "A" {
		t.Errorf("Lookup(c1) = %+v, %v, %v; want the record", c, found, err)
	}
	if c, found, err := s.Lookup(t.Context(), "c-missing"); err != nil || found || c != nil {
		t.Errorf("Lookup(c-missing) = %+v, %v, %v; want not found and no error", c, found, err)
	}
	if c, found, err := s.Lookup(t.Context(), "c2"); err == nil || found || c != nil {
		t.Errorf("Lookup(c2) over a malformed header = %+v, %v, %v; want an error", c, found, err)
	}
}
