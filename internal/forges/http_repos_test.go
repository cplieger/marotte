package forges

// Tests for the repository routes: the repo_id segment, the list routes and
// the pull-request detail over the client, read through forgeapi's fake
// GitHub, whose documents and routes say what the library was asked.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// routeRepo adds o/r to f, bob pushing to it: the repository v1.6f2f72 the
// route tests read.
func routeRepo(f *githubtest.Fake) {
	f.AddRepo(&githubtest.Repo{
		ID: 100, Name: "r", DefaultBranch: "main", Push: true, HasIssues: true, UpdatedAt: time.Now(),
		Owner: forgeapi.Owner{ForgeID: 9, Login: "o", Kind: forgeapi.OwnerOrg},
	})
}

// routeForge is a github.com fake serving o/r, and the routes of a manager
// holding github.com signed in as bob over it.
func routeForge(t *testing.T) (*githubtest.Fake, *http.ServeMux) {
	t.Helper()
	f := testGitHub(t)
	routeRepo(f)
	return f, repoRoutes(recordManager(t, f))
}

// sentTo is how many requests f answered whose route starts with prefix.
func sentTo(f *githubtest.Fake, prefix string) int {
	n := 0
	for _, r := range f.Requests() {
		if strings.HasPrefix(r.Route, prefix) {
			n++
		}
	}
	return n
}

func prNumbers(t *testing.T, rec *httptest.ResponseRecorder) []int {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("PR list = %d %s, want 200", rec.Code, rec.Body)
	}
	var body struct{ PRs []PR }
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("PR list body %q: %v", rec.Body, err)
	}
	out := make([]int, 0, len(body.PRs))
	for i := range body.PRs {
		out = append(out, body.PRs[i].Number)
	}
	return out
}

func TestRepoRoute_DecodesRepoID(t *testing.T) {
	f, mux := routeForge(t)
	pullBy(f, "o/r", 4, "bob", "pending")

	rec := getRoute(t, mux, githubRepoPath("v1.6f2f72", "prs?state=open"))
	if got := prNumbers(t, rec); !slices.Equal(got, []int{4}) {
		t.Errorf("GET prs rows = %v, want [4]", got)
	}
	if docs := documents(t, f, "PRList"); len(docs) != 1 || docs[0]["owner"] != "o" || docs[0]["name"] != "r" {
		t.Errorf("the library listed %v, want o/r once", docs)
	}
	if row := decodeBody(t, rec)["prs"].([]any)[0].(map[string]any); row["repo_id"] != "v1.6f2f72" || row["repo"] != "o/r" {
		t.Errorf("the row carries repo_id %v and repo %v, want v1.6f2f72 and o/r", row["repo_id"], row["repo"])
	}
}

func TestRepoRoute_BadRepoIDIs400(t *testing.T) {
	f, mux := routeForge(t)
	sent := len(f.Requests())

	segments := map[string]string{
		"no version prefix":          "o",
		"not hex":                    "v1.zz",
		"a separator github lacks":   "v1.6f2f722f78",
		"another version prefix":     "v2.6f2f72",
		"an empty selector":          "v1.",
		"a dot-dot segment":          "v1.2e2e2f72",
		"owner and name, not an id":  "o/r",
		"percent-encoded owner/name": "o%2Fr",
		"a trailing non-hex byte":    "v1.6f2f72x",
	}
	for name, seg := range segments {
		for _, tail := range []string{"prs", "issues"} {
			rec := getRoute(t, mux, githubRepoPath(seg, tail))
			if rec.Code != http.StatusBadRequest || decodeBody(t, rec)["code"] != forgeapi.CodeRepoRefInvalid {
				t.Errorf("%s: GET %s = %d %s, want 400 %s", name, githubRepoPath(seg, tail), rec.Code, rec.Body, forgeapi.CodeRepoRefInvalid)
			}
		}
	}
	if n := len(f.Requests()) - sent; n != 0 {
		t.Errorf("the forge saw %d requests for refused ids, want none", n)
	}
}

