package gitwatch

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
	"github.com/cplieger/marotte/internal/rule"
)

const (
	placeRepo = "octocat/hello"
	headSHA   = "0123456789abcdef0123456789abcdef01234567"
)

// place is one kind of site, played by the library's stand-in for it.
type place struct {
	site   *forgeapi.Client
	addPR  func(n int, author string, made time.Time)
	addRun func(id int64, made time.Time)
	name   string
	forge  string
	family forgeapi.Family
}

func places(t *testing.T) []place {
	t.Helper()
	gh := githubtest.New(t, forgeapi.ProductGitHubCom)
	gh.AddRepo(&githubtest.Repo{Name: "hello", Owner: forgeapi.Owner{Login: "octocat"}, ID: 1, DefaultBranch: "main"})
	gh.Owners.Add(forgeapi.Owner{Login: "octocat", ForgeID: 5, Kind: forgeapi.OwnerUser})
	gl := gitlabtest.New(t)
	gl.SetUser(&gitlabtest.User{Username: "octocat", ID: 5, NamespaceID: 5, Scopes: []string{"api"}})
	gl.Add(gitlabtest.Namespace{Path: "octocat", Kind: forgeapi.OwnerUser, ID: 5, UserID: 5})
	gl.AddProject(&gitlabtest.Project{Path: placeRepo, Name: "hello", ID: 1, DefaultBranch: "main", AccessLevel: 40})
	out := []place{{
		name: "GitHub", forge: "github", family: forgeapi.FamilyGitHub, site: gh.Client(t, "made-up"),
		addPR: func(n int, author string, made time.Time) {
			gh.Pulls.Add(placeRepo, &githubtest.PullRequest{
				Number: n, Title: "Docs", State: "OPEN", Author: author, AuthorType: "User", HeadRef: "topic", HeadRepo: placeRepo,
				BaseRef: "main", HeadSHA: headSHA, Mergeable: "MERGEABLE", MergeState: "CLEAN", CreatedAt: made, UpdatedAt: made,
				Labels: []githubtest.Label{{Name: "docs"}},
			})
		},
		addRun: func(id int64, made time.Time) {
			gh.Actions.AddRun(&githubtest.WorkflowRun{
				Repo: placeRepo, RepoID: 1, ID: id, RunNumber: id, Name: "Weekly", DisplayTitle: "Weekly", Path: ".github/workflows/weekly.yaml",
				HeadBranch: "main", HeadSHA: headSHA, Event: "schedule", Status: "completed", Conclusion: "failure",
				WebURL: "https://github.com/octocat/hello/actions/runs/1", CreatedAt: made, UpdatedAt: made, StartedAt: made,
			})
		},
	}, {
		name: "GitLab", forge: "gitlab", family: forgeapi.FamilyGitLab, site: gl.Client(t, "made-up"),
		addPR: func(n int, author string, made time.Time) {
			gl.MergeRequests.Add(1, &gitlabtest.MergeRequest{
				IID: n, Title: "Docs", State: "opened", Author: author, SourceBranch: "topic", SourceProject: placeRepo,
				TargetBranch: "main", HeadSHA: headSHA, DetailedMergeStatus: "MERGEABLE", CreatedAt: made, UpdatedAt: made,
				Labels: []string{"docs"},
			})
		},
		addRun: func(id int64, made time.Time) {
			gl.Pipelines.Add(1, &gitlabtest.Pipeline{
				ID: id, IID: id, Ref: "main", SHA: headSHA, Status: "failed", Source: "schedule", Name: "Weekly", CreatedAt: made, UpdatedAt: made,
			})
		},
	}}
	for name, p := range map[string]forgeapi.Product{"Gitea": forgeapi.ProductGitea, "Forgejo": forgeapi.ProductForgejo} {
		f := giteatest.New(t, p)
		f.SetUser(&giteatest.User{Login: "octocat", ID: 5})
		f.AddRepo(&giteatest.Repo{Owner: "octocat", Name: "hello", ID: 1, DefaultBranch: "main"})
		f.Checks.AddCommit(placeRepo, &giteatest.Commit{SHA: headSHA, Branches: []string{"main", "topic"}})
		f.Issues.AddLabel(placeRepo, giteatest.Label{ID: 3, Name: "docs"})
		out = append(out, place{
			name: name, forge: "gitea", family: forgeapi.FamilyGitea, site: f.Client(t, "made-up"),
			addPR: func(n int, author string, made time.Time) {
				f.Pulls.Add(placeRepo, &giteatest.PullRequest{
					Number: n, Title: "Docs", State: "open", Author: author, HeadRef: "topic", HeadSHA: headSHA, BaseRef: "main",
					CreatedAt: made, UpdatedAt: made, Labels: []int64{3},
				})
			},
			addRun: func(id int64, made time.Time) {
				f.Checks.AddRun(placeRepo, &giteatest.Run{
					ID: id, Number: id, Status: "failure", Title: "Weekly", WorkflowID: "weekly.yaml", Ref: "main", SHA: headSHA,
					Event: "schedule", CreatedAt: made, UpdatedAt: made, StartedAt: made, StoppedAt: made, Attempt: 1,
				})
			},
		})
	}
	return out
}

