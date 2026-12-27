package forges

// Tests for the merge route and the merge read: the confirmed facts reaching
// each forge, the outcome answered, a merge queue or train taking a merge the
// base refuses, an accepted merge followed to its result, and the library's own
// refusals, all over forgeapi's fakes.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

const mergeHead = "aaaa1111bbbb2222cccc3333dddd4444eeee5555"

func sendRoute(t *testing.T, mux *http.ServeMux, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body)))
	return rec
}

// mergeBodyWith is a merge body confirming mergeHead onto main of
// repository 100, with fields more of its members.
func mergeBodyWith(fields string) string {
	if fields != "" {
		fields = "," + fields
	}
	return `{"head_sha":"` + mergeHead + `","base_ref":"main","repo_forge_id":100` + fields + `}`
}

// mergeablePull adds o/r's open, mergeable pull request number at mergeHead
// onto main to f; queued puts main behind a merge queue.
func mergeablePull(f *githubtest.Fake, number int, queued bool) {
	f.Pulls.Add("o/r", &githubtest.PullRequest{
		Number: number, Title: "Ship it", State: "OPEN", Author: "bob", HeadRef: "feat", BaseRef: "main",
		HeadSHA: mergeHead, Mergeable: "MERGEABLE", MergeState: "CLEAN", MergeQueue: queued,
	})
	if queued {
		f.Merge.SetQueue("o/r", "main", &githubtest.Queue{})
	}
}

// mergeForge is routeForge with #15 mergeable.
func mergeForge(t *testing.T) (*githubtest.Fake, *http.ServeMux) {
	t.Helper()
	f, mux := routeForge(t)
	mergeablePull(f, 15, false)
	return f, mux
}

func mergePath(n string) string { return githubRepoPath("v1.6f2f72", "prs/"+n+"/merge") }

// readPath is the merge read of n against repository forgeID.
func readPath(n, forgeID string) string { return mergePath(n) + "?repo_forge_id=" + forgeID }

// writes is every write f answered, its route and body.
func writes(f *githubtest.Fake) []githubtest.Request {
	var out []githubtest.Request
	for _, r := range f.Requests() {
		if !strings.HasPrefix(r.Route, "GET ") && r.Route != "POST /graphql" {
			out = append(out, r)
		}
	}
	return out
}

func outcomeOf(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST merge = %d %s, want 200", rec.Code, rec.Body)
	}
	outcome, ok := decodeBody(t, rec)["outcome"].(map[string]any)
	if !ok {
		t.Fatalf("POST merge = %s, want an outcome", rec.Body)
	}
	return outcome
}

func TestMergeRoute_GitHubSendsTheConfirmedFacts(t *testing.T) {
	cases := map[string]struct{ body, method string }{
		"squash":                  {mergeBodyWith(`"intent":"default","strategy":"squash"`), "squash"},
		"rebase":                  {mergeBodyWith(`"intent":"default","strategy":"rebase"`), "rebase"},
		"an intent with a method": {mergeBodyWith(`"intent":"no_squash","strategy":"merge"`), "merge"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f, mux := mergeForge(t)
			if got := outcomeOf(t, sendRoute(t, mux, http.MethodPost, mergePath("15"), tc.body)); got["state"] != "accepted" {
				t.Errorf("POST merge %s outcome = %v, want accepted: github.com merges in the background", tc.body, got)
			}
			w := writes(f)
			if len(w) != 1 || w[0].Route != "PUT /repos/o/r/pulls/15/merge-async" ||
				!strings.Contains(w[0].Body, `"sha":"`+mergeHead+`"`) || !strings.Contains(w[0].Body, `"merge_method":"`+tc.method+`"`) {
				t.Errorf("the forge saw writes %+v, want one merge of #15 pinned to %s by %s", w, mergeHead, tc.method)
			}
			if docs := documents(t, f, "MergeTarget"); len(docs) != 1 || docs[0]["number"] != float64(15) {
				t.Errorf("the library read targets %v, want #15's, to hold the confirmed facts to", docs)
			}
		})
	}
}

