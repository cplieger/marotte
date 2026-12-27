package forges

// The check: the one writer of a connection's status after Load, run by the
// keeper for every usable row each pass and by the Check route.

import (
	"context"
	"crypto/x509"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/go/slogx/capture"
)

const ghID = "github:github.com"

func TestKeeper_ATemporaryFailureStaysUsableAndHeals(t *testing.T) {
	core := newWhoForge(t)
	core.answer(whoTransient, whoOK)
	m, changes := checkManager(t, core)
	k := NewKeeper(m)

	k.pass(t.Context())
	if got := viewFor(t, m, ghID); got.Status != forgeRetrying {
		t.Fatalf("row after a transient failure = %+v, want retrying", got)
	}
	if _, err := m.reader(ghID); err != nil {
		t.Errorf("reader() of a retrying row = %v, want its handle: an outage leaves the row usable", err)
	}
	k.pass(t.Context())
	if got := viewFor(t, m, ghID); got.Status != forgeConnected || got.Error != nil {
		t.Errorf("row after the forge answered again = %+v, want connected with no error", got)
	}
	if got := changes.all(); len(got) != 2 {
		t.Errorf("notified %+v, want one change into retrying and one out of it", got)
	}
}

func TestKeeper_APolicyOrTLSFailureStaysUsableAndHeals(t *testing.T) {
	for name, fault := range map[string]error{
		"a private address":    &net.DNSError{Err: "no such host", Name: "api.github.com"},
		"an unknown authority": x509.UnknownAuthorityError{},
	} {
		t.Run(name, func(t *testing.T) {
			core := newWhoForge(t)
			wire := &faultWire{next: core, fault: fault}
			m, _ := checkManager(t, wire)
			k := NewKeeper(m)

			k.pass(t.Context())
			if got := viewFor(t, m, ghID); got.Status != forgeRetrying {
				t.Errorf("row after a pass over %s = %+v, want retrying", name, got)
			}
			wire.fault = nil
			k.pass(t.Context())
			if got := viewFor(t, m, ghID); got.Status != forgeConnected {
				t.Errorf("row after the fault cleared = %+v, want connected", got)
			}
		})
	}
}

func TestKeeper_ADeadlineNamesTheHost(t *testing.T) {
	core := newWhoForge(t)
	core.block = make(chan struct{})
	m, _ := checkManager(t, core)

	if _, err := m.check(t.Context(), ghID, 50*time.Millisecond); err != nil {
		t.Fatalf("check() = %v, want a verdict", err)
	}
	got := viewFor(t, m, ghID)
	if got.Status != forgeRetrying || got.Error == nil || !strings.Contains(got.Error.Message, "no answer from github.com") {
		t.Errorf("row after a check the forge never answered = %+v, want retrying naming the host", got)
	}
}

func TestCheck_ACallerCancelWritesNoVerdict(t *testing.T) {
	t.Run("the caller leaves mid-request", func(t *testing.T) {
		core := newWhoForge(t)
		core.block = make(chan struct{})
		m, changes := checkManager(t, core)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, err := m.check(ctx, ghID, checkBudget)
			done <- err
		}()
		waitFor(t, "the identity read to start", func() bool { return core.calls() == 1 })
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("check() after its caller left = %v, want the caller's own error", err)
		}
		if got := viewFor(t, m, ghID); got.Status != forgeConnected || got.CheckedAt != 0 || len(changes.all()) != 0 {
			t.Errorf("row after a cancelled check = %+v with changes %+v, want it untouched", got, changes.all())
		}
	})
	t.Run("the id lock is held past the budget", func(t *testing.T) {
		core := newWhoForge(t)
		m, _ := checkManager(t, core)
		unlock, err := m.locks.Lock(t.Context(), ghID)
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		done := make(chan error, 1)
		go func() {
			_, err := m.check(t.Context(), ghID, 50*time.Millisecond)
			done <- err
		}()
		select {
		case err := <-done:
			if !errors.Is(err, errCheckBusy) {
				t.Errorf("check() behind a held lock = %v, want errCheckBusy", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("check() behind a held lock did not give up at its budget")
		}
		if got := viewFor(t, m, ghID); got.Status != forgeConnected || got.CheckedAt != 0 || core.calls() != 0 {
			t.Errorf("row %+v after %d forge requests, want it untouched and nothing sent", got, core.calls())
		}
	})
}

// checkAsync runs check on ctx and answers its result channel.
func checkAsync(ctx context.Context, m *Manager, budget time.Duration) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := m.check(ctx, ghID, budget)
		done <- err
	}()
	return done
}

