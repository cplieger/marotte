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
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/storetest"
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
	replaceKey(t, dir, own)
	if _, err := d.Keys().Sealer(t.Context()); err != nil || d.Keys().Fault() != marotte.KeyFine {
		t.Errorf("Sealer with the right file = %v, fault %q", err, d.Keys().Fault())
	}
}

// Nothing is sealed in chats.db, so a damaged one is no reason to shut the sign-ins.
func TestKeys_GoesByWhatMarotteDBSays(t *testing.T) {
	dir := sealedStore(t)
	own, other := moved(t, dir), moved(t, sealedStore(t))
	if err := os.WriteFile(filepath.Join(dir, DirName, ChatsFile+".db"), []byte("no database"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := openSetup(t, dir)
	for _, step := range []struct {
		key  []byte
		want marotte.KeyFault
	}{{nil, marotte.KeyMissing}, {other, marotte.KeyForeign}, {own, marotte.KeyFine}} {
		if step.key != nil {
			replaceKey(t, dir, step.key)
		}
		if _, err := d.Keys().Sealer(t.Context()); (err == nil) != (step.want == marotte.KeyFine) || d.Keys().Fault() != step.want {
			t.Errorf("Sealer = %v, fault %q; want %q", err, d.Keys().Fault(), step.want)
		}
	}
}

// replaceKey puts another key file in the place of the one in dir, as mv does.
func replaceKey(t *testing.T, dir string, key []byte) {
	t.Helper()
	path := filepath.Join(dir, keyPath)
	if err := errors.Join(os.WriteFile(path+".new", key, 0o600), os.Rename(path+".new", path)); err != nil {
		t.Fatal(err)
	}
}

// Nobody seals with a key that the store has not checked, or a new one whose name it does not have.
func TestKeys_CountsOnlyOnceTheStoreSaidSo(t *testing.T) {
	t.Run("a key file is there", func(t *testing.T) {
		dir := sealedStore(t)
		replaceKey(t, dir, moved(t, sealedStore(t)))
		d := openSetup(t, dir)
		set := d.set
		d.set, d.setup.why = nil, sqlitestore.ErrBusy
		if seal, err := d.Keys().Sealer(t.Context()); err == nil || seal != nil || d.Keys().Fault() != marotte.KeyFine || d.Keys().ID() != "" {
			t.Errorf("Sealer = %v, %v, fault %q; want no key, and no fault of the key file", seal, err, d.Keys().Fault())
		}
		d.set, d.setup.why = set, nil
		if _, err := d.Keys().Sealer(t.Context()); err == nil || d.Keys().Fault() != marotte.KeyForeign {
			t.Errorf("Sealer once the store answers = %v, fault %q; want the foreign file told", err, d.Keys().Fault())
		}
	})
	t.Run("the right one comes while the store is busy", func(t *testing.T) {
		dir := sealedStore(t)
		own := moved(t, dir)
		putKey(t, dir, moved(t, sealedStore(t)))
		d := openSetup(t, dir)
		set := d.set
		d.set, d.setup.why = nil, sqlitestore.ErrBusy
		if _, err := d.Keys().Sealer(t.Context()); err == nil {
			t.Error("Sealer = nil while the store is busy")
		}
		d.set, d.setup.why = set, nil
		replaceKey(t, dir, own)
		if _, err := d.Keys().Sealer(t.Context()); err != nil {
			t.Errorf("Sealer = %v, want the file that lies there now", err)
		}
	})
	t.Run("a new one", func(t *testing.T) {
		d := openSetup(t, t.TempDir())
		undo := storetest.RefuseSaves(t, d.setup.db, errors.New("the disk is full"))
		if seal, err := d.Keys().Sealer(t.Context()); err == nil || seal != nil {
			t.Errorf("Sealer = %v, %v; want none before its name is saved", seal, err)
		}
		undo()
		if _, err := d.Keys().Sealer(t.Context()); err != nil {
			t.Errorf("Sealer with room again = %v", err)
		}
	})
}

// A look writes nothing and takes no lease, so whoever puts the right file there meanwhile loses nothing.
func TestKeys_ALookLeavesAFileThatDoesNotFitAlone(t *testing.T) {
	dir := sealedStore(t)
	moved(t, dir)
	putKey(t, dir, moved(t, sealedStore(t)))
	d := openSetup(t, dir)
	was, err := os.Stat(filepath.Join(dir, keyPath))
	if err = errors.Join(err, os.Remove(filepath.Join(dir, keyPath)+".lock")); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Keys().Sealer(t.Context()); err == nil || d.Keys().Fault() != marotte.KeyForeign {
		t.Fatalf("Sealer = %v, want the foreign file told", err)
	}
	all, err := os.ReadDir(filepath.Dir(filepath.Join(dir, keyPath)))
	if now, statErr := os.Stat(filepath.Join(dir, keyPath)); statErr != nil || !os.SameFile(was, now) || !was.ModTime().Equal(now.ModTime()) || err != nil || len(all) != 1 {
		t.Errorf("the look wrote: %v (%v, %v)", all, err, statErr)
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
			if err := d.Keys().BeginAnew(t.Context()); err != nil || d.Keys().Fault() != marotte.KeyFine {
				t.Fatalf("BeginAnew = %v, fault %q", err, d.Keys().Fault())
			}
			if err := d.Keys().BeginAnew(t.Context()); !errors.Is(err, ErrKeyFits) {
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
			day := time.Now().Format(time.DateOnly)
			if _, err := d.Keys().Sealer(t.Context()); err == nil || !strings.Contains(err.Error(), day) || d.Keys().Fault() != marotte.KeyOlder || time.Since(d.Keys().Newer()) > time.Hour {
				t.Errorf("with the file of before, found again = %v, fault %q of %v; want the later one missed by its day", err, d.Keys().Fault(), d.Keys().Newer())
			}
			if err := d.Keys().BeginAnew(t.Context()); err != nil || !d.Keys().Newer().IsZero() {
				t.Errorf("going on with it = %v", err)
			}
			if _, err := d.Keys().Sealer(t.Context()); err != nil {
				t.Errorf("Sealer after that = %v", err)
			}
		})
	}
}

// Found again at the very next start, the first key file still counts as one from before, though no start has seen both.
func TestKeys_TheFirstFileIsFoundAgainRightAfterTheNewKey(t *testing.T) {
	dir := sealedStore(t)
	first := moved(t, dir)
	d := openSetup(t, dir)
	if err := d.Keys().BeginAnew(t.Context()); err != nil {
		t.Fatal(err)
	}
	put(t, d, `insert into twos(c) values('sealed with the new one')`)
	shut(t, d)
	replaceKey(t, dir, first)
	d = openSetup(t, dir)
	if _, err := d.Keys().Sealer(t.Context()); err == nil || d.Keys().Fault() != marotte.KeyOlder {
		t.Errorf("Sealer = %v, fault %q; want the later key missed", err, d.Keys().Fault())
	}
}

// A file that is there and no good is a fault of its own, with what to do about it.
func TestKeys_AFileThatCannotBeUsed(t *testing.T) {
	for name, tc := range map[string]struct {
		spoil func(path string) error
		says  string
	}{
		"empty":    {func(path string) error { return os.WriteFile(path, nil, 0o600) }, "Not a key file this release reads"},
		"no key":   {func(path string) error { return os.WriteFile(path, []byte("not a key"), 0o600) }, "Not a key file this release reads"},
		"a link":   {func(path string) error { return os.Symlink("/dev/null", path) }, "a symlink"},
		"a folder": {func(path string) error { return os.Mkdir(path, 0o700) }, "not a regular file"},
		"not ours": {func(path string) error {
			return errors.Join(os.WriteFile(path, []byte("x"), 0o600), os.Chown(path, 12345, -1))
		}, "docker compose exec -u 0 marotte sh -c 'chown -R "},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "not ours" && os.Geteuid() != 0 {
				t.Skip("only root gives a file away")
			}
			dir := sealedStore(t)
			own := moved(t, dir)
			path := filepath.Join(dir, keyPath)
			if err := tc.spoil(path); err != nil {
				t.Fatal(err)
			}
			was, _ := os.Lstat(path)
			d := openSetup(t, dir)
			sealer := func(ctx context.Context) error { _, err := d.Keys().Sealer(ctx); return err }
			for who, use := range map[string]func(context.Context) error{"Sealer": sealer, "BeginAnew": d.Keys().BeginAnew} {
				err := use(t.Context())
				if err == nil || !strings.Contains(err.Error(), path) || d.Keys().Fault() != marotte.KeyUnusable || !strings.Contains(d.Keys().Reason(), tc.says) {
					t.Errorf("%s = %v, fault %q, reason %q; want %q", who, err, d.Keys().Fault(), d.Keys().Reason(), tc.says)
				}
				if away := strings.Contains(err.Error(), "move this one away"); away == (name == "not ours") {
					t.Errorf("%s = %v; the way to a new key is for a file that is no key alone", who, err)
				}
			}
			if now, err := os.Lstat(path); err != nil || !os.SameFile(was, now) {
				t.Errorf("the file was written over (%v)", err)
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if _, _ = d.Keys().Sealer(t.Context()); d.Keys().Fault() != marotte.KeyMissing || d.Keys().Reason() != "" {
				t.Errorf("with it gone: fault %q, reason %q", d.Keys().Fault(), d.Keys().Reason())
			}
			putKey(t, dir, own)
			if _, err := d.Keys().Sealer(t.Context()); err != nil {
				t.Errorf("Sealer with the right file = %v", err)
			}
		})
	}
}

