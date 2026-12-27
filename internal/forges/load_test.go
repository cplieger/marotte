package forges

// Load reads the credential store, and each failure it meets has its own
// scope: a key that names no connection is removed, a setting the library
// refuses fails only its row, and a store read fails every row.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/slogx/capture"
)

// failingLoads is a store whose Load of key fails on the calls fail names,
// counting from one.
type failingLoads struct {
	creds.Store
	fail  map[int]bool
	key   string
	calls int
	mu    sync.Mutex
}

func (s *failingLoads) Load(key string) (creds.Entry, error) {
	if key == s.key {
		s.mu.Lock()
		s.calls++
		n := s.calls
		s.mu.Unlock()
		if s.fail[n] {
			return creds.Entry{}, errors.New("the credential file could not be read")
		}
	}
	return s.Store.Load(key)
}

func TestLoad_EachFailureHasItsScope(t *testing.T) {
	isolateGit(t)
	cfg := t.TempDir()
	gh := githubRecord()
	owned := specFor(KindGitHub, "ghe.test")
	owned.WebBaseURL = "https://ghe.test"
	owned.OwnerScopes = []string{"bob"}
	for i := range 20 {
		owned.OwnerScopes = append(owned.OwnerScopes, fmt.Sprintf("org-%02d", i))
	}
	owned.OwnerScopes = append(owned.OwnerScopes, "ORG-00")
	proxied := specFor(KindGitea, "gitea.test")
	proxied.WebBaseURL, proxied.Proxy = "https://gitea.test", "ftp://proxy"
	bare := specFor(KindGitea, "plain.test")
	bare.WebBaseURL = "https://plain.test"
	elsewhere := gitlabRecord()
	strays := []string{"gitea:x.test/p", "forge:example.com"}
	withStore(t, cfg, func(store *creds.FileStore) {
		for _, spec := range []connectionSpec{gh, owned, bare} {
			putRecord(t, store, spec.ID, staticCredential(t, &spec, "bob", "test-token"))
		}
		direct := proxied
		direct.Proxy = ""
		rec := staticCredential(t, &direct, "bob", "test-token")
		rec.Settings = rawSettings(t, map[string]any{"web_base_url": proxied.WebBaseURL, "proxy": proxied.Proxy})
		putRecord(t, store, proxied.ID, rec)
		// A record bound to github.com's destination under GitLab's key.
		putRecord(t, store, elsewhere.ID, staticCredential(t, &gh, "bob", "test-token"))
		for _, key := range strays {
			putRecord(t, store, key, staticCredential(t, &gh, "bob", "stray"))
		}
	})
	logs := capture.Default(t)
	m, _ := newManager(t, cfg)
	m.open = onlyGitHub(reach(testGitHub(t)))
	m.Load(t.Context())

	if got := viewFor(t, m, gh.ID); got.Status != forgeConnected {
		t.Errorf("the valid record = %+v, want connected", got)
	}
	if got := viewFor(t, m, owned.ID); len(got.OwnerScopes) != 20 ||
		slices.Contains(got.OwnerScopes, "ORG-00") || slices.Contains(got.OwnerScopes, "bob") {
		t.Errorf("the owners record = %+v, want its 20 owners, the repeat and the account's own dropped", got)
	}
	if !logs.Contains("forges: a connection's stored owners were normalised") {
		t.Error("no Warn line names the normalised owners")
	}
	ids := []string{}
	for _, f := range m.List() {
		ids = append(ids, f.ID)
	}
	keys, err := liveStore(t, m).Keys()
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range strays {
		if slices.Contains(ids, gone) || slices.Contains(keys, gone) {
			t.Errorf("rows %q and keys %q hold %q, want a key that names no connection removed", ids, keys, gone)
		}
	}
	if got := viewFor(t, m, proxied.ID); got.Status != forgeReconnect || got.Error == nil || !strings.Contains(got.Error.Message, "proxy") {
		t.Errorf("the record with a refused proxy = %+v, want reconnect naming the setting", got)
	}
	if got := viewFor(t, m, elsewhere.ID); got.Status != forgeReconnect || got.Error == nil {
		t.Errorf("a record bound to another connection's destination = %+v, want reconnect", got)
	}
	for _, id := range []string{proxied.ID, elsewhere.ID} {
		if _, err := m.reader(id); err == nil {
			t.Errorf("reader() of %s = a handle, want none", id)
		}
	}
	if helperRegistered(t, cfg, "gitea.test") {
		t.Error("git's config names marotte's helper for gitea.test, want no registration for an unusable row")
	}

	storePath := filepath.Join(cfg, credentialStoreDir, sealedStoreFile)
	before := fileBytes(t, storePath)
	if _, err := m.check(t.Context(), bare.ID, checkBudget); err != nil {
		t.Fatal(err)
	}
	if fileBytes(t, storePath) != before {
		t.Error("a check whose verdict matches the stored settings rewrote the store, want it unchanged")
	}
	if _, err := m.check(t.Context(), owned.ID, checkBudget); err != nil {
		t.Fatal(err)
	}
	if _, doc := storedRecord(t, m, owned.ID); len(doc.OwnerScopes) != 20 {
		t.Errorf("the owners record after its first check holds %d owners, want the kept 20 written", len(doc.OwnerScopes))
	}

	// The stored source reads its state through the file store itself, so only
	// the store's own Load can be failed from here.
	for name, fail := range map[string]map[int]bool{"the store read": {1: true}} {
		t.Run(name, func(t *testing.T) {
			m.mu.Lock()
			m.store = &failingLoads{Store: m.store, key: gh.ID, fail: fail}
			m.mu.Unlock()
			changes := &changeLog{}
			m.notify = changes.notify
			m.Load(t.Context())

			if rows := m.List(); len(rows) != 0 {
				t.Errorf("rows after a failed store read = %+v, want none", rows)
			}
			if reason := m.storeError(); !strings.Contains(reason, "the forge credential store could not be read") {
				t.Errorf("store error = %q, want it to name the store read", reason)
			}
			NewKeeper(m).pass(t.Context())
			if got := viewFor(t, m, gh.ID); got.Status != forgeConnected || m.storeError() != "" {
				t.Errorf("row after the next pass = %+v, store error %q; want connected and none", got, m.storeError())
			}
			if got := changes.all(); len(got) == 0 || got[0] != (Change{}) {
				t.Errorf("the heal notified %+v, want one change of every row first", got)
			}
		})
	}
}

