package testsupport

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
)

// openChats holds the store each test folder has open: a second opening of one is refused, so a test that starts its
// app again on a folder gets the same one.
var openChats sync.Map // folder to *openedChats

type openedChats struct {
	db   *store.DB
	err  error
	once sync.Once
}

// ChatDB is the database of the chats of the config folder dir, opened at the first call and closed when that call's
// test ends.
func ChatDB(t testing.TB, dir string) *store.DB {
	t.Helper()
	held, _ := openChats.LoadOrStore(dir, &openedChats{})
	o, _ := held.(*openedChats)
	o.once.Do(func() {
		if o.err = copyEmptyStore(dir); o.err != nil {
			return
		}
		if o.db, o.err = store.Open(context.WithoutCancel(t.Context()), dir, "test"); o.err == nil {
			o.err = o.db.Err()
		}
		t.Cleanup(func() { CloseChatDB(t, dir) })
	})
	if o.err != nil {
		t.Fatalf("open the chats of %s: %v", dir, o.err)
	}
	return o.db
}

// SetupFile is a marotte.db of the test's own with parts, closed when the test ends.
func SetupFile(t testing.TB, parts ...sqlitestore.Part) *store.File {
	t.Helper()
	return SetupDB(t, parts...).Setup()
}

// SetupDB is a store of the test's own whose marotte.db has parts, closed when the test ends.
func SetupDB(t testing.TB, parts ...sqlitestore.Part) *store.DB {
	t.Helper()
	dir := t.TempDir()
	if err := copyEmptyStore(dir, parts...); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(context.WithoutCancel(t.Context()), dir, "test", parts...)
	if err == nil {
		err = db.Setup().Err()
	}
	if err != nil {
		t.Fatalf("open what was set up: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(context.Background()); err != nil {
			t.Errorf("close what was set up: %v", err)
		}
	})
	return db
}

// emptyStores are the files of a store nothing was saved to, for each set of parts. Copying them takes a third of the time
// of making one, and thousands of tests open one.
var emptyStores sync.Map // names of the parts to func() (map[string][]byte, error)

func emptyStore(parts []sqlitestore.Part) (files map[string][]byte, err error) {
	names := make([]string, len(parts))
	for i := range parts {
		names[i] = parts[i].Name
	}
	made, _ := emptyStores.LoadOrStore(strings.Join(names, " "), sync.OnceValues(func() (map[string][]byte, error) { return makeStore(parts) }))
	get, _ := made.(func() (map[string][]byte, error))
	return get()
}

func makeStore(parts []sqlitestore.Part) (files map[string][]byte, err error) {
	dir, err := os.MkdirTemp("", "marotte-empty-store-")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	db, err := store.Open(context.Background(), dir, "test", parts...)
	if err == nil {
		err = errors.Join(db.Err(), db.Close(context.Background()))
	}
	if err != nil {
		return nil, err
	}
	files = map[string][]byte{}
	return files, fs.WalkDir(os.DirFS(dir), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		files[name], err = os.ReadFile(filepath.Join(dir, name))
		return err
	})
}

// copyEmptyStore puts them into dir unless it holds a store.
func copyEmptyStore(dir string, parts ...sqlitestore.Part) error {
	if _, err := os.Lstat(filepath.Join(dir, store.DirName)); err == nil {
		return nil
	}
	files, err := emptyStore(parts)
	if err != nil {
		return err
	}
	for name, data := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// CloseChatDB closes the database of dir before its test ends, for an app that opens the folder itself.
func CloseChatDB(t testing.TB, dir string) {
	t.Helper()
	held, _ := openChats.LoadAndDelete(dir)
	o, ok := held.(*openedChats)
	if !ok || o.db == nil {
		return
	}
	if err := o.db.Close(context.Background()); err != nil {
		t.Errorf("close the chats of %s: %v", dir, err)
	}
}

// ChatSQL runs a statement on the chats of dir past the store, as somebody with a SQLite program would.
func ChatSQL(t testing.TB, dir, statement string, args ...any) {
	t.Helper()
	raw := rawChats(t, dir)
	defer func() { _ = raw.Close() }()
	if _, err := raw.ExecContext(t.Context(), statement, args...); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}

// ChatText answers the first column of a query on the chats of dir, read past the store.
func ChatText(t testing.TB, dir, query string, args ...any) (out []string) {
	t.Helper()
	raw := rawChats(t, dir)
	defer func() { _ = raw.Close() }()
	rows, err := raw.QueryContext(t.Context(), query, args...)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		out = append(out, text)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return out
}

func rawChats(t testing.TB, dir string) *sql.DB {
	t.Helper()
	raw, err := sql.Open("sqlite", "file:"+filepath.Join(dir, store.DirName, "chats.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// ChatLines are the lines of owner's own log in dir as they are saved, a chat's or a workflow's.
func ChatLines(t testing.TB, dir, owner string) []string {
	t.Helper()
	return ChatText(t, dir, `
select line from entries where log = (select id from logs where owner = ? and session = '' and gone = 0) order by id`, owner)
}

// SpoilChatLines makes every line of owner's log in dir that spoil picks one that does not decode, so a read that
// touches it fails.
func SpoilChatLines(t testing.TB, dir, owner string, spoil func(*marotte.Entry) bool) {
	t.Helper()
	for _, line := range ChatLines(t, dir, owner) {
		var e marotte.Entry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("Setup: read a line: %v", err)
		}
		if spoil(&e) {
			ChatSQL(t, dir, `update entries set line = 'x' where turn = ? and seq = ?`, e.Turn, e.Seq)
		}
	}
}

// ChatHead is the record of chat id in dir as it is saved, "" for none.
func ChatHead(t testing.TB, dir, id string) string {
	t.Helper()
	for _, head := range ChatText(t, dir, `select head from chats where id = ?`, id) {
		return head
	}
	return ""
}

// SetChatHead saves head as the record of chat id in dir past the store, as an earlier version or a hand left it.
func SetChatHead(t testing.TB, dir, id, head string) {
	t.Helper()
	ChatSQL(t, dir, `
insert into chats(id, head, updated_at) values(?1, ?2, coalesce(json_extract(?2, '$.updated_at'), 0))
on conflict(id) do update set head = excluded.head, updated_at = excluded.updated_at, used_at = 0`, id, head)
}

// DropChatHead takes the record of chat id in dir away and leaves its logs and its folder.
func DropChatHead(t testing.TB, dir, id string) {
	t.Helper()
	ChatSQL(t, dir, `delete from chats where id = ?`, id)
}

// SpoilChatHead makes the record of chat id in dir one that does not decode, and answers what puts it back.
func SpoilChatHead(t testing.TB, dir, id string) (restore func()) {
	t.Helper()
	head := ChatHead(t, dir, id)
	SetChatHead(t, dir, id, `[]`)
	return func() {
		if head == "" {
			DropChatHead(t, dir, id)
			return
		}
		SetChatHead(t, dir, id, head)
	}
}