// That another program holds it is no fault of the file.
func TestKeys_AFileThatAnotherProgramHolds(t *testing.T) {
	dir := sealedStore(t)
	d := openSetup(t, dir)
	wait := keyWait
	keyWait = 50 * time.Millisecond
	t.Cleanup(func() { keyWait = wait })
	held, err := sealed.OpenKeyFile(t.Context(), d.Keys().Path())
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Keys().BeginAnew(t.Context()); err == nil || !strings.Contains(err.Error(), "Stop that program") || strings.Contains(err.Error(), "move this one away") {
		t.Errorf("BeginAnew = %v, want the other program told alone", err)
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	if err := d.Keys().BeginAnew(t.Context()); !errors.Is(err, ErrKeyFits) {
		t.Errorf("BeginAnew once it is free = %v, want ErrKeyFits", err)
	}
	if _, err := d.Keys().Sealer(t.Context()); err != nil {
		t.Error(err)
	}
}

// The names are those of health, for whoever reads /healthz of each app.
func TestKeyFault_HasTheNamesOfHealth(t *testing.T) {
	for fault, code := range map[marotte.KeyFault]health.Code{
		marotte.KeyMissing: health.KeyFileMissing(), marotte.KeyForeign: health.KeyFileForeign(),
		marotte.KeyOlder: health.KeyFileOlder(), marotte.KeyUnusable: health.KeyFileUnusable(),
	} {
		if string(fault) != code.Name {
			t.Errorf("%q, want %q", fault, code.Name)
		}
	}
}

// Whoever asks may be gone before the answer, as a page that was closed, and that says nothing of the file.
func TestKeys_AnAskerWhoLeavesIsNoFault(t *testing.T) {
	d := openSetup(t, sealedStore(t))
	ctx, leave := context.WithCancel(t.Context())
	leave()
	if _, err := d.Keys().Sealer(ctx); err != nil || d.Keys().Fault() != marotte.KeyFine {
		t.Errorf("Sealer = %v, fault %q", err, d.Keys().Fault())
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
		open = db.keys.file != nil // it was too quick to be met on its way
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
