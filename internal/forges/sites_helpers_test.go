package forges

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
	"github.com/cplieger/marotte/internal/testsupport"
)

// internet is the wire of every client of a test: each host is answered by the library's stand-in for its site, and
// any other host by nobody.
type internet struct {
	hosts map[string]http.RoundTripper
	seen  []sentRequest
	mu    sync.Mutex
}

type sentRequest struct{ method, host, path, authorization, body string }

func (r *sentRequest) String() string { return r.method + " " + r.host + r.path }

var errNoRoute = &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("no route to host")}

func (n *internet) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
		_ = r.Body.Close()
		r = r.Clone(r.Context())
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	n.mu.Lock()
	n.seen = append(n.seen, sentRequest{r.Method, r.URL.Host, r.URL.Path, r.Header.Get("Authorization") + r.Header.Get("Private-Token"), string(body)})
	h := n.hosts[r.URL.Host]
	n.mu.Unlock()
	if h == nil {
		return nil, errNoRoute
	}
	return h.RoundTrip(r)
}

// put has h answer host, and nil nobody.
func (n *internet) put(host string, h http.RoundTripper) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.hosts == nil {
		n.hosts = map[string]http.RoundTripper{}
	}
	n.hosts[host] = h
}

func (n *internet) requests() []sentRequest {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.seen)
}

// to is the requests to host, "METHOD host/path" each.
func (n *internet) to(host string) []string {
	out := []string{}
	for _, r := range n.requests() {
		if r.host == host {
			out = append(out, r.String())
		}
	}
	return out
}

// tokensAt is each token host was sent, once.
func (n *internet) tokensAt(host string) []string {
	out := []string{}
	for _, r := range n.requests() {
		if token := strings.TrimPrefix(strings.TrimPrefix(r.authorization, "Bearer "), "token "); r.host == host && token != "" && !slices.Contains(out, token) {
			out = append(out, token)
		}
	}
	return out
}

// mounted answers a site's requests from a stand-in that is mounted elsewhere, whose address its answers name as the
// site's own.
type mounted struct{ standIn, site string }

// It keeps no connection open: one would hold a synctest bubble's clock.
var mountWire = &http.Transport{DisableKeepAlives: true}

func (m mounted) RoundTrip(r *http.Request) (*http.Response, error) {
	at, err := url.Parse(m.standIn + r.URL.EscapedPath())
	if err != nil {
		return nil, err
	}
	at.RawQuery = r.URL.RawQuery
	out := r.Clone(r.Context())
	out.URL, out.Host = at, ""
	out.Header.Del("Accept-Encoding")
	resp, err := mountWire.RoundTrip(out)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	body = bytes.ReplaceAll(body, []byte(m.standIn), []byte(m.site))
	for _, values := range resp.Header {
		for i := range values {
			values[i] = strings.ReplaceAll(values[i], m.standIn, m.site)
		}
	}
	resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
	resp.Body, resp.ContentLength, resp.Request = io.NopCloser(bytes.NewReader(body)), int64(len(body)), r
	return resp, nil
}

// handled answers a site's requests from a handler, in the process.
type handled struct{ http.Handler }

func (h handled) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	resp := rec.Result()
	resp.Request = r
	return resp, nil
}

var aliceScopes = []string{"repo", "read:org", "workflow"}

// github is github.com, signed in to as alice.
func (n *internet) github(t *testing.T) *githubtest.Fake {
	t.Helper()
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	f.SetUser(&githubtest.User{Login: "alice", ID: 7, Email: "alice@example.test", Scopes: aliceScopes})
	n.put("api.github.com", mounted{standIn: f.APIURL(), site: "https://api.github.com"})
	return f
}

// ghes is a GitHub Enterprise server at host, signed in to as alice.
func (n *internet) ghes(t *testing.T, host string) *githubtest.Fake {
	t.Helper()
	f := githubtest.New(t, forgeapi.ProductGHES)
	f.SetUser(&githubtest.User{Login: "alice", ID: 7, Scopes: aliceScopes})
	n.put(host, mounted{standIn: strings.TrimSuffix(f.APIURL(), "/api/v3"), site: "https://" + host})
	return f
}