// An accepted merge's ticket is held in memory, so the next read follows the
// background merge to its result, then the pull request's own state.
func TestMergeRoute_AnAcceptedMergeIsFollowedToItsResult(t *testing.T) {
	f, mux := mergeForge(t)
	outcomeOf(t, sendRoute(t, mux, http.MethodPost, mergePath("15"), mergeBodyWith(`"intent":"default","strategy":"squash"`)))

	first := decodeBody(t, getRoute(t, mux, readPath("15", "100")))
	if first["state"] != "merged" || sentTo(f, "GET /repos/o/r/pulls/15/merge-async/") != 1 {
		t.Errorf("GET merge after an accepted merge = %v, want merged, read from the merge's result", first)
	}
	second := decodeBody(t, getRoute(t, mux, readPath("15", "100")))
	if second["state"] != "merged" || second["web_url"] != "https://github.com/o/r/pull/15" ||
		sentTo(f, "GET /repos/o/r/pulls/15/merge-async/") != 1 || len(documents(t, f, "MergeState")) != 1 {
		t.Errorf("the next GET merge = %v, want merged with its page, from the pull request's own state", second)
	}
}

// The base refuses a pull request a merge queue takes; the queue's own add
// names no method, which the queue's rules set.
func TestMergeRoute_AMergeQueueTakesWhatTheBaseRefuses(t *testing.T) {
	f, mux := routeForge(t)
	mergeablePull(f, 16, true)

	got := outcomeOf(t, sendRoute(t, mux, http.MethodPost, mergePath("16"), mergeBodyWith(`"intent":"default","strategy":"squash"`)))
	if got["state"] != "accepted" {
		t.Errorf("POST merge onto a queued branch = %v, want accepted onto the queue", got)
	}
	w := writes(f)
	if len(w) != 1 || !strings.Contains(w[0].Body, `"merge_action":"merge_queue"`) || strings.Contains(w[0].Body, "squash") {
		t.Errorf("the forge saw writes %+v, want one queue add naming no method", w)
	}
	if got := decodeBody(t, getRoute(t, mux, readPath("16", "100"))); got["state"] != "open" {
		t.Errorf("GET merge while the queue holds it = %v, want open", got)
	}
}

func TestMergeRoute_AStackIsRefusedWithNothingWritten(t *testing.T) {
	f, mux := routeForge(t)
	f.Pulls.Add("o/r", &githubtest.PullRequest{
		Number: 17, Title: "Stacked", State: "OPEN", Author: "bob", HeadRef: "s", BaseRef: "main",
		HeadSHA: mergeHead, Mergeable: "MERGEABLE", MergeState: "BLOCKED", Stack: 1, StackPosition: 2,
	})

	got := outcomeOf(t, sendRoute(t, mux, http.MethodPost, mergePath("17"), mergeBodyWith(`"intent":"default","strategy":"squash"`)))
	if got["state"] != "refused" || got["code"] != forgeapi.CodeStackRequired {
		t.Errorf("POST merge of a stacked pull request = %v, want refused %s", got, forgeapi.CodeStackRequired)
	}
	if w := writes(f); len(w) != 0 {
		t.Errorf("the forge saw writes %+v, want none", w)
	}
}

// github.com merges whichever head passes its checks later, so an auto-merge
// is armed only where the request confirms that.
func TestMergeRoute_AnAutoMergeNeedsTheLatestHeadConfirmed(t *testing.T) {
	f, mux := routeForge(t)
	f.Pulls.Add("o/r", &githubtest.PullRequest{
		Number: 15, Title: "Waiting", State: "OPEN", Author: "bob", HeadRef: "feat", BaseRef: "main",
		HeadSHA: mergeHead, Mergeable: "MERGEABLE", MergeState: "BLOCKED",
	})

	rec := sendRoute(t, mux, http.MethodPost, mergePath("15"), mergeBodyWith(`"intent":"default","strategy":"squash","auto":true`))
	if rec.Code != http.StatusBadRequest || decodeBody(t, rec)["code"] != forgeapi.CodeRequestInvalid {
		t.Errorf("POST auto-merge without arm_latest_head = %d %s, want 400 %s", rec.Code, rec.Body, forgeapi.CodeRequestInvalid)
	}
	if w := writes(f); len(w) != 0 || len(documents(t, f, "EnableAutoMerge")) != 0 {
		t.Errorf("the forge saw writes %+v, want none before the confirmation", w)
	}

	got := outcomeOf(t, sendRoute(t, mux, http.MethodPost, mergePath("15"),
		mergeBodyWith(`"intent":"default","strategy":"squash","auto":true,"arm_latest_head":true`)))
	if got["state"] != "armed" || len(documents(t, f, "EnableAutoMerge")) != 1 {
		t.Errorf("POST auto-merge with arm_latest_head = %v, want armed by one arm", got)
	}
}

