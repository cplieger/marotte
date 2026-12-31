package forges

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/forgewire"
	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
)

// TestMain runs the test binary as git's credential helper when git starts it, and otherwise points git's global config
// away from this machine's for the whole package: a manager registers its helper for every connection it can use.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == HelperCommand {
		os.Exit(RunCredentialHelper(context.Background(), os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	os.Exit(testhome.Run(func() int { return runIsolatedFromGitConfig(m) }))
}

func runIsolatedFromGitConfig(m *testing.M) int {
	home, err := os.MkdirTemp("", "forges-gitconfig-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "Setup: temp git home:", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(home) }()
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL":   filepath.Join(home, ".gitconfig"),
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_TERMINAL_PROMPT": "0",
	} {
		if err := os.Setenv(k, v); err != nil {
			fmt.Fprintln(os.Stderr, "Setup:", k, err)
			return 1
		}
	}
	return m.Run()
}

// isolateGit gives t a home and a global git config of its own, and answers the config's path.
func isolateGit(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	cfg := filepath.Join(home, ".gitconfig")
	testhome.SetVar(t, "HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	return cfg
}

const (
	// testSignIn is the sign-in id every seeded connection has.
	testSignIn    = "test-sign-in"
	testToken     = "made-up-token"
	testHelperBin = "/opt/marotte/marotte"
	ghID          = "github:github.com"
	githubOrigin  = "https://github.com"
)

func specFor(kind Kind, host string) spec {
	return spec{ID: makeID(kind, host), Kind: kind, Host: host, SignIn: testSignIn}
}

func githubRecord() spec {
	s := specFor(KindGitHub, "github.com")
	s.WebBaseURL = githubOrigin
	return s
}

func gitlabRecord() spec { return specFor(KindGitLab, "gitlab.com") }

func codebergRecord() spec { return specFor(KindCodeberg, "codeberg.org") }

func localGiteaRecord() spec {
	s := specFor(KindGitea, "127.0.0.1:3000")
	s.WebBaseURL, s.PlaintextHTTP, s.PrivateAddresses = "http://127.0.0.1:3000", true, true
	return s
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

// disk is marotte.db with the faults a test turns on: full refuses every save, broken every read too, and onSave runs
// ahead of each save, whose error it answers.
type disk struct {
	file
	onSave atomic.Pointer[func(context.Context) error]
	saves  atomic.Int64
	reads  atomic.Int64
	full   atomic.Bool
	broken atomic.Bool
}

var errBroken = fmt.Errorf("%w: a made-up fault", store.ErrNoSetup)

func (d *disk) Err() error {
	if d.broken.Load() {
		return errBroken
	}
	return d.file.Err()
}

func (d *disk) Read(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error {
	d.reads.Add(1)
	if d.broken.Load() {
		return errBroken
	}
	return d.file.Read(ctx, fn)
}

func (d *disk) Save(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error {
	d.saves.Add(1)
	if f := d.onSave.Load(); f != nil {
		if err := (*f)(ctx); err != nil {
			return err
		}
	}
	switch {
	case d.broken.Load():
		return errBroken
	case d.full.Load():
		return sqlitestore.ErrFull
	}
	return d.file.Save(ctx, fn)
}

// rig is a manager over a store of its own.
type rig struct {
	m       *Manager
	changes *changeLog
	disk    *disk
	keys    *store.Keys
	stop    func()
	dir     string
}

// newRig is a manager over the store in dir, not loaded yet. open stands in for the client of each site, nil for the
// library's own.
func newRig(t *testing.T, dir string, open openSite) *rig {
	t.Helper()
	db := openStore(t, dir)
	r := &rig{dir: dir, changes: &changeLog{}, disk: &disk{file: db.Setup()}}
	r.m = NewManager(dir, socketIn(dir), r.disk, db.Keys(), r.changes.notify)
	r.keys = db.Keys()
	r.m.executable = func() (string, error) { return testHelperBin, nil }
	if open != nil {
		r.m.openSite = open
	}
	r.stop = sync.OnceFunc(func() {
		// Its own context: t's has ended in a cleanup.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := errors.Join(r.m.Shutdown(ctx), db.Close(ctx)); err != nil {
			t.Errorf("end the manager and its store: %v", err)
		}
	})
	t.Cleanup(r.stop)
	return r
}

// socketIn is a path short enough for a socket, which one in a test's own folder is not.
func socketIn(dir string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(dir))
	return filepath.Join(os.TempDir(), fmt.Sprintf("mg-%08x", h.Sum32()), "s")
}

// restart ends r and answers a manager over the same folder, loaded, with the same stand-ins.
func (r *rig) restart(t *testing.T) *rig {
	t.Helper()
	r.stop()
	next := newRig(t, r.dir, r.m.openSite)
	next.m.shared = r.m.shared
	next.m.executable = r.m.executable
	next.m.wire(testLogger(), r.m.shared...)
	next.m.Load(t.Context())
	return next
}

// always answers core as the client of every site.
func always(core site) openSite {
	return func(context.Context, forgeapi.Connection, ...forgeapi.Option) (site, error) { return core, nil }
}

func staticCredential(account, token string) creds.Record {
	return creds.Record{Kind: forgeapi.CredKindStatic, Token: masked.NewSecret(token), Issued: time.Now().Truncate(time.Second), Account: account}
}

// saveRow saves s with rec as its sign-in, as a sign-in does.
func saveRow(t *testing.T, m *Manager, s spec, rec creds.Record) {
	t.Helper()
	seal, err := m.keys.Sealer(t.Context())
	if err != nil {
		t.Fatalf("Setup: open the key file: %v", err)
	}
	m.table.seal.Store(seal)
	conn := s.connection()
	dest, err := creds.DigestDestination(conn, append(slices.Clone(m.shared), s.options()...)...)
	if err != nil {
		t.Fatalf("Setup: the address of %s: %v", s.ID, err)
	}
	rec.Family, rec.WebBaseURL, rec.Destination, rec.Binding = conn.Family, conn.WebBaseURL, dest, creds.NewBinding()
	text, err := rec.Stored()
	if err != nil {
		t.Fatalf("Setup: the sign-in of %s: %v", s.ID, err)
	}
	was, _, err := m.table.Load(t.Context(), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s.Login == "" {
		s.Login = rec.Account
	}
	saving := &forgewire.Saving{Stored: &text, Expected: was.Binding, Connection: conn}
	if err := m.table.connect(t.Context(), saving, &s.record); err != nil {
		t.Fatalf("Setup: save %s: %v", s.ID, err)
	}
}

// seed saves specs, each signed in as account with a token of its own site.
func seed(t *testing.T, m *Manager, account string, specs ...spec) {
	t.Helper()
	for i := range specs {
		saveRow(t, m, specs[i], staticCredential(account, testToken))
	}
}

// loadConnected loads m and opens the client of every row that can be used, asking no site who it is.
func loadConnected(t *testing.T, m *Manager) {
	t.Helper()
	m.Load(t.Context())
	for _, id := range m.toCheck() {
		cur, err := m.current(id)
		if err != nil {
			t.Fatal(err)
		}
		next := *cur
		if next.src, next.site, err = m.open(t.Context(), &next.spec, next.binding); err != nil {
			continue // a row whose client cannot be opened stays as it is
		}
		m.install(&next)
	}
}

// managerWith is a connected manager over a store of its own, holding specs signed in as bob, whose clients open answers.
func managerWith(t *testing.T, open openSite, specs ...spec) *rig {
	t.Helper()
	r := newRig(t, t.TempDir(), open)
	seed(t, r.m, "bob", specs...)
	loadConnected(t, r.m)
	return r
}

func recordManager(t *testing.T, core site) *Manager {
	t.Helper()
	return recordManagerFor(t, githubRecord(), core)
}

func recordManagerFor(t *testing.T, s spec, core site) *Manager {
	t.Helper()
	isolateGit(t)
	return managerWith(t, always(core), s).m
}

// checkManager is a connected manager holding github.com signed in as bob over core, with git isolated.
func checkManager(t *testing.T, core site) *rig {
	t.Helper()
	isolateGit(t)
	return managerWith(t, always(core), githubRecord())
}

// addConnections adds specs signed in as account to what m holds and loads it again.
func addConnections(t *testing.T, m *Manager, account string, specs ...spec) {
	t.Helper()
	seed(t, m, account, specs...)
	loadConnected(t, m)
}

// dropCredential takes the sign-in out of id's row, as a restore does, and loads m again.
func dropCredential(t *testing.T, m *Manager, id string) {
	t.Helper()
	if err := m.table.file.Save(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `update forge_connections set credential = null, client_key = null where id = ?`, id)
		return err
	}); err != nil {
		t.Fatalf("Setup: take the sign-in of %s: %v", id, err)
	}
	loadConnected(t, m)
}

func rowsOfTable(t *testing.T, m *Manager) []row {
	t.Helper()
	all, err := m.table.rows(t.Context())
	if err != nil {
		t.Fatalf("read the rows: %v", err)
	}
	return all
}

// storedRow is id's row as it lies in marotte.db.
func storedRow(t *testing.T, m *Manager, id string) row {
	t.Helper()
	for _, r := range rowsOfTable(t, m) {
		if r.record.ID == id {
			return r
		}
	}
	t.Fatalf("no row for %s in marotte.db", id)
	return row{}
}

// storedCredential is the sign-in in id's row.
func storedCredential(t *testing.T, m *Manager, id string) creds.Record {
	t.Helper()
	e, err := m.custody.Load(t.Context(), id)
	if err != nil || !e.Present || e.Unopenable {
		t.Fatalf("the sign-in of %s: present %v, unopenable %v, %v", id, e.Present, e.Unopenable, err)
	}
	return e.Record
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

func checkNow(t *testing.T, m *Manager, id string) {
	t.Helper()
	if _, err := m.check(t.Context(), id, checkBudget); err != nil {
		t.Fatalf("check(%s) = %v", id, err)
	}
}

func setOwnersNow(t *testing.T, m *Manager, id string, owners ...string) {
	t.Helper()
	if _, err := m.setOwners(t.Context(), m.deadlines.from(time.Now()), id, owners); err != nil {
		t.Fatalf("setOwners(%q) = %v", owners, err)
	}
}

// fakeSite answers what most tests ask a site. The embedded site is nil, so a call nobody wrote panics.
type fakeSite struct {
	site
	repos     forgeapi.Page[forgeapi.Repository]
	prs       []forgeapi.PullRequest
	repo      forgeapi.RepoRef
	listCalls int
	closed    atomic.Int32
}

func (f *fakeSite) Close() { f.closed.Add(1) }

func (*fakeSite) BudgetState() forgeapi.BudgetState {
	return forgeapi.BudgetState{Remaining: forgeapi.BudgetRemainingUnknown}
}

func (*fakeSite) Caps() forgeapi.ConnectionCaps { return forgeapi.ConnectionCaps{} }

func (*fakeSite) GrantCaps(context.Context, ...forgeapi.GrantOption) (forgeapi.GrantCaps, error) {
	return forgeapi.GrantCaps{}, nil
}

func (f *fakeSite) ReadPR(_ context.Context, repo forgeapi.RepoRef, pr forgeapi.PRRef, _ ...forgeapi.ReadOption) (forgeapi.PullRequest, error) {
	for _, p := range f.prs {
		if p.Ref.Number == pr.Number && strings.EqualFold(p.Repo.Selector, repo.Selector) {
			return p, nil
		}
	}
	return forgeapi.PullRequest{}, &forgeapi.Error{Kind: forgeapi.KindNotFound}
}

func (*fakeSite) Whoami(context.Context) (forgeapi.Account, error) {
	return forgeapi.Account{Login: "bob", Email: "bob@example.com"}, nil
}

func (f *fakeSite) ListRepos(context.Context, ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Repository], error) {
	f.listCalls++
	return f.repos, nil
}

func (f *fakeSite) ListPRs(_ context.Context, repo forgeapi.RepoRef, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.PullRequest], error) {
	f.listCalls++
	f.repo = repo
	_, err := listSettingsOf(opts)
	return forgeapi.Page[forgeapi.PullRequest]{Items: f.prs}, err
}

func (f *fakeSite) ListMyPRs(_ context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.PullRequest], error) {
	f.listCalls++
	_, err := listSettingsOf(opts)
	return forgeapi.Page[forgeapi.PullRequest]{Items: f.prs}, err
}

