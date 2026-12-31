package forges

// Push when a pull request you opened flips green or red.
//
// The two gates promise zero cost with nothing pending, so they are asserted as
// ABSENCE OF WORK rather than as absence of a notification: with the gate closed
// the source is never consulted at all, and with no open PR the per-PR pass never runs.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
	"github.com/cplieger/marotte/internal/marotte"
)

var testConn = PRConnection{ID: "github:github.com", Account: "bob", WebBase: "https://github.com"}

func rowOf(pr *watchedPR) PR {
	return PR{RepoID: repoIDOf(pr.Repo), Repo: pr.Repo, Title: pr.Title, Number: pr.Number, Action: PRAction{Checks: pr.Check}}
}

func authoredRead(conn PRConnection, page scopePage, prs []watchedPR) ConnectionRead {
	page.Scope = authoredScope
	for i := range prs {
		page.Rows = append(page.Rows, rowOf(&prs[i]))
	}
	clone := CloneRepo{Dir: "marotte", ForgeID: conn.ID, RepoID: repoIDOf("cplieger/marotte")}
	return ConnectionRead{Conn: conn, Clones: []CloneRepo{clone}, Pages: []scopePage{page}}
}

// fakeSource answers one complete page of prs (or err) for testConn and counts how
// often it was asked, which is what makes "no forge work" assertable.
type fakeSource struct {
	err   error
	prs   []watchedPR
	calls int
}

func (f *fakeSource) Read(context.Context, bool, func(PRConnection, Scope) forgeapi.Cursor) []ConnectionRead {
	f.calls++
	return []ConnectionRead{authoredRead(testConn, scopePage{Err: f.err}, f.prs)}
}

type sentPush struct {
	title   string
	body    string
	kind    marotte.PushKind
	subject marotte.PushSubject
}

type fakeNotifier struct {
	sent []sentPush
}

func (f *fakeNotifier) Notify(_ context.Context, n *marotte.NotificationPayload) {
	f.sent = append(f.sent, sentPush{title: n.Title, body: n.Body, kind: n.Kind, subject: n.PushSubject})
}

type fakeGate struct {
	push    bool
	present bool
	asked   int
}

func (g *fakeGate) Open() Gate {
	g.asked++
	return Gate{Present: g.present, Push: g.push}
}

func newTestPoller(src PRSource, n PRNotifier, g *fakeGate) *PRStatusPoller {
	p := NewPRStatusPoller(src, n, g.Open)
	// Only Run reads these; sweep is driven directly.
	p.tick = time.Millisecond
	p.discovery = time.Millisecond
	return p
}

func pr(number int, check string) watchedPR {
	return watchedPR{
		ForgeID: "github:github.com",
		Repo:    "cplieger/marotte",
		Number:  number,
		Title:   "A change",
		Check:   check,
	}
}

func checkOf(p *PRStatusPoller, number int) string {
	w := pr(number, "")
	return p.seen[marotte.PRSubject(w.ForgeID, repoIDOf(w.Repo), w.Number).Key].check
}

// TestPoller_DoesNoForgeWorkWithTheGateClosed is gate 1, and the assertion is on
// the SOURCE, not on the notifications: each source call spends forge requests from
// the user's shared quota, so a tick that listed first and consulted the gate second
// would spend them while nobody is looking and nobody asked to be told.
func TestPoller_DoesNoForgeWorkWithTheGateClosed(t *testing.T) {
	src := &fakeSource{prs: []watchedPR{pr(1, checkFailing)}}
	n := &fakeNotifier{}
	g := &fakeGate{push: false}
	p := newTestPoller(src, n, g)

	p.sweep(t.Context())
	p.sweep(t.Context())

	if src.calls != 0 {
		t.Errorf("the source was consulted %d times with the gate closed; the tick must cost nothing", src.calls)
	}
	if len(n.sent) != 0 {
		t.Errorf("pushed %d notifications with the gate closed", len(n.sent))
	}
	if g.asked != 2 {
		t.Errorf("the gate was consulted %d times over two sweeps, want 2", g.asked)
	}
}

