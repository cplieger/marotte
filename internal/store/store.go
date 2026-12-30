// Package store holds chats.db: the heads of the chats and every log, a chat's, a sub-agent's and a workflow's. It owns
// the SQL and knows nothing of what an entry means (internal/chat does).
//
// When a call that saves returns nil, the save is on the disk, and when it returns an error, nothing was saved. Only
// with sqlitestore.ErrUnknown nobody knows, and then the file could not be opened again to look.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/storecmd"
)

// DirName is the folder of the live files in the config folder, and ChatsFileName the one of the chats in it.
const (
	DirName       = "sqlite-live"
	ChatsFileName = chatsFile + ".db"
)

const (
	chatsFile = "chats"
	// madeFile, in the config folder, says that a store was made: without its files the chats are gone and not new.
	madeFile = "chats-made"
)

var (
	// ErrUnavailable means the file did not open, so nothing is known of any chat. Why stands in its text alone: an
	// error of the disk behind it could be taken for a chat that is not there.
	ErrUnavailable = errors.New("store: the chats cannot be opened")
	// ErrNoChat means the chat a line or a sub-agent belongs to is not there.
	ErrNoChat = errors.New("store: there is no such chat")
	errGone   = fmt.Errorf("the chats are missing: bring a backup back with the command store, put the files back, or delete the file %s to begin without them", madeFile)
)

// DB is chats.db, open or not. The zero value is not usable; Open makes one.
type DB struct {
	cfg sqlitestore.Config
	set *sqlitestore.Set
	// chats is nil while the file is not open, and why then says why.
	chats *sqlitestore.DB
	why   error
	// word is the one the last save had when the file was opened again (reopen).
	word string
	// wake asks the sweep for a pass, changed says that lines were saved (Changed).
	wake, changed chan struct{}
	// mu is held shared by every call and alone by a reopening.
	mu sync.RWMutex
}

// Open opens the live folder in configDir, making it at a first start. A file that does not open is no error here: every
// call answers ErrUnavailable with the reason, and the app runs on without its chats. The error is a folder another
// process holds.
func Open(ctx context.Context, configDir, version string) (*DB, error) {
	d := &DB{
		cfg:  storeConfig(configDir, version),
		wake: make(chan struct{}, 1), changed: make(chan struct{}, 1),
	}
	err := d.open(ctx)
	if errors.Is(err, sqlitestore.ErrLocked) {
		return nil, err
	}
	if d.why != nil {
		slog.Error("the chats cannot be opened, so marotte runs without them", "error", d.why, "hint", storecmd.Explain(appName, err))
	}
	return d, nil
}

func storeConfig(configDir, version string) sqlitestore.Config {
	return sqlitestore.Config{
		Dir: filepath.Join(configDir, DirName), Version: version,
		Files: []sqlitestore.File{{Name: chatsFile, Parts: []sqlitestore.Part{chatsPart}}},
	}
}

// open fills set and chats, or why, and answers the error itself. The caller holds mu alone, or nobody else has d yet.
func (d *DB) open(ctx context.Context) error {
	set, err := sqlitestore.Open(ctx, d.cfg)
	if errors.Is(err, sqlitestore.ErrMissing) && !errors.Is(err, sqlitestore.ErrLogAlone) {
		if set, err = nil, errGone; !d.made() {
			set, err = sqlitestore.Create(ctx, d.cfg)
		}
	}
	var chats *sqlitestore.DB
	if err == nil {
		chats, err = set.DB(chatsFile)
	}
	if err == nil && !d.made() {
		_, err = filesafe.WriteFile(ctx, d.madePath(), []byte(time.Now().UTC().Format(time.RFC3339Nano)+"\n"), filesafe.WithMode(0o600))
	}
	d.set, d.chats, d.why = set, chats, nil
	if err != nil {
		d.why = fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return err
}

func (d *DB) madePath() string { return filepath.Join(filepath.Dir(d.cfg.Dir), madeFile) }

// made reports that a store was made here before; doubt counts as made.
func (d *DB) made() bool {
	_, err := os.Lstat(d.madePath())
	return !errors.Is(err, fs.ErrNotExist)
}

// MadeAt is when this store was made. What Kiro kept before that may belong to chats it never held.
func (d *DB) MadeAt() (time.Time, error) {
	text, err := os.ReadFile(d.madePath())
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339Nano, strings.TrimSpace(string(text)))
}

