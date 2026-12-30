package forges

// Every cached answer is keyed by the sign-in it was read through, and a sign-in or a sign-out drops the connection's
// entries in every family at once, so no surface serves the previous account's data.

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

// namedSite answers every read with rows named after it, so a reply says which account read it.
type namedSite struct {
	fakeSite
	name string
}

func newNamedSite(kind Kind, name string) *namedSite {
	return &namedSite{prs: []forgeapi.PullRequest{prIn(kind.family(), "o/r", 1, forgeapi.CheckPending)}, name: name}
}

func (c *namedSite) ListRepos(context.Context, ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Repository], error) {
	return forgeapi.Page[forgeapi.Repository]{Items: []forgeapi.Repository{{Ref: forgeapi.RepoRef{DisplayPath: c.name + "/app"}}}}, nil
}

func (c *namedSite) RepoAffordances(context.Context, forgeapi.RepoRef) (forgeapi.RepoAffordances, error) {
	return forgeapi.RepoAffordances{DefaultBranch: c.name}, nil
}

func heldFor[T any](c *listCache[T], id string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for k, e := range c.entries {
		if k.conn == id && !e.at.IsZero() {
			n++
		}
	}
	return n
}

// heldFamilies is how many entries each of the four cache families holds for id.
func heldFamilies(c *listCaches, id string) [4]int {
	return [4]int{heldFor(c.repos, id), heldFor(c.prs, id), heldFor(c.affordances, id), heldFor(c.caps, id)}
}

func TestCaches_SignInAndSignOutDropEveryCacheFamilyAndInventory(t *testing.T) {
	t.Run("the inventory dropped on notify", func(t *testing.T) { cachesDropped(t, true) })
	t.Run("a held entry of the old account", func(t *testing.T) { cachesDropped(t, false) })
}

func cachesDropped(t *testing.T, dropOnNotify bool) {
	h := newHarness(t)
	h.net.github(t)
	h.net.gitlab(t, "gitlab.com")
	x, y := githubRecord(), gitlabRecord()
	name := "a"
	h.m.openSite = func(_ context.Context, conn forgeapi.Connection, _ ...forgeapi.Option) (site, error) {
		return newNamedSite(map[forgeapi.Family]Kind{forgeapi.FamilyGitHub: KindGitHub, forgeapi.FamilyGitLab: KindGitLab}[conn.Family], name), nil
	}
	h.signedIn(t, KindGitHub, "", "ghp_made-up-a", "")
	h.signedIn(t, KindGitLab, "", "glpat-made-up", "")
	p := NewPRStatusPoller(NewManagerPRSource(h.m, fixedOrigins()), &fakeNotifier{}, (&fakeGate{present: true}).Open)
	if dropOnNotify {
		h.m.notify = func(_ context.Context, c Change) {
			if c.AccountChanged {
				p.DropInventory(c.ID)
			}
		}
	}
	mux := inventoryRoutes(h.m, p)
	fill := func() {
		t.Helper()
		for _, id := range []string{x.ID, y.ID} {
			for _, path := range []string{"/repos", "/repos/v1.6f2f72/prs", "/repos/v1.6f2f72/affordances", "/capabilities"} {
				if rec := getRoute(t, mux, "/api/forges/"+id+path); rec.Code != http.StatusOK {
					t.Fatalf("Setup: GET %s%s = %d %s", id, path, rec.Code, rec.Body)
				}
			}
		}
		p.sweep(t.Context())
		for _, id := range []string{x.ID, y.ID} {
			if got := heldFamilies(h.m.lists, id); slices.Contains(got[:], 0) {
				t.Fatalf("Setup: %s holds %v entries per family, want one in each", id, got)
			}
		}
		entryFor(t, p, x.ID)
	}
	inventoryOfX := func() (state string, held bool) {
		for _, e := range readInventory(t, mux) {
			if e.ForgeID == x.ID {
				return e.State, true
			}
		}
		return "", false
	}

	fill()
	account := viewFor(t, h.m, x.ID).Account
	stale, err := h.m.reader(x.ID)
	if err != nil {
		t.Fatal(err)
	}
	name = "b"
	h.signedIn(t, KindGitHub, "", "ghp_made-up-b", "")
	// A reader holding A's handle across the sign-in completes one read through A's client after the drop; B never reads it.
	if _, err := h.m.repoPage(t.Context(), &stale, &listRequest{}, false); err != nil {
		t.Fatal(err)
	}
	if got := heldFamilies(h.m.lists, x.ID); got != [4]int{1, 0, 0, 0} {
		t.Errorf("after a sign-in to %s and one stale read it holds %v entries per family, want only the stale page", x.ID, got)
	}
	if got := heldFamilies(h.m.lists, y.ID); got != [4]int{1, 1, 1, 1} {
		t.Errorf("after a sign-in to %s, %s holds %v entries per family, want all four kept", x.ID, y.ID, got)
	}
	if dropOnNotify {
		p.inv.mu.Lock()
		_, held := p.inv.entries[x.ID]
		p.inv.mu.Unlock()
		if held {
			t.Errorf("the inventory still holds %s's entry after the sign-in", x.ID)
		}
	}
	if state, _ := inventoryOfX(); state != inventoryLoading {
		t.Errorf("the inventory answers %s as %q after the sign-in, want loading", x.ID, state)
	}
	b := viewFor(t, h.m, x.ID).Account
	if b == account {
		t.Fatalf("the sign-in kept account %q", b)
	}
	var list RepoList
	decodeJSON(t, getRoute(t, mux, "/api/forges/"+x.ID+"/repos"), &list)
	var aff RepoAffordances
	decodeJSON(t, getRoute(t, mux, "/api/forges/"+x.ID+"/repos/v1.6f2f72/affordances"), &aff)
	var caps Capabilities
	decodeJSON(t, getRoute(t, mux, "/api/forges/"+x.ID+"/capabilities"), &caps)
	if list.Account != b || len(list.Repos) != 1 || list.Repos[0].FullName != "b/app" || aff.Account != b ||
		aff.DefaultBranch != "b" || caps.Account != b {
		t.Errorf("B's replies = %+v, %+v, %+v; want B's rows tagged %q", list, aff, caps, b)
	}

	fill()
	if rec := sendRoute(t, mux, http.MethodDelete, rowPath(x.ID, ""), ""); rec.Code != http.StatusOK {
		t.Fatalf("DELETE = %d %s", rec.Code, rec.Body)
	}
	if got := heldFamilies(h.m.lists, x.ID); got != [4]int{} {
		t.Errorf("after a sign-out of %s it holds %v entries per family, want none", x.ID, got)
	}
	if got := heldFamilies(h.m.lists, y.ID); got != [4]int{1, 1, 1, 1} {
		t.Errorf("after a sign-out of %s, %s holds %v entries per family, want all four kept", x.ID, y.ID, got)
	}
	if _, held := inventoryOfX(); held {
		t.Errorf("the inventory lists %s after its sign-out", x.ID)
	}
}

