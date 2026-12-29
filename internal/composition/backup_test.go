package composition

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/marotte/internal/bot"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/testsupport"
)

// openChatsOf is what a start does with the chats of a config folder.
func openChatsOf(t *testing.T, configDir string) (*store.DB, *chat.Store) {
	t.Helper()
	db, err := store.Open(t.Context(), configDir, "test")
	if err == nil {
		err = db.Err()
	}
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close(context.Background()) })
	chats, err := chat.NewStore(db, filepath.Join(configDir, "chats"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	restoreMemories(t.Context(), db, chats.Dir())
	return db, chats
}

const plain, robot, later = marotte.ChatID("c-plain"), marotte.ChatID("c-robot"), marotte.ChatID("c-later")

// say adds a turn with one message to a chat, making the chat at the first, robot as a Bot.
func say(t *testing.T, s *chat.Store, id marotte.ChatID, text string) {
	t.Helper()
	open, err := s.OpenTurn(t.Context(), id, &chat.TurnSpec{
		Source: marotte.TurnOpenNamePrompt, Prompt: &marotte.EntryPrompt{ID: "m-" + text, Text: "please"},
	}, func(c *marotte.Chat) {
		if id == robot {
			c.Bot = &marotte.Bot{StartedAt: time.Now().UnixMilli()}
		}
	})
	if err != nil {
		t.Fatalf("OpenTurn(%s): %v", id, err)
	}
	appendTo(t, s, id, open.Turn, "a-"+text, marotte.EntryKindText, marotte.EntryText{Text: text})
	appendTo(t, s, id, open.Turn, open.Turn+":close", marotte.EntryKindTurnClose, marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted})
}

func appendTo(t *testing.T, s *chat.Store, id marotte.ChatID, turn, entry string, kind marotte.EntryKind, payload any) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err == nil {
		err = s.Append(t.Context(), id, &marotte.Entry{ID: entry, Turn: turn, Kind: kind, Payload: raw})
	}
	if err != nil {
		t.Fatalf("Append(%s): %v", kind, err)
	}
}

// chatsFound are the chats a search over all finds a word in.
func chatsFound(t *testing.T, s *chat.Store, word string) (ids []string) {
	t.Helper()
	mux := http.NewServeMux()
	s.RegisterRoutes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/chats/search?q="+word, nil))
	var got chat.SearchAllResult
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Truncated {
		t.Fatalf("search %q = %s, %v", word, rec.Body.String(), err)
	}
	for _, m := range got.Matches {
		ids = append(ids, string(m.ID))
	}
	return ids
}

func memoryOf(t *testing.T, s *chat.Store, id marotte.ChatID) string {
	t.Helper()
	text, _, err := bot.WholeMemory(id, bot.Paths{ChatsDir: s.Dir()})
	if err != nil {
		t.Fatalf("WholeMemory: %v", err)
	}
	return text
}

