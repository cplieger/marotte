package gitwatch

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/marotte/internal/rule"
)

// item is a pull request or an issue as a look reads it.
type item struct {
	created, updated time.Time
	// pr is the row of a pull request, nil for an issue.
	pr     *forgeapi.PullRequest
	repo   forgeapi.RepoRef
	key    string
	event  rule.GitItem
	labels []forgeapi.Label
	open   bool
}

// items looks at the pull requests or issues of a repository or an owner: for new ones, or for those that got a label.
func (l *look) items(ctx context.Context, spec *rule.Spec, t *rule.Trigger) error {
	opts := []forgeapi.ListOption{
		forgeapi.WithState(forgeapi.ListStateAll), forgeapi.WithUpdatedSince(time.Unix(l.last.At, 0)),
	}
	if l.first && l.git.Label != "" {
		// Which open ones have the label already, however long ago they changed.
		opts = []forgeapi.ListOption{forgeapi.WithState(forgeapi.ListStateOpen)}
		if t.Kind == rule.KindIssueLabeled && l.git.Repo != "" {
			// Only a repository's issues can be asked for by their label.
			opts = append(opts, forgeapi.WithLabels(l.git.Label))
		}
	}
	repo, err := l.place(ctx)
	if err != nil {
		return err
	}
	if l.git.Repo == "" {
		opts = append(opts, forgeapi.WithOwner(l.git.Owner))
	}
	if t.Kind == rule.KindIssueOpened || t.Kind == rule.KindIssueLabeled {
		err = l.issues(ctx, spec, t, repo, opts)
	} else {
		err = l.pullRequests(ctx, spec, t, repo, opts)
	}
	if err != nil {
		return err
	}
	for _, key := range l.last.Has {
		if !l.met[key] {
			l.next.Has = append(l.next.Has, key)
		}
	}
	return nil
}

// place is the repository the trigger watches, none for one that watches an owner, whom the site has to know.
func (l *look) place(ctx context.Context) (forgeapi.RepoRef, error) {
	if l.git.Repo != "" {
		return forgeapi.RepoAt(l.account.Family, l.git.Repo)
	}
	// GitHub answers an owner it does not know with an empty list.
	if err := l.afford("ResolveOwner"); err != nil {
		return forgeapi.RepoRef{}, err
	}
	_, err := l.site.ResolveOwner(ctx, l.git.Owner)
	return forgeapi.RepoRef{}, err
}

func (l *look) issues(ctx context.Context, spec *rule.Spec, t *rule.Trigger, repo forgeapi.RepoRef, opts []forgeapi.ListOption) error {
	list, variant := l.site.ListMyIssues, "ListMyIssues:owner"
	if l.git.Repo != "" {
		variant = "ListIssues"
		list = func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Issue], error) {
			return l.site.ListIssues(ctx, repo, opts...)
		}
	}
	return walk(ctx, l, variant, list, func(i *forgeapi.Issue) (bool, error) {
		return false, l.item(ctx, spec, t, &item{
			created: i.CreatedAt, updated: i.UpdatedAt, key: itemKey(i.RepoForgeID, i.Ref.Number), labels: i.Labels,
			open: i.State == forgeapi.IssueStateOpen,
			event: rule.GitItem{
				RepoID: i.RepoForgeID, Repo: l.repoName(i.Repo), URL: i.WebURL, Title: i.Title, Author: l.login(i.Author, i.AuthorKind),
				AuthorKind: i.AuthorKind.String(), Number: i.Ref.Number,
			},
		})
	}, opts...)
}

func (l *look) pullRequests(ctx context.Context, spec *rule.Spec, t *rule.Trigger, repo forgeapi.RepoRef, opts []forgeapi.ListOption) error {
	list, variant := l.site.ListMyPRs, "ListMyPRs:owner"
	if l.git.Repo != "" {
		variant = "ListPRs"
		list = func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.PullRequest], error) {
			return l.site.ListPRs(ctx, repo, opts...)
		}
	}
	opts = append(opts, forgeapi.WithMergeState(false), forgeapi.WithReviews(false))
	return walk(ctx, l, variant, list, func(pr *forgeapi.PullRequest) (bool, error) {
		return false, l.item(ctx, spec, t, &item{
			created: pr.CreatedAt, updated: pr.UpdatedAt, key: itemKey(pr.RepoForgeID, pr.Ref.Number), labels: pr.Labels,
			open: pr.State == forgeapi.PRStateOpen, pr: pr, repo: pr.Repo,
			event: rule.GitItem{
				RepoID: pr.RepoForgeID, Repo: l.repoName(pr.Repo), URL: pr.WebURL, Title: pr.Title, Author: l.login(pr.Author, pr.AuthorKind),
				AuthorKind: pr.AuthorKind.String(), Number: pr.Ref.Number, Draft: pr.Draft,
				SourceBranch: pr.SourceBranch, TargetBranch: pr.TargetBranch,
			},
		})
	}, opts...)
}

func itemKey(repoID int64, number int) string {
	return strconv.FormatInt(repoID, 10) + "#" + strconv.Itoa(number)
}

func (l *look) repoName(r forgeapi.RepoRef) string {
	return cmp.Or(r.DisplayPath, r.Selector, l.git.Repo)
}

func (l *look) item(ctx context.Context, spec *rule.Spec, t *rule.Trigger, it *item) error {
	if l.again(it.key) {
		return nil
	}
	l.saw(it.updated)
	at := it.created
	if l.git.Label != "" {
		at = it.updated
		if !l.gained(it) {
			return nil
		}
	} else if !l.fresh(it.key, it.created.Unix()) || !l.counts(it.event.Author) {
		return nil
	}
	if it.pr != nil && it.pr.SourceBranch == "" {
		// The list of an owner's pull requests names no branches at Gitea and Forgejo.
		if err := l.afford("ReadPR"); err != nil {
			return err
		}
		whole, err := l.site.ReadPR(ctx, it.repo, it.pr.Ref)
		if err != nil {
			return err
		}
		it.event.SourceBranch, it.event.TargetBranch = whole.SourceBranch, whole.TargetBranch
	}
	it.event.Label, it.event.Changed = l.git.Label, it.updated
	it.event.Labels = make([]string, len(it.labels))
	for i := range it.labels {
		it.event.Labels[i] = it.labels[i].Name
	}
	l.found = append(l.found, happening{at: at.Unix(), event: func() rule.QueuedEvent {
		return rule.ItemEvent(*spec, *t, l.account.Forge, &it.event, l.now)
	}})
	return nil
}

// gained reports whether it, open, has the label now and had not at the last look, and notes that it has.
func (l *look) gained(it *item) bool {
	if !it.open || !slices.ContainsFunc(it.labels, func(n forgeapi.Label) bool { return strings.EqualFold(n.Name, l.git.Label) }) {
		return false
	}
	l.next.Has = append(l.next.Has, it.key)
	return !l.first && !slices.Contains(l.last.Has, it.key)
}

// counts reports whether the rule names author.
func (l *look) counts(author string) bool {
	return slices.ContainsFunc(l.git.Authors, func(a string) bool { return strings.EqualFold(a, author) })
}

// login is an author as the site shows it. GitHub's lists leave out the "[bot]" of an App, and without it an App and the
// person of that name are one login.
func (l *look) login(author string, kind forgeapi.AccountKind) string {
	const mark = "[bot]"
	if l.account.Family == forgeapi.FamilyGitHub && kind == forgeapi.AccountKindBot && !strings.HasSuffix(author, mark) {
		return author + mark
	}
	return author
}
