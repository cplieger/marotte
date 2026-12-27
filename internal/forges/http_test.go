package forges

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

const (
	githubRowPath = "/api/forges/github%3Agithub.com"
	githubOrigin  = "https://github.com"
	loginPath     = "/api/forges/login"
)

// aliceGitHub is a github.com fake every token of which signs in as alice
// with a classic token's scopes.
func aliceGitHub(t *testing.T) *githubtest.Fake {
	t.Helper()
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	f.SetUser(&githubtest.User{ID: 42, Login: "alice", Scopes: []string{"repo", "workflow"}})
	return f
}

// authorized reports whether every request a fake answered carried a credential.
func authorized(reqs []githubtest.Request) bool {
	for _, r := range reqs {
		if !r.Authorized {
			return false
		}
	}
	return true
}

// connectHarness is the forge routes over a manager with no forge CLI on PATH,
// an isolated git config and HOME and a fixed helper binary, its clients
// taking the options that reach a test's forge.
type connectHarness struct {
	m       *Manager
	handler *HTTPHandler
	mux     *http.ServeMux
	home    string
	cfgDir  string
}

func writeFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir fixture: %v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
}

func newConnectHarness(t *testing.T, opts ...forgeapi.Option) *connectHarness {
	t.Helper()
	gitcfg := isolateGit(t)
	stubPath(t)
	cfg := t.TempDir()
	m, _ := loadedManager(t, cfg, opts...)
	mux := http.NewServeMux()
	handler := NewHTTPHandler(m)
	handler.RegisterRoutes(mux)
	return &connectHarness{m: m, handler: handler, mux: mux, home: filepath.Dir(gitcfg), cfgDir: cfg}
}

func (h *connectHarness) do(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	return rec
}

// login posts a token sign-in for kind on host, extra being more of the body's
// fields with their leading comma.
func (h *connectHarness) login(t *testing.T, kind Kind, host, token, extra string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]string{"kind": string(kind), "host": host, "token": token})
	if err != nil {
		t.Fatal(err)
	}
	return h.do(t, http.MethodPost, loginPath, strings.TrimSuffix(string(body), "}")+extra+"}")
}

// signedIn is a login that must answer 200 with the id the server minted.
func (h *connectHarness) signedIn(t *testing.T, kind Kind, host, token, extra string) string {
	t.Helper()
	rec := h.login(t, kind, host, token, extra)
	var got LoginResult
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.ForgeID == "" {
		t.Fatalf("POST %s for %s on %q = %d %s, want 200 with the minted id", loginPath, kind, host, rec.Code, rec.Body)
	}
	return got.ForgeID
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("response body %q is not JSON: %v", rec.Body.String(), err)
	}
	return body
}

func (h *connectHarness) helperValue(t *testing.T) string {
	t.Helper()
	return mustHelperValue(t, testHelperBin, h.cfgDir)
}

// storedKeys is every key the harness's credential store holds.
func (h *connectHarness) storedKeys(t *testing.T) []string {
	t.Helper()
	keys, err := liveStore(t, h.m).Keys()
	if err != nil {
		t.Fatalf("read the store's keys: %v", err)
	}
	return keys
}

// stored is connection id's record and the settings it holds.
func (h *connectHarness) stored(t *testing.T, id string) (creds.Record, storedSettings) {
	t.Helper()
	e, err := liveStore(t, h.m).Load(id)
	if err != nil || !e.Present {
		t.Fatalf("store.Load(%s) = present %t, %v; want the saved record", id, e.Present, err)
	}
	doc, err := specOfRecord(id, &e.Record)
	if err != nil {
		t.Fatalf("the settings of %s are refused: %v", id, err)
	}
	return e.Record, doc
}

// signOutPath is the DELETE of connection id's row as the row's account.
func (h *connectHarness) signOutPath(t *testing.T, id string) string {
	t.Helper()
	return "/api/forges/" + url.PathEscape(id) + "?account=" + viewFor(t, h.m, id).Account
}

