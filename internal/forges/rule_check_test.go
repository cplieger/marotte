package forges

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/marotte/internal/launchrule"
)

const ruleRepo = "cplieger/animap"

// ruleGitHub is testGitHub serving owner/name, its issues on or off.
func ruleGitHub(t *testing.T, owner, name string, issues bool) *githubtest.Fake {
	t.Helper()
	f := testGitHub(t)
	f.AddRepo(&githubtest.Repo{
		ID: 5, Name: name, DefaultBranch: "main", Push: true, HasIssues: issues, UpdatedAt: time.Now(),
		Owner: forgeapi.Owner{ForgeID: 9, Login: owner, Kind: forgeapi.OwnerUser},
	})
	return f
}

func eventSpec(kind launchrule.Kind) *launchrule.EventSpec {
	return &launchrule.EventSpec{Connection: MakeID(KindGitHub, "github.com"), Repo: ruleRepo, Kind: kind}
}

// refusal is CheckEventRule's answer as a *launchrule.ForgeCheckError, failing the test on any other.
func refusal(t *testing.T, err error) *launchrule.ForgeCheckError {
	t.Helper()
	fe, ok := errors.AsType[*launchrule.ForgeCheckError](err)
	if !ok {
		t.Fatalf("CheckEventRule = %v, want a *launchrule.ForgeCheckError", err)
	}
	return fe
}

// listsRead is how many list reads f answered on ruleRepo's issues and runs.
func listsRead(f *githubtest.Fake) int {
	return f.Sent("GET /repos/"+ruleRepo+"/issues") + f.Sent("GET /repos/"+ruleRepo+"/actions/runs")
}

func TestCheckRefusal_WordsEachFailure(t *testing.T) {
	for name, tc := range map[string]struct {
		err         error
		affordances bool
		want        string
		unavailable bool
	}{
		"a repository read not found": {
			err: &forgeapi.Error{Kind: forgeapi.KindNotFound, Status: 404}, affordances: true,
			want: "The connection can't read this repository",
		},
		"a repository read forbidden": {
			err: &forgeapi.Error{Kind: forgeapi.KindForbidden, Status: 403}, affordances: true,
			want: "The connection can't read this repository",
		},
		"a repository not visible": {
			err: &forgeapi.Error{Kind: forgeapi.KindUpstream, Code: forgeapi.CodeRepoOrPRNotVisible}, affordances: true,
			want: "The connection can't read this repository",
		},
		"a list read forbidden": {
			err:  &forgeapi.Error{Kind: forgeapi.KindForbidden, Status: 403, Message: "Resource not accessible by personal access token"},
			want: "The forge refused this rule's read (status 403)",
		},
		"a token missing named permissions": {
			err: &forgeapi.Error{
				Kind: forgeapi.KindForbidden, Code: forgeapi.CodeScopeInsufficient, Status: 403, Needs: []string{"actions=read", "metadata=read"},
			},
			want: "The token is missing a permission this rule needs: actions=read, metadata=read. Add it to the token on the forge",
		},
		"a token missing an unnamed permission": {
			err:  &forgeapi.Error{Kind: forgeapi.KindForbidden, Code: forgeapi.CodeScopeInsufficient},
			want: "The token is missing a permission this rule needs. Add it to the token on the forge",
		},
		"a Gitea that lists runs undated": {
			err:  &forgeapi.Error{Kind: forgeapi.KindUpstream, Code: forgeapi.CodeRunUndated},
			want: "This Gitea lists runs with no creation time, so marotte cannot watch them for a finished run",
		},
		"a credential that needs a reconnect": {
			err: &forgeapi.Error{Kind: forgeapi.KindUnauthorized, Code: forgeapi.CodeReconnectRequired}, affordances: true,
			want: "This rule's forge asks you to reconnect in Settings → Integrations",
		},
		"a rate limit": {
			err: &forgeapi.Error{Kind: forgeapi.KindRateLimited, Status: 429}, affordances: true,
			want: "The forge is limiting requests; try again later", unavailable: true,
		},
		"a transient read": {
			err:  &forgeapi.Error{Kind: forgeapi.KindTransient, Retryable: true},
			want: "The forge did not answer; try again", unavailable: true,
		},
		"a server error": {
			err: &forgeapi.Error{Kind: forgeapi.KindUpstream, Status: 502, Retryable: true}, affordances: true,
			want: "The forge did not answer; try again", unavailable: true,
		},
		"the library's deadline": {
			err:  context.DeadlineExceeded,
			want: "The forge did not answer; try again", unavailable: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			fe := refusal(t, checkRefusal(tc.err, tc.affordances))
			if fe.Text != tc.want || fe.Unavailable != tc.unavailable {
				t.Errorf("checkRefusal = %+v, want %q, unavailable %t", fe, tc.want, tc.unavailable)
			}
		})
	}
}

func TestSaveRefusesUnreadableRepo(t *testing.T) {
	f := testGitHub(t)
	fe := refusal(t, recordManager(t, f).CheckEventRule(t.Context(), eventSpec(launchrule.KindRunConcluded)))
	if fe.Unavailable || fe.Text != "The connection can't read this repository" {
		t.Errorf("refusal = %+v, want the unreadable-repository sentence", fe)
	}
	if n := listsRead(f); n != 0 {
		t.Errorf("%d list reads after the repository refused, want none", n)
	}
}

