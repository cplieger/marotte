package forges

// The CI notice beyond GitHub: GitLab and Gitea family rows list no verdict, so
// every cycle reads the rows the notice tracks with ReadPR, through the fill's
// bounded reader, and the notice compares what those reads answered.

import (
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/marotte/internal/marotte"
)

// noticePoller is a push-only fillPoller over conns.
func noticePoller(t *testing.T, conns ...*fillConn) (*PRStatusPoller, *fakeGate, *fakeNotifier) {
	t.Helper()
	p, g, n := fillPoller(t, conns...)
	g.present, g.push = false, true
	return p, g, n
}

func TestNotice_GitLabRowFlipToFailedNotifies(t *testing.T) {
	const sel = "group/app"
	spec := gitlabRecord()
	c := newFillConn(&spec, forgeapi.FamilyGitLab, sel)
	pr := listed(sel, 4, 0)
	c.authored = []PR{pr}
	c.reads[readKey(sel, 4)] = gitlabRead(pr, "pending")
	p, _, n := noticePoller(t, c)

	p.sweep(t.Context())
	c.reads[readKey(sel, 4)] = gitlabRead(pr, "failing")
	p.sweep(t.Context())

	want := []sentPush{{
		title: "group/app #4", body: "Checks failed · PR group/app", kind: marotte.PushKindPRStatus,
		subject: marotte.PRSubject(spec.ID, repoIDOf(sel), 4),
	}}
	if !slices.Equal(n.sent, want) {
		t.Errorf("a GitLab row read pending then failed sent %+v, want %+v (reads %q)", n.sent, want, c.asked)
	}
}

func TestNotice_GiteaRowFlipToPassedNotifies(t *testing.T) {
	const sel = "bob/app"
	spec := localGiteaRecord()
	c := newFillConn(&spec, forgeapi.FamilyGitea, sel)
	pr := listed(sel, 7, 0)
	c.authored = []PR{pr}
	c.reads[readKey(sel, 7)] = giteaRead(pr, "pending", "abc")
	p, _, n := noticePoller(t, c)

	p.sweep(t.Context())
	c.reads[readKey(sel, 7)] = giteaRead(pr, "passing", "abc")
	p.sweep(t.Context())

	want := []sentPush{{
		title: "bob/app #7", body: "Checks passed · PR bob/app", kind: marotte.PushKindPRStatus,
		subject: marotte.PRSubject(spec.ID, repoIDOf(sel), 7),
	}}
	if !slices.Equal(n.sent, want) {
		t.Errorf("a Gitea row read pending then passing sent %+v, want %+v (reads %q)", n.sent, want, c.asked)
	}
}

// Without a viewer the notice reads its tracked rows: authored, in a repository
// a clone tracks as its target or as its fork source. A row another author
// opened in a tracked repository is never read. An authored row in a repository
// no clone tracks is never read where the list names its source (GitLab), and
// read once to learn it where the list names none (Gitea).
func TestNotice_ReadsOnlyTrackedRows(t *testing.T) {
	gtSpec, glSpec := localGiteaRecord(), gitlabRecord()
	gt := newFillConn(&gtSpec, forgeapi.FamilyGitea, "bob/app")
	mine, elsewhere, theirs := listed("bob/app", 1, 0), listed("bob/other", 2, 0), listed("bob/app", 3, 0)
	gt.authored, gt.owned = []PR{mine, elsewhere}, []PR{theirs}
	for _, pr := range []PR{mine, elsewhere, theirs} {
		gt.reads[readKey(pr.Repo, pr.Number)] = giteaRead(pr, "pending", "abc")
	}

	gl := newFillConn(&glSpec, forgeapi.FamilyGitLab, "group/lib")
	fromFork, untracked := listed("upstream/lib", 4, 0), listed("other/thing", 5, 0)
	fromFork.SourceRepoID, untracked.SourceRepoID = repoIDOf("group/lib"), repoIDOf("other/thing")
	gl.authored = []PR{fromFork, untracked}
	for _, pr := range []PR{fromFork, untracked} {
		gl.reads[readKey(pr.Repo, pr.Number)] = gitlabRead(pr, "pending")
	}
	p, g, _ := noticePoller(t, gt, gl)

	g.present, g.push = true, true
	p.sweep(t.Context())
	if want := []string{readKey("bob/app", 1), readKey("bob/other", 2)}; !slices.Equal(gt.asked, want) {
		t.Errorf("a present cycle with no viewer read Gitea rows %q, want the tracked authored row and the one whose source "+
			"only a read names %q", gt.asked, want)
	}
	if want := []string{readKey("upstream/lib", 4)}; !slices.Equal(gl.asked, want) {
		t.Errorf("a present cycle with no viewer read GitLab rows %q, want only the row from the cloned fork %q", gl.asked, want)
	}

	g.present = false
	p.sweep(t.Context())
	if want := []string{readKey("bob/app", 1), readKey("bob/other", 2), readKey("bob/app", 1)}; !slices.Equal(gt.asked, want) {
		t.Errorf("after a push-only cycle Gitea reads %q, want the tracked pending row again and the untracked one not %q",
			gt.asked, want)
	}
	if want := []string{readKey("upstream/lib", 4), readKey("upstream/lib", 4)}; !slices.Equal(gl.asked, want) {
		t.Errorf("after a push-only cycle GitLab reads %q, want the tracked pending row again %q", gl.asked, want)
	}
}