func TestRepoRoute_NestedGitLabProjectIsReachable(t *testing.T) {
	gl, toGitLab := testGitLab(t, "bob")
	gl.Add(gitlabtest.Namespace{Path: "forgeapi-live", Name: "forgeapi-live", ID: 20, Kind: forgeapi.OwnerOrg})
	gl.Add(gitlabtest.Namespace{Path: "forgeapi-live/nested", Name: "nested", ID: 21, Kind: forgeapi.OwnerOrg})
	gl.AddProject(&gitlabtest.Project{
		ID: 7, Path: "forgeapi-live/nested/sandbox", Name: "sandbox", DefaultBranch: "main", Visibility: "private",
		AccessLevel: 30, IssuesEnabled: true,
	})
	m := sourceManager(t, map[string][]forgeapi.Option{"https://gitlab.com": {toGitLab}}, gitlabRecord())
	mux := repoRoutes(m)
	const nested = "v1.666f7267656170692d6c6976652f6e65737465642f73616e64626f78"

	for _, tail := range []string{"prs?state=open", "issues?state=open"} {
		if got := getRoute(t, mux, "/api/forges/gitlab%3Agitlab.com/repos/"+nested+"/"+tail); got.Code != http.StatusOK {
			t.Errorf("GET %s = %d %s, want 200", tail, got.Code, got.Body)
		}
	}
	reached := 0
	for _, r := range gl.Requests() {
		if strings.Contains(r.Route+r.Body, "forgeapi-live/nested/sandbox") || strings.Contains(r.Route, "forgeapi-live%2Fnested%2Fsandbox") ||
			strings.Contains(r.Route, "/projects/7/") {
			reached++
		}
	}
	if reached < 2 {
		t.Errorf("the forge saw %d requests naming the nested project, want the list and the issue read (%+v)", reached, gl.Requests())
	}
}

// One repository has one identifier: an id that is not the canonical encoding
// of its selector is refused before the library or the cache.
func TestRepoRoute_NonCanonicalIDIsRefused(t *testing.T) {
	f, mux := routeForge(t)
	pullBy(f, "o/r", 4, "bob", "pending")

	if rec := getRoute(t, mux, githubRepoPath("v1.6f2f72", "prs")); rec.Code != http.StatusOK {
		t.Fatalf("Setup: GET the canonical id = %d %s", rec.Code, rec.Body)
	}
	for name, seg := range map[string]string{"upper-case hex": "v1.6F2F72", "a mixed-case selector": "v1.4f2f52"} {
		rec := getRoute(t, mux, githubRepoPath(seg, "prs"))
		if rec.Code != http.StatusBadRequest || decodeBody(t, rec)["code"] != forgeapi.CodeRepoRefInvalid {
			t.Errorf("%s: GET = %d %s, want 400 %s", name, rec.Code, rec.Body, forgeapi.CodeRepoRefInvalid)
		}
	}
	if docs := documents(t, f, "PRList"); len(docs) != 1 {
		t.Errorf("the library listed %d times for one repository, want 1 (%v)", len(docs), docs)
	}
}

