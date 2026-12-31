package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/sqlitestore"
)

// keyPath, in the config folder, is the file with the key that every secret in marotte.db is sealed with. It has a folder
// of its own that no backup of the store holds.
const keyPath = "keys/marotte.key"

// keyWait bounds the wait for another program that holds the key file.
const keyWait = 10 * time.Second

// Keys is that key.
type Keys struct {
	file *File
	held *sealed.KeyFile
	path string
	// secret are the columns with sealed values, as "table.column".
	secret []string
	mu     sync.Mutex
}

// Keys is the key every secret in marotte.db is sealed with.
func (d *DB) Keys() *Keys { return &d.keys }

// Sealer answers what seals and opens the secrets, and opens the key file the first time it can. It makes a file only
// while nothing is sealed yet, so one that is lost shows as that and never as a new key. The error is a sentence for the
// page.
func (k *Keys) Sealer(ctx context.Context) (*sealed.Sealer, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.held != nil {
		return k.held.Sealer(), nil
	}
	ctx, cancel := context.WithTimeout(ctx, keyWait)
	defer cancel()
	held, err := sealed.OpenKeyFile(ctx, k.path, sealed.WithLogger(slog.Default()))
	if err != nil {
		return nil, fmt.Errorf("the key file %s cannot be used (%w)", k.path, err)
	}
	if held.Sealer().KeyIDs() == (sealed.KeyIDs{}) {
		holds, err := k.holdsSecrets(ctx)
		switch {
		case err != nil:
		case holds:
			err = fmt.Errorf("the key file %s is missing, and what is saved encrypted opens with no other. Put it back, or remove what needs it and set it up again", k.path)
		default:
			err = held.Create(ctx)
		}
		if err != nil {
			return nil, errors.Join(err, held.Close())
		}
	}
	k.held = held
	return held.Sealer(), nil
}

// holdsSecrets says whether marotte.db holds a sealed value, whether it opens or not.
func (k *Keys) holdsSecrets(ctx context.Context) (bool, error) {
	holds := false
	err := k.file.Read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		for _, column := range k.secret {
			table, name, _ := strings.Cut(column, ".")
			_, found, err := sqlitestore.One(ctx, tx, func(*sql.Rows) (struct{}, error) { return struct{}{}, nil },
				"select 1 from "+table+" where "+name+" is not null limit 1")
			if err != nil || found {
				holds = found
				return err
			}
		}
		return nil
	})
	return holds, err
}

// ID names the key, "" while there is none.
func (k *Keys) ID() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.held == nil {
		return ""
	}
	return k.held.Sealer().KeyIDs().Current
}

func (k *Keys) close() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.held == nil {
		return nil
	}
	err := k.held.Close()
	k.held = nil
	return err
}

func (k *Keys) init(configDir string, f *File, parts []sqlitestore.Part) {
	k.file, k.path = f, filepath.Join(configDir, keyPath)
	for i := range parts {
		k.secret = append(k.secret, parts[i].Secret...)
	}
}
