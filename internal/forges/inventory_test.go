package forges

// The inventory the poller fills: every scope read once a present cycle, the
// authored call alone otherwise, and each entry carrying what the cycle read.

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
	"github.com/cplieger/go/masked"
)

// pullBy adds author's open pull request number to repo on f, its head's one
// status state.
func pullBy(f *githubtest.Fake, repo string, number int, author, state string) {
	sha := fmt.Sprintf("%040x", number)
	f.Pulls.Add(repo, &githubtest.PullRequest{
		Number: number, Title: "PR " + repo, State: "OPEN", Author: author, Body: "the description, read on demand by the detail",
		HeadRef: "feat" + strconv.Itoa(number), BaseRef: "main", HeadSHA: sha, Mergeable: "MERGEABLE", MergeState: "CLEAN",
	})
	f.Commits.AddStatus(repo, sha, &githubtest.Status{State: state, Context: "ci"})
}

// minedScope is one PRMine document a fake answered: the owner its query
// scoped ("" for the authored list) and the cursor it continued from ("" for
// a walk's first page).
type minedScope struct{ owner, after string }

// ownerOfQuery is the owner a PRMine query scopes, "" for author:@me.
func ownerOfQuery(q string) string {
	for f := range strings.FieldsSeq(q) {
		if owner, ok := strings.CutPrefix(f, "user:"); ok {
			return owner
		}
	}
	return ""
}

// minedScopes is every PRMine document f answered, in order.
func minedScopes(t *testing.T, f *githubtest.Fake) []minedScope {
	t.Helper()
	var out []minedScope
	for _, doc := range mineDocuments(t, f) {
		q, _ := doc["q"].(string)
		after, _ := doc["after"].(string)
		out = append(out, minedScope{owner: ownerOfQuery(q), after: after})
	}
	return out
}

// minedOwners is the owner of every PRMine document f answered, in order.
func minedOwners(t *testing.T, f *githubtest.Fake) []string {
	t.Helper()
	var out []string
	for _, s := range minedScopes(t, f) {
		out = append(out, s.owner)
	}
	return out
}

// minedAfters is the cursor of every PRMine document f answered for owner,
// in order.
func minedAfters(t *testing.T, f *githubtest.Fake, owner string) []string {
	t.Helper()
	var out []string
	for _, s := range minedScopes(t, f) {
		if s.owner == owner {
			out = append(out, s.after)
		}
	}
	return out
}

// scopeWire sends a client's requests to a github.com fake, as the fake's own
// reroute does, and answers the PRMine documents of the owners it fails with
// a scope refusal naming repo.
type scopeWire struct {
	failing map[string]bool
	to      string
	mu      sync.Mutex
}

func (w *scopeWire) fail(owners ...string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	clear(w.failing)
	for _, o := range owners {
		w.failing[o] = true
	}
}

func (w *scopeWire) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == "/graphql" && r.Body != nil {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		var doc struct {
			Variables struct {
				Q string `json:"q"`
			} `json:"variables"`
		}
		_ = json.Unmarshal(body, &doc)
		w.mu.Lock()
		failing := doc.Variables.Q != "" && w.failing[ownerOfQuery(doc.Variables.Q)]
		w.mu.Unlock()
		if failing {
			h := http.Header{"Content-Type": {"application/json"}, "X-Oauth-Scopes": {"read:org"}, "X-Accepted-Oauth-Scopes": {"repo"}}
			return &http.Response{
				StatusCode: http.StatusForbidden, Header: h, Request: r, ProtoMajor: 1, ProtoMinor: 1,
				Body: io.NopCloser(strings.NewReader(`{"message":"Resource not accessible by personal access token"}`)),
			}, nil
		}
	}
	out := r.Clone(r.Context())
	out.URL.Scheme, out.URL.Host, out.Host = "http", w.to, r.URL.Host
	resp, err := http.DefaultTransport.RoundTrip(out)
	if resp != nil {
		resp.Request = r
	}
	return resp, err
}

