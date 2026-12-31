package gitwatch

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/marotte/internal/rule"
)

// t0 is when a rule under test is armed and makes its first look.
var t0 = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

// fakeSite answers what it holds in pages of size rows, the pull requests newest change first and the runs newest first.
type fakeSite struct {
	prs     []forgeapi.PullRequest
	issues  []forgeapi.Issue
	rels    []forgeapi.Release
	runs    []forgeapi.Run
	pools   []forgeapi.PoolState
	partial *forgeapi.Partial
	// fail answers a list from its page failPage on, readFail a single read.
	fail     error
	readFail error
	size     int
	failPage int
	// spend is what each page takes off the first of pools.
	spend int
	// options is how many a list's first page is asked with, every later one having its cursor too; next is where that
	// one begins.
	options, next int
	// first is a look without a note, underWay its list of the runs that have not ended.
	first, underWay bool
	// updatedSince leaves out the pull requests that did not change since the time the look's note names, as a site does.
	updatedSince bool
	since        time.Time
	// lists counts the pages asked for, reads the single runs and pull requests.
	lists, reads int
	// between runs before each page but the first.
	between func()
}

func (f *fakeSite) BudgetState() forgeapi.BudgetState { return forgeapi.BudgetState{Pools: f.pools} }

func (*fakeSite) PoolOf(string) (string, bool) { return "core", true }

func page[T any](f *fakeSite, rows func() []T, opts []forgeapi.ListOption) (forgeapi.Page[T], error) {
	if len(opts) <= f.options || f.underWay {
		f.next = 0
	} else if f.between != nil {
		f.between()
	}
	at := f.next
	f.next += f.size
	f.lists++
	if len(f.pools) > 0 {
		f.pools = slices.Clone(f.pools)
		f.pools[0].Remaining -= f.spend
	}
	if f.fail != nil && f.lists > f.failPage {
		return forgeapi.Page[T]{}, f.fail
	}
	all := rows()
	p := forgeapi.Page[T]{Items: slices.Clone(all[min(at, len(all)):]), Partial: f.partial}
	if f.size > 0 && len(p.Items) > f.size {
		p.Items, p.Next = p.Items[:f.size], forgeapi.Cursor("next")
	}
	return p, nil
}

func (f *fakeSite) ListPRs(_ context.Context, _ forgeapi.RepoRef, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.PullRequest], error) {
	return page(f, func() []forgeapi.PullRequest {
		slices.SortStableFunc(f.prs, func(a, b forgeapi.PullRequest) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
		if f.updatedSince {
			return slices.DeleteFunc(slices.Clone(f.prs), func(p forgeapi.PullRequest) bool { return p.UpdatedAt.Before(f.since) })
		}
		return f.prs
	}, opts)
}

func (f *fakeSite) ListMyPRs(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.PullRequest], error) {
	return f.ListPRs(ctx, forgeapi.RepoRef{}, opts...)
}

func (f *fakeSite) ListIssues(_ context.Context, _ forgeapi.RepoRef, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Issue], error) {
	return page(f, func() []forgeapi.Issue { return f.issues }, opts)
}

func (f *fakeSite) ListMyIssues(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Issue], error) {
	return f.ListIssues(ctx, forgeapi.RepoRef{}, opts...)
}

func (f *fakeSite) ListReleases(_ context.Context, _ forgeapi.RepoRef, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Release], error) {
	return page(f, func() []forgeapi.Release {
		slices.SortStableFunc(f.rels, func(a, b forgeapi.Release) int { return b.CreatedAt.Compare(a.CreatedAt) })
		return f.rels
	}, opts)
}

func (f *fakeSite) ListRuns(_ context.Context, _ forgeapi.RepoRef, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Run], error) {
	if f.underWay = len(opts) == 1 && f.first; f.underWay {
		// The first look asks for those under way by their state, which the fake cannot read: it answers both states at once.
		size := f.size
		f.size = 0
		defer func() { f.size, f.underWay = size, false }()
		return page(f, func() []forgeapi.Run {
			return slices.DeleteFunc(slices.Clone(f.runs), func(r forgeapi.Run) bool { return r.State == forgeapi.RunCompleted })
		}, opts)
	}
	return page(f, func() []forgeapi.Run {
		slices.SortStableFunc(f.runs, func(a, b forgeapi.Run) int { return cmp.Compare(b.Ref.ID, a.Ref.ID) })
		return f.runs
	}, opts)
}

