package forges

import (
	"context"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/go/masked"
)

const rotatedAnswer = `{"access_token":"token-new","token_type":"bearer","scope":"repo","expires_in":28800,` +
	`"refresh_token":"refresh-new","refresh_token_expires_in":15897600}`

// tokenServer is a GitHub Enterprise instance over TLS: its OAuth token
// endpoint answers status and body to every refresh and counts each, and every other
// request reaches a GHES fake signed in as alice.
type tokenServer struct {
	srv  *httptest.Server
	fake *githubtest.Fake
	// before, when set, runs as each refresh arrives, before its answer.
	before    atomic.Pointer[func()]
	refreshes atomic.Int32
}

func newTokenServer(t *testing.T, status int, body string) *tokenServer {
	t.Helper()
	ts := &tokenServer{fake: githubtest.New(t, forgeapi.ProductGHES)}
	ts.fake.SetUser(&githubtest.User{ID: 42, Login: "alice", Name: "Alice", Scopes: []string{"repo"}})
	conn, _ := ts.fake.Connection()
	to, err := url.Parse(conn.WebBaseURL)
	if err != nil {
		t.Fatalf("Setup: the fake's web root: %v", err)
	}
	proxy := httputil.NewSingleHostReverseProxy(to)
	ts.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login/oauth/access_token" {
			ts.refreshes.Add(1)
			if f := ts.before.Load(); f != nil {
				(*f)()
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.srv.Close)
	return ts
}

func (ts *tokenServer) record() connectionSpec {
	host := strings.TrimPrefix(ts.srv.URL, "https://")
	s := specFor(KindGitHub, host)
	s.WebBaseURL = ts.srv.URL
	s.CAPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.srv.Certificate().Raw}))
	s.PrivateAddresses = true
	return s
}

// identityReads is how many identity reads reached ts.
func (ts *tokenServer) identityReads() int { return ts.fake.Sent("GET /user") }

// rotatingCredential is spec's record holding an OAuth token for alice that
// expires in expiresIn, with a month-long refresh token.
func rotatingCredential(t *testing.T, spec *connectionSpec, expiresIn time.Duration) creds.Record {
	t.Helper()
	now := time.Now().Truncate(time.Second)
	rec := staticCredential(t, spec, "alice", "token-old")
	rec.Kind, rec.ClientID = forgeapi.CredKindRotatingOAuth, "client"
	rec.Issued, rec.Expiry = now.Add(-8*time.Hour), now.Add(expiresIn)
	rec.RefreshToken, rec.RefreshExpiry = masked.NewSecret("refresh-old"), now.Add(30*24*time.Hour)
	return rec
}

// keeperManager is a loaded manager holding spec with cred, with its change
// log.
func keeperManager(t *testing.T, spec *connectionSpec, cred *creds.Record) (*Manager, *changeLog) {
	t.Helper()
	isolateGit(t)
	cfg := t.TempDir()
	withStore(t, cfg, func(store *creds.FileStore) { putRecord(t, store, spec.ID, *cred) })
	return loadedManager(t, cfg)
}

func TestKeeper_RefreshesARotatingRecordBeforeExpiry(t *testing.T) {
	ts := newTokenServer(t, http.StatusOK, rotatedAnswer)
	rec := ts.record()
	cred := rotatingCredential(t, &rec, time.Minute)
	m, _ := keeperManager(t, &rec, &cred)

	NewKeeper(m).pass(t.Context())

	got, _ := storedRecord(t, m, rec.ID)
	if got.Token.Reveal() != "token-new" || got.RefreshToken.Reveal() != "refresh-new" {
		t.Errorf("stored credential after a keeper pass = token %q, refresh %q; want the rotated pair token-new, refresh-new",
			got.Token, got.RefreshToken)
	}
	if n := ts.refreshes.Load(); n != 1 {
		t.Errorf("the forge saw %d refreshes during the pass, want 1", n)
	}
	if row := viewFor(t, m, rec.ID); row.Status != forgeConnected {
		t.Errorf("row after a successful refresh = %+v, want connected", row)
	}
}

func TestKeeper_LeavesAStaticRecordAlone(t *testing.T) {
	ts := newTokenServer(t, http.StatusOK, `{"error":"bad_refresh_token"}`)
	rec := ts.record()
	cred := staticCredential(t, &rec, "alice", "pat")
	m, changes := keeperManager(t, &rec, &cred)
	k := NewKeeper(m)
	before := ts.identityReads()

	k.pass(t.Context())
	k.pass(t.Context())

	if n := ts.refreshes.Load(); n != 0 {
		t.Errorf("two passes over a token connection sent %d refreshes, want none", n)
	}
	if n := ts.identityReads() - before; n != 2 {
		t.Errorf("two passes sent %d identity reads, want one a pass", n)
	}
	if got, _ := storedRecord(t, m, rec.ID); got.Token.Reveal() != "pat" || got.Usability != creds.UsabilityUnmarked {
		t.Errorf("stored credential after the passes = token %q, usability %v; want pat, unmarked", got.Token, got.Usability)
	}
	if row := viewFor(t, m, rec.ID); row.Status != forgeConnected || len(changes.all()) > 1 {
		t.Errorf("row after the passes = %+v with %d changes announced, want it connected and at most the first pass's login",
			row, len(changes.all()))
	}
}