// gitlab is a GitLab at host, signed in to as alice.
func (n *internet) gitlab(t *testing.T, host string) *gitlabtest.Fake {
	t.Helper()
	f := gitlabtest.New(t)
	f.SetUser(&gitlabtest.User{Username: "alice", ID: 7, NamespaceID: 70, Email: "alice@example.test", Scopes: []string{"api"}})
	n.put(host, mounted{standIn: f.WebURL(), site: "https://" + host})
	return f
}

// gitea is a Gitea or Forgejo at host, signed in to as alice.
func (n *internet) gitea(t *testing.T, host string, p forgeapi.Product) *giteatest.Fake {
	t.Helper()
	f := giteatest.New(t, p)
	f.SetUser(&giteatest.User{Login: "alice", ID: 7, Email: "alice@example.test"})
	n.put(host, mounted{standIn: f.WebURL(), site: "https://" + host})
	return f
}

const (
	loginPath     = "/api/forges/login"
	githubRowPath = "/api/forges/github%3Agithub.com"
)

// harness is the routes over a manager whose clients are the library's own on an internet of the test, with git and the
// home isolated.
type harness struct {
	*rig
	net     *internet
	handler *HTTPHandler
	mux     *http.ServeMux
	home    string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	home := filepath.Dir(isolateGit(t))
	return harnessIn(t, home, &internet{})
}

func harnessIn(t *testing.T, home string, n *internet) *harness {
	t.Helper()
	h := &harness{rig: newRig(t, t.TempDir(), nil), net: n, home: home}
	h.m.wire(testLogger(), forgeapi.WithWireTransport(n), forgeapi.WithRetries(0), forgeapi.WithLogger(testLogger()))
	h.m.Load(t.Context())
	h.serve()
	return h
}

func (h *harness) serve() {
	h.handler, h.mux = NewHTTPHandler(h.m), http.NewServeMux()
	h.handler.RegisterRoutes(h.mux)
}

// restart ends the manager and its store, as the end of marotte does, and starts them again.
func (h *harness) restart(t *testing.T) {
	t.Helper()
	h.rig = h.rig.restart(t)
	h.serve()
}

func (h *harness) do(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	return sendRoute(t, h.mux, method, path, body)
}

// login posts a token sign-in for kind on host, extra being more of the body's fields with their leading comma. Each has
// the sign-ins of a minute to itself.
func (h *harness) login(t *testing.T, kind Kind, host, token, extra string) *httptest.ResponseRecorder {
	t.Helper()
	h.serve()
	body, err := json.Marshal(map[string]string{"kind": string(kind), "host": host, "token": token})
	if err != nil {
		t.Fatal(err)
	}
	return h.do(t, http.MethodPost, loginPath, strings.TrimSuffix(string(body), "}")+extra+"}")
}

// signedIn is a login that must answer 200 with the id the server minted.
func (h *harness) signedIn(t *testing.T, kind Kind, host, token, extra string) string {
	t.Helper()
	rec := h.login(t, kind, host, token, extra)
	var got LoginResult
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.ForgeID == "" {
		t.Fatalf("POST %s for %s on %q = %d %s, want 200 with the minted id", loginPath, kind, host, rec.Code, rec.Body)
	}
	return got.ForgeID
}

func (h *harness) helperValue(t *testing.T) string {
	t.Helper()
	return mustHelperValue(t, testHelperBin, h.dir)
}

func rowPath(id, tail string) string { return "/api/forges/" + url.PathEscape(id) + tail }