// Every list envelope carries the page's next cursor, its partial reason and
// the successor of a moved repository, and a complete page carries none.
func TestListEnvelopes_CarryNextPartialSuccessor(t *testing.T) {
	partial := &forgeapi.Partial{Reason: forgeapi.PartialPaginationCap, Fetched: 1, OmittedAtLeast: 1}
	moved := &forgeapi.Move{ForgeID: 9, To: &forgeapi.Repository{
		Ref: forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "o/renamed", DisplayPath: "o/renamed"},
	}}
	wantPartial := map[string]any{"reason": "pagination_cap", "fetched": float64(1), "omitted_at_least": float64(1)}
	wantSuccessor := map[string]any{"repo_id": "v1.6f2f72656e616d6564", "display_path": "o/renamed"}
	lists := map[string][2]any{
		"prs": {
			prListWire(&forgeapi.Page[forgeapi.PullRequest]{Items: []forgeapi.PullRequest{{}}, Next: "c2", Partial: partial, Moved: moved}),
			prListWire(&forgeapi.Page[forgeapi.PullRequest]{}),
		},
		"issues": {
			issueListWire(&forgeapi.Page[forgeapi.Issue]{Items: []forgeapi.Issue{{}}, Next: "c2", Partial: partial, Moved: moved}),
			issueListWire(&forgeapi.Page[forgeapi.Issue]{}),
		},
		"releases": {
			releaseListWire(&forgeapi.Page[forgeapi.Release]{Items: []forgeapi.Release{{}}, Next: "c2", Partial: partial, Moved: moved}),
			releaseListWire(&forgeapi.Page[forgeapi.Release]{}),
		},
		"labels": {
			labelListWire(&forgeapi.Page[forgeapi.Label]{Items: []forgeapi.Label{{}}, Next: "c2", Partial: partial, Moved: moved}),
			labelListWire(&forgeapi.Page[forgeapi.Label]{}),
		},
	}
	for name, pages := range lists {
		first, last := marshalObject(t, pages[0]), marshalObject(t, pages[1])
		if first["next"] != "c2" || !reflect.DeepEqual(first["partial"], wantPartial) || !reflect.DeepEqual(first["successor"], wantSuccessor) {
			t.Errorf("%s envelope = %v, want next c2, partial %v and successor %v", name, first, wantPartial, wantSuccessor)
		}
		for _, key := range []string{"next", "partial", "successor"} {
			if _, ok := last[key]; ok {
				t.Errorf("a complete %s page carries %q: %v", name, key, last)
			}
		}
		if rows, ok := last[name].([]any); !ok || len(rows) != 0 {
			t.Errorf("an empty %s page encodes %v, want []", name, last[name])
		}
	}

	repos := marshalObject(t, repoListWire(&forgeapi.Page[forgeapi.Repository]{
		Items: []forgeapi.Repository{{}}, Next: "r2", Partial: &forgeapi.Partial{Reason: forgeapi.PartialBudget, Fetched: 1},
	}))
	wantRepoPartial := map[string]any{"reason": "budget", "fetched": float64(1), "omitted_at_least": float64(0)}
	if repos["next"] != "r2" || !reflect.DeepEqual(repos["partial"], wantRepoPartial) {
		t.Errorf("repository list envelope = %v, want next r2 and partial %v", repos, wantRepoPartial)
	}
	if _, ok := repos["successor"]; ok {
		t.Errorf("the repository list carries a successor: %v", repos)
	}
}

// A page's next cursor reaches the client and the library's next request.
func TestListRoute_TheNextCursorContinuesTheWalk(t *testing.T) {
	f, mux := routeForge(t)
	for n := 1; n <= 31; n++ {
		pullBy(f, "o/r", n, "bob", "pending")
	}
	first := decodeBody(t, getRoute(t, mux, githubRepoPath("v1.6f2f72", "prs")))
	next, _ := first["next"].(string)
	if rows, _ := first["prs"].([]any); next == "" || len(rows) != 30 {
		t.Fatalf("first page = %d rows, next %q; want 30 and a cursor", len(rows), next)
	}
	last := decodeBody(t, getRoute(t, mux, githubRepoPath("v1.6f2f72", "prs?after="+next)))
	if rows, _ := last["prs"].([]any); len(rows) != 1 || last["next"] != nil {
		t.Errorf("the page after %q = %v, want the 31st row and no cursor", next, last)
	}
	if docs := documents(t, f, "PRList"); len(docs) != 2 || docs[0]["after"] != nil || docs[1]["after"] == nil {
		t.Errorf("the library listed %v, want a first page then one from its cursor", docs)
	}
}

