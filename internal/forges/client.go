package forges

import (
	"context"

	"github.com/cplieger/forgeapi/v3"
)

// connReadCacheBytes bounds each connection's read cache: marotte asks again for few answers per connection (the first
// pages of repositories, the merge settings of opened repositories, GitLab's lists), GitHub's pull requests are GraphQL,
// which is never cached, and forgeapi keeps no entry over a quarter of the bound, far above any page. An eviction costs
// one full read, never a wrong answer.
const connReadCacheBytes = 8 << 20

// site is what marotte calls on a git site, which client answers for every kind.
type site interface {
	BudgetState() forgeapi.BudgetState
	Caps() forgeapi.ConnectionCaps
	ClosePR(ctx context.Context, repo forgeapi.RepoRef, pr forgeapi.PRRef) (forgeapi.PullRequest, error)
	Close()
	CloseIssue(ctx context.Context, repo forgeapi.RepoRef, issue forgeapi.IssueRef, req forgeapi.IssueClose) (forgeapi.Issue, error)
	CommitStatus(ctx context.Context, repo forgeapi.RepoRef, ref string) (forgeapi.CommitChecks, error)
	CreateIssue(ctx context.Context, repo forgeapi.RepoRef, req forgeapi.NewIssue) (forgeapi.Issue, error)
	CreatePR(ctx context.Context, repo forgeapi.RepoRef, req forgeapi.NewPullRequest) (forgeapi.PullRequest, error)
	CreateRelease(ctx context.Context, repo forgeapi.RepoRef, req forgeapi.NewRelease) (forgeapi.Release, error)
	GrantCaps(ctx context.Context, opts ...forgeapi.GrantOption) (forgeapi.GrantCaps, error)
	ListIssues(ctx context.Context, repo forgeapi.RepoRef, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Issue], error)
	ListLabels(ctx context.Context, repo forgeapi.RepoRef, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Label], error)
	ListMyPRs(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.PullRequest], error)
	ListPRs(ctx context.Context, repo forgeapi.RepoRef, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.PullRequest], error)
	ListReleases(ctx context.Context, repo forgeapi.RepoRef, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Release], error)
	ListRepos(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Repository], error)
	Merge(ctx context.Context, repo forgeapi.RepoRef, pr forgeapi.PRRef, req *confirmed) (mergeAnswer, error)
	MergeEnd(ctx context.Context, repo forgeapi.RepoRef, pr forgeapi.PRRef, repoForgeID int64, t forgeapi.MergeTicket) (mergeAnswer, error)
	MergeStatus(ctx context.Context, repo forgeapi.RepoRef, pr forgeapi.PRRef, repoForgeID int64) (forgeapi.MergeStatus, error)
	MergeTarget(ctx context.Context, repo forgeapi.RepoRef, pr forgeapi.PRRef) (mergeTarget, error)
	ReadPR(ctx context.Context, repo forgeapi.RepoRef, pr forgeapi.PRRef, opts ...forgeapi.ReadOption) (forgeapi.PullRequest, error)
	ReopenPR(ctx context.Context, repo forgeapi.RepoRef, pr forgeapi.PRRef) (forgeapi.PullRequest, error)
	RepoAffordances(ctx context.Context, repo forgeapi.RepoRef) (forgeapi.RepoAffordances, error)
	RerunFailedChecks(ctx context.Context, repo forgeapi.RepoRef, pr forgeapi.PRRef, headSHA string) error
	Whoami(ctx context.Context) (forgeapi.Account, error)
}

var _ site = client{}

// openSite opens the client of a connection, which can ask the site a few questions first.
type openSite func(ctx context.Context, conn forgeapi.Connection, opts ...forgeapi.Option) (site, error)

func openClient(ctx context.Context, conn forgeapi.Connection, opts ...forgeapi.Option) (site, error) {
	c, err := forgeapi.Open(ctx, conn, opts...)
	if err != nil {
		return nil, err
	}
	return client{c}, nil
}
