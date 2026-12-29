package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/cplieger/go/sqlitestore"
)

const (
	// itemsBytes is how much text one save adds to the index, so no other save waits long behind it.
	itemsBytes = 64 << 10
	// itemsGone is how many items one save takes out.
	itemsGone = 500
)

// The kinds of entries whose text another turn's can change, or that say how a turn stands (entries_facts).
const (
	KindTurnClose  = "turn_close"
	KindTurnWake   = "turn_wake"
	KindRunNamed   = "run_named"
	KindTurnRevert = "turn_revert"
)

// Item is one thing a turn can draw. Child is the sub-agent's session whose log it opens, "" for none, and Bytes how much
// text it draws.
type Item struct {
	Text  string
	Child string
	Bytes int
	View  View
}

// View is when an item is drawn.
type View int

// The views: quiet hooks can be hidden by a setting, and then the text around one can be one item.
const (
	Always View = iota
	HooksShown
	HooksHidden
)

// StaleTurn is a turn whose lines the index does not hold as they are.
type StaleTurn struct {
	Turn string
	// Rows are its lines, and Names the lines that give the workflows of its log their names when it has a wake.
	Rows, Names []Row
	// Cards names, by the call it is of, the session of each sub-agent whose record names its card.
	Cards map[string]string

	id, log, stale int64
	seen           lines
}

// lines says which ones a turn has.
type lines struct{ count, last int64 }

func scanLines(r *sql.Rows) (l lines, err error) {
	err = r.Scan(&l.count, &l.last)
	return l, err
}

const turnLines = `select count(*), coalesce(max(id), 0) from entries indexed by entries_turn where log = ? and turn = ?`

// markStale notes that lines of turns were saved or deleted, and that names was among them.
func (l *Log) markStale(ctx context.Context, tx *sqlitestore.Tx, log int64, turns []string, saved []Line) error {
	if l.key.Kind == RunLog {
		return nil
	}
	set, err := json.Marshal(turns)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `
insert into turns(log, turn) select ?, value from json_each(?) where true
on conflict(log, turn) do update set stale = 1 where stale = 0`, log, string(set)); err != nil {
		return err
	}
	for i := range saved {
		if saved[i].Kind != KindRunNamed {
			continue
		}
		// The heading of an earlier wake names the workflow from now on. Counted up, for a turn that is being indexed.
		if _, err = tx.ExecContext(ctx, `
update turns set stale = stale + 1 where log = ?1 and turn in (
  select turn from entries indexed by entries_facts
  where kind in ('turn_close', 'turn_wake', 'run_named', 'turn_revert') and kind = 'turn_wake' and log = ?1
    and instr(line, json_extract(?2, '$.payload.run')) > 0)`, log, string(saved[i].JSON)); err != nil {
			return err
		}
	}
	return nil
}

// Touch makes a turn stale, for what is new about it in no line of its log.
func (l *Log) Touch(ctx context.Context, turn string) error {
	err := l.db.save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `
update turns set stale = stale + 1 where turn = ? and log in (select id from logs where kind = ? and owner = ? and session = ? and gone = 0)`,
			turn, l.key.Kind, l.key.Owner, l.key.Session)
		return err
	})
	if err == nil {
		l.db.wakeIndex()
	}
	return err
}

// Changed answers a channel that has something in it once lines were saved since it was read.
func (d *DB) Changed() <-chan struct{} { return d.changed }

// NextStale answers the first stale turn after a number that is closed, with its number, nil when there is none.
func (d *DB) NextStale(ctx context.Context, after int64) (t *StaleTurn, id int64, err error) {
	err = d.read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		next, found, readErr := sqlitestore.One(ctx, tx, func(r *sql.Rows) (t StaleTurn, err error) {
			err = r.Scan(&t.id, &t.log, &t.Turn, &t.stale)
			return t, err
		}, `
select t.id, t.log, t.turn, t.stale from turns t indexed by turns_stale join logs l on l.id = t.log
where t.stale > 0 and t.id > ? and l.gone = 0 and (
  exists (select 1 from entries e indexed by entries_facts where e.kind in ('turn_close', 'turn_wake', 'run_named', 'turn_revert')
    and e.kind = 'turn_close' and e.log = t.log and e.turn = t.turn)
  or not exists (select 1 from entries e indexed by entries_turn where e.log = t.log and e.turn = t.turn))
order by t.id limit 1`, after)
		if readErr == nil && found {
			t, id = &next, next.id
			readErr = t.read(ctx, tx)
		}
		return readErr
	})
	return t, id, err
}

