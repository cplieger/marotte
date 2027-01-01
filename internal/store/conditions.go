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
	"github.com/cplieger/marotte/internal/marotte"
)

// Conditions are what is wrong with the files. Of one that is not open nobody can tell, and why it is not open the log
// has had before (take).
func (d *DB) Conditions(ctx context.Context) (wrong []health.Condition, unasked []string, why error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	for _, f := range d.cfg.Files {
		// The set itself, since no file of a lost one counts as open.
		var db *sqlitestore.DB
		if d.set != nil {
			db, _ = d.set.DB(f.Name)
		}
		if db == nil {
			unasked = append(unasked, sqlitestore.ConditionCodes().Names()...)
			continue
		}
		state, err := db.State(ctx)
		if err = errors.Join(err, state.Why); err != nil {
			why = errors.Join(why, fmt.Errorf("%s: %w", f.Name, err))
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

// Unconfirmed is the condition that nobody has confirmed the settings. While what was set up cannot be read, nobody can
// tell.
func (f *File) Unconfirmed(ctx context.Context) (wrong []health.Condition, unasked []string, why error) {
	if f.Err() != nil {
		return nil, settingsapi.ConditionCodes().Names(), nil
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

// Conditions say what is wrong with the key file, as the last look for one found it, or that the file went away while
// marotte has the key.
func (k *Keys) Conditions(context.Context) (wrong []health.Condition, unasked []string, why error) {
	c := health.Condition{Level: health.LevelProblem}
	if f := k.fault.Load(); f != nil {
		c.Code, c.Since = string(f.name), f.since
		switch f.name {
		case marotte.KeyOlder:
			c.Facts.SetInstant("later_key_at", f.newer)
		case marotte.KeyUnusable:
			c.Facts.SetText("reason", health.Text(f.word))
		}
	} else if since := k.goneSince(); !since.IsZero() {
		c.Code, c.Since = health.KeyFileGone().Name, since
	} else {
		return nil, nil, nil
	}
	c.Since = c.Since.UTC().Truncate(time.Second)
	c.Facts.SetText("path", health.Text(k.path))
	return []health.Condition{c}, nil, nil
}

// goneSince is since when the file of a key that marotte has is not there, zero while it is.
func (k *Keys) goneSince() time.Time {
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, err := os.Lstat(k.path); k.file == nil || !errors.Is(err, fs.ErrNotExist) {
		k.gone = time.Time{}
	} else if k.gone.IsZero() {
		k.gone = time.Now()
	}
	return k.gone
}