func TestListRoute_StateMapsAndAnUnknownStateIs400(t *testing.T) {
	cases := map[string]any{
		"":       []any{"OPEN"},
		"open":   []any{"OPEN"},
		"closed": []any{"CLOSED"},
		"merged": []any{"MERGED"},
		"all":    nil,
	}
	for query, want := range cases {
		t.Run("state="+query, func(t *testing.T) {
			f, mux := routeForge(t)
			if rec := getRoute(t, mux, githubRepoPath("v1.6f2f72", "prs?state="+query)); rec.Code != http.StatusOK {
				t.Fatalf("GET = %d %s, want 200", rec.Code, rec.Body)
			}
			if docs := documents(t, f, "PRList"); len(docs) != 1 || !reflect.DeepEqual(docs[0]["states"], want) {
				t.Errorf("the library listed states %v, want %v", docs, want)
			}
		})
	}

	// A state on a list that has none is the library's own refusal of the
	// request's shape.
	for name, tc := range map[string]struct{ path, code string }{
		"an unknown state":                 {githubRepoPath("v1.6f2f72", "prs?state=draft"), forgeapi.CodeListStateInvalid},
		"merged, which no issue can be":    {githubRepoPath("v1.6f2f72", "issues?state=merged"), forgeapi.CodeListStateInvalid},
		"an unknown issue state":           {githubRepoPath("v1.6f2f72", "issues?state=draft"), forgeapi.CodeListStateInvalid},
		"a state on the repository list":   {"/api/forges/github%3Agithub.com/repos?state=open", forgeapi.CodeRequestInvalid},
		"a state on the stateless release": {githubRepoPath("v1.6f2f72", "releases?state=open"), forgeapi.CodeRequestInvalid},
		"a state on the stateless label":   {githubRepoPath("v1.6f2f72", "labels?state=open"), forgeapi.CodeRequestInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			f, mux := routeForge(t)
			sent := len(f.Requests())
			rec := getRoute(t, mux, tc.path)
			if rec.Code != http.StatusBadRequest || decodeBody(t, rec)["code"] != tc.code {
				t.Errorf("GET %s = %d %s, want 400 %s", tc.path, rec.Code, rec.Body, tc.code)
			}
			if n := len(f.Requests()) - sent; n != 0 {
				t.Errorf("the forge saw %d requests for a refused list, want none", n)
			}
		})
	}
}

func TestIssueList_StateMaps(t *testing.T) {
	cases := map[string]string{"": "open", "open": "open", "closed": "closed", "all": "all"}
	for query, want := range cases {
		t.Run("state="+query, func(t *testing.T) {
			f, mux := routeForge(t)
			if rec := getRoute(t, mux, githubRepoPath("v1.6f2f72", "issues?state="+query)); rec.Code != http.StatusOK {
				t.Fatalf("GET issues?state=%s = %d %s, want 200", query, rec.Code, rec.Body)
			}
			var got []string
			for _, r := range f.Requests() {
				if r.Route == "GET /repos/o/r/issues" {
					got = append(got, r.Query)
				}
			}
			if len(got) != 1 || !strings.Contains(got[0], "state="+want) {
				t.Errorf("GET issues?state=%s: the library listed %q, want state=%s", query, got, want)
			}
		})
	}
}

func TestListAndDetailRoutes_ReadNoReviews(t *testing.T) {
	f, mux := routeForge(t)
	detailPull(f, seedHead)
	for _, tail := range []string{"prs", "prs/15"} {
		if rec := getRoute(t, mux, githubRepoPath("v1.6f2f72", tail)); rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d %s, want 200", tail, rec.Code, rec.Body)
		}
	}
	for _, op := range []string{"PRList", "PRRead"} {
		if docs := documents(t, f, op); len(docs) != 1 || docs[0]["reviews"] != false {
			t.Errorf("%s documents = %v, want one reading no reviews", op, docs)
		}
	}
}