// TestPoller_DoesNoPerPRWorkWithNoOpenPR is gate 2: one source call, then nothing.
func TestPoller_DoesNoPerPRWorkWithNoOpenPR(t *testing.T) {
	src := &fakeSource{prs: nil}
	n := &fakeNotifier{}
	p := newTestPoller(src, n, &fakeGate{push: true})

	p.sweep(t.Context())

	if src.calls != 1 {
		t.Errorf("source calls = %d, want 1", src.calls)
	}
	if len(n.sent) != 0 {
		t.Errorf("pushed %d notifications with no open PR", len(n.sent))
	}
	if len(p.seen) != 0 {
		t.Errorf("kept %d state entries with no open PR", len(p.seen))
	}
}

// TestPoller_FirstSightingSeedsSilently is the boot rule: without it every restart
// would announce every open PR, and a PR that went green while the container was
// down would arrive as a fresh alert hours late.
func TestPoller_FirstSightingSeedsSilently(t *testing.T) {
	src := &fakeSource{prs: []watchedPR{pr(7, checkPassing)}}
	n := &fakeNotifier{}
	p := newTestPoller(src, n, &fakeGate{push: true})

	p.sweep(t.Context())

	if len(n.sent) != 0 {
		t.Errorf("a first sighting pushed %d notifications: %+v", len(n.sent), n.sent)
	}
	if got := checkOf(p, 7); got != checkPassing {
		t.Errorf("state after seeding = %q, want %q", got, checkPassing)
	}
}

// TestPoller_PushesOnASettledFlip is the feature.
func TestPoller_PushesOnASettledFlip(t *testing.T) {
	cases := []struct {
		name     string
		from     string
		to       string
		wantBody string
	}{
		{name: "PendingToPassing", from: checkPending, to: checkPassing, wantBody: "Checks passed"},
		{name: "PendingToFailing", from: checkPending, to: checkFailing, wantBody: "Checks failed"},
		{name: "PassingToFailing", from: checkPassing, to: checkFailing, wantBody: "Checks failed"},
		{name: "FailingToPassing", from: checkFailing, to: checkPassing, wantBody: "Checks passed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := &fakeSource{prs: []watchedPR{pr(42, tc.from)}}
			n := &fakeNotifier{}
			p := newTestPoller(src, n, &fakeGate{push: true})
			p.sweep(t.Context()) // seed

			src.prs = []watchedPR{pr(42, tc.to)}
			p.sweep(t.Context())

			if len(n.sent) != 1 {
				t.Fatalf("sent %d notifications for a %s -> %s flip, want 1: %+v",
					len(n.sent), tc.from, tc.to, n.sent)
			}
			got := n.sent[0]
			if got.kind != marotte.PushKindPRStatus {
				t.Errorf("kind = %q, want %q", got.kind, marotte.PushKindPRStatus)
			}
			if !strings.Contains(got.body, tc.wantBody) {
				t.Errorf("body %q does not say %q", got.body, tc.wantBody)
			}
			if got.title != "cplieger/marotte #42" {
				t.Errorf("title = %q, want the repo and number", got.title)
			}
		})
	}
}

// TestPoller_DoesNotPushIntoPendingOrNoVerdict: a run STARTING is not news (the
// user caused it seconds earlier by pushing) and unknown or neutral is not a
// verdict, so none of them interrupts.
func TestPoller_DoesNotPushIntoPendingOrNoVerdict(t *testing.T) {
	for _, to := range []string{checkPending, forgeapi.CheckUnknown.String(), forgeapi.CheckNeutral.String()} {
		t.Run("to_"+to, func(t *testing.T) {
			src := &fakeSource{prs: []watchedPR{pr(3, checkPassing)}}
			n := &fakeNotifier{}
			p := newTestPoller(src, n, &fakeGate{push: true})
			p.sweep(t.Context())

			src.prs = []watchedPR{pr(3, to)}
			p.sweep(t.Context())

			if len(n.sent) != 0 {
				t.Errorf("pushed on a flip into %q: %+v", to, n.sent)
			}
			// The state still MOVES, so the next flip back to passing is a change
			// rather than a repeat that gets swallowed.
			if got := checkOf(p, 3); got != to {
				t.Errorf("state = %q, want %q", got, to)
			}
		})
	}
}

