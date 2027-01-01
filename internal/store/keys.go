package store

import (
	"context"
	"errors"
	"fmt"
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

// keyWait bounds the wait for another program that holds the key file. A var for a test.
var keyWait = 10 * time.Second

// ErrKeyFits means that nobody has to begin with a new key.
var ErrKeyFits = errors.New("the key file is there and fits what is saved, so nothing was changed")

var errUnknown = errors.New("the store cannot say now")

// Keys is that key.
type Keys struct {
	d    *DB
	path string
	// parts are those of marotte.db, for Sealed.
	parts []sqlitestore.Part
	fault atomic.Pointer[keyFault]
	// file is nil until the store has said that it fits what is saved.
	file *sealed.KeyFile
	// at is the file that was found at path with that key, and gone since when none lies there any more.
	at   os.FileInfo
	gone time.Time
	mu   sync.Mutex
}

// keyFault is why there is no key. reason is for KeyUnusable, in words, and word its name; newer is for KeyOlder.
type keyFault struct {
	since, newer time.Time
	name         marotte.KeyFault
	reason, word string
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

// Newer is since when the store has had a later key than the one of the file, zero when that is the last.
func (k *Keys) Newer() (at time.Time) {
	if f := k.fault.Load(); f != nil {
		return f.newer
	}
	return at
}

// Sealer answers what seals and opens the secrets, once the store has said that it fits what is saved. It makes a file
// only while nothing is sealed yet and the store is not lost, and answers no key of another installation and none from
// before the last one, so neither a lost file nor a wrong one leads to secrets of two keys. The error is a sentence for
// the page. No save may be under way in the caller.
func (k *Keys) Sealer(ctx context.Context) (*sealed.Sealer, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.file == nil {
		if err := k.find(ctx, false); err != nil {
			return nil, err
		}
	}
	return k.file.Sealer(), nil
}

// BeginAnew is for a person who has given up the last key: it makes a new one, or takes the one that lies there. What is
// saved stays, and opens again only with its own file.
func (k *Keys) BeginAnew(ctx context.Context) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.file != nil {
		return ErrKeyFits
	}
	return k.find(ctx, true)
}

// find asks the store about the key file and opens it once it fits, or with anew all the same, where a file that fits is
// ErrKeyFits. The first look writes nothing, so whoever puts the right file in its place meanwhile loses nothing. It goes
// on when the caller leaves, as a page that is closed: what is half done would say something wrong of the file. The
// caller holds mu.
func (k *Keys) find(ctx context.Context, anew bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), keyWait)
	defer cancel()
	there, err := readKey(ctx, k.path)
	if err != nil && !errors.Is(err, sealed.ErrNoKey) {
		return k.unusable(err)
	}
	wrong := k.misfit(ctx, there)
	if wrong != nil && (!anew || errors.Is(wrong, errUnknown)) {
		return wrong
	}
	if err := k.take(ctx, there.KeyIDs(), wrong != nil); err != nil {
		return err
	}
	if anew && wrong == nil && there.KeyIDs() != (sealed.KeyIDs{}) {
		return ErrKeyFits
	}
	return nil
}

// readKey looks which key lies at path, and writes nothing.
func readKey(ctx context.Context, path string) (*sealed.Opener, error) {
	return sealed.OpenKeyFileReadOnly(ctx, path, sealed.WithLogger(slog.New(slog.DiscardHandler)))
}

// take opens the key file for good, where the look found the key is, and makes it when there was none. With begin, or a
// key just made, the store begins with it.
func (k *Keys) take(ctx context.Context, is sealed.KeyIDs, begin bool) (err error) {
	file, err := sealed.OpenKeyFile(ctx, k.path, sealed.WithLogger(slog.Default()))
	if err != nil {
		return k.unusable(err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, file.Close())
		}
	}()
	if file.Sealer().KeyIDs() != is {
		return fmt.Errorf("the key file %s was replaced just now. Try again", k.path)
	}
	if is == (sealed.KeyIDs{}) {
		if k.d.Lost() { // the data that is gone can come back, and opens with no other key than its own
			return k.unknown(sqlitestore.ErrLost)
		}
		begin = true
		if err := file.Create(ctx); err != nil {
			return k.unusable(err)
		}
	}
	if begin {
		if err := k.ask(func(set *sqlitestore.Set) error { return set.NewKey(ctx, file.Sealer()) }); err != nil {
			return k.unknown(err)
		}
	}
	k.file = file
	k.fault.Store(nil)
	return nil
}

