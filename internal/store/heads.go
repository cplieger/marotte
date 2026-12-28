package store

import (
	"context"
	"database/sql"

	"github.com/cplieger/go/sqlitestore"
)

// Head is one chat's record as JSON.
type Head struct {
	ID   string
	JSON []byte
}

func scanHead(r *sql.Rows) (h Head, err error) {
	err = r.Scan(&h.ID, &h.JSON)
	return h, err
}

// Heads answers every chat's head, the one used last in front.
func (d *DB) Heads(ctx context.Context) (heads []Head, err error) {
	err = d.read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		heads, err = sqlitestore.All(ctx, tx, scanHead, `select id, head from chats order by updated_at desc, id`)
		return err
	})
	return heads, err
}

// Head answers one chat's head, found false when there is no such chat.
func (d *DB) Head(ctx context.Context, id string) (json []byte, found bool, err error) {
	var h Head
	err = d.read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		h, found, err = sqlitestore.One(ctx, tx, scanHead, `select id, head from chats where id = ?`, id)
		return err
	})
	return h.JSON, found, err
}

// PutHead saves a chat's head, making the chat when there is none.
func (d *DB) PutHead(ctx context.Context, id string, updatedAt int64, json []byte) error {
	return d.save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `
insert into chats(id, head, updated_at) values(?, ?, ?)
on conflict(id) do update set head = excluded.head, updated_at = excluded.updated_at`, id, string(json), updatedAt)
		return err
	}, func(ctx context.Context, tx *sqlitestore.Tx) (bool, error) {
		_, found, err := one(ctx, tx, `select 1 from chats where id = ? and head = ?`, id, string(json))
		return found, err
	})
}

// DropChat deletes a chat with its log and its sub-agents', found false when there was none. The rows go afterwards
// (Run).
func (d *DB) DropChat(ctx context.Context, id string) (found bool, err error) {
	err = d.save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		found, err = changed(tx.ExecContext(ctx, `delete from chats where id = ?`, id))
		if err != nil || !found {
			return err
		}
		_, err = tx.ExecContext(ctx, `update logs set gone = 1 where owner = ? and kind in ('chat', 'child') and gone = 0`, id)
		return err
	}, func(ctx context.Context, tx *sqlitestore.Tx) (bool, error) {
		return none(ctx, tx, `select 1 from chats where id = ?`, id)
	})
	if err != nil {
		return false, err
	}
	d.wakeSweep()
	return found, nil
}

// none reports whether a query finds nothing.
func none(ctx context.Context, tx *sqlitestore.Tx, query string, args ...any) (bool, error) {
	_, found, err := one(ctx, tx, query, args...)
	return !found, err
}

// changed reports whether a statement changed a row.
func changed(res sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
