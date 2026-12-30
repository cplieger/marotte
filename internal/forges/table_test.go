package forges

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/forgewire"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/creds/credstest"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/marotte/internal/store"
)

// newTable is an empty table in a store of its own.
func newTable(t *testing.T) *table {
	t.Helper()
	db := openStore(t, t.TempDir())
	t.Cleanup(func() {
		if err := db.Close(context.WithoutCancel(t.Context())); err != nil {
			t.Errorf("close the store: %v", err)
		}
	})
	return tableOf(db, sealed.NewEphemeral())
}

// openStore opens the store in dir, a new one where there is none.
func openStore(t *testing.T, dir string) *store.DB {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, store.DirName)); errors.Is(err, fs.ErrNotExist) {
		copyEmptyStore(t, dir)
	}
	db, err := store.Open(context.WithoutCancel(t.Context()), dir, "test", Part)
	if err == nil {
		err = db.Setup().Err()
	}
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// emptyStore is a store nobody has written to, made once: to make one takes a third of a second under the race detector,
// and nearly every test has its own.
var emptyStore = sync.OnceValues(func() (map[string][]byte, error) {
	dir, err := os.MkdirTemp("", "forges-store-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	db, err := store.Open(context.Background(), dir, "test", Part)
	if err == nil {
		err = errors.Join(db.Setup().Err(), db.Close(context.Background()))
	}
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	return files, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err == nil {
			files[rel], err = os.ReadFile(path)
		}
		return err
	})
})

func copyEmptyStore(t *testing.T, dir string) {
	t.Helper()
	files, err := emptyStore()
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func tableOf(db *store.DB, seal *sealed.Sealer) *table {
	tab := &table{file: db.Setup()}
	tab.seal.Store(seal)
	return tab
}

// signIn saves a credential as a sign-in does.
func (t *table) signIn(tb testing.TB, id string, s *creds.Stored) {
	tb.Helper()
	was, _, err := t.Load(tb.Context(), id)
	if err != nil {
		tb.Fatal(err)
	}
	if err := t.connect(tb.Context(), &forgewire.Saving{Stored: s, Expected: was.Binding}, &record{ID: id}); err != nil {
		tb.Fatal(err)
	}
}

func TestTable_KeepsCredentialsAsTheLibraryNeedsThem(t *testing.T) {
	credstest.TestKeeper(t, func(t *testing.T) credstest.Subject {
		dir, seal := t.TempDir(), sealed.NewEphemeral()
		db := openStore(t, dir)
		tab := tableOf(db, seal)
		faults := &disk{file: tab.file}
		tab.file = faults
		return credstest.Subject{
			Keeper: tab,
			Put: func(ctx context.Context, key string, s creds.Stored) error {
				was, _, err := tab.Load(ctx, key)
				if err != nil {
					return err
				}
				return tab.connect(ctx, &forgewire.Saving{Stored: &s, Expected: was.Binding}, &record{ID: key})
			},
			Remove: func(ctx context.Context, key string) error {
				was, _, err := tab.Load(ctx, key)
				if err != nil {
					return err
				}
				return tab.remove(ctx, key, was.Binding)
			},
			Spoil: func(ctx context.Context, key string) error {
				was, _, err := tab.Load(ctx, key)
				if err != nil {
					return err
				}
				return tab.file.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
					_, err := tx.ExecContext(ctx, `update forge_connections set credential = null where id = ? and binding = ?`, key, was.Binding)
					return err
				})
			},
			FailSaves: func(fail bool) error { faults.full.Store(fail); return nil },
			Reopen: func() (creds.Keeper, error) {
				if err := db.Close(context.WithoutCancel(t.Context())); err != nil {
					return nil, err
				}
				db = openStore(t, dir)
				tab = tableOf(db, seal)
				faults = &disk{file: tab.file}
				tab.file = faults
				return tab, nil
			},
			Bytes: func() (all []byte, err error) {
				err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
					if err != nil || d.IsDir() {
						return err
					}
					b, err := os.ReadFile(path)
					all = append(all, b...)
					return err
				})
				return all, err
			},
			Close: func() error { return db.Close(context.WithoutCancel(t.Context())) },
		}
	})
}