// The bound holds for the notice's reads: a cycle reads at most fillBound
// tracked rows of a connection, pending first, then never read, then settled,
// each longest waiting then newest first, and the rest wait for the next cycle.
// A row first read in that next cycle seeds silently, since the cycle that
// listed it read no verdict.
func TestNotice_ReadsAreBoundedPendingFirst(t *testing.T) {
	const sel = "group/app"
	spec := gitlabRecord()
	c := newFillConn(&spec, forgeapi.FamilyGitLab, sel)
	for n := 1; n <= 12; n++ {
		pr := listed(sel, n, n)
		c.authored = append(c.authored, pr)
		check := "passing"
		if n == 12 || n == 5 {
			check = "pending"
		}
		c.reads[readKey(sel, n)] = gitlabRead(pr, check)
	}
	p, _, n := noticePoller(t, c)

	p.sweep(t.Context())
	var first []string
	for k := 12; k >= 3; k-- {
		first = append(first, readKey(sel, k))
	}
	if !slices.Equal(c.asked, first) {
		t.Fatalf("the first push-only cycle read %q, want the ten newest %q", c.asked, first)
	}

	c.reads[readKey(sel, 12)] = gitlabRead(c.authored[11], "passing")
	p.sweep(t.Context())
	second := []string{readKey(sel, 12), readKey(sel, 5), readKey(sel, 2), readKey(sel, 1)}
	for k := 11; k >= 6; k-- {
		second = append(second, readKey(sel, k))
	}
	if got := c.asked[len(first):]; !slices.Equal(got, second) {
		t.Errorf("the second push-only cycle read %q, want the pending rows, the two the bound left, then the newest "+
			"settled ones %q", got, second)
	}
	if got, want := sortedBodies(n.sent), []string{"group/app #12: Checks passed · PR group/app"}; !slices.Equal(got, want) {
		t.Errorf("notices after two cycles = %q, want %q: #12 flipped, #5 is still pending, #1 and #2 seed", got, want)
	}
}

// A failed read is no verdict: it sends nothing, keeps the verdict last read, is
// logged once for the cycle, and is read again on the next one.
func TestNotice_FailedReadSendsNothing(t *testing.T) {
	logs := capture.Default(t)
	const sel = "group/app"
	spec := gitlabRecord()
	c := newFillConn(&spec, forgeapi.FamilyGitLab, sel)
	a, b := listed(sel, 1, 1), listed(sel, 2, 2)
	c.authored = []PR{a, b}
	c.reads[readKey(sel, 1)] = gitlabRead(a, "pending")
	c.reads[readKey(sel, 2)] = gitlabRead(b, "pending")
	p, _, n := noticePoller(t, c)
	const msg = "pr fill: reading pull requests failed"

	p.sweep(t.Context())
	c.errs[readKey(sel, 1)], c.errs[readKey(sel, 2)] = errReadFailed, errReadFailed
	p.sweep(t.Context())
	if len(n.sent) != 0 {
		t.Errorf("a cycle whose reads failed sent %+v, want nothing", n.sent)
	}
	if got := logs.CountExact(msg); got != 1 {
		t.Errorf("%d %q lines for one cycle whose two reads failed, want 1", got, msg)
	}

	clear(c.errs)
	c.reads[readKey(sel, 1)] = gitlabRead(a, "passing")
	c.reads[readKey(sel, 2)] = gitlabRead(b, "failing")
	p.sweep(t.Context())
	want := []string{"group/app #1: Checks passed · PR group/app", "group/app #2: Checks failed · PR group/app"}
	if got := sortedBodies(n.sent); !slices.Equal(got, want) {
		t.Errorf("after the reads answered again, notices = %q, want %q: the pending verdict held through the failure", got, want)
	}
	if len(c.asked) != 6 {
		t.Errorf("reads over three cycles = %q, want both rows each cycle", c.asked)
	}
}