// failingScopes is the options reaching f through a scopeWire, and the wire.
func failingScopes(t *testing.T, f *githubtest.Fake) ([]forgeapi.Option, *scopeWire) {
	t.Helper()
	u, err := url.Parse(f.APIURL())
	if err != nil {
		t.Fatalf("Setup: the fake's API root: %v", err)
	}
	w := &scopeWire{failing: map[string]bool{}, to: u.Host}
	return append(reach(f), forgeapi.WithWireTransport(w)), w
}

// inventoryPoller is a present poller over a manager holding specs, each
// signed in as bob, whose clients read the fakes fakes names by web base.
func inventoryPoller(t *testing.T, fakes map[string][]forgeapi.Option, origins []RepoOrigin, specs ...connectionSpec,
) (*PRStatusPoller, *fakeGate, *fakeNotifier, *Manager) {
	t.Helper()
	m := sourceManager(t, fakes, specs...)
	g := &fakeGate{present: true}
	n := &fakeNotifier{}
	return NewPRStatusPoller(NewManagerPRSource(m, fixedOrigins(origins...)), n, g.Open), g, n, m
}

// onGitHub is the fakes map of a github.com connection read through opts.
func onGitHub(opts []forgeapi.Option) map[string][]forgeapi.Option {
	return map[string][]forgeapi.Option{"https://github.com": opts}
}

func entriesOf(p *PRStatusPoller) []InventoryEntry {
	p.inv.mu.Lock()
	defer p.inv.mu.Unlock()
	out := slices.Collect(maps.Values(p.inv.entries))
	slices.SortFunc(out, func(a, b InventoryEntry) int { return cmp.Compare(a.ForgeID, b.ForgeID) })
	return out
}

func entryFor(t *testing.T, p *PRStatusPoller, id string) InventoryEntry {
	t.Helper()
	for _, e := range entriesOf(p) {
		if e.ForgeID == id {
			return e
		}
	}
	t.Fatalf("no inventory entry for %s in %+v", id, entriesOf(p))
	return InventoryEntry{}
}

func scopesOf(e *InventoryEntry) []Scope {
	out := make([]Scope, 0, len(e.Scopes))
	for i := range e.Scopes {
		out = append(out, Scope{Kind: e.Scopes[i].Scope, Owner: e.Scopes[i].Owner})
	}
	return out
}

func rowNumbers(s *InventoryScope) []int {
	out := make([]int, 0, len(s.Rows))
	for i := range s.Rows {
		out = append(out, s.Rows[i].Number)
	}
	slices.Sort(out)
	return out
}

func TestInventory_PresentCycleRunsEveryScope(t *testing.T) {
	f := testGitHub(t)
	githubRepos(f, "bob/app", "carol/lib", "acme/site")
	pullBy(f, "bob/app", 1, "dave", "pending")
	pullBy(f, "carol/lib", 2, "bob", "pending")
	pullBy(f, "acme/site", 3, "dave", "pending")
	rec := githubRecord()
	rec.OwnerScopes = []string{"acme"}
	p, _, _, _ := inventoryPoller(t, onGitHub(reach(f)), nil, rec)
	before := len(f.Requests())

	p.sweep(t.Context())

	if got := minedOwners(t, f); !slices.Equal(got, []string{"bob", "", "acme"}) || len(f.Requests())-before != 3 {
		t.Errorf("a present cycle listed owners %q in %d requests, want [bob, (authored), acme] alone: "+
			"the owner scope's login is the stored account, read with no account request", got, len(f.Requests())-before)
	}
	e := entryFor(t, p, rec.ID)
	want := []Scope{{Kind: scopeOwner, Owner: "bob"}, authoredScope, {Kind: scopeAdded, Owner: "acme"}}
	if got := scopesOf(&e); !slices.Equal(got, want) {
		t.Errorf("entry scopes = %+v, want %+v", got, want)
	}
	for i, n := range []int{1, 2, 3} {
		if got := rowNumbers(&e.Scopes[i]); !slices.Equal(got, []int{n}) {
			t.Errorf("scope %+v rows = %v, want [%d]", want[i], got, n)
		}
	}
	if e.State != inventoryReady || e.CycleID != "1" || e.FetchedAt <= 0 || e.Error != nil {
		t.Errorf("entry state %q, cycle %q, fetched_at %d, error %+v; want ready from cycle 1, stamped, no error",
			e.State, e.CycleID, e.FetchedAt, e.Error)
	}
	p.sweep(t.Context())
	if n, e := len(f.Requests())-before, entryFor(t, p, rec.ID); n != 6 || e.CycleID != "2" {
		t.Errorf("after a second present cycle: %d requests, entry cycle %q; want the 6 lists and 2", n, e.CycleID)
	}
}

