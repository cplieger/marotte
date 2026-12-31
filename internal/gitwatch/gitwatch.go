// Package gitwatch looks at a git site for one trigger of a Bot. A look reads what is there now, compares it with the
// small note the look before left, and answers what happened in between and the next note. It stores nothing.
package gitwatch

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/marotte/internal/rule"
)

const (
	// overlap is how far before the newest time a site named the next look begins: a list can lag behind a change, and
	// what changes while its pages are read is on none of them.
	overlap = 5 * time.Minute
	// firstLook is how far back the first look reads. It tells nothing, so this only has to be more than the clocks of
	// marotte and the site can lie apart.
	firstLook = time.Hour
	// maxPages ends a walk that does not reach the last look. At GitHub it passes the 1,000 rows a search lists.
	maxPages = 40
	// maxOpen is how many runs that have not ended a note holds, each of which can cost a request of its own.
	maxOpen = 200
	// maxNoteBytes is what rule.TriggerState's Cursor may hold.
	maxNoteBytes = 16 << 10
	// keptShare is the part of a site's budget no look touches: one of keptShare.
	keptShare = 5
)

// anew is why a look does not tell what happened since the last one.
const anew = "More happened there since the last look than marotte can go through, so this trigger starts anew from now"

var (
	errBudget      = errors.New("this account has used most of the requests the site allows it, so marotte waits until they are given back")
	errCut         = errors.New("the site answered only a part of its list")
	errNoTime      = errors.New("this site does not say when a run began. Gitea does from version 28 on")
	errTooManyOpen = fmt.Errorf("more than %d runs there have not ended, which is more than marotte can follow. Name a workflow file or a branch", maxOpen)
	// errTooMuch is a list that ends before it reaches the last look, or a note over maxNoteBytes.
	errTooMuch = errors.New("more happens there within an hour than marotte can go through")
)

// Site is what a look asks of a git site.
type Site interface {
	BudgetState() forgeapi.BudgetState
	ListMyPRs(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.PullRequest], error)
	ListPRs(ctx context.Context, repo forgeapi.RepoRef, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.PullRequest], error)
	ListRuns(ctx context.Context, repo forgeapi.RepoRef, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Run], error)
	PoolOf(variant string) (pool string, ok bool)
	ReadPR(ctx context.Context, repo forgeapi.RepoRef, pr forgeapi.PRRef, opts ...forgeapi.ReadOption) (forgeapi.PullRequest, error)
	ReadRun(ctx context.Context, repo forgeapi.RepoRef, run forgeapi.RunRef) (forgeapi.Run, error)
	ResolveOwner(ctx context.Context, login string) (forgeapi.Owner, error)
}

// Account is the account a look is made with.
type Account struct {
	Site Site
	// Forge is the kind of site as an event names it, Person who is signed in.
	Forge, Person string
	Family        forgeapi.Family
}

// note is what a look leaves for the next one. Times are the site's own, in Unix seconds.
type note struct {
	// Person is Account's: what one person sees says nothing about what another one does.
	Person string `json:"person"`
	// Seen are the ones made at or after From that a look has met, with when each was made.
	Seen map[string]int64 `json:"seen,omitempty"`
	// Open are the runs that had not ended.
	Open []int64 `json:"open,omitempty"`
	// At is where the next look's list begins.
	At int64 `json:"at"`
	// From is At of the look before: one that a look missed, as when it changed and moved to a page already read, is
	// news to the next.
	From int64 `json:"from"`
}

// look is one look under way.
type look struct {
	site    Site
	account *Account
	git     *rule.GitTrigger
	now     time.Time
	// met are the rows of this look, since one can come on two pages.
	met    map[string]bool
	found  []happening
	last   note
	next   note
	newest int64
	// first is a look with no note to compare with. It notes what is there and tells nothing.
	first bool
}

// happening is one event before it has its name.
type happening struct {
	event func() rule.QueuedEvent
	at    int64
}

// Look looks at a's site for t, a trigger of spec, whose last look left the note last. An error says why the look could
// not be finished: the note stays, so the next look tells what this one could not.
func Look(ctx context.Context, a *Account, spec *rule.Spec, t *rule.Trigger, last json.RawMessage, now time.Time) (rule.Found, error) {
	found, first, err := once(ctx, a, spec, t, last, now)
	if first || !errors.Is(err, errTooMuch) {
		return found, err
	}
	found, _, err = once(ctx, a, spec, t, nil, now)
	found.Anew = anew
	return found, err
}

