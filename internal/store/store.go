// Package store holds chats.db: the heads of the chats and every log, a chat's, a sub-agent's and a workflow's. It owns
// the SQL and knows nothing of what an entry means (internal/chat does). Beside it lies marotte.db with what people set
// up, whose tables and SQL belong to the packages that use them (Setup).
//
// When a call that saves returns nil, the save is on the disk, and when it returns an error, nothing was saved. Only
// with sqlitestore.ErrUnknown nobody knows, and then the file could not be opened again to look.
package store

import (
	"cmp"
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

	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/storecmd"
)

// DirName is the folder of the live files in the config folder.
const DirName = "sqlite-live"

const (
	// ChatsFile is the name of the file with the chats, among those of the store.
	ChatsFile = "chats"
	setupFile = "marotte"
	// madeFile, in the config folder, says when a store was made (MadeAt). Without its files it is a sign that they are gone.
	madeFile = "chats-made"
)

var (
	// ErrUnavailable means the file did not open, so nothing is known of any chat. Why stands in its text alone: an
	// error of the disk behind it could be taken for a chat that is not there.
	ErrUnavailable = errors.New("store: the chats cannot be opened")
	// ErrNoSetup means the same of marotte.db.
	ErrNoSetup = errors.New("store: what was set up cannot be opened")
	// ErrNotLost means that there is nothing to choose: the store is not one in the place of a lost one.
	ErrNotLost = errors.New("marotte has its data")
	// ErrBack means that other files lie in the place of the empty ones marotte began with, so the data can be back.
	ErrBack = errors.New("the data may be back in its place")
	// ErrNoChat means the chat a line or a sub-agent belongs to is not there.
	ErrNoChat = errors.New("store: there is no such chat")
)

// File is one of the files of the store, open or not.
type File struct {
	d *DB
	// db is nil while the file is not open, and why then says why.
	db  *sqlitestore.DB
	why error
	// cause is what the library said of it, and since when it was found shut.
	cause error
	since time.Time
	// word is the one the last save had when the file was opened again (reopen).
	word string
	name string
	// shut is what why wraps, and without what marotte does then.
	shut    error
	without string
}

// DB is the store, open or not. The zero value is not usable; Open makes one.
type DB struct {
	cfg sqlitestore.Config
	set *sqlitestore.Set
	// setup is there when Open got parts for it.
	chats, setup File
	keys         Keys
	// wake asks the sweep for a pass, changed says that lines were saved (Changed).
	wake, changed chan struct{}
	// created says that the first open made the store.
	created bool
	// mu is held shared by every call and alone by a reopening.
	mu sync.RWMutex
}

// Open opens the live folder in configDir, making it at a first start. setup are the owners of the tables in marotte.db.
// A file that does not open is no error here: every call on it answers why, and the app runs on without it. The error is
// a folder that another process holds or that nobody mounted, told as a person needs it.
func Open(ctx context.Context, configDir, version string, setup ...sqlitestore.Part) (*DB, error) {
	d := &DB{
		cfg:  storeConfig(configDir, version, setup),
		wake: make(chan struct{}, 1), changed: make(chan struct{}, 1),
	}
	d.chats = File{d: d, name: ChatsFile, shut: ErrUnavailable, without: "the chats cannot be opened, so marotte runs without them until a restart"}
	d.setup = File{d: d, name: setupFile, shut: ErrNoSetup, why: ErrNoSetup, without: "what was set up cannot be opened, so marotte runs without it until a restart: the settings are the standard ones and cannot be saved, the agent engine waits, also with an API key, no sign-in to Kiro, to a tool server or to a git site, no notifications, no approval of a spec, and nothing is deleted by age"}
	d.keys.d, d.keys.path, d.keys.parts = d, filepath.Join(configDir, keyPath), setup
	if err := d.open(ctx, true); errors.Is(err, sqlitestore.ErrLocked) || errors.Is(err, sqlitestore.ErrNotMounted) {
		return nil, fmt.Errorf("%s: %w", storecmd.Explain(appName, err), err)
	}
	return d, nil
}

// Created reports whether this start made the store, so that nothing in it is older. A store that does not open is none.
func (d *DB) Created() bool { return d.created }

// Setup is marotte.db.
func (d *DB) Setup() *File { return &d.setup }

