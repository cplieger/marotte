package push

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/keyenc"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/marotte"
)

// Part is the tables of push in marotte.db. A step a released version has gone through is never edited.
//
// Both secrets are sealed, and null after a restore. A device is one subscription as JSON, named by the hash of its
// endpoint: the address itself lets anybody who has it send to that browser.
var Part = sqlitestore.Part{
	Name: "push",
	Steps: []sqlitestore.Step{{SQL: `
create table push_key (
  one     integer primary key check (one = 1),
  private text
) strict;
create table push_devices (
  id           text primary key,
  subscription text
) strict;
`}},
	Secret: []string{"push_key.private", "push_devices.subscription"}, Sealed: []string{"push_key.private", "push_devices.subscription"},
}

// file is marotte.db as the store has it.
type file interface {
	Read(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error
	Save(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error
}

// keys has the key both are sealed with.
type keys interface {
	Sealer(ctx context.Context) (*sealed.Sealer, error)
}

// errOff refuses a device while push is off.
var errOff = errors.New("notifications are off, because their key or the devices could not be read; the server log says why")

// errShutKey is a saved key that another key file sealed.
var errShutKey = errors.New("the saved key for notifications does not open with the key file")

var errNotSaved = errors.New("this browser could not be saved for notifications; the server log says why")

func deviceID(endpoint string) string {
	sum := sha256.Sum256([]byte(endpoint))
	return hex.EncodeToString(sum[:])
}

func purpose(column, id string) sealed.Purpose {
	return sealed.Purpose(keyenc.Join("push", column, id))
}

// load takes in the key and the devices, and makes a key where none is saved. After an error push stays off: a key that is
// not saved would leave every device it signs for behind at the next start.
func (s *Service) load(ctx context.Context) error {
	seal, err := s.sealer.Sealer(ctx)
	if err != nil {
		return err
	}
	key, devices, err := s.saved(ctx)
	var pair *vapidPair
	if err == nil {
		pair, err = s.takeKey(ctx, seal, key)
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, text := range devices {
		var sub marotte.PushSubscription
		opened, _, err := seal.OpenAtRest(purpose("subscription", id), text)
		if err == nil {
			err = json.Unmarshal(opened, &sub)
		}
		// Asked again here, so what a looser version let in is not sent to.
		if err != nil || !isAllowedPushEndpoint(sub.Endpoint) {
			slog.Warn("push: a saved device cannot be used; subscribe again in that browser", "device", id[:min(8, len(id))], "error", err)
			continue
		}
		s.subs[sub.Endpoint] = sub
	}
	s.vapid.Store(pair)
	return nil
}

// saved answers the key and the devices by their id, both still sealed.
func (s *Service) saved(ctx context.Context) (key string, devices map[string]string, err error) {
	devices = map[string]string{}
	err = s.file.Read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, _, oneErr := sqlitestore.One(ctx, tx, func(rs *sql.Rows) (struct{}, error) { return struct{}{}, rs.Scan(&key) },
			`select private from push_key where private is not null`)
		_, allErr := sqlitestore.All(ctx, tx, func(rs *sql.Rows) (struct{}, error) {
			var id, text string
			scanErr := rs.Scan(&id, &text)
			devices[id] = text
			return struct{}{}, scanErr
		}, `select id, subscription from push_devices where subscription is not null`)
		return errors.Join(oneErr, allErr)
	})
	return key, devices, err
}

// takeKey takes the saved key, or makes one. A key that does not open is kept, since another key file may lie there by
// mistake, and no backup holds it.
func (s *Service) takeKey(ctx context.Context, seal *sealed.Sealer, text string) (*vapidPair, error) {
	if text != "" {
		raw, _, err := seal.OpenAtRest(purpose("private", ""), text)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errShutKey, err)
		}
		return pairOf(raw)
	}
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	if text, err = seal.SealAtRest(purpose("private", ""), priv.Bytes()); err != nil {
		return nil, err
	}
	err = s.file.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, execErr := tx.ExecContext(ctx, `
insert into push_key(one, private) values(1, ?) on conflict(one) do update set private = excluded.private`, text)
		return execErr
	})
	if err != nil {
		return nil, err
	}
	slog.Info("push: generated VAPID keys")
	return pairOf(priv.Bytes())
}

// pairOf is the pair of the private key raw.
func pairOf(raw []byte) (*vapidPair, error) {
	priv, err := ecdh.P256().NewPrivateKey(raw)
	if err != nil {
		return nil, err
	}
	signs, err := ecdhToECDSA(priv)
	if err != nil {
		return nil, err
	}
	return &vapidPair{signs: signs, public: base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes())}, nil
}

// Forget deletes the saved key and the devices, when the key does not open with seal: with another one no push service
// takes what marotte sends to them. The next Reload, or start, makes a new key.
func Forget(ctx context.Context, f file, seal *sealed.Sealer) error {
	return f.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		text, found, err := sqlitestore.One(ctx, tx, func(rs *sql.Rows) (text string, err error) {
			err = rs.Scan(&text)
			return text, err
		},
			`select private from push_key where private is not null`)
		if err != nil || !found {
			return err
		}
		if _, _, openErr := seal.OpenAtRest(purpose("private", ""), text); openErr == nil {
			return nil
		}
		_, keyErr := tx.ExecContext(ctx, `delete from push_key`)
		_, devErr := tx.ExecContext(ctx, `delete from push_devices`)
		return errors.Join(keyErr, devErr)
	})
}

// Subscribe saves a device. One that is there is replaced.
func (s *Service) Subscribe(sub marotte.PushSubscription) error {
	if s.vapid.Load() == nil {
		return errOff
	}
	s.devices.Lock()
	defer s.devices.Unlock()
	if err := s.save(sub); err != nil {
		slog.Error("push: a device could not be saved", "error", err)
		return errNotSaved
	}
	s.mu.Lock()
	s.subs[sub.Endpoint] = sub
	s.mu.Unlock()
	slog.Info("push: subscribed", "host", hostOf(sub.Endpoint))
	return nil
}

func (s *Service) save(sub marotte.PushSubscription) error {
	ctx := context.WithoutCancel(s.lifetime)
	data, err := json.Marshal(sub)
	if err != nil {
		return err
	}
	seal, err := s.sealer.Sealer(ctx)
	if err != nil {
		return err
	}
	id := deviceID(sub.Endpoint)
	text, err := seal.SealAtRest(purpose("subscription", id), data)
	if err != nil {
		return err
	}
	return s.file.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `
insert into push_devices(id, subscription) values(?, ?) on conflict(id) do update set subscription = excluded.subscription`, id, text)
		return err
	})
}

// forget ends the devices at endpoints. One whose row could not be deleted comes back at the next start, and ends once its
// push service answers that it is gone: the browser has ended it already.
func (s *Service) forget(endpoints ...string) {
	if len(endpoints) == 0 {
		return
	}
	s.devices.Lock()
	defer s.devices.Unlock()
	s.mu.Lock()
	for _, e := range endpoints {
		delete(s.subs, e)
	}
	s.mu.Unlock()
	err := s.file.Save(context.WithoutCancel(s.lifetime), func(ctx context.Context, tx *sqlitestore.Tx) error {
		for _, e := range endpoints {
			if _, err := tx.ExecContext(ctx, `delete from push_devices where id = ?`, deviceID(e)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		slog.Warn("push: devices could not be deleted", "count", len(endpoints), "error", err)
	}
}
