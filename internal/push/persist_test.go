package push

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/testsupport"
)

const (
	chromeDevice  = "https://fcm.googleapis.com/fcm/send/a-secret-of-this-browser"
	firefoxDevice = "https://updates.push.services.mozilla.com/b"
)

// newService is a Service on a database of its own, with notifications switched on.
func newService(ctx context.Context, t testing.TB, opts ...Option) *Service {
	t.Helper()
	return serviceOn(ctx, t, testsupport.SetupDB(t, Part), opts...)
}

func serviceOn(ctx context.Context, t testing.TB, db *store.DB, opts ...Option) *Service {
	t.Helper()
	return New(ctx, on(t), db.Setup(), db.Keys(), testSubject, opts...)
}

func on(t testing.TB) *settings.Store {
	return testsupport.Settings(t, `{"notifications_enabled": true}`)
}

func statement(t *testing.T, db *store.DB, text string, args ...any) {
	t.Helper()
	err := db.Setup().Save(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, text, args...)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func savedKey(t *testing.T, db *store.DB) (text string) {
	t.Helper()
	err := db.Setup().Read(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) (err error) {
		text, _, err = sqlitestore.One(ctx, tx, func(rs *sql.Rows) (s string, err error) {
			err = rs.Scan(&s)
			return s, err
		}, "select private from push_key")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func subscribed(t *testing.T, s *Service, endpoints ...string) {
	t.Helper()
	for _, e := range endpoints {
		if err := s.Subscribe(marotte.PushSubscription{Endpoint: e}); err != nil {
			t.Fatal(err)
		}
	}
}

func pushLogs(t *testing.T) *strings.Builder {
	t.Helper()
	text := &strings.Builder{}
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(text, &slog.HandlerOptions{Level: slog.LevelDebug})))
	return text
}

func wantDevices(t *testing.T, s *Service, what string, endpoints ...string) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.subs) != len(endpoints) {
		t.Errorf("%s: %d devices, want %d", what, len(s.subs), len(endpoints))
	}
	for _, e := range endpoints {
		if _, ok := s.subs[e]; !ok {
			t.Errorf("%s: no device %s", what, e)
		}
	}
}

func TestTheKeyAndTheDevicesSurviveARestart(t *testing.T) {
	db := testsupport.SetupDB(t, Part)
	first := serviceOn(t.Context(), t, db)
	subscribed(t, first, chromeDevice, firefoxDevice)
	first.forget(firefoxDevice)
	second := serviceOn(t.Context(), t, db)
	if second.publicKey() == "" || second.publicKey() != first.publicKey() {
		t.Errorf("the public key is %q after a restart, want %q", second.publicKey(), first.publicKey())
	}
	wantDevices(t, second, "after a restart", chromeDevice)
}

// Another key file can lie there by mistake, and no backup holds the key for notifications.
func TestAKeyThatDoesNotOpenIsKept(t *testing.T) {
	db := testsupport.SetupDB(t, Part)
	first := serviceOn(t.Context(), t, db)
	subscribed(t, first, chromeDevice)
	kept := savedKey(t, db)
	statement(t, db, "update push_key set private = 'sealed with another key'")
	if s := serviceOn(t.Context(), t, db); s.publicKey() != "" || s.HasSubscribers() {
		t.Errorf("public key %q, want push off", s.publicKey())
	}
	if now := savedKey(t, db); now != "sealed with another key" {
		t.Errorf("the row now holds %q", now)
	}
	statement(t, db, "update push_key set private = ?", kept)
	again := serviceOn(t.Context(), t, db)
	if again.publicKey() != first.publicKey() {
		t.Error("the key is another one once the key file is back, so every browser is left behind")
	}
	wantDevices(t, again, "once the key file is back", chromeDevice)
}

