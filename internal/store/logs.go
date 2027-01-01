package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"

	"github.com/cplieger/go/sqlitestore"
)

// ErrRewritten means the log was replaced since a Range was taken, so its rows are other ones now.
var ErrRewritten = errors.New("store: the log was rewritten meanwhile")

// LogKind is whose log it is.
type LogKind string

// The kinds of a log.
const (
	ChatLog  LogKind = "chat"
	ChildLog LogKind = "child"
	RunLog   LogKind = "run"
)

// LogKey names a log: a chat's by the chat, a sub-agent's by its chat and its session, a workflow's by its id.
type LogKey struct {
	Kind    LogKind
	Owner   string
	Session string
}

// Line is one entry to save.
type Line struct {
	Turn  string
	Kind  string
	Entry string
	JSON  []byte
	Seq   uint64
}

// Row is one saved entry. IDs rise in the order of the log and are never given twice.
type Row struct {
	Turn string
	JSON []byte
	ID   int64
}

func scanRow(r *sql.Rows) (row Row, err error) {
	err = r.Scan(&row.ID, &row.Turn, &row.JSON)
	return row, err
}

// Log is one log. It is a name and no picture: a log nothing was saved to has no row yet.
type Log struct {
	db  *DB
	key LogKey
}

// Name is the log for a message.
func (l *Log) Name() string {
	name := string(l.key.Kind) + " " + l.key.Owner
	if l.key.Session != "" {
		name += "/" + l.key.Session
	}
	return name
}

// Log names a log.
func (d *DB) Log(key LogKey) *Log { return &Log{db: d, key: key} }

// find answers the log's number, 0 for a log that has no row, and how often it was rewritten.
func (l *Log) find(ctx context.Context, tx *sqlitestore.Tx) (id, rewrite int64, err error) {
	type found struct{ id, rewrite int64 }
	f, _, err := sqlitestore.One(ctx, tx, func(r *sql.Rows) (f found, err error) {
		err = r.Scan(&f.id, &f.rewrite)
		return f, err
	}, `select id, rewrite from logs where kind = ? and owner = ? and session = ? and gone = 0`, l.key.Kind, l.key.Owner, l.key.Session)
	return f.id, f.rewrite, err
}

// findOrMake answers the log's number, making the row for one that has none; a chat's and a sub-agent's only while the
// chat is there, ErrNoChat otherwise.
func (l *Log) findOrMake(ctx context.Context, tx *sqlitestore.Tx) (id int64, err error) {
	id, _, err = l.find(ctx, tx)
	if err != nil || id != 0 {
		return id, err
	}
	if l.key.Kind != RunLog {
		noChat, lookErr := none(ctx, tx, `select 1 from chats where id = ?`, l.key.Owner)
		if lookErr != nil {
			return 0, lookErr
		}
		if noChat {
			return 0, ErrNoChat
		}
	}
	res, err := tx.ExecContext(ctx, `insert into logs(kind, owner, session) values(?, ?, ?)`, l.key.Kind, l.key.Owner, l.key.Session)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// Scan calls each with every row in the order of the log and answers how often the log was rewritten. The rows of one
// call are one state of the log.
func (l *Log) Scan(ctx context.Context, each func(Row) error) (rewrite int64, err error) {
	err = l.db.read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		var id int64
		if id, rewrite, err = l.find(ctx, tx); err != nil || id == 0 {
			return err
		}
		return sqlitestore.Each(ctx, tx, func(r *sql.Rows) error {
			row, rowErr := scanRow(r)
			if rowErr != nil {
				return rowErr
			}
			return each(row)
		}, `select id, turn, line from entries where log = ? order by id`, id)
	})
	return rewrite, err
}

// Append saves one line at the end and answers its number.
func (l *Log) Append(ctx context.Context, line *Line) (id int64, err error) {
	err = l.db.save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		log, findErr := l.findOrMake(ctx, tx)
		if findErr != nil {
			return findErr
		}
		if id, err = insert(ctx, tx, log, line); err != nil {
			return err
		}
		if err = l.markStale(ctx, tx, log, []string{line.Turn}); err == nil && line.Kind == kindRunNamed {
			err = markWakes(ctx, tx, log, line.JSON)
		}
		return err
	})
	if err == nil {
		l.db.wakeIndex()
	}
	return id, err
}

