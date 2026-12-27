package forges

// The mutation routes: each sends its write through the client, answers the
// row the forge answered, evicts its repository's cached lists and asks for
// an inventory cycle; a refused one does neither. Over forgeapi's fakes.

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// mutation is one mutation route on o/r, the write it sends, and whether it
// changes a forge object.
type mutation struct {
	op, tail, body, write string
	moves                 bool
}

// everyMutation is every mutation route, on the github.com row.
var everyMutation = []mutation{
	{op: "ClosePR", tail: "prs/3/close", write: "PATCH /repos/o/r/pulls/3", moves: true},
	{op: "ReopenPR", tail: "prs/3/reopen", write: "PATCH /repos/o/r/pulls/3", moves: true},
	{
		op: "MergePR", tail: "prs/3/merge", body: mergeBodyWith(`"intent":"default","strategy":"squash"`),
		write: "PUT /repos/o/r/pulls/3/merge-async", moves: true,
	},
	{
		op: "CreatePR", tail: "prs", body: `{"title":"t","source_branch":"feat/x","target_branch":"main"}`,
		write: "POST /repos/o/r/pulls", moves: true,
	},
	{op: "CreateIssue", tail: "issues", body: `{"title":"t"}`, write: "POST /repos/o/r/issues", moves: true},
	{op: "CloseIssue", tail: "issues/16/close", write: "PATCH /repos/o/r/issues/16", moves: true},
	{op: "CreateRelease", tail: "releases", body: `{"tag_name":"v1"}`, write: "POST /repos/o/r/releases", moves: true},
	{op: "RerunFailedChecks", tail: "prs/3/rerun?head_sha=" + mergeHead, write: "POST /repos/o/r/actions/runs/9/rerun-failed-jobs"},
}

// mutableRepo gives f's o/r what every mutation acts on: #3 mergeable at
// mergeHead, its failed run 9, issue #16, and the branches a new pull request
// joins.
func mutableRepo(f *githubtest.Fake) {
	mergeablePull(f, 3, false)
	now := time.Now()
	f.Issues.Add("o/r", &githubtest.Issue{
		ID: 116, Number: 16, Title: "Broken", State: "open", Author: "bob",
		AuthorType: "User", CreatedAt: now, UpdatedAt: now,
	})
	f.Actions.AddRun(&githubtest.WorkflowRun{
		ID: 9, Repo: "o/r", HeadSHA: mergeHead, Status: "completed",
		Conclusion: "failure", Event: "pull_request",
	})
	f.Commits.Add("o/r", &githubtest.Commit{SHA: strings.Repeat("c", 40), Branches: []string{"feat/x"}})
	f.Commits.Add("o/r", &githubtest.Commit{SHA: strings.Repeat("d", 40), Branches: []string{"main"}})
}

// mutationForge is a github.com fake holding mutableRepo's o/r and the
// routes, with a poller whose gate is closed, so a sweep reads only when
// something asked for a cycle.
func mutationForge(t *testing.T) (*githubtest.Fake, *http.ServeMux, *PRStatusPoller, *heldSource) {
	t.Helper()
	f := testGitHub(t)
	routeRepo(f)
	mutableRepo(f)
	src := newHeldSource(false)
	p := NewPRStatusPoller(src, &fakeNotifier{}, (&fakeGate{}).Open)
	return f, inventoryRoutes(sourceManager(t, onGitHub(reach(f)), githubRecord()), p), p, src
}

func TestMutationRoutes_SendTheirWriteAndAnswerTheRow(t *testing.T) {
	for _, m := range everyMutation {
		t.Run(m.op, func(t *testing.T) {
			f, mux, _, _ := mutationForge(t)
			rec := sendRoute(t, mux, http.MethodPost, githubRepoPath("v1.6f2f72", m.tail), m.body)
			if rec.Code != http.StatusOK {
				t.Fatalf("POST %s = %d %s, want 200", m.tail, rec.Code, rec.Body)
			}
			if n := sentTo(f, m.write); n != 1 {
				t.Errorf("POST %s sent %d of %s, want 1", m.tail, n, m.write)
			}
		})
	}
}