// listSettings is what a list was asked for. The library keeps an option's content to itself, so a stand-in applies
// each to the library's own settings to see it.
type listSettings struct {
	After           forgeapi.Cursor
	Owner           string
	State           forgeapi.ListState
	SkipsMergeState bool
	SkipsReviews    bool
}

func listSettingsOf(opts []forgeapi.ListOption) (listSettings, error) {
	out := listSettings{State: forgeapi.ListStateOpen}
	var s reflect.Value
	for _, o := range opts {
		apply := reflect.ValueOf(o)
		if apply.Kind() != reflect.Func { // what a list and a read both take
			out.SkipsReviews = o == noReviews
			continue
		}
		if !s.IsValid() {
			s = reflect.New(apply.Type().In(0).Elem())
		}
		apply.Call([]reflect.Value{s})
	}
	if !s.IsValid() {
		return out, nil
	}
	s = s.Elem()
	out.SkipsMergeState = s.FieldByName("SkipMergeState").Bool()
	out.After, out.Owner = forgeapi.Cursor(s.FieldByName("After").String()), s.FieldByName("Owner").String()
	if s.FieldByName("StateSet").Bool() {
		if out.State = forgeapi.ListState(s.FieldByName("State").Int()); out.State == forgeapi.ListState(0) {
			return out, &forgeapi.Error{Code: forgeapi.CodeListStateInvalid, Message: "a state outside the list"}
		}
	}
	return out, nil
}

