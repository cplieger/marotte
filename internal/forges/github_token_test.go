package forges

import (
	"bytes"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/slogx/capture"
)

const dotcomPAT = "ghp-dotcom-token"

func dotcomRecord() connectionSpec { return specFor(KindGitHub, "github.com") }

// storedManager is a loaded manager over a fresh config directory holding
// specs, each with a static token named after its id, its clients reaching no
// forge.
func storedManager(t *testing.T, specs ...connectionSpec) *Manager {
	t.Helper()
	return editedManager(t, func(*creds.Record) {}, specs...)
}

// editedManager is storedManager with each credential passed through edit
// before it is stored.
func editedManager(t *testing.T, edit func(*creds.Record), specs ...connectionSpec) *Manager {
	t.Helper()
	isolateGit(t)
	cfg := t.TempDir()
	withStore(t, cfg, func(store *creds.FileStore) {
		for i := range specs {
			rec := staticCredential(t, &specs[i], "alice", "token-of-"+specs[i].ID)
			edit(&rec)
			putRecord(t, store, specs[i].ID, rec)
		}
	})
	m, _ := loadedManager(t, cfg, forgeapi.WithWireTransport(deadWire{}), forgeapi.WithRetries(0))
	return m
}

func TestGitHubToken_NoConnectionIsAnonymous(t *testing.T) {
	m := storedManager(t)
	if got := m.GitHubToken(t.Context()); got != "" {
		t.Errorf("GitHubToken() with no connection = %q, want \"\"", got)
	}
}

func TestGitHubToken_TheGitHubComConnectionGivesItsToken(t *testing.T) {
	rec := dotcomRecord()
	m := storedManager(t, rec)
	if got, want := m.GitHubToken(t.Context()), "token-of-"+rec.ID; got != want {
		t.Errorf("GitHubToken() with a github.com connection = %q, want %q", got, want)
	}
}

func TestGitHubToken_OtherConnectionsAreAnonymous(t *testing.T) {
	ghes := specFor(KindGitHub, "ghe.example")
	gitlab := specFor(KindGitLab, "gitlab.com")
	proxied := dotcomRecord()
	proxied.APIBaseURL = "https://api.ghe.example"
	cases := []struct {
		name string
		rec  connectionSpec
	}{
		{"enterprise host", ghes},
		{"another forge", gitlab},
		{"github.com record pointed at another API", proxied},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := storedManager(t, tc.rec)
			if got := m.GitHubToken(t.Context()); got != "" {
				t.Errorf("GitHubToken() with only %s = %q, want \"\": the engine sends it to api.github.com", tc.rec.ID, got)
			}
		})
	}
}

func TestGitHubToken_ExplicitDotcomAPIBaseStillAnswers(t *testing.T) {
	rec := dotcomRecord()
	rec.APIBaseURL = "https://api.github.com/"
	m := storedManager(t, rec)
	if got, want := m.GitHubToken(t.Context()), "token-of-"+rec.ID; got != want {
		t.Errorf("GitHubToken() with api_base_url %q = %q, want %q", rec.APIBaseURL, got, want)
	}
}

// The host field is typed and the id keeps the typed spelling, while forgeapi
// sends a "GitHub.com" connection's token to api.github.com all the same.
func TestGitHubToken_AHostSpelledInAnotherCaseIsGitHubCom(t *testing.T) {
	rec := specFor(KindGitHub, "GitHub.com")
	m := storedManager(t, rec)
	if got, want := m.GitHubToken(t.Context()), "token-of-"+rec.ID; got != want {
		t.Errorf("GitHubToken() with only %s = %q, want %q", rec.ID, got, want)
	}
}

