package forges

// The merge route and the read after it: what the person confirmed reaches the client as it stands, and the client's
// answer or refusal reaches the page. merge_test.go has the ways of merging against the library's stand-ins.

import (
	"context"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

const mergeHead = "aaaa1111bbbb2222cccc3333dddd4444eeee5555"

// mergeSite records every merge and what is read after one, and answers what it holds.
type mergeSite struct {
	site
	err       error
	targetErr error
	status    forgeapi.MergeStatus
	target    mergeTarget
	answer    mergeAnswer
	// ends are what MergeEnd answers in turn, and asked the tickets it was asked with.
	ends      []mergeAnswer
	asked     []forgeapi.MergeTicket
	requests  []confirmed
	repos     []forgeapi.RepoRef
	prs       []forgeapi.PRRef
	statusPRs []forgeapi.PRRef
	forgeIDs  []int64
	targets   int
	mu        sync.Mutex
}

func (*mergeSite) Close() {}

func (c *mergeSite) Merge(_ context.Context, repo forgeapi.RepoRef, pr forgeapi.PRRef, req *confirmed) (mergeAnswer, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.requests = append(c.requests, *req)
	c.repos = append(c.repos, repo)
	c.prs = append(c.prs, pr)
	return c.answer, c.err
}

func (c *mergeSite) MergeEnd(_ context.Context, _ forgeapi.RepoRef, _ forgeapi.PRRef, _ int64, t forgeapi.MergeTicket) (mergeAnswer, error) {
	c.asked = append(c.asked, t)
	end := c.ends[0]
	c.ends = c.ends[1:]
	return end, nil
}

func (c *mergeSite) MergeStatus(_ context.Context, repo forgeapi.RepoRef, pr forgeapi.PRRef, forgeID int64) (forgeapi.MergeStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.repos = append(c.repos, repo)
	c.statusPRs = append(c.statusPRs, pr)
	c.forgeIDs = append(c.forgeIDs, forgeID)
	return c.status, c.err
}

func (c *mergeSite) MergeTarget(context.Context, forgeapi.RepoRef, forgeapi.PRRef) (mergeTarget, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.targets++
	return c.target, c.targetErr
}

func (c *mergeSite) merges() []confirmed {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.requests)
}

// mergeRow is a repository of a connection, and what its routes and the library call it.
type mergeRow struct {
	rec    spec
	repoID string
	family forgeapi.Family
	sel    string
}

func githubMergeRow() mergeRow {
	return mergeRow{rec: githubRecord(), repoID: "v1.6f2f72", family: forgeapi.FamilyGitHub, sel: "o/r"}
}

func gitlabMergeRow() mergeRow {
	return mergeRow{
		rec: gitlabRecord(), repoID: "v1.666f7267656170692d6c6976652f6e65737465642f73616e64626f78",
		family: forgeapi.FamilyGitLab, sel: "forgeapi-live/nested/sandbox",
	}
}

func giteaMergeRow() mergeRow {
	return mergeRow{rec: localGiteaRecord(), repoID: "v1.6f2f72", family: forgeapi.FamilyGitea, sel: "o/r"}
}

func codebergMergeRow() mergeRow {
	return mergeRow{rec: codebergRecord(), repoID: "v1.6f2f72", family: forgeapi.FamilyGitea, sel: "o/r"}
}

func (row mergeRow) repoPath(tail string) string {
	return "/api/forges/" + url.PathEscape(row.rec.ID) + "/repos/" + row.repoID + "/" + tail
}

func (row mergeRow) mergePath(n string) string { return row.repoPath("prs/" + n + "/merge") }

func (row mergeRow) decoded() forgeapi.RepoRef {
	return forgeapi.RepoRef{ID: row.repoID, Family: row.family, Selector: row.sel, DisplayPath: row.sel}
}

func mergeMux(t *testing.T, row mergeRow, core site) *http.ServeMux {
	t.Helper()
	return repoRoutes(recordManagerFor(t, row.rec, core))
}