// whoSite answers Whoami from a script of errors, a nil one answering alice, the last repeating; block, when set, holds
// each call until it closes or the call's context ends.
type whoSite struct {
	fakeSite
	block    chan struct{}
	script   []error
	cursor   forgeapi.RotationCursor
	whoamis  int
	capsRead int
	mu       sync.Mutex
}

func scripted(errs ...error) *whoSite { return &whoSite{script: errs} }

func (c *whoSite) answer(errs ...error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.script = errs
}

func (c *whoSite) calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.whoamis
}

func (c *whoSite) setCursor(cursor forgeapi.RotationCursor) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cursor = cursor
}

func (c *whoSite) Whoami(ctx context.Context) (forgeapi.Account, error) {
	c.mu.Lock()
	c.whoamis++
	var err error
	if len(c.script) > 0 {
		err = c.script[0]
		if len(c.script) > 1 {
			c.script = c.script[1:]
		}
	}
	block := c.block
	c.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return forgeapi.Account{}, ctx.Err()
		}
	}
	if err != nil {
		return forgeapi.Account{}, err
	}
	return forgeapi.Account{Login: "alice", Email: "alice@example.test"}, nil
}

func (c *whoSite) BudgetState() forgeapi.BudgetState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return forgeapi.BudgetState{Remaining: forgeapi.BudgetRemainingUnknown, RotationCursor: c.cursor}
}

