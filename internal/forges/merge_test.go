package forges

// The ways a pull request merges, through the routes and the library against its stand-ins: directly, into a queue, into
// a train, with the stack below it, and armed until its checks pass. The person confirms a way with the values the row
// showed; another way than the site's, or another value, merges nothing.

import (
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// pullsAt is the pull requests of alice/app, repository 42, on a harness signed in there.
type pullsAt struct {
	*harness
	id string
}

func (p *pullsAt) path(tail string) string {
	return "/api/forges/" + url.PathEscape(p.id) + "/repos/" + repoIDOf("alice/app") + "/prs/" + tail
}

func headOf(n int) string { return strings.Repeat(fmt.Sprint(n), 40) }

// row is pull request n as the page gets it when it opens the window of the merge.
func (p *pullsAt) row(t *testing.T, n int) PR {
	t.Helper()
	rh, err := p.m.reader(p.id)
	if err != nil {
		t.Fatal(err)
	}
	got, err := readerOf(rh.core, rh.family)(t.Context(), repoIDOf("alice/app"), n)
	if err != nil {
		t.Fatalf("read #%d: %v", n, err)
	}
	return got
}

// confirm merges #n with what its row shows, with changed in place of some of it.
func (p *pullsAt) confirm(t *testing.T, n int, changed map[string]any) (status int, body map[string]any) {
	t.Helper()
	row := p.row(t, n)
	req := map[string]any{
		"intent": "default", "head_sha": row.HeadSHA, "target_branch": row.TargetBranch, "repo_forge_id": row.RepoForgeID,
		"merge_path": row.Action.MergePath,
	}
	if row.Action.Stack != nil {
		req["stack"] = row.Action.Stack
	}
	maps.Copy(req, changed)
	rec := p.do(t, http.MethodPost, p.path(fmt.Sprint(n, "/merge")), asJSON(t, req))
	return rec.Code, decodeBody(t, rec)
}

// after is what the read that follows a merge says.
func (p *pullsAt) after(t *testing.T, n int, path string) map[string]any {
	t.Helper()
	rec := p.do(t, http.MethodGet, p.path(fmt.Sprint(n, "/merge?merge_path=", path, "&repo_forge_id=42")), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET merge of #%d = %d %s", n, rec.Code, rec.Body)
	}
	return decodeBody(t, rec)
}

func atGitHub(t *testing.T, prs ...*githubtest.PullRequest) (*pullsAt, *githubtest.Fake) {
	t.Helper()
	p := &pullsAt{harness: newHarness(t), id: ghID}
	f := p.net.github(t)
	f.AddRepo(&githubtest.Repo{
		Owner: forgeapi.Owner{Login: "alice", Kind: forgeapi.OwnerUser, ForgeID: 7}, Name: "app", ID: 42, DefaultBranch: "main",
		Push: true, MergeCommit: true, SquashMerge: true,
	})
	for _, pr := range prs {
		pr.State, pr.HeadSHA, pr.HeadRef = "OPEN", headOf(pr.Number), fmt.Sprintf("topic-%d", pr.Number)
		pr.Title, pr.Author, pr.AuthorType, pr.HeadRepo = "Change", "alice", "User", "alice/app"
		if pr.BaseRef == "" {
			pr.BaseRef = "main"
		}
		if pr.Mergeable == "" {
			pr.Mergeable, pr.MergeState = "MERGEABLE", "CLEAN"
		}
		f.Pulls.Add("alice/app", pr)
	}
	p.signedIn(t, KindGitHub, "", "ghp_made-up", "")
	return p, f
}

func TestMerge_GitHubDirectly(t *testing.T) {
	p, f := atGitHub(t, &githubtest.PullRequest{Number: 3})
	if row := p.row(t, 3); row.Action.MergePath != "direct" || row.Action.QueueState != "none" || row.RepoForgeID != 42 {
		t.Errorf("row = %+v, want one that merges directly in repository 42", row.Action)
	}
	status, body := p.confirm(t, 3, map[string]any{"strategy": "squash"})
	outcome, _ := body["outcome"].(map[string]any)
	if status != http.StatusOK || (outcome["state"] != "merged" && outcome["state"] != "accepted") {
		t.Fatalf("merge = %d %v, want it merged or accepted", status, body)
	}
	if got := p.after(t, 3, "direct"); outcome["state"] == "merged" && got["merged"] != "yes" {
		t.Errorf("the read after it = %v, want merged", got)
	}
	if got := f.Pulls.Get("alice/app", 3); outcome["state"] == "merged" && got.State != "MERGED" {
		t.Errorf("the site has #3 %s", got.State)
	}
}

// GitHub merges in the background and says there why it did not.
func TestMerge_GitHubGivesItUpLater(t *testing.T) {
	p, f := atGitHub(t, &githubtest.PullRequest{Number: 3})
	if _, body := p.confirm(t, 3, map[string]any{"strategy": "squash"}); body["outcome"].(map[string]any)["state"] != "accepted" {
		t.Fatalf("Setup: merge = %v, want it accepted", body)
	}
	pr := f.Pulls.Get("alice/app", 3)
	pr.State, pr.MergeResult, pr.MergedBy = "OPEN", "failed", ""
	f.Pulls.Set("alice/app", &pr)

	got := p.after(t, 3, "direct")
	if why, _ := got["refused"].(string); got["merged"] != "no" || !strings.Contains(why, "Merge conflict: the pull request could not be merged") {
		t.Errorf("the read after it = %v, want GitHub's reason", got)
	}
	if got := p.after(t, 3, "direct"); got["refused"] != nil {
		t.Errorf("the next read = %v, want the reason told once", got)
	}
}

func TestMerge_GitHubQueue(t *testing.T) {
	p, _ := atGitHub(t, &githubtest.PullRequest{Number: 3, MergeQueue: true}, &githubtest.PullRequest{
		Number: 4, MergeQueue: true, QueueEntry: &githubtest.QueueEntry{State: "AWAITING_CHECKS", Position: 1, Enqueuer: "carol", EnqueuerType: "User", EnqueuedAt: fillBase},
	})
	if row := p.row(t, 4); row.Action.MergePath != "queue" || row.Action.QueueState != "checking" || row.Action.QueuePosition != 1 {
		t.Errorf("row of one that waits = %+v, want its place in the queue", row.Action)
	}
	if row := p.row(t, 3); row.Action.MergePath != "queue" || row.Action.QueueState != "none" || row.Action.QueuePosition != -1 {
		t.Errorf("row of one that does not = %+v, want the queue and no place", row.Action)
	}
	status, body := p.confirm(t, 3, nil)
	outcome, _ := body["outcome"].(map[string]any)
	if status != http.StatusOK || (outcome["state"] != "enqueued" && outcome["state"] != "accepted") {
		t.Fatalf("merge = %d %v, want it in the queue, or taken by GitHub to put it there", status, body)
	}
	if got := p.after(t, 3, "queue"); got["merged"] != "no" || got["queue_state"] != "waiting" || got["queue_position"] == float64(-1) {
		t.Errorf("the read after it = %v, want its place", got)
	}
}

// #5 lies on #4 and that on #3: merging it takes the two with it, which the row names and the person confirms.
func TestMerge_GitHubStack(t *testing.T) {
	stack := func() []*githubtest.PullRequest {
		return []*githubtest.PullRequest{
			{Number: 3, Stack: 1, StackPosition: 1},
			{Number: 4, Stack: 1, StackPosition: 2, BaseRef: "topic-3"},
			{Number: 5, Stack: 1, StackPosition: 3, BaseRef: "topic-4"},
		}
	}
	p, _ := atGitHub(t, stack()...)
	row := p.row(t, 5)
	if s := row.Action.Stack; row.Action.MergePath != "stack" || s == nil || s.Trunk != "main" || fmt.Sprint(s.MergesWith) != "[3 4]" ||
		fmt.Sprint(s.Heads) != fmt.Sprint([]string{headOf(3), headOf(4)}) || !s.Readable {
		t.Fatalf("row = %+v (%+v), want the stack below it with each head", row.Action, row.Action.Stack)
	}
	t.Run("a stack that changed meanwhile", func(t *testing.T) {
		changed := *row.Action.Stack
		changed.Heads = []string{headOf(3), headOf(9)}
		status, body := p.confirm(t, 5, map[string]any{"strategy": "squash", "stack": changed})
		if status != http.StatusConflict || body["outcome"] != nil {
			t.Errorf("merge = %d %v, want 409: the person saw another commit", status, body)
		}
	})
	status, body := p.confirm(t, 5, map[string]any{"strategy": "squash"})
	outcome, _ := body["outcome"].(map[string]any)
	if status != http.StatusOK || (outcome["state"] != "merged" && outcome["state"] != "accepted") {
		t.Errorf("merge = %d %v, want it merged or accepted", status, body)
	}
}

// A merge that waits for its checks is armed where the person was told that later pushes go with it.
func TestMerge_GitHubArmed(t *testing.T) {
	p, f := atGitHub(t, &githubtest.PullRequest{Number: 3, Mergeable: "MERGEABLE", MergeState: "BLOCKED"})
	status, body := p.confirm(t, 3, map[string]any{"strategy": "squash", "auto": true, "latest_head": true})
	outcome, _ := body["outcome"].(map[string]any)
	if status != http.StatusOK || outcome["state"] != "armed" {
		t.Fatalf("merge = %d %v, want it armed", status, body)
	}
	if got := f.Pulls.Get("alice/app", 3); !got.AutoMerge || got.State != "OPEN" {
		t.Errorf("the site has #3 %s, armed %v", got.State, got.AutoMerge)
	}
}

func TestMerge_NothingThatWasNotConfirmed(t *testing.T) {
	cases := []struct {
		pr      *githubtest.PullRequest
		changed map[string]any
		name    string
		code    string
		status  int
	}{
		{
			name: "directly, where a queue decides", pr: &githubtest.PullRequest{Number: 3, MergeQueue: true},
			changed: map[string]any{"merge_path": "direct", "strategy": "squash"}, status: http.StatusConflict, code: forgeapi.CodeQueueRequired,
		},
		{
			name: "into a queue, where none is", pr: &githubtest.PullRequest{Number: 3},
			changed: map[string]any{"merge_path": "queue"}, status: http.StatusConflict, code: codeMergePathGone,
		},
		{
			name: "another commit", pr: &githubtest.PullRequest{Number: 3},
			changed: map[string]any{"strategy": "squash", "head_sha": headOf(9)}, status: http.StatusConflict,
		},
		{
			name: "another branch", pr: &githubtest.PullRequest{Number: 3},
			changed: map[string]any{"strategy": "squash", "target_branch": "release"}, status: http.StatusConflict,
		},
		{
			name: "another repository at the address", pr: &githubtest.PullRequest{Number: 3},
			changed: map[string]any{"strategy": "squash", "repo_forge_id": 43}, status: http.StatusNotFound, code: forgeapi.CodeRepoRefStale,
		},
		{
			name: "no commit named", pr: &githubtest.PullRequest{Number: 3},
			changed: map[string]any{"strategy": "squash", "head_sha": ""}, status: http.StatusBadRequest, code: forgeapi.CodeRequestInvalid,
		},
		{
			name: "no method named, where the repository allows two", pr: &githubtest.PullRequest{Number: 3},
			status: http.StatusConflict, code: forgeapi.CodeStrategyRequired,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, f := atGitHub(t, tc.pr)
			status, body := p.confirm(t, 3, tc.changed)
			if status != tc.status || (tc.code != "" && body["code"] != tc.code) || body["outcome"] != nil || body["error"] == "" {
				t.Errorf("merge = %d %v, want %d %s with its reason", status, body, tc.status, tc.code)
			}
			if got := f.Pulls.Get("alice/app", 3); got.State != "OPEN" || got.AutoMerge || got.QueueEntry != nil {
				t.Errorf("the site has #3 %s, armed %v, queued %v; want it as it was", got.State, got.AutoMerge, got.QueueEntry)
			}
		})
	}
}

