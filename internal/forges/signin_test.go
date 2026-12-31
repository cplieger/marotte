package forges

// Signing in with a token, through the library's own connector and client against its stand-ins for the sites: what is
// saved, what the site is sent, and what a refusal leaves.

import (
	"context"
	"database/sql"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/httpreply"
)

// siteCase is one kind of site as a person signs in to it.
type siteCase struct {
	open               func(*testing.T, *internet)
	name, host, origin string
	// refuse has the site answer who a token is with a 401.
	refuse func(*testing.T, *internet)
	id     string
	kind   Kind
}

func everySite() []siteCase {
	return []siteCase{
		{
			name: "GitHub", kind: kindGitHub, id: ghID, origin: githubOrigin,
			open: func(t *testing.T, n *internet) { n.github(t) },
			refuse: func(t *testing.T, n *internet) {
				n.github(t).Answer("GET /user", http.StatusUnauthorized, nil, `{"message":"Bad credentials"}`)
			},
		},
		{
			name: "GitLab", kind: kindGitLab, id: "gitlab:gitlab.com", origin: "https://gitlab.com",
			open: func(t *testing.T, n *internet) { n.gitlab(t, "gitlab.com") },
			refuse: func(t *testing.T, n *internet) {
				n.gitlab(t, "gitlab.com").Answer("GET /user", http.StatusUnauthorized, nil, `{"message":"401 Unauthorized"}`)
			},
		},
		{
			name: "Gitea on a port", kind: kindGitea, host: "git.test:3000", id: "gitea:git.test:3000", origin: "https://git.test:3000",
			open: func(t *testing.T, n *internet) { n.gitea(t, "git.test:3000", forgeapi.ProductGitea) },
			refuse: func(t *testing.T, n *internet) {
				n.gitea(t, "git.test:3000", forgeapi.ProductGitea).Answer("GET /user", http.StatusUnauthorized, nil, `{"message":"token is required"}`)
			},
		},
		{
			name: "Codeberg", kind: kindCodeberg, id: "codeberg:codeberg.org", origin: "https://codeberg.org",
			open: func(t *testing.T, n *internet) { n.gitea(t, "codeberg.org", forgeapi.ProductForgejo) },
			refuse: func(t *testing.T, n *internet) {
				n.gitea(t, "codeberg.org", forgeapi.ProductForgejo).Answer("GET /user", http.StatusUnauthorized, nil, `{"message":"token is required"}`)
			},
		},
	}
}

func eachSite(t *testing.T, f func(t *testing.T, h *harness, s *siteCase)) {
	t.Helper()
	for _, s := range everySite() {
		t.Run(s.name, func(t *testing.T) {
			h := newHarness(t)
			s.open(t, h.net)
			f(t, h, &s)
		})
	}
}

// A token sign-in lasts: git and the pull requests have the account at once, and so have they after a restart.
func TestPATSignIn_IsSavedAndLastsOverARestart(t *testing.T) {
	eachSite(t, func(t *testing.T, h *harness, s *siteCase) {
		if id := h.signedIn(t, s.kind, s.host, "made-up-token-1", ""); id != s.id {
			t.Fatalf("minted id = %q, want %q", id, s.id)
		}
		cred := storedCredential(t, h.m, s.id)
		if cred.Kind != forgeapi.CredKindStatic || cred.Token.Reveal() != "made-up-token-1" || cred.Account != "alice" || cred.AccountID != 7 ||
			cred.Family != s.kind.family() || cred.WebBaseURL != s.origin {
			t.Errorf("stored sign-in = kind %v, account %s (%d), family %v at %s; want alice's token at %s", cred.Kind, cred.Account, cred.AccountID, cred.Family, cred.WebBaseURL, s.origin)
		}
		if got := helperValuesFor(t, s.origin); !slices.Equal(got, []string{"", h.helperValue(t)}) {
			t.Errorf("credential.%s.helper = %q, want the reset then marotte's value", s.origin, got)
		}
		was := viewFor(t, h.m, s.id)
		if was.Status != forgeConnected || was.Username != "alice" || was.Error != nil || was.CheckedAt == 0 {
			t.Errorf("row after the sign-in = %+v, want alice connected and checked", was)
		}
		if got := h.changes.all(); !slices.Equal(got, []Change{{ID: s.id, AccountChanged: true}}) {
			t.Errorf("notified %+v, want the new account once", got)
		}

		h.restart(t)
		NewKeeper(h.m).pass(t.Context())
		now := viewFor(t, h.m, s.id)
		now.CheckedAt = was.CheckedAt
		if !reflect.DeepEqual(now, was) {
			t.Errorf("row after a restart = %+v, want %+v", now, was)
		}
		if out := gitAnswer(t, h.m, strings.TrimPrefix(s.origin, "https://")); !strings.Contains(out, "password=made-up-token-1\n") {
			t.Errorf("git hears %q after a restart, want the token", out)
		}
	})
}