func (f *fakeSite) ReadPR(_ context.Context, repo forgeapi.RepoRef, pr forgeapi.PRRef, _ ...forgeapi.ReadOption) (forgeapi.PullRequest, error) {
	f.reads++
	if f.readFail != nil {
		return forgeapi.PullRequest{}, f.readFail
	}
	for i := range f.prs {
		if f.prs[i].Ref == pr && f.prs[i].Repo == repo {
			out := f.prs[i]
			out.SourceBranch, out.TargetBranch = "topic", "main"
			return out, nil
		}
	}
	return forgeapi.PullRequest{}, &forgeapi.Error{Kind: forgeapi.KindNotFound}
}

func (f *fakeSite) ReadRun(_ context.Context, _ forgeapi.RepoRef, run forgeapi.RunRef) (forgeapi.Run, error) {
	f.reads++
	if f.readFail != nil {
		return forgeapi.Run{}, f.readFail
	}
	for i := range f.runs {
		if f.runs[i].Ref.ID == run.ID {
			return f.runs[i], nil
		}
	}
	return forgeapi.Run{}, &forgeapi.Error{Kind: forgeapi.KindNotFound}
}

func (f *fakeSite) ResolveOwner(_ context.Context, login string) (forgeapi.Owner, error) {
	if login != "octocat" {
		return forgeapi.Owner{}, &forgeapi.Error{Code: forgeapi.CodeOwnerUnresolved, Message: "no such owner"}
	}
	return forgeapi.Owner{Login: login}, nil
}

// watcher makes one trigger's looks one after the other, as the engine does.
type watcher struct {
	t       *testing.T
	site    *fakeSite
	account Account
	trigger rule.Trigger
	note    json.RawMessage
	now     time.Time
}

func watch(t *testing.T, f *fakeSite, kind rule.TriggerKind, g rule.GitTrigger) *watcher {
	t.Helper()
	g.Connection = "github:github.com"
	if g.Repo == "" && g.Owner == "" {
		g.Repo = "octocat/hello"
	}
	switch kind {
	case rule.KindPROpened, rule.KindPRLabeled:
		f.options = 4
	case rule.KindIssueOpened, rule.KindIssueLabeled:
		f.options = 2
	default:
		f.options = 0
	}
	if g.Owner != "" {
		f.options++
	}
	return &watcher{
		t: t, site: f, now: t0, trigger: rule.Trigger{ID: "t1", Kind: kind, Git: &g},
		account: Account{Site: f, Forge: "github", Person: "ada", Family: forgeapi.FamilyGitHub},
	}
}

func watchPRs(t *testing.T, f *fakeSite) *watcher {
	t.Helper()
	return watch(t, f, rule.KindPROpened, rule.GitTrigger{Authors: []string{"octocat"}})
}

func watchRuns(t *testing.T, f *fakeSite) *watcher {
	t.Helper()
	return watch(t, f, rule.KindRunConcluded, rule.GitTrigger{Results: []rule.RunResult{rule.ResultFailure}})
}

func (w *watcher) look() (rule.Found, error) {
	w.site.lists, w.site.reads, w.site.since, w.site.first = 0, 0, w.now.Add(-firstLook), w.note == nil
	var last note
	if json.Unmarshal(w.note, &last) == nil {
		w.site.since = time.Unix(last.At, 0)
	}
	found, err := Look(w.t.Context(), &w.account, &rule.Spec{Name: "R"}, &w.trigger, w.note, w.now)
	if err == nil {
		w.note = found.Note
	}
	w.now = w.now.Add(5 * time.Minute)
	return found, err
}

// wants makes one look and holds the subjects of its events, a pull request's number or a run's id, against want.
func (w *watcher) wants(what string, want ...string) []rule.Event {
	w.t.Helper()
	found, err := w.look()
	if err != nil {
		w.t.Fatalf("%s: %v", what, err)
	}
	events := make([]rule.Event, len(found.Events))
	got := make([]string, len(found.Events))
	for i := range found.Events {
		ev, err := rule.DecodeEvent(found.Events[i].Data)
		if err != nil {
			w.t.Fatal(err)
		}
		events[i] = ev
		for _, name := range []string{"pr_number", "issue_number", "run_id", "tag"} {
			switch v := ev.Fields[name].(type) {
			case float64:
				got[i] = strconv.Itoa(int(v))
			case string:
				got[i] = v
			}
		}
	}
	if !slices.Equal(got, want) {
		w.t.Errorf("%s: events %v, want %v", what, got, want)
	}
	return events
}

// at is d after the first look.
func at(d time.Duration) time.Time { return t0.Add(d) }

