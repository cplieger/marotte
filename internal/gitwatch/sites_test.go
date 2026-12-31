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
	// addIssue adds one with the label docs.
	addIssue   func(n int, made time.Time)
	addRelease func(tag string, made time.Time)
	name       string
	forge      string
	family     forgeapi.Family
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
	gl.Issues.AddLabel(1, gitlabtest.Label{ID: 3, Name: "docs"})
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
		addIssue: func(n int, made time.Time) {
			gh.Issues.Add(placeRepo, &githubtest.Issue{
				Number: n, ID: int64(n), Title: "A fault", State: "open", Author: "octocat", AuthorType: "User", CreatedAt: made, UpdatedAt: made,
				Labels: []githubtest.Label{{Name: "docs"}},
			})
		},
		addRelease: func(tag string, made time.Time) {
			gh.Releases.Add(placeRepo, &githubtest.Release{TagName: tag, Name: "One", ID: 4, Author: "octocat", CreatedAt: made.Add(-time.Hour), PublishedAt: made})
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
		addIssue: func(n int, made time.Time) {
			gl.Issues.Add(1, &gitlabtest.Issue{
				IID: n, ID: int64(n), Title: "A fault", State: "opened", IssueType: "issue", Author: "octocat", CreatedAt: made, UpdatedAt: made,
				Labels: []string{"docs"},
			})
		},
		addRelease: func(tag string, made time.Time) {
			gl.Releases.Add(1, &gitlabtest.Release{TagName: tag, Name: "One", Author: "octocat", Commit: headSHA, CreatedAt: made, ReleasedAt: made.Add(-time.Hour)})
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
			addIssue: func(n int, made time.Time) {
				f.Issues.Add(placeRepo, &giteatest.Issue{
					Number: n, ID: int64(n), Title: "A fault", State: "open", Author: "octocat", CreatedAt: made, UpdatedAt: made, Labels: []int64{3},
				})
			},
			addRelease: func(tag string, made time.Time) {
				f.Releases.Add(placeRepo, &giteatest.Release{TagName: tag, Name: "One", ID: 4, Author: "octocat", CreatedAt: made, PublishedAt: made})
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
			for what, g := range map[string]rule.GitTrigger{"in a repository": {Repo: placeRepo}, "at an owner": {Owner: "octocat"}} {
				t.Run("an issue opens "+what, func(t *testing.T) {
					opened := g
					opened.Authors = []string{"octocat"}
					n := 20 + len(what)
					got := p.lookTwice(t, rule.KindIssueOpened, opened, func(made time.Time) { p.addIssue(n, made) })
					if len(got) == 1 {
						// Not every site says it.
						got[0]["author_kind"] = "user"
					}
					wantOne(t, got, map[string]any{
						"forge": p.forge, "repo": placeRepo, "issue_number": n, "title": "A fault", "author": "octocat", "author_kind": "user",
						"labels": []string{"docs"},
					})
				})
				t.Run("a label "+what, func(t *testing.T) {
					labelled := g
					labelled.Label = "docs"
					n := 50 + len(what)
					got := p.lookTwice(t, rule.KindIssueLabeled, labelled, func(made time.Time) { p.addIssue(n, made) })
					if len(got) != 1 || got[0]["issue_number"] != float64(n) || got[0]["label"] != "docs" {
						t.Errorf("issues %v, want number %d with its label", got, n)
					}
					got = p.lookTwice(t, rule.KindPRLabeled, labelled, func(made time.Time) { p.addPR(n+20, "octocat", made) })
					if len(got) != 1 || got[0]["pr_number"] != float64(n+20) || got[0]["target_branch"] != "main" {
						t.Errorf("pull requests %v, want number %d with its branches", got, n+20)
					}
				})
			}
			t.Run("a release comes out", func(t *testing.T) {
				got := p.lookTwice(t, rule.KindReleasePublished, rule.GitTrigger{Repo: placeRepo}, func(made time.Time) { p.addRelease("v1.0.0", made) })
				wantOne(t, got, map[string]any{"forge": p.forge, "repo": placeRepo, "tag": "v1.0.0", "name": "One", "prerelease": false})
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

func TestLook_ALabelInARepositoryWithManyOpenIssues(t *testing.T) {
	p := places(t)[0]
	now := time.Now().UTC().Truncate(time.Second)
	for n := range 100*maxPages + 1 {
		p.addIssue(n+1, now.Add(-time.Hour))
	}
	trigger := rule.Trigger{ID: "t1", Kind: rule.KindIssueLabeled, Git: &rule.GitTrigger{Repo: placeRepo, Label: "other"}}
	a := Account{Site: p.site, Forge: p.forge, Person: "ada", Family: p.family}
	if _, err := Look(t.Context(), &a, &rule.Spec{Name: "R"}, &trigger, nil, now); err != nil {
		t.Errorf("the first look: %v, want it to read only those with the label", err)
	}
}