// assertNothingStored checks that no record and no helper registration exist
// after a refused sign-in.
func (h *connectHarness) assertNothingStored(t *testing.T, origin string) {
	t.Helper()
	if keys := h.storedKeys(t); len(keys) != 0 {
		t.Errorf("store holds %q after a refused sign-in, want nothing", keys)
	}
	if got := helperValuesFor(t, origin); len(got) != 0 {
		t.Errorf("credential.%s.helper = %q after a refused sign-in, want nothing registered", origin, got)
	}
}

func TestPATLogin_SavesAStaticRecordAndRegistersTheHelper(t *testing.T) {
	f := aliceGitHub(t)
	h := newConnectHarness(t, reach(f)...)

	if id := h.signedIn(t, KindGitHub, "", "ghp_secret", ""); id != "github:github.com" {
		t.Fatalf("minted id = %q, want github:github.com", id)
	}

	cred, doc := h.stored(t, "github:github.com")
	if cred.Kind != forgeapi.CredKindStatic || cred.Token.Reveal() != "ghp_secret" || cred.Account != "alice" ||
		cred.Family != forgeapi.FamilyGitHub || cred.WebBaseURL != githubOrigin {
		t.Errorf("stored credential = %+v, want a static token for alice on %s", cred, githubOrigin)
	}
	if doc.Standing != standingUsable || doc.webBase() != githubOrigin {
		t.Errorf("stored settings = %+v, want github.com's, usable", doc)
	}
	if keys := h.storedKeys(t); !slices.Equal(keys, []string{"github:github.com"}) {
		t.Errorf("store keys = %q, want the one record under the connection's id", keys)
	}
	want := h.helperValue(t)
	if got := helperValuesFor(t, githubOrigin); !slices.Equal(got, []string{"", want}) {
		t.Errorf("credential.%s.helper = %q, want the reset then %q", githubOrigin, got, want)
	}
	if seen := f.Requests(); f.Sent("GET /user") == 0 || !authorized(seen) {
		t.Errorf("the forge saw %+v, want the identity read, every request carrying the pasted token", seen)
	}
	if row := viewFor(t, h.m, "github:github.com"); row.Status != forgeConnected || row.Username != "alice" ||
		row.Account != strconv.FormatUint(cred.Binding, 10) {
		t.Errorf("row after the sign-in = %+v, want github.com connected as alice under the stored sign-in", row)
	}
}

func TestPATLogin_ScrubsTheHostsCleartextCredential(t *testing.T) {
	h := newConnectHarness(t, reach(aliceGitHub(t))...)
	creds := filepath.Join(h.home, ".git-credentials")
	writeFixture(t, creds, "https://alice:old@github.com\nhttps://bob:tok@other.example/\n")

	h.signedIn(t, KindGitHub, "", "ghp_secret", "")
	data, err := os.ReadFile(creds)
	if err != nil {
		t.Fatalf("read %s: %v", creds, err)
	}
	if strings.Contains(string(data), "github.com") || !strings.Contains(string(data), "other.example") {
		t.Errorf("~/.git-credentials after the sign-in = %q, want the github.com line gone and the other kept", data)
	}
}

func TestPATLogin_StoresNothingWhenWhoamiFails(t *testing.T) {
	f := aliceGitHub(t)
	f.Answer("GET /user", http.StatusUnauthorized, nil, `{"message":"Bad credentials"}`)
	h := newConnectHarness(t, reach(f)...)

	rec := h.login(t, KindGitHub, "", "ghp_revoked", "")
	body := decodeBody(t, rec)
	if rec.Code != http.StatusUnauthorized || body["error"] == nil || body["kind"] != "unauthorized" {
		t.Errorf("POST %s with a refused token = %d %v, want 401 {error, kind: unauthorized}", loginPath, rec.Code, body)
	}
	h.assertNothingStored(t, githubOrigin)
	if _, ok := h.m.view("github:github.com"); ok {
		t.Error("a row exists after a refused sign-in, want none")
	}
}

