package forges

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/marotte/internal/trigger"
)

const feedRepo = "cplieger/animap"

// feedGitHub is aliceGitHub serving animap's issue #12 labelled report:fast,
// pull request #13 on the issue routes, pull request #31 into main and one
// finished scheduled run of weekly.yaml.
func feedGitHub(t *testing.T) *githubtest.Fake {
	t.Helper()
	f := aliceGitHub(t)
	created := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	f.AddRepo(&githubtest.Repo{
		ID: 5, Name: "animap", DefaultBranch: "main", Push: true, HasIssues: true,
		Owner: forgeapi.Owner{ForgeID: 9, Login: "cplieger", Kind: forgeapi.OwnerUser}, UpdatedAt: created,
	})
	label := githubtest.Label{ID: 1, Name: "report:fast", Color: "ff0000"}
	f.Issues.AddLabel(feedRepo, &label)
	f.Issues.Add(feedRepo, &githubtest.Issue{
		ID: 112, Number: 12, Title: "t", State: "open", Author: "alice", AuthorType: "User",
		Labels: []githubtest.Label{label}, CreatedAt: created, UpdatedAt: created.Add(24 * time.Hour),
	})
	f.Issues.Add(feedRepo, &githubtest.Issue{
		ID: 113, Number: 13, Title: "p", State: "open", Author: "bob", AuthorType: "User", PullRequest: true,
		CreatedAt: created, UpdatedAt: created.Add(24 * time.Hour),
	})
	f.Pulls.Add(feedRepo, &githubtest.PullRequest{
		Number: 31, Title: "x", State: "OPEN", Author: "alice", AuthorType: "User", HeadRef: "feat",
		HeadRepo: feedRepo, BaseRef: "main", HeadSHA: "abc1234", Labels: []githubtest.Label{label},
		Mergeable: "MERGEABLE", MergeState: "CLEAN", CreatedAt: created, UpdatedAt: created,
	})
	ran := time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC)
	f.Actions.AddRun(&githubtest.WorkflowRun{
		ID: 41414016210, Repo: feedRepo, RepoID: 5, Name: "Weekly", Path: ".github/workflows/weekly.yaml",
		HeadBranch: "main", HeadSHA: "acb5820ced9479c074f688cc328bf03f341a511d", RunNumber: 562,
		Event: "schedule", Status: "completed", Conclusion: "success",
		CreatedAt: ran, StartedAt: ran, UpdatedAt: ran.Add(30 * time.Minute),
	})
	return f
}

// sent is the requests f answered on route, in order.
func sent(f *githubtest.Fake, route string) []githubtest.Request {
	var out []githubtest.Request
	for _, r := range f.Requests() {
		if r.Route == route {
			out = append(out, r)
		}
	}
	return out
}

