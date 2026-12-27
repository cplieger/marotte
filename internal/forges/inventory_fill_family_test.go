package forges

// What each family's read fills, through the production source over
// forgeapi's fakes: the fields its list leaves out, and the ones not even a
// read supplies.

import (
	"encoding/json"
	"fmt"
	"maps"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// gitlabMRs is a gitlab.com fake whose bob holds group/app, project 3, with
// an open merge request per number, each mergeable and its head pipeline
// pipeline.
func gitlabMRs(t *testing.T, pipeline string, numbers ...int) *gitlabtest.Fake {
	t.Helper()
	f := gitlabtest.New(t)
	f.SetUser(&gitlabtest.User{ID: 1, Username: "bob", NamespaceID: 11, Scopes: []string{"api"}})
	f.Add(gitlabtest.Namespace{Path: "group", Name: "group", ID: 20, Kind: forgeapi.OwnerOrg})
	f.AddProject(&gitlabtest.Project{ID: 3, Path: "group/app", Name: "app", DefaultBranch: "main", Visibility: "private", AccessLevel: 30})
	for _, n := range numbers {
		f.MergeRequests.Add(3, &gitlabtest.MergeRequest{
			IID: n, Title: "PR " + strconv.Itoa(n), State: "opened", Author: "bob", SourceBranch: "feat" + strconv.Itoa(n),
			TargetBranch: "main", HeadSHA: fmt.Sprintf("%040x", n), DetailedMergeStatus: "MERGEABLE", Mergeable: true,
			PipelineStatus: pipeline, UpdatedAt: fillBase.Add(time.Duration(n) * time.Minute),
		})
	}
	return f
}

// giteaPulls is a Gitea fake whose bob holds bob/app with an open pull request
// per number, each mergeable onto main, its head's statuses states, one
// context each.
func giteaPulls(t *testing.T, states []string, numbers ...int) *giteatest.Fake {
	t.Helper()
	f := giteatest.New(t, forgeapi.ProductGitea)
	f.SetUser(&giteatest.User{ID: 1, Login: "bob"})
	f.AddRepo(&giteatest.Repo{ID: 1, Owner: "bob", Name: "app", DefaultBranch: "main"})
	f.Pulls.AddBranch("bob/app", &giteatest.Branch{Name: "main"})
	for _, n := range numbers {
		sha := fmt.Sprintf("%040x", n)
		f.Checks.AddCommit("bob/app", &giteatest.Commit{SHA: sha, Branches: []string{"feat" + strconv.Itoa(n)}})
		for i, state := range states {
			f.Checks.AddStatus("bob/app", sha, &giteatest.Status{State: state, Context: "ci" + strconv.Itoa(i)})
		}
		f.Pulls.Add("bob/app", &giteatest.PullRequest{
			Number: n, Title: "PR " + strconv.Itoa(n), State: "open", Author: "bob", HeadRef: "feat" + strconv.Itoa(n),
			HeadSHA: sha, BaseRef: "main", Mergeable: true, UpdatedAt: fillBase.Add(time.Duration(n) * time.Minute),
		})
	}
	return f
}

// forgePoller is a present poller over the production source on m, with the
// clones origins describe.
func forgePoller(m *Manager, origins ...RepoOrigin) (*PRStatusPoller, *fakeGate, *fakeNotifier) {
	g := &fakeGate{present: true}
	n := &fakeNotifier{}
	return NewPRStatusPoller(NewManagerPRSource(m, fixedOrigins(origins...)), n, g.Open, WithViewers(newLivePresence(viewerTag))), g, n
}

// gitlabReads is how many PRRead documents f answered.
func gitlabReads(t *testing.T, f *gitlabtest.Fake) int {
	t.Helper()
	n := 0
	for _, r := range f.Requests() {
		if r.Route != "POST /graphql" {
			continue
		}
		var doc struct {
			OperationName string `json:"operationName"`
		}
		if err := json.Unmarshal([]byte(r.Body), &doc); err != nil {
			t.Fatalf("decode a GraphQL request %q: %v", r.Body, err)
		}
		if doc.OperationName == "PRRead" {
			n++
		}
	}
	return n
}

// GitLab's list carries no pipeline verdict, merge state or train, so a row
// holds the list's unknown until a viewed cycle reads it, and its counts are
// never supplied.
func TestFill_GitLabReadFillsChecksAndMergeState(t *testing.T) {
	f := gitlabMRs(t, "SUCCESS", 1)
	spec := gitlabRecord()
	p, _, _ := forgePoller(sourceManager(t, map[string][]forgeapi.Option{"https://gitlab.com": {toFake(t, f)}}, spec))

	p.sweep(t.Context())
	e := entryFor(t, p, spec.ID)
	row := rowIn(t, &e, 1)
	if got, want := fillsOf(&row), gitlabFills("not_on_list", 0); !maps.Equal(got, want) || gitlabReads(t, f) != 0 {
		t.Errorf("unviewed GitLab row fill = %+v after %d reads, want %+v and none", got, gitlabReads(t, f), want)
	}
	if row.Action.Checks != "unknown" || row.Action.Mergeable != "unknown" || row.Action.DirectMerge != "unknown" {
		t.Errorf("unviewed GitLab row checks %q, mergeable %q, direct merge %q; want the list's unknown",
			row.Action.Checks, row.Action.Mergeable, row.Action.DirectMerge)
	}

	p.viewers.watch(viewerTag, "", true)
	p.sweep(t.Context())

	e = entryFor(t, p, spec.ID)
	row = rowIn(t, &e, 1)
	if got, want := fillsOf(&row), gitlabFills("filled", asOfOf(&row)); !maps.Equal(got, want) || asOfOf(&row) <= 0 {
		t.Errorf("viewed GitLab row fill = %+v, want %+v with a read time", got, want)
	}
	a := row.Action
	if a.Checks != "passing" || a.Mergeable != "yes" || a.MergeBlocked != "none" || a.DirectMerge != "yes" || a.ChecksTotal != 0 {
		t.Errorf("viewed GitLab row action %+v, want the pipeline's passing, mergeable yes, blocked none, direct merge yes "+
			"and no counts", a)
	}
}

// The Gitea family's list names no head, branches or checks, so a read fills
// them with the fold of the head's statuses; no read names a block reason or
// an auto-merge.
func TestFill_GiteaReadFillsTheFoldAndBranches(t *testing.T) {
	f := giteaPulls(t, []string{"success", "success"}, 7)
	spec := mountedSpec(t, KindGitea, f)
	p, _, _ := forgePoller(sourceManager(t, map[string][]forgeapi.Option{spec.WebBaseURL: nil}, spec))
	p.viewers.watch(viewerTag, "", true)

	p.sweep(t.Context())

	e := entryFor(t, p, spec.ID)
	row := rowIn(t, &e, 7)
	asOf := asOfOf(&row)
	want := map[string]FieldFill{
		"checks":           {Field: "checks", Reason: "filled", AsOf: asOf},
		"check_counts":     {Field: "check_counts", Reason: "filled", AsOf: asOf},
		"mergeable":        {Field: "mergeable", Reason: "filled", AsOf: asOf},
		"head_sha":         {Field: "head_sha", Reason: "filled", AsOf: asOf},
		"source_branch":    {Field: "source_branch", Reason: "filled", AsOf: asOf},
		"target_branch":    {Field: "target_branch", Reason: "filled", AsOf: asOf},
		"merge_blocked":    {Field: "merge_blocked", Reason: "not_supplied"},
		"auto_merge_armed": {Field: "auto_merge_armed", Reason: "not_supplied"},
	}
	if got := fillsOf(&row); !maps.Equal(got, want) || asOf <= 0 {
		t.Errorf("filled Gitea row fill = %+v, want %+v with a read time", got, want)
	}
	gotFill := struct {
		head, source, target, checks, mergeable, blocked, auto string
		passing, total                                         int
	}{
		row.HeadSHA, row.SourceBranch, row.TargetBranch, row.Action.Checks, row.Action.Mergeable,
		row.Action.MergeBlocked, row.Action.AutoMergeArmed, row.Action.ChecksPassing, row.Action.ChecksTotal,
	}
	wantFill := gotFill
	wantFill.head, wantFill.source, wantFill.target = fmt.Sprintf("%040x", 7), "feat7", "main"
	wantFill.checks, wantFill.mergeable, wantFill.blocked, wantFill.auto = "passing", "yes", "unknown", "unknown"
	wantFill.passing, wantFill.total = 2, 2
	if gotFill != wantFill {
		t.Errorf("filled Gitea row = %+v, want %+v", gotFill, wantFill)
	}
}

// GitHub's list is read without merge state, so only a viewed cycle's read
// fills it; the checks and head stay the list's.
func TestFill_GitHubMergeStateComesFromTheRead(t *testing.T) {
	f := testGitHub(t)
	githubRepos(f, "bob/app")
	openPR(f, "bob/app", 1, "pending")
	spec := githubRecord()
	p, _, _ := forgePoller(sourceManager(t, onGitHub(reach(f)), spec))

	p.sweep(t.Context())

	e := entryFor(t, p, spec.ID)
	row := rowIn(t, &e, 1)
	if got, want := fillsOf(&row), githubFills("not_on_list", 0); !maps.Equal(got, want) || len(documents(t, f, "PRRead")) != 0 {
		t.Errorf("unviewed GitHub row fill = %+v after %d reads, want %+v and none", got, len(documents(t, f, "PRRead")), want)
	}
	if row.Action.Mergeable != "unknown" || row.Action.MergeBlocked != "unknown" {
		t.Errorf("unviewed GitHub row mergeable %q, blocked %q; want the list's unknown for both",
			row.Action.Mergeable, row.Action.MergeBlocked)
	}

	p.viewers.watch(viewerTag, "", true)
	p.sweep(t.Context())

	if n := len(documents(t, f, "PRRead")); n != 1 {
		t.Errorf("a viewed cycle sent %d PRRead documents, want 1", n)
	}
	e = entryFor(t, p, spec.ID)
	row = rowIn(t, &e, 1)
	asOf := fillsOf(&row)["mergeable"].AsOf
	if got, want := fillsOf(&row), githubFills("filled", asOf); !maps.Equal(got, want) || asOf <= 0 {
		t.Errorf("viewed GitHub row fill = %+v, want %+v with a read time", got, want)
	}
	if row.Action.Mergeable != "yes" || row.Action.MergeBlocked != "none" {
		t.Errorf("viewed GitHub row mergeable %q, blocked %q; want the read's yes and none",
			row.Action.Mergeable, row.Action.MergeBlocked)
	}
	if row.Action.Checks != "pending" || row.HeadSHA != fmt.Sprintf("%040x", 1) {
		t.Errorf("viewed GitHub row checks %q, head %q; want the list's pending and its head", row.Action.Checks, row.HeadSHA)
	}
}

// A row whose base a merge queue takes shows its place once a viewed cycle
// reads the queue.
func TestFill_GitHubQueuePlaceIsLaidWhileViewed(t *testing.T) {
	f := testGitHub(t)
	githubRepos(f, "bob/app")
	f.Pulls.Add("bob/app", &githubtest.PullRequest{
		Number: 9, Title: "Nine", State: "OPEN", Author: "bob", HeadRef: "f", BaseRef: "main",
		HeadSHA: fmt.Sprintf("%040x", 9), Mergeable: "MERGEABLE", MergeState: "CLEAN", MergeQueue: true,
		QueueEntry: &githubtest.QueueEntry{State: "AWAITING_CHECKS", Position: 2},
	})
	f.Merge.SetQueue("bob/app", "main", &githubtest.Queue{})
	spec := githubRecord()
	p, _, _ := forgePoller(sourceManager(t, onGitHub(reach(f)), spec))

	p.sweep(t.Context())
	e := entryFor(t, p, spec.ID)
	if row := rowIn(t, &e, 9); row.Queue != nil || row.Action.DirectMergeRefusal != forgeapi.CodeQueueRequired {
		t.Fatalf("unviewed queued row: place %+v, refusal %q; want none and %s", row.Queue, row.Action.DirectMergeRefusal,
			forgeapi.CodeQueueRequired)
	}

	p.viewers.watch(viewerTag, "", true)
	p.sweep(t.Context())

	e = entryFor(t, p, spec.ID)
	if row := rowIn(t, &e, 9); row.Queue == nil || *row.Queue != (QueuePlace{State: "awaiting_checks", Position: 2}) {
		t.Errorf("viewed queued row place = %+v, want awaiting_checks at 2", row.Queue)
	}
}