// read fills in what the turn is made of.
func (t *StaleTurn) read(ctx context.Context, tx *sqlitestore.Tx) (err error) {
	if t.seen, _, err = sqlitestore.One(ctx, tx, scanLines, turnLines, t.log, t.Turn); err != nil {
		return err
	}
	if t.Rows, err = sqlitestore.All(ctx, tx, scanRow,
		`select id, turn, line from entries indexed by entries_turn where log = ? and turn = ? order by id`, t.log, t.Turn); err != nil {
		return err
	}
	cards, err := sqlitestore.All(ctx, tx, func(r *sql.Rows) (c [2]string, err error) {
		err = r.Scan(&c[0], &c[1])
		return c, err
	}, `
select json_extract(c.record, '$.card'), c.session from logs c join logs l on l.owner = c.owner
where l.id = ? and l.kind = 'chat' and c.kind = 'child' and c.gone = 0 and json_extract(c.record, '$.card') is not null`, t.log)
	if err != nil {
		return err
	}
	t.Cards = make(map[string]string, len(cards))
	for _, c := range cards {
		t.Cards[c[0]] = c[1]
	}
	_, wakes, err := one(ctx, tx, `
select 1 from entries indexed by entries_facts
where kind in ('turn_close', 'turn_wake', 'run_named', 'turn_revert') and kind = 'turn_wake' and log = ? and turn = ? limit 1`, t.log, t.Turn)
	if err != nil || !wakes {
		return err
	}
	t.Names, err = sqlitestore.All(ctx, tx, scanRow, `
select id, turn, line from entries indexed by entries_facts
where kind in ('turn_close', 'turn_wake', 'run_named', 'turn_revert') and kind = 'run_named' and log = ? order by id`, t.log)
	return err
}

// errChangedMeanwhile ends the save of a turn that is another one by now.
var errChangedMeanwhile = errors.New("store: the turn has changed since it was read")

// Index puts what t can draw into the index, a part in each save. Until the last one the turn stays stale, and nobody
// finds its items. done is false when its lines have changed since they were read, or its chat is gone.
func (d *DB) Index(ctx context.Context, t *StaleTurn, items []Item) (done bool, err error) {
	for more := true; more; {
		err = d.Save(ctx, func(ctx context.Context, c *Change) (dropErr error) {
			more, dropErr = dropItems(ctx, c.tx, `select id from items where turn = ? limit ?`, t.id)
			return dropErr
		})
		if err != nil {
			return false, err
		}
	}
	bytes := 0
	for i := range items {
		bytes += items[i].Bytes
	}
	for last := false; !last; {
		var part []Item
		part, items = nextPart(items)
		last = len(items) == 0
		err = d.Save(ctx, func(ctx context.Context, c *Change) error {
			addErr := addItems(ctx, c.tx, t.id, part)
			if addErr == nil && last {
				addErr = t.finish(ctx, c.tx, bytes)
			}
			return addErr
		})
		if err != nil {
			break
		}
	}
	if errors.Is(err, errChangedMeanwhile) {
		return false, nil
	}
	return err == nil, err
}

// nextPart is what of items goes into one save, at least one, and the rest.
func nextPart(items []Item) (part, rest []Item) {
	n, size := 0, 0
	for n < len(items) && (n == 0 || size+len(items[n].Text) <= itemsBytes) {
		size += len(items[n].Text)
		n++
	}
	return items[:n], items[n:]
}

func addItems(ctx context.Context, tx *sqlitestore.Tx, turn int64, items []Item) error {
	for i := range items {
		if err := addItem(ctx, tx, turn, &items[i]); err != nil {
			return err
		}
	}
	return nil
}

func addItem(ctx context.Context, tx *sqlitestore.Tx, turn int64, item *Item) error {
	res, err := tx.ExecContext(ctx, `insert into items(turn, child, view) values(?, nullif(?, ''), ?)`, turn, item.Child, item.View)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `insert into found(rowid, text) values(?, ?)`, id, item.Text)
	return err
}

// finish makes t's items count, unless it has changed. A turn that a rewrite left without lines goes.
func (t *StaleTurn) finish(ctx context.Context, tx *sqlitestore.Tx, bytes int) error {
	now, _, err := sqlitestore.One(ctx, tx, scanLines, turnLines, t.log, t.Turn)
	if err != nil {
		return err
	}
	if now != t.seen {
		return errChangedMeanwhile
	}
	query, args := `update turns set stale = 0, bytes = ? where id = ? and stale = ? and log in (select id from logs where gone = 0)`, []any{bytes, t.id, t.stale}
	if now.count == 0 {
		query, args = `delete from turns where id = ? and stale = ?`, []any{t.id, t.stale}
	}
	same, err := changed(tx.ExecContext(ctx, query, args...))
	if err == nil && !same {
		err = errChangedMeanwhile
	}
	return err
}

// dropItems takes up to itemsGone items out that query names by owner, and reports whether there were any.
func dropItems(ctx context.Context, tx *sqlitestore.Tx, query string, owner int64) (some bool, err error) {
	ids, err := sqlitestore.All(ctx, tx, func(r *sql.Rows) (id int64, err error) {
		err = r.Scan(&id)
		return id, err
	}, query, owner, itemsGone)
	if err != nil || len(ids) == 0 {
		return false, err
	}
	set, err := json.Marshal(ids)
	if err != nil {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `delete from found where rowid in (select value from json_each(?))`, string(set)); err != nil {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `delete from items where id in (select value from json_each(?))`, string(set))
	return true, err
}