func TestInventory_PushOnlyCycleRunsTheAuthoredCallAlone(t *testing.T) {
	f := testGitHub(t)
	githubRepos(f, "bob/app")
	pullBy(f, "bob/app", 1, "bob", "pending")
	rec := githubRecord()
	rec.OwnerScopes = []string{"acme"}
	clone := RepoOrigin{Dir: "app", WebBase: "https://github.com", Slug: "bob/app"}
	p, g, _, _ := inventoryPoller(t, onGitHub(reach(f)), []RepoOrigin{clone}, rec)
	g.present, g.push = false, true
	before := len(f.Requests())

	p.sweep(t.Context())
	if got := minedOwners(t, f); !slices.Equal(got, []string{""}) || len(f.Requests())-before != 1 {
		t.Errorf("a push-only cycle listed owners %q in %d requests, want the authored call alone", got, len(f.Requests())-before)
	}
	if got := entriesOf(p); len(got) != 0 {
		t.Errorf("a push-only cycle wrote the inventory: %+v", got)
	}

	g.present = true
	p.sweep(t.Context())
	g.present = false
	p.sweep(t.Context())
	if e := entryFor(t, p, rec.ID); e.CycleID != "2" {
		t.Errorf("the entry after a present cycle then a push-only one is from cycle %q, want 2: push-only writes nothing", e.CycleID)
	}
}

func TestInventory_GitLabHasNoOwnerScopeForTheLogin(t *testing.T) {
	gl, toGitLab := testGitLab(t, "bob")
	gl.Add(gitlabtest.Namespace{Path: "group/sub", Name: "sub", ID: 40, Kind: forgeapi.OwnerOrg})
	rec := gitlabRecord()
	rec.OwnerScopes = []string{"group/sub"}
	p, _, _, _ := inventoryPoller(t, map[string][]forgeapi.Option{"https://gitlab.com": {toGitLab}}, nil, rec)

	p.sweep(t.Context())

	var lists []string
	for _, r := range gl.Requests() {
		if strings.HasSuffix(r.Route, "/merge_requests") {
			lists = append(lists, r.Route)
		}
	}
	if want := []string{"GET /merge_requests", "GET /groups/40/merge_requests"}; !slices.Equal(lists, want) {
		t.Errorf("a GitLab present cycle listed %q, want the authored call and the added group only", lists)
	}
	e := entryFor(t, p, rec.ID)
	if got, want := scopesOf(&e), []Scope{authoredScope, {Kind: scopeAdded, Owner: "group/sub"}}; !slices.Equal(got, want) {
		t.Errorf("GitLab entry scopes = %+v, want %+v", got, want)
	}
}

func TestInventory_RowsCarryNoBody(t *testing.T) {
	f := testGitHub(t)
	githubRepos(f, "bob/app")
	pullBy(f, "bob/app", 1, "bob", "pending")
	p, _, _, _ := inventoryPoller(t, onGitHub(reach(f)), nil, githubRecord())

	p.sweep(t.Context())

	e := entryFor(t, p, "github:github.com")
	for i := range e.Scopes {
		if len(e.Scopes[i].Rows) != 1 {
			t.Errorf("%s rows = %+v, want #1", e.Scopes[i].Scope, e.Scopes[i].Rows)
		}
		for _, row := range e.Scopes[i].Rows {
			if row.Body != "" || row.Title != "PR bob/app" {
				t.Errorf("%s row = body %q, title %q; want no body and the row's title", e.Scopes[i].Scope, row.Body, row.Title)
			}
		}
	}
}

