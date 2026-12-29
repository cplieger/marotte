package store

import (
	"context"
	"log/slog"
	"time"

	"github.com/cplieger/go/sqlitestore"
)

const (
	// sweepRows is how many rows of deleted logs go in one save, so no other save waits long behind it.
	sweepRows = 1000
	// sweepRest is the pause between two of them, for the saves that wait.
	sweepRest = 20 * time.Millisecond
	// sweepRetry is when a sweep that failed tries again.
	sweepRetry = time.Minute
)

func (d *DB) wakeSweep() { wake(d.wake) }

func (d *DB) wakeIndex() { wake(d.changed) }

func wake(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// Run deletes the rows of deleted logs until ctx ends, first those a stop left.
func (d *DB) Run(ctx context.Context) {
	for {
		more, err := d.sweep(ctx)
		if ctx.Err() != nil {
			return
		}
		var again <-chan time.Time
		switch {
		case err != nil:
			slog.Warn("the entries of deleted chats could not be removed yet", "error", err)
			again = time.After(sweepRetry)
		case more:
			again = time.After(sweepRest)
		}
		select {
		case <-ctx.Done():
			return
		case <-again:
		case <-d.wake:
		}
	}
}

// sweep deletes up to sweepRows rows of one deleted log, what the index holds of it first, then the log, and reports
// whether there is more to do.
func (d *DB) sweep(ctx context.Context) (more bool, err error) {
	err = d.save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		log, found, stepErr := one(ctx, tx, `select id from logs where gone = 1 limit 1`)
		if more = found; stepErr != nil || !found {
			return stepErr
		}
		some, stepErr := dropItems(ctx, tx, `select i.id from turns t join items i on i.turn = t.id where t.log = ? limit ?`, log)
		if stepErr != nil || some {
			return stepErr
		}
		some, stepErr = changed(tx.ExecContext(ctx, `delete from turns where id in (select id from turns where log = ? limit ?)`, log, sweepRows))
		if stepErr != nil || some {
			return stepErr
		}
		some, stepErr = changed(tx.ExecContext(ctx, `delete from entries where id in (select id from entries where log = ? limit ?)`, log, sweepRows))
		if stepErr != nil || some {
			return stepErr
		}
		_, stepErr = tx.ExecContext(ctx, `delete from logs where id = ?`, log)
		return stepErr
	})
	return more && err == nil, err
}
