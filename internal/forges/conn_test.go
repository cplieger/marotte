package forges

// One forgeapi client per loaded sign-in: every reader shares it, so its read
// cache saves the requests it was adopted for, and only a sign-in, a sign-out
// or a Load replaces it. A replaced client's Close keeps no state a test can
// read (forgeapi Client.Close), so the tests hold which client readers get.

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

// etagRepos answers alice/app's repository read with ETag v1 and a request
// carrying it with 304, recording each request's validator, and sends the rest
// to next.
type etagRepos struct {
	next       http.RoundTripper
	validators []string
	mu         sync.Mutex
}

// appPath is alice/app's repository read, and appRoute the route that reads
// it through a connection.
const (
	appPath  = "/repos/alice/app"
	appRoute = "/repos/v1.616c6963652f617070/affordances"
)

func (w *etagRepos) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path != appPath {
		return w.next.RoundTrip(r)
	}
	w.mu.Lock()
	w.validators = append(w.validators, r.Header.Get("If-None-Match"))
	w.mu.Unlock()
	if r.Header.Get("If-None-Match") == `"v1"` {
		resp, err := w.next.RoundTrip(r)
		if err != nil {
			return nil, err
		}
		_ = resp.Body.Close()
		resp.StatusCode, resp.Status, resp.Body, resp.ContentLength = http.StatusNotModified, "304 Not Modified", http.NoBody, 0
		resp.Header.Del("Content-Length")
		resp.Header.Set("ETag", `"v1"`)
		return resp, nil
	}
	resp, err := w.next.RoundTrip(r)
	if resp != nil {
		resp.Header.Set("ETag", `"v1"`)
	}
	return resp, err
}

func (w *etagRepos) seen() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.validators...)
}

// etagHarness is a sign-in harness over alice's github.com fake whose
// alice/app read revalidates.
func etagHarness(t *testing.T) (*connectHarness, *etagRepos) {
	t.Helper()
	f := aliceGitHub(t)
	f.AddRepo(&githubtest.Repo{
		ID: 1, Name: "app", DefaultBranch: "main", Push: true, UpdatedAt: time.Now(),
		Owner: forgeapi.Owner{ForgeID: 42, Login: "alice", Kind: forgeapi.OwnerUser},
	})
	wire := &etagRepos{next: githubWire(t, f)}
	return newConnectHarness(t, append(reach(f), forgeapi.WithWireTransport(wire))...), wire
}

func TestConn_ASecondReadReusesTheConn(t *testing.T) {
	h, wire := etagHarness(t)
	id := h.signedIn(t, KindGitHub, "", "ghp_secret", "")
	sent := len(wire.seen())

	for range 2 {
		if rec := h.do(t, http.MethodGet, "/api/forges/"+id+appRoute+"?refresh=1", ""); rec.Code != http.StatusOK {
			t.Fatalf("GET repos = %d %s", rec.Code, rec.Body)
		}
	}

	if got := wire.seen()[sent:]; len(got) != 2 || got[0] != "" || got[1] != `"v1"` {
		t.Errorf("the two reads carried validators %q, want none then the first's ETag", got)
	}
	rh, err := h.m.reader(id)
	if err != nil {
		t.Fatal(err)
	}
	if hits := rh.core.BudgetState().ReadCache.Hits; hits != 1 {
		t.Errorf("the connection's read cache served %d hits, want 1: both reads went through one client", hits)
	}
}

// openedClients is a manager's opener that keeps each client it opens.
type openedClients struct {
	built []*forgeapi.Client
	mu    sync.Mutex
}

func (o *openedClients) open(ctx context.Context, conn forgeapi.Connection, opts ...forgeapi.Option) (*forgeapi.Client, error) {
	c, err := forgeapi.Open(ctx, conn, opts...)
	if err == nil {
		o.mu.Lock()
		o.built = append(o.built, c)
		o.mu.Unlock()
	}
	return c, err
}

func (o *openedClients) all() []*forgeapi.Client {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]*forgeapi.Client(nil), o.built...)
}

func TestConn_SignInReplacesTheConnOnce(t *testing.T) {
	h := newConnectHarness(t, reach(aliceGitHub(t))...)
	opened := &openedClients{}
	h.m.open = opened.open
	for _, token := range []string{"token-a", "token-b"} {
		h.signedIn(t, KindGitHub, "", token, "")
	}

	built := opened.all()
	if len(built) != 2 {
		t.Fatalf("two sign-ins opened %d clients, want one each", len(built))
	}
	if rh, err := h.m.reader("github:github.com"); err != nil || rh.core != built[1] {
		t.Errorf("reader() answers %p (%v), want B's client %p", rh.core, err, built[1])
	}

	t.Run("the new client holds nothing", func(t *testing.T) {
		h, wire := etagHarness(t)
		id := h.signedIn(t, KindGitHub, "", "ghp_a", "")
		if rec := h.do(t, http.MethodGet, "/api/forges/"+id+appRoute+"?refresh=1", ""); rec.Code != http.StatusOK {
			t.Fatalf("GET repos = %d %s", rec.Code, rec.Body)
		}
		h.signedIn(t, KindGitHub, "", "ghp_b", "")
		sent := len(wire.seen())
		if rec := h.do(t, http.MethodGet, "/api/forges/"+id+appRoute+"?refresh=1", ""); rec.Code != http.StatusOK {
			t.Fatalf("GET repos = %d %s", rec.Code, rec.Body)
		}
		if got := wire.seen()[sent:]; len(got) != 1 || got[0] != "" {
			t.Errorf("the first read after the sign-in carried %q, want no validator: the new account starts empty", got)
		}
	})
}

func TestConn_SignOutDropsTheConn(t *testing.T) {
	h := newConnectHarness(t, reach(aliceGitHub(t))...)
	opened := &openedClients{}
	h.m.open = opened.open
	id := h.signedIn(t, KindGitHub, "", "token", "")
	if rec := h.do(t, http.MethodDelete, h.signOutPath(t, id), ""); rec.Code != http.StatusOK {
		t.Fatalf("DELETE = %d %s", rec.Code, rec.Body)
	}
	if built := opened.all(); len(built) != 1 {
		t.Errorf("a sign-in and its sign-out opened %d clients, want one", len(built))
	}
	if _, err := h.m.reader(id); err == nil {
		t.Error("reader() after the sign-out = a handle, want none: the row and its client are gone")
	}
}

func TestConn_ATokenRefreshKeepsTheConn(t *testing.T) {
	ts := newTokenServer(t, http.StatusOK, rotatedAnswer)
	spec := ts.record()
	cred := rotatingCredential(t, &spec, time.Minute)
	isolateGit(t)
	cfg := t.TempDir()
	withStore(t, cfg, func(store *creds.FileStore) { putRecord(t, store, spec.ID, cred) })
	m, _ := newManager(t, cfg)
	opened := &openedClients{}
	m.open = opened.open
	m.Load(t.Context())
	before, err := m.reader(spec.ID)
	if err != nil {
		t.Fatal(err)
	}

	NewKeeper(m).pass(t.Context())

	if ts.refreshes.Load() != 1 {
		t.Fatalf("Setup: the pass sent %d refreshes, want 1", ts.refreshes.Load())
	}
	after, err := m.reader(spec.ID)
	if err != nil || after.core != before.core || len(opened.all()) != 1 {
		t.Errorf("after a refresh the client is %p (was %p) over %d opens, want the same one opened once",
			after.core, before.core, len(opened.all()))
	}
}