func TestFeedSourceReadsIssuesPRsRuns(t *testing.T) {
	f := feedGitHub(t)
	h := newConnectHarness(t, reach(f)...)
	id := h.signedIn(t, KindGitHub, "", "feed-secret", "")
	src := NewFeedSource(h.m)
	feed := trigger.Feed{Connection: id, Selector: feedRepo}

	t.Run("issues", func(t *testing.T) {
		page, err := src.OpenIssues(t.Context(), feed, "")
		if err != nil {
			t.Fatalf("OpenIssues = %v", err)
		}
		if len(page.Items) != 1 || page.Items[0].Ref.Number != 12 || page.Items[0].Author != "alice" ||
			len(page.Items[0].Labels) != 1 || page.Items[0].Labels[0].Name != "report:fast" {
			t.Errorf("issues = %+v, want #12 by alice labelled report:fast, the pull request row dropped", page.Items)
		}
		reqs := sent(f, "GET /repos/"+feedRepo+"/issues")
		if len(reqs) != 1 || !strings.Contains(reqs[0].Query, "state=open") {
			t.Errorf("issue requests = %+v, want one asking state=open", reqs)
		}
	})
	t.Run("pull requests", func(t *testing.T) {
		page, err := src.OpenPRs(t.Context(), feed, "")
		if err != nil {
			t.Fatalf("OpenPRs = %v", err)
		}
		if len(page.Items) != 1 || page.Items[0].Ref.Number != 31 || page.Items[0].TargetBranch != "main" ||
			len(page.Items[0].Labels) != 1 || page.Items[0].Labels[0].Name != "report:fast" {
			t.Errorf("pull requests = %+v, want #31 into main labelled report:fast", page.Items)
		}
		docs := sent(f, "POST /graphql")
		if len(docs) == 0 || !strings.Contains(docs[len(docs)-1].Body, `"reviews":false`) {
			t.Errorf("pull request documents = %+v, want the list asking reviews false", docs)
		}
	})
	t.Run("runs", func(t *testing.T) {
		since := time.Date(2026, 11, 4, 9, 0, 0, 0, time.UTC)
		page, err := src.Runs(t.Context(), feed, since, "")
		if err != nil {
			t.Fatalf("Runs = %v", err)
		}
		if len(page.Items) != 1 {
			t.Fatalf("runs = %+v, want one", page.Items)
		}
		run := page.Items[0]
		if run.Ref.ID != 41414016210 || run.WorkflowPath != ".github/workflows/weekly.yaml" || run.Branch != "main" ||
			run.State != forgeapi.RunCompleted || run.Conclusion != forgeapi.CheckPassing || run.Trigger != forgeapi.TriggerSchedule {
			t.Errorf("run = %+v, want 41414016210 of weekly.yaml on main, completed and passing, by schedule", run)
		}
		reqs := sent(f, "GET /repos/"+feedRepo+"/actions/runs")
		if len(reqs) != 1 {
			t.Fatalf("run requests = %+v, want one", reqs)
		}
		q, err := url.ParseQuery(reqs[0].Query)
		if err != nil {
			t.Fatal(err)
		}
		bound, err := time.Parse(time.RFC3339, strings.TrimPrefix(q.Get("created"), ">="))
		if err != nil || !bound.Equal(since) {
			t.Errorf("run request created=%q, want >= %s", q.Get("created"), since)
		}
	})
	t.Run("a signed-out connection sends nothing", func(t *testing.T) {
		before := len(f.Requests())
		gone := trigger.Feed{Connection: MakeID(KindGitHub, "ghe.example"), Selector: feedRepo}
		if _, err := src.OpenIssues(t.Context(), gone, ""); !errors.Is(err, errNotLoggedIn) {
			t.Errorf("OpenIssues on an unknown connection = %v, want errNotLoggedIn", err)
		}
		if got := f.Requests(); len(got) != before {
			t.Errorf("the unknown connection sent %+v", got[before:])
		}
	})
}

type probeKey struct{}

// TestAttemptObserverSeesFeedReads pins that a connection signed in after ObserveAttempts reports each attempt of a
// feed read under its id, with the caller's context values, which is how the trigger budget tells its reads apart.
func TestAttemptObserverSeesFeedReads(t *testing.T) {
	f := feedGitHub(t)
	h := newConnectHarness(t, reach(f)...)
	var mu sync.Mutex
	var seen []string
	h.m.ObserveAttempts(func(conn string) forgeapi.AttemptHook {
		return forgeapi.AttemptHook{Before: func(ctx context.Context, a forgeapi.Attempt) error {
			if v, _ := ctx.Value(probeKey{}).(string); v != "" {
				mu.Lock()
				seen = append(seen, conn+" "+v+" "+a.Op)
				mu.Unlock()
			}
			return nil
		}}
	})
	id := h.signedIn(t, KindGitHub, "", "feed-secret", "")
	ctx := context.WithValue(t.Context(), probeKey{}, "trigger")
	if _, err := NewFeedSource(h.m).OpenIssues(ctx, trigger.Feed{Connection: id, Selector: feedRepo}, ""); err != nil {
		t.Fatalf("OpenIssues = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := id + " trigger ListIssues"
	if len(seen) == 0 || slices.ContainsFunc(seen, func(s string) bool { return s != want }) {
		t.Errorf("observed %q, want every attempt as %q", seen, want)
	}
}
