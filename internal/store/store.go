// Package store holds chats.db: the heads of the chats and every log, a chat's, a sub-agent's and a workflow's. It owns
// the SQL and knows nothing of what an entry means (internal/chat does).
//
// When a call that saves returns nil, the save is on the disk, and when it returns an error, nothing was saved. Only
// with ErrUnknown nobody knows, and then the file could not be opened again to look.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/go/sqlitestore"
)

// DirName is the folder of the live files in the config folder.
const DirName = "sqlite-live"

const (
	chatsFile = "chats"
	// madeFile, in the config folder, says that a store was made: without its files the chats are gone and not new.
	madeFile = "chats-made"
)

var (
	// ErrUnknown means nobody knows whether the save is on the disk.
	ErrUnknown = sqlitestore.ErrUnknown
	// ErrUnavailable means the file did not open, so nothing is known of any chat. It wraps why.
	ErrUnavailable = errors.New("store: the chats cannot be opened")
	// ErrNoChat means the chat a line or a sub-agent belongs to is not there.
	ErrNoChat = errors.New("store: there is no such chat")
	errGone   = fmt.Errorf("the chats are missing: put them or a copy of them back, or delete the file %s to begin without them", madeFile)
)

// DB is chats.db, open or not. The zero value is not usable; Open makes one.
type DB struct {
	cfg sqlitestore.Config
	set *sqlitestore.Set
	// chats is nil while the file is not open, and why then says why.
	chats *sqlitestore.DB
	why   error
	// wake asks the sweep for a pass.
	wake chan struct{}
	// mu is held shared by every call and alone by a reopening.
	mu sync.RWMutex
}

// Open opens the live folder in configDir, making it at a first start. A file that does not open is no error here: every
// call answers ErrUnavailable with the reason, and the app runs on without its chats. The error is a folder another
// process holds.
func Open(ctx context.Context, configDir, version string) (*DB, error) {
	d := &DB{
		cfg: sqlitestore.Config{
			Dir: filepath.Join(configDir, DirName), Version: version,
			Files: []sqlitestore.File{{Name: chatsFile, Parts: []sqlitestore.Part{chatsPart}}},
		},
		wake: make(chan struct{}, 1),
	}
	d.open(ctx)
	if errors.Is(d.why, sqlitestore.ErrLocked) {
		return nil, d.why
	}
	if d.why != nil {
		slog.Error("the chats cannot be opened, so marotte runs without them", "error", d.why)
	}
	return d, nil
}

// open fills set and chats, or why. The caller holds mu alone, or nobody else has d yet.
func (d *DB) open(ctx context.Context) {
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
		_, err = filesafe.WriteFile(ctx, d.madePath(), []byte("marotte made its chats' database here\n"), filesafe.WithMode(0o600))
	}
	d.set, d.chats, d.why = set, chats, nil
	if err != nil {
		d.why = fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
}

func (d *DB) madePath() string { return filepath.Join(filepath.Dir(d.cfg.Dir), madeFile) }

// made reports that a store was made here before; doubt counts as made.
func (d *DB) made() bool {
	_, err := os.Lstat(d.madePath())
	return !errors.Is(err, fs.ErrNotExist)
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
		d.set, d.chats, d.why = nil, nil, fmt.Errorf("%w: %w", ErrUnavailable, sqlitestore.ErrClosed)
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

// save runs fn in one save. arrived looks the save up when nobody knows how it ended.
func (d *DB) save(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error,
	arrived func(context.Context, *sqlitestore.Tx) (bool, error),
) error {
	d.mu.RLock()
	if d.why != nil {
		defer d.mu.RUnlock()
		return d.why
	}
	used := d.chats
	err := used.Save(ctx, fn)
	d.mu.RUnlock()
	if !errors.Is(err, ErrUnknown) {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	d.reopen(ctx, used)
	is := false
	if rErr := d.read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) (err error) {
		is, err = arrived(ctx, tx)
		return err
	}); rErr != nil {
		return errors.Join(err, rErr)
	}
	if is {
		return nil
	}
	return errNotSaved
}

// errNotSaved is a save whose end was unknown until the file was opened again and did not hold it.
var errNotSaved = errors.New("store: the save did not reach the disk")

// reopen opens the file anew after used lost track of a save; ending the process would end every agent at work.
func (d *DB) reopen(ctx context.Context, used *sqlitestore.DB) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.chats != used {
		return
	}
	slog.Error("nobody knows whether the last save of the chats arrived: opening them again to look")
	if err := d.set.Close(ctx); err != nil {
		slog.Error("the chats could not be closed", "error", err)
	}
	d.open(ctx)
	if d.why != nil {
		slog.Error("the chats cannot be opened again, so marotte runs without them until a restart", "error", d.why)
	}
}

// one reads a number.
func one(ctx context.Context, tx *sqlitestore.Tx, query string, args ...any) (n int64, found bool, err error) {
	return sqlitestore.One(ctx, tx, func(r *sql.Rows) (n int64, err error) {
		err = r.Scan(&n)
		return n, err
	}, query, args...)
}

// State is how the file is, for the health, the metrics and the page.
func (d *DB) State(ctx context.Context) (sqlitestore.State, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.why != nil {
		return sqlitestore.State{}, d.why
	}
	return d.chats.State(ctx)
}
