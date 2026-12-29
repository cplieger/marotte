package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/cplieger/go/sqlitestore"
)

const (
	// itemsBytes is how much text one save adds to the index, so no other save waits long behind it.
	itemsBytes = 64 << 10
	// itemsGone is how many items one save takes out.
	itemsGone = 500
	// closeLetters is how many letters may lie between phrases that are close together.
	closeLetters = 10
)

// kindRunNamed is the entry that gives a workflow its name. entries_facts holds it with the three other kinds that say how
// a turn stands or is read by other turns.
const kindRunNamed = "run_named"

// Item is one thing a turn can draw. Bytes is how much text it draws.
type Item struct {
	Text  string
	Bytes int
	View  View
}

// View is when an item is drawn.
type View int

// The views beside 0, always: quiet hooks can be hidden by a setting, and then the text around one can be one item.
const (
	HooksShown  View = -1
	HooksHidden View = 1
)

// StaleTurn is a turn whose lines the index does not hold as they are.
type StaleTurn struct {
	Turn string
	// Rows are its lines, with those of other turns that give the workflows of its log their names when it has a wake.
	Rows []Row
	// Cards names, by the call it is of, the sessions of the sub-agents whose records name its card. Two can name one:
	// kiro-cli gives the calls of a turn that it repeats their ids again.
	Cards map[string][]string

	id, log, stale int64
	first          int64 // the number of its first item in the index
	bytes          int
}

