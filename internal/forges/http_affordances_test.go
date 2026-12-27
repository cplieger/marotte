package forges

// Tests for the repository affordances route: what one repository allows, read
// through the cache under the repository's canonical id, so a mutation of that
// repository evicts it with the repository's lists.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

func decodeAffordances(t *testing.T, rec *httptest.ResponseRecorder) RepoAffordances {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET affordances = %d %s, want 200", rec.Code, rec.Body)
	}
	var got RepoAffordances
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("affordances body %q: %v", rec.Body, err)
	}
	return got
}

var affordancesPath = githubRepoPath("v1.6f2f72", "affordances")

// affordedForge is a github.com fake holding o/r with merge commits and
// squashes allowed, issues on and no push, and the routes over it.
func affordedForge(t *testing.T) (*githubtest.Fake, *http.ServeMux) {
	t.Helper()
	f := testGitHub(t)
	f.AddRepo(&githubtest.Repo{
		ID: 100, Name: "r", DefaultBranch: "main", HasIssues: true, MergeCommit: true, SquashMerge: true, UpdatedAt: time.Now(),
		Owner: forgeapi.Owner{ForgeID: 9, Login: "o", Kind: forgeapi.OwnerOrg},
	})
	return f, repoRoutes(recordManager(t, f))
}

func TestAffordancesRoute_CarriesStrategiesAndCanPush(t *testing.T) {
	_, mux := affordedForge(t)

	got := decodeAffordances(t, getRoute(t, mux, affordancesPath))
	if got.Account == "" || !slices.Equal(got.MergeStrategies, []string{"merge", "squash"}) || got.DefaultBranch != "main" ||
		got.HasIssues.Support != "yes" || got.CanPush.Support != "no" {
		t.Errorf("GET affordances = %+v, want the account, [merge squash] on main, issues yes and push no", got)
	}
	if got.CanPush.Source == "" || got.CanPush.Source == "unknown" {
		t.Errorf("can_push = %+v, want the evidence its verdict came from", got.CanPush)
	}
}

func TestAffordancesRoute_SecondReadIsCachedAndARefreshReadsTheForge(t *testing.T) {
	f, mux := affordedForge(t)
	for i, path := range []string{affordancesPath, affordancesPath, affordancesPath + "?refresh=1", affordancesPath} {
		decodeAffordances(t, getRoute(t, mux, path))
		if want := []int{1, 1, 2, 2}[i]; f.Sent("GET /repos/o/r") != want {
			t.Errorf("after read %d (%s) the forge saw %d repository reads, want %d", i+1, path, f.Sent("GET /repos/o/r"), want)
		}
	}
}

func TestAffordancesRoute_MutationEvictsIt(t *testing.T) {
	for _, m := range everyMutation {
		if !m.moves {
			continue
		}
		t.Run(m.op, func(t *testing.T) {
			f, mux, _, _ := mutationForge(t)
			f.AddRepo(&githubtest.Repo{
				ID: 101, Name: "s", DefaultBranch: "main", UpdatedAt: time.Now(),
				Owner: forgeapi.Owner{ForgeID: 9, Login: "o", Kind: forgeapi.OwnerOrg},
			})
			other := githubRepoPath("v1.6f2f73", "affordances")
			for _, path := range []string{affordancesPath, other} {
				decodeAffordances(t, getRoute(t, mux, path))
			}
			if rec := sendRoute(t, mux, http.MethodPost, githubRepoPath("v1.6f2f72", m.tail), m.body); rec.Code != http.StatusOK {
				t.Fatalf("POST %s = %d %s, want 200", m.tail, rec.Code, rec.Body)
			}
			for _, path := range []string{affordancesPath, other} {
				decodeAffordances(t, getRoute(t, mux, path))
			}
			if got := f.Sent("GET /repos/o/r"); got != 2 {
				t.Errorf("the mutated repository was read %d times across %s, want 2: the mutation evicts its affordances", got, m.op)
			}
			if got := f.Sent("GET /repos/o/s"); got != 1 {
				t.Errorf("another repository was read %d times across %s, want 1: a mutation evicts its own repository only", got, m.op)
			}
		})
	}
}

// One repository has one identifier: an id that is not the canonical encoding
// of its selector is refused before the library or the cache.
func TestAffordancesRoute_NonCanonicalIDIsRefused(t *testing.T) {
	f, mux := affordedForge(t)
	decodeAffordances(t, getRoute(t, mux, affordancesPath))
	for name, seg := range map[string]string{"upper-case hex": "v1.6F2F72", "a mixed-case selector": "v1.4f2f52"} {
		rec := getRoute(t, mux, githubRepoPath(seg, "affordances"))
		if rec.Code != http.StatusBadRequest || decodeBody(t, rec)["code"] != forgeapi.CodeRepoRefInvalid {
			t.Errorf("%s: GET = %d %s, want 400 %s", name, rec.Code, rec.Body, forgeapi.CodeRepoRefInvalid)
		}
	}
	if n := sentTo(f, "GET /repos/"); n != 1 {
		t.Errorf("the forge saw %d repository reads for one repository, want 1", n)
	}
}

// refusedOnce answers the first request to path with a 404 and sends every
// other on to next.
type refusedOnce struct {
	next    http.RoundTripper
	path    string
	refused atomic.Bool
}

func (w *refusedOnce) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == w.path && w.refused.CompareAndSwap(false, true) {
		return &http.Response{
			StatusCode: http.StatusNotFound, Header: http.Header{"Content-Type": {"application/json"}}, Request: r,
			ProtoMajor: 1, ProtoMinor: 1, Body: io.NopCloser(strings.NewReader(`{"message":"Not Found"}`)),
		}, nil
	}
	return w.next.RoundTrip(r)
}

func TestAffordancesRoute_AFailedReadIsNotCached(t *testing.T) {
	f := testGitHub(t)
	routeRepo(f)
	wire := &refusedOnce{next: githubWire(t, f), path: "/repos/o/r"}
	mux := repoRoutes(sourceManager(t, onGitHub(append(reach(f), forgeapi.WithWireTransport(wire))), githubRecord()))

	if rec := getRoute(t, mux, affordancesPath); rec.Code != http.StatusNotFound || decodeBody(t, rec)["kind"] != "not_found" {
		t.Fatalf("GET affordances = %d %s, want the library's refusal as 404 kind not_found", rec.Code, rec.Body)
	}
	if got := decodeAffordances(t, getRoute(t, mux, affordancesPath)); got.DefaultBranch != "main" {
		t.Errorf("GET affordances after a refusal = %+v, want o/r's: a refusal is not cached", got)
	}
}

func TestAffordancesRoute_OnlyGETReads(t *testing.T) {
	f, mux := affordedForge(t)
	sent := len(f.Requests())
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		rec := sendRoute(t, mux, method, affordancesPath, "")
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodGet {
			t.Errorf("%s affordances = %d Allow %q, want 405 Allow GET", method, rec.Code, rec.Header().Get("Allow"))
		}
	}
	if n := len(f.Requests()) - sent; n != 0 {
		t.Errorf("a refused method sent %d requests, want none", n)
	}
}