// TestPoller_UnchangedVerdictIsSilent: a PR sitting green for an hour is sixty
// ticks and zero notifications.
func TestPoller_UnchangedVerdictIsSilent(t *testing.T) {
	src := &fakeSource{prs: []watchedPR{pr(9, checkPending)}}
	n := &fakeNotifier{}
	p := newTestPoller(src, n, &fakeGate{push: true})
	p.sweep(t.Context())
	src.prs = []watchedPR{pr(9, checkFailing)}
	p.sweep(t.Context())
	for range 10 {
		p.sweep(t.Context())
	}
	if len(n.sent) != 1 {
		t.Errorf("sent %d notifications for one flip followed by ten unchanged ticks", len(n.sent))
	}
}

// TestPoller_SubjectIsPerPR is the coalescing-tag half of the reuse: two PRs
// flipping inside one window must occupy their own tray slots.
func TestPoller_SubjectIsPerPR(t *testing.T) {
	src := &fakeSource{prs: []watchedPR{pr(1, checkPending), pr(2, checkPending)}}
	n := &fakeNotifier{}
	p := newTestPoller(src, n, &fakeGate{push: true})
	p.sweep(t.Context())

	src.prs = []watchedPR{pr(1, checkPassing), pr(2, checkFailing)}
	p.sweep(t.Context())

	if len(n.sent) != 2 {
		t.Fatalf("sent %d notifications for two flips, want 2: %+v", len(n.sent), n.sent)
	}
	if n.sent[0].subject.Key == n.sent[1].subject.Key {
		t.Errorf("two PRs share a subject key %q, so one would replace the other in the tray",
			n.sent[0].subject.Key)
	}
	for _, s := range n.sent {
		if !strings.HasPrefix(s.subject.Key, marotte.PRSubjectPrefix) {
			t.Errorf("subject %q lacks the PR prefix the client routes on", s.subject.Key)
		}
		if s.subject.ChatID != "" {
			t.Errorf("a PR notification carries a chat id (%q); it has no chat behind it", s.subject.ChatID)
		}
	}
}

// TestSweep_SubjectCarriesTheCanonicalRepoID: the subject is the repository's id,
// the one the PRs tab's rows carry, so the notice's click lands on its row; the
// display path names the repository in the body only, and a change to its
// spelling between sweeps is the same subject.
func TestSweep_SubjectCarriesTheCanonicalRepoID(t *testing.T) {
	const wantKey = "pr:github:github.com:v1.63706c69656765722f6d61726f747465#42"
	cases := []struct {
		name        string
		seedPath    string
		flipPath    string
		wantInTitle string
	}{
		{name: "DisplayPathDiffersFromTheID", seedPath: "CPlieger/Marotte", flipPath: "CPlieger/Marotte", wantInTitle: "CPlieger/Marotte #42"},
		{name: "DisplayPathRespeltBetweenSweeps", seedPath: "cplieger/marotte", flipPath: "CPlieger/Marotte", wantInTitle: "CPlieger/Marotte #42"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			seed := pr(42, checkPending)
			seed.Repo = tc.seedPath
			src := &fakeSource{prs: []watchedPR{seed}}
			n := &fakeNotifier{}
			p := newTestPoller(src, n, &fakeGate{push: true})
			p.sweep(t.Context())

			flip := pr(42, checkPassing)
			flip.Repo = tc.flipPath
			src.prs = []watchedPR{flip}
			p.sweep(t.Context())

			if len(n.sent) != 1 {
				t.Fatalf("sweep(seed %q, flip %q) sent %d notifications, want 1", tc.seedPath, tc.flipPath, len(n.sent))
			}
			if got := n.sent[0].subject.Key; got != wantKey {
				t.Errorf("subject key = %q, want %q", got, wantKey)
			}
			if got := n.sent[0].title; got != tc.wantInTitle {
				t.Errorf("title = %q, want %q", got, tc.wantInTitle)
			}
		})
	}
}

// TestPoller_ForgetsAClosedPR keeps the state bounded by OPEN pull requests rather
// than by every PR the process ever saw.
func TestPoller_ForgetsAClosedPR(t *testing.T) {
	src := &fakeSource{prs: []watchedPR{pr(1, checkPassing), pr(2, checkPassing)}}
	n := &fakeNotifier{}
	p := newTestPoller(src, n, &fakeGate{push: true})
	p.sweep(t.Context())
	if len(p.seen) != 2 {
		t.Fatalf("state entries = %d, want 2", len(p.seen))
	}
	src.prs = []watchedPR{pr(1, checkPassing)}
	p.sweep(t.Context())
	if len(p.seen) != 1 {
		t.Errorf("state entries = %d after a PR merged, want 1", len(p.seen))
	}
}

