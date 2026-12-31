package settings

import (
	"context"
	"database/sql"
	"time"

	"github.com/cplieger/go/sqlitestore"
)

// While data is there that is older than the settings, and nobody has confirmed them yet, marotte deletes nothing by age
// or number, trusts nothing, shares nothing and starts no agent: the standard values can be more open than what somebody
// chose before an update or a restore. A backup never holds the row, so a restored file asks again.
var confirmedPart = sqlitestore.Part{
	Name: "settings confirmed",
	Steps: []sqlitestore.Step{{SQL: `
create table settings_confirmed (
  one integer primary key check (one = 1),
  at  integer not null
) strict;
`}},
	NoBackup: []string{"settings_confirmed"},
}

// Begin is the first call at each start, before any job. Without data from before, the settings count as confirmed.
func Begin(ctx context.Context, tx *sqlitestore.Tx, hasData bool) error {
	if hasData {
		return nil
	}
	return confirm(ctx, tx)
}

// AskAgain takes the confirmation back: data has come that nobody saw the settings beside.
func AskAgain(ctx context.Context, tx *sqlitestore.Tx) error {
	_, err := tx.ExecContext(ctx, `delete from settings_confirmed`)
	return err
}

// Past is what was there before this start.
type Past struct {
	// HasData says that something is older than the settings, or that nobody knows.
	HasData bool
	// Unasked says that chats came which nobody saw the settings beside, as a restore brings them.
	Unasked bool
}

func (p Past) begin(ctx context.Context, tx *sqlitestore.Tx) error {
	if p.Unasked {
		if err := AskAgain(ctx, tx); err != nil {
			return err
		}
	}
	return Begin(ctx, tx, p.HasData)
}

// Confirmed reports whether the settings are confirmed. An error counts as no.
func Confirmed(ctx context.Context, q sqlitestore.Queryer) (bool, error) {
	_, found, err := sqlitestore.One(ctx, q, func(rs *sql.Rows) (one int, err error) {
		err = rs.Scan(&one)
		return one, err
	}, `select one from settings_confirmed`)
	return found, err
}

func confirm(ctx context.Context, tx *sqlitestore.Tx) error {
	_, err := tx.ExecContext(ctx, `insert into settings_confirmed(one, at) values(1, ?) on conflict(one) do nothing`, time.Now().UnixMilli())
	return err
}

// Confirm is a person's yes to the settings as they are. Saying it twice is no error.
func (s *Store) Confirm(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.save(ctx, func(ctx context.Context, tx *sqlitestore.Tx, next *state) error {
		next.confirmed = true
		if tx == nil { // InMemory
			return nil
		}
		return confirm(ctx, tx)
	})
}

// Confirmed reports whether the settings are known and confirmed.
func (s *Store) Confirmed() bool { return s.Known() && s.now.Load().confirmed }

// StartsSupervised is whether a new chat begins supervised. It keeps what it begins with, so it does before the
// confirmation.
func (s *Store) StartsSupervised() bool { return !s.Confirmed() || s.Now().SupervisedDefault }

// WhenConfirmed is closed once the settings are confirmed, and when they could not be read: then there is nothing to
// confirm, and each reader asks Known.
func (s *Store) WhenConfirmed() <-chan struct{} { return s.whenConfirmed }