func TestPATSignIn_ScrubsTheHostsCleartextCredential(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	file := filepath.Join(h.home, ".git-credentials")
	writeFixture(t, file, "https://alice:old@github.com\nhttps://bob:tok@other.example/\n")

	h.signedIn(t, kindGitHub, "", "ghp_made-up", "")
	if got := fileBytes(t, file); got != "https://bob:tok@other.example/\n" {
		t.Errorf("~/.git-credentials after the sign-in = %q, want the github.com line gone and the other kept", got)
	}
}

func TestPATSignIn_ARefusedTokenLeavesNothing(t *testing.T) {
	eachSite(t, func(t *testing.T, h *harness, s *siteCase) {
		s.refuse(t, h.net)
		rec := h.login(t, s.kind, s.host, "made-up-revoked", "")
		if body := decodeBody(t, rec); rec.Code != http.StatusUnauthorized || body["error"] == "" || body["kind"] != "unauthorized" {
			t.Errorf("POST %s with a refused token = %d %v, want 401 {error, kind: unauthorized}", loginPath, rec.Code, body)
		}
		h.assertNothingStored(t, s.origin)
		if len(h.changes.all()) != 0 {
			t.Errorf("a refused sign-in notified %+v", h.changes.all())
		}
	})
}

// One address holds one account: whoever signs in as another one there takes its place, and the site is asked with the
// new token alone.
func TestPATSignIn_AnotherAccountAtTheSameHostTakesItsPlace(t *testing.T) {
	h := newHarness(t)
	f := h.net.github(t)
	h.signedIn(t, kindGitHub, "", "ghp_made-up-alice", "")
	first := viewFor(t, h.m, ghID)
	f.SetUser(&githubtest.User{Login: "carol", ID: 8, Scopes: aliceScopes})

	h.signedIn(t, kindGitHub, "", "ghp_made-up-carol", "")
	got := viewFor(t, h.m, ghID)
	if got.Username != "carol" || got.Status != forgeConnected || got.Account == first.Account {
		t.Errorf("row = %+v after %+v, want carol connected under a sign-in of her own", got, first)
	}
	if cred := storedCredential(t, h.m, ghID); cred.Account != "carol" || cred.Token.Reveal() != "ghp_made-up-carol" {
		t.Errorf("the row holds the sign-in of %s", cred.Account)
	}
	if n := len(h.m.List()); n != 1 {
		t.Errorf("%d rows for one address, want one", n)
	}
	sent := len(h.net.requests())
	NewKeeper(h.m).pass(t.Context())
	for _, r := range h.net.requests()[sent:] {
		if strings.Contains(r.authorization, "alice") {
			t.Errorf("%s went out with the old account's token", r.String())
		}
	}
}

