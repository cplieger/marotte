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

// writeSubagentTurn files one turn in c1's sub-agent log for child-1 and answers that log.
func writeSubagentTurn(t *testing.T, s *Store) *EntryLog {
	t.Helper()
	l, err := s.SubagentLog(t.Context(), "c1", "child-1")
	if err != nil {
		t.Fatalf("SubagentLog: %v", err)
	}
	if _, err := l.OpenTurn(t.Context(), &TurnSpec{Source: marotte.TurnOpenNameWireTurnStart, SessionID: "child-1"}); err != nil {
		t.Fatalf("OpenTurn: %v", err)
	}
	return l
}

func assertSubagentLogGone(t *testing.T, s *Store, l *EntryLog) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(s.dir, "c1", subagentLogDir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat sub-agent logs = %v, want gone with the chat", err)
	}
	if err := l.Append(t.Context(), &marotte.Entry{Kind: marotte.EntryKindText}); !errors.Is(err, ErrTombstoned) {
		t.Errorf("append to the held child log = %v, want ErrTombstoned", err)
	}
	if _, err := s.SubagentLog(t.Context(), "c1", "child-1"); err == nil {
		t.Error("SubagentLog reopened a removed chat's child log")
	}
}

func TestSubagentLog_DeletedWithItsChat(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1", "sess_a")
	l := writeSubagentTurn(t, s)
	entries, found, err := s.SubagentEntries(t.Context(), "c1", "child-1")
	if err != nil || !found || len(entries) != 1 {
		t.Fatalf("SubagentEntries = %d entries, found %v, %v; want the turn_open", len(entries), found, err)
	}

	if _, err := s.Delete(t.Context(), "c1", recordOf(t, s, "c1")); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	assertSubagentLogGone(t, s, l)
}

func TestSubagentLog_ReapedWithItsChat(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1", "sess_a")
	l := writeSubagentTurn(t, s)
	ageChat(t, s, "c1", 3*purgeWindow)

	v, err := s.PurgeIdle(t.Context(), "c1", recordOf(t, s, "c1"), time.Now().Add(-purgeWindow))
	if err != nil || v.Outcome != archive.PurgePurged {
		t.Fatalf("PurgeIdle = %+v, %v; want purged", v, err)
	}
	assertSubagentLogGone(t, s, l)
}

func TestSubagentLog_RefusesAPathSessionID(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1", "sess_a")
	for _, id := range []string{"", "..", "../c2", "a/b"} {
		if _, err := s.SubagentLog(t.Context(), "c1", id); !errors.Is(err, errInvalidSubagentID) {
			t.Errorf("SubagentLog(%q) = %v, want errInvalidSubagentID", id, err)
		}
	}
}