func TestPATLogin_UnusablePersistenceAnswers503(t *testing.T) {
	f := aliceGitHub(t)
	h := newConnectHarness(t, reach(f)...)
	h.signedIn(t, KindGitHub, "", "ghp_first", "")
	before := len(f.Requests())
	widenStore(t, h.m)

	rec := h.login(t, KindGitHub, "", "ghp_secret", "")
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "credential store") {
		t.Errorf("POST %s over an unreadable store = %d %s, want 503 naming the store", loginPath, rec.Code, rec.Body)
	}
	if n := len(f.Requests()) - before; n != 0 {
		t.Errorf("the forge saw %d requests over an unusable store, want none", n)
	}
}

func TestPATLogin_WebBaseURLMustMatchTheHost(t *testing.T) {
	cases := []struct {
		name, base string
	}{
		{"another host", "https://evil.example"},
		{"another port", "https://github.com:8443"},
		{"a path", "https://github.com/elsewhere"},
		{"userinfo", "https://user:pw@github.com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := aliceGitHub(t)
			h := newConnectHarness(t, reach(f)...)

			rec := h.login(t, KindGitHub, "", "ghp_secret", `,"web_base_url":"`+tc.base+`"`)
			body := decodeBody(t, rec)
			if rec.Code != http.StatusBadRequest || body["code"] != codeWebBaseInvalid {
				t.Errorf("sign-in to github.com at %q = %d %v, want 400 coded %q", tc.base, rec.Code, body, codeWebBaseInvalid)
			}
			if n := len(f.Requests()); n != 0 {
				t.Errorf("the token was sent in %d requests for a web base the host does not name, want none", n)
			}
			h.assertNothingStored(t, githubOrigin)
		})
	}

	t.Run("the host's own origin", func(t *testing.T) {
		h := newConnectHarness(t, reach(aliceGitHub(t))...)
		h.signedIn(t, KindGitHub, "", "ghp_secret", `,"web_base_url":"https://GitHub.com/"`)
		if _, doc := h.stored(t, "github:github.com"); doc.WebBaseURL != "https://github.com" {
			t.Errorf("stored web base = %q, want scheme://host", doc.WebBaseURL)
		}
	})
}

// The host becomes the origin the token is sent to, so a host that is not a
// bare host[:port] is refused before any request: here userinfo would move the
// origin to evil.example.
func TestPATLogin_TheHostMustBeABareHost(t *testing.T) {
	f := aliceGitHub(t)
	h := newConnectHarness(t, reach(f)...)

	rec := h.login(t, KindGitHub, "github.com:443@evil.example", "ghp_secret", "")
	if body := decodeBody(t, rec); rec.Code != http.StatusBadRequest || body["error"] != errHostInvalid.Error() {
		t.Errorf("sign-in to host github.com:443@evil.example = %d %v, want 400 with the host rule", rec.Code, body)
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("the token was sent in %d requests, want none", n)
	}
	h.assertNothingStored(t, "https://evil.example")
}

// A plaintext web base reaches a loopback GHES fake through the library's own
// wire, so its plaintext and private-address refusals are what decide it.
func TestPATLogin_HTTPWebBaseNeedsPlaintext(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGHES)
	f.SetUser(&githubtest.User{ID: 42, Login: "alice", Scopes: []string{"repo"}})
	web := strings.TrimSuffix(f.APIURL(), "/api/v3")
	host := strings.TrimPrefix(web, "http://")
	extra := func(more string) string { return `,"web_base_url":"` + web + `","private_addresses":true` + more }

	h := newConnectHarness(t)
	rec := h.login(t, KindGitHub, host, "ghp_secret", extra(""))
	if got := decodeBody(t, rec); rec.Code != http.StatusBadRequest || got["code"] != forgeapi.CodePlaintextRefused {
		t.Errorf("sign-in over http without plaintext_http = %d %v, want 400 coded %q", rec.Code, got, forgeapi.CodePlaintextRefused)
	}
	h.assertNothingStored(t, web)
	if n := len(f.Requests()); n != 0 {
		t.Errorf("the instance answered %d requests for the refused sign-in, want none", n)
	}

	id := h.signedIn(t, KindGitHub, host, "ghp_secret", extra(`,"plaintext_http":true`))
	if f.Sent("GET /user") == 0 {
		t.Error("the instance answered no identity read for the accepted sign-in")
	}
	if _, doc := h.stored(t, id); doc.WebBaseURL != web || !doc.PlaintextHTTP || !doc.PrivateAddresses {
		t.Errorf("stored settings = %+v; want the loopback connection with both opt-ins", doc)
	}
}