// A sign-in that fails leaves the account that is there as it was: in the row, for git, and after a restart.
func TestPATSignIn_AFailureKeepsTheOldAccount(t *testing.T) {
	carol := githubtest.User{Login: "carol", ID: 8, Scopes: aliceScopes}
	cases := map[string]struct {
		prepare func(t *testing.T, h *harness, f *githubtest.Fake)
		status  int
	}{
		"the site refuses the new token": {
			func(t *testing.T, _ *harness, f *githubtest.Fake) {
				f.Answer("GET /user", http.StatusUnauthorized, nil, `{"message":"Bad credentials"}`)
			}, http.StatusUnauthorized,
		},
		"the disk is full, the same account": {
			func(t *testing.T, h *harness, _ *githubtest.Fake) { fillDisk(t, h.m) }, http.StatusServiceUnavailable,
		},
		"the new account's row cannot be saved": {
			func(t *testing.T, h *harness, f *githubtest.Fake) {
				f.SetUser(&carol)
				asked := false
				t.Cleanup(func() {
					if !asked {
						t.Error("nothing was to be saved, so this case shows nothing")
					}
				})
				fail := func(context.Context) error {
					asked = true
					// Whatever ends marotte before this save has to leave alice's sign-in in the row.
					var there bool
					if err := h.m.table.file.Read(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) error {
						_, found, err := sqlitestore.One(ctx, tx, func(rs *sql.Rows) (n int, err error) { return n, rs.Scan(&n) },
							`select 1 from forge_connections where id = ? and credential is not null`, ghID)
						there = found
						return err
					}); err != nil || !there {
						t.Errorf("before the new sign-in is saved the row holds none (%v): a stop here would lose alice's", err)
					}
					return errors.New("a made-up fault of the disk")
				}
				h.disk.onSave.Store(&fail)
			}, http.StatusServiceUnavailable,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			f := h.net.github(t)
			h.signedIn(t, kindGitHub, "", "ghp_made-up-alice", "")
			was := viewFor(t, h.m, ghID)
			tc.prepare(t, h, f)

			if rec := h.login(t, kindGitHub, "", "ghp_made-up-new", ""); rec.Code != tc.status {
				t.Fatalf("sign-in = %d %s, want %d", rec.Code, rec.Body, tc.status)
			} else if strings.Contains(rec.Body.String(), "may or may not") {
				t.Errorf("the person reads %s, though nothing was saved", rec.Body)
			}
			h.disk.onSave.Store(nil)
			h.disk.full.Store(false)
			if got := viewFor(t, h.m, ghID); !reflect.DeepEqual(got, was) {
				t.Errorf("row after the failed sign-in = %+v, want %+v", got, was)
			}
			if cred := storedCredential(t, h.m, ghID); cred.Token.Reveal() != "ghp_made-up-alice" {
				t.Errorf("the row holds another token than alice's")
			}
			if out := gitAnswer(t, h.m, "github.com"); !strings.Contains(out, "password=ghp_made-up-alice\n") {
				t.Errorf("git hears %q, want alice's token", out)
			}
		})
	}
}

func TestPATSignIn_RowsThatCannotBeReadAre503AndSendNothing(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	defer breakStore(t, h.m)()

	rec := h.login(t, kindGitHub, "", "ghp_made-up", "")
	if body := decodeBody(t, rec); rec.Code != http.StatusServiceUnavailable || body["code"] != codeConnectionUnusable {
		t.Errorf("sign-in over rows that cannot be read = %d %v, want 503 %s", rec.Code, body, codeConnectionUnusable)
	}
	if n := len(h.net.requests()); n != 0 {
		t.Errorf("the site saw %d requests, want none: the account could not be saved", n)
	}
}

// Each fault of a site reaches the form as what it is, so that the person knows whether the token or the network is at
// fault.
func TestPATSignIn_TheSitesFaultsAreNamed(t *testing.T) {
	cases := map[string]struct {
		open       func(t *testing.T, n *internet)
		code, kind string
		status     int
	}{
		"nobody at the address": {func(*testing.T, *internet) {}, forgeapi.CodeUnreachable, "transient", http.StatusServiceUnavailable},
		"an outage": {func(t *testing.T, n *internet) {
			n.github(t).Answer("GET /user", http.StatusServiceUnavailable, nil, `{"message":"down"}`)
		}, "", "upstream", http.StatusBadGateway},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			tc.open(t, h.net)
			rec := h.login(t, kindGitHub, "", "ghp_made-up", "")
			if body := decodeBody(t, rec); rec.Code != tc.status || body["kind"] != tc.kind || body["code"] != tc.code {
				t.Errorf("sign-in = %d %v, want %d %s with code %q", rec.Code, body, tc.status, tc.kind, tc.code)
			}
			h.assertNothingStored(t, githubOrigin)
		})
	}
}