// A refresh whose answer is lost may have spent GitHub's single-use refresh
// token, so the row asks for a new sign-in and no later pass refreshes again.
func TestKeeper_ALostRefreshAnswerAsksToReconnect(t *testing.T) {
	ts := newTokenServer(t, http.StatusServiceUnavailable, `{"message":"the token service is down"}`)
	rec := ts.record()
	cred := rotatingCredential(t, &rec, -time.Minute)
	m, _ := keeperManager(t, &rec, &cred)
	k := NewKeeper(m)

	k.pass(t.Context())
	if n := ts.refreshes.Load(); n != 1 {
		t.Fatalf("the pass sent %d refreshes for an expired token, want 1", n)
	}
	row := viewFor(t, m, rec.ID)
	if row.Status != forgeReconnect || row.Error == nil || !strings.Contains(row.Error.Message, "answer was lost") {
		t.Errorf("row after a refresh the forge answered 503 = %+v (%+v), want reconnect naming the lost answer", row, row.Error)
	}
	k.pass(t.Context())
	if n := ts.refreshes.Load(); n != 1 {
		t.Errorf("the second pass sent %d refreshes in all, want still 1: a reconnect row is never sent", n)
	}
}

// A refresh that never reached the forge spent nothing, so the row stays
// usable and retrying with its credential as it was.
func TestKeeper_AnUnsentRefreshRetries(t *testing.T) {
	ts := newTokenServer(t, http.StatusOK, rotatedAnswer)
	rec := ts.record()
	cred := rotatingCredential(t, &rec, -time.Minute)
	m, _ := keeperManager(t, &rec, &cred)
	ts.srv.Close()

	NewKeeper(m).pass(t.Context())

	if row := viewFor(t, m, rec.ID); row.Status != forgeRetrying {
		t.Errorf("row after a refresh that reached no forge = %+v (%+v), want retrying", row, row.Error)
	}
	if got, _ := storedRecord(t, m, rec.ID); got.RefreshToken.Reveal() != "refresh-old" || got.Usability != creds.UsabilityUnmarked {
		t.Errorf("stored credential = refresh %q, usability %v; want refresh-old, unmarked", got.RefreshToken, got.Usability)
	}
}

// The cursor a check reads from its client is kept in memory and handed to
// the client a sign-in builds next, and is never written to the store.
func TestKeeper_KeepsTheRotationCursorForTheNextClient(t *testing.T) {
	const moved = forgeapi.RotationCursor("repo-7:12")
	h := newConnectHarness(t, reach(aliceGitHub(t))...)
	opened := 0
	h.m.open = func(ctx context.Context, conn forgeapi.Connection, opts ...forgeapi.Option) (*forgeapi.Client, error) {
		// The first client stands in for one whose folds moved the cursor.
		if opened++; opened == 1 {
			opts = append(opts, forgeapi.WithRotationCursor(moved))
		}
		return forgeapi.Open(ctx, conn, opts...)
	}
	id := h.signedIn(t, KindGitHub, "", "ghp_a", "")
	log := logStore(t, h.m)

	NewKeeper(h.m).pass(t.Context())
	if got := log.log(); len(got) != 0 {
		t.Errorf("a pass with a moved cursor wrote %q to the store, want nothing", got)
	}
	h.signedIn(t, KindGitHub, "", "ghp_b", "")
	rh, err := h.m.reader(id)
	if err != nil {
		t.Fatal(err)
	}
	if opened != 2 {
		t.Fatalf("Setup: two sign-ins opened %d clients, want 2", opened)
	}
	if got := rh.core.BudgetState().RotationCursor; got != moved {
		t.Errorf("the client a sign-in built resumes at %q, want the cursor its predecessor held, %q", got, moved)
	}
	if rec, _ := storedRecord(t, h.m, id); strings.Contains(string(rec.Settings.Reveal()), string(moved)) {
		t.Errorf("the stored settings %s carry the cursor, want it in memory only", rec.Settings.Reveal())
	}
}

func TestKeeper_RunsAPassEveryInterval(t *testing.T) {
	isolateGit(t)
	f := testGitHub(t)
	m := recordManager(t, f)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	k := NewKeeper(m)
	k.every = 20 * time.Millisecond
	go k.Run(ctx)

	deadline := time.Now().Add(10 * time.Second)
	for f.Sent("GET /user") < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("identity reads ten seconds after the keeper started = %d, want a pass every interval", f.Sent("GET /user"))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestKeeper_StopsOnContextCancel(t *testing.T) {
	m := recordManager(t, testGitHub(t))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		NewKeeper(m).Run(ctx)
		close(done)
	}()

	cancel()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return within 5s of its context ending")
	}
}