func TestSaveRateLimitedAnswersUnavailable(t *testing.T) {
	f := ruleGitHub(t, "cplieger", "animap", true)
	f.Answer("GET /repos/"+ruleRepo, http.StatusTooManyRequests, http.Header{"Retry-After": {"60"}}, `{"message":"slow down"}`)
	fe := refusal(t, recordManager(t, f).CheckEventRule(t.Context(), eventSpec(launchrule.KindRunConcluded)))
	if !fe.Unavailable {
		t.Errorf("refusal = %+v, want one a later save may pass", fe)
	}
}

func TestSaveRefusesIssuesOff(t *testing.T) {
	f := ruleGitHub(t, "cplieger", "animap", false)
	m := recordManager(t, f)
	for _, kind := range []launchrule.Kind{launchrule.KindIssueLabeled, launchrule.KindIssueOpened} {
		fe := refusal(t, m.CheckEventRule(t.Context(), eventSpec(kind)))
		if fe.Unavailable || fe.Text != "This repository has issues turned off" {
			t.Errorf("%s: refusal = %+v, want issues turned off", kind, fe)
		}
	}
	if n := listsRead(f); n != 0 {
		t.Errorf("%d list reads for a repository with issues off, want none", n)
	}
	t.Run("a pull-request rule does not need issues", func(t *testing.T) {
		if err := m.CheckEventRule(t.Context(), eventSpec(launchrule.KindPRLabeled)); err != nil {
			t.Errorf("CheckEventRule(pr_labeled) = %v, want nil", err)
		}
	})
}

func TestSaveRefusesSignedOutConnection(t *testing.T) {
	t.Run("no such connection", func(t *testing.T) {
		ev := eventSpec(launchrule.KindRunConcluded)
		ev.Connection = MakeID(KindGitHub, "ghe.example.test")
		fe := refusal(t, recordManager(t, testGitHub(t)).CheckEventRule(t.Context(), ev))
		if fe.Unavailable || fe.Text != "Connect this rule's forge in Settings → Integrations first" {
			t.Errorf("refusal = %+v, want the connect sentence", fe)
		}
	})
	t.Run("persistence unusable", func(t *testing.T) {
		m := recordManager(t, testGitHub(t))
		widenStore(t, m)
		fe := refusal(t, m.CheckEventRule(t.Context(), eventSpec(launchrule.KindRunConcluded)))
		if fe.Unavailable || fe.Text != "Connect this rule's forge in Settings → Integrations first" {
			t.Errorf("refusal = %+v, want the connect sentence", fe)
		}
	})
}

// Each kind reads the list its poll walks once; a run rule's read is bounded to
// the last hour, a pull-request rule's reads no reviews.
func TestSaveReadsTheKindsList(t *testing.T) {
	f := ruleGitHub(t, "cplieger", "animap", true)
	m := recordManager(t, f)
	start := time.Now()
	for _, kind := range []launchrule.Kind{
		launchrule.KindIssueLabeled, launchrule.KindPROpened, launchrule.KindRunConcluded,
	} {
		if err := m.CheckEventRule(t.Context(), eventSpec(kind)); err != nil {
			t.Fatalf("CheckEventRule(%s) = %v, want nil", kind, err)
		}
	}
	if n := f.Sent("GET /repos/" + ruleRepo + "/issues"); n != 1 {
		t.Errorf("issue list reads = %d, want 1", n)
	}
	docs := sent(f, "POST /graphql")
	if len(docs) == 0 || !strings.Contains(docs[len(docs)-1].Body, `"reviews":false`) {
		t.Errorf("pull request documents = %+v, want the list asking reviews false", docs)
	}
	runs := sent(f, "GET /repos/"+ruleRepo+"/actions/runs")
	if len(runs) != 1 {
		t.Fatalf("run list reads = %+v, want 1", runs)
	}
	q, err := url.ParseQuery(runs[0].Query)
	if err != nil {
		t.Fatal(err)
	}
	since, err := time.Parse(time.RFC3339, strings.TrimPrefix(q.Get("created"), ">="))
	if err != nil || since.Before(start.Add(-time.Hour-time.Minute)) || since.After(time.Now().Add(-time.Hour)) {
		t.Errorf("runs read created=%q, want an hour before the save", q.Get("created"))
	}
}

// launchrule keeps its own copy of the forge kinds a connection id may name; every kind here must pass it.
func TestEveryForgeKindIsAnEventRuleConnection(t *testing.T) {
	for _, kind := range allKinds() {
		rule := launchrule.Rule{Source: "bundled://nightly", When: launchrule.When{Event: &launchrule.EventSpec{
			Connection: MakeID(kind, "git.example.org"), Repo: ruleRepo, Kind: launchrule.KindRunConcluded,
			Filter: launchrule.Filter{Result: []string{"success"}},
		}}}
		if err := rule.Normalize(); err != nil {
			t.Errorf("a %s connection's run_concluded rule: Normalize = %v, want nil", kind, err)
		}
	}
}