// A read that still answers no verdict sends nothing, and a first read seeds
// silently whatever it answers.
func TestNotice_UnknownReadAndFirstSightingAreSilent(t *testing.T) {
	const sel = "group/app"
	spec := gitlabRecord()
	c := newFillConn(&spec, forgeapi.FamilyGitLab, sel)
	waiting, settled := listed(sel, 1, 1), listed(sel, 2, 2)
	c.authored = []PR{waiting, settled}
	c.reads[readKey(sel, 1)] = gitlabRead(waiting, "pending")
	c.reads[readKey(sel, 2)] = gitlabRead(settled, "passing")
	p, _, n := noticePoller(t, c)

	p.sweep(t.Context())
	if len(n.sent) != 0 || len(c.asked) != 2 {
		t.Fatalf("a first cycle sent %+v after reads %q, want nothing after reading both rows", n.sent, c.asked)
	}

	c.reads[readKey(sel, 1)] = gitlabRead(waiting, "unknown")
	p.sweep(t.Context())
	if len(n.sent) != 0 || !slices.Contains(c.asked[2:], readKey(sel, 1)) {
		t.Errorf("a pending row read again as unknown sent %+v after reads %q, want a read and nothing sent", n.sent, c.asked)
	}

	moved := listed(sel, 2, 9)
	c.authored = []PR{waiting, moved}
	c.reads[readKey(sel, 2)] = gitlabRead(moved, "failing")
	p.sweep(t.Context())
	if got, want := sortedBodies(n.sent), []string{"group/app #2: Checks failed · PR group/app"}; !slices.Equal(got, want) {
		t.Errorf("a row seeded passing, moved and read failing sent %q, want %q", got, want)
	}
}

// A tracked row that leaves the authored list takes its read with it, so a
// server nobody opens does not hold one read per pull request it ever tracked.
func TestNotice_ClosedRowDropsItsRead(t *testing.T) {
	const sel = "group/app"
	spec := gitlabRecord()
	c := newFillConn(&spec, forgeapi.FamilyGitLab, sel)
	pr := listed(sel, 4, 0)
	c.authored = []PR{pr}
	c.reads[readKey(sel, 4)] = gitlabRead(pr, "passing")
	p, _, _ := noticePoller(t, c)

	p.sweep(t.Context())
	key := fillKey{conn: spec.ID, subject: marotte.PRSubject(spec.ID, repoIDOf(sel), 4).Key}
	if _, held := p.fills[key]; !held {
		t.Fatalf("after a push-only cycle the poller holds no read of the tracked row, want one")
	}
	c.authored = nil
	p.sweep(t.Context())
	if _, held := p.fills[key]; held || len(p.seen) != 0 {
		t.Errorf("after the row left the list the poller holds its read %v and %d subjects, want neither", held, len(p.seen))
	}
}