// The library's refusal before any write is the outcome's, with its code,
// and asks for no inventory cycle.
func TestMergeRoute_ARefusalIsTheOutcomesCode(t *testing.T) {
	f := testGitHub(t)
	routeRepo(f)
	f.Pulls.Add("o/r", &githubtest.PullRequest{
		Number: 15, Title: "Moved on", State: "OPEN", Author: "bob", HeadRef: "feat", BaseRef: "main",
		HeadSHA: strings.Repeat("b", 40), Mergeable: "MERGEABLE", MergeState: "CLEAN",
	})
	p := NewPRStatusPoller(newHeldSource(false), &fakeNotifier{}, (&fakeGate{}).Open)
	h := NewHTTPHandler(sourceManager(t, onGitHub(reach(f)), githubRecord()))
	h.SetPoller(p)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)

	rec := sendRoute(t, mux, http.MethodPost, mergePath("15"), mergeBodyWith(`"intent":"default","strategy":"squash"`))
	if got := outcomeOf(t, rec); got["state"] != "refused" || got["code"] != forgeapi.CodeStaleHead {
		t.Errorf("POST merge of a head pushed since = %v, want refused %s", got, forgeapi.CodeStaleHead)
	}
	if body := decodeBody(t, rec); body["cycle_id"] != "0" || len(writes(f)) != 0 {
		t.Errorf("a refused merge answered %v after writes %+v, want cycle 0 and nothing written", body, writes(f))
	}
}

func TestMergeRoute_TheConfirmedFactsAreRequired(t *testing.T) {
	for name, body := range map[string]string{
		"no head":           `{"intent":"default","strategy":"squash","base_ref":"main","repo_forge_id":100}`,
		"an empty head":     `{"intent":"default","strategy":"squash","head_sha":"","base_ref":"main","repo_forge_id":100}`,
		"no base":           `{"intent":"default","strategy":"squash","head_sha":"` + mergeHead + `","repo_forge_id":100}`,
		"no repository id":  `{"intent":"default","strategy":"squash","head_sha":"` + mergeHead + `","base_ref":"main"}`,
		"a zero id":         `{"intent":"default","strategy":"squash","head_sha":"` + mergeHead + `","base_ref":"main","repo_forge_id":0}`,
		"not JSON":          `intent=squash`,
		"no intent":         mergeBodyWith(`"strategy":"squash"`),
		"an empty intent":   mergeBodyWith(`"intent":"","strategy":"squash"`),
		"an unknown intent": mergeBodyWith(`"intent":"rebase"`),
		"auto not a bool":   mergeBodyWith(`"intent":"default","strategy":"squash","auto":"1"`),
	} {
		t.Run(name, func(t *testing.T) {
			f, mux := mergeForge(t)
			sent := len(f.Requests())
			rec := sendRoute(t, mux, http.MethodPost, mergePath("15"), body)
			if got := decodeBody(t, rec); rec.Code != http.StatusBadRequest || got["code"] != codeMergeInvalid {
				t.Errorf("POST merge %s = %d %s, want 400 %s", body, rec.Code, rec.Body, codeMergeInvalid)
			}
			if n := len(f.Requests()) - sent; n != 0 {
				t.Errorf("the forge saw %d requests for a refused body, want none", n)
			}
		})
	}

	t.Run("not a number", func(t *testing.T) {
		f, mux := mergeForge(t)
		sent := len(f.Requests())
		if rec := sendRoute(t, mux, http.MethodPost, mergePath("seven"), mergeBodyWith(`"intent":"default"`)); rec.Code != http.StatusBadRequest {
			t.Errorf("POST prs/seven/merge = %d %s, want 400", rec.Code, rec.Body)
		}
		if n := len(f.Requests()) - sent; n != 0 {
			t.Errorf("the forge saw %d requests for a malformed number, want none", n)
		}
	})
}

