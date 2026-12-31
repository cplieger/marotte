package gitwatch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/marotte/internal/rule"
)

// releaseRows is how many of the newest releases each look reads.
const releaseRows = 100

// releases looks for releases that came out. It compares the list with the one of the last look and not their times: a
// draft and an old tag can come out with a time long past. The note's Has are all it met.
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
		if rows <= releaseRows && l.release(spec, t, r) {
			above = len(l.found)
		}
		return rows > releaseRows, nil
	})
	if err != nil {
		return err
	}
	if !l.last.Whole {
		// One below all that were known has come into sight because a newer one was removed. The first look knows none.
		l.found = l.found[:above]
	}
	l.next.Whole = rows <= releaseRows
	for _, key := range l.last.Has {
		// A list can leave one out for a while.
		if !l.met[key] && len(l.next.Has) < 2*releaseRows {
			l.next.Has = append(l.next.Has, key)
		}
	}
	return nil
}

// release takes in one row, and reports whether the last look had it, out or not.
func (l *look) release(spec *rule.Spec, t *rule.Trigger, r *forgeapi.Release) (known bool) {
	made := r.PublishedAt
	if r.Kind != forgeapi.ReleaseKindUnknown {
		// GitLab, where a person can change the date of one that is out.
		made = r.CreatedAt
	}
	key, waiting := releaseKey(r, made), releaseKey(r, time.Time{})
	out := !r.Draft && !r.PublishedAt.After(l.now) && (!r.Prerelease || l.git.Prereleases)
	if !out {
		key = waiting
	}
	if l.again(key) {
		return false
	}
	l.next.Has = append(l.next.Has, key)
	if !out || slices.Contains(l.last.Has, key) {
		return slices.Contains(l.last.Has, key)
	}
	ev := rule.ReleasePublished{Made: made, Repo: l.git.Repo, URL: r.WebURL, Tag: r.TagName, Name: r.Name, Prerelease: r.Prerelease}
	l.found = append(l.found, happening{at: r.PublishedAt.Unix(), event: func() rule.QueuedEvent {
		return rule.ReleaseEvent(*spec, *t, l.account.Forge, &ev, l.now)
	}})
	return slices.Contains(l.last.Has, waiting)
}

// releaseKey names r in a note, made then or at no time while it is not out. It is short, since a tag can be long, and
// holds the time, since a nightly build comes out again and again under one tag.
func releaseKey(r *forgeapi.Release, made time.Time) string {
	sum := sha256.Sum256([]byte(r.TagName + " " + made.UTC().Format(time.RFC3339Nano)))
	return hex.EncodeToString(sum[:8])
}