func TestMergeRoute_EveryConfirmedValueReachesTheClient(t *testing.T) {
	const pins = `"head_sha":"` + mergeHead + `","target_branch":"main","repo_forge_id":42`
	pinned := func(r forgeapi.MergeRequest) forgeapi.MergeRequest {
		r.HeadSHA, r.BaseRef, r.RepoForgeID = mergeHead, "main", 42
		return r
	}
	cases := []struct {
		row  mergeRow
		want confirmed
		name string
		body string
	}{
		{
			name: "GitHub squash names the family spelling", row: githubMergeRow(),
			body: `{"intent":"default","strategy":"squash","merge_path":"direct",` + pins + `}`,
			want: confirmed{path: "direct", MergeRequest: pinned(forgeapi.MergeRequest{Strategy: "squash"})},
		},
		{
			name: "GitHub carries an intent beside its strategy", row: githubMergeRow(),
			body: `{"intent":"no_squash","strategy":"merge","merge_path":"direct",` + pins + `}`,
			want: confirmed{path: "direct", MergeRequest: pinned(forgeapi.MergeRequest{Intent: forgeapi.IntentNoSquash, Strategy: "merge"})},
		},
		{
			name: "Gitea rebase and the branch deletion", row: giteaMergeRow(),
			body: `{"intent":"default","strategy":"rebase","merge_path":"direct","delete_branch":true,` + pins + `}`,
			want: confirmed{path: "direct", MergeRequest: pinned(forgeapi.MergeRequest{Strategy: "rebase", DeleteBranch: true})},
		},
		{
			name: "Codeberg squash", row: codebergMergeRow(),
			body: `{"intent":"default","strategy":"squash","merge_path":"direct",` + pins + `}`,
			want: confirmed{path: "direct", MergeRequest: pinned(forgeapi.MergeRequest{Strategy: "squash"})},
		},
		{
			name: "GitLab squash is the intent", row: gitlabMergeRow(),
			body: `{"intent":"squash","merge_path":"direct",` + pins + `}`,
			want: confirmed{path: "direct", MergeRequest: pinned(forgeapi.MergeRequest{Intent: forgeapi.IntentSquash})},
		},
		{
			name: "GitHub's queue, told that later pushes go with it", row: githubMergeRow(),
			body: `{"intent":"default","merge_path":"queue","auto":true,"latest_head":true,` + pins + `}`,
			want: confirmed{path: "queue", MergeRequest: pinned(forgeapi.MergeRequest{AutoMerge: true, ArmLatestHead: true})},
		},
		{
			name: "an auto-merge into GitHub's queue, with the method for the day it is gone", row: githubMergeRow(),
			body: `{"intent":"default","strategy":"squash","merge_path":"queue","auto":true,` + pins + `}`,
			want: confirmed{path: "queue", MergeRequest: pinned(forgeapi.MergeRequest{Strategy: "squash", AutoMerge: true})},
		},
		{
			name: "a way that could not be read, which the site's own rules decide", row: gitlabMergeRow(),
			body: `{"intent":"squash","merge_path":"unknown",` + pins + `}`,
			want: confirmed{path: "unknown", MergeRequest: pinned(forgeapi.MergeRequest{Intent: forgeapi.IntentSquash})},
		},
		{
			name: "GitLab's train", row: gitlabMergeRow(),
			body: `{"intent":"no_squash","merge_path":"queue","auto":true,` + pins + `}`,
			want: confirmed{path: "queue", MergeRequest: pinned(forgeapi.MergeRequest{Intent: forgeapi.IntentNoSquash, AutoMerge: true})},
		},
		{
			name: "a stack, with every pull request below it", row: githubMergeRow(),
			body: `{"intent":"default","strategy":"squash","merge_path":"stack",` + pins + `,` +
				`"stack":{"trunk":"main","merges_with":[3,4],"heads":["aaa","bbb"],"readable":true}}`,
			want: confirmed{
				path:         "stack",
				stack:        &PRStack{Trunk: "main", MergesWith: []int{3, 4}, Heads: []string{"aaa", "bbb"}, Readable: true},
				MergeRequest: pinned(forgeapi.MergeRequest{Strategy: "squash"}),
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			core := &mergeSite{answer: mergeAnswer{state: "merged", place: noPlace}}
			mux := mergeMux(t, tc.row, core)

			rec := sendRoute(t, mux, http.MethodPost, tc.row.mergePath("15"), tc.body)
			if rec.Code != http.StatusOK {
				t.Fatalf("POST merge %s = %d %s, want 200", tc.body, rec.Code, rec.Body)
			}
			if got := core.merges(); !reflect.DeepEqual(got, []confirmed{tc.want}) {
				t.Errorf("POST merge %s reached the client as %+v, want [%+v]", tc.body, got, tc.want)
			}
			if want := []forgeapi.RepoRef{tc.row.decoded()}; !reflect.DeepEqual(core.repos, want) || !slices.Equal(core.prs, []forgeapi.PRRef{{Number: 15}}) {
				t.Errorf("the client merged %+v in %+v, want #15 in %+v", core.prs, core.repos, want)
			}
		})
	}
}