func atGitLab(t *testing.T, trains bool, mr *gitlabtest.MergeRequest) *pullsAt {
	t.Helper()
	p := &pullsAt{harness: newHarness(t), id: "gitlab:gitlab.com"}
	f := p.net.gitlab(t, "gitlab.com")
	f.AddProject(&gitlabtest.Project{
		ID: 42, Path: "alice/app", Name: "app", DefaultBranch: "main", Visibility: "private", AccessLevel: 40, MergeMethod: "merge",
		SquashOption: "default_off", MergeTrains: trains,
	})
	mr.IID, mr.State, mr.HeadSHA, mr.SourceBranch, mr.TargetBranch = 3, "opened", headOf(3), "topic-3", "main"
	mr.Title, mr.Author, mr.SourceProject = "Change", "alice", "alice/app"
	f.MergeRequests.Add(42, mr)
	p.signedIn(t, KindGitLab, "", "glpat-made-up", "")
	return p
}

func TestMerge_GitLab(t *testing.T) {
	ready := func() *gitlabtest.MergeRequest {
		return &gitlabtest.MergeRequest{DetailedMergeStatus: "MERGEABLE", Mergeable: true, PipelineStatus: "SUCCESS"}
	}
	t.Run("directly", func(t *testing.T) {
		p := atGitLab(t, false, ready())
		if row := p.row(t, 3); row.Action.MergePath == "queue" {
			t.Errorf("row = %+v, want no train", row.Action)
		}
		status, body := p.confirm(t, 3, nil)
		if outcome, _ := body["outcome"].(map[string]any); status != http.StatusOK || outcome["state"] != "merged" {
			t.Errorf("merge = %d %v, want it merged", status, body)
		}
		if got := p.after(t, 3, "direct"); got["merged"] != "yes" {
			t.Errorf("the read after it = %v, want merged", got)
		}
	})
	t.Run("into the train", func(t *testing.T) {
		p := atGitLab(t, true, ready())
		if row := p.row(t, 3); row.Action.MergePath != "queue" {
			t.Fatalf("row = %+v, want the train", row.Action)
		}
		status, body := p.confirm(t, 3, nil)
		outcome, _ := body["outcome"].(map[string]any)
		if status != http.StatusOK || outcome["state"] != "enqueued" {
			t.Fatalf("merge = %d %v, want it on the train", status, body)
		}
		if got := p.after(t, 3, "queue"); got["merged"] != "no" || got["queue_position"] != float64(1) || got["queue_state"] == "none" {
			t.Errorf("the read after it = %v, want the first place", got)
		}
	})
	t.Run("into a train that is not there", func(t *testing.T) {
		p := atGitLab(t, false, ready())
		status, body := p.confirm(t, 3, map[string]any{"merge_path": "queue"})
		if status < 400 || body["outcome"] != nil {
			t.Errorf("merge = %d %v, want it refused", status, body)
		}
	})
	t.Run("armed until the pipeline is through", func(t *testing.T) {
		p := atGitLab(t, false, &gitlabtest.MergeRequest{DetailedMergeStatus: "CI_STILL_RUNNING", PipelineStatus: "RUNNING"})
		status, body := p.confirm(t, 3, map[string]any{"auto": true})
		if outcome, _ := body["outcome"].(map[string]any); status != http.StatusOK || outcome["state"] != "armed" {
			t.Errorf("merge = %d %v, want it armed", status, body)
		}
	})
	t.Run("GitHub's word for a method", func(t *testing.T) {
		p := atGitLab(t, false, ready())
		status, body := p.confirm(t, 3, map[string]any{"strategy": "rebase"})
		if status != http.StatusBadRequest || body["code"] != forgeapi.CodeStrategyNotAllowed {
			t.Errorf("merge = %d %v, want 400 %s", status, body, forgeapi.CodeStrategyNotAllowed)
		}
	})
}

