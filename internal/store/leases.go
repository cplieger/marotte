package store

import (
	"context"
	"database/sql"

	"github.com/cplieger/go/sqlitestore"
)

// Lease is what marotte knows of a workflow its engine runs. JSON is all of it but the two names beside it.
type Lease struct {
	Workflow string
	// Chat started it, "" while nobody knows which. It stays when that chat is deleted.
	Chat string
	JSON []byte
}

// Leases answers every lease in the order of the workflows' names.
func (d *DB) Leases(ctx context.Context) (leases []Lease, err error) {
	err = d.read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		leases, err = sqlitestore.All(ctx, tx, func(r *sql.Rows) (l Lease, err error) {
			err = r.Scan(&l.Workflow, &l.Chat, &l.JSON)
			return l, err
		}, `select workflow, chat, lease from leases order by workflow`)
		return err
	})
	return leases, err
}

// PutLease saves a lease in place of the one the workflow had.
func (c *Change) PutLease(ctx context.Context, l *Lease) error {
	_, err := c.tx.ExecContext(ctx, `
insert into leases(workflow, chat, lease) values(?, ?, ?)
on conflict(workflow) do update set chat = excluded.chat, lease = excluded.lease`, l.Workflow, l.Chat, string(l.JSON))
	return err
}

// DropLease deletes a workflow's lease; one that is not there is no error.
func (c *Change) DropLease(ctx context.Context, workflow string) error {
	_, err := c.tx.ExecContext(ctx, `delete from leases where workflow = ?`, workflow)
	return err
}