func TestMergeReadRoute_AnswersThePullRequestsState(t *testing.T) {
	f, mux := routeForge(t)
	mergeablePull(f, 15, false)
	f.Pulls.Add("o/r", &githubtest.PullRequest{
		Number: 16, Title: "Done", State: "MERGED", Author: "bob", HeadRef: "done", BaseRef: "main", HeadSHA: mergeHead,
		MergedAt: time.Now(), MergedBy: "bob",
	})

	if got := decodeBody(t, getRoute(t, mux, readPath("15", "100"))); got["state"] != "open" {
		t.Errorf("GET merge of an open pull request = %v, want open", got)
	}
	if got := decodeBody(t, getRoute(t, mux, readPath("16", "100"))); got["state"] != "merged" {
		t.Errorf("GET merge of a merged pull request = %v, want merged", got)
	}
	if w := writes(f); len(w) != 0 {
		t.Errorf("a merge read wrote %+v, want nothing", w)
	}
	for name, path := range map[string]string{
		"no repository id": mergePath("15"), "a zero id": readPath("15", "0"), "not a number": readPath("15", "x"),
	} {
		rec := getRoute(t, mux, path)
		if rec.Code != http.StatusBadRequest || decodeBody(t, rec)["code"] != codeMergeInvalid {
			t.Errorf("GET merge with %s = %d %s, want 400 %s", name, rec.Code, rec.Body, codeMergeInvalid)
		}
	}
}

func TestMergeRoute_OtherMethodsAre405(t *testing.T) {
	f, mux := mergeForge(t)
	sent := len(f.Requests())
	for _, method := range []string{http.MethodPut, http.MethodDelete, http.MethodPatch} {
		rec := sendRoute(t, mux, method, mergePath("15"), "")
		allow := rec.Header().Get("Allow")
		if rec.Code != http.StatusMethodNotAllowed || !strings.Contains(allow, http.MethodGet) || !strings.Contains(allow, http.MethodPost) {
			t.Errorf("%s merge = %d Allow %q, want 405 allowing GET and POST", method, rec.Code, allow)
		}
	}
	if n := len(f.Requests()) - sent; n != 0 {
		t.Errorf("another method sent %d requests, want none", n)
	}
}

// gitlabMergeForge is a gitlab.com fake holding project o/r (id 100) and its
// merge request !15 at mergeHead onto main, with a train where trains is set,
// and the routes of a manager signed in to it as bob.
func gitlabMergeForge(t *testing.T, trains bool) (*gitlabtest.Fake, *http.ServeMux) {
	t.Helper()
	gl, toGitLab := testGitLab(t, "bob")
	gl.SetMetadata("18.0.0", "abc", trains)
	gl.Add(gitlabtest.Namespace{Path: "o", Name: "o", ID: 12, Kind: forgeapi.OwnerOrg})
	gl.AddProject(&gitlabtest.Project{
		ID: 100, Path: "o/r", Name: "r", DefaultBranch: "main", Visibility: "private",
		AccessLevel: 40, MergeTrains: trains,
	})
	gl.MergeRequests.Add(100, &gitlabtest.MergeRequest{
		IID: 15, Title: "Ship it", State: "opened", Author: "bob", SourceBranch: "feat", TargetBranch: "main",
		HeadSHA: mergeHead, DetailedMergeStatus: "MERGEABLE", Mergeable: true, PipelineStatus: "SUCCESS",
	})
	m := sourceManager(t, map[string][]forgeapi.Option{"https://gitlab.com": {toGitLab}}, gitlabRecord())
	return gl, repoRoutes(m)
}

func gitlabMergePath(n string) string {
	return "/api/forges/gitlab%3Agitlab.com/repos/v1.6f2f72/prs/" + n + "/merge"
}