func storeConfig(configDir, version string, setup []sqlitestore.Part) sqlitestore.Config {
	files := []sqlitestore.File{{Name: ChatsFile, Parts: []sqlitestore.Part{chatsPart}}}
	if len(setup) > 0 {
		files = append(files, sqlitestore.File{Name: setupFile, Parts: append([]sqlitestore.Part{savePart}, setup...)})
	}
	return sqlitestore.Config{
		Dir: filepath.Join(configDir, DirName), Version: version, Files: files,
		Signs: []string{filepath.Join(configDir, keyPath), filepath.Join(configDir, madeFile)},
	}
}

// open opens the files, and answers the error of the folder. Only at a start it makes a store where none is: later the one
// that was there is away, and an empty one in its place would look like a loss. The caller holds mu alone, or nobody else
// has d yet.
func (d *DB) open(ctx context.Context, start bool) error {
	set, err := sqlitestore.Open(ctx, d.cfg)
	if start && errors.Is(err, sqlitestore.ErrMissing) && !errors.Is(err, sqlitestore.ErrLogAlone) {
		set, err = sqlitestore.CreateAnew(ctx, d.cfg)
		d.created = err == nil
	}
	d.set = set
	if err == nil && set.Lost() {
		err = sqlitestore.ErrLost // until a person has chosen, as if nothing had opened
	}
	if err == nil && !isThere(d.madePath()) {
		err = writeMade(ctx, d.madePath(), time.Now())
	}
	for _, f := range d.files() {
		f.take(set, err)
	}
	return err
}

// files are those that Open got parts for.
func (d *DB) files() []*File { return []*File{&d.chats, &d.setup}[:len(d.cfg.Files)] }

// take takes f out of set, or the reason why it is not open.
func (f *File) take(set *sqlitestore.Set, err error) {
	was := f.since
	f.db, f.why, f.since = nil, nil, time.Time{}
	if err == nil {
		f.db, err = set.DB(f.name)
	}
	f.cause = err
	if err != nil {
		f.since = cmp.Or(was, time.Now())
		f.why = fmt.Errorf("%w: %v", f.shut, err)
		if errors.Is(err, sqlitestore.ErrLost) {
			f.why = fmt.Errorf("%w: %w", f.shut, sqlitestore.ErrLost)
			return // whoever runs marotte says it once (LostText)
		}
		slog.Error(f.without, "error", f.why, "hint", storecmd.Explain(appName, err))
	}
}

func (d *DB) madePath() string { return filepath.Join(filepath.Dir(d.cfg.Dir), madeFile) }

// isThere counts doubt as there.
func isThere(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

// Lost says that the store is an empty one beside what is left of one that is gone, and that nobody has chosen yet
// between a backup and a fresh start. No file is open then.
func (d *DB) Lost() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.set != nil && d.set.Lost()
}

// LostText is for a person while Lost says so, and left is where something of the store that is gone still lies.
func (d *DB) LostText(ctx context.Context) (text string, left []string) {
	left, err := sqlitestore.Left(ctx, d.cfg)
	if err != nil {
		slog.Warn("what is left of the data cannot be looked at", "error", err)
	}
	return storecmd.Explain(appName, sqlitestore.ErrLost), left
}

// StartFresh is a person's word to begin with nothing. The files open at the next start. What Kiro kept until now can
// belong to the chats that are gone, so the store counts as made now. That is saved first: after a crash between the two
// marotte would delete Kiro's sessions of those chats.
func (d *DB) StartFresh(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.set == nil || !d.set.Lost() {
		return ErrNotLost
	}
	for _, f := range d.cfg.Files {
		db, err := d.set.DB(f.Name)
		if err != nil {
			return err
		}
		state, err := db.State(ctx)
		if err != nil {
			return err
		}
		if state.Gone {
			return ErrBack
		}
	}
	if err := writeMade(ctx, d.madePath(), time.Now()); err != nil {
		return err
	}
	return d.set.StartFresh(ctx)
}

func writeMade(ctx context.Context, path string, at time.Time) error {
	_, err := filesafe.WriteFile(ctx, path, []byte(at.UTC().Format(time.RFC3339Nano)+"\n"), filesafe.WithMode(0o600))
	return err
}

// Remade has MadeAt answer an hour from now, for a command that puts other chats in the place of today's, which can come
// back later. It comes before the command, so a crash between the two takes nothing; the hour is for a clock that was set
// back and for a marotte that is just stopping. Where no store was made it does nothing.
func Remade(ctx context.Context, configDir string) error {
	path := filepath.Join(configDir, madeFile)
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return writeMade(ctx, path, time.Now().Add(time.Hour))
}