// Under a new key the devices are of no use, and marotte sends again without a restart.
func TestForget_MakesRoomForANewKey(t *testing.T) {
	db := testsupport.SetupDB(t, Part)
	first := serviceOn(t.Context(), t, db)
	subscribed(t, first, chromeDevice)
	seal, err := db.Keys().Sealer(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	forget := func(k *sealed.Sealer) {
		t.Helper()
		if err := Forget(t.Context(), db.Setup(), k); err != nil {
			t.Fatal(err)
		}
	}
	forget(seal)
	wantDevices(t, serviceOn(t.Context(), t, db), "with the key that fits", chromeDevice)

	var k keys = noKey{}
	off := New(t.Context(), on(t), db.Setup(), swapped{&k}, testSubject)
	if err := off.Reload(t.Context()); err == nil {
		t.Error("Reload without a key = nil, so nobody does it again")
	}
	k = sealerOf{sealed.New([32]byte{7})}
	if err := off.Reload(t.Context()); err != nil || off.publicKey() != "" {
		t.Errorf("Reload with a key that does not open = %v, push on %v; want it off, and no reason to do it again", err, off.publicKey() != "")
	}
	forget(sealed.New([32]byte{7}))
	if err := off.Reload(t.Context()); err != nil || off.publicKey() == "" || off.publicKey() == first.publicKey() || off.HasSubscribers() {
		t.Errorf("public key %q, devices %v; want a new key and none", off.publicKey(), off.HasSubscribers())
	}
	subscribed(t, off, firefoxDevice)
}

type sealerOf struct{ s *sealed.Sealer }

func (s sealerOf) Sealer(context.Context) (*sealed.Sealer, error) { return s.s, nil }

// swapped is the key file as it is now.
type swapped struct{ k *keys }

func (s swapped) Sealer(ctx context.Context) (*sealed.Sealer, error) { return (*s.k).Sealer(ctx) }

func TestARestoredFileGetsANewKey(t *testing.T) {
	db := testsupport.SetupDB(t, Part)
	first := serviceOn(t.Context(), t, db)
	subscribed(t, first, chromeDevice)
	statement(t, db, "update push_key set private = null")
	statement(t, db, "update push_devices set subscription = null")
	second := serviceOn(t.Context(), t, db)
	if second.publicKey() == "" || second.publicKey() == first.publicKey() || second.HasSubscribers() {
		t.Errorf("public key %q, devices %v, want a new key and none", second.publicKey(), second.HasSubscribers())
	}
	if third := serviceOn(t.Context(), t, db); third.publicKey() != second.publicKey() {
		t.Error("the new key was not saved")
	}
}

// A device can be one that a looser version let in, or one whose text does not open or is gone.
func TestADeviceThatCannotBeUsedIsLeftOut(t *testing.T) {
	db := testsupport.SetupDB(t, Part)
	s := serviceOn(t.Context(), t, db)
	const local, gone = "http://localhost:6379/SHUTDOWN", "https://web.push.apple.com/gone"
	subscribed(t, s, chromeDevice, firefoxDevice, local, gone)
	statement(t, db, "update push_devices set subscription = 'sealed with another key' where id = ?", deviceID(firefoxDevice))
	statement(t, db, "update push_devices set subscription = null where id = ?", deviceID(gone))
	text := pushLogs(t)
	wantDevices(t, serviceOn(t.Context(), t, db), "after a restart", chromeDevice)
	if strings.Contains(text.String(), "localhost") || strings.Count(text.String(), "a saved device cannot be used") != 2 {
		t.Errorf("want one line for each of the two, without the address:\n%s", text)
	}
}

var errDisk = errors.New("the disk is broken")

// brokenDisk is a file whose reads or saves fail while their error is set.
type brokenDisk struct {
	file
	read, save error
}

func (d *brokenDisk) Read(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error {
	if d.read != nil {
		return d.read
	}
	return d.file.Read(ctx, fn)
}

func (d *brokenDisk) Save(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error {
	if d.save != nil {
		return d.save
	}
	return d.file.Save(ctx, fn)
}

type noKey struct{}

func (noKey) Sealer(context.Context) (*sealed.Sealer, error) { return nil, errDisk }

// With a key of the moment every device would be signed for by one that is gone at the next start.
func TestPushIsOffWhileNothingCanBeReadOrSaved(t *testing.T) {
	for name, at := range map[string]func(d *brokenDisk, k *keys){
		"the file cannot be read":   func(d *brokenDisk, _ *keys) { d.read = errDisk },
		"the new key is not saved":  func(d *brokenDisk, _ *keys) { d.save = errDisk },
		"the key file is not there": func(_ *brokenDisk, k *keys) { *k = noKey{} },
	} {
		t.Run(name, func(t *testing.T) {
			db := testsupport.SetupDB(t, Part)
			d, k := &brokenDisk{file: db.Setup()}, keys(db.Keys())
			at(d, &k)
			s := New(t.Context(), on(t), d, k, testSubject)
			if s.publicKey() != "" {
				t.Errorf("public key %q, want push off", s.publicKey())
			}
			if err := s.Subscribe(marotte.PushSubscription{Endpoint: chromeDevice}); !errors.Is(err, errOff) || s.HasSubscribers() {
				t.Errorf("Subscribe = %v, %v devices, want the refusal", err, s.HasSubscribers())
			}
		})
	}
}

func TestADeviceThatIsNotSavedIsRefused(t *testing.T) {
	db := testsupport.SetupDB(t, Part)
	d := &brokenDisk{file: db.Setup()}
	s := New(t.Context(), on(t), d, db.Keys(), testSubject)
	subscribed(t, s, chromeDevice)
	d.save = errDisk
	if err := s.Subscribe(marotte.PushSubscription{Endpoint: firefoxDevice}); !errors.Is(err, errNotSaved) {
		t.Errorf("Subscribe = %v, want the refusal", err)
	}
	wantDevices(t, s, "after the refusal", chromeDevice)
	s.forget(chromeDevice)
	wantDevices(t, s, "a device that ended")
}

func TestTheFileHoldsNoAddress(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(t.Context(), dir, "test", Part)
	if err != nil {
		t.Fatal(err)
	}
	subscribed(t, serviceOn(t.Context(), t, db), chromeDevice)
	err = db.Setup().Read(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, found, err := sqlitestore.One(ctx, tx, func(*sql.Rows) (struct{}, error) { return struct{}{}, nil }, "select 1 from push_devices")
		if !found {
			t.Error("no device was saved")
		}
		return err
	})
	if err := errors.Join(err, db.Close(t.Context())); err != nil {
		t.Fatal(err)
	}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if strings.Contains(string(data), "a-secret-of-this-browser") {
			t.Errorf("%s holds the address, with which anybody can send to this browser", d.Name())
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
