package composition

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/testsupport"
)

const old20, old40 = marotte.ChatID("c-20"), marotte.ChatID("c-40")

// oldInstallation is what a version before the settings were in marotte.db left: its tables, two closed chats of 20 and
// 40 days, and a look at the clock a minute ago.
func oldInstallation(t *testing.T) *Config {
	t.Helper()
	cfg := stampConfig(t)
	names := map[string]bool{}
	for _, p := range settings.Parts {
		names[p.Name] = true
	}
	oldParts := slices.DeleteFunc(slices.Clone(setupParts), func(p sqlitestore.Part) bool { return names[p.Name] })
	db, err := store.Open(t.Context(), cfg.ConfigDir, "old", oldParts...)
	if err != nil {
		t.Fatal(err)
	}
	chats, err := chat.NewStore(db, chatsDir(cfg.ConfigDir))
	if err != nil {
		t.Fatal(err)
	}
	say(t, chats, old20, "quokka")
	say(t, chats, old40, "wombat")
	if err := db.Setup().Save(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `insert into retention_clock values(1, ?, 0)`, time.Now().Add(-time.Minute).UnixMilli())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(context.WithoutCancel(t.Context())); err != nil {
		t.Fatal(err)
	}
	for id, days := range map[marotte.ChatID]int{old20: 20, old40: 40} {
		testsupport.ChatSQL(t, cfg.ConfigDir, `update chats set used_at = ?1, updated_at = ?1 where id = ?2`, time.Now().AddDate(0, 0, -days).UnixMilli(), string(id))
	}
	return cfg
}

// runningApp is the app as main runs it, on a port of its own, until the test ends or stop is called.
type runningApp struct {
	*App
	logs *seamLogs
	url  string
	// tag is what the last answer had, which the next call goes by.
	tag  string
	stop func()
}

func runApp(t *testing.T, cfg *Config) *runningApp {
	t.Helper()
	cfg.ListenAddr = "127.0.0.1:0"
	app, err := Build(t.Context(), cfg, fstest.MapFS{"static/index.html": {Data: []byte("x")}})
	if err != nil {
		t.Fatal(err)
	}
	r := &runningApp{App: app, logs: captureSeamLogs(t)}
	ended := make(chan error, 1)
	go func() { ended <- app.Run() }()
	r.stop = sync.OnceFunc(func() {
		_ = syscall.Kill(os.Getpid(), syscall.SIGTERM) // what Run waits for
		if err := <-ended; err != nil {
			t.Errorf("Run = %v", err)
		}
		app.Shutdown()
		app.roots.release() // as at the end of the process
	})
	waitFor(t, "the server to listen", func() bool {
		r.logs.mu.Lock()
		defer r.logs.mu.Unlock()
		for _, line := range r.logs.lines {
			if _, addr, found := strings.Cut(line, "addr=127.0.0.1:"); found {
				port, _, _ := strings.Cut(addr, " ")
				r.url = "http://127.0.0.1:" + port
			}
		}
		return r.url != ""
	})
	t.Cleanup(r.stop)
	return r
}

// ask sends a call from marotte's page or from a program, and answers confirmed of the settings.
func (r *runningApp) ask(t *testing.T, method, path, body string, page bool) (status int, confirmed bool) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, r.url+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if tag := r.tag; tag != "" {
		req.Header.Set("If-Match", `"`+tag+`"`)
	}
	if page {
		req.Header.Set("Origin", r.url)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var got struct {
		Tag       string
		Confirmed bool
	}
	if res.StatusCode == http.StatusOK {
		if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
	}
	r.tag = got.Tag
	return res.StatusCode, got.Confirmed
}

// confirm is a person's yes to the settings as they are.
func (r *runningApp) confirm(t *testing.T) {
	t.Helper()
	r.ask(t, http.MethodGet, "/api/settings/sections", "", true)
	if status, _ := r.ask(t, http.MethodPost, "/api/settings/confirm", "", true); status != http.StatusNoContent {
		t.Fatalf("a person's confirmation = %d", status)
	}
}