// onlyGitHub is an opener whose github.com clients read through reach and
// whose others reach no forge, none of them retrying.
func onlyGitHub(reach []forgeapi.Option) func(context.Context, forgeapi.Connection, ...forgeapi.Option) (*forgeapi.Client, error) {
	return func(ctx context.Context, conn forgeapi.Connection, opts ...forgeapi.Option) (*forgeapi.Client, error) {
		if conn.WebBaseURL == "https://github.com" {
			opts = append(opts, reach...)
		} else {
			opts = append(opts, forgeapi.WithWireTransport(deadWire{}))
		}
		return forgeapi.Open(ctx, conn, append(opts, forgeapi.WithRetries(0))...)
	}
}

// A record sealed under a key the store's key file does not hold opens as
// Unopenable, and its row waits for a new sign-in.
func TestLoad_AnUnopenableRecordIsReconnect(t *testing.T) {
	isolateGit(t)
	sealedUnderOther := t.TempDir()
	seedConnections(t, sealedUnderOther, "bob", githubRecord())
	cfg := t.TempDir()
	withStore(t, cfg, func(*creds.FileStore) {})
	data, err := os.ReadFile(filepath.Join(sealedUnderOther, credentialStoreDir, sealedStoreFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, credentialStoreDir, sealedStoreFile), data, 0o600); err != nil {
		t.Fatal(err)
	}
	m, _ := loadedManager(t, cfg)

	row := viewFor(t, m, ghID)
	if row.Status != forgeReconnect || row.Error == nil || row.Error.Message != unopenableReason {
		t.Errorf("a record under a foreign key = %+v (%+v), want reconnect with %q", row, row.Error, unopenableReason)
	}
}

// A forge that does not answer a Gitea client's open at Load leaves the row
// retrying with no client, and the next check opens it once the forge answers
// again, where it read reconnect and waited for a new sign-in.
func TestLoad_AnUnansweredOpenRetriesAtTheNextCheck(t *testing.T) {
	isolateGit(t)
	f, toGitea := giteaFake(t)
	spec := localGiteaRecord()
	cfg := t.TempDir()
	withStore(t, cfg, func(store *creds.FileStore) {
		putRecord(t, store, spec.ID, staticCredential(t, &spec, "alice", "test-token"))
	})
	var down atomic.Bool
	down.Store(true)
	m, _ := newManager(t, cfg)
	m.open = func(ctx context.Context, conn forgeapi.Connection, opts ...forgeapi.Option) (*forgeapi.Client, error) {
		if down.Load() {
			opts = append(opts, forgeapi.WithWireTransport(deadWire{}))
		} else {
			opts = append(opts, toGitea)
		}
		return forgeapi.Open(ctx, conn, append(opts, forgeapi.WithRetries(0))...)
	}
	m.Load(t.Context())

	row := viewFor(t, m, spec.ID)
	if row.Status != forgeRetrying || row.Error == nil || row.Error.Kind != forgeapi.KindTransient.String() {
		t.Fatalf("row over a forge that did not answer the open = %+v (%+v), want retrying, transient", row, row.Error)
	}
	if _, err := m.reader(spec.ID); err == nil {
		t.Error("reader() of a row with no client = a handle, want none")
	}
	if _, err := m.check(t.Context(), spec.ID, checkBudget); err != nil {
		t.Fatalf("check() with the forge still down = %v", err)
	}
	if row := viewFor(t, m, spec.ID); row.Status != forgeRetrying {
		t.Errorf("row after a check with the forge still down = %+v, want retrying", row)
	}

	down.Store(false)
	if _, err := m.check(t.Context(), spec.ID, checkBudget); err != nil {
		t.Fatalf("check() = %v", err)
	}
	if row := viewFor(t, m, spec.ID); row.Status != forgeConnected || row.Username != "alice" {
		t.Errorf("row after a check with the forge back = %+v, want connected as alice", row)
	}
	if _, err := m.reader(spec.ID); err != nil {
		t.Errorf("reader() after the reopen = %v, want its handle", err)
	}
	if f.Sent("GET /user") == 0 {
		t.Error("the reopened client sent no identity read, want the check's")
	}
	if _, doc := storedRecord(t, m, spec.ID); doc.Standing != standingUsable {
		t.Errorf("stored standing = %q, want usable: an unanswered open is never saved", doc.Standing)
	}
}
