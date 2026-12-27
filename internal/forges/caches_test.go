package forges

// Every cached answer is keyed by the account it was read through, and a
// sign-in or a sign-out drops the connection's entries in every family at once,
// so no surface serves the previous account's data and no read through the
// previous account's client lands after it.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// hostWire sends each request to the wire its host names, every other host to
// the github.com fake's.
type hostWire map[string]http.RoundTripper

func (w hostWire) RoundTrip(r *http.Request) (*http.Response, error) {
	if rt, ok := w[r.URL.Host]; ok {
		return rt.RoundTrip(r)
	}
	return w[""].RoundTrip(r)
}

// bothForges is the options reaching github.com fake gh and gitlab.com fake
// gl from one manager.
func bothForges(t *testing.T, gh *githubtest.Fake, gl *gitlabtest.Fake) []forgeapi.Option {
	t.Helper()
	return append(reach(gh), forgeapi.WithWireTransport(hostWire{"": githubWire(t, gh), "gitlab.com": wireTo(t, gl)}))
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

// heldFamilies is how many of the four cache families hold an entry for id.
func heldFamilies(m *Manager, id string) [4]int {
	return [4]int{heldFor(m.lists.repos, id), heldFor(m.lists.prs, id), heldFor(m.lists.affordances, id), heldFor(m.lists.caps, id)}
}

func TestCaches_SignInAndSignOutDropEveryCacheFamilyAndInventory(t *testing.T) {
	for _, wired := range []bool{true, false} {
		name := "the inventory dropped on notify"
		if !wired {
			name = "a held entry of the old account"
		}
		t.Run(name, func(t *testing.T) { cachesDropped(t, wired) })
	}
}

func cachesDropped(t *testing.T, dropOnNotify bool) {
	gh := testGitHub(t)
	gh.AddRepo(&githubtest.Repo{
		ID: 100, Name: "r", DefaultBranch: "main", Push: true, UpdatedAt: time.Now(),
		Owner: forgeapi.Owner{ForgeID: 9, Login: "o", Kind: forgeapi.OwnerOrg},
	})
	gl, _ := testGitLab(t, "bob")
	gl.Add(gitlabtest.Namespace{Path: "o", Name: "o", ID: 12, Kind: forgeapi.OwnerOrg})
	gl.AddProject(&gitlabtest.Project{ID: 3, Path: "o/r", Name: "r", DefaultBranch: "main", Visibility: "private", AccessLevel: 30})
	h := newConnectHarness(t, bothForges(t, gh, gl)...)
	m := h.m
	x, y := githubRecord(), gitlabRecord()
	h.signedIn(t, KindGitHub, "", "a-github", "")
	h.signedIn(t, KindGitLab, "", "a-gitlab", "")
	src := NewManagerPRSource(m, fixedOrigins())
	p := NewPRStatusPoller(src, &fakeNotifier{}, (&fakeGate{present: true}).Open)
	if dropOnNotify {
		m.notify = func(_ context.Context, c Change) {
			if c.AccountChanged {
				p.DropInventory(c.ID)
			}
		}
	}
	mux := inventoryRoutes(m, p)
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
			if got := heldFamilies(m, id); slices.Contains(got[:], 0) {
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
	account := viewFor(t, m, x.ID).Account
	stale, err := m.reader(x.ID)
	if err != nil {
		t.Fatal(err)
	}
	gh.SetUser(&githubtest.User{ID: 8, Login: "carol", Name: "Carol"})
	h.signedIn(t, KindGitHub, "", "b-github", "")
	// A reader holding A's handle across the sign-in reads nothing more: A's
	// client reads the record B's sign-in replaced, which is no longer A's.
	_, err = m.repoPage(t.Context(), &stale, &listRequest{}, false)
	if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeReconnectRequired {
		t.Errorf("a read through A's handle after B's sign-in = %v, want reconnect_required", err)
	}
	if got := heldFamilies(m, x.ID); got != [4]int{} {
		t.Errorf("after a sign-in to %s and one stale read it holds %v entries per family, want none", x.ID, got)
	}
	if got := heldFamilies(m, y.ID); got != [4]int{1, 1, 1, 1} {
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
	if now := viewFor(t, m, x.ID).Account; now == account {
		t.Fatalf("Setup: the sign-in kept account %q", now)
	}
	// A repository B reaches only now: a reply from the cache would lack it.
	gh.AddRepo(&githubtest.Repo{
		ID: 101, Name: "app", DefaultBranch: "trunk", Push: true, UpdatedAt: time.Now(),
		Owner: forgeapi.Owner{ForgeID: 8, Login: "carol", Kind: forgeapi.OwnerUser},
	})
	var list RepoList
	decodeJSON(t, getRoute(t, mux, "/api/forges/"+x.ID+"/repos"), &list)
	var aff RepoAffordances
	decodeJSON(t, getRoute(t, mux, "/api/forges/"+x.ID+"/repos/v1.6f2f72/affordances"), &aff)
	var caps Capabilities
	decodeJSON(t, getRoute(t, mux, "/api/forges/"+x.ID+"/capabilities"), &caps)
	b := viewFor(t, m, x.ID).Account
	names := make([]string, 0, len(list.Repos))
	for i := range list.Repos {
		names = append(names, list.Repos[i].FullName)
	}
	if list.Account != b || !slices.Contains(names, "carol/app") || aff.Account != b || caps.Account != b {
		t.Errorf("B's replies = %+v, %+v, %+v; want B's rows, carol/app among them, tagged %q", list, aff, caps, b)
	}

	fill()
	if _, err := m.signOut(t.Context(), m.deadlines.from(time.Now()), x.ID, viewFor(t, m, x.ID).Account); err != nil {
		t.Fatal(err)
	}
	if got := heldFamilies(m, x.ID); got != [4]int{} {
		t.Errorf("after a sign-out of %s it holds %v entries per family, want none", x.ID, got)
	}
	if got := heldFamilies(m, y.ID); got != [4]int{1, 1, 1, 1} {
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
		if _, err := c.repos.get(ctx, listKey(id, testAccount, "", "repos", ""), false,
			func(context.Context) (RepoList, error) { return RepoList{}, nil }); err != nil {
			t.Fatal(err)
		}
		if _, err := c.prs.get(ctx, listKey(id, testAccount, "v1.61", "prs", "open"), false,
			func(context.Context) (PRList, error) { return PRList{}, nil }); err != nil {
			t.Fatal(err)
		}
		if _, err := c.affordances.get(ctx, cacheKey{conn: id, account: testAccount, scope: repoScope(id, "v1.61"), page: "affordances"},
			false, func(context.Context) (RepoAffordances, error) { return RepoAffordances{}, nil }); err != nil {
			t.Fatal(err)
		}
		if _, err := c.caps.get(ctx, cacheKey{conn: id, account: testAccount, scope: id, page: "capabilities"}, false,
			func(context.Context) (Capabilities, error) { return Capabilities{}, nil }); err != nil {
			t.Fatal(err)
		}
	}
	held := func(id string) [4]int {
		return [4]int{heldFor(c.repos, id), heldFor(c.prs, id), heldFor(c.affordances, id), heldFor(c.caps, id)}
	}
	fill("x")
	fill("y")

	c.drop("x")

	if got := held("x"); got != [4]int{} {
		t.Errorf("x holds %v entries per family after drop(x), want none", got)
	}
	if got := held("y"); got != [4]int{1, 1, 1, 1} {
		t.Errorf("y holds %v entries per family after drop(x), want all four", got)
	}
}

func TestListCache_AFillInFlightAcrossADropStoresNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newTestCache(time.Hour)
		held := newHeldFill()
		got := getAsync(t, c, testKey("k"), held.fill)
		synctest.Wait()

		// A sign-in landing here is the real case: the fill already read the forge
		// as the previous account, so its answer reaches the caller who asked and
		// goes no further.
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