func TestMergeRoute_AnswersTheOutcome(t *testing.T) {
	cases := []struct {
		want   map[string]any
		name   string
		answer mergeAnswer
	}{
		{
			name: "merged", answer: mergeAnswer{state: "merged", place: noPlace},
			want: map[string]any{"state": "merged", "queue_state": "none", "queue_position": float64(-1)},
		},
		{
			name: "enqueued carries its place", answer: mergeAnswer{state: enqueued, place: queuePlace{state: "waiting", position: 3}},
			want: map[string]any{"state": "enqueued", "queue_state": "waiting", "queue_position": float64(3)},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mux := mergeMux(t, githubMergeRow(), &mergeSite{answer: tc.answer})

			rec := sendRoute(t, mux, http.MethodPost, githubMergeRow().mergePath("15"),
				`{"intent":"default","strategy":"squash","merge_path":"direct","head_sha":"`+mergeHead+`"}`)
			if rec.Code != http.StatusOK {
				t.Fatalf("POST merge = %d %s, want 200", rec.Code, rec.Body)
			}
			if body := decodeBody(t, rec); !reflect.DeepEqual(body["outcome"], tc.want) {
				t.Errorf("POST merge answered %v, want outcome %v", body, tc.want)
			}
		})
	}
}

// The library says why nothing merged either as an error or beside the outcome; both are the route's error, or the page
// would take a refused merge for one that waits.
func TestMergeRoute_ARefusalIsTheErrorEnvelope(t *testing.T) {
	refusal := &forgeapi.Error{Op: "MergePR", Code: forgeapi.CodeNotMergeable, Kind: forgeapi.KindNotMergeable, Message: "checks are failing"}
	unknown := &forgeapi.Error{Op: "MergePR", Code: forgeapi.CodeOutcomeUnknown, Kind: forgeapi.KindTransient, Message: "the answer was lost"}
	cases := map[string]struct {
		core   *mergeSite
		code   string
		kind   string
		status int
	}{
		"an error": {
			core: &mergeSite{err: refusal}, status: http.StatusConflict, code: forgeapi.CodeNotMergeable, kind: "not_mergeable",
		},
		"a refusal beside the outcome": {
			core:   &mergeSite{answer: mergeAnswer{refusal: refusal, state: "refused", place: noPlace}},
			status: http.StatusConflict, code: forgeapi.CodeNotMergeable, kind: "not_mergeable",
		},
		"nobody knows": {
			core:   &mergeSite{answer: mergeAnswer{refusal: unknown, state: placeUnknown, place: noPlace}},
			status: http.StatusServiceUnavailable, code: forgeapi.CodeOutcomeUnknown, kind: "transient",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			mux := mergeMux(t, githubMergeRow(), tc.core)
			rec := sendRoute(t, mux, http.MethodPost, githubMergeRow().mergePath("15"),
				`{"intent":"default","strategy":"squash","merge_path":"direct","head_sha":"`+mergeHead+`"}`)
			body := decodeBody(t, rec)
			if rec.Code != tc.status || body["code"] != tc.code || body["kind"] != tc.kind {
				t.Errorf("POST merge = %d %s, want %d %s kind %s", rec.Code, rec.Body, tc.status, tc.code, tc.kind)
			}
			if _, ok := body["outcome"]; ok {
				t.Errorf("a refused merge answered an outcome %v, want the envelope alone", body["outcome"])
			}
		})
	}
}