func TestInventory_FailedScopeKeepsItsRowsAndCarriesTheError(t *testing.T) {
	f := testGitHub(t)
	githubRepos(f, "bob/app", "carol/lib")
	pullBy(f, "bob/app", 1, "dave", "pending")
	pullBy(f, "carol/lib", 2, "bob", "pending")
	rec := githubRecord()
	opts, wire := failingScopes(t, f)
	p, _, _, _ := inventoryPoller(t, onGitHub(opts), nil, rec)
	p.sweep(t.Context())

	wire.fail("bob")
	p.sweep(t.Context())
	e := entryFor(t, p, rec.ID)
	if e.Error == nil || e.Error.Code != forgeapi.CodeScopeInsufficient || e.Error.Kind != "forbidden" ||
		e.Error.Needs != "repo" || e.Error.DiagID == "" || e.State != inventoryPartial {
		t.Errorf("entry with its owner scope failing: error %+v, state %q; want scope_insufficient, forbidden, "+
			"needs repo, a diag id and partial", e.Error, e.State)
	}
	if got := rowNumbers(&e.Scopes[0]); !slices.Equal(got, []int{1}) {
		t.Errorf("the failed owner scope's rows = %v, want the previous cycle's [1]", got)
	}

	wire.fail("bob", "")
	p.sweep(t.Context())
	e = entryFor(t, p, rec.ID)
	if e.Error == nil || e.Error.Code != forgeapi.CodeScopeInsufficient || e.State != inventoryFailed {
		t.Errorf("entry with every scope failing: error %+v, state %q; want scope_insufficient and failed", e.Error, e.State)
	}
	if got := [][]int{rowNumbers(&e.Scopes[0]), rowNumbers(&e.Scopes[1])}; !reflect.DeepEqual(got, [][]int{{1}, {2}}) {
		t.Errorf("rows of the failed scopes = %v, want the last read [[1] [2]]", got)
	}

	wire.fail()
	p.sweep(t.Context())
	if e = entryFor(t, p, rec.ID); e.Error != nil || e.State != inventoryReady {
		t.Errorf("entry after a clean cycle: error %+v, state %q; want none and ready", e.Error, e.State)
	}
}

func TestInventoryError_CarriesTheReasonsTheEntryShows(t *testing.T) {
	cases := []struct {
		err  *forgeapi.Error
		want InventoryError
	}{
		{
			&forgeapi.Error{Kind: forgeapi.KindForbidden, Code: forgeapi.CodeScopeInsufficient, Needs: []string{"pull_requests=read", "metadata=read"}},
			InventoryError{Code: forgeapi.CodeScopeInsufficient, Kind: "forbidden", Needs: "pull_requests=read, metadata=read"},
		},
		{
			&forgeapi.Error{Kind: forgeapi.KindNotFound, Code: forgeapi.CodeOwnerUnresolved, DiagID: "diag-owner"},
			InventoryError{Code: forgeapi.CodeOwnerUnresolved, Kind: "not_found", DiagID: "diag-owner"},
		},
		{
			&forgeapi.Error{Kind: forgeapi.KindRateLimited, RetryAfter: 90 * time.Second},
			InventoryError{Kind: "rate_limited", RetryAfterS: 90},
		},
	}
	for _, tc := range cases {
		if got := inventoryError(tc.err); *got != tc.want {
			t.Errorf("inventoryError(%v) = %+v, want %+v", tc.err, *got, tc.want)
		}
	}
}

// pagesSource answers testConn's authored read of #1 on each page in turn, the
// last one again once they run out.
type pagesSource struct {
	pages []scopePage
	calls int
}

func (s *pagesSource) Read(context.Context, bool, func(PRConnection, Scope) forgeapi.Cursor) []ConnectionRead {
	page := s.pages[min(s.calls, len(s.pages)-1)]
	s.calls++
	return []ConnectionRead{authoredRead(testConn, page, []watchedPR{pr(1, checkPending)})}
}

