package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/marotte/internal/conditions"
	"github.com/cplieger/marotte/internal/marotte"
)

// Conditions are what is wrong with the files. Why one is not open, the log has had before (take).
func (d *DB) Conditions(ctx context.Context) (wrong []health.Condition, unasked []string, why error) {
	type file struct {
		db   *sqlitestore.DB
		name string
	}
	var open []file // asked below, without the lock: a disk that hangs would hold up everybody
	d.mu.RLock()
	for _, f := range d.files() {
		db := f.db
		if errors.Is(f.why, sqlitestore.ErrLost) {
			db, _ = d.set.DB(f.name) // it is open all the same, and says itself that it is lost
		}
		if db == nil {
			wrong = append(wrong, health.Condition{
				Code: conditions.Unreadable, ID: f.name, Level: health.LevelProblem, Since: f.since.UTC().Truncate(time.Second), Unhealthy: true,
			})
			continue
		}
		open = append(open, file{db, f.name})
	}
	d.mu.RUnlock()
	for _, f := range open {
		state, err := f.db.State(ctx)
		if err = errors.Join(err, state.Why); err != nil {
			why = errors.Join(why, fmt.Errorf("%s: %w", f.name, err))
		}
		wrong, unasked = append(wrong, state.Conditions...), append(unasked, state.Unasked...)
	}
	return wrong, unasked, why
}

// Files are their names, which are the ids of Conditions.
func (d *DB) Files() []string {
	names := make([]string, len(d.cfg.Files))
	for i := range d.cfg.Files {
		names[i] = d.cfg.Files[i].Name
	}
	return names
}

// Unconfirmed is the condition that nobody has confirmed the settings. While f is not open, DB.Conditions says so and
// this says nothing.
func (f *File) Unconfirmed(ctx context.Context) (wrong []health.Condition, unasked []string, why error) {
	if f.Err() != nil {
		return nil, nil, nil
	}
	err := f.Read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) (err error) {
		wrong, err = settingsapi.Conditions(ctx, tx)
		return err
	})
	if err != nil {
		return nil, settingsapi.ConditionCodes().Names(), err
	}
	return wrong, nil, nil
}

// Conditions say what is wrong with the key file, as the last look for one found it, or that the file of the key that
// marotte has is not in its place any more.
func (k *Keys) Conditions(ctx context.Context) (wrong []health.Condition, unasked []string, why error) {
	c := health.Condition{Level: health.LevelProblem}
	if f := k.fault.Load(); f != nil {
		c.Code, c.Since = string(f.name), f.since
		switch f.name {
		case marotte.KeyOlder:
			c.Facts.SetInstant("later_key_at", f.newer)
		case marotte.KeyUnusable:
			c.Facts.SetText("reason", health.Text(f.word))
		}
	} else if since := k.goneSince(ctx); !since.IsZero() {
		c.Code, c.Since = health.KeyFileGone().Name, since
	} else {
		return nil, nil, nil
	}
	c.Since = c.Since.UTC().Truncate(time.Second)
	c.Facts.SetText("path", health.Text(k.path))
	return []health.Condition{c}, nil, nil
}

// goneSince is since when the file of a key that marotte has is not in its place, zero while it is.
func (k *Keys) goneSince(ctx context.Context) time.Time {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.file == nil || k.inPlace(ctx) {
		k.gone = time.Time{}
	} else if k.gone.IsZero() {
		k.gone = time.Now()
	}
	return k.gone
}

// inPlace reports whether the key that marotte has lies at the path. It reads only a file it has not read before. The
// caller holds mu.
func (k *Keys) inPlace(ctx context.Context) bool {
	at, err := os.Lstat(k.path)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	if k.at != nil && os.SameFile(k.at, at) && k.at.Size() == at.Size() && k.at.ModTime().Equal(at.ModTime()) {
		return true
	}
	there, err := readKey(ctx, k.path)
	if err != nil || there.KeyIDs() != k.file.Sealer().KeyIDs() {
		return false
	}
	k.at = at
	return true
}
