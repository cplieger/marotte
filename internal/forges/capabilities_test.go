package forges

// What an instance and a credential can do, as the page reads it to offer or to leave out a control.

import (
	"context"
	"net/http"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

const githubCapsPath = "/api/forges/github%3Agithub.com/capabilities"

func capabilitiesAt(t *testing.T, h *harness, id string) Capabilities {
	t.Helper()
	NewKeeper(h.m).pass(t.Context())
	var got Capabilities
	decodeJSON(t, getRoute(t, h.mux, rowPath(id, "/capabilities?refresh=1")), &got)
	return got
}

// The manual: GitHub, GitLab and Gitea run the failed jobs again and Forgejo the whole run; Forgejo before 17 and Gitea
// before 1.26 cannot. The button and its words follow this answer; GitHub and GitLab say it for each repository alone.
func TestCapabilitiesRoute_SaysHowEachSiteRunsChecksAgain(t *testing.T) {
	cases := []struct {
		open          func(*testing.T, *internet)
		name, support string
		host          string
		kind          Kind
		whole         bool
	}{
		{name: "GitHub", kind: kindGitHub, support: "unknown", open: func(t *testing.T, n *internet) { n.github(t) }},
		{name: "GitLab", kind: kindGitLab, support: "unknown", open: func(t *testing.T, n *internet) { n.gitlab(t, "gitlab.com") }},
		{name: "Gitea", kind: kindGitea, host: "git.test", support: "yes", open: func(t *testing.T, n *internet) {
			n.gitea(t, "git.test", forgeapi.ProductGitea).SetVersion("1.26.0")
		}},
		{name: "Gitea before 1.26", kind: kindGitea, host: "git.test", support: "no", open: func(t *testing.T, n *internet) {
			n.gitea(t, "git.test", forgeapi.ProductGitea).SetVersion("1.25.4")
		}},
		{name: "Forgejo", kind: kindGitea, host: "git.test", support: "yes", whole: true, open: func(t *testing.T, n *internet) {
			n.gitea(t, "git.test", forgeapi.ProductForgejo).SetVersion("17.0.1+gitea-1.22.0")
		}},
		{name: "Forgejo before 17", kind: kindGitea, host: "git.test", support: "no", whole: true, open: func(t *testing.T, n *internet) {
			n.gitea(t, "git.test", forgeapi.ProductForgejo).SetVersion("16.0.7+gitea-1.22.0")
		}},
		{name: "Codeberg", kind: kindCodeberg, support: "yes", whole: true, open: func(t *testing.T, n *internet) {
			n.gitea(t, "codeberg.org", forgeapi.ProductForgejo)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			tc.open(t, h.net)
			id := h.signedIn(t, tc.kind, tc.host, "made-up-token", "")
			got := capabilitiesAt(t, h, id)
			rerun := got.Connection["rerun_checks"]
			if rerun.Support != tc.support || rerun.Source == "" {
				t.Errorf("rerun_checks = %+v, want %s with what said so", rerun, tc.support)
			}
			if tc.support != "no" && got.RerunWholeRun != tc.whole {
				t.Errorf("rerun_whole_run = %v, want %v", got.RerunWholeRun, tc.whole)
			}
			if got.Account != viewFor(t, h.m, id).Account {
				t.Errorf("the answer names the sign-in %q, want the account's", got.Account)
			}
		})
	}
}

// A verdict nothing answered is "unknown" and never a missing key, or the page would take it for a no.
func TestCapabilitiesRoute_EveryKeyIsThere(t *testing.T) {
	var got Capabilities
	decodeJSON(t, getRoute(t, repoRoutes(recordManager(t, &fakeSite{})), githubCapsPath), &got)
	for _, c := range forgeapi.ConnectionCapabilities() {
		if a, ok := got.Connection[string(c)]; !ok || a.Support != "unknown" {
			t.Errorf("connection %s = %+v (there: %v), want unknown", c, a, ok)
		}
	}
	for _, c := range forgeapi.GrantCapabilities() {
		if a, ok := got.Grant[string(c)]; !ok || a.Support != "unknown" {
			t.Errorf("grant %s = %+v (there: %v), want unknown", c, a, ok)
		}
	}
	if got.Account != testSignIn {
		t.Errorf("the answer names the sign-in %q, want %q", got.Account, testSignIn)
	}
}

// grantFails is a site whose read of the credential's rights fails.
type grantFails struct{ fakeSite }

func (*grantFails) GrantCaps(context.Context, ...forgeapi.GrantOption) (forgeapi.GrantCaps, error) {
	return forgeapi.GrantCaps{}, &forgeapi.Error{Code: forgeapi.CodeReconnectRequired, Kind: forgeapi.KindUnauthorized}
}

func TestCapabilitiesRoute_AFailedReadAnswersTheEnvelope(t *testing.T) {
	rec := getRoute(t, repoRoutes(recordManager(t, &grantFails{})), githubCapsPath)
	body := decodeBody(t, rec)
	if rec.Code != http.StatusUnauthorized || body["code"] != forgeapi.CodeReconnectRequired {
		t.Errorf("GET %s = %d %v, want 401 %s", githubCapsPath, rec.Code, body, forgeapi.CodeReconnectRequired)
	}
	if _, ok := body["connection"]; ok {
		t.Errorf("a failed read carries half a verdict: %v", body)
	}
}

func TestCapabilitiesRoute_RowsThatCannotBeReadAre503(t *testing.T) {
	core := &whoSite{}
	m := recordManager(t, core)
	breakStore(t, m)

	rec := getRoute(t, repoRoutes(m), githubCapsPath)
	if rec.Code != http.StatusServiceUnavailable || core.capsRead != 0 {
		t.Errorf("GET %s = %d %s after %d reads, want 503 and none", githubCapsPath, rec.Code, rec.Body, core.capsRead)
	}
}

func TestCapabilitiesRoute_OnlyGETReads(t *testing.T) {
	core := &whoSite{}
	mux := repoRoutes(recordManager(t, core))
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		rec := sendRoute(t, mux, method, githubCapsPath, "")
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodGet {
			t.Errorf("%s %s = %d Allow %q, want 405 Allow GET", method, githubCapsPath, rec.Code, rec.Header().Get("Allow"))
		}
	}
	if core.capsRead != 0 {
		t.Errorf("the site answered %d reads for another method, want none", core.capsRead)
	}
}

// Right after a start the account is there and its client is not yet; the page is told to try again in a moment.
func TestRoutes_WhileAnAccountIsConnecting(t *testing.T) {
	isolateGit(t)
	r := newRig(t, t.TempDir(), always(&fakeSite{}))
	seed(t, r.m, "bob", githubRecord())
	r.m.Load(t.Context())
	mux := repoRoutes(r.m)

	if got := viewFor(t, r.m, ghID); got.Status != forgeRetrying || got.Error == nil || got.Username != "bob" {
		t.Errorf("row right after a start = %+v, want bob's, connecting", got)
	}
	if rec := getRoute(t, mux, rowPath(ghID, "/repos")); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("GET repos right after a start = %d %s, want 503", rec.Code, rec.Body)
	}
	NewKeeper(r.m).pass(t.Context())
	if rec := getRoute(t, mux, rowPath(ghID, "/repos")); rec.Code != http.StatusOK {
		t.Errorf("GET repos after the first pass = %d %s, want 200", rec.Code, rec.Body)
	}
}
