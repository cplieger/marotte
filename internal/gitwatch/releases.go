package gitwatch

import (
	"context"
	"slices"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/marotte/internal/rule"
)

// releaseRows is how many of the newest releases each look reads: one can wait as a draft for long before it comes out,
// and keeps its place on the list.
const releaseRows = 100

// releases looks for releases that came out. The note's Has are those that had not: drafts, and early versions while the
// rule leaves these out, since one can become the version itself.
func (l *look) releases(ctx context.Context, spec *rule.Spec, t *rule.Trigger) error {
	repo, err := forgeapi.RepoAt(l.account.Family, l.git.Repo)
	if err != nil {
		return err
	}
	rows := 0
	return walk(ctx, l, "ListReleases", func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Release], error) {
		return l.site.ListReleases(ctx, repo, opts...)
	}, func(r *forgeapi.Release) (bool, error) {
		rows++
		at := r.PublishedAt
		if r.CreatedAt.After(at) {
			// GitLab lets a person date a release back.
			at = r.CreatedAt
		}
		if !l.again(r.TagName) {
			l.release(spec, t, r, at.Unix())
		}
		return rows >= releaseRows && at.Unix() < l.last.From, nil
	})
}

func (l *look) release(spec *rule.Spec, t *rule.Trigger, r *forgeapi.Release, at int64) {
	if r.Draft || at > l.now.Unix() || (r.Prerelease && !l.git.Prereleases) {
		l.next.Has = append(l.next.Has, r.TagName)
		return
	}
	l.newest = max(l.newest, at)
	fresh := l.fresh(r.TagName, at)
	if !fresh && !slices.Contains(l.last.Has, r.TagName) {
		return
	}
	ev := rule.ReleasePublished{Repo: l.git.Repo, URL: r.WebURL, Tag: r.TagName, Name: r.Name, Prerelease: r.Prerelease}
	l.found = append(l.found, happening{at: at, event: func() rule.QueuedEvent {
		return rule.ReleaseEvent(*spec, *t, l.account.Forge, &ev, l.now)
	}})
}