// A page forgeapi marks partial makes the entry partial while its walk holds
// it, and a later whole page makes it ready again.
func TestInventory_APartialPageMakesThePartialEntry(t *testing.T) {
	more := &PartialResult{Reason: forgeapi.PartialPaginationCap.String(), Fetched: 1, OmittedAtLeast: 1}
	src := &pagesSource{pages: []scopePage{{Partial: more}, {}}}
	p := newTestPoller(src, &fakeNotifier{}, &fakeGate{present: true})

	p.sweep(t.Context())
	if e := entryFor(t, p, testConn.ID); e.State != inventoryPartial || e.Scopes[0].Partial == nil || *e.Scopes[0].Partial != *more {
		t.Errorf("entry over a partial page: state %q, partial %+v; want partial with the page's own", e.State, e.Scopes[0].Partial)
	}
	p.sweep(t.Context())
	if e := entryFor(t, p, testConn.ID); e.State != inventoryReady || e.Scopes[0].Partial != nil {
		t.Errorf("entry over a whole page: state %q, partial %+v; want ready with none", e.State, e.Scopes[0].Partial)
	}
}

func TestInventory_NoticesComeFromTheAuthoredRowsOnly(t *testing.T) {
	f := testGitHub(t)
	githubRepos(f, "bob/app")
	pullBy(f, "bob/app", 7, "dave", "pending")
	pullBy(f, "bob/app", 9, "bob", "pending")
	rec := githubRecord()
	clone := RepoOrigin{Dir: "app", WebBase: "https://github.com", Slug: "bob/app"}
	p, _, n, _ := inventoryPoller(t, onGitHub(reach(f)), []RepoOrigin{clone}, rec)
	p.sweep(t.Context())

	f.Commits.AddStatus("bob/app", fmt.Sprintf("%040x", 7), &githubtest.Status{State: "failure", Context: "ci"})
	p.sweep(t.Context())
	f.Commits.AddStatus("bob/app", fmt.Sprintf("%040x", 9), &githubtest.Status{State: "success", Context: "ci"})
	p.sweep(t.Context())

	if len(n.sent) != 1 || n.sent[0].subject.Key != subjectKey(rec.ID, "bob/app", 9) {
		t.Errorf("sent %+v, want one notice for authored #9: owner rows in a tracked clone notify nothing", n.sent)
	}
	if _, ok := p.seen[subjectKey(rec.ID, "bob/app", 7)]; ok || len(p.seen) != 1 {
		t.Errorf("tracked subjects %v, want #9 alone", p.seen)
	}
}

func TestInventory_DisconnectDropsTheEntry(t *testing.T) {
	t.Run("Disconnected", func(t *testing.T) {
		rec := githubRecord()
		p, _, _, m := inventoryPoller(t, onGitHub(reach(testGitHub(t))), nil, rec)
		p.sweep(t.Context())
		entryFor(t, p, rec.ID)

		markReconnect(t, m, rec.ID)
		p.sweep(t.Context())
		if got := entriesOf(p); len(got) != 0 {
			t.Errorf("entries after the connection lost its credential = %+v, want none", got)
		}
	})
	t.Run("GateClosed", func(t *testing.T) {
		rec := githubRecord()
		p, g, _, _ := inventoryPoller(t, onGitHub(reach(testGitHub(t))), nil, rec)
		p.sweep(t.Context())
		entryFor(t, p, rec.ID)

		g.present = false
		p.sweep(t.Context())
		if got := entriesOf(p); len(got) != 0 {
			t.Errorf("entries after the gate closed = %+v, want none", got)
		}
	})
	t.Run("Replaced", func(t *testing.T) {
		rec := githubRecord()
		clone := RepoOrigin{Dir: "app", WebBase: "https://github.com", Slug: "bob/app"}
		p, g, _, m := inventoryPoller(t, onGitHub(reach(testGitHub(t))), []RepoOrigin{clone}, rec)
		p.sweep(t.Context())
		entryFor(t, p, rec.ID)

		addConnections(t, m, "carol", rec)
		g.present, g.push = false, true
		p.sweep(t.Context())
		if got := entriesOf(p); len(got) != 0 {
			t.Errorf("entries after the connection was signed in as another account = %+v, want bob's dropped", got)
		}
	})
}

// openPulls adds bob's open pull requests from through to to repo on f.
func openPulls(f *githubtest.Fake, repo string, from, to int) {
	for n := from; n <= to; n++ {
		pullBy(f, repo, n, "bob", "pending")
	}
}