func TestCloseReopenRoutes_AnswerTheForgesRow(t *testing.T) {
	for verb, want := range map[string]string{"close": "closed", "reopen": "open"} {
		t.Run(verb, func(t *testing.T) {
			f, mux, _, _ := mutationForge(t)
			rec := sendRoute(t, mux, http.MethodPost, githubRepoPath("v1.6f2f72", "prs/3/"+verb), "")
			body, _ := decodeBody(t, rec)["pr"].(map[string]any)
			if rec.Code != http.StatusOK || body["number"] != float64(3) || body["state"] != want ||
				body["repo_id"] != "v1.6f2f72" || body["head_sha"] != mergeHead {
				t.Errorf("POST prs/3/%s = %d %v, want #3 %s in v1.6f2f72 at %s", verb, rec.Code, body, want, mergeHead)
			}
			if w := writes(f); len(w) != 1 || w[0].Body != `{"state":"`+want+`"}` {
				t.Errorf("the forge saw writes %+v, want one setting state %s", w, want)
			}
		})
	}

	t.Run("refusals reach nothing", func(t *testing.T) {
		f, mux, _, _ := mutationForge(t)
		sent := len(f.Requests())
		for _, method := range []string{http.MethodGet, http.MethodPut} {
			rec := sendRoute(t, mux, method, githubRepoPath("v1.6f2f72", "prs/3/close"), "")
			if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodPost {
				t.Errorf("%s prs/3/close = %d Allow %q, want 405 Allow POST", method, rec.Code, rec.Header().Get("Allow"))
			}
		}
		if rec := sendRoute(t, mux, http.MethodPost, githubRepoPath("v1.6f2f72", "prs/3/detonate"), ""); rec.Code != http.StatusNotFound {
			t.Errorf("POST prs/3/detonate = %d %s, want 404", rec.Code, rec.Body)
		}
		if rec := sendRoute(t, mux, http.MethodPost, githubRepoPath("v1.6f2f72", "prs/three/close"), ""); rec.Code != http.StatusBadRequest {
			t.Errorf("POST prs/three/close = %d %s, want 400", rec.Code, rec.Body)
		}
		if n := len(f.Requests()) - sent; n != 0 {
			t.Errorf("the forge saw %d requests for refused requests, want none", n)
		}
	})
}

func TestRerunRoute_PinTravels(t *testing.T) {
	t.Run("the head the row displayed", func(t *testing.T) {
		f, mux, _, _ := mutationForge(t)
		rec := sendRoute(t, mux, http.MethodPost, githubRepoPath("v1.6f2f72", "prs/3/rerun?head_sha="+mergeHead), "")
		if rec.Code != http.StatusOK || decodeBody(t, rec)["ok"] != true {
			t.Fatalf("POST prs/3/rerun = %d %s, want 200 {ok: true}", rec.Code, rec.Body)
		}
		var runs []string
		for _, r := range f.Requests() {
			if r.Route == "GET /repos/o/r/actions/runs" {
				runs = append(runs, r.Query)
			}
		}
		if len(runs) != 1 || !strings.Contains(runs[0], "head_sha="+mergeHead) {
			t.Errorf("the library read runs %q, want those at the pinned head", runs)
		}
	})
	t.Run("a malformed pin is the library's refusal", func(t *testing.T) {
		f, mux, _, _ := mutationForge(t)
		sent := len(f.Requests())
		rec := sendRoute(t, mux, http.MethodPost, githubRepoPath("v1.6f2f72", "prs/3/rerun?head_sha=abc1234%3Brm"), "")
		if body := decodeBody(t, rec); rec.Code != http.StatusBadRequest || body["code"] != forgeapi.CodeRefInvalid {
			t.Errorf("POST prs/3/rerun?head_sha=abc1234;rm = %d %s, want 400 %s", rec.Code, rec.Body, forgeapi.CodeRefInvalid)
		}
		if n := len(f.Requests()) - sent; n != 0 {
			t.Errorf("the forge saw %d requests for a refused pin, want none", n)
		}
	})
}