// A verdict write that meets a refresh in flight waits for it inside the
// check's budget: the budget ending installs the fallback, the caller leaving
// installs nothing, and neither writes the record.
func TestCheck_TheSettingsWriteEndsWithTheCheck(t *testing.T) {
	t.Run("a refresh held past the budget", func(t *testing.T) {
		core := newWhoForge(t)
		core.answer(whoForbidden)
		m, _ := checkManager(t, core)
		before, _ := storedRecord(t, m, ghID)
		refreshingWrites(t, m)

		select {
		case err := <-checkAsync(t.Context(), m, 200*time.Millisecond):
			if err != nil {
				t.Fatalf("check() = %v, want the fallback installed", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("check() behind a refresh in flight did not end at its budget")
		}
		got := viewFor(t, m, ghID)
		if got.Status != forgeRetrying || got.Error == nil || !strings.Contains(got.Error.Message, errSaveTimedOut.Error()) {
			t.Errorf("row after a save that ran out of time = %+v, want retrying naming the late save", got)
		}
		if after, doc := storedRecord(t, m, ghID); !sameSettings(&after, &before) || doc.Standing != standingUsable {
			t.Errorf("record after the late save holds standing %q, want its settings unchanged", doc.Standing)
		}
	})
	t.Run("the caller leaves during the wait", func(t *testing.T) {
		core := newWhoForge(t)
		core.answer(whoForbidden)
		m, changes := checkManager(t, core)
		before, _ := storedRecord(t, m, ghID)
		held := refreshingWrites(t, m)
		ctx, cancel := context.WithCancel(t.Context())

		done := checkAsync(ctx, m, checkBudget)
		select {
		case <-held.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("Setup: the check's settings write never met the refresh")
		}
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("check() after its caller left = %v, want the caller's own error", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("check() did not end when its caller left during the wait")
		}
		close(held.release)
		if got := viewFor(t, m, ghID); got.Status != forgeConnected || got.CheckedAt != 0 || len(changes.all()) != 0 {
			t.Errorf("row after a check whose caller left = %+v with changes %+v, want it untouched", got, changes.all())
		}
		if after, _ := storedRecord(t, m, ghID); !sameSettings(&after, &before) {
			t.Error("the record's settings changed after the caller left, want them as they were")
		}
	})
	t.Run("a refresh that settles in time", func(t *testing.T) {
		core := newWhoForge(t)
		core.answer(whoForbidden)
		m, _ := checkManager(t, core)
		held := refreshingWrites(t, m)

		done := checkAsync(t.Context(), m, checkBudget)
		<-held.entered
		close(held.release)
		if err := <-done; err != nil {
			t.Fatalf("check() = %v", err)
		}
		if got := viewFor(t, m, ghID); got.Status != forgeRefused {
			t.Errorf("row after the refresh settled = %+v, want refused", got)
		}
		if _, doc := storedRecord(t, m, ghID); doc.Standing != standingRefused {
			t.Errorf("stored standing = %q, want refused: the write retried after the refresh", doc.Standing)
		}
	})
	t.Run("a forge that never answers", func(t *testing.T) {
		isolateGit(t)
		cfg := t.TempDir()
		seedStanding(t, cfg, githubRecord(), standingRefused)
		core := newWhoForge(t)
		core.block = make(chan struct{})
		m, _ := loadedManager(t, cfg, reach(core)...)

		if _, err := m.check(t.Context(), ghID, 2*time.Second); err != nil {
			t.Fatalf("check() = %v", err)
		}
		if got := viewFor(t, m, ghID); got.Status != forgeRetrying || got.Error == nil ||
			!strings.Contains(got.Error.Message, "no answer from github.com") {
			t.Errorf("row after a check the forge never answered = %+v, want retrying naming the host", got)
		}
		if _, doc := storedRecord(t, m, ghID); doc.Standing != standingUsable {
			t.Errorf("stored standing = %q, want usable, saved in the budget's held-back share", doc.Standing)
		}
	})
}

func TestCheck_ARefusalStopsTheKeeperUntilCheck(t *testing.T) {
	core := newWhoForge(t)
	core.answer(whoForbidden)
	m, _ := checkManager(t, core)
	k := NewKeeper(m)

	k.pass(t.Context())
	if got := viewFor(t, m, ghID); got.Status != forgeRefused {
		t.Fatalf("row after a 403 = %+v, want refused", got)
	}
	k.pass(t.Context())
	if n := core.calls(); n != 1 {
		t.Errorf("the forge saw %d identity reads after a second pass, want 1: a refused row waits for a Check", n)
	}
	core.answer(whoOK)
	if _, err := m.check(t.Context(), ghID, checkBudget); err != nil {
		t.Fatalf("Check() = %v", err)
	}
	if got := viewFor(t, m, ghID); got.Status != forgeConnected {
		t.Errorf("row after a Check with the forge fixed = %+v, want connected", got)
	}
}

func TestStatus_EachTransitionClearsThePrior(t *testing.T) {
	core := newWhoForge(t)
	m, _ := checkManager(t, core)
	steps := []struct {
		answer whoAnswer
		status ForgeStatus
		kind   string
	}{
		{whoTransient, forgeRetrying, "transient"},
		{whoForbidden, forgeRefused, "forbidden"},
		{whoOK, forgeConnected, ""},
	}
	for _, s := range steps {
		core.answer(s.answer)
		if _, err := m.check(t.Context(), ghID, checkBudget); err != nil {
			t.Fatalf("check() = %v", err)
		}
		got := viewFor(t, m, ghID)
		switch {
		case got.Status != s.status:
			t.Errorf("row = %+v, want %s", got, s.status)
		case s.kind == "" && got.Error != nil:
			t.Errorf("connected row carries %+v, want no error left from before", got.Error)
		case s.kind != "" && (got.Error == nil || got.Error.Kind != s.kind):
			t.Errorf("%s row carries %+v, want only its own %s error", s.status, got.Error, s.kind)
		}
	}
}

// Installs swap whole values under the lock, so readers running beside a
// keeper flipping a row never see one half built (the race detector is the
// assertion).
func TestCheck_AMemoryOnlyInstallRacesNoReader_Concurrent(t *testing.T) {
	core := newWhoForge(t)
	m, _ := checkManager(t, core)
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for ctx.Err() == nil {
				_ = m.List()
				if h, err := m.reader(ghID); err == nil && h.id != ghID {
					t.Errorf("reader() answered %q, want %s", h.id, ghID)
				}
				_ = m.readers()
			}
		})
	}
	for i := range 50 {
		if i%2 == 0 {
			core.answer(whoTransient)
		} else {
			core.answer(whoOK)
		}
		if _, err := m.check(t.Context(), ghID, checkBudget); err != nil {
			t.Fatalf("check() = %v", err)
		}
	}
	cancel()
	wg.Wait()
}