func insert(ctx context.Context, tx *sqlitestore.Tx, log int64, line *Line) (int64, error) {
	res, err := tx.ExecContext(ctx, `insert into entries(log, turn, seq, kind, entry, line) values(?, ?, ?, ?, ?, ?)`,
		log, line.Turn, int64(line.Seq), line.Kind, line.Entry, string(line.JSON)) //nolint:gosec // a turn's seq is a count of its rows
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// insertMany is insert for lines in one statement: SQLite reads a statement anew each time, which takes longer than what
// it does for one row.
func insertMany(ctx context.Context, tx *sqlitestore.Tx, log int64, lines []Line) error {
	args := make([]any, 0, 6*len(lines))
	for i := range lines {
		l := &lines[i]
		args = append(args, log, l.Turn, int64(l.Seq), l.Kind, l.Entry, string(l.JSON)) //nolint:gosec // as in insert
	}
	_, err := tx.ExecContext(ctx, `insert into entries(log, turn, seq, kind, entry, line) values (?, ?, ?, ?, ?, ?)`+
		strings.Repeat(`, (?, ?, ?, ?, ?, ?)`, len(lines)-1), args...)
	return err
}

// Replace deletes every row of turns and saves lines at the end, all of it or nothing. The rows of the other turns stay
// where they are, a late one behind a later turn's too.
func (l *Log) Replace(ctx context.Context, turns []string, lines []Line) error {
	gone, err := json.Marshal(turns)
	if err != nil {
		return err
	}
	err = l.db.save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		log, findErr := l.findOrMake(ctx, tx)
		if findErr != nil {
			return findErr
		}
		// Before the lines that say it are gone.
		if markErr := l.markReplaced(ctx, tx, log, turns, lines); markErr != nil {
			return markErr
		}
		if _, err = tx.ExecContext(ctx,
			`delete from entries where log = ? and turn in (select value from json_each(?))`, log, string(gone)); err != nil {
			return err
		}
		for some := range slices.Chunk(lines, 200) {
			if saveErr := insertMany(ctx, tx, log, some); saveErr != nil {
				return saveErr
			}
		}
		_, err = tx.ExecContext(ctx, `update logs set rewrite = rewrite + 1 where id = ?`, log)
		return err
	})
	if err == nil {
		l.db.wakeIndex()
	}
	return err
}

// Range is a read of whole turns, taken at one moment and made later: Read answers the rows as they were then.
type Range struct {
	Turns []string
	// FromSeq leaves the rows of the turns below it out.
	FromSeq uint64
	// UpTo is the newest row at that moment.
	UpTo int64
	// Rewrite is how often the log had been rewritten.
	Rewrite int64
}

// Read answers the rows of a range in the order of the log, ErrRewritten once the log is another one.
func (l *Log) Read(ctx context.Context, g *Range) ([]Row, error) {
	return l.query(ctx, g, `
select id, turn, line from entries indexed by entries_turn
where log = ? and turn in (select value from json_each(?)) and seq >= ? and id <= ? order by id`)
}

// Below answers the rows of a kind among entries that the range leaves out for lying below FromSeq, in the order of
// the log.
func (l *Log) Below(ctx context.Context, g *Range, kind string, entries []string) ([]Row, error) {
	if len(entries) == 0 || g.FromSeq == 0 {
		return nil, nil
	}
	names, err := json.Marshal(entries)
	if err != nil {
		return nil, err
	}
	return l.query(ctx, g, `
select id, turn, line from entries indexed by entries_turn
where log = ? and turn in (select value from json_each(?)) and seq < ? and id <= ? and kind = ?
  and entry in (select value from json_each(?)) order by id`, kind, string(names))
}

func (l *Log) query(ctx context.Context, g *Range, query string, args ...any) (rows []Row, err error) {
	turns, err := json.Marshal(g.Turns)
	if err != nil {
		return nil, err
	}
	err = l.db.read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		log, rewrite, findErr := l.find(ctx, tx)
		if findErr != nil {
			return findErr
		}
		if log == 0 || rewrite != g.Rewrite {
			return ErrRewritten
		}
		rows, err = sqlitestore.All(ctx, tx, scanRow, query,
			append([]any{log, string(turns), int64(min(g.FromSeq, math.MaxInt64)), g.UpTo}, args...)...) //nolint:gosec // as in insert
		return err
	})
	return rows, err
}