func TestCreatePRRoute_AnswersTheNewRow(t *testing.T) {
	const create = `{"title":"Add x","body":"Why.","source_branch":"feat/x","target_branch":"main","draft":true}`
	f, mux, _, _ := mutationForge(t)
	rec := sendRoute(t, mux, http.MethodPost, githubRepoPath("v1.6f2f72", "prs"), create)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST prs = %d %s, want 200", rec.Code, rec.Body)
	}
	body := decodeBody(t, rec)
	// GitHub numbers pull requests and issues in one sequence: #16 is the issue.
	if body["number"] != float64(17) || body["repo_id"] != "v1.6f2f72" || body["title"] != "Add x" ||
		body["source_branch"] != "feat/x" || body["draft"] != true || body["state"] != "open" {
		t.Errorf("POST prs answered %v, want the new row #17 in v1.6f2f72", body)
	}
	if action, ok := body["action"].(map[string]any); !ok || action["checks"] == nil {
		t.Errorf("POST prs action = %v, want the row's action state", body["action"])
	}
	if w := writes(f); len(w) != 1 || !strings.Contains(w[0].Body, `"head":"feat/x"`) || !strings.Contains(w[0].Body, `"draft":true`) {
		t.Errorf("the forge saw writes %+v, want one creation from feat/x as a draft", w)
	}

	if rec := sendRoute(t, mux, http.MethodPost, githubRepoPath("v1.6f2f72", "prs"), `{"title":`); rec.Code != http.StatusBadRequest {
		t.Errorf("POST prs with a truncated body = %d %s, want 400", rec.Code, rec.Body)
	}
	if w := writes(f); len(w) != 1 {
		t.Errorf("the forge saw %d writes after a truncated body, want the one before it", len(w))
	}
}

func TestIssueAndReleaseMutations_AnswerTheForgesRow(t *testing.T) {
	f, mux, _, _ := mutationForge(t)
	rec := sendRoute(t, mux, http.MethodPost, githubRepoPath("v1.6f2f72", "issues"), `{"title":"Broken","body":"It is.","labels":["bug"]}`)
	if body := decodeBody(t, rec); rec.Code != http.StatusOK || body["title"] != "Broken" || body["state"] != "open" ||
		!slices.Equal(anyStrings(body["labels"]), []string{"bug"}) {
		t.Errorf("POST issues = %d %v, want the new issue open labelled bug", rec.Code, body)
	}
	rec = sendRoute(t, mux, http.MethodPost, githubRepoPath("v1.6f2f72", "issues/16/close"), "")
	if body := decodeBody(t, rec); rec.Code != http.StatusOK || body["number"] != float64(16) || body["state"] != "closed" {
		t.Errorf("POST issues/16/close = %d %v, want #16 closed", rec.Code, body)
	}
	rec = sendRoute(t, mux, http.MethodPost, githubRepoPath("v1.6f2f72", "releases"),
		`{"tag_name":"v1.0.0","name":"One","body":"Notes.","target":"main","draft":true,"prerelease":true}`)
	if body := decodeBody(t, rec); rec.Code != http.StatusOK || body["tag_name"] != "v1.0.0" || body["draft"] != true ||
		body["url"] != "https://github.com/o/r/releases/tag/v1.0.0" {
		t.Errorf("POST releases = %d %v, want the cut release v1.0.0", rec.Code, body)
	}
	if n := sentTo(f, "POST /repos/o/r/releases"); n != 1 || !strings.Contains(writes(f)[2].Body, `"target_commitish":"main"`) {
		t.Errorf("the forge saw %d release cuts (%+v), want one targeting main", n, writes(f))
	}

	sent := len(f.Requests())
	rec = sendRoute(t, mux, http.MethodGet, githubRepoPath("v1.6f2f72", "issues/16/close"), "")
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodPost {
		t.Errorf("GET issues/16/close = %d Allow %q, want 405 Allow POST", rec.Code, rec.Header().Get("Allow"))
	}
	for path, want := range map[string]int{"issues/16/reopen": http.StatusNotFound, "issues/x/close": http.StatusBadRequest} {
		if rec := sendRoute(t, mux, http.MethodPost, githubRepoPath("v1.6f2f72", path), ""); rec.Code != want {
			t.Errorf("POST %s = %d %s, want %d", path, rec.Code, rec.Body, want)
		}
	}
	for tail, body := range map[string]string{"issues": `["title"]`, "releases": `{"tag_name":`} {
		if rec := sendRoute(t, mux, http.MethodPost, githubRepoPath("v1.6f2f72", tail), body); rec.Code != http.StatusBadRequest {
			t.Errorf("POST %s with body %s = %d %s, want 400", tail, body, rec.Code, rec.Body)
		}
	}
	if n := len(f.Requests()) - sent; n != 0 {
		t.Errorf("the forge saw %d requests for refused requests, want none", n)
	}
}