// TestPoller_ClosedGateResetsTheState: a gate that opens later must not announce
// every flip that happened while it was closed.
func TestPoller_ClosedGateResetsTheState(t *testing.T) {
	src := &fakeSource{prs: []watchedPR{pr(5, checkPending)}}
	n := &fakeNotifier{}
	g := &fakeGate{push: true}
	p := newTestPoller(src, n, g)
	p.sweep(t.Context())

	g.push = false
	p.sweep(t.Context())
	if len(p.seen) != 0 || len(p.walks) != 0 {
		t.Errorf("state survived a closed gate: %+v, walks %+v", p.seen, p.walks)
	}

	g.push = true
	src.prs = []watchedPR{pr(5, checkFailing)}
	p.sweep(t.Context())
	if len(n.sent) != 0 {
		t.Errorf("reopening the gate announced a flip that happened while it was closed: %+v", n.sent)
	}
}

// TestPoller_SourceFailureIsSurvivable: a forge that is down, rate-limited or
// logged out must not silence the loop or lose the state it already holds.
func TestPoller_SourceFailureIsSurvivable(t *testing.T) {
	src := &fakeSource{prs: []watchedPR{pr(1, checkPending)}}
	n := &fakeNotifier{}
	p := newTestPoller(src, n, &fakeGate{push: true})
	p.sweep(t.Context())

	src.err = errors.New("gh: rate limited")
	src.prs = nil
	p.sweep(t.Context())
	if len(p.seen) != 1 {
		t.Errorf("a failed listing discarded the state: %+v", p.seen)
	}

	src.err = nil
	src.prs = []watchedPR{pr(1, checkPassing)}
	p.sweep(t.Context())
	if len(n.sent) != 1 {
		t.Errorf("sent %d notifications after recovering, want 1", len(n.sent))
	}
}

// TestPoller_RunStopsOnContextCancel pins the shutdown contract: cancellation and
// nothing else, with no goroutine left running.
func TestPoller_RunStopsOnContextCancel(t *testing.T) {
	src := &fakeSource{}
	n := &fakeNotifier{}
	p := newTestPoller(src, n, &fakeGate{push: false})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		p.Run(ctx)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after its context was cancelled")
	}
}

// TestPoller_TwoRates is the honest cost model: the 60-second rate is spent only
// while something is being tracked, and an idle box falls back to discovery.
//
// The rate selector is `seen`, so this asserts the pairing rather than a wall clock:
// a sweep that found PRs leaves the active rate armed, and one that found none (or
// met a closed gate) leaves the discovery rate armed.
func TestPoller_TwoRates(t *testing.T) {
	src := &fakeSource{}
	g := &fakeGate{push: true}
	p := NewPRStatusPoller(src, &fakeNotifier{}, g.Open)

	if got := p.nextDelay(); got != PRDiscoveryInterval {
		t.Errorf("a fresh poller arms %v, want the discovery interval %v", got, PRDiscoveryInterval)
	}

	src.prs = []watchedPR{pr(1, checkPending)}
	p.sweep(t.Context())
	if got := p.nextDelay(); got != prPollInterval {
		t.Errorf("with a PR tracked the poller arms %v, want the active interval %v", got, prPollInterval)
	}

	src.prs = nil
	p.sweep(t.Context())
	if got := p.nextDelay(); got != PRDiscoveryInterval {
		t.Errorf("with the PR closed the poller arms %v, want to fall back to discovery %v",
			got, PRDiscoveryInterval)
	}

	src.prs = []watchedPR{pr(1, checkPending)}
	p.sweep(t.Context())
	g.push = false
	p.sweep(t.Context())
	if got := p.nextDelay(); got != PRDiscoveryInterval {
		t.Errorf("with the gate closed the poller arms %v, want discovery %v",
			got, PRDiscoveryInterval)
	}

	// The active rate is faster than discovery, or the two names mean nothing.
	if prPollInterval >= PRDiscoveryInterval {
		t.Errorf("the active interval (%v) is not faster than discovery (%v)",
			prPollInterval, PRDiscoveryInterval)
	}
}

