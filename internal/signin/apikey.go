package signin

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/keyenc"
	"github.com/cplieger/go/sqlitestore"
)

const (
	textKeyNoKey      = "The saved API key does not open: "
	textKeyNoKeySave  = "marotte could not save the API key: "
	textKeySaveFailed = "marotte could not save the API key; the server log has the details."
	textKeyShut       = "The saved API key cannot be read now; the server log has the details."
	textKeyUnreadable = "The saved API key could not be read. Remove it, then enter it again."
	textKeyWaits      = "The saved API key signs in once you have confirmed the settings."
)

// slotKey is the API key of one backend, which signs its engine in ahead of the account. Guarded by the slot's mutex.
type slotKey struct {
	// value is the saved key, "" with none or with one that does not open.
	value string
	// running is the key the running engine was started with.
	running string
	// unusable is the user text for a saved key that does not open.
	unusable string
	// id and runningID name value and running, for who must tell one key from another.
	id, runningID uint64
	saved         bool
}

func keyPurpose(id BackendID) sealed.Purpose {
	return sealed.Purpose(keyenc.Join("kiro_api_keys", "api_key", string(id)))
}

// KeepAPIKeyBack makes EngineSpawned give no key while back reports true. It is called once, before the first engine.
func (v *Vault) KeepAPIKeyBack(back func() bool) { v.keyBack = back }

// wantedKeyLocked is the key the next engine gets.
func (v *Vault) wantedKeyLocked(s *slot) string {
	if v.keyBack != nil && v.keyBack() {
		return ""
	}
	return s.key.value
}

// APIKey reports whether an API key is saved for the backend, and why it does not sign in.
func (v *Vault) APIKey(id BackendID) (saved bool, unusable string) {
	s := v.slots[id]
	if s == nil {
		return false, ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.key.value != "" && v.wantedKeyLocked(s) == "" {
		return true, textKeyWaits
	}
	return s.key.saved, s.key.unusable
}

// EngineKey is the key the backend's engine runs on, "" for one that runs on the account, and a number that no other key
// has while marotte runs.
func (v *Vault) EngineKey(id BackendID) (key string, number uint64) {
	s := v.slots[id]
	if s == nil {
		return "", 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.key.running, s.key.runningID
}

// APIKeyPending reports whether the next engine gets another key than the running one has.
func (v *Vault) APIKeyPending(id BackendID) bool {
	s := v.slots[id]
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return v.wantedKeyLocked(s) != s.key.running
}

// SaveAPIKey saves key for the backend, or removes the saved one for "". The next engine runs on it.
func (v *Vault) SaveAPIKey(ctx context.Context, id BackendID, key string) error {
	s := v.slots[id]
	if s == nil {
		return fmt.Errorf("signin: no backend %q", id)
	}
	v.keyMu.Lock()
	defer v.keyMu.Unlock()
	if err := v.writeKey(ctx, id, key); err != nil {
		return &FailureError{Text: keyText(err, textKeyNoKeySave, textKeySaveFailed), Err: err}
	}
	s.mu.Lock()
	s.key.value, s.key.saved, s.key.unusable, s.key.id = key, key != "", "", v.gens.Add(1)
	kind := s.kindLocked()
	c := Change{Backend: id, From: kind, To: kind, AccountPending: s.accountPendingLocked(), APIKey: true}
	t := v.ticket()
	s.mu.Unlock()
	v.deliver(t, c)
	return nil
}

func (v *Vault) writeKey(ctx context.Context, id BackendID, key string) error {
	if key == "" {
		return v.file.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
			_, err := tx.ExecContext(ctx, `delete from kiro_api_keys where backend = ?`, id)
			return err
		})
	}
	seal, err := v.sealer(ctx)
	if err != nil {
		return err
	}
	text, err := seal.SealAtRest(keyPurpose(id), []byte(key))
	if err != nil {
		return err
	}
	return v.file.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `
insert into kiro_api_keys(backend, api_key) values(?, ?)
on conflict(backend) do update set api_key = excluded.api_key`, id, text)
		return err
	})
}

// loadKeys reads the saved keys.
func (v *Vault) loadKeys(ctx context.Context) error {
	v.keyMu.Lock()
	defer v.keyMu.Unlock()
	rows := map[BackendID]string{}
	err := v.file.Read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := sqlitestore.All(ctx, tx, func(rs *sql.Rows) (struct{}, error) {
			var id BackendID
			var text string
			err := rs.Scan(&id, &text)
			rows[id] = text
			return struct{}{}, err
		}, `select backend, api_key from kiro_api_keys where api_key is not null`)
		return err
	})
	if err != nil {
		for _, s := range v.slots {
			s.setKey(slotKey{unusable: textKeyShut}) // nobody knows whether there is one
		}
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	seal, err := v.sealer(ctx)
	for id, s := range v.slots {
		text, ok := rows[id]
		if !ok {
			continue
		}
		if err != nil {
			s.setKey(slotKey{saved: true, unusable: keyText(err, textKeyNoKey, textKeyShut)})
			continue
		}
		key, _, openErr := seal.OpenAtRest(keyPurpose(id), text)
		if openErr != nil {
			slog.Error("sign-in: the saved API key is not usable", "backend", id, "error", openErr)
			s.setKey(slotKey{saved: true, unusable: textKeyUnreadable})
			continue
		}
		s.setKey(slotKey{saved: true, value: string(key), id: v.gens.Add(1)})
	}
	return err
}

// setKey takes what is saved over; the running engine keeps what it has.
func (s *slot) setKey(k slotKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k.running, k.runningID = s.key.running, s.key.runningID
	s.key = k
}

// reloadKeys reads the saved keys again when one of them could not be used, and tells who listens.
func (v *Vault) reloadKeys(ctx context.Context) error {
	var shut []BackendID
	for id, s := range v.slots {
		s.mu.Lock()
		if s.key.unusable != "" {
			shut = append(shut, id)
		}
		s.mu.Unlock()
	}
	if len(shut) == 0 {
		return nil
	}
	if err := v.loadKeys(ctx); err != nil {
		return err
	}
	for _, id := range shut {
		s := v.slots[id]
		s.mu.Lock()
		kind := s.kindLocked()
		c := Change{Backend: id, From: kind, To: kind, AccountPending: s.accountPendingLocked(), APIKey: true}
		t := v.ticket()
		s.mu.Unlock()
		v.deliver(t, c)
	}
	return nil
}