func TestInventory_ScopeRowsAreTheWalksAcrossCycles(t *testing.T) {
	f := testGitHub(t)
	githubRepos(f, "carol/app")
	// Two PRMine pages: fifteen rows, then two.
	openPulls(f, "carol/app", 1, 17)
	all := make([]int, 0, 17)
	for n := 1; n <= 17; n++ {
		all = append(all, n)
	}
	rec := githubRecord()
	p, _, _, _ := inventoryPoller(t, onGitHub(reach(f)), nil, rec)
	authored := func() InventoryScope {
		e := entryFor(t, p, rec.ID)
		return e.Scopes[1]
	}

	p.sweep(t.Context())
	if s, e := authored(), entryFor(t, p, rec.ID); !slices.Equal(rowNumbers(&s), all[:15]) || s.Next == "" || e.State != inventoryReady {
		t.Errorf("after the walk's first page: rows %v, next %q, state %q; want #1-#15, a cursor and ready",
			rowNumbers(&s), s.Next, e.State)
	}
	p.sweep(t.Context())
	if s := authored(); !slices.Equal(rowNumbers(&s), all) || s.Next != "" {
		t.Errorf("after the walk's last page: rows %v, next %q; want #1-#17 and none", rowNumbers(&s), s.Next)
	}

	first := f.Pulls.Get("carol/app", 1)
	first.State = "CLOSED"
	f.Pulls.Set("carol/app", &first)
	p.sweep(t.Context())
	if s := authored(); !slices.Equal(rowNumbers(&s), all) {
		t.Errorf("mid-walk without #1: rows %v, want #1-#17: only the page that ends a walk drops a row", rowNumbers(&s))
	}
	p.sweep(t.Context())
	if s := authored(); !slices.Equal(rowNumbers(&s), all[1:]) {
		t.Errorf("after a walk that never read #1: rows %v, want #2-#17", rowNumbers(&s))
	}
	afters := minedAfters(t, f, "")
	if len(afters) != 4 || afters[0] != "" || afters[1] == "" || afters[2] != "" || afters[3] != afters[1] {
		t.Errorf("authored cursors over four cycles = %q, want first page, its next, first page, its next", afters)
	}
}

func TestInventory_RemovedOwnerScopeForgetsItsWalk(t *testing.T) {
	f := testGitHub(t)
	githubRepos(f, "acme/site")
	openPulls(f, "acme/site", 1, 16)
	rec := githubRecord()
	rec.OwnerScopes = []string{"acme"}
	p, _, _, m := inventoryPoller(t, onGitHub(reach(f)), nil, rec)
	setOwners := func(owners ...string) {
		t.Helper()
		if _, err := m.setOwners(t.Context(), m.deadlines.from(time.Now()), rec.ID, owners); err != nil {
			t.Fatalf("Setup: setOwners(%q) = %v", owners, err)
		}
	}

	p.sweep(t.Context())
	setOwners()
	p.sweep(t.Context())
	if e := entryFor(t, p, rec.ID); len(e.Scopes) != 2 {
		t.Errorf("entry scopes after the owner was removed = %+v, want the owner and authored scopes alone", scopesOf(&e))
	}
	setOwners("acme")
	p.sweep(t.Context())

	if got := minedAfters(t, f, "acme"); !slices.Equal(got, []string{"", ""}) {
		t.Errorf("acme cursors = %q, want two first pages: an owner added again starts its walk again", got)
	}
}