// Gitea has no public instance to default to, so a body naming no host is
// refused before any request.
func TestPATLogin_GiteaRequiresAHost(t *testing.T) {
	f := aliceGitHub(t)
	h := newConnectHarness(t, reach(f)...)

	rec := h.login(t, KindGitea, "", "gitea-secret", "")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), errHostInvalid.Error()) {
		t.Errorf("sign-in to gitea with no host = %d %s, want 400 naming the host", rec.Code, rec.Body)
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("the token was sent in %d requests, want none", n)
	}
	if keys := h.storedKeys(t); len(keys) != 0 {
		t.Errorf("store keys = %q after a refused sign-in, want none", keys)
	}
}

// A loopback Gitea over plain HTTP needs both opt-ins, and the library's own
// refusals name the one that is missing before the token is sent.
func TestPATLogin_LoopbackGiteaNeedsBothOptIns(t *testing.T) {
	f := giteatest.New(t, forgeapi.ProductGitea)
	f.SetUser(&giteatest.User{ID: 1, Login: "alice"})
	web := rootedAt(t, f)
	host := strings.TrimPrefix(web, "http://")
	extra := func(optIns string) string { return `,"web_base_url":"` + web + `"` + optIns }
	h := newConnectHarness(t)

	refusals := []struct{ optIns, code string }{
		{`,"plaintext_http":true`, forgeapi.CodePrivateAddressRefused},
		{`,"private_addresses":true`, forgeapi.CodePlaintextRefused},
	}
	for _, tc := range refusals {
		rec := h.login(t, KindGitea, host, "gitea-secret", extra(tc.optIns))
		if got := decodeBody(t, rec); rec.Code != http.StatusBadRequest || got["code"] != tc.code {
			t.Errorf("sign-in to %s with only %s = %d %v, want 400 coded %q", web, tc.optIns, rec.Code, got, tc.code)
		}
		h.assertNothingStored(t, web)
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("the instance answered %d requests for the refused sign-ins, want none", n)
	}

	id := h.signedIn(t, KindGitea, host, "gitea-secret", extra(`,"plaintext_http":true,"private_addresses":true`))
	if f.Sent("GET /user") == 0 {
		t.Error("the instance answered no identity read for the accepted sign-in")
	}
	if _, doc := h.stored(t, id); doc.WebBaseURL != web || !doc.PlaintextHTTP || !doc.PrivateAddresses {
		t.Errorf("stored settings = %+v; want the loopback connection with both opt-ins", doc)
	}
}

// A GitLab project can sit in a subgroup, so its path has more than two
// segments; the repository list keeps the whole namespace as the owner.
func TestGitLabPATLogin_NestedProjectIsListed(t *testing.T) {
	f, opt := testGitLab(t, "alice")
	f.Add(gitlabtest.Namespace{Path: "group", Name: "group", ID: 20, Kind: forgeapi.OwnerOrg})
	f.Add(gitlabtest.Namespace{Path: "group/sub", Name: "sub", ID: 21, Kind: forgeapi.OwnerOrg})
	now := time.Now()
	f.AddProject(&gitlabtest.Project{
		ID: 9, Path: "group/sub/project", Name: "project", DefaultBranch: "main",
		Visibility: "private", AccessLevel: 30, CreatedAt: now, LastActivityAt: now,
	})
	h := newConnectHarness(t, opt)
	h.signedIn(t, KindGitLab, "", "glpat-secret", "")

	rec := h.do(t, http.MethodGet, "/api/forges/gitlab%3Agitlab.com/repos", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET repos = %d %s, want 200", rec.Code, rec.Body)
	}
	var got struct{ Repos []Repo }
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("repos body %q: %v", rec.Body, err)
	}
	if len(got.Repos) != 1 {
		t.Fatalf("GET repos = %+v, want one row", got.Repos)
	}
	row := got.Repos[0]
	if row.Owner != "group/sub" || row.Name != "project" || row.FullName != "group/sub/project" ||
		row.DefaultBranch != "main" || row.Visibility != "private" || row.ForgeID != 9 {
		t.Errorf("GET repos row = %+v, want group/sub/project, private, on main, forge id 9", row)
	}
}

