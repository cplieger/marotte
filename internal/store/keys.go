package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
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
	path string
	// parts are those of marotte.db, for Sealed.
	parts []sqlitestore.Part
	fault atomic.Pointer[keyFault]
	// file is open. It serves nobody before the store has said that it fits what is saved.
	file *sealed.KeyFile
	fits bool
	// seen is the file that was opened last, as it lay there then.
	seen os.FileInfo
	mu   sync.Mutex
}

// keyFault is why there is no key. reason is for KeyUnusable, in words.
type keyFault struct {
	name   marotte.KeyFault
	err    error
	reason string
}

// Keys is the key every secret in marotte.db is sealed with.
func (d *DB) Keys() *Keys { return &d.keys }

// Path is where the key file has to be.
func (k *Keys) Path() string { return k.path }

// Fault says what is wrong with the key file, as the last look found it. It reads memory alone, as Reason does.
func (k *Keys) Fault() marotte.KeyFault {
	if f := k.fault.Load(); f != nil {
		return f.name
	}
	return marotte.KeyFine
}

// Reason is what is wrong with a file that cannot be used, and what helps.
func (k *Keys) Reason() string {
	if f := k.fault.Load(); f != nil {
		return f.reason
	}
	return ""
}

// Sealer answers what seals and opens the secrets, once the store has said that it fits what is saved. It makes a file
// only while nothing is sealed yet, and answers no key of another installation, so neither a lost file nor a wrong one
// leads to secrets of two keys. The error is a sentence for the page. No save may be under way in the caller.
func (k *Keys) Sealer(ctx context.Context) (*sealed.Sealer, error) { return k.look(ctx, false) }

// BeginAnew is for a person who has given up the key from before: it makes a new one, or takes the one of another
// installation that lies there. What is saved stays, and opens again only with the old file.
func (k *Keys) BeginAnew(ctx context.Context) (*sealed.Sealer, error) { return k.look(ctx, true) }

// look finds out whether the key file fits what is saved. With anew one that does not is no fault. It goes on when the
// caller leaves, as a page that is closed: what is half done would say something wrong of the file.
func (k *Keys) look(ctx context.Context, anew bool) (*sealed.Sealer, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	fitted := k.fits
	if !fitted {
		limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), keyWait)
		defer cancel()
		var err error
		if fitted, err = k.find(limited, anew); err != nil {
			return nil, err
		}
	}
	if anew && fitted {
		return nil, ErrKeyFits
	}
	return k.file.Sealer(), nil
}

// find opens the key file and asks the store about it. fitted is false for a key that is new to the store. The caller
// holds mu.
func (k *Keys) find(ctx context.Context, anew bool) (fitted bool, err error) {
	if shut := k.open(ctx, anew); shut != nil {
		return false, shut
	}
	there := k.file.Sealer().KeyIDs() != (sealed.KeyIDs{})
	var fits sqlitestore.Key
	err = k.ask(func(set *sqlitestore.Set) (err error) {
		fits, err = set.CheckKey(ctx, k.file.Sealer())
		return err
	})
	switch {
	case err != nil:
	case fits.Foreign && !anew:
		return false, k.refuse(marotte.KeyForeign, "", fmt.Errorf("the key file %s is that of another installation, and what is saved encrypted opens with no other than its own. Put the right file back", k.path))
	case fits.Sealed > 0 && !there && !anew:
		return false, k.refuse(marotte.KeyMissing, "", fmt.Errorf("the key file %s is missing, and what is saved encrypted opens with no other. Put it back", k.path))
	case !there:
		if err = k.file.Create(ctx); err != nil {
			return false, k.unusable(err)
		}
		fallthrough
	default:
		err = k.ask(func(set *sqlitestore.Set) error { return set.NewKey(ctx, k.file.Sealer()) })
	}
	if err != nil {
		if !there {
			err = errors.Join(err, k.drop())
		}
		return false, fmt.Errorf("the store cannot say now whether the key file %s fits what is saved (%w)", k.path, err)
	}
	k.fits = true
	k.fault.Store(nil)
	return there && !fits.Foreign, nil
}

// open opens the file, unless it is open. The library writes back what it opens, so a foreign file is not opened a second
// time: the right one could come in between. The caller holds mu.
func (k *Keys) open(ctx context.Context, anew bool) (err error) {
	if k.unchanged() {
		if k.file != nil {
			return nil
		}
		if k.Fault() == marotte.KeyForeign && !anew {
			return k.fault.Load().err
		}
	}
	err = k.drop()
	if err == nil {
		k.file, err = sealed.OpenKeyFile(ctx, k.path, sealed.WithLogger(slog.Default()))
	}
	if err == nil {
		k.seen, _ = os.Lstat(k.path) // as the library has written it again
		return nil
	}
	k.seen, err = nil, k.unusable(err)
	if anew {
		err = fmt.Errorf("%w. To begin with a new key, move the file away first", err)
	}
	return err
}

// unchanged reports whether the file of the last open still lies there. The caller holds mu.
func (k *Keys) unchanged() bool {
	now, err := os.Lstat(k.path)
	return err == nil && k.seen != nil && os.SameFile(now, k.seen) && now.Size() == k.seen.Size() && now.ModTime().Equal(k.seen.ModTime())
}

// unusable is the fault of a file that the library cannot open or make. The caller holds mu.
func (k *Keys) unusable(err error) error {
	dir := filepath.Dir(k.path)
	help := "Check the disk, and that marotte can write in the folder " + dir
	switch {
	case errors.Is(err, sealed.ErrKeyFileInUse):
		help = "Another program holds it. Stop that program"
	case errors.Is(err, sealed.ErrKeyFileFormat):
		help = "Put the right file in its place"
	case errors.Is(err, sealed.ErrUnsafeKeyFile), errors.Is(err, fs.ErrPermission):
		help = fmt.Sprintf("It has to be the file itself, and belong to marotte's user. On the server, run: chown -R %d %s && chmod -R u+rwX %s", os.Geteuid(), dir, dir)
	}
	why := strings.TrimPrefix(err.Error(), "sealed: ")
	reason := strings.ToUpper(why[:1]) + why[1:] + ". " + help
	return k.refuse(marotte.KeyUnusable, reason, fmt.Errorf("the key file %s cannot be used. %s", k.path, reason))
}

// refuse says what is wrong and lets go of the file. The caller holds mu.
func (k *Keys) refuse(name marotte.KeyFault, reason string, err error) error {
	err = errors.Join(err, k.drop())
	k.fault.Store(&keyFault{name: name, err: err, reason: reason})
	return err
}

// drop closes the file. The caller holds mu.
func (k *Keys) drop() error {
	file := k.file
	k.file, k.fits = nil, false
	if file == nil {
		return nil
	}
	return file.Close()
}

// ask runs fn over the store. A fault of chats.db alone does not count, since nothing in it is sealed.
func (k *Keys) ask(fn func(*sqlitestore.Set) error) error {
	k.d.mu.RLock()
	defer k.d.mu.RUnlock()
	if k.d.set == nil {
		return k.d.setup.why
	}
	err := fn(k.d.set)
	if _, chats := k.d.set.DB(ChatsFile); chats != nil && only(err, chats) {
		return nil
	}
	return err
}

// only reports whether err is part and nothing else.
func only(err, part error) bool {
	all, joined := err.(interface{ Unwrap() []error })
	return err == part || joined && !slices.ContainsFunc(all.Unwrap(), func(e error) bool { return !only(e, part) })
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
	if !k.fits {
		return ""
	}
	return k.file.Sealer().KeyIDs().Current
}

func (k *Keys) close() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.drop()
}
