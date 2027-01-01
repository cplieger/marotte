package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/marotte/internal/conditions"
)

// standing are the codes that d and its key have, each as "code id", or "code!" when it makes the container red.
func standing(t *testing.T, d *DB) (all, unasked []string) {
	t.Helper()
	for _, look := range []conditions.Look{d.Conditions, d.Keys().Conditions} {
		wrong, open, _ := look(t.Context())
		for _, c := range wrong {
			if err := conditions.Codes.Check(c); err != nil {
				t.Error(err)
			}
			if c.Code == sqlitestore.CondDiskLow {
				continue // the disk of the test
			}
			name := c.Code
			if c.Unhealthy {
				name += "!"
			}
			if c.ID != "" {
				name += " " + c.ID
			}
			all = append(all, name)
		}
		unasked = append(unasked, open...)
	}
	return all, unasked
}

// openAny is openSetup for a store that may be shut.
func openAny(t *testing.T, dir string) *DB {
	t.Helper()
	d, err := Open(t.Context(), dir, "test", partOne, partTwo)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close(context.Background()) })
	return d
}

func TestConditions(t *testing.T) {
	want := func(t *testing.T, d *DB, want ...string) {
		t.Helper()
		if got, _ := standing(t, d); !slices.Equal(got, want) {
			t.Errorf("wrong is %q, want %q", got, want)
		}
	}
	t.Run("nothing", func(t *testing.T) { want(t, openSetup(t, t.TempDir())) })

	t.Run("a damaged file", func(t *testing.T) {
		dir := t.TempDir()
		d := openSetup(t, dir)
		for i := range 300 {
			if err := d.PutHead(t.Context(), fmt.Sprint("c-", i), 1, fmt.Appendf(nil, `{"name":"%0300d"}`, i)); err != nil {
				t.Fatal(err)
			}
		}
		shut(t, d)
		path := filepath.Join(dir, DirName, ChatsFile+".db")
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		size, _ := f.Seek(0, 2)
		_, err = f.WriteAt(bytes.Repeat([]byte("damage"), 2048), size/2)
		if err := errors.Join(err, f.Close()); err != nil {
			t.Fatal(err)
		}
		d = openSetup(t, dir)
		if _, err := d.chats.db.Check(t.Context()); !errors.Is(err, sqlitestore.ErrDamaged) {
			t.Fatalf("Check = %v, want the damage found", err)
		}
		want(t, d, sqlitestore.CondDamaged+" "+ChatsFile)
		shut(t, d)
		want(t, openSetup(t, dir), sqlitestore.CondDamaged+" "+ChatsFile)
	})

	t.Run("the folder goes away while it runs", func(t *testing.T) {
		dir := t.TempDir()
		d := openSetup(t, dir)
		live, away := filepath.Join(dir, DirName), filepath.Join(dir, "away")
		if err := os.Rename(live, away); err != nil {
			t.Fatal(err)
		}
		want(t, d, sqlitestore.CondGone+"! "+ChatsFile, sqlitestore.CondGone+"! "+setupFile)
		if err := d.PutHead(t.Context(), "c-1", 1, []byte(`{}`)); err == nil {
			t.Error("a save while the folder is away says it landed")
		}
		if _, err := os.Lstat(live); !os.IsNotExist(err) {
			t.Fatalf("an empty store lies in the place of the one that is away (%v)", err)
		}
		want(t, d, sqlitestore.CondGone+"! "+ChatsFile, sqlitestore.CondGone+"! "+setupFile)
		if err := os.Rename(away, live); err != nil {
			t.Fatal(err)
		}
		want(t, d)
		if err := d.PutHead(t.Context(), "c-1", 1, []byte(`{}`)); err != nil {
			t.Errorf("a save once the folder is back = %v", err)
		}
	})

	t.Run("a loss, and the key with it", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, madeFile), []byte("2026-01-01T00:00:00Z"), 0o600); err != nil {
			t.Fatal(err)
		}
		want(t, openAny(t, dir), sqlitestore.CondLost+"! "+ChatsFile, sqlitestore.CondLost+"! "+setupFile)
	})

	t.Run("a file that does not open", func(t *testing.T) {
		dir := t.TempDir()
		shut(t, openSetup(t, dir))
		if err := os.Remove(filepath.Join(dir, DirName, setupFile+".db")); err != nil {
			t.Fatal(err)
		}
		d := openAny(t, dir)
		if got, unasked := standing(t, d); got != nil || !slices.Contains(unasked, sqlitestore.CondGone) {
			t.Errorf("wrong is %q, unasked %q; want nothing known of it", got, unasked)
		}
		if _, unasked, _ := d.Setup().Unconfirmed(t.Context()); !slices.Contains(unasked, settingsapi.CondUnconfirmed) {
			t.Errorf("unasked is %q, want %s", unasked, settingsapi.CondUnconfirmed)
		}
	})

	t.Run("the key file", func(t *testing.T) {
		dir := t.TempDir()
		d := openSetup(t, dir)
		if _, err := d.Keys().Sealer(t.Context()); err != nil {
			t.Fatal(err)
		}
		put(t, d, `insert into ones(a, b) values('made-up', 'made-up')`)
		path, aside := filepath.Join(dir, keyPath), filepath.Join(t.TempDir(), "key")
		if err := os.Rename(path, aside); err != nil {
			t.Fatal(err)
		}
		want(t, d, health.KeyFileGone().Name)
		shut(t, d)
		d = openSetup(t, dir)
		_, _ = d.Keys().Sealer(t.Context())
		want(t, d, health.KeyFileMissing().Name)
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		_, _ = d.Keys().Sealer(t.Context())
		want(t, d, health.KeyFileUnusable().Name)
		if err := os.Rename(aside, path); err != nil {
			t.Fatal(err)
		}
		_, _ = d.Keys().Sealer(t.Context())
		want(t, d)
	})
}