// slowSource records when each listing started and finished, and takes `delay` to
// answer. The delay IS the fixture: it models a slow forge, which is the case that
// turned the loop hot.
type slowSource struct {
	delay  time.Duration
	mu     sync.Mutex
	starts []time.Time
	ends   []time.Time
}

func (s *slowSource) Read(context.Context, bool, func(PRConnection, Scope) forgeapi.Cursor) []ConnectionRead {
	s.mu.Lock()
	s.starts = append(s.starts, time.Now())
	s.mu.Unlock()
	time.Sleep(s.delay)
	s.mu.Lock()
	s.ends = append(s.ends, time.Now())
	s.mu.Unlock()
	return []ConnectionRead{authoredRead(testConn, scopePage{}, []watchedPR{pr(1, checkPending)})}
}

// TestPoller_SchedulesFromCompletion is the anti-hot-loop rule: a ticker retains one tick while a
// sweep runs, so an overlong sweep started another at once; the next sweep is timed from
// completion.
func TestPoller_SchedulesFromCompletion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const interval = 40 * time.Millisecond
		src := &slowSource{delay: 2 * interval}
		p := NewPRStatusPoller(src, &fakeNotifier{}, (&fakeGate{push: true}).Open)
		p.tick = interval
		p.discovery = interval

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			p.Run(ctx)
			close(done)
		}()
		// Synthetic time: long enough for three sweeps at (delay + interval) each.
		// No slack is needed and none is wanted — slack would be indistinguishable
		// from a sweep firing early.
		synctest.Sleep(3 * (src.delay + interval))
		cancel()
		<-done

		src.mu.Lock()
		starts := append([]time.Time(nil), src.starts...)
		ends := append([]time.Time(nil), src.ends...)
		src.mu.Unlock()

		if len(starts) < 2 {
			t.Fatalf("only %d sweeps ran; the fixture cannot witness the gap", len(starts))
		}
		// EXACTLY the interval. The defect being caught leaves the gap at zero.
		for i := 0; i+1 < len(starts) && i < len(ends); i++ {
			if gap := starts[i+1].Sub(ends[i]); gap != interval {
				t.Errorf("sweep %d started %v after sweep %d finished, want exactly %v: "+
					"the next sweep is being scheduled from a retained tick rather than from completion",
					i+1, gap, i, interval)
			}
		}
	})
}

// TestPoller_RunDoesNotSweepOnEntry: the first sweep only seeds, so sweeping at
// boot would spend a call per connection during startup to learn what the next
// sweep learns for free.
func TestPoller_RunDoesNotSweepOnEntry(t *testing.T) {
	src := &fakeSource{}
	g := &fakeGate{push: true}
	p := NewPRStatusPoller(src, &fakeNotifier{}, g.Open)
	// No sweep will fire inside this test, at either rate.
	p.tick = time.Hour
	p.discovery = time.Hour
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		p.Run(ctx)
		close(done)
	}()
	cancel()
	<-done
	if g.asked != 0 || src.calls != 0 {
		t.Errorf("Run swept on entry (gate asked %d, source called %d)", g.asked, src.calls)
	}
}

func sortedBodies(sent []sentPush) []string {
	out := make([]string, 0, len(sent))
	for _, s := range sent {
		out = append(out, s.title+": "+s.body)
	}
	slices.Sort(out)
	return out
}

// opened is a stand-in site whose repository alice/app has the pull requests #4 and #5 of alice, each with the word its
// site has for the state of its CI.
type opened func(t *testing.T, n *internet, four, five string)

func openedAtGitHub(t *testing.T, n *internet, four, five string) {
	f := n.github(t)
	f.AddRepo(&githubtest.Repo{Owner: forgeapi.Owner{Login: "alice", Kind: forgeapi.OwnerUser, ForgeID: 7}, Name: "app", ID: 42, DefaultBranch: "main", Push: true})
	for i, state := range []string{four, five} {
		n := i + 4
		sha := strings.Repeat(strconv.Itoa(n), 40)
		f.Commits.Add("alice/app", &githubtest.Commit{SHA: sha})
		f.Commits.AddStatus("alice/app", sha, &githubtest.Status{Context: "ci", State: state})
		f.Pulls.Add("alice/app", &githubtest.PullRequest{
			Number: n, Title: fmt.Sprintf("PR %d", n), State: "OPEN", Author: "alice", AuthorType: "User", HeadRef: fmt.Sprintf("feat%d", n),
			HeadRepo: "alice/app", BaseRef: "main", HeadSHA: sha, Mergeable: "MERGEABLE", MergeState: "CLEAN", CreatedAt: fillBase, UpdatedAt: fillBase,
		})
	}
}

