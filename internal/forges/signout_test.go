package forges

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

func signedOut(t *testing.T, h *harness, id string) SignedOut {
	t.Helper()
	var got SignedOut
	decodeJSON(t, h.do(t, http.MethodDelete, rowPath(id, ""), ""), &got)
	return got
}

func TestSignOut_TheRowTheTokenAndGitsHelperGo(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	const foreign = "!/usr/bin/gh auth git-credential"
	writeGitConfig(t, os.Getenv("GIT_CONFIG_GLOBAL"), "[credential \""+githubOrigin+"\"]\n\thelper =\n\thelper = "+foreign+"\n")
	h.signedIn(t, KindGitHub, "", "ghp_made-up", "")
	if got := helperValuesFor(t, githubOrigin); len(got) != 4 {
		t.Fatalf("Setup: credential.%s.helper = %q, want the foreign pair then marotte's", githubOrigin, got)
	}
	file := filepath.Join(h.home, ".git-credentials")
	writeFixture(t, file, "https://alice:old@github.com\nhttps://bob:tok@other.example/\n")

	signedOut(t, h, ghID)
	h.assertNothingLeft(t)
	if got := helperValuesFor(t, githubOrigin); !slices.Equal(got, []string{"", foreign}) {
		t.Errorf("credential.%s.helper after the sign-out = %q, want only the foreign pair", githubOrigin, got)
	}
	if got := fileBytes(t, file); got != "https://bob:tok@other.example/\n" {
		t.Errorf("~/.git-credentials after the sign-out = %q; want the github.com line gone", got)
	}
	if out := gitAnswer(t, h.m, "github.com"); out != "" {
		t.Errorf("git hears %q for a signed-out account", out)
	}

	// A repeat answers the same, and touches no line of a person's own.
	writeFixture(t, file, "https://alice:kept@github.com\n")
	changes := len(h.changes.all())
	signedOut(t, h, ghID)
	if got := fileBytes(t, file); got != "https://alice:kept@github.com\n" || len(h.changes.all()) != changes {
		t.Errorf("a sign-out of no account left ~/.git-credentials as %q and announced %d changes", got, len(h.changes.all())-changes)
	}
	h.restart(t)
	h.assertNothingLeft(t)

	h.signedIn(t, KindGitHub, "", "ghp_made-up-2", "")
	if got := viewFor(t, h.m, ghID); got.Status != forgeConnected {
		t.Errorf("row after signing in again = %+v, want connected", got)
	}
}

func (h *harness) assertNothingLeft(t *testing.T) {
	t.Helper()
	if all := rowsOfTable(t, h.m); len(all) != 0 {
		t.Errorf("marotte.db still holds %d rows", len(all))
	}
	if got := h.m.List(); len(got) != 0 {
		t.Errorf("List() = %+v, want nothing", got)
	}
}

// Where a site lets a token end itself the sign-out ends it there, and says so; elsewhere the page shows the person
// where they end it.
func TestSignOut_SaysWhetherTheSiteEndedTheToken(t *testing.T) {
	cases := []struct {
		name, host, ends string
		open             func(t *testing.T, n *internet)
		kind             Kind
		want             bool
	}{
		{"GitHub ends no token by itself", "", "", func(t *testing.T, n *internet) { n.github(t) }, KindGitHub, false},
		{"GitLab", "", "DELETE gitlab.com/api/v4/personal_access_tokens/self", func(t *testing.T, n *internet) {
			n.gitlab(t, "gitlab.com").Answer("DELETE /personal_access_tokens/self", http.StatusNoContent, nil, "")
		}, KindGitLab, true},
		{"GitLab fails to", "", "DELETE gitlab.com/api/v4/personal_access_tokens/self", func(t *testing.T, n *internet) {
			n.gitlab(t, "gitlab.com").Answer("DELETE /personal_access_tokens/self", http.StatusInternalServerError, nil, "{}")
		}, KindGitLab, false},
		{"Gitea", "git.test", "DELETE git.test/api/v1/token", func(t *testing.T, n *internet) {
			n.gitea(t, "git.test", forgeapi.ProductGitea).Answer("DELETE /token", http.StatusNoContent, nil, "")
		}, KindGitea, true},
		{"Forgejo has no way", "git.test", "DELETE git.test/api/v1/token", func(t *testing.T, n *internet) {
			n.gitea(t, "git.test", forgeapi.ProductForgejo).Answer("DELETE /token", http.StatusNotFound, nil, "{}")
		}, KindGitea, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			tc.open(t, h.net)
			id := h.signedIn(t, tc.kind, tc.host, "made-up-token", "")
			sent := len(h.net.requests())
			if got := signedOut(t, h, id); got.TokenEnded != tc.want {
				t.Errorf("token_ended = %v, want %v", got.TokenEnded, tc.want)
			}
			asked := []string{}
			for _, r := range h.net.requests()[sent:] {
				asked = append(asked, r.String())
			}
			if tc.ends == "" && len(asked) != 0 || tc.ends != "" && !slices.Equal(asked, []string{tc.ends}) {
				t.Errorf("the site was sent %q, want %q alone", asked, tc.ends)
			}
			h.assertNothingLeft(t)
		})
	}
}