func pr(n int, made time.Time) forgeapi.PullRequest {
	return forgeapi.PullRequest{
		Ref: forgeapi.PRRef{Number: n}, Repo: forgeapi.RepoRef{Selector: "octocat/hello"}, RepoForgeID: 1, Title: "T" + strconv.Itoa(n),
		Author: "octocat", AuthorKind: forgeapi.AccountKindUser, SourceBranch: "topic", TargetBranch: "main",
		CreatedAt: made, UpdatedAt: made, State: forgeapi.PRStateOpen,
	}
}

func issue(n int, made time.Time, labels ...string) forgeapi.Issue {
	i := forgeapi.Issue{
		Ref: forgeapi.IssueRef{Number: n}, Repo: forgeapi.RepoRef{Selector: "octocat/hello"}, RepoForgeID: 1, Title: "I" + strconv.Itoa(n),
		Author: "octocat", AuthorKind: forgeapi.AccountKindUser, CreatedAt: made, UpdatedAt: made, State: forgeapi.IssueStateOpen,
	}
	for _, l := range labels {
		i.Labels = append(i.Labels, forgeapi.Label{Name: l})
	}
	return i
}

func release(tag string, made time.Time) forgeapi.Release {
	return forgeapi.Release{TagName: tag, Name: "Version " + tag, CreatedAt: made, PublishedAt: made}
}

func run(id int64, made time.Time, end forgeapi.CheckState) forgeapi.Run {
	r := forgeapi.Run{Ref: forgeapi.RunRef{ID: id}, CreatedAt: made, Trigger: forgeapi.TriggerPush, State: forgeapi.RunCompleted, Conclusion: end}
	if end == forgeapi.CheckUnknown {
		r.State = forgeapi.RunInProgress
	}
	return r
}

const running = forgeapi.CheckUnknown

func TestLook_APullRequestIsToldOnce(t *testing.T) {
	f := &fakeSite{prs: []forgeapi.PullRequest{pr(1, at(-48*time.Hour)), pr(2, at(-time.Minute))}}
	w := watchPRs(t, f)
	w.wants("the first look, with one opened a minute ago")
	w.wants("nothing new")
	f.prs = append(f.prs, pr(3, at(8*time.Minute)), pr(4, at(7*time.Minute)))
	w.wants("two new ones, oldest first", "4", "3")
	w.wants("within the five minutes both looks read")
	f.prs[0].UpdatedAt = at(21 * time.Minute)
	w.wants("an old one that changed")
	w.wants("an hour later nothing")
}

func TestLook_APullRequestTheListShowsLate(t *testing.T) {
	f := &fakeSite{prs: []forgeapi.PullRequest{pr(1, at(-time.Minute))}}
	w := watchPRs(t, f)
	w.wants("the first look")
	// Opened before the newest change of the look, and on its list only at the one after it.
	f.prs = append(f.prs, pr(3, at(4*time.Minute+30*time.Second)))
	w.wants("the newer one", "3")
	f.prs = append(f.prs, pr(2, at(4*time.Minute)))
	w.wants("the one that came late", "2")
	kept := f.prs
	f.prs = f.prs[:1]
	w.wants("a list that lags and leaves both out")
	f.prs = kept
	w.wants("both are back")
}

func TestLook_ARepositoryWhereNothingHappenedYet(t *testing.T) {
	f := &fakeSite{}
	w := watchPRs(t, f)
	w.wants("the first look")
	w.now = at(72 * time.Hour)
	f.prs = append(f.prs, pr(1, at(71*time.Hour)))
	w.wants("the first one ever", "1")
}

// The engine writes a Bot's record only for a note that changed.
func TestLook_AQuietPlaceKeepsItsNote(t *testing.T) {
	f := &fakeSite{
		prs:  []forgeapi.PullRequest{pr(1, at(-time.Minute))},
		runs: []forgeapi.Run{run(1, at(-2*time.Minute), forgeapi.CheckFailing), run(2, at(-time.Minute), running)},
	}
	for name, w := range map[string]*watcher{"pull requests": watchPRs(t, f), "runs": watchRuns(t, f)} {
		f.options = 0
		if name == "pull requests" {
			f.options = 4
		}
		w.wants(name + ": the first look")
		w.wants(name + ": the second, which still counts from an hour before")
		was := string(w.note)
		for range 3 {
			w.wants(name + ": nothing new")
			if string(w.note) != was {
				t.Fatalf("%s: note %s, want it as it was: %s", name, w.note, was)
			}
		}
	}
}