// once is one look. first says that it had no note of this account's to compare with.
func once(ctx context.Context, a *Account, spec *rule.Spec, t *rule.Trigger, last json.RawMessage, now time.Time,
) (found rule.Found, first bool, err error) {
	l := &look{site: a.Site, account: a, git: t.Look(), now: now, met: map[string]bool{}}
	l.first = json.Unmarshal(last, &l.last) != nil || l.last.Person != a.Person
	if l.first {
		from := now.Add(-firstLook).Unix()
		l.last = note{Person: a.Person, At: from, From: from}
	}
	l.newest = l.last.At
	l.next = note{Person: a.Person, Seen: map[string]int64{}}
	if t.Kind == rule.KindPROpened {
		err = l.pullRequests(ctx, spec, t)
	} else {
		err = l.runs(ctx, spec, t)
	}
	if err != nil {
		return rule.Found{}, l.first, err
	}
	if found.Note = l.leave(l.last.At); len(found.Note) > maxNoteBytes {
		found.Note = l.leave(l.next.At)
	}
	if len(found.Note) > maxNoteBytes {
		return rule.Found{}, l.first, errTooMuch
	}
	slices.SortStableFunc(l.found, func(a, b happening) int { return cmp.Compare(a.at, b.at) })
	for _, h := range l.found {
		found.Events = append(found.Events, h.event())
	}
	return found, l.first, nil
}

// leave is the note for the next look, with what was seen of the ones made at or after from. It keeps what the last note
// had seen and this look did not meet, since a list can lag.
func (l *look) leave(from int64) json.RawMessage {
	l.next.At, l.next.From = max(l.last.At, l.newest-int64(overlap.Seconds())), from
	for key, made := range l.last.Seen {
		if _, ok := l.next.Seen[key]; !ok {
			l.next.Seen[key] = made
		}
	}
	for key, made := range l.next.Seen {
		if made < from {
			delete(l.next.Seen, key)
		}
	}
	slices.Sort(l.next.Open)
	out, _ := json.Marshal(&l.next) // strings and numbers always marshal
	return out
}

// fresh reports whether what key names, made at made, is news since the last look, and notes it as seen.
func (l *look) fresh(key string, made int64) bool {
	l.next.Seen[key] = made
	_, seen := l.last.Seen[key]
	return !l.first && !seen && made >= l.last.From
}

// saw takes in a time the site named. One ahead of now says nothing about how far the list goes: some sites let a person
// date a change.
func (l *look) saw(at time.Time) {
	if !at.After(l.now) {
		l.newest = max(l.newest, at.Unix())
	}
}

// again reports whether this look has met key before.
func (l *look) again(key string) bool {
	was := l.met[key]
	l.met[key] = true
	return was
}

// afford refuses a request while less than one of keptShare is left of the budget that variant draws on. A site that names
// no budget is asked.
func (l *look) afford(variant string) error {
	pool, ok := l.site.PoolOf(variant)
	if !ok {
		return nil
	}
	for _, p := range l.site.BudgetState().Pools {
		if p.Name == pool && p.Limit > 0 && p.Remaining*keptShare < p.Limit {
			return errBudget
		}
	}
	return nil
}

// walk reads list, whose budget is variant's, page by page and hands each row to take, until the list ends or take has
// seen enough of it.
func walk[T any](ctx context.Context, l *look, variant string, list func(context.Context, ...forgeapi.ListOption) (forgeapi.Page[T], error),
	take func(*T) (enough bool, err error), opts ...forgeapi.ListOption,
) error {
	at := opts
	for range maxPages {
		if err := l.afford(variant); err != nil {
			return err
		}
		p, err := list(ctx, at...)
		if err != nil {
			return err
		}
		enough, err := takePage(&p, take)
		if err != nil {
			return err
		}
		if enough || p.Next == "" {
			return nil
		}
		at = append(slices.Clip(opts), forgeapi.WithAfter(p.Next))
	}
	return errTooMuch
}

func takePage[T any](p *forgeapi.Page[T], take func(*T) (enough bool, err error)) (enough bool, err error) {
	if err := cut(p.Partial); err != nil {
		return false, err
	}
	for i := range p.Items {
		e, err := take(&p.Items[i])
		if err != nil {
			return false, err
		}
		enough = enough || e
	}
	return enough, nil
}