// dnsName253 is a DNS name of the 253 octets RFC 1035 allows.
var dnsName253 = strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 61)

// The host becomes the address the token is sent to, so whatever is not a bare host is refused before any request.
func TestPATSignIn_ABodyThatDoesNotSayWhereIsRefused(t *testing.T) {
	refusals := []struct{ name, body, code, message string }{
		{"an unknown kind", `{"kind":"bitbucket","token":"t"}`, codeKindInvalid, ""},
		{"a null body", `null`, "", "invalid json"},
		{"an array body", `[{"kind":"github","token":"t"}]`, "", "invalid json"},
		{"a trailing value", `{"kind":"github","token":"t"}{"kind":"gitlab"}`, "", "invalid json"},
		{"an empty token", `{"kind":"github","token":""}`, codeTokenRequired, ""},
		{"a host with a path", `{"kind":"gitea","host":"git.test/x","token":"t"}`, "", errHostInvalid.Error()},
		{"a host with userinfo", `{"kind":"gitea","host":"u@git.test","token":"t"}`, "", errHostInvalid.Error()},
		{"a host that moves the address", `{"kind":"github","host":"github.com:443@evil.example","token":"t"}`, "", errHostInvalid.Error()},
		{"a host with a backslash", `{"kind":"gitea","host":"git\\.test","token":"t"}`, "", errHostInvalid.Error()},
		{"a Gitea body with no host", `{"kind":"gitea","token":"t"}`, "", errHostInvalid.Error()},
		{"a non-ASCII host", `{"kind":"gitea","host":"g\u0130thub.com","token":"t"}`, "", errHostInvalid.Error()},
		{"a host over the bound", `{"kind":"gitea","host":"` + dnsName253[:maxHostBytes-5] + `:65535","token":"t"}`, "", errHostInvalid.Error()},
		{"a 9 KiB host", `{"kind":"gitea","host":"` + strings.Repeat("a", 9<<10) + `","token":"t"}`, "", errHostInvalid.Error()},
		{
			"a proxy with userinfo", `{"kind":"gitea","host":"git.test","token":"t","proxy":"http://alice:made-up@proxy.test:3128"}`,
			"", errProxyInvalid.Error(),
		},
		{"a web base on another host", `{"kind":"github","token":"t","web_base_url":"https://evil.test"}`, codeWebBaseInvalid, ""},
		{"a web base on another port", `{"kind":"github","token":"t","web_base_url":"https://github.com:8443"}`, codeWebBaseInvalid, ""},
		{"a web base with a path", `{"kind":"github","token":"t","web_base_url":"https://github.com/elsewhere"}`, codeWebBaseInvalid, ""},
		{"a web base with userinfo", `{"kind":"github","token":"t","web_base_url":"https://user:pw@github.com"}`, codeWebBaseInvalid, ""},
		{
			"a web base whose host equals the host only under a Unicode fold",
			`{"kind":"gitea","host":"kit.test","token":"t","web_base_url":"https://\u212Ait.test"}`, codeWebBaseInvalid, "",
		},
	}
	h := newHarness(t)
	for _, tc := range refusals {
		h.serve()
		rec := h.do(t, http.MethodPost, loginPath, tc.body)
		body := decodeBody(t, rec)
		if rec.Code != http.StatusBadRequest || (tc.code != "" && body["code"] != tc.code) || (tc.message != "" && body["error"] != tc.message) {
			t.Errorf("%s = %d %v, want 400 code %q error %q", tc.name, rec.Code, body, tc.code, tc.message)
		}
	}
	if seen := h.net.requests(); len(seen) != 0 {
		t.Errorf("the refused sign-ins sent %v, want nothing", seen)
	}
	h.assertNothingStored(t, "https://git.test")
}

