package forges

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
	"github.com/cplieger/go/masked"
)

// testHelperBin is the marotte binary every test manager's git helper names.
const testHelperBin = "/opt/marotte/marotte"

// specFor is a valid connection on host.
func specFor(kind Kind, host string) connectionSpec {
	return connectionSpec{ID: MakeID(kind, host), Kind: kind, Host: host}
}

func githubRecord() connectionSpec {
	s := specFor(KindGitHub, "github.com")
	s.WebBaseURL = "https://github.com"
	return s
}

// reacher is a forgeapi test fake: the connection reaching it and the options
// that send a client's requests to it.
type reacher interface {
	Connection() (forgeapi.Connection, []forgeapi.Option)
}

// reach is the options a manager's clients take to read f.
func reach(f reacher) []forgeapi.Option {
	_, opts := f.Connection()
	return opts
}

// testGitHub is a github.com fake every token of which signs in as bob.
func testGitHub(t *testing.T) *githubtest.Fake {
	t.Helper()
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	f.SetUser(&githubtest.User{ID: 7, Login: "bob", Name: "Bob", Email: "bob@example.com"})
	return f
}

// openTestStore opens configDir's store and key file until the test ends.
// A manager over configDir cannot open them while it is open.
func openTestStore(t *testing.T, configDir string) *creds.FileStore {
	t.Helper()
	cs, reason := openCredentialStore(t.Context(), configDir)
	if cs == nil {
		t.Fatalf("Setup: open the store: %s", reason)
	}
	t.Cleanup(func() { _ = cs.close() })
	return cs.store
}

// withStore runs fn over configDir's store, closed again before it returns.
func withStore(t *testing.T, configDir string, fn func(*creds.FileStore)) {
	t.Helper()
	cs, reason := openCredentialStore(t.Context(), configDir)
	if cs == nil {
		t.Fatalf("Setup: open the store: %s", reason)
	}
	defer func() {
		if err := cs.close(); err != nil {
			t.Errorf("close the store: %v", err)
		}
	}()
	fn(cs.store)
}

// staticCredential is spec's record holding a static token for account, bound
// to spec's destination and holding spec as its usable settings.
func staticCredential(t *testing.T, spec *connectionSpec, account, token string) creds.Record {
	t.Helper()
	conn, opts := connectionFor(spec), connOptions(spec)
	dest, err := forgeapi.DestinationOf(conn, opts...)
	if err != nil {
		t.Fatalf("Setup: %s's destination: %v", spec.ID, err)
	}
	digest, err := creds.DigestDestination(conn, opts...)
	if err != nil {
		t.Fatalf("Setup: %s's destination digest: %v", spec.ID, err)
	}
	return creds.Record{
		Family: spec.Kind.family(), WebBaseURL: dest.Web(), Kind: forgeapi.CredKindStatic,
		Token: masked.NewSecret(token), Issued: time.Now().Truncate(time.Second), Account: account,
		Destination: digest, Settings: testSettings(t, spec, standingUsable),
	}
}

// testSettings is spec and st as a record's settings.
func testSettings(t *testing.T, spec *connectionSpec, st standing) creds.Settings {
	t.Helper()
	data, err := settingsOf(spec, st)
	if err != nil {
		t.Fatalf("Setup: %s's settings: %v", spec.ID, err)
	}
	set, err := creds.NewSettings(data)
	if err != nil {
		t.Fatalf("Setup: %s's settings: %v", spec.ID, err)
	}
	return set
}

// putRecord creates or replaces the record under key with rec, as a new
// credential lineage.
func putRecord(t *testing.T, store creds.Store, key string, rec creds.Record) {
	t.Helper()
	e, err := store.Load(key)
	if err != nil {
		t.Fatalf("Setup: load %s: %v", key, err)
	}
	var ok bool
	if e.Present {
		rec.Binding = 0
		_, ok, err = store.Replace(key, e.Record, rec)
	} else {
		_, ok, err = store.Create(key, e.AbsentAt, rec)
	}
	if err != nil || !ok {
		t.Fatalf("Setup: save %s = %t, %v", key, ok, err)
	}
}

// seedConnections stores specs in configDir, each with a static token for
// account.
func seedConnections(t *testing.T, configDir, account string, specs ...connectionSpec) {
	t.Helper()
	withStore(t, configDir, func(store *creds.FileStore) {
		for i := range specs {
			putRecord(t, store, specs[i].ID, staticCredential(t, &specs[i], account, "test-token"))
		}
	})
}

