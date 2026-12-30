package forges

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync/atomic"

	"github.com/cplieger/forgeapi/forgewire"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/keyenc"
	"github.com/cplieger/go/sqlitestore"
)

// Part is the tables of the accounts at git sites in marotte.db. A step a released version has gone through is never edited.
//
// record is what a connection is and how it stands (record), as JSON. client_key and credential are sealed, for the id and
// what they are (purpose). binding names the credential at its address: a new secret or address has a new one, a renewed
// token never has.
var Part = sqlitestore.Part{
	Name: "forges",
	Steps: []sqlitestore.Step{{SQL: `
create table forge_connections (
  id         text primary key,
  record     text not null check (json_valid(record)),
  client_key text,
  binding    integer not null,
  credential text
) strict;
`}},
	Secret: []string{"forge_connections.client_key", "forge_connections.credential"},
}

// file is marotte.db as the store has it.
type file interface {
	Read(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error
	Save(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error
	Err() error
}

// table is the rows of forge_connections with their secrets opened.
type table struct {
	file file
	// seal has no key while the key file cannot be used; then nothing opens and nothing is saved.
	seal atomic.Pointer[sealed.Sealer]
}

var _ creds.Keeper = (*table)(nil)

// row is one connection as it is saved.
type row struct {
	record    record
	clientKey masked.Secret
	binding   int64
	// connected is false for a row without a credential, as after a restore.
	connected bool
	// shut says that a secret of the row does not open with the key there is.
	shut bool
}

// purpose is what a secret of connection id is sealed for.
func purpose(what, id string, binding int64) sealed.Purpose {
	return sealed.Purpose(keyenc.Join("forge_connections", what, id, strconv.FormatInt(binding, 10)))
}

func (t *table) close(what, id string, binding int64, secret masked.Secret) (sql.NullString, error) {
	if secret.IsZero() {
		return sql.NullString{}, nil
	}
	text, err := t.seal.Load().SealAtRest(purpose(what, id, binding), []byte(secret.Reveal()))
	return sql.NullString{String: text, Valid: err == nil}, err
}

// open answers a sealed text, false for one that is there and does not open.
func (t *table) open(what, id string, binding int64, text sql.NullString) (secret masked.Secret, ok bool) {
	if !text.Valid {
		return masked.Secret{}, true
	}
	opened, _, err := t.seal.Load().OpenAtRest(purpose(what, id, binding), text.String)
	return masked.NewSecret(string(opened)), err == nil
}

// rows answers every connection.
func (t *table) rows(ctx context.Context) (all []row, err error) {
	err = t.file.Read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		all, err = sqlitestore.All(ctx, tx, func(rs *sql.Rows) (r row, err error) {
			var id, text string
			var key, credential sql.NullString
			if err := rs.Scan(&id, &text, &key, &r.binding, &credential); err != nil {
				return r, err
			}
			if err := json.Unmarshal([]byte(text), &r.record); err != nil {
				return r, fmt.Errorf("forges: the connection %s does not decode: %w", id, err)
			}
			keyOpens, credentialOpens := false, false
			r.clientKey, keyOpens = t.open("client_key", id, r.binding, key)
			_, credentialOpens = t.open("credential", id, r.binding, credential)
			r.connected, r.shut = credential.Valid, !keyOpens || !credentialOpens
			return r, nil
		}, `select id, record, client_key, binding, credential from forge_connections order by id`)
		return err
	})
	return all, err
}

// holdsSecrets says whether a row holds a sealed text, whether it opens or not.
func (t *table) holdsSecrets(ctx context.Context) (holds bool, err error) {
	err = t.file.Read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, holds, err = sqlitestore.One(ctx, tx, func(rs *sql.Rows) (n int, err error) {
			err = rs.Scan(&n)
			return n, err
		}, `select 1 from forge_connections where client_key is not null or credential is not null limit 1`)
		return err
	})
	return holds, err
}

