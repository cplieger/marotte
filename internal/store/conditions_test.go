package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/go/sqlitestore/storetest"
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
			if why, ok := c.Facts.Text("reason"); ok {
				name += " " + why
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
		d := openAny(t, dir)
		for name, ask := range map[string]func() error{
			"Sealer":    func() error { _, err := d.Keys().Sealer(t.Context()); return err },
			"BeginAnew": func() error { return d.Keys().BeginAnew(t.Context()) },
		} {
			if err := ask(); !errors.Is(err, errUnknown) || !errors.Is(err, sqlitestore.ErrLost) {
				t.Errorf("%s = %v, want that nobody can tell while the data is gone", name, err)
			}
		}
		if _, err := os.Lstat(filepath.Join(dir, keyPath)); !os.IsNotExist(err) {
			t.Errorf("a key file was made (%v)", err)
		}
		want(t, d, sqlitestore.CondLost+"! "+ChatsFile, sqlitestore.CondLost+"! "+setupFile)
	})

	const shutChats, shutSetup = sqlitestore.CondUnreadable + "! " + ChatsFile, sqlitestore.CondUnreadable + "! " + setupFile
	both := func(why string) []string { return []string{shutChats + why, shutSetup + why} }
	for name, tc := range map[string]struct {
		hurt func(live string) error
		want []string
	}{
		"one file missing at the start": {func(live string) error { return os.Remove(filepath.Join(live, setupFile+".db")) }, []string{shutSetup + " missing"}},
		"one file damaged at the start": {func(live string) error {
			return os.WriteFile(filepath.Join(live, ChatsFile+".db"), bytes.Repeat([]byte("no database "), 400), 0o600)
		}, []string{shutChats + " damaged"}},
		"no folder behind a link": {func(live string) error {
			return errors.Join(os.Rename(live, live+"-away"), os.Symlink(live+"-nowhere", live))
		}, both(" other")},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			shut(t, openSetup(t, dir))
			if err := tc.hurt(filepath.Join(dir, DirName)); err != nil {
				t.Fatal(err)
			}
			d := openAny(t, dir)
			want(t, d, tc.want...)
			_, unasked := standing(t, d)
			if d.Setup().Err() != nil {
				_, more, _ := d.Setup().Unconfirmed(t.Context())
				unasked = append(unasked, more...)
			}
			if len(unasked) != 0 {
				t.Errorf("unasked is %q, want nothing: what is shut says so itself", unasked)
			}
		})
	}

	t.Run("both files shut while it runs, also once the disk is back", func(t *testing.T) {
		dir := t.TempDir()
		d := openSetup(t, dir)
		live, away := filepath.Join(dir, DirName), filepath.Join(dir, "away")
		storetest.LoseTrack(t, d.chats.db, storetest.Stored)
		_ = d.chats.db.Save(t.Context(), func(context.Context, *sqlitestore.Tx) error { return nil })
		if err := os.Rename(live, away); err != nil {
			t.Fatal(err)
		}
		if err := d.PutHead(t.Context(), "c-1", 1, []byte(`{}`)); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("PutHead = %v, want ErrUnavailable", err)
		}
		want(t, d, both(" missing")...)
		if err := os.Rename(away, live); err != nil {
			t.Fatal(err)
		}
		want(t, d, both(" missing")...)
	})

	// What is known goes by the code alone, so a code that one file leaves open would keep the other's.
	t.Run("the other file is back while one is shut", func(t *testing.T) {
		dir := t.TempDir()
		shut(t, openSetup(t, dir))
		live, away := filepath.Join(dir, DirName), filepath.Join(dir, "away")
		if err := os.Remove(filepath.Join(live, ChatsFile+".db")); err != nil {
			t.Fatal(err)
		}
		w := conditions.NewWatch(nil, openAny(t, dir).Conditions)
		look := func(want ...string) {
			t.Helper()
			w.Again(t.Context())
			all, _ := w.Now()
			var got []string
			for _, c := range all {
				if c.Code != sqlitestore.CondDiskLow { // the disk of the test
					got = append(got, c.Code+"! "+c.ID)
				}
			}
			if !slices.Equal(got, want) {
				t.Errorf("wrong is %q, want %q", got, want)
			}
		}
		look(shutChats)
		if err := os.Rename(live, away); err != nil {
			t.Fatal(err)
		}
		look(shutChats, sqlitestore.CondGone+"! "+setupFile)
		if err := os.Rename(away, live); err != nil {
			t.Fatal(err)
		}
		look(shutChats)
	})

	t.Run("whoever looks holds no lock while the disk hangs", func(t *testing.T) {
		dir := t.TempDir()
		synctest.Test(t, func(t *testing.T) {
			d := openSetup(t, dir)
			back := make(chan struct{})
			var all sync.WaitGroup
			for range 16 { // more than a file has readers
				for _, db := range []*sqlitestore.DB{d.chats.db, d.setup.db} {
					all.Go(func() {
						_ = db.Read(t.Context(), func(context.Context, *sqlitestore.Tx) error { <-back; return nil })
					})
				}
			}
			synctest.Wait()
			for name, look := range map[string]func(){
				"Conditions": func() { _, _, _ = d.Conditions(t.Context()) },
				"Sealer":     func() { _, _ = d.Keys().Sealer(t.Context()) },
			} {
				all.Go(look)
				synctest.Wait()
				if d.mu.TryLock() {
					d.mu.Unlock()
				} else {
					t.Errorf("%s holds the lock that every call needs while the disk hangs", name)
				}
			}
			close(back)
			all.Wait()
		})
	})

	t.Run("the key file", func(t *testing.T) {
		dir := t.TempDir()
		d := openSetup(t, dir)
		if _, err := d.Keys().Sealer(t.Context()); err != nil {
			t.Fatal(err)
		}
		put(t, d, `insert into ones(a, b) values('made-up', 'made-up')`)
		backups, err := d.Backups(nil, d.Keys().ID)
		if err != nil {
			t.Fatal(err)
		}
		made, err := backups.Run(t.Context(), backup.ByHand, "")
		if err != nil || len(made) != 2 {
			t.Fatalf("Run = %d backups, %v", len(made), err)
		}
		path, aside := filepath.Join(dir, keyPath), filepath.Join(t.TempDir(), "key")
		if err := os.Rename(path, aside); err != nil {
			t.Fatal(err)
		}
		want(t, d, health.KeyFileGone().Name)
		if err := backups.Ask(t.Context(), backup.Choice{Names: []string{made[0].Name}}); !errors.Is(err, backup.ErrKeyGone) {
			t.Errorf("a restore while marotte alone has the key = %v, want ErrKeyGone", err)
		}
		for name, key := range map[string][]byte{"another key": moved(t, sealedStore(t)), "no key": []byte("rubbish")} {
			t.Log(name)
			replaceKey(t, dir, key)
			want(t, d, health.KeyFileGone().Name)
		}
		right, err := os.ReadFile(aside)
		if err != nil {
			t.Fatal(err)
		}
		replaceKey(t, dir, right) // a copy of it
		want(t, d)
		replaceKey(t, dir, []byte("rubbish"))
		ended, end := context.WithCancel(t.Context())
		end()
		if wrong, _, err := d.Keys().Conditions(ended); len(wrong) > 0 || err != nil {
			t.Errorf("a look that could not read: %v (%v), want what the look before it found", wrong, err)
		}
		if err := os.Remove(path); err != nil {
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
		want(t, d, health.KeyFileUnusable().Name+" damaged")
		if err := os.Rename(aside, path); err != nil {
			t.Fatal(err)
		}
		_, _ = d.Keys().Sealer(t.Context())
		want(t, d)
	})
}