// A re-run outside marotte moves the verdict without moving the row's
// updated_at, so a watched row is read every cycle even after it settled.
func TestNotice_ASettledRowIsReadEveryCycle(t *testing.T) {
	cases := []struct {
		read   func(PR, string) PR
		spec   connectionSpec
		name   string
		family forgeapi.Family
		sel    string
	}{
		{name: "GitLab", family: forgeapi.FamilyGitLab, sel: "group/app", spec: gitlabRecord(), read: gitlabRead},
		{
			name: "Gitea", family: forgeapi.FamilyGitea, sel: "bob/app", spec: localGiteaRecord(),
			read: func(pr PR, check string) PR { return giteaRead(pr, check, "abc") },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newFillConn(&tc.spec, tc.family, tc.sel)
			pr := listed(tc.sel, 1, 0)
			c.authored = []PR{pr}
			c.reads[readKey(tc.sel, 1)] = tc.read(pr, "passing")
			p, _, n := noticePoller(t, c)

			p.sweep(t.Context())
			c.reads[readKey(tc.sel, 1)] = tc.read(pr, "failing")
			p.sweep(t.Context())

			want := []string{tc.sel + " #1: Checks failed · PR " + tc.sel}
			if got := sortedBodies(n.sent); len(c.asked) != 2 || !slices.Equal(got, want) {
				t.Errorf("two cycles over one listed row read passing then failing read %q and sent %q, want two reads and %q",
					c.asked, got, want)
			}
		})
	}
}

// A connection whose fillBound newest tracked rows stay pending still reads the
// rest: every row is read within len(rows)-fillBound+1 cycles after the first,
// while each of those cycles still reads the pending rows first.
func TestNotice_ARowBehindAFullBoundIsStillRead(t *testing.T) {
	const sel = "group/app"
	spec := gitlabRecord()
	c := newFillConn(&spec, forgeapi.FamilyGitLab, sel)
	for n := 1; n <= fillBound+1; n++ {
		pr := listed(sel, n, n)
		c.authored = append(c.authored, pr)
		c.reads[readKey(sel, n)] = gitlabRead(pr, "pending")
	}
	p, _, _ := noticePoller(t, c)
	p.sweep(t.Context())
	if slices.Contains(c.asked, readKey(sel, 1)) {
		t.Fatalf("Setup: the first cycle read %q, want the %d newest only", c.asked, fillBound)
	}

	oldest := readKey(sel, 1)
	for cycle := 2; cycle <= len(c.authored)-fillBound+2; cycle++ {
		c.asked = nil
		p.sweep(t.Context())
		pending := slices.DeleteFunc(slices.Clone(c.asked), func(k string) bool { return k == oldest })
		if len(pending) < fillBound-1 {
			t.Errorf("cycle %d read %q, want at least %d of the pending rows", cycle, c.asked, fillBound-1)
		}
		if len(pending) < len(c.asked) {
			return
		}
	}
	t.Errorf("%s was never read in the %d cycles after the first, want it read while the bound stays full of pending rows",
		oldest, len(c.authored)-fillBound+1)
}

// The Gitea family lists no source repository, so an authored row whose target
// no clone tracks is read once to learn its source: a row from a cloned fork is
// then watched and notifies, and a row from any other source is not read again.
func TestNotice_AGiteaPullRequestFromAClonedForkNotifies(t *testing.T) {
	spec := localGiteaRecord()
	c := newFillConn(&spec, forgeapi.FamilyGitea, "bob/lib")
	fromFork, elsewhere := listed("upstream/lib", 4, 1), listed("carol/other", 5, 0)
	c.authored = []PR{fromFork, elsewhere}
	readFrom := func(pr PR, source, check string) PR {
		got := giteaRead(pr, check, "abc")
		got.SourceRepoID = repoIDOf(source)
		return got
	}
	c.reads[readKey("upstream/lib", 4)] = readFrom(fromFork, "bob/lib", "pending")
	c.reads[readKey("carol/other", 5)] = readFrom(elsewhere, "carol/other", "pending")
	p, _, n := noticePoller(t, c)

	p.sweep(t.Context())
	p.sweep(t.Context())
	c.reads[readKey("upstream/lib", 4)] = readFrom(fromFork, "bob/lib", "passing")
	p.sweep(t.Context())

	want := []sentPush{{
		title: "upstream/lib #4", body: "Checks passed · PR upstream/lib", kind: marotte.PushKindPRStatus,
		subject: marotte.PRSubject(spec.ID, repoIDOf("upstream/lib"), 4),
	}}
	if !slices.Equal(n.sent, want) {
		t.Errorf("a pull request from the cloned fork read pending then passing sent %+v, want %+v (reads %q)",
			n.sent, want, c.asked)
	}
	reads := map[string]int{}
	for _, k := range c.asked {
		reads[k]++
	}
	if got := reads[readKey("carol/other", 5)]; got != 1 {
		t.Errorf("an authored row whose read names an untracked source was read %d times over three cycles, want once", got)
	}

	// A failed read keeps the source the last answered one named, so the row
	// stays watched and keeps its verdict.
	c.errs[readKey("upstream/lib", 4)] = errReadFailed
	p.sweep(t.Context())
	clear(c.errs)
	c.reads[readKey("upstream/lib", 4)] = readFrom(fromFork, "bob/lib", "failing")
	p.sweep(t.Context())
	if got, want := sortedBodies(n.sent), []string{
		"upstream/lib #4: Checks failed · PR upstream/lib", "upstream/lib #4: Checks passed · PR upstream/lib",
	}; !slices.Equal(got, want) {
		t.Errorf("after a failed read then a failing one, notices = %q, want %q", got, want)
	}
}