func TestMergeRoute_MalformedBodyIs400(t *testing.T) {
	for name, body := range map[string]string{
		"not JSON":        `intent=squash`,
		"no intent":       `{"strategy":"squash","head_sha":"` + mergeHead + `"}`,
		"empty intent":    `{"intent":"","strategy":"squash","head_sha":"` + mergeHead + `"}`,
		"unknown intent":  `{"intent":"rebase","head_sha":"` + mergeHead + `"}`,
		"auto not a bool": `{"intent":"default","strategy":"squash","head_sha":"` + mergeHead + `","auto":"1"}`,
	} {
		t.Run(name, func(t *testing.T) {
			core := &mergeSite{answer: mergeAnswer{state: "merged", place: noPlace}}
			mux := mergeMux(t, githubMergeRow(), core)

			rec := sendRoute(t, mux, http.MethodPost, githubMergeRow().mergePath("15"), body)
			if got := decodeBody(t, rec); rec.Code != http.StatusBadRequest || got["code"] != "merge_invalid" {
				t.Errorf("POST merge %s = %d %s, want 400 merge_invalid", body, rec.Code, rec.Body)
			}
			if got := core.merges(); len(got) != 0 {
				t.Errorf("the client was asked to merge %+v on a malformed body, want nothing", got)
			}
		})
	}

	t.Run("not a number", func(t *testing.T) {
		core := &mergeSite{}
		mux := mergeMux(t, githubMergeRow(), core)
		rec := sendRoute(t, mux, http.MethodPost, githubMergeRow().mergePath("seven"),
			`{"intent":"default","strategy":"squash","head_sha":"`+mergeHead+`"}`)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("POST prs/seven/merge = %d %s, want 400", rec.Code, rec.Body)
		}
		if got := core.merges(); len(got) != 0 {
			t.Errorf("the client was asked to merge %+v for a malformed number, want nothing", got)
		}
	})
}

// A merge confirmed while one account was signed in is not made as the one that took its place meanwhile.
func TestMergeRoute_AnotherAccountMeanwhileMergesNothing(t *testing.T) {
	core := &mergeSite{}
	mux := mergeMux(t, githubMergeRow(), core)
	const body = `{"intent":"default","strategy":"squash","head_sha":"` + mergeHead + `","target_branch":"main","repo_forge_id":42,"merge_path":"direct"}`
	for _, op := range []string{"merge", "close", "rerun"} {
		rec := sendRoute(t, mux, http.MethodPost, githubMergeRow().repoPath("prs/15/"+op)+"?account=the-one-before", body)
		if got := decodeBody(t, rec); rec.Code != http.StatusConflict || got["code"] != codeAccountChanged {
			t.Errorf("POST %s = %d %v, want 409 %s", op, rec.Code, got, codeAccountChanged)
		}
	}
	if got := core.merges(); len(got) != 0 {
		t.Fatalf("the client was asked to merge %+v, want nothing", got)
	}
	account := githubRecord().SignIn
	if rec := sendRoute(t, mux, http.MethodPost, githubMergeRow().mergePath("15")+"?account="+account, body); rec.Code != http.StatusOK {
		t.Errorf("POST merge as the account of the row = %d %s, want it merged", rec.Code, rec.Body)
	}
}

// What a queue or a stack would drop in silence is refused, and so is a way that nobody knows.
func TestMergeRoute_ChoicesThatOnlyADirectMergeHas(t *testing.T) {
	core := &mergeSite{}
	mux := mergeMux(t, githubMergeRow(), core)
	for _, extra := range []string{
		`"merge_path":"queue","strategy":"squash"`, `"merge_path":"queue","delete_branch":true`, `"merge_path":"stack","delete_branch":true`,
		`"merge_path":"que","strategy":"squash"`,
	} {
		rec := sendRoute(t, mux, http.MethodPost, githubMergeRow().mergePath("15"),
			`{"intent":"default","head_sha":"`+mergeHead+`","target_branch":"main","repo_forge_id":42,`+extra+`}`)
		if got := decodeBody(t, rec); rec.Code != http.StatusBadRequest || got["code"] != codeMergeInvalid {
			t.Errorf("POST merge with %s = %d %v, want 400 %s", extra, rec.Code, got, codeMergeInvalid)
		}
	}
	if got := core.merges(); len(got) != 0 {
		t.Errorf("the client was asked to merge %+v, want nothing", got)
	}
}