func TestReleaseAndLabelRoutes_ServeTheirRows(t *testing.T) {
	f, mux := routeForge(t)
	f.Releases.Add("o/r", &githubtest.Release{ID: 1, TagName: "v1.0.0", Name: "One", PublishedAt: time.Now(), CreatedAt: time.Now()})
	f.Issues.AddLabel("o/r", &githubtest.Label{ID: 1, Name: "bug", Color: "d73a4a"})
	want := map[string]map[string]any{
		"releases": {"tag_name": "v1.0.0", "name": "One"},
		"labels":   {"name": "bug", "color": "#d73a4a"},
	}
	for tail, row := range want {
		rec := getRoute(t, mux, githubRepoPath("v1.6f2f72", tail))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d %s, want 200", tail, rec.Code, rec.Body)
			continue
		}
		rows, _ := decodeBody(t, rec)[tail].([]any)
		if len(rows) != 1 {
			t.Errorf("GET %s rows = %v, want one", tail, rows)
			continue
		}
		got, _ := rows[0].(map[string]any)
		for k, v := range row {
			if got[k] != v {
				t.Errorf("GET %s row %v, want %s %v", tail, got, k, v)
			}
		}
	}
}

func TestChecksRoute_RefReachesTheLibraryAndAnEmptyRefIs400(t *testing.T) {
	f, mux := routeForge(t)
	f.Commits.Add("o/r", &githubtest.Commit{SHA: seedHead, Branches: []string{"feat/x"}})
	if rec := getRoute(t, mux, githubRepoPath("v1.6f2f72", "checks?ref=feat/x")); rec.Code != http.StatusOK {
		t.Fatalf("GET checks?ref=feat/x = %d %s, want 200", rec.Code, rec.Body)
	}
	if docs := documents(t, f, "CommitRollup"); len(docs) != 1 || docs[0]["ref"] != "feat/x" || docs[0]["owner"] != "o" {
		t.Errorf("the library read checks %v, want feat/x of o/r", docs)
	}

	sent := len(f.Requests())
	rec := getRoute(t, mux, githubRepoPath("v1.6f2f72", "checks"))
	if rec.Code != http.StatusBadRequest || decodeBody(t, rec)["code"] != forgeapi.CodeRefInvalid {
		t.Errorf("GET checks with no ref = %d %s, want 400 %s", rec.Code, rec.Body, forgeapi.CodeRefInvalid)
	}
	if n := len(f.Requests()) - sent; n != 0 {
		t.Errorf("GET checks with no ref: the forge saw %d requests, want none", n)
	}
}

const seedHead = "aaaa1111bbbb2222cccc3333dddd4444eeee5555"

// detailPull adds pull request #15 of o/r at head to f, with its description,
// and the head commit's one failing status where head is set.
func detailPull(f *githubtest.Fake, head string) {
	f.Pulls.Add("o/r", &githubtest.PullRequest{
		Number: 15, Title: "Seed", Body: "The description.", State: "OPEN", Author: "bob",
		HeadRef: "feat", BaseRef: "main", HeadSHA: head, Mergeable: "MERGEABLE", MergeState: "CLEAN",
	})
	if head != "" {
		f.Commits.Add("o/r", &githubtest.Commit{SHA: head, Branches: []string{"feat"}})
		f.Commits.AddStatus("o/r", head, &githubtest.Status{ID: 1, State: "failure", Context: "ci/build", TargetURL: "https://ci.example/1"})
	}
}

func detailPR(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	pr, ok := body["pr"].(map[string]any)
	if !ok {
		t.Fatalf("detail body %v carries no pr object", body)
	}
	return pr
}