// The library keeps an account under a name of 256 bytes at most, and the longest kind takes nine of them.
func TestPATSignIn_TheLongestHostStillHasARow(t *testing.T) {
	h := newHarness(t)
	host := dnsName253[:maxHostBytes-6] + ":65535"
	h.net.put(host, nil)
	h.net.gitea(t, host, forgeapi.ProductGitea)
	id := h.signedIn(t, kindGitea, host, "made-up", "")
	if rec := h.do(t, http.MethodGet, rowPath(id, ""), ""); rec.Code != http.StatusOK {
		t.Errorf("GET %s = %d %s, want its row", id, rec.Code, rec.Body)
	}
	if rec := h.do(t, http.MethodDelete, rowPath(id, ""), ""); rec.Code != http.StatusOK {
		t.Errorf("DELETE %s = %d %s, want 200", id, rec.Code, rec.Body)
	}
}

// An account at an address with a port, an IPv6 one too, is read, checked and signed out through the gate every request
// passes, which refuses a path with an encoded backslash or slash in it.
func TestRoutes_AnAddressWithAPortPassesThePathGate(t *testing.T) {
	for _, host := range []string{"127.0.0.1:19980", "[::1]:3000", "git.test"} {
		t.Run(host, func(t *testing.T) {
			h := newHarness(t)
			h.net.gitea(t, host, forgeapi.ProductGitea)
			id := h.signedIn(t, kindGitea, host, "made-up", `,"private_addresses":true`)
			gate := httpreply.CanonicalPaths(h.mux)
			for _, tc := range []struct{ method, tail string }{
				{http.MethodGet, ""}, {http.MethodPost, "/probe"}, {http.MethodGet, "/repos"}, {http.MethodGet, "/capabilities"}, {http.MethodDelete, ""},
			} {
				if rec := sendRoute(t, gate, tc.method, rowPath(id, tc.tail), ""); rec.Code != http.StatusOK {
					t.Errorf("%s %s = %d %s, want 200", tc.method, rowPath(id, tc.tail), rec.Code, rec.Body)
				}
			}
			if left := h.m.List(); len(left) != 0 {
				t.Errorf("rows after the sign-out = %+v, want none", left)
			}
		})
	}
}

func TestPATSignIn_TheHostsOwnOriginIsStoredPlain(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	h.signedIn(t, kindGitHub, "", "ghp_made-up", `,"web_base_url":"https://GitHub.com/"`)
	if got := storedRow(t, h.m, ghID).record.WebBaseURL; got != githubOrigin {
		t.Errorf("web base = %q, want it as scheme://host", got)
	}
}

// onLoopback is a harness over the wire that marotte ships, and rt's site at a real loopback address over plain HTTP.
func onLoopback(t *testing.T, rt func(h *harness) http.RoundTripper) (h *harness, origin, host string) {
	t.Helper()
	h = newHarness(t)
	h.m.wire(testLogger(), forgeapi.WithRetries(0), forgeapi.WithLogger(testLogger()))
	var site http.RoundTripper
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.URL.Host, r.URL.Scheme, r.RequestURI = r.Host, "http", ""
		resp, err := site.RoundTrip(r)
		if err != nil {
			t.Errorf("the stand-in site: %v", err)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		maps.Copy(w.Header(), resp.Header)
		w.WriteHeader(resp.StatusCode)
		copyBody(w, resp)
	}))
	t.Cleanup(srv.Close)
	host = strings.TrimPrefix(srv.URL, "http://")
	h.net.gitea(t, host, forgeapi.ProductGitea)
	site = rt(h)
	return h, srv.URL, host
}

