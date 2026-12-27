package forges

// A refresh the forge answers terminally makes the connection reconnect, and
// it shows reconnect only once the store a restart and git's helper read says
// so: the credential's own mark may be refused by the store, so the record's
// settings carry the standing too.

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/creds"
)

const invalidGrant = `{"error":"invalid_grant","error_description":"the refresh token is revoked"}`

// failTheMark makes the credential store refuse its next write while the
// token endpoint answers: the directory is widened, which the store refuses
// on its next access. The returned func narrows it again.
func failTheMark(t *testing.T, ts *tokenServer, configDir string) (narrow func()) {
	t.Helper()
	dir := filepath.Join(configDir, credentialStoreDir)
	widen := func() {
		if err := os.Chmod(dir, 0o750); err != nil {
			t.Errorf("widen the store: %v", err)
		}
	}
	ts.before.Store(&widen)
	narrow = func() {
		ts.before.Store(nil)
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Errorf("narrow the store: %v", err)
		}
	}
	t.Cleanup(narrow)
	return narrow
}

// narrowedStore narrows the store directory before the settled read each
// settings write of m starts with, after the credential's own mark met it
// widened.
type narrowedStore struct {
	creds.Store
	narrow func()
}

func (s narrowedStore) LoadSettled(key string) (creds.Entry, error) {
	s.narrow()
	return s.Store.LoadSettled(key)
}

func narrowBeforeWrites(m *Manager, narrow func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.store = narrowedStore{Store: m.store, narrow: narrow}
}

func TestCheck_ATerminalRefreshIsDurableBeforeItShows(t *testing.T) {
	t.Run("the mark and the settings write both fail", func(t *testing.T) {
		ts := newTokenServer(t, http.StatusOK, invalidGrant)
		spec := ts.record()
		cred := rotatingCredential(t, &spec, time.Minute)
		m, _ := keeperManager(t, &spec, &cred)
		host := strings.TrimPrefix(ts.srv.URL, "https://")
		narrow := failTheMark(t, ts, m.configDir)

		NewKeeper(m).pass(t.Context())
		narrow()
		got := viewFor(t, m, spec.ID)
		if got.Status != forgeRetrying || got.Error == nil || !strings.Contains(got.Error.Message, "could not save that") {
			t.Fatalf("row after a terminal refresh neither write took = %+v (%+v), want retrying naming the write failure", got, got.Error)
		}
		if rec, _ := storedRecord(t, m, spec.ID); rec.Usability == creds.UsabilityReconnectRequired {
			t.Fatalf("Setup: the stored credential holds mark %v, want the reconnect mark unwritten", rec.Usability)
		}

		NewKeeper(m).pass(t.Context())
		if n := ts.refreshes.Load(); n != 1 {
			t.Errorf("the forge saw %d token requests, want 1: the next pass settles the verdict without asking again", n)
		}
		if got := viewFor(t, m, spec.ID); got.Status != forgeReconnect {
			t.Errorf("row after the next pass = %+v, want reconnect", got)
		}
		if _, doc := storedRecord(t, m, spec.ID); doc.Standing != standingReconnect {
			t.Errorf("stored standing = %q, want reconnect", doc.Standing)
		}
		if helperRegistered(t, m.configDir, host) {
			t.Error("git's config names marotte's helper for the forge, want it unregistered")
		}
		if row := viewFor(t, restarted(t, m), spec.ID); row.Status != forgeReconnect {
			t.Errorf("a restart loads %+v, want reconnect", row)
		}
	})

	t.Run("only the mark fails", func(t *testing.T) {
		ts := newTokenServer(t, http.StatusOK, invalidGrant)
		spec := ts.record()
		cred := rotatingCredential(t, &spec, time.Minute)
		m, _ := keeperManager(t, &spec, &cred)
		narrow := failTheMark(t, ts, m.configDir)
		narrowBeforeWrites(m, narrow)

		NewKeeper(m).pass(t.Context())
		if got := viewFor(t, m, spec.ID); got.Status != forgeReconnect {
			t.Fatalf("row after a terminal refresh = %+v (%+v), want reconnect", got, got.Error)
		}
		if rec, doc := storedRecord(t, m, spec.ID); rec.Usability == creds.UsabilityReconnectRequired || doc.Standing != standingReconnect {
			t.Errorf("stored credential mark %v, standing %q; want the reconnect mark unwritten and the standing reconnect",
				rec.Usability, doc.Standing)
		}
		if helperRegistered(t, m.configDir, strings.TrimPrefix(ts.srv.URL, "https://")) {
			t.Error("git's config names marotte's helper for the forge, want it unregistered")
		}
		if row := viewFor(t, restarted(t, m), spec.ID); row.Status != forgeReconnect {
			t.Errorf("a restart loads %+v, want reconnect from the record's settings", row)
		}
	})

	t.Run("a Check of a refused row", func(t *testing.T) {
		ts := newTokenServer(t, http.StatusOK, invalidGrant)
		spec := ts.record()
		cred := rotatingCredential(t, &spec, time.Minute)
		cred.Settings = testSettings(t, &spec, standingRefused)
		m, _ := keeperManager(t, &spec, &cred)
		restore := failingWrites(t, m)

		if _, err := m.check(t.Context(), spec.ID, checkBudget); err != nil {
			t.Fatalf("Check() = %v", err)
		}
		if got := viewFor(t, m, spec.ID); got.Status != forgeRefused {
			t.Errorf("row after a Check whose verdict the store refused = %+v, want still refused, as the store says", got)
		}
		restore()
		if _, err := m.check(t.Context(), spec.ID, checkBudget); err != nil {
			t.Fatalf("Check() = %v", err)
		}
		if got := viewFor(t, m, spec.ID); got.Status != forgeReconnect {
			t.Errorf("row after a Check with the store writable = %+v after %d token requests, want reconnect",
				got, ts.refreshes.Load())
		}
		if row := viewFor(t, restarted(t, m), spec.ID); row.Status != forgeReconnect {
			t.Errorf("a restart loads %+v, want reconnect", row)
		}
	})
}