func TestDisconnect_DeletesRecordStoreEntryAndHelperPair(t *testing.T) {
	h := newConnectHarness(t, reach(aliceGitHub(t))...)
	const foreign = "!/usr/bin/gh auth git-credential"
	writeGitConfig(t, os.Getenv("GIT_CONFIG_GLOBAL"),
		"[credential \""+githubOrigin+"\"]\n\thelper =\n\thelper = "+foreign+"\n")
	h.signedIn(t, KindGitHub, "", "ghp_secret", "")
	if got := helperValuesFor(t, githubOrigin); len(got) != 4 {
		t.Fatalf("Setup: credential.%s.helper = %q, want the foreign pair then Marotte's", githubOrigin, got)
	}
	creds := filepath.Join(h.home, ".git-credentials")
	writeFixture(t, creds, "https://alice:old@github.com\nhttps://bob:tok@other.example/\n")

	rec := h.do(t, http.MethodDelete, h.signOutPath(t, "github:github.com"), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE %s = %d %s", githubRowPath, rec.Code, rec.Body)
	}
	if keys := h.storedKeys(t); len(keys) != 0 {
		t.Errorf("store still holds %q after the sign-out", keys)
	}
	if got := helperValuesFor(t, githubOrigin); !slices.Equal(got, []string{"", foreign}) {
		t.Errorf("credential.%s.helper after the sign-out = %q, want only the foreign pair", githubOrigin, got)
	}
	if data, err := os.ReadFile(creds); err != nil || strings.Contains(string(data), "github.com") {
		t.Errorf("~/.git-credentials after the sign-out = %q, %v; want the github.com line scrubbed", data, err)
	}
	if _, ok := h.m.view("github:github.com"); ok {
		t.Error("a row exists after the sign-out, want none")
	}
}

func TestDisconnect_UnusablePersistenceAnswers503AndRemovesNothing(t *testing.T) {
	h := newConnectHarness(t, reach(aliceGitHub(t))...)
	h.signedIn(t, KindGitHub, "", "ghp_secret", "")
	path := h.signOutPath(t, "github:github.com")
	restore := widenStore(t, h.m)

	rec := h.do(t, http.MethodDelete, path, "")
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "credential store") {
		t.Errorf("DELETE %s over an unreadable store = %d %s, want 503 naming the store", githubRowPath, rec.Code, rec.Body)
	}
	restore()
	if keys := h.storedKeys(t); len(keys) != 1 {
		t.Errorf("store keys after a refused sign-out = %q, want the credential kept", keys)
	}
	if got := helperValuesFor(t, githubOrigin); len(got) != 2 {
		t.Errorf("credential.%s.helper after a refused sign-out = %q, want the pair kept", githubOrigin, got)
	}
}

const githubCapsPath = "/api/forges/github%3Agithub.com/capabilities"

// capsOf is GET capabilities for connection id over m.
func capsOf(t *testing.T, m *Manager, id string) (*httptest.ResponseRecorder, Capabilities) {
	t.Helper()
	rec := getRoute(t, repoRoutes(m), "/api/forges/"+url.PathEscape(id)+"/capabilities")
	var got Capabilities
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("capabilities body %q: %v", rec.Body, err)
		}
	}
	return rec, got
}