// Load answers the credential of connection id. While the file cannot be read it is an error, never "not there".
func (t *table) Load(ctx context.Context, id string) (s creds.Stored, found bool, err error) {
	var credential sql.NullString
	err = t.file.Read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, found, err = sqlitestore.One(ctx, tx, func(rs *sql.Rows) (struct{}, error) {
			return struct{}{}, rs.Scan(&s.Binding, &credential)
		}, `select binding, credential from forge_connections where id = ?`, id)
		return err
	})
	if err != nil || !found {
		return creds.Stored{}, false, err
	}
	s.Text, _ = t.open("credential", id, s.Binding, credential)
	return s, true, nil
}

// Update writes a renewed credential where the row still has its binding.
func (t *table) Update(ctx context.Context, id string, next creds.Stored) (there bool, err error) {
	text, err := t.close("credential", id, next.Binding, next.Text)
	if err != nil {
		return false, err
	}
	err = t.file.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		there, err = changed(tx.ExecContext(ctx,
			`update forge_connections set credential = ? where id = ? and binding = ?`, text, id, next.Binding))
		return err
	})
	return there && err == nil, err
}

// connect saves a checked connection: the credential in s where it is new, and what the row says beside it.
func (t *table) connect(ctx context.Context, s *forgewire.Saving, r *record) error {
	text, err := json.Marshal(r)
	if err != nil {
		return errors.Join(forgewire.ErrNothingSaved, err)
	}
	binding, credential := s.Expected, sql.NullString{}
	if s.Stored != nil {
		binding = s.Stored.Binding
		if credential, err = t.close("credential", r.ID, binding, s.Stored.Text); err != nil {
			return errors.Join(forgewire.ErrNothingSaved, err)
		}
	}
	key, err := t.close("client_key", r.ID, binding, s.Connection.ClientKey)
	if err != nil {
		return errors.Join(forgewire.ErrNothingSaved, err)
	}
	return t.file.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		now, found, err := sqlitestore.One(ctx, tx, func(rs *sql.Rows) (b int64, err error) {
			err = rs.Scan(&b)
			return b, err
		}, `select binding from forge_connections where id = ?`, r.ID)
		switch {
		case err != nil:
			return err
		case now != s.Expected:
			return forgewire.ErrConnectionChanged
		case s.Stored == nil && !found:
			return forgewire.ErrConnectionChanged
		case s.Stored == nil:
			_, err = tx.ExecContext(ctx, `update forge_connections set record = ?, client_key = ? where id = ?`, string(text), key, r.ID)
			return err
		}
		_, err = tx.ExecContext(ctx, `
insert into forge_connections(id, record, client_key, binding, credential) values(?, ?, ?, ?, ?)
on conflict(id) do update set record = excluded.record, client_key = excluded.client_key,
  binding = excluded.binding, credential = excluded.credential`, r.ID, string(text), key, binding, credential)
		return err
	})
}

// put writes what the row of r says beside its secrets, where it still has binding.
func (t *table) put(ctx context.Context, r *record, binding int64) error {
	text, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return t.file.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		there, err := changed(tx.ExecContext(ctx,
			`update forge_connections set record = ? where id = ? and binding = ?`, string(text), r.ID, binding))
		if err == nil && !there {
			err = forgewire.ErrConnectionChanged
		}
		return err
	})
}

// remove deletes the row of connection id at binding. One that is gone is no error.
func (t *table) remove(ctx context.Context, id string, binding int64) error {
	return t.file.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `delete from forge_connections where id = ? and binding = ?`, id, binding)
		return err
	})
}

// swapCredential sets the sealed credential of connection id at binding and answers the one it had.
func (t *table) swapCredential(ctx context.Context, id string, binding int64, next sql.NullString) (was sql.NullString, err error) {
	err = t.file.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		was, _, err = sqlitestore.One(ctx, tx, func(rs *sql.Rows) (s sql.NullString, err error) {
			err = rs.Scan(&s)
			return s, err
		}, `select credential from forge_connections where id = ? and binding = ?`, id, binding)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `update forge_connections set credential = ? where id = ? and binding = ?`, next, id, binding)
		return err
	})
	return was, err
}

// changed says whether a statement changed a row.
func changed(res sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