func TestMerge_Gitea(t *testing.T) {
	for name, kind := range map[string]forgeapi.Product{"Gitea": forgeapi.ProductGitea, "Forgejo": forgeapi.ProductForgejo} {
		t.Run(name, func(t *testing.T) {
			p := &pullsAt{harness: newHarness(t), id: "gitea:git.test"}
			f := p.net.gitea(t, "git.test", kind)
			f.AddRepo(&giteatest.Repo{Owner: "alice", Name: "app", ID: 42, DefaultBranch: "main", Push: true})
			f.Pulls.AddBranch("alice/app", &giteatest.Branch{Name: "main"})
			f.Checks.AddCommit("alice/app", &giteatest.Commit{SHA: headOf(3)})
			f.Pulls.Add("alice/app", &giteatest.PullRequest{
				Number: 3, Title: "Change", State: "open", Author: "alice", HeadRef: "topic-3", HeadSHA: headOf(3), BaseRef: "main", Mergeable: true,
				CreatedAt: fillBase, UpdatedAt: fillBase,
			})
			p.signedIn(t, KindGitea, "git.test", "made-up", "")
			if row := p.row(t, 3); row.Action.MergePath != "direct" || row.Action.MergeBlocked != "none" {
				t.Errorf("row = %+v, want one that merges directly with nothing in its way", row.Action)
			}
			if rec := p.do(t, http.MethodGet, p.path("3"), ""); rec.Code != http.StatusOK {
				t.Errorf("GET #3 = %d %s", rec.Code, rec.Body)
			}
			for _, r := range p.net.requests() {
				if strings.HasSuffix(r.path, "/reviews") {
					t.Errorf("opening it read %s, which no row carries", r.String())
				}
			}
			status, body := p.confirm(t, 3, map[string]any{"strategy": "squash"})
			if outcome, _ := body["outcome"].(map[string]any); status != http.StatusOK || outcome["state"] != "merged" {
				t.Errorf("merge = %d %v, want it merged", status, body)
			}
			if got := p.after(t, 3, "direct"); got["merged"] != "yes" {
				t.Errorf("the read after it = %v, want merged", got)
			}
		})
	}
}
