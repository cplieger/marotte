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
	return d.Save(ctx, func(ctx context.Context, c *Change) error { return c.PutHead(ctx, id, updatedAt, json) })
}

// PutHead is DB.PutHead as a part of c.
func (c *Change) PutHead(ctx context.Context, id string, updatedAt int64, json []byte) error {
	_, err := c.tx.ExecContext(ctx, `
insert into chats(id, head, updated_at, used_at) values(?1, ?2, ?3, ?3)
on conflict(id) do update set head = excluded.head, updated_at = excluded.updated_at`, id, string(json), updatedAt)
	return err
}

// DropChat deletes a chat with its log and its sub-agents', and its line in Recently closed; found is false when there
// was none. The rows of the logs go afterwards (Run).
func (d *DB) DropChat(ctx context.Context, id string) (found bool, err error) {
	err = d.Save(ctx, func(ctx context.Context, c *Change) error {
		found, err = c.DropChat(ctx, id)
		return err
	})
	return found && err == nil, err
}

// DropChat is DB.DropChat as a part of c.
func (c *Change) DropChat(ctx context.Context, id string) (found bool, err error) {
	found, err = changed(c.tx.ExecContext(ctx, `delete from chats where id = ?`, id))
	if err != nil || !found {
		return false, err
	}
	c.dropped = true
	_, err = c.tx.ExecContext(ctx, `update logs set gone = 1 where owner = ? and kind in ('chat', 'child') and gone = 0`, id)
	return true, err
}

// UseChat notes that somebody used a chat at a time in Unix ms, ErrNoChat when there is no such chat.
func (d *DB) UseChat(ctx context.Context, id string, at int64) error {
	return d.Save(ctx, func(ctx context.Context, c *Change) error { return c.UseChat(ctx, id, at) })
}

// UseChat is DB.UseChat as a part of c.
func (c *Change) UseChat(ctx context.Context, id string, at int64) error {
	found, err := changed(c.tx.ExecContext(ctx, `update chats set used_at = max(used_at, ?) where id = ?`, at, id))
	if err == nil && !found {
		return ErrNoChat
	}
	return err
}

// Keeper is what decides whether a chat goes by age, as far as this file knows.
type Keeper struct {
	// By names what keeps the chat whatever its age, "" for nothing.
	By string
	// LastUse is when somebody last used it, in Unix ms.
	LastUse int64
}

// What a Keeper names.
const (
	// KeptByTab is an open tab that shows the chat or a workflow it started.
	KeptByTab = "tab"
	// KeptByRun is a workflow the chat started, or one of which nobody knows the chat.
	KeptByRun = "run"
)

// Keeper answers what keeps a chat, found false when there is no such chat.
func (d *DB) Keeper(ctx context.Context, id string) (k Keeper, found bool, err error) {
	err = d.read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		k, found, err = keeper(ctx, tx, id)
		return err
	})
	return k, found, err
}

// Keeper is DB.Keeper as a part of c.
func (c *Change) Keeper(ctx context.Context, id string) (k Keeper, found bool, err error) {
	return keeper(ctx, c.tx, id)
}

func keeper(ctx context.Context, tx *sqlitestore.Tx, id string) (Keeper, bool, error) {
	return sqlitestore.One(ctx, tx, func(r *sql.Rows) (k Keeper, err error) {
		err = r.Scan(&k.LastUse, &k.By)
		return k, err
	}, `
select max(updated_at, used_at), case
  when exists (select 1 from tabs where chat = ?1) then '`+KeptByTab+`'
  when exists (select 1 from leases where chat in (?1, '')) then '`+KeptByRun+`'
  else '' end
from chats where id = ?1`, id)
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