// A site at home over plain HTTP needs both switches, and a refusal names the one that is missing before the token is
// sent anywhere.
func TestPATSignIn_ASiteAtHomeNeedsItsSwitches(t *testing.T) {
	h, origin, host := onLoopback(t, func(h *harness) http.RoundTripper { return h.net })
	extra := func(switches string) string { return `,"web_base_url":"` + origin + `"` + switches }
	for _, tc := range []struct{ switches, code string }{
		{`,"plaintext_http":true`, forgeapi.CodePrivateAddressRefused},
		{`,"private_addresses":true`, forgeapi.CodePlaintextRefused},
	} {
		rec := h.login(t, kindGitea, host, "made-up", extra(tc.switches))
		if got := decodeBody(t, rec); rec.Code != http.StatusBadRequest || got["code"] != tc.code {
			t.Errorf("sign-in with only %s = %d %v, want 400 coded %q", tc.switches, rec.Code, got, tc.code)
		}
		h.assertNothingStored(t, origin)
	}
	if seen := h.net.requests(); len(seen) != 0 {
		t.Errorf("the refused sign-ins sent %v, want nothing", seen)
	}

	id := h.signedIn(t, kindGitea, host, "made-up", extra(`,"plaintext_http":true,"private_addresses":true`))
	if got := storedRow(t, h.m, id).record; got.WebBaseURL != origin || !got.PlaintextHTTP || !got.PrivateAddresses {
		t.Errorf("row = %+v; want the address with both switches", got)
	}
	NewKeeper(h.m).pass(t.Context())
	if got := viewFor(t, h.m, id); got.Status != forgeConnected {
		t.Errorf("row after a check = %+v, want connected: the switches are the account's from then on", got)
	}
}