// Somebody comments on it while the pages are read, so it moves to a page this look has behind it.
func TestLook_OneThatMovesPastTheLookIsToldByTheNext(t *testing.T) {
	f := &fakeSite{size: 2, updatedSince: true}
	w := watchPRs(t, f)
	w.wants("the first look")
	for n := 1; n <= 4; n++ {
		f.prs = append(f.prs, pr(n, at(time.Duration(n)*time.Minute)))
	}
	w.now = at(40 * time.Minute)
	busy := pr(5, at(39*time.Minute))
	busy.Author = "stranger"
	f.prs = append(f.prs, busy)
	f.between = func() {
		f.prs[slices.IndexFunc(f.prs, func(p forgeapi.PullRequest) bool { return p.Ref.Number == 1 })].UpdatedAt = at(40 * time.Minute)
	}
	w.wants("without the one that moved", "2", "3", "4")
	f.between = nil
	w.wants("which comes now", "1")
	w.wants("and once")
}

func TestLook_TheNewestOneIsDeleted(t *testing.T) {
	f := &fakeSite{updatedSince: true, prs: []forgeapi.PullRequest{pr(1, at(-10*time.Minute)), pr(2, at(-time.Minute))}}
	w := watchPRs(t, f)
	w.wants("the first look")
	f.prs = slices.DeleteFunc(f.prs, func(p forgeapi.PullRequest) bool { return p.Ref.Number == 2 })
	for range 4 {
		w.wants("an older one the first look had seen")
	}
}

func TestLook_OnlyTheNamedAuthorsCount(t *testing.T) {
	f := &fakeSite{}
	w := watch(t, f, rule.KindPROpened, rule.GitTrigger{Authors: []string{"OctoCat", "renovate[bot]"}})
	w.wants("the first look")
	by := func(n int, author string, kind forgeapi.AccountKind) forgeapi.PullRequest {
		p := pr(n, at(time.Duration(n)*time.Second))
		p.Author, p.AuthorKind = author, kind
		return p
	}
	f.prs = []forgeapi.PullRequest{
		by(1, "octocat", forgeapi.AccountKindUser),
		by(2, "stranger", forgeapi.AccountKindUser),
		by(3, "renovate", forgeapi.AccountKindUser),
		by(4, "renovate", forgeapi.AccountKindBot),
		by(5, "renovate[bot]", forgeapi.AccountKindBot),
		by(6, "octocat", forgeapi.AccountKindBot),
		by(7, "", forgeapi.AccountKindUnknown),
	}
	got := w.wants("one by each", "1", "4", "5")
	if author := got[1].Fields["author"]; author != "renovate[bot]" {
		t.Errorf("author = %v, want the App's login as the site shows it", author)
	}
}

func TestLook_AnOwnersRepositories(t *testing.T) {
	f := &fakeSite{}
	w := watch(t, f, rule.KindPROpened, rule.GitTrigger{Owner: "octocat", Authors: []string{"octocat"}})
	unread := pr(6, at(-time.Minute))
	unread.SourceBranch = ""
	f.prs = []forgeapi.PullRequest{unread}
	w.wants("the first look")
	if f.reads != 0 {
		t.Errorf("%d single reads by the first look, want none", f.reads)
	}
	a, b := pr(7, at(time.Minute)), pr(7, at(2*time.Minute))
	b.Repo.Selector, b.RepoForgeID = "octocat/other", 2
	// Gitea and Forgejo name no branches on this list.
	a.SourceBranch, a.TargetBranch, b.SourceBranch, b.TargetBranch = "", "", "", ""
	stranger := pr(8, at(time.Minute))
	stranger.Author, stranger.SourceBranch = "stranger", ""
	f.prs = []forgeapi.PullRequest{a, b, stranger}
	got := w.wants("one number in two repositories", "7", "7")
	if got[0].Fields["repo"] != "octocat/hello" || got[1].Fields["repo"] != "octocat/other" {
		t.Errorf("repositories %v and %v", got[0].Fields["repo"], got[1].Fields["repo"])
	}
	if got[0].Fields["target_branch"] != "main" {
		t.Errorf("target branch %v, want the one read for it", got[0].Fields["target_branch"])
	}
	if f.reads != 2 {
		t.Errorf("%d single reads, want 2: none for a stranger's", f.reads)
	}
}

func TestLook_AnOwnerTheSiteDoesNotKnow(t *testing.T) {
	w := watch(t, &fakeSite{}, rule.KindPROpened, rule.GitTrigger{Owner: "octocta", Authors: []string{"octocat"}})
	if _, err := w.look(); err == nil || !strings.Contains(err.Error(), "no such owner") {
		t.Errorf("look = %v, want the site's refusal: its list is empty for such an owner", err)
	}
}

