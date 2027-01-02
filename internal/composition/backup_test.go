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

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/marotte/internal/bot"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/conditions"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/obs"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/testsupport"
)

// openChatsOf is what a start does with the chats of a config folder.
func openChatsOf(t *testing.T, configDir string) (*store.DB, *chat.Store) {
	t.Helper()
	db, err := store.Open(t.Context(), configDir, "test", setupParts...)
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

// The running marotte alone still has a key whose file went away, so no command may send anybody to stop it.
func TestStoreCommand_NeverStopsAMarotteThatAloneHasTheKey(t *testing.T) {
	configDir := mkdir(t, t.TempDir(), "config")
	t.Setenv(configDirVar, configDir)
	db, _ := openChatsOf(t, configDir)
	if _, err := db.Keys().Sealer(t.Context()); err != nil {
		t.Fatal(err)
	}
	says := func() string {
		var errs strings.Builder
		if code := RunStore(t.Context(), []string{"check"}, io.Discard, &errs); code == 0 {
			t.Error("store check beside a running marotte = 0, want a refusal")
		}
		return errs.String()
	}
	if text := says(); !strings.Contains(text, "Stop it first") {
		t.Errorf("with the key file in its place it says %q", text)
	}
	if err := os.Remove(db.Keys().Path()); err != nil {
		t.Fatal(err)
	}
	if text := says(); !strings.Contains(text, "a stop would lose it") {
		t.Errorf("without the key file it says %q", text)
	}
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

// The sweep of Kiro's sessions spares what is older than MadeAt. A chat that store back can bring back needs its session.
func TestRunStore_SparesTheSessionsOfChatsThatCanComeBack(t *testing.T) {
	configDir := mkdir(t, t.TempDir(), "config")
	madeAt := func() time.Time {
		db, _ := openChatsOf(t, configDir)
		at, err := db.MadeAt()
		if err = errors.Join(err, db.Close(t.Context())); err != nil {
			t.Fatal(err)
		}
		return at
	}
	made := madeAt()
	name, _, _ := strings.Cut(storeCommand(t, configDir, "backup"), " ")
	if at := madeAt(); !at.Equal(made) {
		t.Errorf("MadeAt after a backup = %v, want %v", at, made)
	}
	for _, args := range [][]string{{"restore", name}, {"back"}, {"reset", "chats"}} {
		before := time.Now()
		storeCommand(t, configDir, args...)
		if at := madeAt(); at.Before(before.Add(time.Hour)) {
			t.Errorf("MadeAt after store %v = %v, want an hour after %v or later", args, at, before)
		}
	}
}

func TestRunStore_ARestoreWithoutAStoreBeforeMakesNoneUp(t *testing.T) {
	configDir := mkdir(t, t.TempDir(), "config")
	t.Setenv(configDirVar, configDir)
	if code := RunStore(t.Context(), []string{"restore", "none.db"}, io.Discard, io.Discard); code == 0 {
		t.Fatal("a restore of no backup = 0")
	}
	openChatsOf(t, configDir) // refused, were the failed restore taken for a store that is gone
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

// One damaged record keeps no chat out of the backup, and what its Bot remembers is saved as ever: from its file, or as
// it was when that is gone.
func TestKeepMemories_ADamagedRecordStopsNoBackup(t *testing.T) {
	configDir := mkdir(t, t.TempDir(), "config")
	db, chats := openChatsOf(t, configDir)
	say(t, chats, robot, "wombat")
	say(t, chats, plain, "quokka")
	setMemory(t, chats, robot, "- old\n")
	if err := keepMemories(t.Context(), db, chats); err != nil {
		t.Fatalf("keepMemories: %v", err)
	}
	testsupport.ChatSQL(t, configDir, `update chats set head = '[]' where id = 'c-robot'`)
	setMemory(t, chats, robot, "- newer\n")

	made, err := backupsOf(t, db, chats, true).Run(t.Context(), backup.Nightly, "")
	if err != nil || len(made) != 2 || made[0].File != store.ChatsFile || made[0].Rows["memories"] != 1 || made[0].Rows["chats"] != 2 {
		t.Errorf("Run beside a damaged record = %+v, %v; want the chats' file with both chats and the memory, and marotte's", made, err)
	}
	saved := func() []string { return testsupport.ChatText(t, configDir, `select text from memories`) }
	if got := saved(); !slices.Equal(got, []string{"- newer\n"}) {
		t.Errorf("the memories = %q, want the damaged Bot's of now", got)
	}
	dir, _ := bot.Dir(string(robot), bot.Paths{ChatsDir: chats.Dir()})
	if err := os.Remove(filepath.Join(dir, "memory.md")); err != nil {
		t.Fatal(err)
	}
	if err := keepMemories(t.Context(), db, chats); err != nil {
		t.Fatalf("keepMemories: %v", err)
	}
	if got := saved(); !slices.Equal(got, []string{"- newer\n"}) {
		t.Errorf("the memories without the file = %q, want them kept: nobody knows whether this chat is a Bot", got)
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
	backups := backupsOf(t, db, chats, true)
	read := backups.page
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

// The command removes no backup, so the night after takes those of it that are beyond the number.
func TestNightlyBackup_ThinsThoseMadeWithTheCommand(t *testing.T) {
	configDir := mkdir(t, t.TempDir(), "config")
	db, chats := openChatsOf(t, configDir)
	say(t, chats, plain, "quokka")
	if err := db.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		storeCommand(t, configDir, "backup")
		time.Sleep(time.Second) // a backup is named by its second
	}
	db, chats = openChatsOf(t, configDir)
	b := backupsOf(t, db, chats, true)
	count := func() (n int) {
		t.Helper()
		list, err := b.List(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range list.Backups {
			if x.File == store.ChatsFile && x.Why == backup.ByHand {
				n++
			}
		}
		return n
	}
	if n := count(); n != 4 {
		t.Fatalf("%d backups after four commands", n)
	}
	b.kept = func(context.Context) (int, int, int) { return 2, 2, 3 }
	b.hour(t.Context())
	if _, err := b.Run(t.Context(), backup.Nightly, ""); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 3 {
		t.Errorf("%d made with the command stay after the night, want 3", n)
	}
}

func TestChatBackups_TheHourIsTheOneChosen(t *testing.T) {
	db, chats := openChatsOf(t, mkdir(t, t.TempDir(), "config"))
	b := backupsOf(t, db, chats, true)
	b.kept = func(context.Context) (int, int, int) { return 5, 2, 2 }
	if got := b.hour(t.Context()); got != 5 {
		t.Errorf("due at %d, want 5", got)
	}
}

func keeps(nightly int) func(context.Context) (hour, nightly, byHand int) {
	return func(context.Context) (int, int, int) { return 2, nightly, 2 }
}

func backupsOf(t *testing.T, db *store.DB, chats *chat.Store, nightly bool) *chatBackups {
	t.Helper()
	n := 0
	if nightly {
		n = 2
	}
	b, err := newChatBackups(db, chats, keeps(n), nil, func() string { return "" })
	if err != nil {
		t.Fatalf("newChatBackups: %v", err)
	}
	return b
}

// The nightly backup holds what the Bots remember at that moment, and the switch turns it off without a complaint about
// a missing one.
func TestNightlyBackup_WaitsForTheConfirmation(t *testing.T) {
	set := settings.Open(t.Context(), testsupport.SetupFile(t, settings.Parts...), settings.AgentDirs{}, settings.Past{HasData: true})
	if _, nightly, _ := set.Backups(t.Context()); nightly != 0 {
		t.Error("a nightly backup takes the place of an old one before a person confirmed the settings")
	}
	testsupport.Confirm(t, set)
	if _, nightly, _ := set.Backups(t.Context()); nightly == 0 {
		t.Error("none is made after it")
	}
}

func TestZone_IsTheOneInTheSettings(t *testing.T) {
	set := settings.Open(t.Context(), testsupport.SetupFile(t, settings.Parts...), settings.AgentDirs{}, settings.Past{})
	if got := set.Now().Zone(); got != time.Local {
		t.Errorf("without one = %v, want the clock of the container", got)
	}
	save := func(zone string) int {
		_, sec := testsupport.CallSettings(t, set, false, http.MethodGet, "general", "", "")
		tag, _ := sec["tag"].(string)
		status, _ := testsupport.CallSettings(t, set, false, http.MethodPut, "general", tag, `{"value": {"time_zone": "`+zone+`"}}`)
		return status
	}
	if status := save("Europe/Atlantis"); status < 400 || set.Now().Zone() != time.Local {
		t.Errorf("a zone that does not exist = %d, %v", status, set.Now().Zone())
	}
	if status := save("Asia/Tokyo"); status != http.StatusOK || set.Now().Zone().String() != "Asia/Tokyo" {
		t.Errorf("Tokyo = %d, %v", status, set.Now().Zone())
	}
}

// In the day after a yes a backup is made, and none goes for it.
func TestChatBackups_NoneGoesInTheDayToThinkAgain(t *testing.T) {
	configDir := mkdir(t, t.TempDir(), "config")
	db, chats := openChatsOf(t, configDir)
	b := backupsOf(t, db, chats, true)
	run := func(text string) backup.Backup {
		say(t, chats, robot, text)
		b.hour(t.Context())
		made, err := b.Run(t.Context(), backup.Nightly, "")
		if err != nil {
			t.Fatal(err)
		}
		return made[0]
	}
	count := func() (n int) {
		list, err := b.List(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range list.Backups {
			if x.File == store.ChatsFile {
				n++
			}
		}
		return n
	}
	one := run("one")
	whole, err := os.ReadFile(filepath.Join(configDir, store.BackupDir, one.Name))
	if err != nil {
		t.Fatal(err)
	}
	for days := 1; days <= 3; days++ { // the nights before
		before := one.Made.UTC().AddDate(0, 0, -days)
		name := strings.Replace(one.Name, one.Made.UTC().Format("20060102"), before.Format("20060102"), 1)
		// The file says itself when it was made.
		text := strings.ReplaceAll(string(whole), one.Made.UTC().Format(time.RFC3339), before.Format(time.RFC3339))
		if name == one.Name || text == string(whole) {
			t.Fatalf("no day in %q", one.Name)
		}
		if err := os.WriteFile(filepath.Join(configDir, store.BackupDir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b.kept = keeps(settings.AllBackups)
	run("two")
	if n := count(); n != 4 {
		t.Errorf("%d backups of the chats after a night in it, want all four", n)
	}
	b.kept = keeps(2)
	if lost, err := b.tooMany(t.Context(), string(backup.Nightly), 2); err != nil || lost.Count != 2 || !lost.OldestAt.Equal(one.Made.AddDate(0, 0, -3)) {
		t.Errorf("too many = %+v (%v), want the two oldest", lost, err)
	}
	if lost, err := b.tooMany(t.Context(), string(backup.ByHand), 1); err != nil || lost.Count != 0 {
		t.Errorf("too many by hand = %+v (%v), want none", lost, err)
	}
	run("three")
	if n := count(); n != 2 {
		t.Errorf("%d after it, want the last two", n)
	}
}

func TestChatBackups_TheNightlyOneFollowsTheSwitch(t *testing.T) {
	configDir := mkdir(t, t.TempDir(), "config")
	db, chats := openChatsOf(t, configDir)
	say(t, chats, robot, "wombat")
	setMemory(t, chats, robot, "- the kettle is on the left\n")

	off := backupsOf(t, db, chats, false)
	off.hour(t.Context())
	if made, err := off.Run(t.Context(), backup.Nightly, ""); len(made) != 0 || err != nil {
		t.Errorf("switched off: Run = %v, %v; want none and no error", made, err)
	}

	on := backupsOf(t, db, chats, true)
	on.hour(t.Context())
	made, err := on.Run(t.Context(), backup.Nightly, "")
	if err != nil {
		t.Fatalf("switched on: Run = %v", err)
	}
	saved := testsupport.ChatText(t, configDir, `select text from memories`)
	if rows := made[0].Rows["memories"]; rows != 1 || !slices.Equal(saved, []string{"- the kettle is on the left\n"}) {
		t.Errorf("the backup holds %d memories, copied from %q; want the Bot's", rows, saved)
	}
}

// The metric behind the alert says that the last try failed, and is quiet after a good one. A scrape asks only the last
// look, so a disk that hangs holds none up.
func TestChatBackups_TheMetricFollowsTheLastTry(t *testing.T) {
	configDir := mkdir(t, t.TempDir(), "config")
	db, chats := openChatsOf(t, configDir)
	say(t, chats, plain, "quokka")
	b := backupsOf(t, db, chats, true)
	w := conditions.NewWatch(nil, b.wrong)
	obs.ReadConditions(func(context.Context) ([]health.Condition, map[string][]string, error) {
		all, _ := w.Now()
		return all, nil, nil
	})
	t.Cleanup(func() {
		obs.ReadConditions(func(context.Context) ([]health.Condition, map[string][]string, error) { return nil, nil, nil })
	})
	looked := func() string {
		t.Helper()
		w.Again(t.Context())
		kept := b.kept
		b.kept = func(context.Context) (hour, nightly, byHand int) {
			t.Error("a scrape reads the settings")
			return 0, 0, 0
		}
		defer func() { b.kept = kept }()
		return backupMetric(t)
	}
	folder := filepath.Join(configDir, store.BackupDir)
	if err := os.WriteFile(folder, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := b.Run(t.Context(), backup.Nightly, ""); err == nil {
		t.Fatal("Run with a file in the folder's place: no error")
	}
	if got := looked(); got != "1" {
		t.Errorf("after a failed try the metric = %s, want 1", got)
	}
	b.kept = keeps(0)
	if got := looked(); got != "0" {
		t.Errorf("once switched off the metric = %s, want 0", got)
	}
	b.kept = keeps(2)
	if err := os.Remove(folder); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Run(t.Context(), backup.Nightly, ""); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := looked(); got != "0" {
		t.Errorf("after a good one the metric = %s, want 0", got)
	}
}

func backupMetric(t *testing.T) string {
	t.Helper()
	rec := httptest.NewRecorder()
	obs.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	_, after, found := strings.Cut(rec.Body.String(), "\nmarotte_chat_backup_failing ")
	if !found {
		t.Fatal("the metrics page has no marotte_chat_backup_failing")
	}
	value, _, _ := strings.Cut(after, "\n")
	return value
}