// A revival drops the cached capabilities, so their next read answers the
// grant the reviving check read, a scope added on the forge meanwhile included.
func TestCheck_AStatusChangeEvictsCapabilities(t *testing.T) {
	core := newWhoForge(t)
	core.SetUser(&githubtest.User{ID: 7, Login: "bob", Name: "Bob", Scopes: []string{"repo"}})
	m, _ := checkManager(t, core)
	mux := repoRoutes(m)
	if _, caps := capsOf(t, m, ghID); strings.Contains(grantDetail(&caps), "workflow") {
		t.Fatalf("Setup: capabilities before the scope was added = %+v, want no workflow scope", caps.Grant)
	}
	core.SetUser(&githubtest.User{ID: 7, Login: "bob", Name: "Bob", Scopes: []string{"repo", "workflow"}})
	if _, caps := capsOf(t, m, ghID); strings.Contains(grantDetail(&caps), "workflow") {
		t.Fatalf("Setup: capabilities with nothing changed on the row = %+v, want them served from the cache", caps.Grant)
	}
	core.answer(whoForbidden, whoOK)
	for range 2 {
		if _, err := m.check(t.Context(), ghID, checkBudget); err != nil {
			t.Fatalf("check() = %v", err)
		}
	}
	if got := viewFor(t, m, ghID); got.Status != forgeConnected {
		t.Fatalf("Setup: row after refused then fixed = %+v, want connected", got)
	}

	if rec := getRoute(t, mux, githubCapsPath); rec.Code != http.StatusOK {
		t.Fatalf("GET capabilities = %d %s", rec.Code, rec.Body)
	}
	if _, caps := capsOf(t, m, ghID); !strings.Contains(grantDetail(&caps), "workflow") {
		t.Errorf("capabilities after the revival = %+v, want the grant the reviving check read, workflow among it", caps.Grant)
	}
}

func abs(n int64) int64 { return max(n, -n) }

// grantDetail is the evidence detail of caps's merge-state grant.
func grantDetail(caps *Capabilities) string {
	return caps.Grant[string(forgeapi.CapReadMergeState)].Detail
}