// cut is what p says about a list: nil for a whole one, and for one that leaves out only what this account may not see,
// which it will not see at the next look either.
func cut(p *forgeapi.Partial) error {
	if p == nil {
		return nil
	}
	switch p.Reason {
	case forgeapi.PartialSSOWithheld, forgeapi.PartialTokenScoped, forgeapi.PartialProfileHidden, forgeapi.PartialForbidden:
		return nil
	case forgeapi.PartialResultWindow, forgeapi.PartialPaginationCap:
		return errTooMuch
	case forgeapi.PartialBudget, forgeapi.PartialRateLimited, forgeapi.PartialReserveHeld:
		return errBudget
	default:
		return errCut
	}
}

func (l *look) pullRequests(ctx context.Context, spec *rule.Spec, t *rule.Trigger) error {
	opts := []forgeapi.ListOption{
		forgeapi.WithState(forgeapi.ListStateAll), forgeapi.WithUpdatedSince(time.Unix(l.last.At, 0)),
		forgeapi.WithMergeState(false), forgeapi.WithReviews(false),
	}
	list, variant := l.site.ListMyPRs, "ListMyPRs:owner"
	if l.git.Repo == "" {
		// GitHub answers an owner it does not know with an empty list.
		if err := l.afford("ResolveOwner"); err != nil {
			return err
		}
		if _, err := l.site.ResolveOwner(ctx, l.git.Owner); err != nil {
			return err
		}
		opts = append(opts, forgeapi.WithOwner(l.git.Owner))
	} else {
		repo, err := forgeapi.RepoAt(l.account.Family, l.git.Repo)
		if err != nil {
			return err
		}
		variant = "ListPRs"
		list = func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.PullRequest], error) {
			return l.site.ListPRs(ctx, repo, opts...)
		}
	}
	return walk(ctx, l, variant, list, func(pr *forgeapi.PullRequest) (bool, error) {
		return false, l.pullRequest(ctx, spec, t, pr)
	}, opts...)
}

func (l *look) pullRequest(ctx context.Context, spec *rule.Spec, t *rule.Trigger, pr *forgeapi.PullRequest) error {
	key := strconv.FormatInt(pr.RepoForgeID, 10) + "#" + strconv.Itoa(pr.Ref.Number)
	if l.again(key) {
		return nil
	}
	l.saw(pr.UpdatedAt)
	made := pr.CreatedAt.Unix()
	author := l.login(pr)
	if !l.fresh(key, made) || !slices.ContainsFunc(l.git.Authors, func(a string) bool { return strings.EqualFold(a, author) }) {
		return nil
	}
	if pr.SourceBranch == "" {
		// The list of an owner's pull requests names no branches at Gitea and Forgejo.
		if err := l.afford("ReadPR"); err != nil {
			return err
		}
		whole, err := l.site.ReadPR(ctx, pr.Repo, pr.Ref)
		if err != nil {
			return err
		}
		pr = &whole
	}
	ev := rule.PROpened{
		RepoID: pr.RepoForgeID, Repo: cmp.Or(pr.Repo.DisplayPath, pr.Repo.Selector, l.git.Repo), URL: pr.WebURL, Title: pr.Title, Author: author, AuthorKind: pr.AuthorKind.String(),
		SourceBranch: pr.SourceBranch, TargetBranch: pr.TargetBranch, Number: pr.Ref.Number, Draft: pr.Draft,
		Labels: make([]string, len(pr.Labels)),
	}
	for i := range pr.Labels {
		ev.Labels[i] = pr.Labels[i].Name
	}
	l.found = append(l.found, happening{at: made, event: func() rule.QueuedEvent {
		return rule.PROpenedEvent(*spec, *t, l.account.Forge, &ev, l.now)
	}})
	return nil
}

// login is pr's author as the site shows it. GitHub's lists leave out the "[bot]" of an App, and without it an App and
// the person of that name are one login.
func (l *look) login(pr *forgeapi.PullRequest) string {
	const mark = "[bot]"
	if l.account.Family == forgeapi.FamilyGitHub && pr.AuthorKind == forgeapi.AccountKindBot && !strings.HasSuffix(pr.Author, mark) {
		return pr.Author + mark
	}
	return pr.Author
}