func TestLook_ARepositoryWithANewName(t *testing.T) {
	f := &fakeSite{}
	w := watchPRs(t, f)
	w.wants("the first look")
	f.prs = append(f.prs, pr(7, at(time.Minute)))
	w.wants("a new one", "7")
	f.prs[0].Repo.Selector = "octocat/hello-world"
	w.wants("which is not new because its repository got another name")
}

func TestLook_ALongRunThatBeganBeforeTheRule(t *testing.T) {
	f := &fakeSite{size: 100, runs: []forgeapi.Run{run(1, at(-5*time.Hour), running)}}
	for n := range int64(250) {
		f.runs = append(f.runs, run(10+n, at(-2*time.Hour), forgeapi.CheckPassing))
	}
	w := watchRuns(t, f)
	w.wants("the first look, 250 newer ones before it on the list")
	i := slices.IndexFunc(f.runs, func(r forgeapi.Run) bool { return r.Ref.ID == 1 })
	f.runs[i].State, f.runs[i].Conclusion = forgeapi.RunCompleted, forgeapi.CheckFailing
	w.wants("it failed", "1")
}

// 210 runs of strangers' pull requests wait for somebody to let them start.
func TestLook_RunsThatDoNotCountTakeNoPlace(t *testing.T) {
	f := &fakeSite{runs: []forgeapi.Run{run(1, at(-time.Minute), running)}}
	w := watchRuns(t, f)
	w.wants("the first look")
	for n := range int64(210) {
		r := run(10+n, at(time.Minute), running)
		r.Trigger = forgeapi.TriggerPullRequest
		f.runs = append(f.runs, r)
	}
	w.wants("they wait")
	i := slices.IndexFunc(f.runs, func(r forgeapi.Run) bool { return r.Ref.ID == 1 })
	f.runs[i].State, f.runs[i].Conclusion = forgeapi.RunCompleted, forgeapi.CheckFailing
	w.wants("the push failed", "1")
	if f.reads != 0 {
		t.Errorf("%d single reads, want none for runs that do not count", f.reads)
	}
}

func TestLook_MoreRunsUnderWayThanItCanFollow(t *testing.T) {
	f := &fakeSite{runs: []forgeapi.Run{run(1, at(-time.Minute), running)}}
	w := watchRuns(t, f)
	w.wants("the first look")
	for n := range int64(maxOpen) {
		f.runs = append(f.runs, run(10+n, at(time.Minute), running))
	}
	if _, err := w.look(); !errors.Is(err, errTooManyOpen) {
		t.Fatalf("look = %v, want %v", err, errTooManyOpen)
	}
	for i := range f.runs {
		f.runs[i].State, f.runs[i].Conclusion = forgeapi.RunCompleted, forgeapi.CheckPassing
	}
	f.runs[slices.IndexFunc(f.runs, func(r forgeapi.Run) bool { return r.Ref.ID == 1 })].Conclusion = forgeapi.CheckFailing
	w.wants("all have ended, and one of them failed", "1")
}

func TestLook_ARunIsToldWhenItEnds(t *testing.T) {
	f := &fakeSite{runs: []forgeapi.Run{run(1, at(-3*time.Hour), running), run(2, at(-time.Minute), forgeapi.CheckFailing)}}
	w := watchRuns(t, f)
	w.wants("the first look, with one that failed and one three hours old")
	end := func(id int64, c forgeapi.CheckState) {
		for i := range f.runs {
			if f.runs[i].Ref.ID == id {
				f.runs[i].State, f.runs[i].Conclusion = forgeapi.RunCompleted, c
				if c == running {
					f.runs[i].State = forgeapi.RunQueued
				}
			}
		}
	}
	end(1, forgeapi.CheckFailing)
	f.runs = append(f.runs, run(3, at(4*time.Minute), forgeapi.CheckFailing), run(4, at(4*time.Minute), forgeapi.CheckPassing), run(5, at(4*time.Minute), running))
	w.wants("the old one, and of the new ones the one that failed", "1", "3")
	w.wants("once each")
	end(5, forgeapi.CheckPassing)
	w.wants("a pass")
	end(5, running)
	w.wants("started again")
	end(5, forgeapi.CheckFailing)
	w.wants("and failed", "5")
	end(3, running)
	w.wants("an old failure, started again")
	end(3, forgeapi.CheckFailing)
	w.wants("which failed once more", "3")
}