func TestPRDetailRoute_CarriesBodyAndChecks(t *testing.T) {
	f, mux := routeForge(t)
	detailPull(f, seedHead)

	rec := getRoute(t, mux, githubRepoPath("v1.6f2f72", "prs/15"))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET prs/15 = %d %s, want 200", rec.Code, rec.Body)
	}
	body := decodeBody(t, rec)
	pr := detailPR(t, body)
	if pr["number"] != float64(15) || pr["body"] != "The description." || pr["head_sha"] != seedHead || pr["repo_id"] != "v1.6f2f72" {
		t.Errorf("GET prs/15 pr = %v, want #15 with its body, its head and repo_id v1.6f2f72", pr)
	}
	checks, _ := body["checks"].(map[string]any)
	rows, _ := checks["checks"].([]any)
	if checks["state"] != "failing" || checks["checks_failing"] != float64(1) || len(rows) != 1 {
		t.Fatalf("GET prs/15 checks = %v, want one failing check", body["checks"])
	}
	if row, _ := rows[0].(map[string]any); row["name"] != "ci/build" || row["state"] != "failing" || row["url"] != "https://ci.example/1" {
		t.Errorf("GET prs/15 check = %v, want ci/build failing at its URL", row)
	}
	if docs := documents(t, f, "PRRead"); len(docs) != 1 || docs[0]["number"] != float64(15) {
		t.Errorf("the library read %v, want #15", docs)
	}
	if docs := documents(t, f, "CommitRollup"); len(docs) != 1 || docs[0]["ref"] != seedHead {
		t.Errorf("the checks were read for %v, want the pull request's head %s", docs, seedHead)
	}
}

func TestPRDetailRoute_NoHeadAnswersThePROnly(t *testing.T) {
	f, mux := routeForge(t)
	detailPull(f, "")

	rec := getRoute(t, mux, githubRepoPath("v1.6f2f72", "prs/15"))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET prs/15 = %d %s, want 200", rec.Code, rec.Body)
	}
	body := decodeBody(t, rec)
	if checks, ok := body["checks"]; ok {
		t.Errorf("a row with no head carries checks %v, want none", checks)
	}
	if pr := detailPR(t, body); pr["number"] != float64(15) || pr["head_sha"] != nil {
		t.Errorf("GET prs/15 pr = %v, want #15 with no head_sha", pr)
	}
	if docs := documents(t, f, "CommitRollup"); len(docs) != 0 {
		t.Errorf("the checks were read %v on a row with no head, want no read", docs)
	}
}

func TestPRDetailRoute_IsNotCached(t *testing.T) {
	f, mux := routeForge(t)
	detailPull(f, seedHead)
	for range 2 {
		if rec := getRoute(t, mux, githubRepoPath("v1.6f2f72", "prs/15")); rec.Code != http.StatusOK {
			t.Fatalf("GET prs/15 = %d %s, want 200", rec.Code, rec.Body)
		}
	}
	if reads, checks := documents(t, f, "PRRead"), documents(t, f, "CommitRollup"); len(reads) != 2 || len(checks) != 2 {
		t.Errorf("two opens read the pull request %d and its checks %d times, want 2 and 2", len(reads), len(checks))
	}
}

func TestPRDetailRoute_BadNumberIs400(t *testing.T) {
	f, mux := routeForge(t)
	detailPull(f, seedHead)
	sent := len(f.Requests())
	for _, seg := range []string{"seven", "1e3", "15x", "99999999999999999999"} {
		if rec := getRoute(t, mux, githubRepoPath("v1.6f2f72", "prs/"+seg)); rec.Code != http.StatusBadRequest {
			t.Errorf("GET prs/%s = %d %s, want 400", seg, rec.Code, rec.Body)
		}
	}
	for _, seg := range []string{"0", "-3"} {
		rec := getRoute(t, mux, githubRepoPath("v1.6f2f72", "prs/"+seg))
		if rec.Code != http.StatusBadRequest || decodeBody(t, rec)["code"] != forgeapi.CodeRepoRefInvalid {
			t.Errorf("GET prs/%s = %d %s, want 400 %s", seg, rec.Code, rec.Body, forgeapi.CodeRepoRefInvalid)
		}
	}
	if n := len(f.Requests()) - sent; n != 0 {
		t.Errorf("the forge saw %d requests for malformed numbers, want none", n)
	}
}