// A credential the library refuses to use answers anonymous, so the request
// is sent rather than failed and the row's status tells the user. A removal
// is read from the store per call, so it needs no reload.
func TestGitHubToken_AnUnusableCredentialIsAnonymous(t *testing.T) {
	rec := dotcomRecord()
	t.Run("no stored credential", func(t *testing.T) {
		m := storedManager(t, rec)
		store := liveStore(t, m)
		e, err := store.Load(rec.ID)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := store.Remove(rec.ID, e.Record); err != nil || !ok {
			t.Fatalf("Setup: Remove() = %t, %v", ok, err)
		}
		if got := m.GitHubToken(t.Context()); got != "" {
			t.Errorf("GitHubToken() after the record was removed = %q, want \"\"", got)
		}
	})
	t.Run("marked reconnect-required", func(t *testing.T) {
		m := editedManager(t, func(r *creds.Record) { r.Usability = creds.UsabilityReconnectRequired }, rec)
		if got := m.GitHubToken(t.Context()); got != "" {
			t.Errorf("GitHubToken() over a reconnect-required credential = %q, want \"\"", got)
		}
	})
	t.Run("expired token", func(t *testing.T) {
		m := editedManager(t, func(r *creds.Record) {
			r.Issued, r.Expiry = time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour)
		}, rec)
		if got := m.GitHubToken(t.Context()); got != "" {
			t.Errorf("GitHubToken() over an expired token = %q, want \"\"", got)
		}
	})
}

// A sign-in and a sign-out reach the next request with no reload and no restart.
func TestGitHubToken_FollowsSignInAndSignOut(t *testing.T) {
	h := newConnectHarness(t, reach(aliceGitHub(t))...)
	if got := h.m.GitHubToken(t.Context()); got != "" {
		t.Fatalf("Setup: GitHubToken() before the sign-in = %q, want \"\"", got)
	}
	id := h.signedIn(t, KindGitHub, "", dotcomPAT, "")
	if got := h.m.GitHubToken(t.Context()); got != dotcomPAT {
		t.Errorf("GitHubToken() after the sign-in = %q, want %q", got, dotcomPAT)
	}
	if rec := h.do(t, http.MethodDelete, h.signOutPath(t, id), ""); rec.Code != http.StatusOK {
		t.Fatalf("DELETE = %d %s", rec.Code, rec.Body)
	}
	if got := h.m.GitHubToken(t.Context()); got != "" {
		t.Errorf("GitHubToken() after the sign-out = %q, want \"\"", got)
	}
}

// The token leaves only through the return value: no log line at any level and
// no process environment variable carries it, whether the read succeeds or not.
func TestGitHubToken_TheTokenReachesOnlyTheCaller(t *testing.T) {
	for _, env := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		t.Setenv(env, "")
		if err := os.Unsetenv(env); err != nil {
			t.Fatalf("Setup: Unsetenv(%s) = %v", env, err)
		}
	}
	logs := capture.Default(t)
	rec := dotcomRecord()
	m := storedManager(t, rec)
	want := "token-of-" + rec.ID
	if got := m.GitHubToken(t.Context()); got != want {
		t.Fatalf("GitHubToken() = %q, want %q", got, want)
	}
	markReconnect(t, m, rec.ID)
	if got := m.GitHubToken(t.Context()); got != "" {
		t.Fatalf("GitHubToken() over a refused credential = %q, want \"\"", got)
	}
	if out := rendered(t, logs); bytes.Contains(out, []byte(want)) {
		t.Errorf("the logs carry the token:\n%s", out)
	}
	for _, env := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		if v, ok := os.LookupEnv(env); ok {
			t.Errorf("%s = %q after GitHubToken, want it unset", env, v)
		}
	}
}

// strings.EqualFold reads U+017F as "s": an API base spelled with it would name
// api.github.com and be handed github.com's token.
func TestDotcomGitHub_AUnicodeFoldIsAnotherAPI(t *testing.T) {
	h := readHandle{kind: KindGitHub, host: "github.com", apiBase: "http\u017F://api.github.com"}
	if _, ok := dotcomGitHub([]readHandle{h}); ok {
		t.Errorf("dotcomGitHub(api base %q) = ok, want no github.com connection", h.apiBase)
	}
}
