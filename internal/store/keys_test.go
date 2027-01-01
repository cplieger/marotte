package store

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/marotte"
)

// Two parts, one of them with two sealed columns.
var (
	partOne = sqlitestore.Part{
		Name: "one", Secret: []string{"ones.a", "ones.b"}, Sealed: []string{"ones.a", "ones.b"},
		Steps: []sqlitestore.Step{{SQL: `create table ones (id integer primary key, a text, b text) strict;`}},
	}
	partTwo = sqlitestore.Part{
		Name: "two", Secret: []string{"twos.c"}, Sealed: []string{"twos.c"},
		Steps: []sqlitestore.Step{{SQL: `create table twos (id integer primary key, c text) strict;`}},
	}
)

func openSetup(t *testing.T, dir string) *DB {
	t.Helper()
	d, err := Open(t.Context(), dir, "test", partOne, partTwo)
	if err == nil {
		err = d.Setup().Err()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close(context.Background()) })
	return d
}

func put(t *testing.T, d *DB, sql string) {
	t.Helper()
	if err := d.Setup().Save(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, sql)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func shut(t *testing.T, d *DB) {
	t.Helper()
	if err := d.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestKeys_OneKeyForEverybody(t *testing.T) {
	dir := t.TempDir()
	d := openSetup(t, dir)
	if id := d.Keys().ID(); id != "" {
		t.Errorf("before the first use the key is %q, want none", id)
	}
	seal, err := d.Keys().Sealer(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	text, err := seal.SealAtRest("a", []byte("made-up"))
	if err != nil {
		t.Fatal(err)
	}
	id := d.Keys().ID()
	shut(t, d)

	d = openSetup(t, dir)
	seal, err = d.Keys().Sealer(t.Context())
	if err != nil || d.Keys().ID() != id || id == "" {
		t.Fatalf("after a restart the key is %q (%v), want %q", d.Keys().ID(), err, id)
	}
	if got, _, err := seal.OpenAtRest("a", text); err != nil || string(got) != "made-up" {
		t.Errorf("the value opens as %q (%v)", got, err)
	}
}

func TestKeys_ALostFileIsNeverReplacedWhileSomethingIsSealed(t *testing.T) {
	for name, sql := range map[string]string{
		"the first column":  `insert into ones(a) values('sealed')`,
		"the second column": `insert into ones(b) values('sealed')`,
		"another part":      `insert into twos(c) values('sealed')`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			d := openSetup(t, dir)
			if _, err := d.Keys().Sealer(t.Context()); err != nil {
				t.Fatal(err)
			}
			put(t, d, sql)
			shut(t, d)
			path := filepath.Join(dir, keyPath)
			aside := filepath.Join(t.TempDir(), "key")
			if err := os.Rename(path, aside); err != nil {
				t.Fatal(err)
			}

			d = openSetup(t, dir)
			for range 2 {
				if _, err := d.Keys().Sealer(t.Context()); err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "missing") || d.Keys().Fault() != marotte.KeyMissing {
					t.Fatalf("Sealer = %v, fault %q; want the missing file by its name", err, d.Keys().Fault())
				}
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("a new key was made (%v), with which the saved value never opens", err)
			}
			if err := os.Rename(aside, path); err != nil {
				t.Fatal(err)
			}
			if _, err := d.Keys().Sealer(t.Context()); err != nil || d.Keys().Fault() != marotte.KeyFine {
				t.Errorf("Sealer once the file is back = %v, fault %q; want it without a restart", err, d.Keys().Fault())
			}
		})
	}
	t.Run("nothing is sealed any more", func(t *testing.T) {
		d := openSetup(t, t.TempDir())
		put(t, d, `insert into ones(id) values(1)`)
		if _, err := d.Keys().Sealer(t.Context()); err != nil {
			t.Errorf("Sealer = %v, want a new key: a row without a secret needs none", err)
		}
	})
}

// moved puts the key file of dir away, and answers its bytes.
func moved(t *testing.T, dir string) []byte {
	t.Helper()
	path := filepath.Join(dir, keyPath)
	key, err := os.ReadFile(path)
	if err == nil {
		err = os.Remove(path)
	}
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func putKey(t *testing.T, dir string, key []byte) {
	t.Helper()
	path := filepath.Join(dir, keyPath)
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, key, 0o600)); err != nil {
		t.Fatal(err)
	}
}

// sealedStore is the folder of a stopped store with a secret under its own key.
func sealedStore(t *testing.T) (dir string) {
	t.Helper()
	dir = t.TempDir()
	d := openSetup(t, dir)
	if _, err := d.Keys().Sealer(t.Context()); err != nil {
		t.Fatal(err)
	}
	put(t, d, `insert into ones(a, b) values('sealed', 'sealed')`)
	put(t, d, `insert into ones(a) values('')`)
	put(t, d, `insert into twos(c) values('sealed')`)
	shut(t, d)
	return dir
}

func TestKeys_AFileOfAnotherInstallationSealsNothing(t *testing.T) {
	dir := sealedStore(t)
	own, other := moved(t, dir), moved(t, sealedStore(t))
	putKey(t, dir, other) // ahead of the second start already

	d := openSetup(t, dir)
	for range 2 {
		if _, err := d.Keys().Sealer(t.Context()); err == nil || !strings.Contains(err.Error(), "another installation") || d.Keys().Fault() != marotte.KeyForeign {
			t.Fatalf("Sealer = %v, fault %q; want none of another installation", err, d.Keys().Fault())
		}
	}
	if n, err := d.Keys().Sealed(t.Context()); err != nil || !maps.Equal(n, map[string]int{"ones": 1, "twos": 1}) {
		t.Errorf("Sealed = %v (%v), want one row of each table", n, err)
	}
	putKey(t, dir, own)
	if _, err := d.Keys().Sealer(t.Context()); err != nil || d.Keys().Fault() != marotte.KeyFine {
		t.Errorf("Sealer with the right file = %v, fault %q", err, d.Keys().Fault())
	}
}

