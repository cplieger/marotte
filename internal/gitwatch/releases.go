package gitwatch

import (
	"context"
	"slices"
	"strconv"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/marotte/internal/rule"
)

// releaseRows is how many of the newest releases each look reads.
const releaseRows = 100

// releases looks for releases that came out. It compares the list with the one of the last look and not their times: a
// draft and an old tag can come out with a time long past. The note's Has are those that were out.
func (l *look) releases(ctx context.Context, spec *rule.Spec, t *rule.Trigger) error {
	repo, err := forgeapi.RepoAt(l.account.Family, l.git.Repo)
	if err != nil {
		return err
	}
	rows, above := 0, 0
	err = walk(ctx, l, "ListReleases", func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Release], error) {
		return l.site.ListReleases(ctx, repo, opts...)
	}, func(r *forgeapi.Release) (bool, error) {
		rows++
		if l.release(spec, t, r) {
			above = len(l.found)
		}
		return rows >= releaseRows, nil
	})
	if err != nil {
		return err
	}
	switch {
	case l.first:
		l.found = nil
	case !l.last.Whole:
		// One below all that were known has come into sight because a newer one was removed.
		l.found = l.found[:above]
	}
	l.next.Whole = rows < releaseRows
	for _, key := range l.last.Has {
		// A list can leave one out for a while.
		if !l.met[key] && len(l.next.Has) < 2*releaseRows {
			l.next.Has = append(l.next.Has, key)
		}
	}
	return nil
}

// release takes in one row, and reports whether it was out at the last look.
func (l *look) release(spec *rule.Spec, t *rule.Trigger, r *forgeapi.Release) (known bool) {
	// A nightly build comes out again and again under one tag.
	key := r.TagName + ":" + strconv.FormatInt(r.PublishedAt.Unix(), 10)
	if r.Draft || r.PublishedAt.After(l.now) || (r.Prerelease && !l.git.Prereleases) || l.again(key) {
		return false
	}
	l.next.Has = append(l.next.Has, key)
	if slices.Contains(l.last.Has, key) {
		return true
	}
	ev := rule.ReleasePublished{
		Published: r.PublishedAt, Repo: l.git.Repo, URL: r.WebURL, Tag: r.TagName, Name: r.Name, Prerelease: r.Prerelease,
	}
	l.found = append(l.found, happening{at: r.PublishedAt.Unix(), event: func() rule.QueuedEvent {
		return rule.ReleaseEvent(*spec, *t, l.account.Forge, &ev, l.now)
	}})
	return false
}
