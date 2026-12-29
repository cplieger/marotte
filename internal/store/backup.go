package store

import (
	"context"
	"database/sql"
	"path/filepath"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/backup"
)

// BackupDir is the folder of the backups in the config folder.
const BackupDir = "backups"

// appName begins the name of each backup, and is the program's name in what the command store says.
const appName = "marotte"

// BackupConfig describes the backups of the store in configDir for the command store, which opens it itself. The file
// has gigabytes, so two of each kind stay.
func BackupConfig(configDir, version string) backup.Config {
	return backup.Config{
		Store: storeConfig(configDir, version), App: appName, Dir: filepath.Join(configDir, BackupDir),
		Keep: map[string]backup.Keep{chatsFile: {Nightly: 2, ByHand: 2, ByKey: backup.None}},
	}
}

// Backups are the backups of d.
func (d *DB) Backups() (*backup.Backups, error) {
	c := BackupConfig(filepath.Dir(d.cfg.Dir), d.cfg.Version)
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

// PutMemories saves what Bots remember, for the backup that follows.
func (d *DB) PutMemories(ctx context.Context, all []Memory) error {
	return d.save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		for _, m := range all {
			if _, err := tx.ExecContext(ctx, `
insert into memories(chat, text) select id, ?2 from chats where id = ?1
on conflict(chat) do update set text = excluded.text where text <> excluded.text`, m.Chat, m.Text); err != nil {
				return err
			}
		}
		return nil
	})
}

// RestoredMemories are those a restore brought back and nobody has written into their files yet (MemoryWritten).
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