func TestPRDetailRoute_OnlyGETReads(t *testing.T) {
	f, mux := routeForge(t)
	detailPull(f, seedHead)
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, githubRepoPath("v1.6f2f72", "prs/15"), nil))
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodGet {
			t.Errorf("%s prs/15 = %d Allow %q, want 405 Allow GET", method, rec.Code, rec.Header().Get("Allow"))
		}
	}
	if docs := documents(t, f, "PRRead"); len(docs) != 0 {
		t.Errorf("the library read %v for a non-GET, want nothing", docs)
	}
}

func TestPRDetailRoute_ErrorsThroughTheEnvelope(t *testing.T) {
	t.Run("the read fails", func(t *testing.T) {
		f, mux := routeForge(t)
		rec := getRoute(t, mux, githubRepoPath("v1.6f2f72", "prs/15"))
		if body := decodeBody(t, rec); rec.Code != http.StatusNotFound || body["kind"] != "not_found" || body["code"] == "" {
			t.Errorf("GET prs/15 of no pull request = %d %s, want 404 kind not_found with its code", rec.Code, rec.Body)
		}
		if docs := documents(t, f, "CommitRollup"); len(docs) != 0 {
			t.Errorf("the checks were read %v after the read failed, want no read", docs)
		}
	})

	t.Run("the checks read fails", func(t *testing.T) {
		f, mux := routeForge(t)
		detailPull(f, seedHead)
		f.AnswerDocument("CommitRollup", http.StatusForbidden, `{"message":"Resource not accessible by integration"}`)
		rec := getRoute(t, mux, githubRepoPath("v1.6f2f72", "prs/15"))
		body := decodeBody(t, rec)
		if rec.Code != http.StatusForbidden || body["kind"] != "forbidden" {
			t.Errorf("GET prs/15 with its checks refused = %d %s, want 403 forbidden", rec.Code, rec.Body)
		}
		if pr, ok := body["pr"]; ok {
			t.Errorf("a failed checks read still answered the row %v, want the envelope alone", pr)
		}
	})
}

// A continuation page is cached under its own cursor, so it never answers for
// the first page or the first page for it, refreshed or not.
func TestListCache_ContinuationNeverAliasesTheFirstPage(t *testing.T) {
	type step struct {
		path  string
		rows  int
		reads int
	}
	first := githubRepoPath("v1.6f2f72", "prs")
	cases := map[string]func(next string) []step{
		"first page then continuation": func(next string) []step {
			return []step{{first, 30, 1}, {first + "?after=" + next, 1, 2}, {first, 30, 2}}
		},
		"refreshed continuation after the first page": func(next string) []step {
			return []step{{first, 30, 1}, {first + "?after=" + next + "&refresh=1", 1, 2}, {first, 30, 2}}
		},
		"refreshed first page after a continuation": func(next string) []step {
			return []step{{first, 30, 1}, {first + "?after=" + next, 1, 2}, {first + "?refresh=1", 30, 3}}
		},
	}
	for name, steps := range cases {
		t.Run(name, func(t *testing.T) {
			f, mux := routeForge(t)
			for n := 1; n <= 31; n++ {
				pullBy(f, "o/r", n, "bob", "pending")
			}
			probe := testGitHub(t)
			routeRepo(probe)
			for n := 1; n <= 31; n++ {
				pullBy(probe, "o/r", n, "bob", "pending")
			}
			next, _ := decodeBody(t, getRoute(t, repoRoutes(recordManager(t, probe)), first))["next"].(string)
			if next == "" {
				t.Fatal("Setup: the first page carries no cursor")
			}
			for i, s := range steps(next) {
				got := prNumbers(t, getRoute(t, mux, s.path))
				if reads := len(documents(t, f, "PRList")); len(got) != s.rows || reads != s.reads {
					t.Errorf("step %d GET %s: %d rows after %d list reads, want %d after %d", i, s.path, len(got), reads, s.rows, s.reads)
				}
			}
		})
	}
}
