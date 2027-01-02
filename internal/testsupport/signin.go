package testsupport

import (
	"context"
	"testing"

	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/keyenc"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/store"
)

// SaveSignIn saves credential in db as the sign-in of backend that an earlier start left. lapsed says that the identity
// provider rejected it. db has signin.Part, which cannot be named here: the tests of signin import this package.
func SaveSignIn(t testing.TB, db *store.DB, backend, credential string, lapsed bool) {
	t.Helper()
	seal, err := db.Keys().Sealer(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	text, err := seal.SealAtRest(sealed.Purpose(keyenc.Join("kiro_sign_ins", "credential", backend)), []byte(credential))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Setup().Save(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `insert or replace into kiro_sign_ins(backend, lapsed, credential) values(?, ?, ?)`, backend, lapsed, text)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