func TestInventory_AddedOwnerIsReadNextCycle(t *testing.T) {
	f := testGitHub(t)
	githubRepos(f, "acme/site")
	pullBy(f, "acme/site", 3, "dave", "pending")
	rec := githubRecord()
	p, _, _, m := inventoryPoller(t, onGitHub(reach(f)), nil, rec)
	mux := http.NewServeMux()
	NewHTTPHandler(m).RegisterRoutes(mux)

	p.sweep(t.Context())
	answeredOwners(t, putOwners(t, mux, rec.ID, ownersBodyOf("acme")))
	p.sweep(t.Context())

	if want := []string{"bob", "", "bob", "", "acme"}; !slices.Equal(minedOwners(t, f), want) {
		t.Errorf("owners listed over a cycle, an owner added, then a cycle = %q, want %q", minedOwners(t, f), want)
	}
	e := entryFor(t, p, rec.ID)
	want := []Scope{{Kind: scopeOwner, Owner: "bob"}, authoredScope, {Kind: scopeAdded, Owner: "acme"}}
	if got := scopesOf(&e); !slices.Equal(got, want) || !slices.Equal(rowNumbers(&e.Scopes[2]), []int{3}) {
		t.Errorf("entry scopes after the owner was added = %+v, want %+v with acme's row", got, want)
	}

	answeredOwners(t, putOwners(t, mux, rec.ID, ownersBodyOf()))
	p.sweep(t.Context())
	if got := minedOwners(t, f); !slices.Equal(got[len(got)-2:], []string{"bob", ""}) || len(got) != 7 {
		t.Errorf("owners listed by the cycle after the owners were cleared = %q, want [bob, (authored)] more", got)
	}
}

func TestInventory_ClonesAreTheCloneJoin(t *testing.T) {
	origins := []RepoOrigin{
		{Dir: "app", WebBase: "https://github.com", Slug: "bob/app"},
		{Dir: "tool", WebBase: "https://GitHub.com", Slug: "Bob/Tool"},
		{Dir: "ssh", WebBase: "", Slug: "bob/ssh"},
		{Dir: "group", WebBase: "https://gitlab.com", Slug: "group/sub/repo"},
	}
	gh, gl := githubRecord(), gitlabRecord()
	_, toGitLab := testGitLab(t, "bob")
	p, _, _, _ := inventoryPoller(t, map[string][]forgeapi.Option{
		"https://github.com": reach(testGitHub(t)), "https://gitlab.com": {toGitLab},
	}, origins, gh, gl)

	p.sweep(t.Context())

	wantGH := []CloneRepo{
		{Dir: "app", ForgeID: gh.ID, RepoID: repoIDOf("bob/app")},
		{Dir: "tool", ForgeID: gh.ID, RepoID: repoIDOf("bob/tool")},
	}
	if got := entryFor(t, p, gh.ID).Clones; !slices.Equal(got, wantGH) {
		t.Errorf("GitHub entry clones = %+v, want %+v", got, wantGH)
	}
	wantGL := []CloneRepo{{Dir: "group", ForgeID: gl.ID, RepoID: repoIDOf("group/sub/repo")}}
	if got := entryFor(t, p, gl.ID).Clones; !slices.Equal(got, wantGL) {
		t.Errorf("GitLab entry clones = %+v, want %+v", got, wantGL)
	}
}

func TestInventory_CredentialStateIsCarried(t *testing.T) {
	ghRec, glRec := githubRecord(), gitlabRecord()
	_, toGitLab := testGitLab(t, "bob")
	p, _, _, m := inventoryPoller(t, map[string][]forgeapi.Option{
		"https://github.com": reach(testGitHub(t)), "https://gitlab.com": {toGitLab},
	}, nil, ghRec, glRec)
	due := staticCredential(t, &ghRec, "bob", "test-token")
	due.Kind, due.ClientID = forgeapi.CredKindRotatingOAuth, "client"
	due.Issued, due.Expiry = time.Now().Add(-time.Hour), time.Now().Add(time.Minute)
	due.RefreshToken, due.RefreshExpiry = masked.NewSecret("refresh"), time.Now().Add(24*time.Hour)
	putRecord(t, liveStore(t, m), ghRec.ID, due)
	m.Load(t.Context())

	p.sweep(t.Context())

	if e := entryFor(t, p, ghRec.ID); e.Credential != "refresh_due" {
		t.Errorf("GitHub entry credential %q, want refresh_due", e.Credential)
	}
	if e := entryFor(t, p, glRec.ID); e.Credential != "valid" {
		t.Errorf("GitLab entry credential %q, want valid", e.Credential)
	}

	t.Run("NoClient", func(t *testing.T) {
		p, _, _, _ := inventoryPoller(t, nil, nil, githubRecord())
		p.sweep(t.Context())
		if got := entriesOf(p); len(got) != 0 {
			t.Errorf("entries of a connection whose client cannot be built = %+v, want none: its row is reconnect", got)
		}
	})
}