// lookTwice makes the first look, lets change happen and answers the fields of what the next look tells.
func (p *place) lookTwice(t *testing.T, kind rule.TriggerKind, g rule.GitTrigger, change func(made time.Time)) []map[string]any {
	t.Helper()
	g.Connection = p.forge + ":git.example.com"
	trigger := rule.Trigger{ID: "t1", Kind: kind, Git: &g}
	a := Account{Site: p.site, Forge: p.forge, Person: "ada", Family: p.family}
	now := time.Now().UTC().Truncate(time.Second)
	first, err := Look(t.Context(), &a, &rule.Spec{Name: "R"}, &trigger, nil, now)
	if err != nil || len(first.Events) != 0 {
		t.Fatalf("first look = %d events, %v, want none", len(first.Events), err)
	}
	change(now.Add(time.Minute))
	next, err := Look(t.Context(), &a, &rule.Spec{Name: "R"}, &trigger, first.Note, now.Add(5*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for i := range next.Events {
		ev, err := rule.DecodeEvent(next.Events[i].Data)
		if err != nil {
			t.Fatal(err)
		}
		for _, own := range []string{"event_id", "trigger", "trigger_name", "rule", "at", "late_by", "connection", "url"} {
			if _, ok := ev.Fields[own]; !ok {
				t.Errorf("no field %s in %v", own, ev.Fields)
			}
			delete(ev.Fields, own)
		}
		out = append(out, ev.Fields)
	}
	return out
}

func wantOne(t *testing.T, got []map[string]any, want map[string]any) {
	t.Helper()
	if len(got) != 1 {
		t.Fatalf("%d events, want 1: %v", len(got), got)
	}
	g, _ := json.Marshal(got[0])
	w, _ := json.Marshal(want)
	if string(g) != string(w) {
		t.Errorf("fields\n%s, want\n%s", g, w)
	}
}

func TestLook_AtEachKindOfSite(t *testing.T) {
	for _, p := range places(t) {
		t.Run(p.name, func(t *testing.T) {
			t.Run("a pull request opens in a repository", func(t *testing.T) {
				got := p.lookTwice(t, rule.KindPROpened, rule.GitTrigger{Repo: placeRepo, Authors: []string{"octocat"}}, func(made time.Time) {
					p.addPR(1, "octocat", made)
					p.addPR(2, "stranger", made)
				})
				if len(got) == 1 && p.family == forgeapi.FamilyGitea {
					// Not every version of these two says it.
					got[0]["author_kind"] = "user"
				}
				wantOne(t, got, map[string]any{
					"forge": p.forge, "repo": placeRepo, "pr_number": 1, "title": "Docs", "author": "octocat", "author_kind": "user",
					"source_branch": "topic", "target_branch": "main", "draft": false, "labels": []string{"docs"},
				})
			})
			t.Run("a pull request opens at an owner", func(t *testing.T) {
				got := p.lookTwice(t, rule.KindPROpened, rule.GitTrigger{Owner: "octocat", Authors: []string{"octocat"}}, func(made time.Time) {
					p.addPR(3, "octocat", made)
				})
				got = slices.DeleteFunc(got, func(f map[string]any) bool { return f["pr_number"] != 3.0 })
				if len(got) != 1 || got[0]["repo"] != placeRepo || got[0]["target_branch"] != "main" {
					t.Errorf("events %v, want number 3 with its branches", got)
				}
			})
			t.Run("a run fails", func(t *testing.T) {
				got := p.lookTwice(t, rule.KindRunConcluded, rule.GitTrigger{Repo: placeRepo, Results: []rule.RunResult{rule.ResultFailure}},
					func(made time.Time) { p.addRun(9, made) })
				want := map[string]any{
					"forge": p.forge, "repo": placeRepo, "run_id": "9", "title": "Weekly", "branch": "main", "result": "failure",
					"workflow": "weekly.yaml", "workflow_name": "weekly", "run_trigger": "schedule", "head_sha": headSHA,
				}
				switch p.name {
				case "GitHub":
					maps.Copy(want, map[string]any{"workflow": ".github/workflows/weekly.yaml", "workflow_name": "Weekly"})
				case "GitLab":
					want["workflow_name"] = "Weekly"
					delete(want, "workflow")
					delete(want, "title")
				}
				wantOne(t, got, want)
			})
		})
	}
}