// liveStore is m's open store.
func liveStore(t *testing.T, m *Manager) creds.Store {
	t.Helper()
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.store == nil {
		t.Fatalf("Setup: m holds no store: %s", m.health)
	}
	return m.store
}

// changeLog records every change a manager notifies.
type changeLog struct {
	got []Change
	mu  sync.Mutex
}

func (l *changeLog) notify(_ context.Context, c Change) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.got = append(l.got, c)
}

func (l *changeLog) all() []Change {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.got)
}

// newManager is a Manager over configDir with a fixed helper binary, its
// clients taking opts, not yet loaded. It is closed at the test's end.
func newManager(t *testing.T, configDir string, opts ...forgeapi.Option) (*Manager, *changeLog) {
	t.Helper()
	log := &changeLog{}
	m := NewManager(configDir, log.notify)
	t.Cleanup(func() { closeManager(t, m) })
	m.executable = func() (string, error) { return testHelperBin, nil }
	m.extraOpts = opts
	return m, log
}

// closeManager ends m's background reads, so none outlives the test that
// started it, then releases its store. Its own context: t's is already
// cancelled in a cleanup.
func closeManager(t *testing.T, m *Manager) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := m.Shutdown(ctx); err != nil {
		t.Errorf("Shutdown() = %v, want nil", err)
	}
	if err := m.Close(); err != nil {
		t.Errorf("Close() = %v, want nil", err)
	}
}

// loadedManager is newManager after its boot Load.
func loadedManager(t *testing.T, configDir string, opts ...forgeapi.Option) (*Manager, *changeLog) {
	t.Helper()
	m, log := newManager(t, configDir, opts...)
	m.Load(t.Context())
	return m, log
}

// recordManager is a loaded manager holding github.com signed in as bob, read
// through f.
func recordManager(t *testing.T, f reacher) *Manager {
	t.Helper()
	rec := githubRecord()
	return recordManagerFor(t, &rec, f)
}

// recordManagerFor is a loaded manager holding spec signed in as bob, read
// through f.
func recordManagerFor(t *testing.T, spec *connectionSpec, f reacher) *Manager {
	t.Helper()
	stubPath(t)
	cfg := t.TempDir()
	seedConnections(t, cfg, "bob", *spec)
	m, _ := loadedManager(t, cfg, reach(f)...)
	return m
}

// checkManager is a loaded manager holding github.com signed in as bob, read
// through f, with its change log, git isolated.
func checkManager(t *testing.T, f reacher) (*Manager, *changeLog) {
	t.Helper()
	isolateGit(t)
	cfg := t.TempDir()
	seedConnections(t, cfg, "bob", githubRecord())
	return loadedManager(t, cfg, reach(f)...)
}

// widenStore makes m's credential store unreadable, as a directory widened to
// 0750 is, and reloads; the returned func narrows it again.
func widenStore(t *testing.T, m *Manager) (restore func()) {
	t.Helper()
	dir := filepath.Join(m.configDir, credentialStoreDir)
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatalf("Setup: widen the store: %v", err)
	}
	restore = func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Errorf("narrow the store: %v", err)
		}
	}
	t.Cleanup(restore)
	m.Load(t.Context())
	return restore
}

// viewFor is id's view, failing the test when it has no row.
func viewFor(t *testing.T, m *Manager, id string) ConfiguredForge {
	t.Helper()
	v, ok := m.view(id)
	if !ok {
		t.Fatalf("no row for %s", id)
	}
	return v
}

// markReconnect replaces connection id's credential with one a refresh
// marked dead and reloads m, so its row reads reconnect.
func markReconnect(t *testing.T, m *Manager, id string) {
	t.Helper()
	store := liveStore(t, m)
	e, err := store.Load(id)
	if err != nil || !e.Present {
		t.Fatalf("Setup: load %s = %t, %v", id, e.Present, err)
	}
	rec := e.Record
	rec.Token, rec.Usability = masked.NewSecret("dead-token"), creds.UsabilityReconnectRequired
	putRecord(t, store, id, rec)
	m.Load(t.Context())
}