// The library tells a lost answer to a merge as its refusal too. The rows are read again then.
func TestMergeRoute_ALostAnswerInARefusalReadsTheListAgain(t *testing.T) {
	const body = `{"intent":"default","strategy":"squash","head_sha":"` + mergeHead + `","target_branch":"main","repo_forge_id":42,"merge_path":"direct"}`
	for code, want := range map[string]bool{forgeapi.CodeOutcomeUnknown: true, forgeapi.CodePRNotFound: false} {
		core := &mergeSite{answer: mergeAnswer{refusal: &forgeapi.Error{Op: "MergePR", Code: code, Kind: forgeapi.KindTransient, Message: "no answer"}}}
		mux, p, _ := cycleMux(t, githubMergeRow(), core)
		if got := decodeBody(t, sendRoute(t, mux, http.MethodPost, githubMergeRow().mergePath("15"), body)); got["code"] != code {
			t.Errorf("POST merge = %v, want the code %s", got, code)
		}
		if p.cycles.asked != want {
			t.Errorf("%s: asked to read the list again = %v, want %v", code, p.cycles.asked, want)
		}
	}
}

// GitHub takes a merge and can give it up a moment later. Each read after that says why, and the site is asked no more. The
// next try begins anew.
func TestMergeRoute_TellsWhyAnAcceptedMergeDidNotHappen(t *testing.T) {
	const body = `{"intent":"default","strategy":"squash","head_sha":"` + mergeHead + `","target_branch":"main","repo_forge_id":42,"merge_path":"direct"}`
	core := &mergeSite{
		answer: mergeAnswer{state: "accepted", place: noPlace, ticket: "first"},
		status: forgeapi.MergeStatus{State: forgeapi.PRStateOpen},
		ends: []mergeAnswer{
			{state: "accepted", ticket: "second"},
			{state: "refused", refusal: &forgeapi.Error{Code: forgeapi.CodeMergeRefused, Message: "a check of the branch failed"}},
		},
	}
	mux := mergeMux(t, githubMergeRow(), core)
	read := func(n string) any {
		return decodeBody(t, getRoute(t, mux, githubMergeRow().mergePath(n)+"?merge_path=direct&repo_forge_id=42"))["refused"]
	}
	if rec := sendRoute(t, mux, http.MethodPost, githubMergeRow().mergePath("15"), body); rec.Code != http.StatusOK {
		t.Fatalf("POST merge = %d %s", rec.Code, rec.Body)
	}

	const why = "a check of the branch failed"
	got := []any{read("16"), read("15"), read("15"), read("15")}
	if want := []any{nil, nil, why, why}; !reflect.DeepEqual(got, want) {
		t.Errorf("the reads of another pull request, and of this one three times, say %v, want %v", got, want)
	}
	if want := []forgeapi.MergeTicket{"first", "second"}; !slices.Equal(core.asked, want) {
		t.Errorf("the site was asked with %q, want %q", core.asked, want)
	}

	core.answer = mergeAnswer{refusal: &forgeapi.Error{Code: forgeapi.CodeMergeRefused, Message: "the branch moved"}}
	if rec := sendRoute(t, mux, http.MethodPost, githubMergeRow().mergePath("15"), body); rec.Code == http.StatusOK {
		t.Fatalf("Setup: POST merge = %d %s, want it refused at once", rec.Code, rec.Body)
	}
	if got := read("15"); got != nil {
		t.Errorf("after the next try the read says %v, want nothing of the one before", got)
	}
}

// An answer about an older try comes late, after the next one began, and changes nothing of it.
func TestHeldMerges_ALateAnswerLeavesTheNextTryAlone(t *testing.T) {
	var h heldMerges
	h.begin("pr", "first")
	was := h.of("pr")
	h.begin("pr", "second")
	h.learn("pr", was, heldMerge{at: was.at, refused: "too late"})
	if got := h.of("pr"); got.ticket != "second" || got.refused != "" {
		t.Errorf("held = %+v, want the second try as it began", got)
	}
}

func TestHeldMerges_AnswerNothingAfterAnHour(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var h heldMerges
		h.begin("pr", "first")
		time.Sleep(askedFor + time.Second)
		if got := h.of("pr"); got != (heldMerge{}) {
			t.Errorf("held = %+v, want nothing after an hour", got)
		}
	})
}