func TestLook_ALongRunFarDownTheList(t *testing.T) {
	f := &fakeSite{size: 2, runs: []forgeapi.Run{run(1, at(-time.Minute), running)}}
	w := watchRuns(t, f)
	w.wants("the first look")
	for i := range int64(6) {
		f.runs = append(f.runs, run(10+i, at(4*time.Minute), forgeapi.CheckPassing))
	}
	w.wants("many since")
	if f.lists != 4 {
		t.Errorf("%d pages, want 4: down to the run the last look had seen", f.lists)
	}
	w.now = at(3 * time.Hour)
	f.runs = append(f.runs, run(20, at(170*time.Minute), forgeapi.CheckPassing))
	w.wants("the note moves on")
	w.now = at(4 * time.Hour)
	f.runs = append(f.runs, run(21, at(230*time.Minute), forgeapi.CheckPassing))
	w.wants("and leaves the long one behind")
	i := slices.IndexFunc(f.runs, func(r forgeapi.Run) bool { return r.Ref.ID == 1 })
	f.runs[i].State, f.runs[i].Conclusion = forgeapi.RunCompleted, forgeapi.CheckFailing
	w.wants("the long one failed", "1")
	if f.reads != 1 {
		t.Errorf("%d single reads, want 1", f.reads)
	}
	w.wants("and is no longer asked for")
	if f.reads != 0 {
		t.Errorf("%d single reads after its end, want none", f.reads)
	}
}

func TestLook_ADeletedRunIsForgotten(t *testing.T) {
	f := &fakeSite{runs: []forgeapi.Run{run(1, at(-time.Minute), running)}}
	w := watchRuns(t, f)
	w.wants("the first look")
	f.runs = nil
	w.wants("it is gone")
	w.wants("and not asked for again")
	if f.reads != 0 {
		t.Errorf("%d single reads, want none", f.reads)
	}
}

func TestLook_WhichRunsCount(t *testing.T) {
	origins := []forgeapi.RunTrigger{
		forgeapi.TriggerPush, forgeapi.TriggerSchedule, forgeapi.TriggerManual, forgeapi.TriggerMergeQueue,
		forgeapi.TriggerPullRequest, forgeapi.TriggerOther, forgeapi.TriggerUnknown,
	}
	runs := make([]forgeapi.Run, len(origins))
	for i, o := range origins {
		runs[i] = run(int64(i+1), at(time.Duration(i)*time.Second), forgeapi.CheckFailing)
		runs[i].Trigger = o
	}
	t.Run("only those a stranger cannot start", func(t *testing.T) {
		f := &fakeSite{}
		w := watchRuns(t, f)
		w.wants("the first look")
		f.runs = slices.Clone(runs)
		w.wants("one of each origin", "1", "2", "3")
	})
	t.Run("all of them once the rule says so", func(t *testing.T) {
		f := &fakeSite{}
		w := watchRuns(t, f)
		w.trigger.Git.Outsiders = true
		w.wants("the first look")
		f.runs = slices.Clone(runs)
		w.wants("one of each origin", "1", "2", "3", "4", "5", "6", "7")
	})
	t.Run("each end by its result", func(t *testing.T) {
		f := &fakeSite{}
		w := watchRuns(t, f)
		w.trigger.Git.Results = []rule.RunResult{rule.ResultSuccess, rule.ResultFailure, rule.ResultCancelled, rule.ResultSkipped}
		w.wants("the first look")
		ends := []forgeapi.CheckState{
			forgeapi.CheckPassing, forgeapi.CheckFailing, forgeapi.CheckCancelled, forgeapi.CheckSkipped, forgeapi.CheckNeutral,
		}
		for i, end := range ends {
			f.runs = append(f.runs, run(int64(i+1), at(time.Duration(i)*time.Second), end))
		}
		var got []any
		for _, ev := range w.wants("one of each end", "1", "2", "3", "4", "5") {
			got = append(got, ev.Fields["result"])
		}
		if want := []any{"success", "failure", "cancelled", "skipped", "skipped"}; !slices.Equal(got, want) {
			t.Errorf("results %v, want %v", got, want)
		}
	})
}

func TestLook_ARowThatMovesToAnotherPageWhileTheyAreRead(t *testing.T) {
	f := &fakeSite{size: 2}
	w := watchPRs(t, f)
	w.wants("the first look")
	for n := 1; n <= 4; n++ {
		f.prs = append(f.prs, pr(n, at(time.Duration(n)*time.Second)))
	}
	f.between = func() {
		if len(f.prs) == 4 {
			f.prs = append(f.prs, pr(5, at(5*time.Second)))
		}
	}
	w.wants("each once, and the one opened meanwhile not yet", "1", "2", "3", "4")
	w.wants("which comes now", "5")
}