func openedAtGitLab(t *testing.T, n *internet, four, five string) {
	f := n.gitlab(t, "gitlab.com")
	f.AddProject(&gitlabtest.Project{ID: 42, Path: "alice/app", Name: "app", DefaultBranch: "main", Visibility: "private", AccessLevel: 40, MergeMethod: "merge"})
	for i, state := range []string{four, five} {
		n := i + 4
		f.MergeRequests.Add(42, &gitlabtest.MergeRequest{
			IID: n, Title: fmt.Sprintf("PR %d", n), State: "opened", Author: "alice", SourceBranch: fmt.Sprintf("feat%d", n), SourceProject: "alice/app",
			TargetBranch: "main", HeadSHA: strings.Repeat(strconv.Itoa(n), 40), DetailedMergeStatus: "MERGEABLE", Mergeable: true,
			PipelineStatus: state, CreatedAt: fillBase, UpdatedAt: fillBase,
		})
	}
}

func openedAtGitea(t *testing.T, n *internet, four, five string) {
	f := n.gitea(t, "gitea.example", forgeapi.ProductGitea)
	f.AddRepo(&giteatest.Repo{Owner: "alice", Name: "app", ID: 42, DefaultBranch: "main", Push: true})
	f.Pulls.AddBranch("alice/app", &giteatest.Branch{Name: "main"})
	for i, state := range []string{four, five} {
		n := i + 4
		sha := strings.Repeat(strconv.Itoa(n), 40)
		f.Checks.AddCommit("alice/app", &giteatest.Commit{SHA: sha})
		f.Checks.AddStatus("alice/app", sha, &giteatest.Status{Context: "ci", State: state})
		f.Pulls.Add("alice/app", &giteatest.PullRequest{
			Number: n, Title: fmt.Sprintf("PR %d", n), State: "open", Author: "alice", HeadRef: fmt.Sprintf("feat%d", n), HeadSHA: sha, BaseRef: "main",
			Mergeable: true, CreatedAt: fillBase, UpdatedAt: fillBase,
		})
	}
}

// Every kind of site whose CI reports a result notifies when it turns red and when it turns green, which is what the
// setting promises. The verdict is GitHub's own row, and elsewhere a read of each row.
func TestProviderCheckVerdicts_MatchTheStatedScope(t *testing.T) {
	cases := []struct {
		site                    opened
		name, host, origin      string
		kind                    Kind
		running, failed, passed string
	}{
		{openedAtGitHub, "GitHub", "", "https://github.com", kindGitHub, "pending", "failure", "success"},
		{openedAtGitLab, "GitLab", "", "https://gitlab.com", kindGitLab, "RUNNING", "FAILED", "SUCCESS"},
		{openedAtGitea, "Gitea", "gitea.example", "https://gitea.example", kindGitea, "pending", "failure", "success"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			tc.site(t, h.net, tc.running, tc.running)
			h.signedIn(t, tc.kind, tc.host, "made-up-token", "")
			n := &fakeNotifier{}
			src := NewManagerPRSource(h.m, fixedOrigins(RepoOrigin{Dir: "app", WebBase: tc.origin, Slug: "alice/app"}))
			p := NewPRStatusPoller(src, n, (&fakeGate{push: true}).Open)
			p.sweep(t.Context())
			if len(p.seen) != 2 {
				t.Fatalf("the poller tracks %v, want #4 and #5 (the site saw %q)", p.seen, h.net.requests())
			}
			tc.site(t, h.net, tc.failed, tc.passed)
			p.sweep(t.Context())

			got := sortedBodies(n.sent)
			if want := []string{"alice/app #4: Checks failed · PR 4", "alice/app #5: Checks passed · PR 5"}; !slices.Equal(got, want) {
				t.Errorf("notices = %q, want %q", got, want)
			}
			for _, r := range h.net.requests() {
				if strings.HasSuffix(r.path, "/reviews") {
					t.Errorf("the poller read %s: no row carries a count of reviews", r.String())
				}
			}
		})
	}
}
