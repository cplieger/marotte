package chat

import (
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// A rewrite that is saved and cannot be read back leaves no half of the chat behind: the next read starts from the rows.
func TestReconcile_ARewriteThatIsNotReadBackIsReadAnew(t *testing.T) {
	s, _ := newTestStore(t)
	const id marotte.ChatID = "c1"
	for _, words := range []string{"first", "second"} {
		closeTurn(t, s, id, promptTurn(t, s, id, "m-"+words, words), marotte.TurnOutcomeCompleted)
	}
	saved := testsupport.ChatText(t, s.dir, `select line from entries order by id`)
	testsupport.ChatSQL(t, s.dir, `
create trigger spoil after insert on entries begin update entries set line = 'x' where id = new.id; end`)

	_, _, err := s.Reconcile(t.Context(), id, func(l *EntryLog, _ EntryHeader) (bool, error) {
		entries, _, err := l.AllWithReverted(t.Context())
		if err != nil {
			return false, err
		}
		entries[len(entries)-1].Ts++
		return true, l.Rewrite(t.Context(), entries)
	})
	if err == nil {
		t.Fatal("Setup: the rewritten log was read back")
	}
	testsupport.ChatSQL(t, s.dir, `drop trigger spoil`)
	for i, line := range saved {
		testsupport.ChatSQL(t, s.dir, `update entries set line = ? where id = (select id from entries order by id limit 1 offset ?)`, line, i)
	}

	if entries, err := s.All(t.Context(), id); err != nil || len(entries) != len(saved) {
		t.Errorf("All = %d entries, %v; want the %d saved ones", len(entries), err, len(saved))
	}
	page, _, err := s.page(t.Context(), id, 10, "")
	if err != nil || page == nil || len(page.Entries) != len(saved) {
		t.Errorf("Page = %+v, %v; want the %d saved entries", page, err, len(saved))
	}
}