func TestListCache_DropRemovesOneConnectionsEntries(t *testing.T) {
	c := newListCaches()
	fill := func(id string) {
		t.Helper()
		ctx := t.Context()
		if _, err := c.repos.get(ctx, listKey(id, testSignIn, "", "repos", ""), false,
			func(context.Context) (RepoList, error) { return RepoList{}, nil }); err != nil {
			t.Fatal(err)
		}
		if _, err := c.prs.get(ctx, listKey(id, testSignIn, "v1.61", "prs", "open"), false,
			func(context.Context) (PRList, error) { return PRList{}, nil }); err != nil {
			t.Fatal(err)
		}
		if _, err := c.affordances.get(ctx, cacheKey{conn: id, account: testSignIn, scope: repoScope(id, "v1.61"), page: "affordances"},
			false, func(context.Context) (RepoAffordances, error) { return RepoAffordances{}, nil }); err != nil {
			t.Fatal(err)
		}
		if _, err := c.caps.get(ctx, cacheKey{conn: id, account: testSignIn, scope: id, page: "capabilities"}, false,
			func(context.Context) (Capabilities, error) { return Capabilities{}, nil }); err != nil {
			t.Fatal(err)
		}
	}
	fill("x")
	fill("y")

	c.drop("x")

	if got := heldFamilies(c, "x"); got != [4]int{} {
		t.Errorf("x holds %v entries per family after drop(x), want none", got)
	}
	if got := heldFamilies(c, "y"); got != [4]int{1, 1, 1, 1} {
		t.Errorf("y holds %v entries per family after drop(x), want all four", got)
	}
}

func TestListCache_AFillInFlightAcrossADropStoresNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newTestCache(time.Hour)
		held := newHeldFill()
		got := getAsync(t, c, testKey("k"), held.fill)
		synctest.Wait()

		// A sign-in landing here is the real case: the fill already read the forge as the previous account, so its
		// answer reaches the caller who asked and goes no further.
		c.drop(testForge)
		close(held.release)
		<-got

		if _, ok := c.entries[testKey("k")]; ok {
			t.Error("an entry a fill begun before the drop stored, want none")
		}
	})

	t.Run("two accounts' cold fills of one key", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c := newListCache[[]string](time.Hour, newFillPool(maxListFills))
			a, b := listKey(testForge, "sign-in-a", "", "repos", ""), listKey(testForge, "sign-in-b", "", "repos", "")
			release := make(chan struct{})
			fill := func(who string) func(context.Context) ([]string, error) {
				return func(context.Context) ([]string, error) {
					<-release
					return []string{who}, nil
				}
			}
			gotA := getAsync(t, c, a, fill("a"))
			gotB := getAsync(t, c, b, fill("b"))
			synctest.Wait()
			close(release)
			if va, vb := <-gotA, <-gotB; len(va) != 1 || va[0] != "a" || len(vb) != 1 || vb[0] != "b" {
				t.Errorf("the two accounts' fills answered %v and %v, want each its own", va, vb)
			}
		})
	})
}