func TestLook_AnUnfinishedLookLosesNothing(t *testing.T) {
	away := errors.New("away")
	refusals := map[string]struct {
		set  func(f *fakeSite)
		want error
	}{
		"the site is away":                  {func(f *fakeSite) { f.fail = away }, away},
		"it goes away in the middle":        {func(f *fakeSite) { f.fail, f.failPage = away, 1 }, away},
		"a part of the list":                {func(f *fakeSite) { f.partial = &forgeapi.Partial{Reason: forgeapi.PartialGraphQLPartial} }, errCut},
		"the library holds the budget back": {func(f *fakeSite) { f.partial = &forgeapi.Partial{Reason: forgeapi.PartialReserveHeld} }, errBudget},
		"less than a fifth is left after a page": {func(f *fakeSite) {
			f.between = nil
			f.pools = []forgeapi.PoolState{{Name: "core", Limit: 5000, Remaining: 1000}}
			f.spend = 1
		}, errBudget},
		"less than a fifth is left": {func(f *fakeSite) { f.pools = []forgeapi.PoolState{{Name: "core", Limit: 5000, Remaining: 999}} }, errBudget},
	}
	for name, r := range refusals {
		t.Run(name, func(t *testing.T) {
			f := &fakeSite{size: 2}
			w := watchPRs(t, f)
			w.wants("the first look")
			for n := 1; n <= 3; n++ {
				f.prs = append(f.prs, pr(n, at(time.Duration(n)*time.Second)))
			}
			healthy := *f
			r.set(f)
			for range 3 {
				if found, err := w.look(); !errors.Is(err, r.want) || len(found.Events) > 0 {
					t.Fatalf("look = %d events, %v, want none and %v", len(found.Events), err, r.want)
				}
			}
			*f = healthy
			w.wants("once it works again", "1", "2", "3")
		})
	}
	t.Run("a fifth is enough, and another pool says nothing", func(t *testing.T) {
		f := &fakeSite{pools: []forgeapi.PoolState{{Name: "core", Limit: 5000, Remaining: 1000}, {Name: "search", Limit: 30}}}
		watchPRs(t, f).wants("the first look")
	})
	t.Run("what the account may never see is no fault", func(t *testing.T) {
		f := &fakeSite{partial: &forgeapi.Partial{Reason: forgeapi.PartialSSOWithheld}}
		watchPRs(t, f).wants("the first look")
	})
	t.Run("a single read that fails", func(t *testing.T) {
		f := &fakeSite{runs: []forgeapi.Run{run(1, at(-time.Minute), running)}}
		w := watchRuns(t, f)
		w.wants("the first look")
		f.runs, f.readFail = nil, away
		if _, err := w.look(); !errors.Is(err, away) {
			t.Fatalf("look = %v, want %v", err, away)
		}
		f.readFail, f.runs = nil, []forgeapi.Run{run(1, at(-time.Minute), forgeapi.CheckFailing)}
		w.wants("it is told once it can be read", "1")
	})
	t.Run("a site that names no times", func(t *testing.T) {
		f := &fakeSite{runs: []forgeapi.Run{run(1, time.Time{}, forgeapi.CheckFailing)}}
		if _, err := watchRuns(t, f).look(); !errors.Is(err, errNoTime) {
			t.Fatalf("look = %v, want %v", err, errNoTime)
		}
	})
}

func TestLook_APlaceTooBusyEvenForAFirstLook(t *testing.T) {
	for name, set := range map[string]func(f *fakeSite){
		"the site says so": func(f *fakeSite) { f.partial = &forgeapi.Partial{Reason: forgeapi.PartialResultWindow} },
		"too many pages":   func(f *fakeSite) { f.size = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeSite{}
			w := watchPRs(t, f)
			w.wants("the first look")
			for n := 1; n <= maxPages+1; n++ {
				f.prs = append(f.prs, pr(n, at(time.Duration(n)*time.Second)))
			}
			healthy := *f
			set(f)
			if _, err := watchPRs(t, f).look(); !errors.Is(err, errTooMuch) || f.lists > maxPages {
				t.Errorf("a first look = %v after %d pages, want %v after at most %d", err, f.lists, errTooMuch, maxPages)
			}
			w.now = at(30 * 24 * time.Hour)
			found, err := w.look()
			if err == nil {
				t.Fatalf("look = %+v, want a refusal: the first look of so busy a place cannot end either", found)
			}
			*f = healthy
			found, err = w.look()
			if err != nil || found.Anew != "" || len(found.Events) != maxPages+1 {
				t.Fatalf("look = %d events, %q, %v, want every one: the note stayed", len(found.Events), found.Anew, err)
			}
		})
	}
}

