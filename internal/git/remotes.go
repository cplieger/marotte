// Resolving workspace repos' origins into forge coordinates, for the PR-status poller in
// internal/forges: which repos are checked out is git knowledge, so it lives beside discoverRepos.

package git

import (
	"context"
	"log/slog"

	"github.com/cplieger/forgeapi/v3"
)

// RepoRemote is one workspace repo's origin in the coordinates a forge addresses it by: WebBase
// selects the forge connection, Slug is the owner/name path. A repo whose origin names no
// repository of at least two segments is absent.
type RepoRemote struct {
	// Name is the workspace directory ("." for the workspace root itself), the
	// name the git panel addresses the repository by.
	Name string
	// WebBase is forgeapi's Remote.WebOrigin: "" for an ssh or scp remote.
	WebBase string
	Slug    string
}

// RepoRemotes resolves every discovered workspace repo's `origin` remote.
//
// Discovery reuses cachedDiscoverRepos, so this shares the singleflighted scan
// the git views already perform rather than walking the workspace again. The one
// subprocess per repo is `git remote get-url origin`, which reads config and
// touches no network.
func (h *Handler) RepoRemotes(ctx context.Context) []RepoRemote {
	repos := h.cachedDiscoverRepos(ctx)
	out := make([]RepoRemote, 0, len(repos))
	for _, r := range repos {
		raw, err := gitCmd(ctx, r.Dir, subRemote, "get-url", remoteOrigin)
		if err != nil {
			// A repo with no origin is ordinary here (a scratch clone, a local-only
			// tree), so this is Debug rather than Warn.
			slog.Debug("git remotes: no origin", "repo", r.Name, "error", err)
			continue
		}
		rr, ok := repoRemote(r.Name, raw)
		if !ok {
			slog.Debug("git remotes: origin did not resolve to forge coordinates",
				"repo", r.Name)
			continue
		}
		out = append(out, rr)
	}
	return out
}

// repoRemote reads raw by forgeapi.ParseRemote, refusing a one-segment path: no
// forge marotte talks to addresses a repository by one segment.
func repoRemote(name, raw string) (RepoRemote, bool) {
	r, ok := forgeapi.ParseRemote(raw)
	if !ok || r.Owner() == "" {
		return RepoRemote{}, false
	}
	return RepoRemote{Name: name, WebBase: r.WebOrigin, Slug: r.Path}, true
}