func TestMergeRoute_GitLab(t *testing.T) {
	t.Run("a merge sends the confirmed head", func(t *testing.T) {
		gl, mux := gitlabMergeForge(t, false)
		got := outcomeOf(t, sendRoute(t, mux, http.MethodPost, gitlabMergePath("15"), mergeBodyWith(`"intent":"default"`)))
		if got["state"] != "merged" {
			t.Errorf("POST merge on GitLab = %v, want merged", got)
		}
		var merges []gitlabtest.Request
		for _, r := range gl.Requests() {
			if strings.HasSuffix(r.Route, "/merge") {
				merges = append(merges, r)
			}
		}
		if len(merges) != 1 || !strings.Contains(merges[0].Body+merges[0].Query, mergeHead) {
			t.Errorf("the forge saw merges %+v, want one pinned to %s", merges, mergeHead)
		}
	})
	t.Run("a strategy is refused before any write", func(t *testing.T) {
		gl, mux := gitlabMergeForge(t, false)
		rec := sendRoute(t, mux, http.MethodPost, gitlabMergePath("15"), mergeBodyWith(`"intent":"default","strategy":"rebase"`))
		if rec.Code != http.StatusBadRequest || decodeBody(t, rec)["code"] != forgeapi.CodeStrategyNotAllowed {
			t.Errorf("POST merge with a strategy on GitLab = %d %s, want 400 %s", rec.Code, rec.Body, forgeapi.CodeStrategyNotAllowed)
		}
		for _, r := range gl.Requests() {
			if !strings.HasPrefix(r.Route, "GET ") && r.Route != "POST /graphql" {
				t.Errorf("the forge saw %s for a refused strategy, want reads only", r.Route)
			}
		}
	})
	t.Run("a train takes what the base refuses", func(t *testing.T) {
		gl, mux := gitlabMergeForge(t, true)
		got := outcomeOf(t, sendRoute(t, mux, http.MethodPost, gitlabMergePath("15"), mergeBodyWith(`"intent":"default"`)))
		if got["state"] != "routed" {
			t.Errorf("POST merge on a project with a train = %v, want routed", got)
		}
		if n := countRoutes(gl, "POST /projects/100/merge_trains/merge_requests/15"); n != 1 {
			t.Errorf("the forge saw %d train additions, want 1", n)
		}
	})
}

func countRoutes(gl *gitlabtest.Fake, route string) int {
	n := 0
	for _, r := range gl.Requests() {
		if r.Route == route {
			n++
		}
	}
	return n
}

func TestMergeRoute_GiteaSendsTheMethodAndTheBranchDeletion(t *testing.T) {
	f, toGitea := giteaFake(t)
	f.SetUser(&giteatest.User{ID: 1, Login: "bob"})
	f.AddRepo(&giteatest.Repo{ID: 100, Owner: "o", Name: "r", DefaultBranch: "main", Push: true})
	f.Pulls.Add("o/r", &giteatest.PullRequest{
		Number: 15, Title: "Ship it", State: "open", Author: "bob", HeadRef: "feat", BaseRef: "main",
		HeadSHA: mergeHead, Mergeable: true,
	})
	spec := localGiteaRecord()
	mux := repoRoutes(sourceManager(t, map[string][]forgeapi.Option{spec.WebBaseURL: {toGitea}}, spec))

	rec := sendRoute(t, mux, http.MethodPost, "/api/forges/"+strings.ReplaceAll(spec.ID, ":", "%3A")+"/repos/v1.6f2f72/prs/15/merge",
		mergeBodyWith(`"intent":"default","strategy":"rebase","delete_branch":true`))
	if got := outcomeOf(t, rec); got["state"] != "merged" {
		t.Errorf("POST merge on Gitea = %v, want merged", got)
	}
	var merge giteatest.Request
	for _, r := range f.Requests() {
		if r.Route == "POST /repos/o/r/pulls/15/merge" {
			merge = r
		}
	}
	if !strings.Contains(merge.Body, `"Do":"rebase"`) || !strings.Contains(merge.Body, `"delete_branch_after_merge":true`) ||
		!strings.Contains(merge.Body, mergeHead) {
		t.Errorf("the forge's merge body = %q, want rebase, the branch deletion and the confirmed head", merge.Body)
	}
}

func TestMergeTickets_AreBoundedAndExpire(t *testing.T) {
	tickets := newMergeTickets()
	key := func(n int) ticketKey {
		return ticketKey{conn: "github:github.com", account: "1", repo: "v1.6f2f72", pr: n}
	}
	for n := range maxTickets + 1 {
		tickets.hold(key(n), heldTicket{ticket: forgeapi.MergeTicket("t")})
	}
	if _, ok := tickets.get(key(0)); ok {
		t.Error("the oldest of maxTickets+1 held tickets is still held, want it dropped")
	}
	if _, ok := tickets.get(key(maxTickets)); !ok {
		t.Error("the newest ticket is not held")
	}
	if len(tickets.held) != maxTickets {
		t.Errorf("held tickets = %d, want %d", len(tickets.held), maxTickets)
	}

	tickets.held[key(1)] = heldTicket{at: time.Now().Add(-ticketLife - time.Minute), ticket: "old"}
	if _, ok := tickets.get(key(1)); ok {
		t.Error("a ticket past its life is still answered")
	}
	other := key(2)
	other.account = "2"
	if _, ok := tickets.get(other); ok {
		t.Error("a ticket is answered to another account")
	}
}