func TestLook_AnewAfterALongTimeAway(t *testing.T) {
	f := &fakeSite{size: 1}
	w := watchRuns(t, f)
	w.wants("the first look")
	for n := range int64(maxPages + 5) {
		f.runs = append(f.runs, run(n+1, at(time.Duration(n)*time.Hour), forgeapi.CheckFailing))
	}
	w.now = at(30 * 24 * time.Hour)
	found, err := w.look()
	if err != nil || found.Anew != anew || len(found.Events) != 0 {
		t.Fatalf("look = %d events, %q, %v, want none and the reason", len(found.Events), found.Anew, err)
	}
	f.runs = append(f.runs, run(100, w.now, forgeapi.CheckFailing))
	w.wants("what happens from then on", "100")
}

func TestLook_AnotherPersonBeginsAnew(t *testing.T) {
	f := &fakeSite{}
	w := watchPRs(t, f)
	w.wants("the first look")
	f.prs = append(f.prs, pr(1, at(time.Minute)))
	w.account.Person = "bob"
	w.wants("another person's first look")
	f.prs = append(f.prs, pr(2, at(8*time.Minute)))
	w.wants("their second", "2")
}

// One dated ahead must not carry the note past another that the list shows late.
func TestLook_OneShownLateBesideOneDatedAhead(t *testing.T) {
	f := &fakeSite{updatedSince: true}
	w := watchPRs(t, f)
	w.wants("the first look")
	ahead := pr(1, at(-2*time.Hour))
	ahead.UpdatedAt = at(48 * time.Hour)
	f.prs = append(f.prs, ahead)
	w.now = at(40 * time.Minute)
	w.wants("the old one that is dated ahead")
	f.prs = append(f.prs, pr(2, at(20*time.Minute)))
	w.wants("one opened 20 minutes before that look", "2")
}

func TestLook_AChangeDatedAheadOfTheClock(t *testing.T) {
	f := &fakeSite{prs: []forgeapi.PullRequest{pr(1, at(-time.Minute))}}
	f.prs[0].UpdatedAt = at(48 * time.Hour)
	w := watchPRs(t, f)
	w.wants("the first look")
	f.prs = append(f.prs, pr(2, at(4*time.Minute)))
	w.wants("a new one all the same", "2")
}

// So many that the note cannot hold what was seen since the look before: it holds what is newer than its own time.
func TestLook_ManyInOneLook(t *testing.T) {
	f := &fakeSite{}
	w := watchRuns(t, f)
	w.wants("the first look")
	for n := range int64(2000) {
		f.runs = append(f.runs, run(52_000_000_000+n, at(time.Duration(n)*time.Second), forgeapi.CheckPassing))
	}
	w.now = at(35 * time.Minute)
	w.wants("2,000 that passed")
	f.runs = append(f.runs, run(53_000_000_000, at(36*time.Minute), forgeapi.CheckFailing))
	w.wants("and one that failed", "53000000000")
	w.wants("told once")
	if len(w.note) > maxNoteBytes {
		t.Errorf("a note of %d bytes, want at most %d", len(w.note), maxNoteBytes)
	}
}

// A list that shows an ended run as under way once more, as one server behind the others can.
func TestLook_AnEventKeepsItsName(t *testing.T) {
	f := &fakeSite{}
	w := watchRuns(t, f)
	w.wants("the first look")
	failed := run(7, at(time.Minute), forgeapi.CheckFailing)
	failed.StartedAt = at(2 * time.Minute)
	f.runs = []forgeapi.Run{failed}
	first := w.wants("it failed", "7")
	f.runs[0].State, f.runs[0].Conclusion = forgeapi.RunInProgress, running
	w.wants("it runs, says the site")
	f.runs[0] = failed
	if again := w.wants("it failed", "7"); again[0].Fields["event_id"] != first[0].Fields["event_id"] {
		t.Errorf("names %v and %v, want one: the rule tells it once", first[0].Fields["event_id"], again[0].Fields["event_id"])
	}
	f.runs[0].StartedAt = at(20 * time.Minute)
	f.runs[0].State, f.runs[0].Conclusion = forgeapi.RunInProgress, running
	w.wants("started again")
	f.runs[0].State, f.runs[0].Conclusion = forgeapi.RunCompleted, forgeapi.CheckFailing
	if again := w.wants("and failed again", "7"); again[0].Fields["event_id"] == first[0].Fields["event_id"] {
		t.Error("the second attempt has the first one's name, so the rule would not tell it")
	}
}