// A store that cannot say what it holds is not an empty one.
func TestKeys_NoNewKeyWhileTheStoreCannotBeAsked(t *testing.T) {
	dir := sealedStore(t)
	own := moved(t, dir)
	if err := os.WriteFile(filepath.Join(dir, DirName, ChatsFile+".db"), []byte("no database"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := openSetup(t, dir)
	for name, use := range map[string]func(context.Context) (*sealed.Sealer, error){"Sealer": d.Keys().Sealer, "BeginAnew": d.Keys().BeginAnew} {
		if _, err := use(t.Context()); err == nil {
			t.Errorf("%s made a key", name)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, keyPath)); !os.IsNotExist(err) {
		t.Errorf("the key file: %v, want none", err)
	}
	putKey(t, dir, moved(t, sealedStore(t)))
	if _, err := d.Keys().Sealer(t.Context()); err == nil || d.Keys().Fault() != marotte.KeyForeign {
		t.Errorf("with the file of another installation = %v, fault %q; want it told from the file that opens", err, d.Keys().Fault())
	}
	putKey(t, dir, own)
	if _, err := d.Keys().Sealer(t.Context()); err != nil || d.Keys().Fault() != marotte.KeyFine {
		t.Errorf("Sealer = %v, want the key that is there: what it opens is needed more than ever", err)
	}
}

// With marotte.db itself shut nobody counts what is sealed in it.
func TestKeys_NoNewKeyOverAShutSetup(t *testing.T) {
	dir := sealedStore(t)
	moved(t, dir)
	if err := os.WriteFile(filepath.Join(dir, DirName, setupFile+".db"), []byte("no database"), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := Open(t.Context(), dir, "test", partOne, partTwo)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(context.Background()) }()
	if _, err := d.Keys().Sealer(t.Context()); err == nil {
		t.Error("Sealer made a key")
	}
	if _, err := os.Stat(filepath.Join(dir, keyPath)); !os.IsNotExist(err) {
		t.Errorf("the key file: %v, want none", err)
	}
}

func TestKeys_BeginAnew(t *testing.T) {
	for name, there := range map[string]bool{"the file is missing": false, "it is of another installation": true} {
		t.Run(name, func(t *testing.T) {
			dir := sealedStore(t)
			own := moved(t, dir)
			if there {
				putKey(t, dir, moved(t, sealedStore(t)))
			}
			d := openSetup(t, dir)
			if _, err := d.Keys().Sealer(t.Context()); err == nil {
				t.Fatal("the fault is not there")
			}
			if _, err := d.Keys().BeginAnew(t.Context()); err != nil || d.Keys().Fault() != marotte.KeyFine {
				t.Fatalf("BeginAnew = %v, fault %q", err, d.Keys().Fault())
			}
			if _, err := d.Keys().BeginAnew(t.Context()); !errors.Is(err, ErrKeyFits) {
				t.Errorf("a second one = %v, want ErrKeyFits", err)
			}
			if n, err := d.Keys().Sealed(t.Context()); err != nil || n["ones"] != 1 {
				t.Errorf("Sealed = %v (%v), want what was saved still there", n, err)
			}
			id := d.Keys().ID()
			shut(t, d)
			d = openSetup(t, dir)
			if _, err := d.Keys().Sealer(t.Context()); err != nil || d.Keys().ID() != id {
				t.Errorf("at the next start = %v, key %q, want %q", err, d.Keys().ID(), id)
			}
			shut(t, d)
			putKey(t, dir, own)
			d = openSetup(t, dir)
			if _, err := d.Keys().Sealer(t.Context()); err != nil {
				t.Errorf("with the file of before, found again = %v, want it to count", err)
			}
		})
	}
}

func TestKeys_AFileThatIsNoKeyIsLeftAlone(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, keyPath)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := openSetup(t, dir)
	if _, err := d.Keys().Sealer(t.Context()); err == nil || !strings.Contains(err.Error(), path) {
		t.Errorf("Sealer = %v, want an error naming the file", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "not a key" {
		t.Error("the file was written over")
	}
}

// Whoever opens the key reads the file meanwhile, and closing it waits for them.
func TestClosingWhileTheKeyIsBeingOpened(t *testing.T) {
	// Not openSetup, whose own closing would wait for ever too.
	db, err := Open(t.Context(), t.TempDir(), "test", partOne)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = db.Keys().Sealer(t.Context()) // the end alone counts: the file may be closed by then
	}()
	for open := false; !open && db.keys.mu.TryLock(); runtime.Gosched() {
		open = db.keys.held != nil // it was too quick to be met on its way
		db.keys.mu.Unlock()
	}
	closed := make(chan error, 1)
	go func() { closed <- db.Close(context.Background()) }()
	select {
	case err := <-closed:
		if err != nil {
			t.Error(err)
		}
		<-done
	case <-time.After(10 * time.Second):
		t.Fatal("both wait for each other")
	}
}
