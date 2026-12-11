package chat

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat/archive"
	"github.com/cplieger/marotte/internal/marotte"
)

func recordChild(t *testing.T, s *Store, chatID marotte.ChatID, session string, state marotte.BackgroundJobState) {
	t.Helper()
	if _, err := s.RecordSubagent(t.Context(), chatID, &SubagentChild{Session: session, Agent: "worker", State: state}); err != nil {
		t.Fatalf("record child %s: %v", session, err)
	}
}

// writeChildTurn opens a child turn, appends one text entry and closes it, as the translator does.
func writeChildTurn(t *testing.T, s *Store, chatID marotte.ChatID, session, text string) {
	t.Helper()
	open, err := s.OpenSubagentTurn(t.Context(), chatID, session, &TurnSpec{
		Prompt: &marotte.EntryPrompt{ID: "m-" + session, Text: "task"}, Source: marotte.TurnOpenNameWireTurnStart, SessionID: session,
	})
	if err != nil {
		t.Fatalf("open child turn: %v", err)
	}
	sink := s.SubagentSink(chatID, session)
	say := &marotte.Entry{ID: open.ID + "-say", Turn: open.ID, Kind: marotte.EntryKindText, Payload: []byte(fmt.Sprintf(`{"text":%q}`, text))}
	if err := sink.Append(t.Context(), say); err != nil {
		t.Fatalf("append child text: %v", err)
	}
	closer := &marotte.Entry{ID: open.ID + "-close", Turn: open.ID, Kind: marotte.EntryKindTurnClose, Payload: []byte(`{"outcome":"completed"}`)}
	if err := sink.Append(t.Context(), closer); err != nil {
		t.Fatalf("close child turn: %v", err)
	}
}

func childText(t *testing.T, entries []marotte.Entry) []string {
	t.Helper()
	var out []string
	for i := range entries {
		if entries[i].Kind == marotte.EntryKindText {
			out = append(out, string(entries[i].Payload))
		}
	}
	return out
}

func TestHeldSessions_IncludesRecordedChildren(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1", "sess_parent")
	recordChild(t, s, "c1", "sess_running", marotte.BackgroundJobRunning)
	recordChild(t, s, "c1", "sess_ended", marotte.BackgroundJobCompleted)

	held, err := s.HeldSessions(t.Context())
	if err != nil {
		t.Fatalf("HeldSessions: %v", err)
	}
	for _, id := range []string{"sess_parent", "sess_running", "sess_ended"} {
		if !slices.Contains(held, id) {
			t.Errorf("HeldSessions = %v, missing %s", held, id)
		}
	}
}

func TestHeldSessions_RefusesWhenAChatsChildrenCannotBeRead(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1", "sess_parent")
	if err := os.WriteFile(filepath.Join(s.dir, "c1", subagentDirName), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}

	if held, err := s.HeldSessions(t.Context()); !errors.Is(err, errChatsUnread) {
		t.Errorf("HeldSessions = %v, %v; want errChatsUnread", held, err)
	}
}

func TestSubagentLog_DeletedWithItsChat(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1", "sess_old", "sess_parent")
	recordChild(t, s, "c1", "sess_child", marotte.BackgroundJobRunning)
	writeChildTurn(t, s, "c1", "sess_child", "child words")

	chain, err := s.Delete(t.Context(), "c1", currentRecord(t, s, "c1"))
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if want := []string{"sess_child", "sess_old", "sess_parent"}; !slices.Equal(chain, want) {
		t.Errorf("chain = %v, want %v (children first, the current session last)", chain, want)
	}
	if !s.SessionInTeardown("sess_child") {
		t.Error("the child session is not in teardown")
	}
	if cached := s.cachedSubagentLogs(); cached != 0 {
		t.Errorf("a running child's log still cached after its chat's delete: %d", cached)
	}
	if _, err := os.Stat(filepath.Join(s.dir, "c1")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("chat directory after delete: %v, want gone", err)
	}
	if err := s.SubagentSink("c1", "sess_child").Append(t.Context(), &marotte.Entry{ID: "late", Turn: "t", Kind: marotte.EntryKindText}); !errors.Is(err, ErrTombstoned) {
		t.Errorf("append after delete = %v, want ErrTombstoned", err)
	}
	if _, err := os.Stat(filepath.Join(s.dir, "c1")); !errors.Is(err, os.ErrNotExist) {
		t.Error("a child append after the delete recreated the chat directory")
	}
}