// MadeAt is when this store was made, or last took other chats in (Remade). What Kiro kept before that may belong to
// chats it does not hold.
func (d *DB) MadeAt() (time.Time, error) {
	text, err := os.ReadFile(d.madePath())
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339Nano, strings.TrimSpace(string(text)))
}

// Err is nil while the chats can be read and saved, else why not (ErrUnavailable).
func (d *DB) Err() error { return d.chats.Err() }

// Err is nil while f can be read and saved, else why not.
func (f *File) Err() error {
	f.d.mu.RLock()
	defer f.d.mu.RUnlock()
	return f.why
}

// DB is the open file itself, for a library that saves in it. After a save whose end nobody knows it is opened anew.
func (f *File) DB() (*sqlitestore.DB, error) {
	f.d.mu.RLock()
	db, why := f.db, f.why
	f.d.mu.RUnlock()
	if why != nil {
		return nil, why
	}
	select {
	case <-db.Stopped():
		if _, err := f.reopen(context.Background(), db); err != nil {
			return nil, err
		}
		return f.DB()
	default:
		return db, nil
	}
}

// Close ends every call and closes the files.
func (d *DB) Close(ctx context.Context) error {
	// The key without mu: whoever opens it reads the file meanwhile.
	return errors.Join(d.closeFiles(ctx), d.keys.close())
}

func (d *DB) closeFiles(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.set == nil {
		return nil
	}
	err := d.set.Close(ctx)
	if err == nil {
		d.set = nil
		for _, f := range d.files() {
			f.db, f.why, f.cause, f.since = nil, fmt.Errorf("%w: %v", f.shut, sqlitestore.ErrClosed), sqlitestore.ErrClosed, time.Now()
		}
	}
	return err
}

func (d *DB) read(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error {
	return d.chats.Read(ctx, fn)
}

// Read runs fn over f as it stands at one moment.
func (f *File) Read(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error {
	f.d.mu.RLock()
	defer f.d.mu.RUnlock()
	if f.why != nil {
		return f.why
	}
	return f.db.Read(ctx, fn)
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

func (d *DB) save(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error {
	return d.chats.Save(ctx, fn)
}

// Save runs fn in one save, with a word of its own beside it. When nobody knows how the save ended, the store is opened
// again, and the word of the last save in f tells. A save the disk does not hold then, or one that only waited behind the
// lost one and never ran, runs once more, so fn can run twice.
func (f *File) Save(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error {
	word := rand.Text()
	for range 2 {
		used, err := f.saveOnce(ctx, word, fn)
		if !errors.Is(err, sqlitestore.ErrUnknown) {
			return err
		}
		last, err := f.reopen(ctx, used)
		if err != nil || last == word {
			return err
		}
	}
	return errNotSaved
}

// saveOnce answers the file it used, for reopen.
func (f *File) saveOnce(ctx context.Context, word string, fn func(context.Context, *sqlitestore.Tx) error) (used *sqlitestore.DB, err error) {
	f.d.mu.RLock()
	defer f.d.mu.RUnlock()
	if f.why != nil {
		return nil, f.why
	}
	return f.db, f.db.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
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

// reopen opens the store anew after used lost track of a save, and answers the word of the last save in f: only the save
// that was under way can have written it. Ending the process would end every agent at work. Every other call waits
// meanwhile. A file that cannot tell stays shut until a restart: what marotte holds in memory may not be what it holds.
func (f *File) reopen(ctx context.Context, used *sqlitestore.DB) (word string, err error) {
	d := f.d
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), verdict)
	defer cancel()
	d.mu.Lock()
	defer d.mu.Unlock()
	if f.db != used {
		return f.word, f.why
	}
	slog.Error("nobody knows whether the last save arrived: opening the store again to look", "file", f.name)
	if err = d.set.Close(ctx); err != nil {
		slog.Error("the store could not be closed", "error", err)
	}
	_ = d.open(ctx, false) // each file has its reason
	for _, f := range d.files() {
		if f.db != nil {
			if f.word, err = lastWord(ctx, f.db); err != nil {
				f.take(d.set, err)
			}
		}
	}
	return f.word, f.why
}

func lastWord(ctx context.Context, db *sqlitestore.DB) (word string, err error) {
	err = db.Read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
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