func TestPart(t *testing.T) {
	storetest.Rules(t, Part)
}

func TestTable_ConnectRefusesARowThatChangedMeanwhile(t *testing.T) {
	tab := newTable(t)
	tab.signIn(t, "github:a", &creds.Stored{Binding: 1, Text: masked.NewSecret("one")})

	for name, s := range map[string]*forgewire.Saving{
		"another binding":          {Expected: 7, Stored: &creds.Stored{Binding: 8, Text: masked.NewSecret("two")}},
		"a row that should be new": {Expected: 0, Stored: &creds.Stored{Binding: 8, Text: masked.NewSecret("two")}},
	} {
		if err := tab.connect(t.Context(), s, &record{ID: "github:a"}); !errors.Is(err, forgewire.ErrConnectionChanged) {
			t.Errorf("%s: connect = %v, want ErrConnectionChanged", name, err)
		}
	}
	if got, _, err := tab.Load(t.Context(), "github:a"); err != nil || got.Text.Reveal() != "one" {
		t.Errorf("the row holds %q (%v), want what it had", got.Text.Reveal(), err)
	}
}

func TestTable_NoSecretLiesInTheFileInClear(t *testing.T) {
	tab := newTable(t)
	s := &forgewire.Saving{Stored: &creds.Stored{Binding: 1, Text: masked.NewSecret("the-token")}}
	s.Connection.ClientKey = masked.NewSecret("the-client-key")
	if err := tab.connect(t.Context(), s, &record{ID: "gitea:a", Host: "a"}); err != nil {
		t.Fatal(err)
	}

	var all string
	if err := tab.file.Read(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) error {
		rows, err := sqlitestore.All(ctx, tx, func(rs *sql.Rows) (string, error) {
			var record, key, credential string
			err := rs.Scan(&record, &key, &credential)
			return record + key + credential, err
		}, `select record, client_key, credential from forge_connections`)
		all = strings.Join(rows, "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(all, "the-token") || strings.Contains(all, "the-client-key") {
		t.Errorf("a secret lies in clear in %s", all)
	}
	rows, err := tab.rows(t.Context())
	if err != nil || len(rows) != 1 || rows[0].clientKey.Reveal() != "the-client-key" || !rows[0].connected || rows[0].shut {
		t.Errorf("rows = %+v (%v), want the client key back", rows, err)
	}
}

func TestTable_ARowOfAnotherKeyIsThereAndDoesNotOpen(t *testing.T) {
	tab := newTable(t)
	tab.signIn(t, "github:a", &creds.Stored{Binding: 1, Text: masked.NewSecret("one")})
	tab.seal.Store(sealed.NewEphemeral())

	got, found, err := tab.Load(t.Context(), "github:a")
	if err != nil || !found || got.Binding != 1 || !got.Text.IsZero() {
		t.Errorf("Load = %+v, %v, %v; want the row with no text", got, found, err)
	}
	if rows, err := tab.rows(t.Context()); err != nil || len(rows) != 1 || !rows[0].shut {
		t.Errorf("rows = %+v (%v), want one that does not open", rows, err)
	}
}

func TestTable_ASecretOpensOnlyInItsOwnRow(t *testing.T) {
	tab := newTable(t)
	tab.signIn(t, "github:a", &creds.Stored{Binding: 1, Text: masked.NewSecret("one")})
	tab.signIn(t, "github:b", &creds.Stored{Binding: 2, Text: masked.NewSecret("two")})
	if err := tab.file.Save(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `
update forge_connections set credential = (select credential from forge_connections where id = 'github:a') where id = 'github:b'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got, _, err := tab.Load(t.Context(), "github:b"); err != nil || !got.Text.IsZero() {
		t.Errorf("a credential that was copied into another row opens there: %v", err)
	}
}