// TurnName is a turn of a chat, or of its sub-agent with that session.
type TurnName struct{ Chat, Session, Turn string }

// Hit is a turn with the number of its items in which the index found everything.
type Hit struct {
	TurnName
	Items int
}

// Found is one look into the index: all of it is of one moment.
type Found struct {
	Hits []Hit
	// Stale are the turns the index does not hold as they are. They are not among Hits.
	Stale []TurnName
	// Bytes is how much text the index holds of each chat.
	Bytes map[string]int64
	// Cards names, by the session of a sub-agent, the turn with the card that opens its log.
	Cards map[string]TurnName
	// Rewound are the chats in which a rewind hides turns, maybe some of Hits.
	Rewound map[string]bool
}

func scanTurnName(r *sql.Rows) (t TurnName, err error) {
	err = r.Scan(&t.Chat, &t.Session, &t.Turn)
	return t, err
}

// Search asks the index for match, an expression of FTS5, among the items of view.
func (d *DB) Search(ctx context.Context, match string, view View) (f Found, err error) {
	err = d.read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) (readErr error) {
		if f.Hits, readErr = search(ctx, tx, match, view); readErr != nil {
			return readErr
		}
		return f.around(ctx, tx)
	})
	return f, err
}

// around reads all but the hits.
func (f *Found) around(ctx context.Context, tx *sqlitestore.Tx) (err error) {
	if f.Stale, err = sqlitestore.All(ctx, tx, scanTurnName, `
select l.owner, l.session, t.turn from turns t indexed by turns_stale join logs l on l.id = t.log
where t.stale > 0 and l.gone = 0 order by t.id`); err != nil {
		return err
	}
	type size struct {
		chat  string
		bytes int64
	}
	sizes, err := sqlitestore.All(ctx, tx, func(r *sql.Rows) (s size, err error) {
		err = r.Scan(&s.chat, &s.bytes)
		return s, err
	}, `select l.owner, sum(t.bytes) from turns t join logs l on l.id = t.log where t.stale = 0 and l.gone = 0 group by l.owner`)
	if err != nil {
		return err
	}
	f.Bytes = make(map[string]int64, len(sizes))
	for _, s := range sizes {
		f.Bytes[s.chat] = s.bytes
	}
	cards, err := sqlitestore.All(ctx, tx, scanTurnName, `
select l.owner, i.child, t.turn from items i indexed by items_child join turns t on t.id = i.turn join logs l on l.id = t.log
where i.child is not null and t.stale = 0 and l.gone = 0 order by i.id desc`)
	if err != nil {
		return err
	}
	f.Cards = make(map[string]TurnName, len(cards))
	for _, c := range cards { // the first card wins
		f.Cards[c.Session] = TurnName{Chat: c.Chat, Turn: c.Turn}
	}
	rewound, err := sqlitestore.All(ctx, tx, func(r *sql.Rows) (chat string, err error) {
		err = r.Scan(&chat)
		return chat, err
	}, `
select distinct l.owner from entries e indexed by entries_facts join logs l on l.id = e.log
where e.kind in ('turn_close', 'turn_wake', 'run_named', 'turn_revert') and e.kind = 'turn_revert' and l.gone = 0`)
	f.Rewound = make(map[string]bool, len(rewound))
	for _, chat := range rewound {
		f.Rewound[chat] = true
	}
	return err
}

// SearchMore is Search for the hits alone.
func (d *DB) SearchMore(ctx context.Context, match string, view View) (hits []Hit, err error) {
	err = d.read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		hits, err = search(ctx, tx, match, view)
		return err
	})
	return hits, err
}

func search(ctx context.Context, tx *sqlitestore.Tx, match string, view View) ([]Hit, error) {
	return sqlitestore.All(ctx, tx, func(r *sql.Rows) (h Hit, err error) {
		err = r.Scan(&h.Chat, &h.Session, &h.Turn, &h.Items)
		return h, err
	}, `
select l.owner, l.session, t.turn, count(*)
from found f join items i on i.id = f.rowid join turns t on t.id = i.turn join logs l on l.id = t.log
where found match ? and t.stale = 0 and l.gone = 0 and i.view in (0, ?)
group by t.id order by t.id`, match, view)
}

// Turns answers the lines of some turns of a log, with every wake and every name of a workflow in it, in its order.
func (l *Log) Turns(ctx context.Context, turns []string) (rows []Row, err error) {
	set, err := json.Marshal(turns)
	if err != nil {
		return nil, err
	}
	err = l.db.read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		log, _, findErr := l.find(ctx, tx)
		if findErr != nil || log == 0 {
			return findErr
		}
		rows, err = sqlitestore.All(ctx, tx, scanRow, `
select id, turn, line from entries indexed by entries_turn where log = ?1 and turn in (select value from json_each(?2))
union all
select id, turn, line from entries indexed by entries_facts
where kind in ('turn_close', 'turn_wake', 'run_named', 'turn_revert') and kind in ('turn_wake', 'run_named') and log = ?1
  and turn not in (select value from json_each(?2))
order by id`, log, string(set))
		return err
	})
	return rows, err
}
