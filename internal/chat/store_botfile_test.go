package chat

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/botfile"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rule"
	"github.com/cplieger/marotte/internal/wirenum"
)

func botFileTestBot() *marotte.Bot {
	return &marotte.Bot{
		Goal: "Keep CI green.", Steering: "Answer in English.", Memory: true, StartedAt: 1,
		Rules: []rule.Rule{{ID: "r7k2mq4xwz3a5b6c7d8e9f0g1h", Spec: rule.Spec{
			Name: "Check in on the goal", Enabled: true, Prompt: "Take the next step.",
			Triggers: []rule.Trigger{{
				ID: "t3n5p7r9s2u4w", Kind: rule.KindEvery,
				Every: &rule.EveryTrigger{Minutes: 120, Anchor: rule.AnchorIdle},
			}},
		}}},
	}
}

func botFilePath(s *Store, id marotte.ChatID) string {
	return filepath.Join(s.dir, string(id), botFileName)
}

func botRecord(t *testing.T, s *Store, id marotte.ChatID) *marotte.Chat {
	t.Helper()
	c, found, err := s.Lookup(t.Context(), id)
	if err != nil || !found {
		t.Fatalf("Lookup(%s) = %v, %v", id, found, err)
	}
	return c
}

// wantBotFileIsRecord fails unless chats/<id>/bot.json is a regular 0600 file holding the record's Bot file.
func wantBotFileIsRecord(t *testing.T, s *Store, id marotte.ChatID) {
	t.Helper()
	path := botFilePath(s, id)
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("bot.json of %s: %v", id, err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != fileMode {
		t.Fatalf("bot.json of %s has mode %v, want a regular %v file", id, info.Mode(), os.FileMode(fileMode))
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	f := botfile.FromRecord(botRecord(t, s, id))
	if want := botfile.Encode(&f); !bytes.Equal(got, want) {
		t.Fatalf("bot.json of %s =\n%s\nwant the record's Bot file\n%s", id, got, want)
	}
}

func statBotFile(t *testing.T, s *Store, id marotte.ChatID) os.FileInfo {
	t.Helper()
	info, err := os.Lstat(botFilePath(s, id))
	if err != nil {
		t.Fatalf("bot.json of %s: %v", id, err)
	}
	return info
}

// wantBotFileUntouched fails when bot.json was replaced (a new inode) or rewritten since before.
func wantBotFileUntouched(t *testing.T, s *Store, id marotte.ChatID, before os.FileInfo) {
	t.Helper()
	after := statBotFile(t, s, id)
	if !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("bot.json of %s was rewritten (mtime %v, then %v)", id, before.ModTime(), after.ModTime())
	}
}

func wantNoBotFile(t *testing.T, s *Store, id marotte.ChatID) {
	t.Helper()
	if _, err := os.Lstat(botFilePath(s, id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("bot.json of %s: Lstat = %v, want none", id, err)
	}
}

func mutateBot(t *testing.T, s *Store, id marotte.ChatID, apply func(c *marotte.Chat)) {
	t.Helper()
	if _, err := s.Mutate(t.Context(), id, func(c *marotte.Chat, _ bool) bool {
		apply(c)
		return true
	}); err != nil {
		t.Fatalf("Mutate(%s): %v", id, err)
	}
}

// statusWrite is what the rule engine writes after an evaluation: the rule's status and the rules version.
func statusWrite(t *testing.T, s *Store, id marotte.ChatID) {
	t.Helper()
	mutateBot(t, s, id, func(c *marotte.Chat) {
		c.Bot.Rules[0].Status.LastFire = &rule.Mark{Trigger: "t3n5p7r9s2u4w", EventID: "e1", Summary: "fired"}
		c.Bot.Rules[0].Status.Sent = append(c.Bot.Rules[0].Status.Sent, wirenum.Int64(time.Now().UnixMilli()))
		c.Bot.RulesVersion++
	})
}

func failBotFileWrites(t *testing.T, fail func(marotte.ChatID) bool) {
	t.Helper()
	prev := botFileWriteFault
	botFileWriteFault = func(id marotte.ChatID) error {
		if fail(id) {
			return errors.New("injected bot.json write fault")
		}
		return nil
	}
	t.Cleanup(func() { botFileWriteFault = prev })
}

const botFileWarn = "bots: the Bot file copy could not be written"

// The warning's error is outside text (a path, an OS message), so it is logged in logsafe.Field's single-line,
// capped form.
func TestBotFile_AFailedCopyLogsItsErrorAsOneSafeLine(t *testing.T) {
	logs := captureStoreSlog(t)
	s, _ := newTestStore(t)
	seedBotChat(t, s, "b1", botFileTestBot())
	fault := "open bot.json:\nforged=line \x1b[31m" + strings.Repeat("x", 400)
	prev := botFileWriteFault
	botFileWriteFault = func(marotte.ChatID) error { return errors.New(fault) }
	t.Cleanup(func() { botFileWriteFault = prev })

	mutateBot(t, s, "b1", func(c *marotte.Chat) { c.Bot.Goal = "A new goal." })

	var want bytes.Buffer
	slog.New(slog.NewTextHandler(&want, nil)).Warn("", "chat_id", "b1", "error", logsafe.Field(fault))
	attrs := want.String()[strings.Index(want.String(), "chat_id="):]
	for line := range strings.Lines(logs.String()) {
		if strings.Contains(line, botFileWarn) {
			if !strings.HasSuffix(line, attrs) {
				t.Fatalf("warning = %q, want it to end %q", line, attrs)
			}
			return
		}
	}
	t.Fatalf("no %q in:\n%s", botFileWarn, logs)
}

func TestBotFile_AnUnreadableRecordAtBootLogsItsErrorAsOneSafeLine(t *testing.T) {
	logs := captureStoreSlog(t)
	first, err := NewStore(filepath.Join(t.TempDir(), "data\nforged=line \x1b[31m"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	seedBotChat(t, first, "b1", botFileTestBot())
	s := reopenStore(t, first)
	s.List(t.Context())
	if err := os.WriteFile(filepath.Join(s.dir, "b1", headerFileName), []byte("{"), fileMode); err != nil {
		t.Fatal(err)
	}
	_, loadErr := s.load(t.Context(), "b1")
	if loadErr == nil || !strings.ContainsAny(loadErr.Error(), "\n\x1b") {
		t.Fatalf("load = %v, want a fault that names the data directory", loadErr)
	}

	if err := s.SyncBotFiles(t.Context()); err != nil {
		t.Fatalf("SyncBotFiles: %v", err)
	}

	const warn = "bots: the boot pass could not read a Bot's record"
	var want bytes.Buffer
	slog.New(slog.NewTextHandler(&want, nil)).Warn("", "chat_id", "b1", "error", logsafe.Field(loadErr.Error()))
	attrs := want.String()[strings.Index(want.String(), "chat_id="):]
	for line := range strings.Lines(logs.String()) {
		if strings.Contains(line, warn) {
			if !strings.HasSuffix(line, attrs) {
				t.Fatalf("warning = %q, want it to end %q", line, attrs)
			}
			return
		}
	}
	t.Fatalf("no %q in:\n%s", warn, logs)
}

func botFileWarns(log string, id marotte.ChatID) int {
	n := 0
	for line := range strings.Lines(log) {
		if strings.Contains(line, botFileWarn) && strings.Contains(line, "chat_id="+string(id)) {
			n++
		}
	}
	return n
}

// Every write that changes the setup, the create included, leaves the record's Bot file beside it.
func TestBotFile_ASetupWriteWritesTheRecordsFile(t *testing.T) {
	s, _ := newTestStore(t)
	seedBotChat(t, s, "b1", botFileTestBot())
	wantBotFileIsRecord(t, s, "b1")

	mutateBot(t, s, "b1", func(c *marotte.Chat) {
		c.Name = "CI watcher"
		c.Bot.Goal = "Keep CI green and say what broke."
		c.Bot.Rules[0].Spec.Prompt = "Look at the last run."
	})
	wantBotFileIsRecord(t, s, "b1")

	mutateBot(t, s, "b1", func(c *marotte.Chat) { c.Model = "claude-sonnet-4.5" })
	wantBotFileIsRecord(t, s, "b1")
}

// The engine writes a rule's status often; none of those writes changes the setup, so none rewrites the copy.
func TestBotFile_AStatusWriteLeavesTheFile(t *testing.T) {
	s, _ := newTestStore(t)
	seedBotChat(t, s, "b1", botFileTestBot())
	before := statBotFile(t, s, "b1")

	statusWrite(t, s, "b1")
	statusWrite(t, s, "b1")

	if c := botRecord(t, s, "b1"); c.Bot.Rules[0].Status.LastFire == nil {
		t.Fatal("the status write did not reach the record")
	}
	wantBotFileUntouched(t, s, "b1", before)
	wantBotFileIsRecord(t, s, "b1")
}

// The log's header writer changes only members the Bot file leaves out, so it needs no copy step.
func TestBotFile_TheLogsCountersLeaveTheFileEqual(t *testing.T) {
	s, _ := newTestStore(t)
	seedBotChat(t, s, "b1", botFileTestBot())

	if err := s.header("b1").Counters(t.Context(), TurnCounters{Last: marotte.TurnOutcomeCompleted, N: 4, EndedAt: 99}); err != nil {
		t.Fatalf("Counters: %v", err)
	}

	if c := botRecord(t, s, "b1"); c.TurnCount != 4 {
		t.Fatalf("TurnCount = %d after Counters, want 4", c.TurnCount)
	}
	wantBotFileIsRecord(t, s, "b1")
}

// A failed copy never fails the record write: it warns once per chat, and the next write of that chat tries again
// even when it changes nothing the file holds, since the held digest is still the last file written.
func TestBotFile_AFailedCopyKeepsTheRecordWarnsOnceAndIsRetried(t *testing.T) {
	logs := captureStoreSlog(t)
	s, _ := newTestStore(t)
	seedBotChat(t, s, "b1", botFileTestBot())
	seedBotChat(t, s, "b2", botFileTestBot())
	old, err := os.ReadFile(botFilePath(s, "b1"))
	if err != nil {
		t.Fatal(err)
	}

	failBotFileWrites(t, func(marotte.ChatID) bool { return true })
	for _, goal := range []string{"First new goal.", "Second new goal."} {
		for _, id := range []marotte.ChatID{"b1", "b2"} {
			mutateBot(t, s, id, func(c *marotte.Chat) { c.Bot.Goal = goal })
		}
	}

	if c := botRecord(t, s, "b1"); c.Bot.Goal != "Second new goal." {
		t.Fatalf("record goal = %q after a failed copy, want the written goal", c.Bot.Goal)
	}
	if got, _ := os.ReadFile(botFilePath(s, "b1")); !bytes.Equal(got, old) {
		t.Fatalf("bot.json changed under a failing writer:\n%s", got)
	}
	for _, id := range []marotte.ChatID{"b1", "b2"} {
		if n := botFileWarns(logs.String(), id); n != 1 {
			t.Errorf("%q logged %d times for %s, want once:\n%s", botFileWarn, n, id, logs)
		}
	}

	failBotFileWrites(t, func(marotte.ChatID) bool { return false })
	statusWrite(t, s, "b1")
	wantBotFileIsRecord(t, s, "b1")
}

// After the boot's complete scan, every Bot's copy that is not exactly its record's bytes is rewritten, a link at
// the name replaced and never followed.
func TestBotFile_TheBootPassRewritesAMissingStaleOverBoundOrLinkedFile(t *testing.T) {
	for _, tc := range []struct {
		alter func(t *testing.T, path string)
		name  string
	}{
		{name: "missing", alter: func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "stale", alter: func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("{}\n"), fileMode); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "over the bound", alter: func(t *testing.T, path string) {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			padded := append(data, bytes.Repeat([]byte{' '}, botfile.MaxFileBytes+1-len(data))...)
			if err := os.WriteFile(path, padded, fileMode); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a symlink", alter: func(t *testing.T, path string) {
			target := filepath.Join(t.TempDir(), "elsewhere.json")
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, data, fileMode); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if got, _ := os.ReadFile(target); !bytes.Equal(got, data) {
					t.Errorf("the pass wrote through the link: its target now holds\n%s", got)
				}
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first, _ := newTestStore(t)
			seedBotChat(t, first, "b1", botFileTestBot())
			tc.alter(t, botFilePath(first, "b1"))

			s := reopenStore(t, first)
			s.List(t.Context())
			if err := s.SyncBotFiles(t.Context()); err != nil {
				t.Fatalf("SyncBotFiles: %v", err)
			}
			wantBotFileIsRecord(t, s, "b1")
		})
	}
}

// An equal file is left in place, and its digest held, so the next status write does not rewrite it either.
func TestBotFile_TheBootPassKeepsAnEqualFileAndHoldsItsDigest(t *testing.T) {
	first, _ := newTestStore(t)
	seedBotChat(t, first, "b1", botFileTestBot())

	s := reopenStore(t, first)
	s.List(t.Context())
	before := statBotFile(t, s, "b1")
	if err := s.SyncBotFiles(t.Context()); err != nil {
		t.Fatalf("SyncBotFiles: %v", err)
	}
	wantBotFileUntouched(t, s, "b1", before)

	statusWrite(t, s, "b1")
	wantBotFileUntouched(t, s, "b1", before)
}

// A file changed on disk after this process wrote it is stale too: the digest this process holds does not keep it.
func TestBotFile_TheBootPassRewritesAFileChangedAfterThisProcessWroteIt(t *testing.T) {
	s, _ := newTestStore(t)
	seedBotChat(t, s, "b1", botFileTestBot())
	if err := os.WriteFile(botFilePath(s, "b1"), []byte("{}\n"), fileMode); err != nil {
		t.Fatal(err)
	}

	s.List(t.Context())
	if err := s.SyncBotFiles(t.Context()); err != nil {
		t.Fatalf("SyncBotFiles: %v", err)
	}
	wantBotFileIsRecord(t, s, "b1")
}

// Before a complete scan the store cannot name every Bot, so the pass refuses and writes nothing.
func TestBotFile_TheBootPassWaitsForACompleteScan(t *testing.T) {
	first, _ := newTestStore(t)
	seedBotChat(t, first, "b1", botFileTestBot())
	if err := os.Remove(botFilePath(first, "b1")); err != nil {
		t.Fatal(err)
	}

	s := reopenStore(t, first)
	if err := s.SyncBotFiles(t.Context()); err == nil {
		t.Fatal("SyncBotFiles() = nil before any complete scan, want a refusal")
	}
	wantNoBotFile(t, s, "b1")
}

// One Bot's failed copy is logged and the pass goes on to the next.
func TestBotFile_TheBootPassGoesOnPastAFailedCopy(t *testing.T) {
	logs := captureStoreSlog(t)
	first, _ := newTestStore(t)
	for _, id := range []marotte.ChatID{"b1", "b2"} {
		seedBotChat(t, first, id, botFileTestBot())
		if err := os.Remove(botFilePath(first, id)); err != nil {
			t.Fatal(err)
		}
	}

	s := reopenStore(t, first)
	s.List(t.Context())
	failBotFileWrites(t, func(id marotte.ChatID) bool { return id == "b1" })
	if err := s.SyncBotFiles(t.Context()); err != nil {
		t.Fatalf("SyncBotFiles: %v", err)
	}

	wantNoBotFile(t, s, "b1")
	if n := botFileWarns(logs.String(), "b1"); n != 1 {
		t.Errorf("%q logged %d times for b1, want once:\n%s", botFileWarn, n, logs)
	}
	wantBotFileIsRecord(t, s, "b2")
}

// The pass holds the chat across its load and its write, so a save that lands meanwhile is never overwritten with
// the record before it: the save waits, then writes its own copy over the pass's.
func TestBotFile_TheBootPassHoldsTheChatAcrossItsLoadAndWrite(t *testing.T) {
	first, _ := newTestStore(t)
	seedBotChat(t, first, "b1", botFileTestBot())
	if err := os.Remove(botFilePath(first, "b1")); err != nil {
		t.Fatal(err)
	}
	s := reopenStore(t, first)
	s.List(t.Context())

	reached, release := make(chan struct{}), make(chan struct{})
	prev := botFilePassLoaded
	botFilePassLoaded = func(id marotte.ChatID) {
		if id == "b1" {
			close(reached)
			<-release
		}
	}
	t.Cleanup(func() { botFilePassLoaded = prev })

	passed := make(chan error, 1)
	go func() { passed <- s.SyncBotFiles(t.Context()) }()
	select {
	case <-reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the boot pass never loaded b1's record")
	}

	saved := make(chan error, 1)
	go func() {
		_, err := s.Mutate(t.Context(), "b1", func(c *marotte.Chat, _ bool) bool {
			c.Bot.Goal = "The goal the save wrote."
			return true
		})
		saved <- err
	}()
	// A save that can finish while the pass is parked has found the chat unheld; the pass's write then lands last.
	select {
	case err := <-saved:
		saved <- err
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if err := <-passed; err != nil {
		t.Fatalf("SyncBotFiles: %v", err)
	}
	if err := <-saved; err != nil {
		t.Fatalf("the racing save: %v", err)
	}

	if c := botRecord(t, s, "b1"); c.Bot.Goal != "The goal the save wrote." {
		t.Fatalf("record goal = %q, want the save's", c.Bot.Goal)
	}
	wantBotFileIsRecord(t, s, "b1")
	before := statBotFile(t, s, "b1")
	statusWrite(t, s, "b1")
	wantBotFileUntouched(t, s, "b1", before)
}

func TestBotFile_DeleteLeavesNone(t *testing.T) {
	s, _ := newTestStore(t)
	seedBotChat(t, s, "b1", botFileTestBot())
	wantBotFileIsRecord(t, s, "b1")

	if _, err := s.Delete(t.Context(), "b1", botRecord(t, s, "b1").Record); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	wantNoBotFile(t, s, "b1")
}

func TestBotFile_ARegularChatHasNone(t *testing.T) {
	first, _ := newTestStore(t)
	seedChats(t, first, "plain")
	mutateBot(t, first, "plain", func(c *marotte.Chat) { c.Name = "renamed" })
	wantNoBotFile(t, first, "plain")

	s := reopenStore(t, first)
	s.List(t.Context())
	if err := s.SyncBotFiles(t.Context()); err != nil {
		t.Fatalf("SyncBotFiles: %v", err)
	}
	wantNoBotFile(t, s, "plain")
}