// addConnections stores specs in m's store, each with a static token for
// account, and reloads m.
func addConnections(t *testing.T, m *Manager, account string, specs ...connectionSpec) {
	t.Helper()
	store := liveStore(t, m)
	for i := range specs {
		putRecord(t, store, specs[i].ID, staticCredential(t, &specs[i], account, "test-token"))
	}
	m.Load(t.Context())
}

var (
	errTransient    = &forgeapi.Error{Op: "Whoami", Kind: forgeapi.KindTransient, Message: "no route to host"}
	errForbidden    = &forgeapi.Error{Op: "Whoami", Kind: forgeapi.KindForbidden, Status: 403, Message: "an IP allowlist refused"}
	errUnauthorized = &forgeapi.Error{Op: "Whoami", Kind: forgeapi.KindUnauthorized, Status: 401}
)

// helperRegistered reports whether git's config names marotte's credential
// helper over configDir for host's origin, which is how git reaches a
// connection's credential.
func helperRegistered(t *testing.T, configDir, host string) bool {
	t.Helper()
	return slices.Contains(helperValuesFor(t, "https://"+host), mustHelperValue(t, testHelperBin, configDir))
}

// restarted closes m and answers a second manager over its directory after
// its boot Load, as a restart reads it, building clients as m does.
func restarted(t *testing.T, m *Manager) *Manager {
	t.Helper()
	closeManager(t, m)
	again, _ := newManager(t, m.configDir, m.extraOpts...)
	again.open = m.open
	again.Load(t.Context())
	return again
}

// fileBytes is path's content, "" when it is absent.
func fileBytes(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// storeLog is a credential store that records each write by key, in order,
// beside an event a test notes, and can fail every write. The store a
// deferred read hands out writes through the same log.
type storeLog struct {
	creds.Store
	*writeLog
}

// writeLog is what every store of one storeLog shares.
type writeLog struct {
	events []string
	fail   atomic.Bool
	mu     sync.Mutex
}

// errWriteRefused is every write of a failing storeLog.
var errWriteRefused = errors.New("the disk refused the write")

func (s *writeLog) note(event string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, event)
}

func (s *writeLog) log() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.events)
}

func (s *storeLog) Deferred(e *creds.Events) creds.Store {
	return &storeLog{Store: s.Store.Deferred(e), writeLog: s.writeLog}
}

func (s *storeLog) Create(key string, absentAt uint64, rec creds.Record) (creds.Record, bool, error) {
	s.note("create " + key)
	if s.fail.Load() {
		return creds.Record{}, false, errWriteRefused
	}
	return s.Store.Create(key, absentAt, rec)
}

func (s *storeLog) Replace(key string, prev, next creds.Record) (creds.Record, bool, error) {
	s.note("replace " + key)
	if s.fail.Load() {
		return creds.Record{}, false, errWriteRefused
	}
	return s.Store.Replace(key, prev, next)
}

func (s *storeLog) Remove(key string, prev creds.Record) (bool, error) {
	s.note("remove " + key)
	if s.fail.Load() {
		return false, errWriteRefused
	}
	return s.Store.Remove(key, prev)
}

// logStore puts a storeLog over m's store, which every later settings write,
// sign-in, sign-out and Load uses.
func logStore(t *testing.T, m *Manager) *storeLog {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	fs, ok := m.store.(*creds.FileStore)
	if !ok {
		t.Fatalf("Setup: m's store is %T, want the file store", m.store)
	}
	s := &storeLog{Store: fs, writeLog: &writeLog{}}
	cs, err := newConnectors(s, &m.persist, m.extraOpts)
	if err != nil {
		t.Fatalf("Setup: connectors over the logged store: %v", err)
	}
	m.custody.connectors.close()
	m.custody.connectors, m.store = cs, s
	return s
}

// failingWrites makes every write through m's store fail while its records
// stay readable and unchanged; the returned func lets them through again.
func failingWrites(t *testing.T, m *Manager) (restore func()) {
	t.Helper()
	s := logStore(t, m)
	s.fail.Store(true)
	return func() { s.fail.Store(false) }
}

// stubForge answers a family client's requests by path, as the wire under it,
// and records each request's method and path.
type stubForge struct {
	routes map[string]http.HandlerFunc
	seen   []string
	// validators is each request's If-None-Match, in order.
	validators []string
	mu         sync.Mutex
}

func newStubForge() *stubForge { return &stubForge{routes: map[string]http.HandlerFunc{}} }