func TestCheck_ARenewedRateLimitNotifies(t *testing.T) {
	core := newWhoForge(t)
	core.Answer("GET /user", http.StatusTooManyRequests, http.Header{"Retry-After": {"1"}}, `{"message":"slow down"}`)
	m, changes := checkManager(t, core)
	k := NewKeeper(m)

	k.pass(t.Context())
	first := viewFor(t, m, ghID)
	time.Sleep(1100 * time.Millisecond) // past the stated limit, so the next check reaches the forge
	k.pass(t.Context())
	second := viewFor(t, m, ghID)

	if first.Error == nil || first.Error.RetryAt != first.CheckedAt+1000 {
		t.Fatalf("first limited row = %+v, want retry_at its check's end plus 1 s", first)
	}
	if second.Error == nil || second.Error.RetryAt != second.CheckedAt+1000 || second.Error.RetryAt == first.Error.RetryAt ||
		second.Error.Kind != first.Error.Kind || core.calls() != 2 {
		t.Errorf("second limited row = %+v after %+v and %d identity reads, want the forge read again and the wait "+
			"counted from its own end", second, first, core.calls())
	}
	if got := changes.all(); len(got) != 2 {
		t.Errorf("two limited passes notified %+v, want two: the renewed wait is news", got)
	}

	t.Run("a pass inside the limit", func(t *testing.T) {
		core := newWhoForge(t)
		core.Answer("GET /user", http.StatusTooManyRequests, http.Header{"Retry-After": {"60"}}, `{"message":"slow down"}`)
		m, _ := checkManager(t, core)
		k := NewKeeper(m)
		k.pass(t.Context())
		first := viewFor(t, m, ghID)
		k.pass(t.Context())
		second := viewFor(t, m, ghID)
		if core.calls() != 1 || second.Status != forgeRetrying || second.Error == nil ||
			second.Error.Kind != forgeapi.KindDeferred.String() || abs(second.Error.RetryAt-first.Error.RetryAt) > 1000 {
			t.Errorf("row after a pass inside the limit = %+v after %d identity reads, want retrying, deferred, "+
				"the limit's own end and no request", second.Error, core.calls())
		}
	})

	t.Run("two healthy passes", func(t *testing.T) {
		m, changes := checkManager(t, newWhoForge(t))
		k := NewKeeper(m)
		k.pass(t.Context())
		k.pass(t.Context())
		if got := changes.all(); len(got) != 1 {
			t.Errorf("two healthy passes notified %+v, want only the first's new login: a moved checked_at is not news", got)
		}
	})
}

// keeperDone is the attributes of each keeper done line a capture recorded.
func keeperDone(logs *capture.Recorder) []map[string]any {
	var out []map[string]any
	for _, r := range logs.Records() {
		if r.Message != "forges: keeper pass done" {
			continue
		}
		attrs := map[string]any{}
		r.Attrs(func(a slog.Attr) bool {
			attrs[a.Key] = a.Value.Any()
			return true
		})
		out = append(out, attrs)
	}
	return out
}

func TestCheck_AReconnectRowIsNeverSent(t *testing.T) {
	isolateGit(t)
	cfg := t.TempDir()
	marked, standing, expired := githubRecord(), gitlabRecord(), specFor(KindGitea, "gitea.test")
	expired.WebBaseURL = "https://gitea.test"
	withStore(t, cfg, func(store *creds.FileStore) {
		cred := staticCredential(t, &marked, "bob", "test-token")
		cred.Usability = creds.UsabilityReconnectRequired
		putRecord(t, store, marked.ID, cred)
		cred = staticCredential(t, &standing, "bob", "test-token")
		cred.Settings = testSettings(t, &standing, standingReconnect)
		putRecord(t, store, standing.ID, cred)
		cred = staticCredential(t, &expired, "bob", "test-token")
		cred.Issued, cred.Expiry = time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour)
		putRecord(t, store, expired.ID, cred)
	})
	core := newWhoForge(t)
	m, changes := loadedManager(t, cfg, reach(core)...)
	mux := repoRoutes(m)
	storePath := filepath.Join(cfg, credentialStoreDir, sealedStoreFile)
	before := fileBytes(t, storePath)

	for _, id := range []string{marked.ID, standing.ID, expired.ID} {
		row := viewFor(t, m, id)
		if row.Status != forgeReconnect {
			t.Fatalf("Setup: %s = %+v, want reconnect", id, row)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/forges/"+id+"/probe", nil))
		if body := decodeBody(t, rec); rec.Code != http.StatusConflict || body["code"] != codeReconnectRequired ||
			body["error"] != errReconnectRequired.Error() {
			t.Errorf("Check of %s = %d %v, want 409 reconnect_required with its sentence", id, rec.Code, body)
		}
		if after := viewFor(t, m, id); !reflect.DeepEqual(after, row) {
			t.Errorf("row %s after the Check = %+v, want it untouched %+v", id, after, row)
		}
	}
	logs := capture.Default(t)
	NewKeeper(m).pass(t.Context())

	if core.calls() != 0 || len(core.Requests()) != 0 || len(changes.all()) != 0 {
		t.Errorf("the forge saw %d requests and %d changes were notified, want none", len(core.Requests()), len(changes.all()))
	}
	if fileBytes(t, storePath) != before {
		t.Error("a Check or a pass over reconnect rows rewrote the store, want it byte-identical")
	}
	if done := keeperDone(logs); len(done) != 1 || done[0]["checked"] != int64(0) {
		t.Errorf("the pass's done line = %v, want checked 0", done)
	}
}