func TestMergeStatusRoute_AnswersMergedAndItsPlace(t *testing.T) {
	waiting := mergeTarget{path: pathQueue, place: queuePlace{state: "waiting", position: 2}}
	cases := []struct {
		want      map[string]any
		targetErr error
		name      string
		query     string
		status    forgeapi.MergeStatus
		targets   int
	}{
		{
			name: "merged, with its page", query: "?merge_path=queue&repo_forge_id=42",
			status: forgeapi.MergeStatus{State: forgeapi.PRStateMerged, WebURL: "https://github.com/o/r/pull/15"},
			want:   map[string]any{"merged": "yes", "queue_state": "none", "queue_position": float64(-1), "web_url": "https://github.com/o/r/pull/15"},
		},
		{
			name: "still queued, the repository moved", query: "?merge_path=queue&repo_forge_id=42", targets: 1,
			status: forgeapi.MergeStatus{State: forgeapi.PRStateOpen, Moved: movedTo("o/r2")},
			want: map[string]any{
				"merged": "no", "queue_state": "waiting", "queue_position": float64(2),
				"successor": map[string]any{"repo_id": "v1.6f2f7232", "display_path": "o/r2"},
			},
		},
		{
			name: "a caller that names no way", query: "?repo_forge_id=42", targets: 1,
			status: forgeapi.MergeStatus{State: forgeapi.PRStateOpen},
			want:   map[string]any{"merged": "no", "queue_state": "waiting", "queue_position": float64(2)},
		},
		{
			name: "one that goes another way", query: "?merge_path=direct&repo_forge_id=42",
			status: forgeapi.MergeStatus{State: forgeapi.PRStateOpen},
			want:   map[string]any{"merged": "no", "queue_state": "unknown", "queue_position": float64(-1)},
		},
		{
			name: "a place that cannot be read", query: "?merge_path=queue&repo_forge_id=42", targets: 1, targetErr: errTransient,
			status: forgeapi.MergeStatus{State: forgeapi.PRStateOpen},
			want:   map[string]any{"merged": "no", "queue_state": "unknown", "queue_position": float64(-1)},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			core := &mergeSite{status: tc.status, target: waiting, targetErr: tc.targetErr}
			mux := mergeMux(t, githubMergeRow(), core)

			rec := getRoute(t, mux, githubMergeRow().mergePath("15")+tc.query)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET merge = %d %s, want 200", rec.Code, rec.Body)
			}
			if body := decodeBody(t, rec); !reflect.DeepEqual(body, tc.want) {
				t.Errorf("GET merge%s answered %v, want %v", tc.query, body, tc.want)
			}
			if !slices.Equal(core.statusPRs, []forgeapi.PRRef{{Number: 15}}) || !slices.Equal(core.forgeIDs, []int64{42}) || len(core.merges()) != 0 {
				t.Errorf("GET merge read the status of %+v in repository %v and merged %+v, want #15 read in 42 and nothing merged",
					core.statusPRs, core.forgeIDs, core.merges())
			}
			if core.targets != tc.targets {
				t.Errorf("GET merge%s read the queue %d times, want %d", tc.query, core.targets, tc.targets)
			}
		})
	}

	t.Run("a failed read is the error envelope", func(t *testing.T) {
		core := &mergeSite{err: &forgeapi.Error{
			Op: "MergeStatus", Code: forgeapi.CodePRNotFound, Kind: forgeapi.KindNotFound, Message: "no pull request 15",
		}}
		mux := mergeMux(t, githubMergeRow(), core)
		rec := getRoute(t, mux, githubMergeRow().mergePath("15"))
		if body := decodeBody(t, rec); rec.Code != http.StatusNotFound || body["code"] != forgeapi.CodePRNotFound {
			t.Errorf("GET merge = %d %s, want 404 %s", rec.Code, rec.Body, forgeapi.CodePRNotFound)
		}
	})
}

func TestMergeRoute_OtherMethodsAre405(t *testing.T) {
	core := &mergeSite{}
	mux := mergeMux(t, githubMergeRow(), core)
	for _, method := range []string{http.MethodPut, http.MethodDelete, http.MethodPatch} {
		rec := sendRoute(t, mux, method, githubMergeRow().mergePath("15"), "")
		allow := rec.Header().Get("Allow")
		if rec.Code != http.StatusMethodNotAllowed || !strings.Contains(allow, http.MethodGet) || !strings.Contains(allow, http.MethodPost) {
			t.Errorf("%s merge = %d Allow %q, want 405 allowing GET and POST", method, rec.Code, allow)
		}
	}
	if len(core.merges()) != 0 || len(core.statusPRs) != 0 {
		t.Errorf("another method merged %+v or read %+v, want nothing", core.merges(), core.statusPRs)
	}
}