// The read that sorted an untracked authored row goes when the row leaves the
// list, so a server nobody opens holds no read per pull request it ever sorted.
func TestNotice_AnUntrackedRowLeavingTheListDropsItsRead(t *testing.T) {
	spec := localGiteaRecord()
	c := newFillConn(&spec, forgeapi.FamilyGitea, "bob/lib")
	elsewhere := listed("carol/other", 5, 0)
	c.authored = []PR{elsewhere}
	c.reads[readKey("carol/other", 5)] = giteaRead(elsewhere, "passing", "abc")
	p, _, _ := noticePoller(t, c)

	p.sweep(t.Context())
	key := fillKey{conn: spec.ID, subject: marotte.PRSubject(spec.ID, repoIDOf("carol/other"), 5).Key}
	if _, held := p.fills[key]; !held {
		t.Fatalf("Setup: after a push-only cycle the poller holds no read of the authored row, want the one that sorted it")
	}
	c.authored = nil
	p.sweep(t.Context())
	if _, held := p.fills[key]; held {
		t.Errorf("after the row left the list the poller still holds its read, want none")
	}
}

// A settled row the bound defers is read again later and is not unfilled, so a
// connection with more tracked rows than the bound does not log every cycle.
func TestNotice_ADeferredRereadIsNotLoggedUnfilled(t *testing.T) {
	logs := capture.Default(t)
	const sel = "group/app"
	const msg = "pr fill: the bound left rows unfilled"
	spec := gitlabRecord()
	c := newFillConn(&spec, forgeapi.FamilyGitLab, sel)
	for n := 1; n <= fillBound+1; n++ {
		pr := listed(sel, n, n)
		c.authored = append(c.authored, pr)
		c.reads[readKey(sel, n)] = gitlabRead(pr, "passing")
	}
	p, _, _ := noticePoller(t, c)

	p.sweep(t.Context())
	if got := logs.CountExact(msg); got != 1 {
		t.Fatalf("Setup: %d %q lines after a first cycle that left the oldest row unread, want 1", got, msg)
	}
	p.sweep(t.Context())
	p.sweep(t.Context())
	if got := logs.CountExact(msg); got != 1 {
		t.Errorf("%d %q lines after two cycles that only deferred re-reads of settled rows, want the first cycle's 1", got, msg)
	}
	if !slices.Contains(c.asked, readKey(sel, 1)) {
		t.Errorf("reads %q never reached the oldest row, want it read", c.asked)
	}
}