func setMemory(t *testing.T, s *chat.Store, id marotte.ChatID, text string) {
	t.Helper()
	dir, _ := bot.Dir(string(id), bot.Paths{ChatsDir: s.Dir()})
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "memory.md"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// storeCommand runs marotte store on a config folder and answers what it prints.
func storeCommand(t *testing.T, configDir string, args ...string) string {
	t.Helper()
	t.Setenv(configDirVar, configDir)
	var out, errs strings.Builder
	if code := RunStore(t.Context(), args, &out, &errs); code != 0 {
		t.Fatalf("store %v = %d: %s%s", args, code, out.String(), errs.String())
	}
	return out.String()
}

// A backup brings back every chat and what each Bot remembers, a search finds the words again, and store back leads to
// the state before.
func TestStoreCommand_BringsABackupBack(t *testing.T) {
	configDir := mkdir(t, t.TempDir(), "config")
	db, chats := openChatsOf(t, configDir)
	say(t, chats, plain, "quokka")
	say(t, chats, robot, "wombat")
	setMemory(t, chats, robot, "- the kettle is on the left\n")

	if err := db.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	name, _, _ := strings.Cut(storeCommand(t, configDir, "backup"), " ")

	db, chats = openChatsOf(t, configDir)
	say(t, chats, plain, "numbat")
	say(t, chats, later, "bilby")
	setMemory(t, chats, robot, "- nothing\n")
	if err := db.Close(t.Context()); err != nil {
		t.Fatal(err)
	}

	if list := storeCommand(t, configDir, "backups"); name == "" || !strings.Contains(list, name) {
		t.Errorf("store backups = %q, want %q in it", list, name)
	}
	storeCommand(t, configDir, "restore", name)

	db, chats = openChatsOf(t, configDir)
	for word, want := range map[string][]string{"quokka": {string(plain)}, "wombat": {string(robot)}, "numbat": nil, "bilby": nil} {
		if got := chatsFound(t, chats, word); !slices.Equal(got, want) {
			t.Errorf("after the restore %q is found in %v, want %v", word, got, want)
		}
	}
	if got := memoryOf(t, chats, robot); got != "- the kettle is on the left\n" {
		t.Errorf("the memory after the restore = %q", got)
	}
	// A turn after the start changes it, and the next start leaves it.
	setMemory(t, chats, robot, "- the kettle is new\n")
	if err := db.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	db, chats = openChatsOf(t, configDir)
	if got := memoryOf(t, chats, robot); got != "- the kettle is new\n" {
		t.Errorf("the memory after another start = %q, want what the Bot wrote", got)
	}
	if err := db.Close(t.Context()); err != nil {
		t.Fatal(err)
	}

	storeCommand(t, configDir, "back")

	db, chats = openChatsOf(t, configDir)
	if got := memoryOf(t, chats, robot); got != "- nothing\n" {
		t.Errorf("the memory after store back = %q, want the one from before the restore", got)
	}
	if got := chatsFound(t, chats, "bilby"); !slices.Equal(got, []string{string(later)}) {
		t.Errorf("after store back bilby is found in %v, want %s", got, later)
	}
	setMemory(t, chats, robot, "- the last word\n")
	if err := db.Close(t.Context()); err != nil {
		t.Fatal(err)
	}

	storeCommand(t, configDir, "reset", "chats")
	storeCommand(t, configDir, "back")

	_, chats = openChatsOf(t, configDir)
	if got := memoryOf(t, chats, robot); got != "- the last word\n" {
		t.Errorf("the memory after a reset and store back = %q, want the one from before the reset", got)
	}
}

// Going back to a database from before an update takes the version from before, so the command must not update it first.
func TestRunStore_UpdatesNoDatabase(t *testing.T) {
	configDir := mkdir(t, t.TempDir(), "config")
	db, _ := openChatsOf(t, configDir)
	if err := db.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	const steps = `select step || ' ' || sums from sqlitestore_parts`
	testsupport.ChatSQL(t, configDir, `drop table memories`)
	testsupport.ChatSQL(t, configDir, `update sqlitestore_parts set step = step - 1, sums = substr(sums, 1, length(sums) - 17)`)
	before := testsupport.ChatText(t, configDir, steps)
	t.Setenv(configDirVar, configDir)

	for _, args := range [][]string{{"backup"}, {"restore", "none.db"}, {"back"}, {"reset"}} {
		RunStore(t.Context(), args, io.Discard, io.Discard)
		if got := testsupport.ChatText(t, configDir, steps); !slices.Equal(got, before) {
			t.Fatalf("store %v took the database from %q to %q", args, before, got)
		}
	}
}

// A memory that cannot be read when a backup is made stands in it as it was at the one before.
func TestKeepMemories_AnUnreadableOneStaysAsItWas(t *testing.T) {
	db, chats := openChatsOf(t, mkdir(t, t.TempDir(), "config"))
	say(t, chats, robot, "wombat")
	setMemory(t, chats, robot, "- the kettle is on the left\n")
	if err := keepMemories(t.Context(), db, chats); err != nil {
		t.Fatalf("keepMemories: %v", err)
	}
	dir, _ := bot.Dir(string(robot), bot.Paths{ChatsDir: chats.Dir()})
	file := filepath.Join(dir, "memory.md")
	if err := errors.Join(os.Remove(file), os.Symlink("/etc/hostname", file)); err != nil {
		t.Fatal(err)
	}

	if err := keepMemories(t.Context(), db, chats); err != nil {
		t.Errorf("keepMemories beside a memory it cannot read = %v, want the backup to go on", err)
	}
	if got := testsupport.ChatText(t, filepath.Dir(chats.Dir()), `select text from memories`); !slices.Equal(got, []string{"- the kettle is on the left\n"}) {
		t.Errorf("the memories for the backup = %q", got)
	}
}

// A backup does not hold the memory of a Bot that has none any more, and takes nothing from a file a restored memory
// has not reached yet.
func TestKeepMemories_FollowsTheFiles(t *testing.T) {
	configDir := mkdir(t, t.TempDir(), "config")
	db, chats := openChatsOf(t, configDir)
	say(t, chats, robot, "wombat")
	setMemory(t, chats, robot, "- old\n")
	dir, _ := bot.Dir(string(robot), bot.Paths{ChatsDir: chats.Dir()})
	saved := func() []string {
		t.Helper()
		if err := keepMemories(t.Context(), db, chats); err != nil {
			t.Fatalf("keepMemories: %v", err)
		}
		return testsupport.ChatText(t, configDir, `select text from memories`)
	}
	if got := saved(); !slices.Equal(got, []string{"- old\n"}) {
		t.Fatalf("the memories = %q", got)
	}
	testsupport.ChatSQL(t, configDir, `update memories set back = 1, text = '- restored'`)
	if got := saved(); !slices.Equal(got, []string{"- restored"}) {
		t.Errorf("the memories while the file waits for the restored one = %q", got)
	}
	testsupport.ChatSQL(t, configDir, `update memories set back = 0`)
	if err := os.Remove(filepath.Join(dir, "memory.md")); err != nil {
		t.Fatal(err)
	}
	if got := saved(); len(got) != 0 {
		t.Errorf("the memories with the file gone = %q, want none", got)
	}
}

// The page hears of the good backups, and of a folder that cannot be read.
func TestChatBackups_SaysWhatThereIs(t *testing.T) {
	configDir := mkdir(t, t.TempDir(), "config")
	db, chats := openChatsOf(t, configDir)
	say(t, chats, plain, "quokka")
	backups, err := db.Backups()
	if err != nil {
		t.Fatalf("Backups: %v", err)
	}
	read := chatBackups(backups)
	if got := read(t.Context()); got.Last != nil || got.Problem != "" {
		t.Errorf("before the first = %+v, want none and no problem", got)
	}
	made, err := backups.Run(t.Context(), backup.ByHand, "")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	got := read(t.Context())
	want := marotte.ChatBackups{
		Folder: filepath.Join(configDir, store.BackupDir),
		Last:   &marotte.ChatBackup{MadeAt: made[0].Made.UnixMilli(), Bytes: made[0].Bytes},
	}
	if !reflect.DeepEqual(got, want) || made[0].Bytes == 0 {
		t.Errorf("after one = %+v, want %+v", got, want)
	}

	if err := errors.Join(os.RemoveAll(want.Folder), os.WriteFile(want.Folder, nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	if got := read(t.Context()); got.Problem == "" {
		t.Errorf("with a file in the folder's place = %+v, want a problem", got)
	}
}