// aDayLater makes the last save of fewer days, or yes to them, one of two days ago, and the day that a start gives once
// more one of yesterday.
func aDayLater(t *testing.T, cfg *Config) {
	t.Helper()
	db, err := store.Open(t.Context(), cfg.ConfigDir, "test", setupParts...)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Setup().Save(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `update settingsapi_shorter set saved_at = saved_at - 172800000, again_at = saved_at - 86400000`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(context.WithoutCancel(t.Context())); err != nil {
		t.Fatal(err)
	}
}

// passes has the purge look twice, so that one look began after whatever was done before.
func (r *runningApp) passes(t *testing.T) {
	t.Helper()
	for range 2 {
		n := r.logs.count(seamPassLine)
		r.purgeScheduler.Trigger()
		waitFor(t, "a purge pass", func() bool { return r.logs.count(seamPassLine) > n })
	}
}

func chatIDs(t *testing.T, cfg *Config) []string {
	t.Helper()
	return testsupport.ChatText(t, cfg.ConfigDir, `select id from chats order by id`)
}

func TestBuild_DeletesNothingUntilSomebodyConfirmed(t *testing.T) {
	cfg := oldInstallation(t)
	app := runApp(t, cfg)

	app.passes(t)
	if got, want := chatIDs(t, cfg), []string{string(old20), string(old40)}; !slices.Equal(got, want) {
		t.Fatalf("chats before the confirmation = %v, want %v", got, want)
	}
	if _, confirmed := app.ask(t, http.MethodGet, "/api/settings", "", true); confirmed {
		t.Error("an update counts as confirmed")
	}
	app.ask(t, http.MethodPost, "/api/command", `{"type":"create_chat","payload":{"name":"early"}}`, true)
	if got := testsupport.ChatText(t, cfg.ConfigDir, `select head ->> 'supervised_mode' from chats where head ->> 'name' = 'early'`); !slices.Equal(got, []string{"1"}) {
		t.Errorf("a chat made before the confirmation has supervised_mode %v, want it on", got)
	}
	testsupport.ChatSQL(t, cfg.ConfigDir, `delete from chats where head ->> 'name' = 'early'`)
	app.ask(t, http.MethodGet, "/api/settings/sections", "", false)
	if status, _ := app.ask(t, http.MethodPost, "/api/settings/confirm", "", false); status != http.StatusForbidden {
		t.Errorf("a program's confirmation = %d, want 403", status)
	}
	if status, confirmed := app.ask(t, http.MethodPatch, "/api/settings", `{"chat_retention_days": 30}`, true); status != http.StatusOK || confirmed {
		t.Errorf("PATCH = %d, confirmed %v; a change alone confirms nothing", status, confirmed)
	}
	app.passes(t)
	if got := chatIDs(t, cfg); len(got) != 2 {
		t.Fatalf("chats after a program's try and a change = %v, want both", got)
	}

	app.confirm(t)
	app.confirm(t)
	app.passes(t)
	if got := chatIDs(t, cfg); len(got) != 2 {
		t.Fatalf("chats right after the yes = %v, want both for a day: the version before kept them for ever", got)
	}
	app.stop()
	aDayLater(t, cfg)
	app = runApp(t, cfg)
	app.passes(t)
	testsupport.Eventually(t, "the chat of 40 days to go", func() bool { return slices.Equal(chatIDs(t, cfg), []string{string(old20)}) })
}

func TestBuild_WhoHasToConfirm(t *testing.T) {
	cfg := stampConfig(t)
	confirmed := func(cfg *Config) bool {
		app := runApp(t, cfg)
		defer app.stop()
		_, yes := app.ask(t, http.MethodGet, "/api/settings", "", true)
		return yes
	}
	if first, next := confirmed(cfg), confirmed(cfg); !first || !next {
		t.Errorf("a new installation is asked: confirmed %v at its first start, %v at the next", first, next)
	}

	storeCommand(t, cfg.ConfigDir, "backup")
	list := storeCommand(t, cfg.ConfigDir, "backups")
	names := slices.DeleteFunc(strings.Fields(list), func(word string) bool { return !strings.HasSuffix(word, ".db") })[:2] // the newest of each file
	storeCommand(t, cfg.ConfigDir, append([]string{"restore"}, names...)...)
	if confirmed(cfg) {
		t.Errorf("a start on what %q restored is not asked; the list was %s", names, list)
	}

	for _, sign := range []string{"chats/c-old/bot.json", "config.json"} {
		left := stampConfig(t)
		writeFixture(t, filepath.Join(left.ConfigDir, sign), "{}")
		if confirmed(left) {
			t.Errorf("a start beside %s is not asked", sign)
		}
	}
}

// The chats have a backup of their own, so they can come back beside settings that were confirmed without them.
func TestBuild_AsksAgainOverChatsARestoreBroughtBack(t *testing.T) {
	cfg := oldInstallation(t)
	app := runApp(t, cfg)
	app.ask(t, http.MethodPatch, "/api/settings", `{"chat_retention_days": -1}`, true)
	app.confirm(t)
	app.stop()
	storeCommand(t, cfg.ConfigDir, "backup")
	list := storeCommand(t, cfg.ConfigDir, "backups")
	at := slices.IndexFunc(strings.Fields(list), func(word string) bool { return strings.HasPrefix(word, "marotte-chats-") })

	app = runApp(t, cfg)
	if status, confirmed := app.ask(t, http.MethodPatch, "/api/settings", `{"chat_retention_days": 7}`, true); status != http.StatusOK || !confirmed {
		t.Fatalf("PATCH = %d, confirmed %v; a start after the confirmation asks for none", status, confirmed)
	}
	app.passes(t)
	if got := chatIDs(t, cfg); len(got) != 2 {
		t.Fatalf("chats right after Days kept went from for ever to 7 = %v, want both for a day", got)
	}
	app.stop()
	aDayLater(t, cfg)
	app = runApp(t, cfg)
	app.passes(t)
	testsupport.Eventually(t, "the chats to go by age", func() bool { return len(chatIDs(t, cfg)) == 0 })
	app.stop()
	storeCommand(t, cfg.ConfigDir, "restore", strings.Fields(list)[at])

	app = runApp(t, cfg)
	app.passes(t)
	if got := chatIDs(t, cfg); len(got) != 2 {
		t.Fatalf("chats after the restore = %v, want both until somebody confirmed", got)
	}
	app.stop()
	app = runApp(t, cfg) // asked once, it goes on asking
	if status, confirmed := app.ask(t, http.MethodGet, "/api/settings", "", true); status != http.StatusOK || confirmed {
		t.Errorf("GET = %d, confirmed %v; want false until somebody said yes", status, confirmed)
	}
	app.confirm(t)
	app.stop()
	aDayLater(t, cfg)
	app = runApp(t, cfg)
	app.passes(t)
	testsupport.Eventually(t, "the chats to go once more", func() bool { return len(chatIDs(t, cfg)) == 0 })
}

// The chats that store back brings back were asked about long ago, over other settings than those of today.
func TestBuild_AsksAgainOverChatsThatComeBack(t *testing.T) {
	cfg := oldInstallation(t)
	app := runApp(t, cfg)
	app.ask(t, http.MethodPatch, "/api/settings", `{"chat_retention_days": -1}`, true)
	app.confirm(t)
	app.stop()
	storeCommand(t, cfg.ConfigDir, "backup")
	list := strings.Fields(storeCommand(t, cfg.ConfigDir, "backups"))
	at := slices.IndexFunc(list, func(word string) bool { return strings.HasPrefix(word, "marotte-chats-") })
	storeCommand(t, cfg.ConfigDir, "restore", list[at])

	app = runApp(t, cfg)
	app.ask(t, http.MethodPatch, "/api/settings", `{"chat_retention_days": 7}`, true)
	app.confirm(t)
	app.stop()
	aDayLater(t, cfg)
	storeCommand(t, cfg.ConfigDir, "back")

	app = runApp(t, cfg)
	app.passes(t)
	if got := chatIDs(t, cfg); len(got) != 2 {
		t.Errorf("chats after store back = %v, want both", got)
	}
	if status, confirmed := app.ask(t, http.MethodGet, "/api/settings", "", true); status != http.StatusOK || confirmed {
		t.Errorf("GET = %d, confirmed %v; want to be asked over the chats that came back", status, confirmed)
	}
}

// The settings alone can come back too, with the yes that somebody gave to them long ago.
func TestBuild_AsksAgainOverSettingsThatComeBack(t *testing.T) {
	cfg := oldInstallation(t)
	app := runApp(t, cfg)
	app.ask(t, http.MethodPatch, "/api/settings", `{"chat_retention_days": -1}`, true)
	app.confirm(t)
	app.stop()
	storeCommand(t, cfg.ConfigDir, "backup")
	list := strings.Fields(storeCommand(t, cfg.ConfigDir, "backups"))
	at := slices.IndexFunc(list, func(word string) bool {
		return strings.HasPrefix(word, "marotte-") && !strings.HasPrefix(word, "marotte-chats-")
	})
	app = runApp(t, cfg)
	app.ask(t, http.MethodPatch, "/api/settings", `{"chat_retention_days": 60}`, true)
	app.stop()
	aDayLater(t, cfg)
	storeCommand(t, cfg.ConfigDir, "restore", list[at])
	app = runApp(t, cfg)
	app.confirm(t)
	app.stop()
	for id, days := range map[marotte.ChatID]int{old20: 70, old40: 90} {
		testsupport.ChatSQL(t, cfg.ConfigDir, `update chats set used_at = ?1, updated_at = ?1 where id = ?2`, time.Now().AddDate(0, 0, -days).UnixMilli(), string(id))
	}
	storeCommand(t, cfg.ConfigDir, "back")

	app = runApp(t, cfg)
	app.passes(t)
	if got := chatIDs(t, cfg); len(got) != 2 {
		t.Errorf("chats after store back = %v, want both", got)
	}
	if status, confirmed := app.ask(t, http.MethodGet, "/api/settings", "", true); status != http.StatusOK || confirmed {
		t.Errorf("GET = %d, confirmed %v; want to be asked over the settings that came back", status, confirmed)
	}
}

// Also where that could not be written down, as on a full disk.
func TestStoreMadeAt_IsNowForChatsFromElsewhere(t *testing.T) {
	db := testsupport.ChatDB(t, t.TempDir())
	made := storeMadeAt(db, false)
	if at := storeMadeAt(db, true); !at.After(made) {
		t.Errorf("for chats from elsewhere = %v, the store was made at %v; want now", at, made)
	}
}

// Nobody knows whether the chats came with a restore when the question fails, so the yes from before does not count.
func TestBuild_AsksAgainWhenItCannotTellWhereTheChatsCameFrom(t *testing.T) {
	cfg := oldInstallation(t)
	app := runApp(t, cfg)
	app.confirm(t)
	app.stop()
	testsupport.ChatSQL(t, cfg.ConfigDir, `drop table asked`)
	made := func() string {
		text, err := os.ReadFile(filepath.Join(cfg.ConfigDir, "chats-made"))
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	before := made()

	app = runApp(t, cfg)
	if status, confirmed := app.ask(t, http.MethodGet, "/api/settings", "", true); status != http.StatusOK || confirmed {
		t.Errorf("GET = %d, confirmed %v; want false", status, confirmed)
	}
	if made() == before {
		t.Error("Kiro's sessions of the chats that were here before are swept")
	}
}
