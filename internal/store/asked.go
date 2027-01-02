package store

import (
	"context"
	"database/sql"

	"github.com/cplieger/go/sqlitestore"
)

// askedStep makes the table of one row that says that a person was asked to confirm the settings with the chats of this file there.
// No backup holds it, so chats that a restore brought back have none.
var askedStep = sqlitestore.Step{SQL: `
create table asked (
  one integer primary key check (one = 1)
) strict;
`}

// Unasked reports whether chats, or logs of workflows, are here that the settings were not confirmed over yet.
func (d *DB) Unasked(ctx context.Context) (unasked bool, err error) {
	err = d.chats.Read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		unasked, _, err = sqlitestore.One(ctx, tx, func(rs *sql.Rows) (is bool, err error) {
			err = rs.Scan(&is)
			return is, err
		}, `select (exists (select 1 from chats) or exists (select 1 from logs)) and not exists (select 1 from asked)`)
		return err
	})
	return unasked, err
}

// Asked says that whoever has to confirm the settings over these chats is asked.
func (d *DB) Asked(ctx context.Context) error {
	return d.save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `insert into asked(one) values(1) on conflict(one) do nothing`)
		return err
	})
}
