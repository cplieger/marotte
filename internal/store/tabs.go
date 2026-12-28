package store

import (
	"context"
	"database/sql"

	"github.com/cplieger/go/sqlitestore"

	"github.com/cplieger/marotte/internal/marotte"
)

// Tabs answers the open tabs in their order and the Recently closed chats, the newest first. A chat's name there is the
// one it has now.
func (d *DB) Tabs(ctx context.Context) (tabs []marotte.TabSubject, recent []marotte.RecentClose, err error) {
	err = d.read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		tabs, err = sqlitestore.All(ctx, tx, func(r *sql.Rows) (t marotte.TabSubject, err error) {
			err = r.Scan(&t.ID, &t.Kind, &t.Ref, &t.Parent, &t.Chat, &t.Seen, &t.Pinned, &t.Owns, &t.Bot)
			return t, err
		}, `
select id, kind, ref, coalesce(parent, ''), coalesce(chat, ''), seen, pinned, owns, bot from tabs order by place`)
		if err != nil {
			return err
		}
		recent, err = sqlitestore.All(ctx, tx, func(r *sql.Rows) (c marotte.RecentClose, err error) {
			err = r.Scan(&c.Ref, &c.Name, &c.Record, &c.Bot, &c.ClosedAt, &c.Pinned)
			return c, err
		}, `
select r.chat, coalesce(json_extract(c.head, '$.name'), ''), coalesce(json_extract(c.head, '$.record'), ''),
  json_extract(c.head, '$.bot') is not null, r.closed_at, r.pinned
from recent r join chats c on c.id = r.chat order by r.place`)
		return err
	})
	return tabs, recent, err
}

// PutTabs saves the open tabs and the Recently closed chats as they are given, in place of the ones before. A chat that
// is not there gets no line in Recently closed.
func (c *Change) PutTabs(ctx context.Context, tabs []marotte.TabSubject, recent []marotte.RecentClose) error {
	if _, err := c.tx.ExecContext(ctx, `delete from tabs`); err != nil {
		return err
	}
	for place := range tabs {
		t := &tabs[place]
		if _, err := c.tx.ExecContext(ctx, `
insert into tabs(id, place, kind, ref, parent, chat, seen, pinned, owns, bot)
values(?, ?, ?, ?, nullif(?, ''), nullif(?, ''), ?, ?, ?, ?)`,
			t.ID, place, t.Kind, t.Ref, t.Parent, t.Chat, int64(t.Seen), t.Pinned, t.Owns, t.Bot); err != nil { //nolint:gosec // a count of lines
			return err
		}
	}
	if _, err := c.tx.ExecContext(ctx, `delete from recent`); err != nil {
		return err
	}
	for place := range recent {
		r := &recent[place]
		if _, err := c.tx.ExecContext(ctx, `
insert into recent(chat, place, closed_at, pinned) select id, ?, ?, ? from chats where id = ?`, place, r.ClosedAt, r.Pinned, r.Ref); err != nil {
			return err
		}
	}
	return nil
}