// Err is nil while the chats can be read and saved, else why not (ErrUnavailable).
func (d *DB) Err() error {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.why
}

// Close ends every call and closes the file.
func (d *DB) Close(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.set == nil {
		return nil
	}
	err := d.set.Close(ctx)
	if err == nil {
		d.set, d.chats, d.why = nil, nil, fmt.Errorf("%w: %v", ErrUnavailable, sqlitestore.ErrClosed)
	}
	return err
}

func (d *DB) read(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.why != nil {
		return d.why
	}
	return d.chats.Read(ctx, fn)
}

// Change is one save while it is being made: what its methods do lands together or not at all.
type Change struct {
	tx      *sqlitestore.Tx
	dropped bool
}

// Save makes one save out of what fn does with c. fn can run twice: see save.
func (d *DB) Save(ctx context.Context, fn func(ctx context.Context, c *Change) error) error {
	dropped := false
	err := d.save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		c := &Change{tx: tx}
		err := fn(ctx, c)
		dropped = c.dropped
		return err
	})
	if err == nil && dropped {
		d.wakeSweep()
	}
	return err
}

// save runs fn in one save, with a word of its own beside it. When nobody knows how the save ended, the file is opened
// again, and the word of the last save in it tells. A save the disk does not hold then, or one that only waited behind
// the lost one and never ran, runs once more.
func (d *DB) save(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error {
	word := rand.Text()
	for range 2 {
		used, err := d.saveOnce(ctx, word, fn)
		if !errors.Is(err, sqlitestore.ErrUnknown) {
			return err
		}
		last, err := d.reopen(ctx, used)
		if err != nil || last == word {
			return err
		}
	}
	return errNotSaved
}

// saveOnce answers the file it used, for reopen.
func (d *DB) saveOnce(ctx context.Context, word string, fn func(context.Context, *sqlitestore.Tx) error) (used *sqlitestore.DB, err error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.why != nil {
		return nil, d.why
	}
	return d.chats, d.chats.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		if err := fn(ctx, tx); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `
insert into last_save(one, word) values(1, ?) on conflict(one) do update set word = excluded.word`, word)
		return err
	})
}

// errNotSaved is a save whose end was unknown twice, and that the file did not hold either time.
var errNotSaved = errors.New("store: the save did not reach the disk")

// verdict is how long finding out about a lost save may take, for a caller that has given up too.
const verdict = 30 * time.Second

// reopen opens the file anew after used lost track of a save, and answers the word of the last save in it: only the save
// that was under way can have written it. Ending the process would end every agent at work. Every other call waits
// meanwhile. A file that cannot tell stays shut until a restart: what marotte holds in memory may not be what it holds.
func (d *DB) reopen(ctx context.Context, used *sqlitestore.DB) (word string, err error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), verdict)
	defer cancel()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.chats != used {
		return d.word, d.why
	}
	slog.Error("nobody knows whether the last save of the chats arrived: opening them again to look")
	if err = d.set.Close(ctx); err != nil {
		slog.Error("the chats could not be closed", "error", err)
	}
	if err = d.open(ctx); err == nil {
		if d.word, err = lastWord(ctx, d.chats); err != nil {
			d.why = fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
	}
	if err != nil {
		slog.Error("the chats cannot be opened again, so marotte runs without them until a restart", "error", err,
			"hint", storecmd.Explain(appName, err))
	}
	return d.word, d.why
}

func lastWord(ctx context.Context, chats *sqlitestore.DB) (word string, err error) {
	err = chats.Read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		word, _, err = sqlitestore.One(ctx, tx, func(r *sql.Rows) (w string, err error) {
			err = r.Scan(&w)
			return w, err
		}, `select word from last_save`)
		return err
	})
	return word, err
}

// one reads a number.
func one(ctx context.Context, tx *sqlitestore.Tx, query string, args ...any) (n int64, found bool, err error) {
	return sqlitestore.One(ctx, tx, func(r *sql.Rows) (n int64, err error) {
		err = r.Scan(&n)
		return n, err
	}, query, args...)
}