// markStale notes that lines of turns were saved or deleted. It counts up, so whoever indexes a turn sees that it has
// changed since it was read.
func (l *Log) markStale(ctx context.Context, tx *sqlitestore.Tx, log int64, turns []string) error {
	if l.key.Kind == RunLog {
		return nil
	}
	set, err := json.Marshal(turns)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
insert into turns(log, turn) select ?, value from json_each(?) where true
on conflict(log, turn) do update set stale = stale + 1`, log, string(set))
	return err
}

// markWakes makes the turns stale whose wake can name a workflow otherwise now: the one that line names, or with no line
// any.
func markWakes(ctx context.Context, tx *sqlitestore.Tx, log int64, line []byte) error {
	_, err := tx.ExecContext(ctx, `
update turns set stale = stale + 1 where log = ?1 and turn in (
  select turn from entries indexed by entries_facts
  where kind in ('turn_close', 'turn_wake', 'run_named', 'turn_revert') and kind = 'turn_wake' and log = ?1
    and (?2 = '' or instr(line, json_extract(?2, '$.payload.run')) > 0))`, log, string(line))
	return err
}

// markReplaced is markStale for a rewrite of turns to lines, and markWakes for all wakes when a name of a workflow is
// among what goes or comes.
func (l *Log) markReplaced(ctx context.Context, tx *sqlitestore.Tx, log int64, turns []string, lines []Line) error {
	touched, named := slices.Clone(turns), false
	for i := range lines {
		touched = append(touched, lines[i].Turn)
		named = named || lines[i].Kind == kindRunNamed
	}
	slices.Sort(touched)
	touched = slices.Compact(touched)
	if err := l.markStale(ctx, tx, log, touched); err != nil {
		return err
	}
	if !named {
		set, err := json.Marshal(turns)
		if err != nil {
			return err
		}
		if _, named, err = one(ctx, tx, `
select 1 from entries indexed by entries_facts
where kind in ('turn_close', 'turn_wake', 'run_named', 'turn_revert') and kind = 'run_named' and log = ?
  and turn in (select value from json_each(?)) limit 1`, log, string(set)); err != nil || !named {
			return err
		}
	}
	return markWakes(ctx, tx, log, nil)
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
	t.Cards = make(map[string][]string, len(cards))
	for _, c := range cards {
		t.Cards[c[0]] = append(t.Cards[c[0]], c[1])
	}
	_, wakes, err := one(ctx, tx, `
select 1 from entries indexed by entries_facts
where kind in ('turn_close', 'turn_wake', 'run_named', 'turn_revert') and kind = 'turn_wake' and log = ? and turn = ? limit 1`, t.log, t.Turn)
	if err != nil || !wakes {
		return err
	}
	named, err := sqlitestore.All(ctx, tx, scanRow, `
select id, turn, line from entries indexed by entries_facts
where kind in ('turn_close', 'turn_wake', 'run_named', 'turn_revert') and kind = 'run_named' and log = ? and turn <> ? order by id`, t.log, t.Turn)
	t.Rows = append(t.Rows, named...)
	slices.SortFunc(t.Rows, func(a, b Row) int { return cmp.Compare(a.ID, b.ID) })
	return err
}

// errChangedMeanwhile ends the save of a turn that is another one by now.
var errChangedMeanwhile = errors.New("store: the turn has changed since it was read")

// Index puts what t can draw into the index, a part in each save, with the sessions of the sub-agents whose logs its cards
// open. Until the last save the turn stays stale, and nobody finds its items. It stays so when the turn has changed since
// it was read.
func (d *DB) Index(ctx context.Context, t *StaleTurn, items []Item, children []string) error {
	// A view is one range of the numbers (indexedTurn.in).
	slices.SortStableFunc(items, func(a, b Item) int { return cmp.Compare(a.View, b.View) })
	for i := range items {
		if items[i].View != HooksHidden { // its text stands in items of the other view too
			t.bytes += items[i].Bytes
		}
	}
	for done := -1; done < len(items); {
		from := done // the save can run twice
		err := d.Save(ctx, func(ctx context.Context, c *Change) (err error) {
			done, err = t.put(ctx, c.tx, items, children, from)
			return err
		})
		if errors.Is(err, errChangedMeanwhile) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// put saves the items from number done on, as many as one save takes, and answers how many are in now. -1 is before the
// first: then it takes out what an earlier version of the turn left, as much as one save takes, and with the last of that
// gives the turn its numbers.
func (t *StaleTurn) put(ctx context.Context, tx *sqlitestore.Tx, items []Item, children []string, done int) (int, error) {
	_, same, err := one(ctx, tx, `select 1 from turns t join logs l on l.id = t.log where t.id = ? and t.stale = ? and l.gone = 0`, t.id, t.stale)
	if err != nil {
		return done, err
	}
	if !same {
		return done, errChangedMeanwhile
	}
	if done < 0 {
		if dropped, dropErr := dropItems(ctx, tx, t.id, itemsGone); dropErr != nil || dropped > 0 {
			return done, dropErr
		}
		if reserveErr := t.reserve(ctx, tx, items, children); reserveErr != nil {
			return done, reserveErr
		}
		done = 0
	}
	for size := 0; done < len(items) && size < itemsBytes; done++ {
		if _, err = tx.ExecContext(ctx, `insert into found(rowid, text) values(?, ?)`, t.first+int64(done), items[done].Text); err != nil {
			return done, err
		}
		size += len(items[done].Text)
	}
	if done == len(items) {
		err = t.finish(ctx, tx)
	}
	return done, err
}

// reserve gives the turn the numbers of its items and notes the sub-agents they open.
func (t *StaleTurn) reserve(ctx context.Context, tx *sqlitestore.Tx, items []Item, children []string) (err error) {
	count := map[View]int{}
	for i := range items {
		count[items[i].View]++
	}
	for _, child := range children {
		if _, err = tx.ExecContext(ctx, `insert into cards(turn, child) values(?, ?)`, t.id, child); err != nil {
			return err
		}
	}
	last, _, err := one(ctx, tx, `select first + shown + items + hidden from turns order by first desc limit 1`)
	if err != nil {
		return err
	}
	// One number stays free, so a turn with no items has a first of its own too and the last range is known by it.
	t.first = last + 1
	_, err = tx.ExecContext(ctx, `update turns set first = ?, shown = ?, items = ?, hidden = ? where id = ?`,
		t.first, count[HooksShown], count[0], count[HooksHidden], t.id)
	return err
}

// finish makes t's items count. A turn that a rewrite left without lines goes.
func (t *StaleTurn) finish(ctx context.Context, tx *sqlitestore.Tx) error {
	if len(t.Rows) == 0 {
		_, err := tx.ExecContext(ctx, `delete from turns where id = ?`, t.id)
		return err
	}
	_, err := tx.ExecContext(ctx, `
update turns set stale = 0, bytes = ?, at = (
  select e.id from entries e indexed by entries_turn where e.log = turns.log and e.turn = turns.turn order by e.seq limit 1)
where id = ?`, t.bytes, t.id)
	return err
}

// dropItems takes up to most items of a turn out and answers how many. When none is left it takes its cards.
func dropItems(ctx context.Context, tx *sqlitestore.Tx, turn int64, most int) (int, error) {
	res, err := tx.ExecContext(ctx, `
delete from found where rowid in (
  select f.rowid from found f, (select first, first + shown + items + hidden as last from turns where id = ?) t
  where f.rowid >= t.first and f.rowid < t.last limit ?)`, turn, most)
	if err != nil {
		return 0, err
	}
	if n, countErr := res.RowsAffected(); countErr != nil || n > 0 {
		return int(n), countErr
	}
	_, err = tx.ExecContext(ctx, `delete from cards where turn = ?`, turn)
	return 0, err
}

// dropTurns takes some turns of a log out of the index, and reports whether there were any.
func dropTurns(ctx context.Context, tx *sqlitestore.Tx, log int64) (some bool, err error) {
	for left := itemsGone; left > 0; left-- {
		turn, found, err := one(ctx, tx, `select id from turns where log = ? limit 1`, log)
		if err != nil || !found {
			return some, err
		}
		some = true
		dropped, err := dropItems(ctx, tx, turn, left)
		if err != nil {
			return false, err
		}
		if dropped > 0 {
			left -= dropped
			continue
		}
		if _, err = tx.ExecContext(ctx, `delete from turns where id = ?`, turn); err != nil {
			return false, err
		}
	}
	return some, nil
}

// Hit is a turn of a chat, or of its sub-agent with that session, with the number of its items in which the index found
// everything. Card is the turn of the chat with the card that opens the sub-agent's log, "" when the index knows none.
type Hit struct {
	Session, Turn, Card string
	Items               int

	at  int64
	far int // 0 when an item has the phrases close together, else 1
}

// ChatFound is what one look into the index says about a chat. A turn that a rewind hides is in none of its lists.
type ChatFound struct {
	// Hits are the turns with an item that holds every phrase, first those that have them close together, else in the
	// order of the lines. Apart are those with an item for each.
	Hits, Apart []Hit
	// Stale are the turns the index does not hold as they are, with those of a sub-agent whose card it does not know or
	// a rewind hides: only one of the others can have a card that shows.
	Stale []Hit
	// Hidden are the turns of the chat that a rewind hides.
	Hidden []string
	// Bytes is how much text the index holds of the chat.
	Bytes int64
}

// indexedTurn is a turn as the index has it.
type indexedTurn struct {
	name                               string
	log, at, stale                     int64
	bytes, first, shown, items, hidden int64
}

// in is those of ids that are items of the turn in a view.
func (t *indexedTurn) in(ids []int64, view View) []int64 {
	from, to := t.first, t.first+t.shown+t.items
	if view == HooksHidden {
		from, to = t.first+t.shown, to+t.hidden
	}
	i, _ := slices.BinarySearch(ids, from)
	j, _ := slices.BinarySearch(ids[i:], to)
	return ids[i : i+j]
}

// childName is a sub-agent of a chat.
type childName struct{ chat, session string }

// searchRead is what a search reads: all of it is of one moment.
type searchRead struct {
	logs map[int64]childName
	// cards are the turns with the first card of each sub-agent that no rewind hides. A tangent has the card of its
	// parent's sub-agent, whose log it has not.
	cards   map[childName]string
	rewinds map[int64][]rewind
	turns   []indexedTurn
	// found are the numbers of the items that hold each phrase, close of those with all of them close together.
	found [][]int64
	close []int64
}

// rewind is one: it hides every turn of its log whose first line lies from one number to another, but the one that
// records it.
type rewind struct {
	log, from, to int64
	by            string
}

func (r *searchRead) hides(t *indexedTurn) bool {
	return slices.ContainsFunc(r.rewinds[t.log], func(w rewind) bool { return w.from <= t.at && t.at <= w.to && w.by != t.name })
}

// Search asks the index for phrases, each an expression of FTS5, among the items of view, and answers by chat.
func (d *DB) Search(ctx context.Context, phrases []string, view View) (map[string]*ChatFound, error) {
	r := &searchRead{}
	if err := d.read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error { return r.read(ctx, tx, phrases) }); err != nil {
		return nil, err
	}
	out := map[string]*ChatFound{}
	for i := range r.turns {
		r.place(out, &r.turns[i], view)
	}
	for _, c := range out {
		slices.SortFunc(c.Hits, func(a, b Hit) int { return cmp.Or(cmp.Compare(a.far, b.far), cmp.Compare(a.at, b.at)) })
	}
	return out, nil
}

// place puts a turn into what the index says about its chat.
func (r *searchRead) place(out map[string]*ChatFound, t *indexedTurn, view View) {
	log, ok := r.logs[t.log]
	card, carded := r.cards[log]
	if !ok {
		return
	}
	c := out[log.chat]
	if c == nil {
		c = &ChatFound{}
		out[log.chat] = c
	}
	if r.hides(t) {
		c.Hidden = append(c.Hidden, t.name)
		return
	}
	h := Hit{Session: log.session, Turn: t.name, Card: card, at: t.at}
	if t.stale > 0 {
		c.Stale = append(c.Stale, h)
		return
	}
	items, each := r.count(t, view)
	if each && log.session != "" && !carded {
		c.Stale = append(c.Stale, h)
		return
	}
	c.Bytes += t.bytes
	if !each {
		return
	}
	c.Apart = append(c.Apart, h)
	if items == 0 {
		return
	}
	h.Items = items
	if len(t.in(r.close, view)) == 0 {
		h.far = 1
	}
	c.Hits = append(c.Hits, h)
}

// count answers how many items of a turn hold every phrase, and whether each phrase is in one.
func (r *searchRead) count(t *indexedTurn, view View) (items int, each bool) {
	found := make([][]int64, len(r.found))
	for i := range r.found {
		if found[i] = t.in(r.found[i], view); len(found[i]) == 0 {
			return 0, false
		}
	}
	for _, id := range found[0] {
		if !slices.ContainsFunc(found[1:], func(ids []int64) bool { _, in := slices.BinarySearch(ids, id); return !in }) {
			items++
		}
	}
	return items, true
}

func (r *searchRead) read(ctx context.Context, tx *sqlitestore.Tx, phrases []string) error {
	r.logs = map[int64]childName{}
	err := sqlitestore.Each(ctx, tx, func(rows *sql.Rows) error {
		var id int64
		var log childName
		err := rows.Scan(&id, &log.chat, &log.session)
		r.logs[id] = log
		return err
	}, `select id, owner, session from logs where gone = 0`)
	if err != nil {
		return err
	}
	if r.turns, err = sqlitestore.All(ctx, tx, func(rows *sql.Rows) (t indexedTurn, err error) {
		err = rows.Scan(&t.name, &t.log, &t.stale, &t.bytes, &t.first, &t.shown, &t.items, &t.hidden, &t.at)
		return t, err
	}, `
select turn, log, stale, bytes, first, shown, items, hidden, case stale when 0 then at else coalesce((
  select e.id from entries e indexed by entries_turn where e.log = turns.log and e.turn = turns.turn order by e.seq limit 1), 0) end
from turns`); err != nil {
		return err
	}
	rewinds, err := sqlitestore.All(ctx, tx, func(rows *sql.Rows) (w rewind, err error) {
		err = rows.Scan(&w.log, &w.by, &w.from, &w.to)
		return w, err
	}, `
select f.log, f.turn,
  coalesce((select e.id from entries e indexed by entries_turn where e.log = f.log and e.turn = json_extract(f.line, '$.payload.from') order by e.seq limit 1), 0),
  coalesce((select e.id from entries e indexed by entries_turn where e.log = f.log and e.turn = json_extract(f.line, '$.payload.through') order by e.seq limit 1), 0)
from entries f indexed by entries_facts
where f.kind in ('turn_close', 'turn_wake', 'run_named', 'turn_revert') and f.kind = 'turn_revert'`)
	if err != nil {
		return err
	}
	r.rewinds = map[int64][]rewind{}
	for _, w := range rewinds {
		if w.from > 0 { // one that names a turn the log has not hides nothing
			r.rewinds[w.log] = append(r.rewinds[w.log], w)
		}
	}
	r.cards = map[childName]string{}
	err = sqlitestore.Each(ctx, tx, func(rows *sql.Rows) error {
		var child string
		var t indexedTurn
		scanErr := rows.Scan(&child, &t.name, &t.log, &t.at)
		// A card in a sub-agent's own log opens nothing for the chat.
		if log := r.logs[t.log]; log.session == "" && !r.hides(&t) {
			r.cards[childName{log.chat, child}] = t.name // the first one, which comes last, wins
		}
		return scanErr
	}, `select c.child, t.turn, t.log, t.at from cards c join turns t on t.id = c.turn where t.stale = 0 order by t.at desc`)
	if err != nil {
		return err
	}
	for _, phrase := range phrases {
		ids, matchErr := itemsWith(ctx, tx, phrase)
		if matchErr != nil {
			return matchErr
		}
		r.found = append(r.found, ids)
	}
	if len(phrases) > 1 {
		// Its tokens are three letters from each letter on, so the distance counts letters, those of the phrases between
		// the first and the last included.
		all := strings.Join(phrases, " ")
		r.close, err = itemsWith(ctx, tx, fmt.Sprintf("NEAR(%s, %d)", all, closeLetters+len(all)))
	}
	return err
}

func itemsWith(ctx context.Context, tx *sqlitestore.Tx, match string) ([]int64, error) {
	return sqlitestore.All(ctx, tx, func(rows *sql.Rows) (id int64, err error) {
		err = rows.Scan(&id)
		return id, err
	}, `select rowid from found where found match ? order by rowid`, match)
}

// Turns answers the lines of some turns of a log, with every wake and every name of a workflow in it, in its order, but
// for those in hidden turns.
func (l *Log) Turns(ctx context.Context, turns, hidden []string) (rows []Row, err error) {
	set, err := json.Marshal(turns)
	if err != nil {
		return nil, err
	}
	out, err := json.Marshal(slices.Concat(turns, hidden))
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
  and turn not in (select value from json_each(?3))
order by id`, log, string(set), string(out))
		return err
	})
	return rows, err
}