func (l *look) runs(ctx context.Context, spec *rule.Spec, t *rule.Trigger) error {
	repo, err := forgeapi.RepoAt(l.account.Family, l.git.Repo)
	if err != nil {
		return err
	}
	var opts []forgeapi.ListOption
	if l.git.Workflow != "" {
		opts = append(opts, forgeapi.WithWorkflow(l.git.Workflow))
	}
	if l.git.Branch != "" {
		opts = append(opts, forgeapi.WithBranch(l.git.Branch))
	}
	list := func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Run], error) {
		return l.site.ListRuns(ctx, repo, opts...)
	}
	if l.first {
		// One that began long before the rule can lie behind any number of newer ones.
		for _, state := range []forgeapi.RunState{forgeapi.RunInProgress, forgeapi.RunQueued} {
			failed := walk(ctx, l, "ListRuns", list, func(r *forgeapi.Run) (bool, error) {
				return false, l.run(spec, t, r)
			}, append(slices.Clip(opts), forgeapi.WithRunState(state))...)
			if failed != nil {
				return failed
			}
		}
	}
	err = walk(ctx, l, "ListRuns", list, func(r *forgeapi.Run) (bool, error) {
		if r.CreatedAt.IsZero() {
			return false, errNoTime
		}
		// The list comes newest first.
		return r.CreatedAt.Unix() < l.last.From, l.run(spec, t, r)
	}, opts...)
	if err != nil {
		return err
	}
	return l.unlisted(ctx, spec, t, repo)
}

// unlisted asks for each run that had not ended and that the list did not name.
func (l *look) unlisted(ctx context.Context, spec *rule.Spec, t *rule.Trigger, repo forgeapi.RepoRef) error {
	for _, id := range l.last.Open {
		if l.met[strconv.FormatInt(id, 10)] {
			continue
		}
		if err := l.afford("ReadRun"); err != nil {
			return err
		}
		r, err := l.site.ReadRun(ctx, repo, forgeapi.RunRef{ID: id})
		if gone(err) {
			continue
		}
		if err != nil {
			return err
		}
		if err := l.run(spec, t, &r); err != nil {
			return err
		}
	}
	return nil
}

// gone reports a run that was deleted.
func gone(err error) bool {
	fe, ok := errors.AsType[*forgeapi.Error](err)
	return ok && fe.Kind == forgeapi.KindNotFound
}

func (l *look) run(spec *rule.Spec, t *rule.Trigger, r *forgeapi.Run) error {
	key := strconv.FormatInt(r.Ref.ID, 10)
	if l.again(key) || (!l.git.Outsiders && !trusted(r.Trigger)) {
		return nil
	}
	made := r.CreatedAt.Unix()
	l.saw(r.CreatedAt)
	if r.State != forgeapi.RunCompleted {
		if len(l.next.Open) == maxOpen {
			return errTooManyOpen
		}
		l.next.Open = append(l.next.Open, r.Ref.ID)
		return nil
	}
	fresh := l.fresh(key, made)
	result := resultOf(r.Conclusion)
	if (!fresh && !slices.Contains(l.last.Open, r.Ref.ID)) || !slices.Contains(l.git.Results, result) {
		return nil
	}
	ev := rule.RunConcluded{
		Repo: l.git.Repo, URL: r.WebURL, Title: r.Title, Branch: r.Branch, Workflow: r.WorkflowPath, WorkflowName: r.Name,
		RunTrigger: r.Trigger.String(), HeadSHA: r.HeadSHA, Result: result, ID: r.Ref.ID, Attempt: r.StartedAt,
	}
	if ev.Attempt.IsZero() {
		// GitLab's list does not say when a pipeline started, and an ended one changes no more.
		ev.Attempt = r.UpdatedAt
	}
	l.found = append(l.found, happening{at: made, event: func() rule.QueuedEvent {
		return rule.RunConcludedEvent(*spec, *t, l.account.Forge, &ev, l.now)
	}})
	return nil
}

func resultOf(c forgeapi.CheckState) rule.RunResult {
	switch c {
	case forgeapi.CheckPassing:
		return rule.ResultSuccess
	case forgeapi.CheckFailing:
		return rule.ResultFailure
	case forgeapi.CheckCancelled:
		return rule.ResultCancelled
	default:
		return rule.ResultSkipped
	}
}

// trusted reports a run that no pull request or comment started, whose text can be a stranger's.
func trusted(t forgeapi.RunTrigger) bool {
	switch t {
	case forgeapi.TriggerPush, forgeapi.TriggerSchedule, forgeapi.TriggerManual:
		return true
	default:
		return false
	}
}
