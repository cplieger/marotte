package forges

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
)

// TestManagerList_SortsByKindThenHost pins List's ordering contract:
// Kind first, Host as tiebreaker. Two GitHub hosts exercise the
// same-kind tiebreaker; a GitLab host that sorts before both proves the
// primary key is Kind.
func TestManagerList_SortsByKindThenHost(t *testing.T) {
	isolateGit(t)
	stubPath(t)
	cfg := t.TempDir()
	seedConnections(t, cfg, "alice",
		specFor(KindGitHub, "ccc.example"), specFor(KindGitHub, "bbb.example"), specFor(KindGitLab, "aaa.example"))
	m, _ := loadedManager(t, cfg, forgeapi.WithWireTransport(deadWire{}), forgeapi.WithRetries(0))

	list := m.List()

	got := make([]string, len(list))
	for i, f := range list {
		got[i] = string(f.Kind) + "|" + f.Host
	}
	want := []string{
		"github|bbb.example", // Kind primary: all github before gitlab...
		"github|ccc.example", // ...Host secondary: bbb before ccc
		"gitlab|aaa.example", // gitlab last despite its host sorting first
	}
	if len(got) != len(want) {
		t.Fatalf("List() returned %d forges, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("List()[%d] = %q, want %q (full order: %v)", i, got[i], want[i], got)
		}
	}
}

// A store that cannot be opened lists no row; the forges list names why.
func TestManagerList_AnUnopenableStoreListsNoRowAndSaysWhy(t *testing.T) {
	stubPath(t)
	cfg := t.TempDir()
	seedConnections(t, cfg, "bob", githubRecord())
	store := filepath.Join(cfg, credentialStoreDir)
	if err := os.Chmod(store, 0o750); err != nil {
		t.Fatal(err)
	}
	m, _ := loadedManager(t, cfg)

	if list := m.List(); len(list) != 0 {
		t.Fatalf("List() = %+v, want no row over an unopenable store", list)
	}
	var body struct {
		StoreError string            `json:"store_error"`
		Forges     []ConfiguredForge `json:"forges"`
	}
	rec := getRoute(t, repoRoutes(m), "/api/forges")
	if err := json.Unmarshal(rec.Body.Bytes(), &body); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("GET /api/forges = %d %s (%v), want 200", rec.Code, rec.Body, err)
	}
	if len(body.Forges) != 0 || !strings.Contains(body.StoreError, store) || !strings.Contains(body.StoreError, "0700") {
		t.Errorf("GET /api/forges = %s, want no row and a store_error naming the store directory and its required mode", rec.Body)
	}
}

// A token sign-in to each family is durable: a restart over the same directory
// loads it connected as the same account, and the poller reads it.
func TestPATSignIn_SurvivesARestartAndIsVisibleToThePoller(t *testing.T) {
	forgejo := func(t *testing.T) []forgeapi.Option {
		f := giteatest.New(t, forgeapi.ProductForgejo)
		f.SetUser(&giteatest.User{ID: 1, Login: "alice"})
		return []forgeapi.Option{toFake(t, f)}
	}
	for _, tc := range []struct {
		forge        func(t *testing.T) []forgeapi.Option
		kind         Kind
		host, origin string
		family       forgeapi.Family
	}{
		{func(t *testing.T) []forgeapi.Option { return reach(aliceGitHub(t)) }, KindGitHub, "", "https://github.com", forgeapi.FamilyGitHub},
		{func(t *testing.T) []forgeapi.Option {
			_, opt := testGitLab(t, "alice")
			return []forgeapi.Option{opt}
		}, KindGitLab, "", "https://gitlab.com", forgeapi.FamilyGitLab},
		{func(t *testing.T) []forgeapi.Option {
			_, opt := giteaFake(t)
			return []forgeapi.Option{opt}
		}, KindGitea, "gitea.example", "https://gitea.example", forgeapi.FamilyGitea},
		{forgejo, KindCodeberg, "", "https://codeberg.org", forgeapi.FamilyGitea},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			opts := tc.forge(t)
			h := newConnectHarness(t, opts...)
			id := h.signedIn(t, tc.kind, tc.host, "pat-secret", "")
			cred, _ := h.stored(t, id)
			if cred.Family != tc.family || cred.Kind != forgeapi.CredKindStatic || cred.Account != "alice" || cred.WebBaseURL != tc.origin {
				t.Errorf("stored credential = family %v, kind %v, account %q, web base %q; want a static token for alice on %s",
					cred.Family, cred.Kind, cred.Account, cred.WebBaseURL, tc.origin)
			}
			if got := helperValuesFor(t, tc.origin); len(got) != 2 || got[1] != h.helperValue(t) {
				t.Errorf("credential.%s.helper = %q, want the reset then Marotte's value", tc.origin, got)
			}
			account := viewFor(t, h.m, id).Account

			again := restarted(t, h.m)
			got := viewFor(t, again, id)
			if got.Status != forgeConnected || got.Username != "alice" || got.Account != account {
				t.Errorf("row after a restart = %+v, want connected as alice under the same account", got)
			}
			src := NewManagerPRSource(again, fixedOrigins(RepoOrigin{Dir: "app", WebBase: tc.origin, Slug: "alice/app"}))
			reads := src.Read(t.Context(), false, firstPage)
			if len(reads) != 1 || reads[0].Conn.ID != id || len(reads[0].Pages) != 1 || reads[0].Pages[0].Err != nil {
				t.Errorf("Read() after a restart = %+v, want one authored page of %s with no error", reads, id)
			}
		})
	}
}