// One cycle where one row's read fails and another's answers: the answered row
// notifies, the failed one keeps its verdict and is logged once, and both are
// read again on the next cycle.
func TestNotice_OneFailedReadBesideAnAnsweredOne(t *testing.T) {
	logs := capture.Default(t)
	const sel = "group/app"
	const msg = "pr fill: reading pull requests failed"
	spec := gitlabRecord()
	c := newFillConn(&spec, forgeapi.FamilyGitLab, sel)
	a, b := listed(sel, 1, 1), listed(sel, 2, 2)
	c.authored = []PR{a, b}
	c.reads[readKey(sel, 1)] = gitlabRead(a, "pending")
	c.reads[readKey(sel, 2)] = gitlabRead(b, "pending")
	p, _, n := noticePoller(t, c)
	p.sweep(t.Context())

	c.errs[readKey(sel, 1)] = errReadFailed
	c.reads[readKey(sel, 2)] = gitlabRead(b, "failing")
	p.sweep(t.Context())
	if got, want := sortedBodies(n.sent), []string{"group/app #2: Checks failed · PR group/app"}; !slices.Equal(got, want) {
		t.Errorf("a cycle with one failed and one failing read sent %q, want %q", got, want)
	}
	if got := logs.CountExact(msg); got != 1 {
		t.Errorf("%d %q lines for a cycle with one failed read, want 1", got, msg)
	}

	clear(c.errs)
	c.reads[readKey(sel, 1)] = gitlabRead(a, "passing")
	c.asked = nil
	p.sweep(t.Context())
	want := []string{"group/app #1: Checks passed · PR group/app", "group/app #2: Checks failed · PR group/app"}
	if got := sortedBodies(n.sent); !slices.Equal(got, want) {
		t.Errorf("after the failed read answered passing, notices = %q, want %q: its pending verdict held", got, want)
	}
	if !slices.Contains(c.asked, readKey(sel, 1)) || !slices.Contains(c.asked, readKey(sel, 2)) {
		t.Errorf("the cycle after a partial failure read %q, want both rows", c.asked)
	}
}

// A push-only cycle with nobody present costs each connection one authored
// list and no account read, plus at most fillBound reads of its tracked rows.
func TestNotice_PushOnlyCycleCost(t *testing.T) {
	numbers := make([]int, 0, 12)
	for n := 1; n <= 12; n++ {
		numbers = append(numbers, n)
	}
	gl := gitlabMRs(t, "RUNNING", numbers...)
	gt := giteaPulls(t, []string{"pending"}, 1, 2, 3)
	glSpec, gtSpec := gitlabRecord(), mountedSpec(t, KindGitea, gt)
	m := sourceManager(t, map[string][]forgeapi.Option{"https://gitlab.com": {toFake(t, gl)}, gtSpec.WebBaseURL: nil}, glSpec, gtSpec)
	p, g, _ := forgePoller(m,
		RepoOrigin{Dir: "app", WebBase: "https://gitlab.com", Slug: "group/app"},
		RepoOrigin{Dir: "gitea-app", WebBase: gtSpec.WebBaseURL, Slug: "bob/app"})
	g.present, g.push = false, true
	glBefore, gtBefore := len(gl.Requests()), len(gt.Requests())

	p.sweep(t.Context())

	count := func(routes []string, route string) int {
		return len(slices.DeleteFunc(slices.Clone(routes), func(r string) bool { return r != route }))
	}
	var glRoutes, gtRoutes []string
	for _, r := range gl.Requests()[glBefore:] {
		glRoutes = append(glRoutes, r.Route)
	}
	for _, r := range gt.Requests()[gtBefore:] {
		gtRoutes = append(gtRoutes, r.Route)
	}
	if lists, users := count(glRoutes, "GET /merge_requests"), count(glRoutes, "GET /user"); lists != 1 || users != 0 {
		t.Errorf("GitLab: a push-only cycle sent %d lists and %d account reads, want 1 and none (%q)", lists, users, glRoutes)
	}
	if lists, users := count(gtRoutes, "GET /repos/issues/search"), count(gtRoutes, "GET /user"); lists != 1 || users != 0 {
		t.Errorf("Gitea: a push-only cycle sent %d lists and %d account reads, want 1 and none (%q)", lists, users, gtRoutes)
	}
	if n := gitlabReads(t, gl); n != fillBound {
		t.Errorf("GitLab: a push-only cycle over 12 tracked rows read %d, want the bound %d", n, fillBound)
	}
	reads := 0
	for _, r := range gtRoutes {
		if strings.HasPrefix(r, "GET /repos/bob/app/pulls/") {
			reads++
		}
	}
	if reads != 3 {
		t.Errorf("Gitea: a push-only cycle over 3 tracked rows read %d, want 3 (%q)", reads, gtRoutes)
	}
}