func anyStrings(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, x := range list {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

func TestMutationRoutes_GitLab(t *testing.T) {
	gl, mux := gitlabMergeForge(t, false)
	gl.MergeRequests.Add(100, &gitlabtest.MergeRequest{
		IID: 3, Title: "Seed", State: "opened", Author: "bob", SourceBranch: "feat/x", TargetBranch: "main",
		HeadSHA: mergeHead, DetailedMergeStatus: "MERGEABLE", Mergeable: true,
	})
	path := func(tail string) string { return "/api/forges/gitlab%3Agitlab.com/repos/v1.6f2f72/" + tail }
	for verb, want := range map[string]string{"close": "closed", "reopen": "open"} {
		rec := sendRoute(t, mux, http.MethodPost, path("prs/3/"+verb), "")
		if body, _ := decodeBody(t, rec)["pr"].(map[string]any); rec.Code != http.StatusOK || body["state"] != want || body["number"] != float64(3) {
			t.Errorf("POST prs/3/%s on GitLab = %d %v, want !3 %s", verb, rec.Code, body, want)
		}
	}
	rec := sendRoute(t, mux, http.MethodPost, path("issues"), `{"title":"Broken","labels":["bug"]}`)
	if body := decodeBody(t, rec); rec.Code != http.StatusOK || body["title"] != "Broken" || body["state"] != "open" {
		t.Errorf("POST issues on GitLab = %d %v, want the new issue open", rec.Code, body)
	}
	if n := countRoutes(gl, "PUT /projects/o%2Fr/merge_requests/3"); n != 2 {
		t.Errorf("the forge saw %d merge request updates, want the close and the reopen", n)
	}
}

// A mutation of one repository evicts its cached lists, and a re-run, which
// changes no forge object, keeps them.
func TestMutation_EvictsItsRepositorysLists(t *testing.T) {
	for _, m := range everyMutation {
		t.Run(m.op, func(t *testing.T) {
			f, mux, _, _ := mutationForge(t)
			prs := githubRepoPath("v1.6f2f72", "prs")
			if rec := getRoute(t, mux, prs); rec.Code != http.StatusOK {
				t.Fatalf("Setup: GET %s = %d %s", prs, rec.Code, rec.Body)
			}
			if rec := sendRoute(t, mux, http.MethodPost, githubRepoPath("v1.6f2f72", m.tail), m.body); rec.Code != http.StatusOK {
				t.Fatalf("POST %s = %d %s, want 200", m.tail, rec.Code, rec.Body)
			}
			if rec := getRoute(t, mux, prs); rec.Code != http.StatusOK {
				t.Fatalf("GET %s after %s = %d %s", prs, m.op, rec.Code, rec.Body)
			}
			want := 1
			if m.moves {
				want = 2
			}
			if got := len(documents(t, f, "PRList")); got != want {
				t.Errorf("the list was read %d times across %s, want %d", got, m.op, want)
			}
		})
	}
}

func TestMutation_AsksForAnInventoryCycle(t *testing.T) {
	for _, m := range everyMutation {
		t.Run(m.op, func(t *testing.T) {
			_, mux, p, src := mutationForge(t)
			p.sweep(t.Context())
			if got := src.reads(); len(got) != 0 {
				t.Fatalf("Setup: a closed-gate sweep with nothing asked read %v, want nothing", got)
			}
			rec := sendRoute(t, mux, http.MethodPost, githubRepoPath("v1.6f2f72", m.tail), m.body)
			if rec.Code != http.StatusOK {
				t.Fatalf("POST %s = %d %s, want 200", m.tail, rec.Code, rec.Body)
			}
			p.sweep(t.Context())
			if got := src.reads(); !slices.Equal(got, []bool{true}) {
				t.Errorf("the closed-gate sweep after %s read %v, want one present read: the mutation asks for a cycle", m.op, got)
			}
			if id, ok := decodeBody(t, rec)["cycle_id"]; ok && (id != "1" || cycleOf(p, testConn.ID) != "1") {
				t.Errorf("POST %s answered cycle_id %v and the next cycle was %q, want both 1", m.tail, id, cycleOf(p, testConn.ID))
			}
		})
	}
}

func TestMutation_DuringACycleAsksForTheNext(t *testing.T) {
	f := testGitHub(t)
	routeRepo(f)
	mutableRepo(f)
	src := newHeldSource(true)
	p := NewPRStatusPoller(src, &fakeNotifier{}, (&fakeGate{}).Open)
	mux := inventoryRoutes(sourceManager(t, onGitHub(reach(f)), githubRecord()), p)
	if id := pressRefresh(t, mux); id != "1" {
		t.Fatalf("Setup: the press answered cycle %q, want 1", id)
	}
	swept := make(chan struct{})
	go func() {
		p.sweep(t.Context())
		close(swept)
	}()
	waitFor(t, "cycle 1 to start its read", func() bool { return len(src.reads()) == 1 })

	rec := sendRoute(t, mux, http.MethodPost, githubRepoPath("v1.6f2f72", "prs/3/close"), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST prs/3/close = %d %s, want 200", rec.Code, rec.Body)
	}
	if got := decodeBody(t, rec)["cycle_id"]; got != "2" {
		t.Errorf("the close during cycle 1 answered cycle_id %v, want 2: cycle 1 may have read the row before it", got)
	}
	close(src.release)
	<-swept
	p.sweep(t.Context())

	if got := src.reads(); !slices.Equal(got, []bool{true, true}) || cycleOf(p, testConn.ID) != "2" {
		t.Errorf("reads %v, entry from cycle %q; want two present reads and the entry from cycle 2", got, cycleOf(p, testConn.ID))
	}
}

// A mutation the forge refuses answers the error envelope alone, evicts
// nothing and asks for no cycle.
func TestMutation_AFailedMutationEvictsAndAsksNothing(t *testing.T) {
	for _, m := range everyMutation {
		t.Run(m.op, func(t *testing.T) {
			f, mux, p, src := mutationForge(t)
			f.Answer(m.write, http.StatusTooManyRequests, http.Header{"Retry-After": {"90"}}, `{"message":"secondary rate limit"}`)
			prs := githubRepoPath("v1.6f2f72", "prs")
			if rec := getRoute(t, mux, prs); rec.Code != http.StatusOK {
				t.Fatalf("Setup: GET %s = %d %s", prs, rec.Code, rec.Body)
			}
			rec := sendRoute(t, mux, http.MethodPost, githubRepoPath("v1.6f2f72", m.tail), m.body)
			body := decodeBody(t, rec)
			if rec.Code != http.StatusTooManyRequests || body["kind"] != "rate_limited" || rec.Header().Get("Retry-After") != "90" {
				t.Errorf("POST %s refused 429 = %d %s Retry-After %q, want 429 rate_limited with Retry-After 90",
					m.tail, rec.Code, rec.Body, rec.Header().Get("Retry-After"))
			}
			for _, key := range []string{"pr", "number", "tag_name", "ok", "outcome", "cycle_id"} {
				if v, ok := body[key]; ok {
					t.Errorf("%s failed and still answered %s %v, want the envelope alone", m.op, key, v)
				}
			}
			if rec := getRoute(t, mux, prs); rec.Code != http.StatusOK || len(documents(t, f, "PRList")) != 1 {
				t.Errorf("GET %s after a refused %s = %d after %d lists, want 200 after 1", prs, m.op, rec.Code, len(documents(t, f, "PRList")))
			}
			p.sweep(t.Context())
			if got := src.reads(); len(got) != 0 {
				t.Errorf("the closed-gate sweep after a refused %s read %v, want nothing", m.op, got)
			}
		})
	}
}

// A mutation through an id that is not the canonical encoding is refused, so it
// neither reaches the library nor evicts the canonical entry.
func TestMutation_ThroughANonCanonicalIDIsRefused(t *testing.T) {
	for name, seg := range map[string]string{"upper-case hex": "v1.6F2F72", "a mixed-case selector": "v1.4f2f52"} {
		t.Run(name, func(t *testing.T) {
			f, mux, _, _ := mutationForge(t)
			prs := githubRepoPath("v1.6f2f72", "prs")
			if rec := getRoute(t, mux, prs); rec.Code != http.StatusOK {
				t.Fatalf("Setup: GET %s = %d %s", prs, rec.Code, rec.Body)
			}
			rec := sendRoute(t, mux, http.MethodPost, githubRepoPath(seg, "prs/3/close"), "")
			if rec.Code != http.StatusBadRequest || decodeBody(t, rec)["code"] != forgeapi.CodeRepoRefInvalid {
				t.Errorf("POST close through %s = %d %s, want 400 %s", seg, rec.Code, rec.Body, forgeapi.CodeRepoRefInvalid)
			}
			if rec := getRoute(t, mux, prs); rec.Code != http.StatusOK || len(documents(t, f, "PRList")) != 1 || len(writes(f)) != 0 {
				t.Errorf("GET %s after a refused close = %d after %d lists and writes %+v, want 200 after 1 and none",
					prs, rec.Code, len(documents(t, f, "PRList")), writes(f))
			}
		})
	}
}