// A refusal of the site: Reconnect for a dead token, the site's reason for an account it refuses, with the right that is
// missing where the site names it, and a note that goes by itself for a network fault. The first two last over a
// restart, stop git's sign-in, and send the site nothing until the person has done what the row says.
func TestAccountHealth_EachRefusalAndItsRemedy(t *testing.T) {
	cases := []struct {
		name, id string
		open     func(t *testing.T, n *internet) (refuse func())
		kind     Kind
		status   ForgeStatus
		needs    string
	}{
		{
			name: "GitHub refuses the token", id: ghID, kind: kindGitHub, status: forgeReconnect,
			open: func(t *testing.T, n *internet) func() {
				f := n.github(t)
				return func() {
					f.Answer("GET /user", http.StatusUnauthorized, nil, `{"message":"Bad credentials"}`)
				}
			},
		},
		{
			name: "a right is missing at GitHub", id: ghID, kind: kindGitHub, status: forgeRefused, needs: "contents=read",
			open: func(t *testing.T, n *internet) func() {
				f := n.github(t)
				return func() {
					f.Answer("GET /user", http.StatusForbidden, http.Header{"X-Accepted-Github-Permissions": {"contents=read"}},
						`{"message":"Resource not accessible by personal access token"}`)
				}
			},
		},
		{
			name: "a scope is missing at GitLab", id: "gitlab:gitlab.com", kind: kindGitLab, status: forgeRefused,
			open: func(t *testing.T, n *internet) func() {
				f := n.gitlab(t, "gitlab.com")
				return func() {
					f.Answer("GET /user", http.StatusForbidden, nil,
						`{"error":"insufficient_scope","error_description":"The request requires higher privileges than provided by the access token.","scope":"api read_api"}`)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			refuse := tc.open(t, h.net)
			h.signedIn(t, tc.kind, "", "made-up-token", "")
			host := viewFor(t, h.m, tc.id).Host
			refuse()
			NewKeeper(h.m).pass(t.Context())
			got := viewFor(t, h.m, tc.id)
			if got.Status != tc.status || got.Error == nil || !strings.Contains(got.Error.Needs, tc.needs) {
				t.Fatalf("row after the refusal = %+v (%+v), want %s naming %q", got, got.Error, tc.status, tc.needs)
			}

			h.restart(t)
			sent := len(h.net.requests())
			NewKeeper(h.m).pass(t.Context())
			if got := viewFor(t, h.m, tc.id); got.Status != tc.status || got.Error == nil || got.Error.Message == "" {
				t.Errorf("row after a restart = %+v, want %s with a reason", got, tc.status)
			}
			if out := gitAnswer(t, h.m, host); strings.Contains(out, "password") {
				t.Errorf("git hears %q for a refused account, want no token", out)
			}
			for _, tail := range []string{"/repos", "/capabilities"} {
				if rec := h.do(t, http.MethodGet, rowPath(tc.id, tail), ""); rec.Code != http.StatusNotFound {
					t.Errorf("GET %s = %d %s, want 404", tail, rec.Code, rec.Body)
				}
			}
			if got := h.net.requests()[sent:]; len(got) != 0 {
				t.Errorf("a pass, git and the routes sent %v to the site, want nothing", got)
			}

			tc.open(t, h.net) // the site is content again
			probe := h.do(t, http.MethodPost, rowPath(tc.id, "/probe"), "")
			if tc.status == forgeReconnect {
				if probe.Code != http.StatusConflict || decodeBody(t, probe)["code"] != codeReconnectRequired {
					t.Errorf("Check of a dead token = %d %s, want 409 reconnect_required", probe.Code, probe.Body)
				}
				h.signedIn(t, tc.kind, "", "made-up-token-2", "")
			} else if probe.Code != http.StatusOK {
				t.Errorf("Check with the site content again = %d %s, want 200", probe.Code, probe.Body)
			}
			if got := viewFor(t, h.m, tc.id); got.Status != forgeConnected || got.Error != nil {
				t.Errorf("row after its remedy = %+v, want connected", got)
			}
			if out := gitAnswer(t, h.m, host); !strings.Contains(out, "password=made-up-token") {
				t.Errorf("git hears %q after the remedy, want the token", out)
			}
		})
	}
}

func TestAccountHealth_ANetworkFaultGoesByItself(t *testing.T) {
	eachSite(t, func(t *testing.T, h *harness, s *siteCase) {
		h.signedIn(t, s.kind, s.host, "made-up-token", "")
		host := strings.TrimPrefix(s.origin, "https://")
		away := host
		if s.kind == kindGitHub {
			away = "api.github.com"
		}
		h.net.put(away, nil)
		NewKeeper(h.m).pass(t.Context())
		if got := viewFor(t, h.m, s.id); got.Status != forgeRetrying || got.Error == nil {
			t.Errorf("row without a network = %+v, want a note", got)
		}
		if out := gitAnswer(t, h.m, host); !strings.Contains(out, "password=made-up-token\n") {
			t.Errorf("git hears %q without a network, want the token: the account is not refused", out)
		}
		s.open(t, h.net)
		NewKeeper(h.m).pass(t.Context())
		if got := viewFor(t, h.m, s.id); got.Status != forgeConnected || got.Error != nil {
			t.Errorf("row once the site answers again = %+v, want connected with no note", got)
		}
	})
}

// A GitLab project can sit in a subgroup, so its path has more than two segments; the list keeps the whole namespace as
// the owner.
func TestGitLabRepos_ANestedProjectIsListed(t *testing.T) {
	h := newHarness(t)
	f := h.net.gitlab(t, "gitlab.com")
	f.Add(gitlabtest.Namespace{ID: 9, Path: "group/sub", Name: "sub", Kind: forgeapi.OwnerOrg})
	f.AddProject(&gitlabtest.Project{ID: 42, Path: "group/sub/project", Name: "project", DefaultBranch: "main", Visibility: "private", AccessLevel: 40, MergeMethod: "merge", SquashOption: "default_off", CreatedAt: fillBase, LastActivityAt: fillBase})
	id := h.signedIn(t, kindGitLab, "", "glpat-made-up", "")

	var got RepoList
	decodeJSON(t, h.do(t, http.MethodGet, rowPath(id, "/repos"), ""), &got)
	if len(got.Repos) != 1 {
		t.Fatalf("GET repos = %+v, want one row", got.Repos)
	}
	row := got.Repos[0]
	if row.RepoID != "v1.67726f75702f7375622f70726f6a656374" || row.Owner != "group/sub" || row.Name != "project" ||
		row.FullName != "group/sub/project" || !row.Private || row.CloneURL != "https://gitlab.com/group/sub/project.git" {
		t.Errorf("GET repos row = %+v, want the nested project", row)
	}
}

// A site with a certificate of its own authority: the account signs in, is checked, and its token is renewed there, each
// under what was given for the address.
func TestSite_WithItsOwnAuthority(t *testing.T) {
	h := newHarness(t)
	h.m.wire(testLogger(), forgeapi.WithRetries(0), forgeapi.WithLogger(testLogger()))
	o := &oauth{renew: renewedPair}
	var site http.RoundTripper
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.URL.Host, r.URL.Scheme, r.RequestURI = r.Host, "https", ""
		resp, err := site.RoundTrip(r)
		if err != nil {
			t.Errorf("the stand-in site: %v", err)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		maps.Copy(w.Header(), resp.Header)
		w.WriteHeader(resp.StatusCode)
		copyBody(w, resp)
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "https://")
	h.net.ghes(t, host)
	site = besides{o: o, rest: h.net, prefix: "/login/"}
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))

	if rec := h.login(t, kindGitHub, host, "ghp_made-up", `,"private_addresses":true`); rec.Code < 400 {
		t.Errorf("a sign-in without the authority = %d %s, want it refused", rec.Code, rec.Body)
	}
	id := h.signedIn(t, kindGitHub, host, "ghp_made-up", `,"private_addresses":true,"ca_pem":`+asJSON(t, ca))
	NewKeeper(h.m).pass(t.Context())
	if got := viewFor(t, h.m, id); got.Status != forgeConnected {
		t.Errorf("row after a check = %+v (%+v), want connected", got, got.Error)
	}

	s := spec{record: storedRow(t, h.m, id).record}
	saveRow(t, h.m, s, rotatingCredential(time.Minute))
	h.restart(t)
	NewKeeper(h.m).pass(t.Context())
	if got := viewFor(t, h.m, id); got.Status != forgeConnected || storedCredential(t, h.m, id).Token.Reveal() != "ghu_made-up-2" {
		t.Errorf("row after a renewal = %+v (%+v), want connected with the new token", got, got.Error)
	}
}