func (s *stubForge) handle(path string, h http.HandlerFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.routes[path] = h
}

// answer serves path with status and body, a JSON content type and headers.
func (s *stubForge) answer(path string, status int, body string, headers ...string) {
	s.handle(path, func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i+1 < len(headers); i += 2 {
			w.Header().Set(headers[i], headers[i+1])
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	})
}

func (s *stubForge) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.seen)
}

func (s *stubForge) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	s.seen = append(s.seen, r.Method+" "+r.URL.Path)
	s.validators = append(s.validators, r.Header.Get("If-None-Match"))
	h, ok := s.routes[r.URL.Path]
	s.mu.Unlock()
	rec := httptest.NewRecorder()
	if ok {
		h(rec, r)
	} else {
		rec.Header().Set("Content-Type", "application/json")
		rec.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(rec, `{"message":"Not Found"}`)
	}
	resp := rec.Result()
	resp.Request = r
	return resp, nil
}

func (s *stubForge) validatorsOf() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.validators)
}

func decodeJSON(t *testing.T, rec *httptest.ResponseRecorder, v any) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("answer = %d %s, want 200", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
}

// mountedFake is a gitlabtest or giteatest fake, served below a mount path of
// its own on a loopback port.
type mountedFake interface {
	WebURL() string
}

// toFake sends every request a client makes to f, below its mount, whatever
// instance the connection names.
func toFake(t *testing.T, f mountedFake) forgeapi.Option {
	t.Helper()
	return forgeapi.WithWireTransport(wireTo(t, f))
}

// wireTo is the wire toFake sends a client's requests through.
func wireTo(t *testing.T, f mountedFake) http.RoundTripper {
	t.Helper()
	u, err := url.Parse(f.WebURL())
	if err != nil {
		t.Fatalf("Setup: the fake's web root: %v", err)
	}
	return fakeWire{to: u, rt: http.DefaultTransport}
}

// rootedAt is an origin on a loopback port of its own that serves f's mount
// at its root, as a self-hosted instance's web base must be served.
func rootedAt(t *testing.T, f mountedFake) string {
	t.Helper()
	u, err := url.Parse(f.WebURL())
	if err != nil {
		t.Fatalf("Setup: the fake's web root: %v", err)
	}
	proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(u)
		r.Out.Host = r.In.Host
	}}
	srv := httptest.NewServer(proxy)
	t.Cleanup(srv.Close)
	return srv.URL
}

// mountedSpec is a connection of kind on a loopback origin serving f, private
// and plaintext as it needs.
func mountedSpec(t *testing.T, kind Kind, f mountedFake) connectionSpec {
	t.Helper()
	web := rootedAt(t, f)
	spec := specFor(kind, strings.TrimPrefix(web, "http://"))
	spec.WebBaseURL, spec.PrivateAddresses, spec.PlaintextHTTP = web, true, true
	return spec
}

// fakeWire sends every request to the origin and below the mount path of to,
// answering as the address the client asked, so a client reads no redirect
// into the reroute.
type fakeWire struct {
	rt http.RoundTripper
	to *url.URL
}

func (w fakeWire) RoundTrip(r *http.Request) (*http.Response, error) {
	out := r.Clone(r.Context())
	out.URL.Scheme, out.URL.Host, out.Host = w.to.Scheme, w.to.Host, w.to.Host
	out.URL.Path, out.URL.RawPath = w.to.Path+r.URL.Path, ""
	if r.URL.RawPath != "" {
		out.URL.RawPath = w.to.Path + r.URL.RawPath
	}
	resp, err := w.rt.RoundTrip(out)
	if resp != nil {
		resp.Request = r
	}
	return resp, err
}

// testGitLab is a gitlab.com stand-in every token of which signs in as
// username, and the option that reaches it.
func testGitLab(t *testing.T, username string) (*gitlabtest.Fake, forgeapi.Option) {
	t.Helper()
	f := gitlabtest.New(t)
	f.SetUser(&gitlabtest.User{ID: 1, Username: username, NamespaceID: 11, Scopes: []string{"api"}})
	return f, toFake(t, f)
}

// testKey is a cache key of github.com's repository v1.6f2f72 read through
// account testAccount.
func testKey(page string) cacheKey {
	return listKey(testForge, testAccount, "v1.6f2f72", page, "")
}

