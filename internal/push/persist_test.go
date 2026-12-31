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
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/testsupport"
)

const (
	chromeDevice  = "https://fcm.googleapis.com/fcm/send/a-secret-of-this-browser"
	firefoxDevice = "https://updates.push.services.mozilla.com/b"
)

// newService is a Service on a database of its own.
func newService(ctx context.Context, t testing.TB, configDir string, opts ...Option) *Service {
	t.Helper()
	return serviceOn(ctx, testsupport.SetupDB(t, Part), configDir, opts...)
}

func serviceOn(ctx context.Context, db *store.DB, configDir string, opts ...Option) *Service {
	return New(ctx, configDir, db.Setup(), db.Keys(), testSubject, opts...)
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
	first := serviceOn(t.Context(), db, t.TempDir())
	subscribed(t, first, chromeDevice, firefoxDevice)
	first.forget(firefoxDevice)
	logs := capture.Default(t)
	second := serviceOn(t.Context(), db, t.TempDir())
	if second.publicKey() == "" || second.publicKey() != first.publicKey() {
		t.Errorf("the public key is %q after a restart, want %q", second.publicKey(), first.publicKey())
	}
	wantDevices(t, second, "after a restart", chromeDevice)
	if n := logs.CountExact(msgOrphaned); n != 0 {
		t.Errorf("%d reports of devices left behind, want none", n)
	}
}

const (
	msgOrphaned = "push: the new VAPID keypair orphaned every stored subscription"
	msgUnusable = "push: the saved VAPID key cannot be used, making another"
)

// The devices were signed for by the key that went, and nothing later can tell them from working ones.
func TestAKeyThatIsNotThereAnyMoreIsMadeAnew(t *testing.T) {
	for name, tc := range map[string]struct {
		statement string
		unusable  int
	}{
		"sealed with another key": {"update push_key set private = 'sealed with another key'", 1},
		"after a restore":         {"update push_key set private = null", 0},
	} {
		t.Run(name, func(t *testing.T) {
			db := testsupport.SetupDB(t, Part)
			first := serviceOn(t.Context(), db, t.TempDir())
			subscribed(t, first, chromeDevice, firefoxDevice)
			statement(t, db, tc.statement)
			logs := capture.Default(t)
			second := serviceOn(t.Context(), db, t.TempDir())
			if !second.healthy || second.publicKey() == "" || second.publicKey() == first.publicKey() {
				t.Errorf("healthy %v, the key is new: %v, want a new key", second.healthy, second.publicKey() != first.publicKey())
			}
			if n := logs.CountExact(msgUnusable); n != tc.unusable {
				t.Errorf("%d lines about the key that is there, want %d", n, tc.unusable)
			}
			if count, _ := logs.AttrValue(msgOrphaned, "count"); count != "2" || !logs.HasAttr(msgOrphaned, "hint", pushResubscribeHint) {
				t.Errorf("the report names %q devices, want 2 and what to do", count)
			}
			if third := serviceOn(t.Context(), db, t.TempDir()); third.publicKey() != second.publicKey() {
				t.Error("the new key was not saved")
			}
		})
	}
}

// A device can be one that a looser version let in, or one whose text does not open or is gone.
func TestADeviceThatCannotBeUsedIsLeftOut(t *testing.T) {
	db := testsupport.SetupDB(t, Part)
	s := serviceOn(t.Context(), db, t.TempDir())
	const local, gone = "http://localhost:6379/SHUTDOWN", "https://web.push.apple.com/gone"
	subscribed(t, s, chromeDevice, firefoxDevice, local, gone)
	statement(t, db, "update push_devices set subscription = 'sealed with another key' where id = ?", deviceID(firefoxDevice))
	statement(t, db, "update push_devices set subscription = null where id = ?", deviceID(gone))
	text := pushLogs(t)
	wantDevices(t, serviceOn(t.Context(), db, t.TempDir()), "after a restart", chromeDevice)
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
			s := New(t.Context(), t.TempDir(), d, k, testSubject)
			if s.healthy || s.publicKey() != "" {
				t.Errorf("healthy %v, public key %q, want push off", s.healthy, s.publicKey())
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
	s := New(t.Context(), t.TempDir(), d, db.Keys(), testSubject)
	subscribed(t, s, chromeDevice)
	d.save = errDisk
	if err := s.Subscribe(marotte.PushSubscription{Endpoint: firefoxDevice}); !errors.Is(err, errDisk) {
		t.Errorf("Subscribe = %v, want the disk's error", err)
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
	subscribed(t, serviceOn(t.Context(), db, t.TempDir()), chromeDevice)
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