func TestKeeper_LogsAStartAndADoneLinePerPass(t *testing.T) {
	m, _ := checkManager(t, newWhoForge(t))
	logs := capture.Default(t)
	k := NewKeeper(m)

	k.pass(t.Context())
	k.pass(t.Context())

	starts := 0
	for _, r := range logs.Records() {
		if r.Message == "forges: keeper pass started" && r.Level == slog.LevelInfo {
			starts++
		}
	}
	done := keeperDone(logs)
	if starts != 2 || len(done) != 2 {
		t.Fatalf("two passes logged %d start and %d done lines, want two of each", starts, len(done))
	}
	for _, key := range []string{"connections", "checked", "changed", "duration", "hits", "misses", "saved", "bytes"} {
		if _, ok := done[1][key]; !ok {
			t.Errorf("the done line %v carries no %q", done[1], key)
		}
	}
	if done[1]["connections"] != int64(1) || done[1]["checked"] != int64(1) {
		t.Errorf("the done line = %v, want one connection checked", done[1])
	}

	t.Run("a pass cancelled mid-check", func(t *testing.T) {
		core := newWhoForge(t)
		core.block = make(chan struct{})
		m, _ := checkManager(t, core)
		addConnections(t, m, "bob", gitlabRecord())
		logs := capture.Default(t)
		ctx, cancel := context.WithCancel(t.Context())
		finished := make(chan struct{})
		go func() {
			NewKeeper(m).pass(ctx)
			close(finished)
		}()
		waitFor(t, "the first check's identity read", func() bool { return core.calls() == 1 })
		cancel()
		<-finished

		starts := 0
		for _, r := range logs.Records() {
			if r.Message == "forges: keeper pass started" {
				starts++
			}
		}
		done := keeperDone(logs)
		if starts != 1 || len(done) != 1 {
			t.Fatalf("a cancelled pass logged %d start and %d done lines, want one of each", starts, len(done))
		}
		if done[0]["connections"] != int64(2) || done[0]["checked"] != int64(0) || core.calls() != 1 {
			t.Errorf("the done line = %v after %d identity reads, want two connections, none checked, the second never sent",
				done[0], core.calls())
		}
		for _, r := range logs.Records() {
			if r.Level >= slog.LevelWarn {
				t.Errorf("a cancelled pass logged %s %q, want no warning: nothing failed", r.Level, r.Message)
			}
		}
	})
}

// faultWire fails every request with fault while it is set, else sends it on
// to next.
type faultWire struct {
	next  *whoForge
	fault error
}

func (w *faultWire) Connection() (forgeapi.Connection, []forgeapi.Option) {
	conn, opts := w.next.Connection()
	return conn, append(opts, forgeapi.WithWireTransport(w))
}

func (w *faultWire) RoundTrip(r *http.Request) (*http.Response, error) {
	if w.fault != nil {
		return nil, w.fault
	}
	return w.next.RoundTrip(r)
}

// seedStanding stores spec in configDir signed in as bob, its settings
// holding st.
func seedStanding(t *testing.T, configDir string, spec connectionSpec, st standing) {
	t.Helper()
	withStore(t, configDir, func(store *creds.FileStore) {
		cred := staticCredential(t, &spec, "bob", "test-token")
		cred.Settings = testSettings(t, &spec, st)
		putRecord(t, store, spec.ID, cred)
	})
}

// sameSettings reports whether a and b hold the same settings.
func sameSettings(a, b *creds.Record) bool {
	return string(a.Settings.Reveal()) == string(b.Settings.Reveal())
}