// misfit is why the key of there does not fit what is saved, nil when it does and errUnknown while the store cannot say.
func (k *Keys) misfit(ctx context.Context, there *sealed.Opener) error {
	var fits sqlitestore.Key
	err := k.ask(func(set *sqlitestore.Set) (err error) {
		fits, err = set.CheckKey(ctx, there)
		return err
	})
	switch {
	case fits.Foreign:
		return k.refuse(keyFault{name: marotte.KeyForeign}, "is that of another installation, and what is saved encrypted opens with no other than its own. Put the right file back")
	case !fits.Newer.IsZero():
		return k.refuse(keyFault{name: marotte.KeyOlder, newer: fits.Newer}, "is one from before, and what was saved encrypted since "+fits.Newer.Format(time.DateOnly)+" opens only with a later one. Put that one back")
	case err != nil:
		return k.unknown(err)
	case fits.Sealed > 0 && there.KeyIDs() == sealed.KeyIDs{}:
		return k.refuse(keyFault{name: marotte.KeyMissing}, "is missing, and what is saved encrypted opens with no other. Put it back")
	}
	return nil
}

// unknown is no fault of the key file.
func (k *Keys) unknown(err error) error {
	return fmt.Errorf("%w whether the key file %s fits what is saved (%w)", errUnknown, k.path, err)
}

// unusable is the fault of a file that the library cannot open or make.
func (k *Keys) unusable(err error) error {
	dir := filepath.Dir(k.path)
	away := ". When the right file is lost for good, move this one away: then you can begin with a new key"
	help := "Check the disk, and that marotte can write in the folder " + dir
	switch why := sealed.UnusableReason(err); {
	case why == "damaged":
		help = "Put the right file in its place" + away
	case why == "wrong_owner", why == "no_access":
		help = fmt.Sprintf("Give the folder to marotte's user, on the server: docker compose exec -u 0 marotte sh -c 'chown -R %d %s && chmod -R u+rwX %s'", os.Geteuid(), dir, dir)
	case errors.Is(err, sealed.ErrKeyFileInUse):
		help = "Another program holds it. Stop that program"
	case errors.Is(err, sealed.ErrUnsafeKeyFile):
		help = "Put the file itself in its place" + away
	}
	why := strings.TrimPrefix(err.Error(), "sealed: ")
	reason := strings.ToUpper(why[:1]) + why[1:] + ". " + help
	return k.refuse(keyFault{name: marotte.KeyUnusable, reason: reason, word: sealed.UnusableReason(err)}, "cannot be used. "+reason)
}

// refuse says what is wrong with the key file.
func (k *Keys) refuse(f keyFault, says string) error {
	f.since = time.Now()
	if was := k.fault.Load(); was != nil && was.name == f.name {
		f.since = was.since
	}
	k.fault.Store(&f)
	return &keyRefusedError{fault: f.name, says: "the key file " + k.path + " " + says}
}

// ask runs fn over the store. A fault of chats.db alone does not count, since nothing in it is sealed.
func (k *Keys) ask(fn func(*sqlitestore.Set) error) error {
	k.d.mu.RLock()
	set, why := k.d.set, k.d.setup.why
	k.d.mu.RUnlock() // as in DB.Conditions
	if set == nil {
		return why
	}
	err := fn(set)
	if _, chats := set.DB(ChatsFile); chats != nil && only(err, chats) {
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
	if k.file == nil {
		return ""
	}
	return k.file.Sealer().KeyIDs().Current
}

func (k *Keys) close() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	file := k.file
	k.file = nil
	if file == nil {
		return nil
	}
	return file.Close()
}
