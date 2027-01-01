package store

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/marotte"
)

// keyPath, in the config folder, is the file with the key that every secret in marotte.db is sealed with. It has a folder
// of its own that no backup of the store holds.
const keyPath = "keys/marotte.key"

// keyWait bounds the wait for another program that holds the key file.
const keyWait = 10 * time.Second

// ErrKeyFits means that nobody has to begin with a new key.
var ErrKeyFits = errors.New("the key file is there and fits what is saved, so nothing was changed")

// Keys is that key.
type Keys struct {
	d    *DB
	held *sealed.KeyFile
	path string
	// parts are those of marotte.db, for Sealed.
	parts []sqlitestore.Part
	fault atomic.Value
	mu    sync.Mutex
	// known says that the store could be asked whether held fits it.
	known bool
}

// Keys is the key every secret in marotte.db is sealed with.
func (d *DB) Keys() *Keys { return &d.keys }

// Path is where the key file has to be.
func (k *Keys) Path() string { return k.path }

// Fault says what is wrong with the key file, as the last look found it. It reads memory alone.
func (k *Keys) Fault() marotte.KeyFault {
	fault, _ := k.fault.Load().(marotte.KeyFault)
	return fault
}

// Sealer answers what seals and opens the secrets, and opens the key file the first time it can. It makes a file only
// while nothing is sealed yet, and answers no key of another installation, so neither a lost file nor a wrong one leads
// to secrets of two keys. The error is a sentence for the page. No save may be under way in the caller.
func (k *Keys) Sealer(ctx context.Context) (*sealed.Sealer, error) { return k.look(ctx, false) }

// BeginAnew is for a person who has given up the key from before: it makes a new one, or takes the one of another
// installation that lies there. What is saved stays, and opens again only with the old file.
func (k *Keys) BeginAnew(ctx context.Context) (*sealed.Sealer, error) { return k.look(ctx, true) }

// look finds out whether the key file fits what is saved. With anew one that does not is no fault.
func (k *Keys) look(ctx context.Context, anew bool) (*sealed.Sealer, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.held != nil && k.known {
		return k.fitting(anew)
	}
	ctx, cancel := context.WithTimeout(ctx, keyWait)
	defer cancel()
	if err := k.open(ctx); err != nil {
		return nil, err
	}
	there := k.held.Sealer().KeyIDs() != (sealed.KeyIDs{})
	fits, err := k.check(ctx)
	if misfit := k.misfit(&fits, err, there, anew); misfit != nil {
		return nil, misfit
	}
	if there && !fits.Foreign {
		k.settled(err == nil) // else the next caller asks again
		return k.fitting(anew)
	}
	return k.begin(ctx, there, anew)
}

// misfit is why there is no key: the store said fits of the file, or the error asked. The caller holds mu.
func (k *Keys) misfit(fits *sqlitestore.Key, asked error, there, anew bool) error {
	switch {
	case asked != nil && (anew || !there && !fits.Foreign):
		return k.unsure(there, fmt.Errorf("the store cannot say whether something in it needs the key file %s (%w)", k.path, asked))
	case anew:
		return nil
	case fits.Foreign:
		return k.refuse(marotte.KeyForeign, fmt.Errorf("the key file %s is that of another installation, and what is saved encrypted opens with no other than its own. Put the right file back", k.path))
	case !there && fits.Sealed > 0:
		return k.refuse(marotte.KeyMissing, fmt.Errorf("the key file %s is missing, and what is saved encrypted opens with no other. Put it back", k.path))
	}
	return nil // with asked still open, the key that is there may serve
}

// open reads the key file, unless held is it. The caller holds mu.
func (k *Keys) open(ctx context.Context) error {
	if k.held != nil {
		return nil
	}
	held, err := sealed.OpenKeyFile(ctx, k.path, sealed.WithLogger(slog.Default()))
	if err != nil {
		return fmt.Errorf("the key file %s cannot be used (%w)", k.path, err)
	}
	k.held = held
	return nil
}

// fitting answers the key that fits, which nobody has to replace. The caller holds mu.
func (k *Keys) fitting(anew bool) (*sealed.Sealer, error) {
	if anew {
		return nil, ErrKeyFits
	}
	return k.held.Sealer(), nil
}

// begin makes the key, unless one is there, and has the store know its name. The caller holds mu.
func (k *Keys) begin(ctx context.Context, there, anew bool) (*sealed.Sealer, error) {
	if !there {
		if err := k.held.Create(ctx); err != nil {
			return nil, k.refuse(k.Fault(), fmt.Errorf("the key file %s cannot be made (%w)", k.path, err))
		}
	}
	if err := k.ask(func(set *sqlitestore.Set) error { return set.NewKey(ctx, k.held.Sealer()) }); err != nil {
		if anew {
			return nil, k.refuse(k.Fault(), fmt.Errorf("the name of the key could not be saved (%w)", err))
		}
		slog.Warn("the store does not know the name of its new key yet", "error", err) // the next caller asks again
		return k.held.Sealer(), nil
	}
	k.settled(true)
	return k.held.Sealer(), nil
}

// settled takes note that held is the key to use, known when the store has said so. The caller holds mu.
func (k *Keys) settled(known bool) {
	k.known = known
	k.fault.Store(marotte.KeyFine)
}

// refuse lets go of the file, so that the next caller reads it anew. The caller holds mu.
func (k *Keys) refuse(fault marotte.KeyFault, err error) error {
	k.fault.Store(fault)
	held := k.held
	k.held = nil
	return errors.Join(err, held.Close())
}

// unsure keeps a key that may serve. The caller holds mu.
func (k *Keys) unsure(there bool, err error) error {
	if there {
		return err
	}
	return k.refuse(k.Fault(), err)
}

func (k *Keys) check(ctx context.Context) (fits sqlitestore.Key, err error) {
	err = k.ask(func(set *sqlitestore.Set) (err error) {
		fits, err = set.CheckKey(ctx, k.held.Sealer())
		return err
	})
	return fits, err
}

func (k *Keys) ask(fn func(*sqlitestore.Set) error) error {
	k.d.mu.RLock()
	defer k.d.mu.RUnlock()
	if k.d.set == nil {
		return k.d.setup.why
	}
	return fn(k.d.set)
}

// Sealed counts the rows with a sealed value, by table.
func (k *Keys) Sealed(ctx context.Context) (map[string]int, error) {
	rows := map[string]int{}
	err := k.d.setup.Read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		for i := range k.parts {
			where := map[string][]string{}
			for _, column := range k.parts[i].Sealed {
				table, name, _ := strings.Cut(column, ".")
				where[table] = append(where[table], name+" <> ''")
			}
			for table, any := range where {
				n, _, err := one(ctx, tx, "select count(*) from "+table+" where "+strings.Join(any, " or "))
				if err != nil {
					return err
				}
				rows[table] = int(n)
			}
		}
		return nil
	})
	return rows, err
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
	k.held, k.known = nil, false
	return err
}