// HasChat reports whether there is such a chat.
func (d *DB) HasChat(ctx context.Context, id string) (there bool, err error) {
	err = d.read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, there, err = one(ctx, tx, `select 1 from chats where id = ?`, id)
		return err
	})
	return there, err
}

// Child is a sub-agent's record.
type Child struct {
	Session string
	Record  []byte
}

// PutChild saves a sub-agent's record, making its log, ErrNoChat when the chat is not there. cards are the turns of the
// chat with a card that the record names now or named before: what they open is another thing then.
func (d *DB) PutChild(ctx context.Context, chat, session string, record []byte, cards ...string) error {
	set, err := json.Marshal(cards)
	if err != nil {
		return err
	}
	l := d.Log(LogKey{Kind: ChildLog, Owner: chat, Session: session})
	return d.save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		log, err := l.findOrMake(ctx, tx)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `update logs set record = ? where id = ?`, string(record), log); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `
update turns set stale = stale + 1
where turn in (select value from json_each(?)) and log in (select id from logs where kind = 'chat' and owner = ? and gone = 0)`, string(set), chat)
		return err
	})
}

// Child answers a sub-agent's record, found false when there is none.
func (d *DB) Child(ctx context.Context, chat, session string) (record []byte, found bool, err error) {
	err = d.read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		record, found, err = sqlitestore.One(ctx, tx, func(r *sql.Rows) (record []byte, err error) {
			err = r.Scan(&record)
			return record, err
		}, `select record from logs where kind = 'child' and owner = ? and session = ? and gone = 0 and record is not null`, chat, session)
		return err
	})
	return record, found, err
}

// Children answers the records of a chat's sub-agents, in the order they were made.
func (d *DB) Children(ctx context.Context, chat string) (children []Child, err error) {
	err = d.read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		children, err = sqlitestore.All(ctx, tx, func(r *sql.Rows) (c Child, err error) {
			err = r.Scan(&c.Session, &c.Record)
			return c, err
		}, `select session, record from logs where kind = 'child' and owner = ? and gone = 0 and record is not null order by id`, chat)
		return err
	})
	return children, err
}

// ChildOwner answers the chat of a sub-agent's session, found false when there is none.
func (d *DB) ChildOwner(ctx context.Context, session string) (chat string, found bool, err error) {
	err = d.read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		chat, found, err = sqlitestore.One(ctx, tx, func(r *sql.Rows) (chat string, err error) {
			err = r.Scan(&chat)
			return chat, err
		}, `select owner from logs where kind = 'child' and session = ? and gone = 0 and record is not null limit 1`, session)
		return err
	})
	return chat, found, err
}

// ChildSessions answers the session of every sub-agent of any chat.
func (d *DB) ChildSessions(ctx context.Context) (sessions []string, err error) {
	err = d.read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		sessions, err = sqlitestore.All(ctx, tx, func(r *sql.Rows) (session string, err error) {
			err = r.Scan(&session)
			return session, err
		}, `select session from logs where kind = 'child' and gone = 0 and record is not null`)
		return err
	})
	return sessions, err
}

// RunIDs answers every workflow that has a log, with when its last entry was saved in Unix milliseconds.
func (d *DB) RunIDs(ctx context.Context) (lastTs map[string]int64, err error) {
	lastTs = map[string]int64{}
	err = d.read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		return sqlitestore.Each(ctx, tx, func(r *sql.Rows) error {
			var id string
			var ts int64
			scanErr := r.Scan(&id, &ts)
			lastTs[id] = ts
			return scanErr
		}, `
select owner, coalesce((select json_extract(line, '$.ts') from entries where log = logs.id order by id desc limit 1), 0)
from logs where kind = 'run' and gone = 0`)
	})
	return lastTs, err
}

// DropRun deletes a workflow's log, found false when there was none. Its rows go afterwards (Run).
func (d *DB) DropRun(ctx context.Context, id string) (found bool, err error) {
	err = d.save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		found, err = changed(tx.ExecContext(ctx, `update logs set gone = 1 where kind = 'run' and owner = ? and gone = 0`, id))
		return err
	})
	if err != nil {
		return false, err
	}
	d.wakeSweep()
	return found, nil
}

// Exists reports whether anything was saved to the log.
func (l *Log) Exists(ctx context.Context) (there bool, err error) {
	err = l.db.read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		id, _, findErr := l.find(ctx, tx)
		there = id != 0
		return findErr
	})
	return there, err
}
