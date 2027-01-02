package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/backup"
)

// BackupDir is the folder of the backups in the config folder.
const BackupDir = "backups"

// appName begins the name of each backup, and is the program's name in what the command store says.
const appName = "marotte"

// BackupConfig describes the backups of the store in configDir for the command store, which opens it itself. Its KeyGone
// says so as well of a marotte that has never sealed anything, but nobody uses one without a sign-in.
func BackupConfig(configDir, version string, setup ...sqlitestore.Part) backup.Config {
	return backup.Config{
		Store: storeConfig(configDir, version, setup), App: appName, Dir: filepath.Join(configDir, BackupDir),
		KeyGone: func() bool {
			_, err := readKey(context.Background(), filepath.Join(configDir, keyPath))
			return err != nil
		},
	}
}

const (
	// manyBackups are more than anybody makes, for when none may go.
	manyBackups = 10_000
	// setupBackups of marotte.db stay at least, which has a few kilobytes.
	setupBackups = 7
)

// BackupsKept is how many backups of the chats stay, for backup.Backups.SetKeep: 0 when none is made, and below 0 when none
// may go. Of marotte.db at least setupBackups do.
func BackupsKept(nightly, byHand int) map[string]backup.Keep {
	kept := func(n, least int) int {
		switch {
		case n == 0:
			return backup.None
		case n < 0:
			return manyBackups
		}
		return max(n, least)
	}
	return map[string]backup.Keep{
		ChatsFile: {Nightly: kept(nightly, 1), ByHand: kept(byHand, 1), ByKey: backup.None},
		setupFile: {Nightly: kept(nightly, setupBackups), ByHand: kept(byHand, setupBackups), ByKey: backup.None},
	}
}

// Backups are the backups of d. before runs ahead of each, and keyID names the key the secrets in it are sealed with.
func (d *DB) Backups(before func(context.Context) error, keyID func() string) (*backup.Backups, error) {
	c := BackupConfig(filepath.Dir(d.cfg.Dir), d.cfg.Version)
	c.Store = d.cfg
	c.Before, c.KeyID = before, keyID
	c.KeyGone = func() bool { return !d.keys.goneSince(context.Background()).IsZero() }
	c.Open = func() *sqlitestore.Set {
		d.mu.RLock()
		defer d.mu.RUnlock()
		return d.set
	}
	return backup.New(c)
}

// Memory is what a Bot remembers, a copy of the file its agent writes.
type Memory struct{ Chat, Text string }

func scanMemory(r *sql.Rows) (m Memory, err error) {
	err = r.Scan(&m.Chat, &m.Text)
	return m, err
}

// PutMemories saves what Bots remember, for the backup that follows. What was saved before stays of the chats in unread,
// whose files could not be read, and of those whose file still waits for it after a restore. Any other goes.
func (d *DB) PutMemories(ctx context.Context, all []Memory, unread []string) error {
	kept := slices.Clone(unread)
	for _, m := range all {
		kept = append(kept, m.Chat)
	}
	set, err := json.Marshal(append([]string{}, kept...))
	if err != nil {
		return err
	}
	return d.save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		if _, err := tx.ExecContext(ctx, `
delete from memories where back = 0 and chat not in (select value from json_each(?))`, string(set)); err != nil {
			return err
		}
		for _, m := range all {
			if _, err := tx.ExecContext(ctx, `
insert into memories(chat, text) select id, ?2 from chats where id = ?1
on conflict(chat) do update set text = excluded.text where back = 0 and text <> excluded.text`, m.Chat, m.Text); err != nil {
				return err
			}
		}
		return nil
	})
}

// RestoredMemories are those a restore or a way back brought and nobody has written into their files yet (MemoryWritten).
func (d *DB) RestoredMemories(ctx context.Context) (all []Memory, err error) {
	err = d.read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		all, err = sqlitestore.All(ctx, tx, scanMemory, `select chat, text from memories where back = 1`)
		return err
	})
	return all, err
}

// MemoryWritten notes that the file of a restored memory holds it.
func (d *DB) MemoryWritten(ctx context.Context, chat string) error {
	return d.save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `update memories set back = 0 where chat = ?`, chat)
		return err
	})
}