func (c *whoSite) GrantCaps(context.Context, ...forgeapi.GrantOption) (forgeapi.GrantCaps, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.capsRead++
	return forgeapi.GrantCaps{}, nil
}

var (
	errTransient    = &forgeapi.Error{Op: "Whoami", Kind: forgeapi.KindTransient, Message: "no route to host"}
	errForbidden    = &forgeapi.Error{Op: "Whoami", Kind: forgeapi.KindForbidden, Status: 403, Message: "an IP allowlist refused"}
	errUnauthorized = &forgeapi.Error{Op: "Whoami", Kind: forgeapi.KindUnauthorized, Status: 401}
	errNoClient     = errors.New("no client for this connection")
)

func repoRoutes(m *Manager) *http.ServeMux {
	mux := http.NewServeMux()
	NewHTTPHandler(m).RegisterRoutes(mux)
	return mux
}

func sendRoute(t *testing.T, mux http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body)))
	return rec
}

func getRoute(t *testing.T, mux http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	return sendRoute(t, mux, http.MethodGet, path, "")
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("response body %q is not JSON: %v", rec.Body.String(), err)
	}
	return body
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

func writeFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("Setup: %v", err)
	}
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

func testLogger() *slog.Logger { return slog.Default() }

// movedTo is what the library says of a GitHub repository that is at selector now.
func movedTo(selector string) *forgeapi.Move {
	return &forgeapi.Move{ForgeID: 7, To: &forgeapi.Repository{
		Ref: forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: selector, DisplayPath: selector},
	}}
}

// breakStore makes every read and save of m's rows fail; the returned func ends that.
func breakStore(t *testing.T, m *Manager) (restore func()) {
	t.Helper()
	d, ok := m.table.file.(*disk)
	if !ok {
		t.Fatalf("Setup: the rows lie in a %T", m.table.file)
	}
	d.broken.Store(true)
	return func() { d.broken.Store(false) }
}

// fillDisk makes every save of m's rows fail while they can be read; the returned func ends that.
func fillDisk(t *testing.T, m *Manager) (empty func()) {
	t.Helper()
	d, ok := m.table.file.(*disk)
	if !ok {
		t.Fatalf("Setup: the rows lie in a %T", m.table.file)
	}
	d.full.Store(true)
	return func() { d.full.Store(false) }
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func tokenOf(token string) forgewire.Credential {
	return forgewire.Credential{Token: masked.NewSecret(token)}
}