func TestSubagentLog_ReapedWithItsChat(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1", "sess_parent")
	recordChild(t, s, "c1", "sess_child", marotte.BackgroundJobCompleted)
	writeChildTurn(t, s, "c1", "sess_child", "child words")
	ageChat(t, s, "c1", 3*purgeWindow)

	v, err := s.PurgeIdle(t.Context(), "c1", currentRecord(t, s, "c1"), time.Now().Add(-purgeWindow))
	if err != nil || v.Outcome != archive.PurgePurged {
		t.Fatalf("PurgeIdle = %+v, %v; want purged", v, err)
	}
	if want := []string{"sess_child", "sess_parent"}; !slices.Equal(v.SessionChain, want) {
		t.Errorf("SessionChain = %v, want %v", v.SessionChain, want)
	}
	if _, err := os.Stat(filepath.Join(s.dir, "c1", subagentDirName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("child logs after purge: %v, want gone", err)
	}
}

func TestSubagentLog_RefusesAPathSessionID(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1", "sess_parent")
	for _, session := range []string{"", "..", "../c2", "a/b", `a\b`, "sess.x"} {
		if _, err := s.RecordSubagent(t.Context(), "c1", &SubagentChild{Session: session}); !errors.Is(err, ErrInvalidSubagentSession) {
			t.Errorf("RecordSubagent(%q) = %v, want ErrInvalidSubagentSession", session, err)
		}
		if _, err := s.SubagentEntries(t.Context(), "c1", session); !errors.Is(err, ErrInvalidSubagentSession) {
			t.Errorf("SubagentEntries(%q) = %v, want ErrInvalidSubagentSession", session, err)
		}
	}
}

func TestSubagentEntries_RefusedOnceTheChatIsGone(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1", "sess_parent")
	recordChild(t, s, "c1", "sess_child", marotte.BackgroundJobRunning)
	writeChildTurn(t, s, "c1", "sess_child", "child words")

	if entries, err := s.SubagentEntries(t.Context(), "c1", "sess_child"); err != nil || len(childText(t, entries)) != 1 {
		t.Fatalf("SubagentEntries before the delete = %d entries, %v", len(entries), err)
	}
	if _, err := s.Delete(t.Context(), "c1", currentRecord(t, s, "c1")); err != nil {
		t.Fatal(err)
	}
	if entries, err := s.SubagentEntries(t.Context(), "c1", "sess_child"); !errors.Is(err, ErrTombstoned) || entries != nil {
		t.Errorf("SubagentEntries after the delete = %v, %v; want ErrTombstoned", entries, err)
	}
	if entries, err := s.SubagentEntries(t.Context(), "c9", "sess_child"); !errors.Is(err, ErrChatNotFound) || entries != nil {
		t.Errorf("SubagentEntries of a chat that never existed = %v, %v; want ErrChatNotFound", entries, err)
	}
}

func TestSubagentEntries_UnknownChildIsNotFound(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1", "sess_parent")
	seedChat(t, s, "c2", "sess_other")
	recordChild(t, s, "c2", "sess_child", marotte.BackgroundJobRunning)

	if _, err := s.SubagentEntries(t.Context(), "c1", "sess_child"); !errors.Is(err, ErrSubagentNotFound) {
		t.Errorf("another chat's child = %v, want ErrSubagentNotFound", err)
	}
	if _, err := s.OpenSubagentTurn(t.Context(), "c1", "sess_child", &TurnSpec{SessionID: "sess_child"}); !errors.Is(err, ErrSubagentNotFound) {
		t.Errorf("a turn for an unrecorded child = %v, want ErrSubagentNotFound", err)
	}
	if _, err := os.Stat(filepath.Join(s.dir, "c1", subagentDirName)); !errors.Is(err, os.ErrNotExist) {
		t.Error("a refused child write created a child directory")
	}
}

func TestRecordSubagent_RefusesAMissingChat(t *testing.T) {
	s, _ := newTestStore(t)
	if _, err := s.RecordSubagent(t.Context(), "c1", &SubagentChild{Session: "sess_child"}); !errors.Is(err, ErrChatNotFound) {
		t.Errorf("RecordSubagent with no chat = %v, want ErrChatNotFound", err)
	}
	if _, err := os.Stat(filepath.Join(s.dir, "c1")); !errors.Is(err, os.ErrNotExist) {
		t.Error("recording a child created the chat directory")
	}
}

func TestRecordSubagent_KeepsWhatAnUpdateLeavesOut(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1", "sess_parent")
	if _, err := s.RecordSubagent(t.Context(), "c1", &SubagentChild{Session: "sess_child", Description: "do it", State: marotte.BackgroundJobRunning}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordSubagent(t.Context(), "c1", &SubagentChild{Session: "sess_child", Agent: "worker", Card: "tc-card"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.RecordSubagent(t.Context(), "c1", &SubagentChild{Session: "sess_child", State: marotte.BackgroundJobCancelled})
	if err != nil {
		t.Fatal(err)
	}
	want := SubagentChild{Session: "sess_child", Agent: "worker", Card: "tc-card", Description: "do it", State: marotte.BackgroundJobCancelled, CreatedAt: got.CreatedAt}
	if got != want || got.CreatedAt == 0 {
		t.Errorf("record after the updates = %+v, want %+v", got, want)
	}
	fresh, err := NewStore(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := fresh.subagentDir("c1", "sess_child")
	if err != nil {
		t.Fatal(err)
	}
	if read, err := readChildRecord(dir); err != nil || read != got {
		t.Errorf("record from a fresh store = %+v, %v; want %+v", read, err, got)
	}
}

func TestSubagentLogs_EvictedAfterTheyEnd(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1", "sess_parent")
	const n = 20
	for i := range n {
		session := fmt.Sprintf("sess_child%02d", i)
		recordChild(t, s, "c1", session, marotte.BackgroundJobRunning)
		writeChildTurn(t, s, "c1", session, session)
		recordChild(t, s, "c1", session, marotte.BackgroundJobCompleted)
	}
	if cached := s.cachedSubagentLogs(); cached != 0 {
		t.Errorf("cached child logs after every child ended = %d, want 0", cached)
	}
	for i := range n {
		session := fmt.Sprintf("sess_child%02d", i)
		entries, err := s.SubagentEntries(t.Context(), "c1", session)
		if err != nil || len(childText(t, entries)) != 1 {
			t.Errorf("%s reads back %d entries, %v", session, len(entries), err)
		}
	}
	if cached := s.cachedSubagentLogs(); cached != 0 {
		t.Errorf("cached child logs after reading ended children = %d, want 0", cached)
	}
}

// A child whose record still says running, as one an engine end left, is cached only while a turn is open in it.
func TestSubagentLogs_ARunningChildIsEvictedBetweenTurns(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1", "sess_parent")
	recordChild(t, s, "c1", "sess_child", marotte.BackgroundJobRunning)
	writeChildTurn(t, s, "c1", "sess_child", "first turn")
	if cached := s.cachedSubagentLogs(); cached != 0 {
		t.Errorf("cached child logs after the running child's turn closed = %d, want 0", cached)
	}
	if entries, err := s.SubagentEntries(t.Context(), "c1", "sess_child"); err != nil || len(childText(t, entries)) != 1 {
		t.Fatalf("SubagentEntries = %d entries, %v", len(entries), err)
	}
	if cached := s.cachedSubagentLogs(); cached != 0 {
		t.Errorf("cached child logs after a read of the running child = %d, want 0", cached)
	}
	writeChildTurn(t, s, "c1", "sess_child", "second turn")
	if entries, err := s.SubagentEntries(t.Context(), "c1", "sess_child"); err != nil || len(childText(t, entries)) != 2 {
		t.Errorf("SubagentEntries after a reopen = %d texts, %v; want both turns", len(childText(t, entries)), err)
	}
}

func TestSubagentLogs_AnOpenTurnStaysCachedPastTheJobEnd(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1", "sess_parent")
	recordChild(t, s, "c1", "sess_child", marotte.BackgroundJobRunning)
	open, err := s.OpenSubagentTurn(t.Context(), "c1", "sess_child", &TurnSpec{SessionID: "sess_child"})
	if err != nil {
		t.Fatal(err)
	}
	recordChild(t, s, "c1", "sess_child", marotte.BackgroundJobCancelled)
	if cached := s.cachedSubagentLogs(); cached != 1 {
		t.Fatalf("cached child logs with a turn open = %d, want 1", cached)
	}
	sink := s.SubagentSink("c1", "sess_child")
	if err := sink.Append(t.Context(), &marotte.Entry{ID: "late-say", Turn: open.ID, Kind: marotte.EntryKindText, Payload: []byte(`{"text":"after the job end"}`)}); err != nil {
		t.Fatalf("append after the job end: %v", err)
	}
	if err := sink.Append(t.Context(), &marotte.Entry{ID: "late-close", Turn: open.ID, Kind: marotte.EntryKindTurnClose, Payload: []byte(`{"outcome":"completed"}`)}); err != nil {
		t.Fatal(err)
	}
	if cached := s.cachedSubagentLogs(); cached != 0 {
		t.Errorf("cached child logs once the last turn closed = %d, want 0", cached)
	}
	entries, err := s.SubagentEntries(t.Context(), "c1", "sess_child")
	if err != nil || len(childText(t, entries)) != 1 {
		t.Errorf("child log = %d entries, %v; want the late text", len(entries), err)
	}
}

func (s *Store) cachedSubagentLogs() int {
	n := 0
	s.subLogs.Range(func(any, any) bool { n++; return true })
	return n
}

// kiro-cli names a working child only on its card's move update, which reaches no entry until the result: a read of
// the chat names the child on the card its record names, so a reader that missed the move still opens it.
func TestChatReads_NameAWorkingChildOnItsCard(t *testing.T) {
	s, _ := newTestStore(t)
	opened, err := s.OpenTurn(t.Context(), "c-parent", &TurnSpec{
		Source: marotte.TurnOpenNamePrompt, Prompt: &marotte.EntryPrompt{ID: "m-1", Text: "start a helper"},
	}, func(c *marotte.Chat) { c.Name = "parent" })
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range []marotte.EntryToolCall{
		{ID: "call-sub", Title: "Sub-agent: general-task-execution", Kind: "other", Status: "pending"},
		{ID: "call-read", Title: "Read main.go", Kind: "read", Status: "pending"},
	} {
		if err := s.Append(t.Context(), "c-parent", entryOf(opened.Turn, "", call.ID, marotte.EntryKindToolCall, call)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.RecordSubagent(t.Context(), "c-parent", &SubagentChild{Session: "sess_child", Card: "call-sub", State: marotte.BackgroundJobRunning}); err != nil {
		t.Fatal(err)
	}
	page, ok, err := s.page(t.Context(), "c-parent", 10, "")
	if err != nil || !ok {
		t.Fatalf("page = %v, %v", ok, err)
	}
	turn, err := s.TurnPage(t.Context(), "c-parent", opened.Turn, 0)
	if err != nil {
		t.Fatal(err)
	}
	for name, entries := range map[string][]marotte.Entry{"page": page.Entries, "turn page": turn.Entries} {
		calls := map[string]marotte.EntryToolCall{}
		for i := range entries {
			var c marotte.EntryToolCall
			if entries[i].Kind == marotte.EntryKindToolCall && json.Unmarshal(entries[i].Payload, &c) == nil {
				calls[c.ID] = c
			}
		}
		if c := calls["call-sub"]; c.AgentSubtaskID != "sess_child" || c.Job == nil || c.Job.ID != "sess_child" {
			t.Errorf("%s: the card = %+v, want it to name sess_child and its job", name, c)
		}
		if c := calls["call-read"]; c.AgentSubtaskID != "" || c.Job != nil {
			t.Errorf("%s: another call = %+v, want it untouched", name, c)
		}
	}
}

// A chat's children are the plain directories under its own subagents directory that hold a record: a link to
// another chat's directory, or a leaf link, gives the chat neither read nor delete authority over what it points at.
func TestSubagentDirs_FollowNoLinkAndNeedARecord(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c-a", "sess_a")
	seedChat(t, s, "c-b", "sess_b")
	recordChild(t, s, "c-b", "sess_bchild", marotte.BackgroundJobCompleted)
	writeChildTurn(t, s, "c-b", "sess_bchild", "b's words")
	bLog := filepath.Join(s.dir, "c-b", subagentDirName, "sess_bchild", EntriesFileName)
	// A torn last line, which an open of the log repairs by truncating it: no open through a link may.
	f, err := os.OpenFile(bLog, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"id":"torn"`); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	bBefore, err := os.ReadFile(bLog)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("a linked subagents directory", func(t *testing.T) {
		if err := os.Symlink(filepath.Join(s.dir, "c-b", subagentDirName), filepath.Join(s.dir, "c-a", subagentDirName)); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(filepath.Join(s.dir, "c-a", subagentDirName)) })
		if chain := s.chainWithChildren("c-a", []string{"sess_a"}); !slices.Equal(chain, []string{"sess_a"}) {
			t.Errorf("chain = %v, want only the chat's own session", chain)
		}
		if _, err := s.SubagentEntries(t.Context(), "c-a", "sess_bchild"); err == nil {
			t.Error("the linked directory's child was read as c-a's")
		}
	})

	t.Run("a linked child directory, a leaf link and a stray directory", func(t *testing.T) {
		sub := filepath.Join(s.dir, "c-a", subagentDirName)
		if err := os.MkdirAll(filepath.Join(sub, "sess_stray"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(s.dir, "c-b", subagentDirName, "sess_bchild"), filepath.Join(sub, "sess_bchild")); err != nil {
			t.Fatal(err)
		}
		recordChild(t, s, "c-a", "sess_leaf", marotte.BackgroundJobCompleted)
		if err := os.Symlink(bLog, filepath.Join(sub, "sess_leaf", EntriesFileName)); err != nil {
			t.Fatal(err)
		}
		if chain := s.chainWithChildren("c-a", []string{"sess_a"}); !slices.Equal(chain, []string{"sess_leaf", "sess_a"}) {
			t.Errorf("chain = %v, want the recorded child and the chat's own session", chain)
		}
		if _, err := s.SubagentEntries(t.Context(), "c-a", "sess_bchild"); err == nil {
			t.Error("a linked child directory was read as c-a's child")
		}
		if entries, err := s.SubagentEntries(t.Context(), "c-a", "sess_leaf"); err == nil {
			t.Errorf("a leaf link was read as the child's log: %v", entries)
		}
	})

	if after, err := os.ReadFile(bLog); err != nil || !slices.Equal(after, bBefore) {
		t.Errorf("c-b's child log changed through c-a's links: %v", err)
	}
}
