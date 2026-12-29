package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/testsupport"
)

// openStore is NewStore over a database in dir, with dir for the Bots' folders too.
func openStore(t testing.TB, dir string, opts ...StoreOption) (*Store, error) {
	t.Helper()
	return NewStore(testsupport.ChatDB(t, dir), dir, opts...)
}

// openRunLog opens a log with no header over a database in dir.
func openRunLog(t testing.TB, dir, workflowID string, opts ...EntryLogOption) *EntryLog {
	t.Helper()
	rows := testsupport.ChatDB(t, dir).Log(store.LogKey{Kind: store.RunLog, Owner: workflowID})
	l, err := OpenEntryLog(context.WithoutCancel(t.Context()), rows, NoHeader(), opts...)
	if err != nil {
		t.Fatalf("open the log of %s: %v", workflowID, err)
	}
	return l
}

// refuseLines lets the store take no new line in dir once it holds held of them, until undo.
func refuseLines(t testing.TB, dir string, held int) (undo func()) {
	t.Helper()
	testsupport.ChatSQL(t, dir, fmt.Sprintf(`
create trigger planted before insert on entries when (select count(*) from entries) >= %d
begin select raise(abort, 'planted'); end`, held))
	return func() { testsupport.ChatSQL(t, dir, `drop trigger planted`) }
}

// refuseHeads lets the store save no record in dir until undo.
func refuseHeads(t testing.TB, dir string) (undo func()) {
	t.Helper()
	testsupport.ChatSQL(t, dir, `
create trigger planted_heads before update on chats begin select raise(abort, 'planted'); end`)
	return func() { testsupport.ChatSQL(t, dir, `drop trigger planted_heads`) }
}

// rewriteChat edits a record behind the store, as a previous boot would leave it.
func rewriteChat(t testing.TB, s *Store, id marotte.ChatID, fn func(c *marotte.Chat)) {
	t.Helper()
	var c marotte.Chat
	if err := json.Unmarshal([]byte(testsupport.ChatHead(t, s.dir, string(id))), &c); err != nil {
		t.Fatalf("Setup: read the record of %s: %v", id, err)
	}
	fn(&c)
	head, err := json.Marshal(&c)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	testsupport.SetChatHead(t, s.dir, string(id), string(head))
}

// closeChats closes s's database, after which nothing of any chat can be read or saved: what a file that does not open
// is to the store.
func closeChats(t testing.TB, s *Store) {
	t.Helper()
	if err := s.db.Close(context.WithoutCancel(t.Context())); err != nil {
		t.Fatalf("Setup: close the chats: %v", err)
	}
}
