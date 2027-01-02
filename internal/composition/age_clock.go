package composition

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"
	"time"

	"github.com/cplieger/go/sqlitestore"
)

// agePart is the table of the clock in marotte.db: one row, times in Unix ms, wait_until 0 for none. A step a released
// version has gone through is never edited.
var agePart = sqlitestore.Part{
	Name: "retention",
	Steps: []sqlitestore.Step{{SQL: `
create table retention_clock (
  one        integer primary key check (one = 1),
  last_look  integer not null,
  wait_until integer not null
) strict;
`}},
}

const (
	// clockGap is the pause between two looks after which the clock is not trusted with a deletion at once: marotte looks
	// at least once an hour, so either it was off or the clock was moved.
	clockGap = 24 * time.Hour // as long as the day after a yes, or a sleeping machine would use that up
	// clockWait is how long nothing goes by age then.
	clockWait = 24 * time.Hour
	// clockSave is how old the saved look may be.
	clockSave = time.Hour
)

// clockLook is when marotte last looked at the clock, and until when nothing goes by age.
type clockLook struct{ Last, Until time.Time }

// next is the look at now after l. A pause right after a wait does not begin the next one, or a machine that sleeps for
// days at a time would never delete anything; a wait that ends more than clockWait ahead was begun on a wrong clock.
func (l clockLook) next(now time.Time) clockLook {
	switch {
	case now.Before(l.Until) && l.Until.Sub(now) <= clockWait:
		return clockLook{Last: now, Until: l.Until}
	case l.Until.IsZero() && now.Sub(l.Last) > clockGap:
		return clockLook{Last: now, Until: now.Add(clockWait)}
	}
	return clockLook{Last: now}
}

// setupFile is marotte.db as the store has it.
type setupFile interface {
	Read(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error
	Save(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error
}

// ageClock keeps what goes by age from going early after a long pause or a jump of the server's clock.
type ageClock struct {
	file        setupFile
	look, saved clockLook
	mu          sync.Mutex
}

// newAgeClock reads the last look from f, which has agePart; without one the first look begins a wait.
func newAgeClock(ctx context.Context, f setupFile) *ageClock {
	c := &ageClock{file: f}
	err := f.Read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) (err error) {
		c.saved, _, err = sqlitestore.One(ctx, tx, func(rs *sql.Rows) (l clockLook, err error) {
			var last, until int64
			err = rs.Scan(&last, &until)
			if l.Last = time.UnixMilli(last); until != 0 {
				l.Until = time.UnixMilli(until)
			}
			return l, err
		}, `select last_look, wait_until from retention_clock`)
		return err
	})
	if err != nil {
		slog.Warn("retention: the last look at the clock could not be read, so nothing is deleted by age for a day", "error", err)
		c.saved = clockLook{}
	}
	c.look = c.saved
	return c
}

// waits reports whether nothing may go by age at now.
func (c *ageClock) waits(ctx context.Context, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now = now.Round(0)
	last := c.look
	c.look = last.next(now)
	if !c.look.Until.Equal(last.Until) && !c.look.Until.IsZero() {
		slog.Info("retention: marotte was off for long or the clock was moved, so nothing is deleted by age for a day",
			"last_look", last.Last, "until", c.look.Until)
	}
	if !c.look.Until.Equal(c.saved.Until) || c.look.Last.Sub(c.saved.Last).Abs() >= clockSave {
		c.save(ctx)
	}
	return !c.look.Until.IsZero()
}

func (c *ageClock) save(ctx context.Context) {
	until := int64(0)
	if !c.look.Until.IsZero() {
		until = c.look.Until.UnixMilli()
	}
	err := c.file.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `
insert into retention_clock(one, last_look, wait_until) values(1, ?, ?)
on conflict(one) do update set last_look = excluded.last_look, wait_until = excluded.wait_until`, c.look.Last.UnixMilli(), until)
		return err
	})
	if err != nil {
		slog.Warn("retention: the look at the clock could not be saved", "error", err)
		return
	}
	c.saved = c.look
}