// A sign-out confirmed for one account does not remove the one that signed in meanwhile, also when the page sends it again.
func TestSignOut_AnotherAccountMeanwhileStays(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	h.signedIn(t, KindGitHub, "", "ghp_made-up-a", "")
	before := viewFor(t, h.m, ghID).Account
	h.signedIn(t, KindGitHub, "", "ghp_made-up-b", "")

	rec := h.do(t, http.MethodDelete, githubRowPath+"?account="+before, "")
	if body := decodeBody(t, rec); rec.Code != http.StatusConflict || body["code"] != codeAccountChanged {
		t.Errorf("DELETE for the account before = %d %v, want 409 %s", rec.Code, body, codeAccountChanged)
	}
	if cred := storedCredential(t, h.m, ghID); cred.Token.Reveal() != "ghp_made-up-b" {
		t.Error("the account that signed in meanwhile is gone")
	}
	if rec := h.do(t, http.MethodDelete, githubRowPath+"?account="+viewFor(t, h.m, ghID).Account, ""); rec.Code != http.StatusOK {
		t.Errorf("DELETE for the account that is there = %d %s, want it removed", rec.Code, rec.Body)
	}
	h.assertNothingLeft(t)
}

// Each kind of site keeps pasted tokens and those of a sign-in through the browser on pages of their own.
func TestTokenPage(t *testing.T) {
	cases := []struct {
		want string
		at   record
	}{
		{"https://github.com/settings/tokens", record{Kind: KindGitHub, Host: "github.com"}},
		{"https://github.com/settings/applications", record{Kind: KindGitHub, Host: "github.com", Browser: true}},
		{"https://gitlab.com/-/user_settings/personal_access_tokens", record{Kind: KindGitLab, Host: "gitlab.com"}},
		{"https://gitlab.com/-/user_settings/applications", record{Kind: KindGitLab, Host: "gitlab.com", Browser: true}},
		{"http://git.test:3000/user/settings/applications", record{Kind: KindGitea, Host: "git.test:3000", WebBaseURL: "http://git.test:3000/"}},
		{"https://codeberg.org/user/settings/applications", record{Kind: KindCodeberg, Host: "codeberg.org"}},
	}
	for _, tc := range cases {
		if got := tokenPage(&tc.at); got != tc.want {
			t.Errorf("%s in the browser %v: %s, want %s", tc.at.Kind, tc.at.Browser, got, tc.want)
		}
	}
}

func TestSignOut_AFullDiskKeepsEverything(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	h.signedIn(t, KindGitHub, "", "ghp_made-up", "")
	empty := fillDisk(t, h.m)

	if rec := h.do(t, http.MethodDelete, githubRowPath, ""); rec.Code != http.StatusInternalServerError {
		t.Errorf("DELETE on a full disk = %d %s, want 500", rec.Code, rec.Body)
	}
	empty()
	if got := viewFor(t, h.m, ghID); got.Status != forgeConnected {
		t.Errorf("row = %+v, want it as it was", got)
	}
	if out := gitAnswer(t, h.m, "github.com"); !strings.Contains(out, "password=ghp_made-up\n") {
		t.Errorf("git hears %q, want the token", out)
	}
	if cred := storedCredential(t, h.m, ghID); cred.Token.Reveal() != "ghp_made-up" {
		t.Error("the row lost its token")
	}
}

func TestSignOut_Refusals(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	h.signedIn(t, KindGitHub, "", "ghp_made-up", "")
	if rec := h.do(t, http.MethodDelete, "/api/forges/not-an-id", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("DELETE of a word that is no id = %d %s, want 400", rec.Code, rec.Body)
	}
	restore := breakStore(t, h.m)
	rec := h.do(t, http.MethodDelete, githubRowPath, "")
	if rec.Code != http.StatusServiceUnavailable || decodeBody(t, rec)["code"] != codeConnectionUnusable {
		t.Errorf("DELETE while no row can be read = %d %s, want 503 %s", rec.Code, rec.Body, codeConnectionUnusable)
	}
	restore()
	if got := viewFor(t, h.m, ghID); got.Status != forgeConnected {
		t.Errorf("row after the refused sign-outs = %+v, want it as it was", got)
	}
}

// Once the row is gone the rest is done for a page that has left, or git would go on with a dead registration.
func TestSignOut_IsFinishedWhenThePageGoes(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	h.signedIn(t, KindGitHub, "", "ghp_made-up", "")
	file := filepath.Join(h.home, ".git-credentials")
	writeFixture(t, file, "https://alice:old@github.com\n")
	ctx, cancel := context.WithCancel(t.Context())
	leave := func(context.Context) error { cancel(); return nil }
	h.disk.onSave.Store(&leave)

	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodDelete, githubRowPath, nil))
	h.assertNothingLeft(t)
	if got := fileBytes(t, file); got != "" {
		t.Errorf("~/.git-credentials = %q, want github.com scrubbed", got)
	}
	if got := helperValuesFor(t, githubOrigin); len(got) != 0 {
		t.Errorf("credential.%s.helper = %q, want the registration removed", githubOrigin, got)
	}
}
