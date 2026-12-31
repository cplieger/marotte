package forges

// The client the tools engine reads GitHub's releases through: only the account of github.com itself has one, since its
// token would otherwise go to a server it was not made for.

import (
	"bytes"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
)

func TestManagerGitHub_IsTheGitHubComAccountsClient(t *testing.T) {
	h := newHarness(t)
	f := h.net.github(t)
	if c := h.m.GitHub(); c != nil {
		t.Error("GitHub() without an account = a client, want nil")
	}
	h.signedIn(t, kindGitHub, "", "ghp_made-up", "")
	c := h.m.GitHub()
	if c == nil {
		t.Fatal("GitHub() with a github.com account = nil")
	}
	if a, err := c.Whoami(t.Context()); err != nil || a.Login != "alice" {
		t.Errorf("Whoami() through it = %+v, %v; want alice", a, err)
	}
	if got := h.net.tokensAt("api.github.com"); len(got) != 1 || got[0] != "ghp_made-up" {
		t.Errorf("api.github.com was sent %q, want the account's token", got)
	}

	f.Answer("GET /user", 401, nil, `{"message":"Bad credentials"}`)
	NewKeeper(h.m).pass(t.Context())
	if h.m.GitHub() != nil {
		t.Error("GitHub() of an account whose token the site refuses = a client, want nil: the tools go on without one")
	}
	h.net.github(t)
	h.signedIn(t, kindGitHub, "", "ghp_made-up-2", "")
	if h.m.GitHub() == nil {
		t.Error("GitHub() after a new sign-in = nil")
	}
	signedOut(t, h, ghID)
	if h.m.GitHub() != nil {
		t.Error("GitHub() after the sign-out = a client, want nil")
	}
}

func TestManagerGitHub_AnEnterpriseAccountHasNone(t *testing.T) {
	h := newHarness(t)
	h.net.ghes(t, "ghe.test")
	h.net.gitlab(t, "gitlab.com")
	h.signedIn(t, kindGitHub, "ghe.test", "ghp_made-up", "")
	h.signedIn(t, kindGitLab, "", "glpat-made-up", "")
	if h.m.GitHub() != nil {
		t.Error("GitHub() with a GitHub Enterprise and a GitLab account = a client, want nil")
	}
}

func TestDotcomGitHub(t *testing.T) {
	for name, tc := range map[string]struct {
		h    readHandle
		want bool
	}{
		"github.com":                            {readHandle{kind: kindGitHub, host: "github.com"}, true},
		"spelled in another case":               {readHandle{kind: kindGitHub, host: "GitHub.com"}, true},
		"its own API root":                      {readHandle{kind: kindGitHub, host: "github.com", apiBase: "https://api.github.com/"}, true},
		"another API root":                      {readHandle{kind: kindGitHub, host: "github.com", apiBase: "https://api.ghe.example"}, false},
		"an API root equal under Unicode alone": {readHandle{kind: kindGitHub, host: "github.com", apiBase: "http\u017F://api.github.com"}, false},
		"an Enterprise server":                  {readHandle{kind: kindGitHub, host: "ghe.example"}, false},
		"another kind of site at that host":     {readHandle{kind: kindGitea, host: "github.com"}, false},
	} {
		if _, got := dotcomGitHub([]readHandle{tc.h}); got != tc.want {
			t.Errorf("%s: dotcomGitHub() = %v, want %v", name, got, tc.want)
		}
	}
}

// Whatever becomes of a sign-in, no line of the log at any level has its token.
func TestSignIn_NoTokenInTheLog(t *testing.T) {
	logs := capture.Default(t)
	h := newHarness(t)
	f := h.net.github(t)
	o := h.net.githubOAuth()
	h.signedIn(t, kindGitHub, "", "ghp_made-up-secret-1", "")
	gitAnswer(t, h.m, "github.com")
	h.login(t, kindGitHub, "", "ghp_made-up-secret-1", "")
	f.Answer("GET /user", 401, nil, `{"message":"Bad credentials"}`)
	h.login(t, kindGitHub, "", "ghp_made-up-secret-2", "")
	NewKeeper(h.m).pass(t.Context())
	h.net.github(t)
	o.set(func(o *oauth) { o.renew = deadPair })
	seedRotating(t, h.m, 0)
	h.restart(t)
	NewKeeper(h.m).pass(t.Context())
	gitAnswer(t, h.m, "github.com")
	signedOut(t, h, ghID)

	out := rendered(t, logs)
	if len(out) == 0 {
		t.Fatal("nothing was logged, so there is nothing to look at")
	}
	for _, secret := range []string{"ghp_made-up-secret", "ghu_made-up", "ghr_made-up"} {
		if bytes.Contains(out, []byte(secret)) {
			t.Errorf("the log holds %s…", secret)
		}
	}
}
