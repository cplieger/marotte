package composition

import (
	"context"
	"sync"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/toolbelt/v3"
)

// toolsGitHub answers the tools engine's reads of github.com as the account that is connected there at the read, and
// without one while there is none, which GitHub limits to 60 an hour.
type toolsGitHub struct {
	account func() *forgeapi.Client
	// open opens the client without an account, at the first read that needs it.
	open func(context.Context) (*forgeapi.Client, error)
	anon *forgeapi.Client
	mu   sync.Mutex
}

var _ toolbelt.ForgeReader = (*toolsGitHub)(nil)

func newToolsGitHub(account func() *forgeapi.Client) *toolsGitHub {
	return &toolsGitHub{account: account, open: func(ctx context.Context) (*forgeapi.Client, error) {
		return forgeapi.Open(ctx, forgeapi.Connection{
			WebBaseURL: "https://github.com", APIBaseURL: "https://api.github.com", Anonymous: true,
		})
	}}
}

// ForgeClient is the connected account's client, nil without one. The engine asks through it who built a file.
func (g *toolsGitHub) ForgeClient() *forgeapi.Client { return g.account() }

func (g *toolsGitHub) client(ctx context.Context) (*forgeapi.Client, error) {
	if c := g.account(); c != nil {
		return c, nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.anon == nil {
		c, err := g.open(ctx)
		if err != nil {
			return nil, err
		}
		g.anon = c
	}
	return g.anon, nil
}

func (g *toolsGitHub) LatestRelease(ctx context.Context, repo forgeapi.RepoRef) (forgeapi.Release, error) {
	c, err := g.client(ctx)
	if err != nil {
		return forgeapi.Release{}, err
	}
	return c.LatestRelease(ctx, repo)
}

func (g *toolsGitHub) ReleaseByTag(ctx context.Context, repo forgeapi.RepoRef, tag string) (forgeapi.Release, error) {
	c, err := g.client(ctx)
	if err != nil {
		return forgeapi.Release{}, err
	}
	return c.ReleaseByTag(ctx, repo, tag)
}

func (g *toolsGitHub) ListReleases(ctx context.Context, repo forgeapi.RepoRef, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Release], error) {
	c, err := g.client(ctx)
	if err != nil {
		return forgeapi.Page[forgeapi.Release]{}, err
	}
	return c.ListReleases(ctx, repo, opts...)
}

func (g *toolsGitHub) ListTags(ctx context.Context, repo forgeapi.RepoRef, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Tag], error) {
	c, err := g.client(ctx)
	if err != nil {
		return forgeapi.Page[forgeapi.Tag]{}, err
	}
	return c.ListTags(ctx, repo, opts...)
}