// assertNothingStored checks that a refused sign-in left no row and no helper registration for origin.
func (h *harness) assertNothingStored(t *testing.T, origin string) {
	t.Helper()
	if all := rowsOfTable(t, h.m); len(all) != 0 {
		t.Errorf("marotte.db holds %+v after a refused sign-in, want nothing", all)
	}
	if got := h.m.List(); len(got) != 0 {
		t.Errorf("List() = %+v after a refused sign-in, want nothing", got)
	}
	if got := helperValuesFor(t, origin); len(got) != 0 {
		t.Errorf("credential.%s.helper = %q after a refused sign-in, want nothing registered", origin, got)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	testsupport.Eventually(t, what, cond)
}

// oauth is a site's page for a sign-in by code and its renewals: codes answers the start, polls the site's questions
// one by one, the last again and again, and renew each renewal.
type oauth struct {
	// before runs ahead of an answer to the path it is given.
	before func(path string)
	codes  string
	renew  string
	polls  []string
	asked  []oauthRequest
	mu     sync.Mutex
}

type oauthRequest struct {
	path string
	form url.Values
}

const (
	madeUpDeviceCode = "made-up-device-code"
	pendingPoll      = `{"error":"authorization_pending"}`
	// approvedPoll is GitHub's answer for an app whose tokens end after eight hours.
	approvedPoll = `{"access_token":"ghu_made-up-1","refresh_token":"ghr_made-up-1","expires_in":28800,` +
		`"refresh_token_expires_in":15897600,"token_type":"bearer","scope":"repo,read:org,workflow"}`
	renewedPair = `{"access_token":"ghu_made-up-2","refresh_token":"ghr_made-up-2","expires_in":28800,` +
		`"refresh_token_expires_in":15897600,"token_type":"bearer","scope":"repo,read:org,workflow"}`
	deadPair = `{"error":"bad_refresh_token","error_description":"The refresh token passed is incorrect or expired."}`
)

func deviceCodes(page string, seconds int) string {
	return `{"device_code":"` + madeUpDeviceCode + `","user_code":"ABCD-1234","verification_uri":"` + page + `","expires_in":` +
		strconv.Itoa(seconds) + `,"interval":5}`
}

func (o *oauth) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	o.mu.Lock()
	before := o.before
	o.mu.Unlock()
	if before != nil {
		before(r.URL.Path)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.asked = append(o.asked, oauthRequest{r.URL.Path, r.PostForm})
	answer := o.codes
	switch r.URL.Path {
	case "/login/device/code", "/oauth/authorize_device":
	case "/login/oauth/access_token", "/oauth/token":
		if answer = o.renew; r.PostForm.Get("grant_type") != "refresh_token" {
			answer = o.polls[0]
			if len(o.polls) > 1 {
				o.polls = o.polls[1:]
			}
		}
	case "/oauth/revoke":
		answer = `{}`
	default:
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if strings.Contains(answer, `"error"`) && strings.HasPrefix(r.URL.Path, "/oauth/") {
		w.WriteHeader(http.StatusBadRequest) // GitLab's way; GitHub answers 200
	}
	_, _ = io.WriteString(w, answer)
}

func (o *oauth) set(f func(*oauth)) {
	o.mu.Lock()
	defer o.mu.Unlock()
	f(o)
}

// requests are the forms path was sent.
func (o *oauth) requests(path string) (forms []url.Values) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, r := range o.asked {
		if r.path == path {
			forms = append(forms, r.form)
		}
	}
	return forms
}

// besides answers the paths under prefix from o, and every other from rest.
type besides struct {
	rest   http.RoundTripper
	o      *oauth
	prefix string
}

func (b besides) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasPrefix(r.URL.Path, b.prefix) {
		return handled{b.o}.RoundTrip(r)
	}
	return b.rest.RoundTrip(r)
}

// githubOAuth is github.com's page for sign-ins.
func (n *internet) githubOAuth(polls ...string) *oauth {
	o := &oauth{codes: deviceCodes("https://github.com/login/device", 900), polls: polls, renew: renewedPair}
	n.put("github.com", handled{o})
	return o
}

var giteaUser = giteatest.User{Login: "carol", ID: 8, Email: "carol@example.test"}

func copyBody(w io.Writer, resp *http.Response) (int64, error) { return io.Copy(w, resp.Body) }
