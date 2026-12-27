package forges

import (
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

// authWire records each request's URL and Authorization header and sends it
// on to next.
type authWire struct {
	next http.RoundTripper
	seen []string
	auth []string
	mu   sync.Mutex
}

func (w *authWire) RoundTrip(r *http.Request) (*http.Response, error) {
	w.mu.Lock()
	w.seen = append(w.seen, r.URL.String())
	w.auth = append(w.auth, r.Header.Get("Authorization"))
	w.mu.Unlock()
	return w.next.RoundTrip(r)
}

func TestOpenConn_CarriesTheConnectionAndTheStoredToken(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGHES)
	f.SetUser(&githubtest.User{ID: 42, Login: "alice", Name: "Alice"})
	conn, _ := f.Connection()
	host := strings.TrimPrefix(conn.WebBaseURL, "http://")
	spec := specFor(KindGitHub, host)
	spec.WebBaseURL, spec.PlaintextHTTP, spec.PrivateAddresses = conn.WebBaseURL, true, true
	store := openTestStore(t, t.TempDir())
	rec := staticCredential(t, &spec, "alice", "ghe-token")
	putRecord(t, store, spec.ID, rec)
	e, err := store.Load(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	wire := &authWire{next: http.DefaultTransport}

	core, _, err := openConn(t.Context(), store, &spec, e.Record.Binding, "", forgeapi.Open,
		[]forgeapi.Option{forgeapi.WithWireTransport(wire)})
	if err != nil {
		t.Fatalf("openConn(%+v) = %v", spec, err)
	}
	acct, err := core.Whoami(t.Context())
	if err != nil || acct.Login != "alice" {
		t.Fatalf("Whoami() = %+v, %v; want alice", acct, err)
	}
	want := conn.WebBaseURL + "/api/v3/user"
	wire.mu.Lock()
	defer wire.mu.Unlock()
	i := slices.Index(wire.seen, want)
	if i < 0 {
		t.Fatalf("the wire saw %q, want a request to the record's web base %q", wire.seen, want)
	}
	if got := wire.auth[i]; !strings.HasSuffix(got, " ghe-token") {
		t.Errorf("Authorization = %q, want the stored token", got)
	}
}

func TestOpenConn_TheSourceCarriesTheConnectionsPostures(t *testing.T) {
	ts := newTokenServer(t, http.StatusOK, rotatedAnswer)
	spec := ts.record()
	store := openTestStore(t, t.TempDir())
	putRecord(t, store, spec.ID, rotatingCredential(t, &spec, time.Minute))
	e, err := store.Load(spec.ID)
	if err != nil {
		t.Fatal(err)
	}

	_, src, err := openConn(t.Context(), store, &spec, e.Record.Binding, "", forgeapi.Open, nil)
	if err != nil {
		t.Fatalf("openConn(a private-range record) = %v", err)
	}
	token, err := src.Token(t.Context())
	if err != nil || token != "token-new" || ts.refreshes.Load() != 1 {
		t.Errorf("Token() = %q, %v after %d refreshes; want token-new from one refresh through the record's CA and opt-in",
			token, err, ts.refreshes.Load())
	}

	bare, err := creds.NewStoredSource(connectionFor(&spec), store, spec.ID, e.Record.Binding)
	if err == nil {
		_, err = bare.Token(t.Context())
	}
	if err == nil {
		t.Error("a source built without the record's postures handed over a token, want it refused")
	}
}