// githubWire sends a client's requests to github.com fake f, as the fake's own
// reroute does.
func githubWire(t *testing.T, f *githubtest.Fake) http.RoundTripper {
	t.Helper()
	u, err := url.Parse(f.APIURL())
	if err != nil {
		t.Fatalf("Setup: the fake's API root: %v", err)
	}
	return rerouteTo{host: u.Host}
}

type rerouteTo struct{ host string }

func (w rerouteTo) RoundTrip(r *http.Request) (*http.Response, error) {
	out := r.Clone(r.Context())
	out.URL.Scheme, out.URL.Host, out.Host = "http", w.host, r.URL.Host
	resp, err := http.DefaultTransport.RoundTrip(out)
	if resp != nil {
		resp.Request = r
	}
	return resp, err
}

// whoAnswer is one answer a whoForge gives GET /user: the fake's own where it
// is zero, status and body where status is set, a dead network where fail is.
type whoAnswer struct {
	body   string
	status int
	fail   bool
}

// The identity answers the check tests script.
var (
	whoOK           = whoAnswer{}
	whoTransient    = whoAnswer{fail: true}
	whoUnauthorized = whoAnswer{status: http.StatusUnauthorized, body: `{"message":"Bad credentials"}`}
	whoForbidden    = whoAnswer{status: http.StatusForbidden, body: `{"message":"an IP allowlist refused"}`}
)

// whoForge is a github.com fake, bob's, whose GET /user answers a script, the
// last answer repeating; block, when set, holds each identity read until it
// closes or the read's context ends. Its clients make no retry.
type whoForge struct {
	*githubtest.Fake
	wire   http.RoundTripper
	block  chan struct{}
	script []whoAnswer
	reads  int
	mu     sync.Mutex
}

func newWhoForge(t *testing.T) *whoForge {
	t.Helper()
	f := testGitHub(t)
	return &whoForge{Fake: f, wire: githubWire(t, f)}
}

// answer replaces the script.
func (w *whoForge) answer(script ...whoAnswer) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.script = script
}

// calls is how many identity reads reached w.
func (w *whoForge) calls() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.reads
}

func (w *whoForge) Connection() (forgeapi.Connection, []forgeapi.Option) {
	conn, opts := w.Fake.Connection()
	return conn, append(opts, forgeapi.WithWireTransport(w), forgeapi.WithRetries(0))
}

func (w *whoForge) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodGet || r.URL.Path != "/user" {
		return w.wire.RoundTrip(r)
	}
	w.mu.Lock()
	w.reads++
	var a whoAnswer
	if len(w.script) > 0 {
		a = w.script[0]
		if len(w.script) > 1 {
			w.script = w.script[1:]
		}
	}
	block := w.block
	w.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	switch {
	case a.fail:
		return nil, errors.New("dial tcp: connect: no route to host")
	case a.status != 0:
		return &http.Response{
			StatusCode: a.status, Header: http.Header{"Content-Type": {"application/json"}}, Request: r,
			ProtoMajor: 1, ProtoMinor: 1, Body: io.NopCloser(strings.NewReader(a.body)),
		}, nil
	}
	return w.wire.RoundTrip(r)
}

// refreshingStore is a credential store whose settings writes meet a refresh
// in flight while it is held: Replace answers ErrRefreshInFlight and
// AwaitRefresh waits for release or its context, signalling entered.
type refreshingStore struct {
	creds.Store
	entered chan struct{}
	release chan struct{}
	held    atomic.Bool
}

func (s *refreshingStore) Replace(key string, prev, next creds.Record) (creds.Record, bool, error) {
	if s.held.Load() {
		return creds.Record{}, false, creds.ErrRefreshInFlight
	}
	return s.Store.Replace(key, prev, next)
}

func (s *refreshingStore) AwaitRefresh(ctx context.Context, key string) error {
	if !s.held.Load() {
		return s.Store.AwaitRefresh(ctx, key)
	}
	s.entered <- struct{}{}
	select {
	case <-s.release:
		s.held.Store(false)
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// refreshingWrites puts a held refreshingStore over m's store.
func refreshingWrites(t *testing.T, m *Manager) *refreshingStore {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	s := &refreshingStore{Store: m.store, entered: make(chan struct{}, 8), release: make(chan struct{})}
	s.held.Store(true)
	m.store = s
	return s
}
