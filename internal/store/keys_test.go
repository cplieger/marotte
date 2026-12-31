package store

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/sqlitestore"
)

// Two parts, one of them with two sealed columns.
var (
	partOne = sqlitestore.Part{
		Name: "one", Secret: []string{"ones.a", "ones.b"},
		Steps: []sqlitestore.Step{{SQL: `create table ones (id integer primary key, a text, b text) strict;`}},
	}
	partTwo = sqlitestore.Part{
		Name: "two", Secret: []string{"twos.c"},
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
				if _, err := d.Keys().Sealer(t.Context()); err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "missing") {
					t.Fatalf("Sealer = %v, want the missing file by its name", err)
				}
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("a new key was made (%v), with which the saved value never opens", err)
			}
			if err := os.Rename(aside, path); err != nil {
				t.Fatal(err)
			}
			if _, err := d.Keys().Sealer(t.Context()); err != nil {
				t.Errorf("Sealer once the file is back = %v, want it without a restart", err)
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