// What the library refuses of one account's settings is that account's fault alone.
func TestLoad_OneAccountsSettingsAreRefused(t *testing.T) {
	h := newHarness(t)
	h.net.github(t)
	h.net.gitea(t, "git.test", forgeapi.ProductGitea)
	h.signedIn(t, kindGitHub, "", "ghp_made-up", "")
	bad := h.signedIn(t, kindGitea, "git.test", "made-up", "")
	row := storedRow(t, h.m, bad)
	row.record.Proxy = "ftp://proxy.test"
	if err := h.m.table.put(t.Context(), &row.record, row.binding); err != nil {
		t.Fatal(err)
	}
	h.restart(t)
	NewKeeper(h.m).pass(t.Context())
	if got := viewFor(t, h.m, ghID); got.Status != forgeConnected {
		t.Errorf("the other row = %+v, want connected", got)
	}
	if got := viewFor(t, h.m, bad); got.Status == forgeConnected || got.Error == nil || !strings.Contains(got.Error.Message, "proxy") {
		t.Errorf("the row = %+v (%+v), want it to name the proxy", got, got.Error)
	}
	if out := gitAnswer(t, h.m, "github.com"); !strings.Contains(out, "password=ghp_made-up\n") {
		t.Errorf("git hears %q for the other account, want its token", out)
	}
	if out := gitAnswer(t, h.m, "git.test"); strings.Contains(out, "password") {
		t.Errorf("git hears %q for the refused one", out)
	}
}