// forgeapi's Open documents GitHub's verdicts: the runner is enabled per
// repository, so rerun_checks is unknown, the issue lock is served on every
// version, and a re-run starts the failed jobs. A classic token's stated
// scopes answer the grant.
func TestCapabilitiesRoute_GitHubAnswersItsDocumentedVerdicts(t *testing.T) {
	f := testGitHub(t)
	f.SetUser(&githubtest.User{ID: 7, Login: "bob", Scopes: []string{"repo"}})
	m := recordManager(t, f)

	rec, got := capsOf(t, m, "github:github.com")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s, want 200", githubCapsPath, rec.Code, rec.Body)
	}
	if want := viewFor(t, m, "github:github.com").Account; got.Account != want || want == "" {
		t.Errorf("account = %q, want the row's sign-in %q", got.Account, want)
	}
	if a := got.Connection["rerun_checks"]; a.Support != "unknown" {
		t.Errorf("rerun_checks = %+v, want unknown", a)
	}
	if a := got.Connection["lock_issues"]; a.Support != "yes" || a.Source != "default" {
		t.Errorf("lock_issues = %+v, want yes by default", a)
	}
	if a := got.Grant["read_merge_state"]; a.Support != "yes" || a.Source != "response-header" {
		t.Errorf("read_merge_state = %+v, want yes from the scope header", a)
	}
	if got.RerunWholeRun {
		t.Error("rerun_whole_run = true, want false: GitHub re-runs a run's failed jobs")
	}
}

// Gitea declares the failed-jobs re-run, which a pinned Open reads from its
// API document (forgeapi's Open), so its re-run is offered and does not
// start the whole run.
func TestCapabilitiesRoute_GiteaRerunsTheFailedJobs(t *testing.T) {
	f := giteatest.New(t, forgeapi.ProductGitea)
	f.SetUser(&giteatest.User{ID: 3, Login: "bob"})
	spec := mountedSpec(t, KindGitea, f)
	cfg := t.TempDir()
	seedConnections(t, cfg, "bob", spec)
	m, _ := loadedManager(t, cfg)

	rec, got := capsOf(t, m, spec.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET capabilities = %d %s, want 200", rec.Code, rec.Body)
	}
	if a := got.Connection["rerun_checks"]; a.Support != "yes" || a.Source != "swagger" {
		t.Errorf("rerun_checks = %+v, want yes from the API document", a)
	}
	if got.RerunWholeRun {
		t.Error("rerun_whole_run = true, want false: Gitea re-runs a run's failed jobs")
	}
}

func TestCapabilitiesRoute_AFailedGrantReadAnswersTheEnvelope(t *testing.T) {
	f := testGitHub(t)
	f.Answer("GET /user", http.StatusUnauthorized, nil, `{"message":"Bad credentials"}`)
	m := recordManager(t, f)

	rec := getRoute(t, repoRoutes(m), githubCapsPath)
	body := decodeBody(t, rec)
	if rec.Code != http.StatusUnauthorized || body["kind"] != "unauthorized" {
		t.Errorf("GET %s with the grant read refused = %d %v, want 401 kind unauthorized", githubCapsPath, rec.Code, body)
	}
	if _, ok := body["connection"]; ok {
		t.Errorf("GET %s with the grant read refused carries a verdict: %v", githubCapsPath, body)
	}
}

func TestCapabilitiesRoute_UnusablePersistenceIs503(t *testing.T) {
	f := testGitHub(t)
	m := recordManager(t, f)
	widenStore(t, m)
	before := len(f.Requests())

	rec := getRoute(t, repoRoutes(m), githubCapsPath)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "credential store") {
		t.Errorf("GET %s over unusable records = %d %s, want 503 naming the reason", githubCapsPath, rec.Code, rec.Body)
	}
	if n := len(f.Requests()) - before; n != 0 {
		t.Errorf("the forge answered %d requests over unusable records, want none", n)
	}
}

func TestCapabilitiesRoute_OnlyGETReads(t *testing.T) {
	f := testGitHub(t)
	mux := repoRoutes(recordManager(t, f))
	before := len(f.Requests())
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, githubCapsPath, nil))
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodGet {
			t.Errorf("%s %s = %d Allow %q, want 405 Allow GET", method, githubCapsPath, rec.Code, rec.Header().Get("Allow"))
		}
	}
	if n := len(f.Requests()) - before; n != 0 {
		t.Errorf("the forge answered %d requests for a non-GET, want none", n)
	}
}

func repoRoutes(m *Manager) *http.ServeMux {
	mux := http.NewServeMux()
	NewHTTPHandler(m).RegisterRoutes(mux)
	return mux
}

func getRoute(t *testing.T, mux *http.ServeMux, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	return rec
}
