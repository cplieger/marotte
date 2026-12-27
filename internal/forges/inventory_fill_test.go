package forges

// The view-gated fill: while a client shows the pull-request view, a present
// cycle reads at most ten rows of a connection one by one, pending first, then
// never filled, then moved, then settled rows longest unread first, and every
// such row says per field why it holds the value it does.

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/slogx/capture"
)

// fillConn is one connection a fillSource answers: its owner and authored
// rows, the reads and queue places of its rows by readKey, and every read
// asked of it, in order.
type fillConn struct {
	reads    map[string]PR
	errs     map[string]error
	places   map[string]map[int]QueuePlace
	queueErr error
	conn     PRConnection
	family   forgeapi.Family
	clones   []CloneRepo
	owned    []PR
	authored []PR
	asked    []string
	queued   []string
	gone     bool
}

func newFillConn(spec *connectionSpec, family forgeapi.Family, clones ...string) *fillConn {
	c := &fillConn{
		reads: map[string]PR{}, errs: map[string]error{}, family: family,
		conn: PRConnection{ID: spec.ID, Account: "bob", WebBase: "https://" + spec.Host},
	}
	for _, sel := range clones {
		c.clones = append(c.clones, CloneRepo{Dir: sel, ForgeID: spec.ID, RepoID: repoIDOf(sel)})
	}
	return c
}

func readKey(selector string, number int) string { return selector + "#" + strconv.Itoa(number) }

func (c *fillConn) readPR(_ context.Context, repoID string, number int) (PR, error) {
	ref, err := forgeapi.DecodeRepoRef(repoID, c.family)
	if err != nil {
		return PR{}, err
	}
	key := readKey(ref.Selector, number)
	c.asked = append(c.asked, key)
	if err := c.errs[key]; err != nil {
		return PR{}, err
	}
	got, ok := c.reads[key]
	if !ok {
		return PR{}, &forgeapi.Error{Kind: forgeapi.KindNotFound}
	}
	return got, nil
}

func (c *fillConn) readQueue(_ context.Context, repoID string, _ int64, _ []int) (map[int]QueuePlace, error) {
	ref, err := forgeapi.DecodeRepoRef(repoID, c.family)
	if err != nil {
		return nil, err
	}
	c.queued = append(c.queued, ref.Selector)
	if c.queueErr != nil {
		return nil, c.queueErr
	}
	return maps.Clone(c.places[ref.Selector]), nil
}

// fillSource is a PRSource over scripted connections, answering as the
// production source does: present, every scope a connection holds; otherwise
// the authored rows of a connection a clone tracks.
type fillSource struct{ conns []*fillConn }

func (s *fillSource) Read(_ context.Context, present bool, _ func(PRConnection, Scope) forgeapi.Cursor) []ConnectionRead {
	var out []ConnectionRead
	for _, c := range s.conns {
		if c.gone {
			continue
		}
		r := ConnectionRead{Conn: c.conn, Family: c.family, Clones: c.clones}
		if present || len(c.clones) > 0 {
			if present && c.owned != nil {
				r.Pages = append(r.Pages, scopePage{Scope: Scope{Kind: scopeOwner, Owner: c.conn.Account}, Rows: slices.Clone(c.owned)})
			}
			r.Pages = append(r.Pages, scopePage{Scope: authoredScope, Rows: slices.Clone(c.authored)})
			r.ReadPR = c.readPR
			if c.places != nil {
				r.ReadQueue = c.readQueue
			}
		}
		out = append(out, r)
	}
	return out
}

var fillBase = time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)

// listed is a list row of selector's pull request number, updated minute
// minutes after fillBase, every field a list may leave out unknown.
func listed(selector string, number, minute int) PR {
	return PR{
		RepoID: repoIDOf(selector), Repo: selector, Title: "PR " + selector, State: "open", Number: number,
		UpdatedAt: fillBase.Add(time.Duration(minute) * time.Minute).UnixMilli(),
		Action: PRAction{
			Checks: "unknown", Mergeable: "unknown", MergeBlocked: "unknown", AutoMergeArmed: "unknown", DirectMerge: "unknown",
		},
	}
}

// gitlabRead is a GitLab read of pr: one pipeline verdict, no counts, and the
// merge state and direct merge its list rows lack.
func gitlabRead(pr PR, check string) PR {
	pr.Action.Checks, pr.Action.Mergeable, pr.Action.MergeBlocked = check, "yes", "none"
	pr.Action.AutoMergeArmed, pr.Action.DirectMerge = "no", "yes"
	return pr
}

// giteaRead is a Gitea family read of pr: the branches, the head, a complete
// fold with counts and mergeable, and still no block reason or auto-merge.
func giteaRead(pr PR, check, head string) PR {
	pr.SourceBranch, pr.TargetBranch, pr.HeadSHA = "feature", "main", head
	pr.Action.Checks, pr.Action.Mergeable = check, "yes"
	pr.Action.ChecksPassing, pr.Action.ChecksTotal = 2, 2
	return pr
}

// githubListed is a GitHub list row: its checks and head, merge state unknown.
func githubListed(selector string, number int) PR {
	pr := listed(selector, number, 0)
	pr.Action.Checks, pr.HeadSHA = "pending", "abc123"
	return pr
}

// githubRead is a GitHub read of pr: the merge state its list leaves out.
func githubRead(pr PR) PR {
	pr.Action.Checks, pr.Action.Mergeable, pr.Action.MergeBlocked = "passing", "yes", "none"
	return pr
}

const viewerTag = "tab-a"

func fillPoller(t *testing.T, conns ...*fillConn) (*PRStatusPoller, *fakeGate, *fakeNotifier) {
	t.Helper()
	g := &fakeGate{present: true}
	n := &fakeNotifier{}
	return NewPRStatusPoller(&fillSource{conns: conns}, n, g.Open, WithViewers(newLivePresence(viewerTag))), g, n
}

func rowIn(t *testing.T, e *InventoryEntry, number int) PR {
	t.Helper()
	for i := range e.Scopes {
		for _, row := range e.Scopes[i].Rows {
			if row.Number == number {
				return row
			}
		}
	}
	t.Fatalf("no row #%d in entry %s", number, e.ForgeID)
	return PR{}
}

func fillsOf(row *PR) map[string]FieldFill {
	out := make(map[string]FieldFill, len(row.Fill))
	for _, f := range row.Fill {
		out[f.Field] = f
	}
	return out
}

func gitlabFills(reason string, asOf int64) map[string]FieldFill {
	return map[string]FieldFill{
		"checks":        {Field: "checks", Reason: reason, AsOf: asOf},
		"mergeable":     {Field: "mergeable", Reason: reason, AsOf: asOf},
		"merge_blocked": {Field: "merge_blocked", Reason: reason, AsOf: asOf},
		"direct_merge":  {Field: "direct_merge", Reason: reason, AsOf: asOf},
		"check_counts":  {Field: "check_counts", Reason: "not_supplied"},
	}
}

func githubFills(reason string, asOf int64) map[string]FieldFill {
	return map[string]FieldFill{
		"mergeable":     {Field: "mergeable", Reason: reason, AsOf: asOf},
		"merge_blocked": {Field: "merge_blocked", Reason: reason, AsOf: asOf},
	}
}

func asOfOf(row *PR) int64 { return fillsOf(row)["checks"].AsOf }

func unfilledBy(logs *capture.Recorder, msg string) map[string]string {
	out := map[string]string{}
	for _, r := range logs.Records() {
		if r.Message != msg {
			continue
		}
		var forge, unfilled string
		r.Attrs(func(a slog.Attr) bool {
			switch a.Key {
			case "forge":
				forge = a.Value.String()
			case "unfilled":
				unfilled = a.Value.String()
			}
			return true
		})
		out[forge] = unfilled
	}
	return out
}

var errReadFailed = &forgeapi.Error{Kind: forgeapi.KindTransient}

// Without a viewer only the notice reads, and it reads only the rows it tracks:
// a row in a repository no clone tracks stays as its list answered it.
func TestFill_NoViewerReadsNoUntrackedRow(t *testing.T) {
	spec := gitlabRecord()
	c := newFillConn(&spec, forgeapi.FamilyGitLab, "group/lib")
	pr := listed("group/app", 1, 0)
	c.authored = []PR{pr}
	c.reads[readKey("group/app", 1)] = gitlabRead(pr, "passing")
	p, g, _ := fillPoller(t, c)

	p.sweep(t.Context())

	if len(c.asked) != 0 {
		t.Errorf("a present cycle with no viewer read %q, want no read", c.asked)
	}
	e := entryFor(t, p, spec.ID)
	row := rowIn(t, &e, 1)
	if got, want := fillsOf(&row), gitlabFills("not_on_list", 0); !maps.Equal(got, want) {
		t.Errorf("unread GitLab row fill = %+v, want %+v", got, want)
	}
	if row.Action.Checks != "unknown" || row.Action.Mergeable != "unknown" {
		t.Errorf("unread GitLab row checks %q, mergeable %q; want the list's unknown for both",
			row.Action.Checks, row.Action.Mergeable)
	}

	p.viewers.watch(viewerTag, "", true)
	g.present, g.push = false, true
	p.sweep(t.Context())
	if len(c.asked) != 0 {
		t.Errorf("a push-only cycle with a viewer read %q, want no read", c.asked)
	}
}

func TestFill_BoundIsTenPerConnectionPerCycle(t *testing.T) {
	logs := capture.Default(t)
	glSpec, gtSpec, cbSpec := gitlabRecord(), localGiteaRecord(), specFor(KindCodeberg, "codeberg.org")
	gl, gt, cb := newFillConn(&glSpec, forgeapi.FamilyGitLab), newFillConn(&gtSpec, forgeapi.FamilyGitea),
		newFillConn(&cbSpec, forgeapi.FamilyGitea)
	for n := 1; n <= 13; n++ {
		pr := listed("group/app", n, n)
		gl.authored = append(gl.authored, pr)
		gl.reads[readKey("group/app", n)] = gitlabRead(pr, "passing")
	}
	// The Gitea rows alternate between the owner and authored scopes, so only a
	// read order across scopes reads the newest first.
	for n := 1; n <= 12; n++ {
		pr := listed("bob/app", n, n)
		if n%2 == 0 {
			gt.owned = append(gt.owned, pr)
		} else {
			gt.authored = append(gt.authored, pr)
		}
		gt.reads[readKey("bob/app", n)] = giteaRead(pr, "passing", "abc")
	}
	// Codeberg has exactly the bound due, so it leaves none.
	for n := 1; n <= 10; n++ {
		pr := listed("carol/site", n, n)
		cb.authored = append(cb.authored, pr)
		cb.reads[readKey("carol/site", n)] = giteaRead(pr, "passing", "abc")
	}
	p, _, _ := fillPoller(t, gl, gt, cb)
	p.viewers.watch(viewerTag, "", true)

	p.sweep(t.Context())

	newest := func(sel string, from int) []string {
		out := make([]string, 0, 10)
		for n := from; n > from-10; n-- {
			out = append(out, readKey(sel, n))
		}
		return out
	}
	if want := newest("group/app", 13); !slices.Equal(gl.asked, want) {
		t.Errorf("one viewed cycle read GitLab rows %q, want the ten newest %q", gl.asked, want)
	}
	if want := newest("bob/app", 12); !slices.Equal(gt.asked, want) {
		t.Errorf("one viewed cycle read Gitea rows %q, want the ten newest across both scopes %q", gt.asked, want)
	}
	if want := newest("carol/site", 10); !slices.Equal(cb.asked, want) {
		t.Errorf("one viewed cycle read Codeberg rows %q, want all ten %q", cb.asked, want)
	}
	const msg = "pr fill: the bound left rows unfilled"
	if got, want := unfilledBy(logs, msg), map[string]string{glSpec.ID: "3", gtSpec.ID: "2"}; !maps.Equal(got, want) {
		t.Errorf("unfilled counts per connection = %v, want %v and none for a connection the bound covers", got, want)
	}

	// The second cycle reads the rows the first left, then settled rows up to
	// the bound; the third starts with the settled rows the second left.
	p.sweep(t.Context())
	if len(gl.asked) < 10 || len(gt.asked) < 10 || len(cb.asked) < 10 {
		t.Fatalf("Setup: the first viewed cycle read %d GitLab, %d Gitea and %d Codeberg rows, want ten each",
			len(gl.asked), len(gt.asked), len(cb.asked))
	}
	second := map[string][]string{"GitLab": gl.asked[10:], "Gitea": gt.asked[10:], "Codeberg": cb.asked[10:]}
	wantSecond := map[string][]string{
		"GitLab":   slices.Concat(newest("group/app", 3)[:3], newest("group/app", 13)[:7]),
		"Gitea":    slices.Concat(newest("bob/app", 2)[:2], newest("bob/app", 12)[:8]),
		"Codeberg": newest("carol/site", 10),
	}
	for name, want := range wantSecond {
		if !slices.Equal(second[name], want) {
			t.Errorf("second viewed cycle read %s rows %q, want the unfilled rest, then settled rows newest first %q",
				name, second[name], want)
		}
	}
	p.sweep(t.Context())
	if len(gl.asked) != 30 {
		t.Fatalf("three viewed cycles read %d GitLab rows, want 30: the bound each cycle", len(gl.asked))
	}
	if got, want := gl.asked[20:23], newest("group/app", 6)[:3]; !slices.Equal(got, want) {
		t.Errorf("third viewed cycle began with GitLab rows %q, want %q, the settled rows unread since the first cycle", got, want)
	}
	if n := logs.CountExact(msg); n != 2 {
		t.Errorf("%d unfilled lines after cycles that left only settled rows, want the first cycle's 2", n)
	}
}

func TestFill_OrderIsPendingThenUnfilledThenMoved(t *testing.T) {
	const sel = "group/app"
	spec := gitlabRecord()
	c := newFillConn(&spec, forgeapi.FamilyGitLab)
	a, b, d := listed(sel, 1, 1), listed(sel, 2, 3), listed(sel, 3, 0)
	failed := listed(sel, 5, 6)
	c.authored = []PR{a, b, d, failed}
	c.reads[readKey(sel, 1)] = gitlabRead(a, "pending")
	c.reads[readKey(sel, 2)] = gitlabRead(b, "passing")
	c.reads[readKey(sel, 3)] = gitlabRead(d, "passing")
	c.errs[readKey(sel, 5)] = errReadFailed
	p, _, _ := fillPoller(t, c)
	p.viewers.watch(viewerTag, "", true)
	p.sweep(t.Context())
	if len(c.asked) != 4 {
		t.Fatalf("Setup: the first viewed cycle read %q, want all four rows", c.asked)
	}

	// Newest first, the list is #5 (its read failed), #2 (moved), #4 (never
	// filled), #1 (pending), #3 (settled).
	moved, fresh := listed(sel, 2, 5), listed(sel, 4, 2)
	c.authored = []PR{a, moved, d, fresh, failed}
	c.reads[readKey(sel, 2)] = gitlabRead(moved, "passing")
	c.reads[readKey(sel, 4)] = gitlabRead(fresh, "passing")
	c.asked = nil
	p.sweep(t.Context())

	want := []string{readKey(sel, 1), readKey(sel, 5), readKey(sel, 4), readKey(sel, 2), readKey(sel, 3)}
	if !slices.Equal(c.asked, want) {
		t.Errorf("second cycle reads = %q, want pending #1, then unfilled #5 and #4 newest first, then moved #2, "+
			"then settled #3: %q", c.asked, want)
	}
}

// A re-run restarts the checks without moving updated_at, so the cycle after a
// refill reads the row with the unfilled ones, before the settled rows.
func TestFill_ARefilledRowIsReadFirst(t *testing.T) {
	const sel = "group/app"
	spec := gitlabRecord()
	c := newFillConn(&spec, forgeapi.FamilyGitLab)
	older, newer := listed(sel, 1, 0), listed(sel, 2, 1)
	c.authored = []PR{newer, older}
	c.reads[readKey(sel, 1)] = gitlabRead(older, "failing")
	c.reads[readKey(sel, 2)] = gitlabRead(newer, "passing")
	p, _, _ := fillPoller(t, c)
	p.viewers.watch(viewerTag, "", true)
	p.sweep(t.Context())

	c.reads[readKey(sel, 1)] = gitlabRead(older, "pending")
	c.asked = nil
	p.refill(spec.ID, older.RepoID, older.Number)
	p.sweep(t.Context())

	if want := []string{readKey(sel, 1), readKey(sel, 2)}; !slices.Equal(c.asked, want) {
		t.Errorf("reads after a refill = %q, want the refilled #1 before the newer settled #2: %q", c.asked, want)
	}
	e := entryFor(t, p, spec.ID)
	if row := rowIn(t, &e, 1); row.Action.Checks != "pending" {
		t.Errorf("row checks after the refill's cycle = %q, want the new read's pending", row.Action.Checks)
	}
}

// A moved base branch changes mergeability without moving updated_at, so a
// viewed cycle reads a settled row again. An unviewed cycle does not, and lays
// the last read.
func TestFill_AViewedSettledRowIsReadAgain(t *testing.T) {
	cases := []struct {
		read   func(PR) PR
		spec   connectionSpec
		name   string
		sel    string
		family forgeapi.Family
	}{
		{name: "GitHub", family: forgeapi.FamilyGitHub, spec: githubRecord(), sel: "bob/app", read: githubRead},
		{
			name: "GitLab", family: forgeapi.FamilyGitLab, spec: gitlabRecord(), sel: "group/app",
			read: func(pr PR) PR { return gitlabRead(pr, "passing") },
		},
		{
			name: "Gitea", family: forgeapi.FamilyGitea, spec: localGiteaRecord(), sel: "bob/app",
			read: func(pr PR) PR { return giteaRead(pr, "passing", "abc") },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newFillConn(&tc.spec, tc.family)
			pr := listed(tc.sel, 1, 0)
			key := readKey(tc.sel, 1)
			c.authored = []PR{pr}
			c.reads[key] = tc.read(pr)
			p, _, _ := fillPoller(t, c)
			p.viewers.watch(viewerTag, "", true)
			p.sweep(t.Context())

			conflicted := tc.read(pr)
			conflicted.Action.Mergeable = "no"
			c.reads[key] = conflicted
			before := time.Now().UnixMilli()
			p.sweep(t.Context())

			if want := []string{key, key}; !slices.Equal(c.asked, want) {
				t.Errorf("reads over two viewed cycles of an unchanged row = %q, want %q", c.asked, want)
			}
			e := entryFor(t, p, tc.spec.ID)
			row := rowIn(t, &e, 1)
			asOf := fillsOf(&row)["mergeable"].AsOf
			if row.Action.Mergeable != "no" || asOf < before {
				t.Errorf("after the second viewed cycle: mergeable %q, as_of %d; want the new read's no, at or after %d",
					row.Action.Mergeable, asOf, before)
			}

			p.viewers.watch(viewerTag, "", false)
			p.sweep(t.Context())

			if len(c.asked) != 2 {
				t.Errorf("reads after an unviewed cycle = %q, want the two viewed reads only", c.asked)
			}
			e = entryFor(t, p, tc.spec.ID)
			row = rowIn(t, &e, 1)
			if got := fillsOf(&row)["mergeable"]; got.Reason != "filled" || got.AsOf != asOf || row.Action.Mergeable != "no" {
				t.Errorf("unviewed cycle: mergeable %q, fill %+v; want the last read's no, filled as of %d",
					row.Action.Mergeable, got, asOf)
			}
		})
	}
}

// GitHub and GitLab answer merge state unknown while they compute it, so a
// viewed cycle reads such a row before the settled rows. A field the family's
// read never supplies is unknown on every read and does not count, and an
// unviewed cycle, whose notice reads no merge state, does not rank by it.
func TestFill_AComputingMergeStateIsReadFirstWhileViewed(t *testing.T) {
	cases := []struct {
		read        func(PR) PR
		computing   func(*PRAction)
		spec        connectionSpec
		name        string
		sel         string
		wantBlocked string
		clones      []string
		family      forgeapi.Family
		viewed      bool
	}{
		{
			name: "GitHubMergeable", family: forgeapi.FamilyGitHub, spec: githubRecord(), sel: "bob/app", viewed: true,
			read: githubRead, computing: func(a *PRAction) { a.Mergeable = "unknown" }, wantBlocked: "none",
		},
		{
			name: "GitLabBlockReason", family: forgeapi.FamilyGitLab, spec: gitlabRecord(), sel: "group/app", viewed: true,
			read:      func(pr PR) PR { return gitlabRead(pr, "passing") },
			computing: func(a *PRAction) { a.MergeBlocked = "unknown" }, wantBlocked: "none",
		},
		{
			name: "GiteaMergeable", family: forgeapi.FamilyGitea, spec: localGiteaRecord(), sel: "bob/app", viewed: true,
			read:      func(pr PR) PR { return giteaRead(pr, "passing", "abc") },
			computing: func(a *PRAction) { a.Mergeable = "unknown" }, wantBlocked: "unknown",
		},
		{
			name: "GitLabUnviewed", family: forgeapi.FamilyGitLab, spec: gitlabRecord(), sel: "group/app",
			clones:    []string{"group/app"},
			read:      func(pr PR) PR { return gitlabRead(pr, "passing") },
			computing: func(a *PRAction) { a.MergeBlocked = "unknown" }, wantBlocked: "none",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newFillConn(&tc.spec, tc.family, tc.clones...)
			older, newer := listed(tc.sel, 1, 0), listed(tc.sel, 2, 1)
			olderKey, newerKey := readKey(tc.sel, 1), readKey(tc.sel, 2)
			c.authored = []PR{newer, older}
			computing := tc.read(older)
			tc.computing(&computing.Action)
			c.reads[olderKey], c.reads[newerKey] = computing, tc.read(newer)
			p, _, _ := fillPoller(t, c)
			if tc.viewed {
				p.viewers.watch(viewerTag, "", true)
			}
			p.sweep(t.Context())
			if want := []string{newerKey, olderKey}; !slices.Equal(c.asked, want) {
				t.Fatalf("Setup: the first cycle read %q, want both rows newest first %q", c.asked, want)
			}

			c.reads[olderKey] = tc.read(older)
			c.asked = nil
			p.sweep(t.Context())

			want := []string{newerKey, olderKey}
			if tc.viewed {
				want = []string{olderKey, newerKey}
			}
			if !slices.Equal(c.asked, want) {
				t.Errorf("second cycle reads = %q, want %q", c.asked, want)
			}
			e := entryFor(t, p, tc.spec.ID)
			if row := rowIn(t, &e, 1); row.Action.Mergeable != "yes" || row.Action.MergeBlocked != tc.wantBlocked {
				t.Errorf("row #1 after its second read: mergeable %q, blocked %q; want yes and %q",
					row.Action.Mergeable, row.Action.MergeBlocked, tc.wantBlocked)
			}
		})
	}
}

// A read newer than its list already saw the update the next list shows, so
// the next cycle ranks that row settled, after a row that did move.
func TestFill_AReadNewerThanItsListIsNotMoved(t *testing.T) {
	const sel = "group/app"
	spec := gitlabRecord()
	c := newFillConn(&spec, forgeapi.FamilyGitLab)
	stale, current := listed(sel, 1, 0), listed(sel, 1, 5)
	before, moved := listed(sel, 2, 1), listed(sel, 2, 3)
	c.authored = []PR{before, stale}
	c.reads[readKey(sel, 1)] = gitlabRead(current, "passing")
	c.reads[readKey(sel, 2)] = gitlabRead(before, "passing")
	p, _, _ := fillPoller(t, c)
	p.viewers.watch(viewerTag, "", true)
	p.sweep(t.Context())

	c.authored = []PR{current, moved}
	c.reads[readKey(sel, 2)] = gitlabRead(moved, "passing")
	c.asked = nil
	p.sweep(t.Context())

	if want := []string{readKey(sel, 2), readKey(sel, 1)}; !slices.Equal(c.asked, want) {
		t.Errorf("reads = %q, want moved #2 before #1, whose first read already saw its update: %q", c.asked, want)
	}
}

func TestFill_FailedReadIsUnread(t *testing.T) {
	const sel = "group/app"
	spec := gitlabRecord()
	c := newFillConn(&spec, forgeapi.FamilyGitLab)
	pr := listed(sel, 1, 0)
	c.authored = []PR{pr}
	c.errs[readKey(sel, 1)] = errReadFailed
	p, _, _ := fillPoller(t, c)
	p.viewers.watch(viewerTag, "", true)
	unread := func(when string) {
		t.Helper()
		e := entryFor(t, p, spec.ID)
		row := rowIn(t, &e, 1)
		if got, want := fillsOf(&row), gitlabFills("unread", 0); !maps.Equal(got, want) {
			t.Errorf("%s: fill = %+v, want %+v", when, got, want)
		}
		if row.Action.Checks != "unknown" {
			t.Errorf("%s: checks %q, want the list's unknown", when, row.Action.Checks)
		}
	}

	p.sweep(t.Context())
	unread("a failed first read")

	delete(c.errs, readKey(sel, 1))
	c.reads[readKey(sel, 1)] = gitlabRead(pr, "pending")
	p.sweep(t.Context())
	e := entryFor(t, p, spec.ID)
	if row := rowIn(t, &e, 1); row.Action.Checks != "pending" || fillsOf(&row)["checks"].Reason != "filled" {
		t.Errorf("after a read that answered: checks %q, fill %+v; want pending and filled", row.Action.Checks, row.Fill)
	}

	c.errs[readKey(sel, 1)] = errReadFailed
	p.sweep(t.Context())
	unread("a failed read of a row filled before")
	if len(c.asked) != 3 {
		t.Errorf("reads over three cycles = %q, want three: a failed and a pending row are read again", c.asked)
	}
}

// A Gitea fold past its page bound marks the row it was read for, so the
// partial travels with the counts the read laid.
func TestFill_AReadsPartialTravelsWithItsCounts(t *testing.T) {
	spec := localGiteaRecord()
	c := newFillConn(&spec, forgeapi.FamilyGitea)
	whole, capped := listed("bob/app", 1, 1), listed("bob/app", 2, 0)
	c.authored = []PR{whole, capped}
	c.reads[readKey("bob/app", 1)] = giteaRead(whole, "passing", "abc123")
	read := giteaRead(capped, "unknown", "def456")
	read.Partial = &PartialResult{Reason: forgeapi.PartialPaginationCap.String(), Fetched: 100, OmittedAtLeast: 1}
	c.reads[readKey("bob/app", 2)] = read
	p, _, _ := fillPoller(t, c)
	p.viewers.watch(viewerTag, "", true)

	p.sweep(t.Context())

	e := entryFor(t, p, spec.ID)
	if row := rowIn(t, &e, 1); row.Partial != nil {
		t.Errorf("a complete fold's row partial = %+v, want none", row.Partial)
	}
	row := rowIn(t, &e, 2)
	if row.Partial == nil || *row.Partial != *read.Partial || row.Action.Checks != "unknown" {
		t.Errorf("a fold past its page bound: partial %+v, checks %q; want %+v and unknown", row.Partial, row.Action.Checks, read.Partial)
	}
}

// GitHub's list carries the checks the notice compares, so only a viewer's
// cycle reads a GitHub row.
func TestFill_GitHubIsNotReadForTheNotice(t *testing.T) {
	spec := githubRecord()
	c := newFillConn(&spec, forgeapi.FamilyGitHub, "bob/app")
	pr := githubListed("bob/app", 1)
	c.authored = []PR{pr}
	c.reads[readKey("bob/app", 1)] = githubRead(pr)
	p, g, _ := fillPoller(t, c)

	p.sweep(t.Context())
	g.present, g.push = false, true
	p.sweep(t.Context())

	if len(c.asked) != 0 {
		t.Errorf("an unviewed present cycle and a push-only cycle read %q, want no read", c.asked)
	}
	if got := slices.Sorted(maps.Keys(p.seen)); !slices.Equal(got, []string{subjectKey(spec.ID, "bob/app", 1)}) {
		t.Errorf("tracked subjects = %q, want the watched row: the setup must make the notice watch it", got)
	}
}

func TestFill_ARowInTwoScopesIsReadOnce(t *testing.T) {
	spec := localGiteaRecord()
	c := newFillConn(&spec, forgeapi.FamilyGitea)
	pr := listed("bob/app", 1, 0)
	c.owned, c.authored = []PR{pr}, []PR{pr}
	c.reads[readKey("bob/app", 1)] = giteaRead(pr, "passing", "abc123")
	p, _, _ := fillPoller(t, c)
	p.viewers.watch(viewerTag, "", true)

	p.sweep(t.Context())

	if len(c.asked) != 1 {
		t.Errorf("reads of a row the owner and authored scopes both list = %q, want one", c.asked)
	}
	e := entryFor(t, p, spec.ID)
	if len(e.Scopes) != 2 {
		t.Fatalf("Setup: entry scopes %+v, want the owner and authored scopes", e.Scopes)
	}
	for i := range e.Scopes {
		for _, row := range e.Scopes[i].Rows {
			if row.HeadSHA != "abc123" || fillsOf(&row)["head_sha"].Reason != "filled" {
				t.Errorf("%s row head %q, fill %+v; want the one read's abc123, filled", e.Scopes[i].Scope, row.HeadSHA, row.Fill)
			}
		}
	}
}

// A fill forgotten with its row, its gate or its connection is not laid again:
// the row says its list holds the fields until a read answers.
func TestFill_AForgottenFillIsNotLaid(t *testing.T) {
	setup := func(t *testing.T) (*PRStatusPoller, *fakeGate, *fillConn) {
		t.Helper()
		spec := gitlabRecord()
		c := newFillConn(&spec, forgeapi.FamilyGitLab)
		pr := listed("group/app", 1, 0)
		c.authored = []PR{pr}
		c.reads[readKey("group/app", 1)] = gitlabRead(pr, "passing")
		p, g, _ := fillPoller(t, c)
		p.viewers.watch(viewerTag, "", true)
		p.sweep(t.Context())
		if len(c.asked) != 1 {
			t.Fatalf("Setup: the first viewed cycle read %q, want the row", c.asked)
		}
		return p, g, c
	}
	notLaid := func(t *testing.T, p *PRStatusPoller, c *fillConn) {
		t.Helper()
		p.viewers.watch(viewerTag, "", false)
		p.sweep(t.Context())
		e := entryFor(t, p, c.conn.ID)
		row := rowIn(t, &e, 1)
		if got, want := fillsOf(&row), gitlabFills("not_on_list", 0); !maps.Equal(got, want) {
			t.Errorf("unviewed cycle after the fill was forgotten: fill = %+v, want %+v", got, want)
		}
	}
	t.Run("RowLeft", func(t *testing.T) {
		p, _, c := setup(t)
		rows := c.authored
		c.authored = nil
		p.sweep(t.Context())
		c.authored = rows
		notLaid(t, p, c)
	})
	t.Run("GateClosed", func(t *testing.T) {
		p, g, c := setup(t)
		g.present = false
		p.sweep(t.Context())
		g.present = true
		notLaid(t, p, c)
	})
	t.Run("Disconnected", func(t *testing.T) {
		p, _, c := setup(t)
		c.gone = true
		p.sweep(t.Context())
		c.gone = false
		notLaid(t, p, c)
	})
}

// queuedRow is a list row of selector's pull request number whose base takes
// a merge queue, in the repository forge id 100.
func queuedRow(selector string, number int) PR {
	pr := githubListed(selector, number)
	pr.RepoForgeID = 100
	pr.Action.DirectMerge, pr.Action.DirectMergeRefusal = "no", forgeapi.CodeQueueRequired
	return pr
}

// A viewed cycle reads the queue places of the rows a queue takes, once per
// repository, and lays them on those rows; an unviewed cycle reads none and
// lays the places held, a failed read keeps them, and a row that left the
// list takes its place with it.
func TestFill_QueuePlacesAreReadWhileViewed(t *testing.T) {
	spec := githubRecord()
	c := newFillConn(&spec, forgeapi.FamilyGitHub)
	c.authored = []PR{queuedRow("bob/app", 1), queuedRow("bob/app", 2), githubListed("bob/app", 3), queuedRow("bob/lib", 4)}
	for _, pr := range c.authored {
		c.reads[readKey(pr.Repo, pr.Number)] = githubRead(pr)
	}
	c.places = map[string]map[int]QueuePlace{
		"bob/app": {1: {State: "queued", Position: 2}, 2: {State: "awaiting_checks", Position: 1}},
		"bob/lib": {},
	}
	p, _, _ := fillPoller(t, c)
	queues := func() map[int]QueuePlace {
		e := entryFor(t, p, spec.ID)
		out := map[int]QueuePlace{}
		for _, n := range []int{1, 2, 3, 4} {
			if row := rowIn(t, &e, n); row.Queue != nil {
				out[n] = *row.Queue
			}
		}
		return out
	}
	want := map[int]QueuePlace{1: {State: "queued", Position: 2}, 2: {State: "awaiting_checks", Position: 1}}

	p.sweep(t.Context())
	if len(c.queued) != 0 || len(queues()) != 0 {
		t.Errorf("an unviewed cycle read queues %q and laid %v, want neither", c.queued, queues())
	}

	p.viewers.watch(viewerTag, "", true)
	p.sweep(t.Context())
	if got := slices.Sorted(slices.Values(c.queued)); !slices.Equal(got, []string{"bob/app", "bob/lib"}) {
		t.Errorf("a viewed cycle read queues of %q, want each queued repository once", c.queued)
	}
	if got := queues(); !maps.Equal(got, want) {
		t.Errorf("a viewed cycle laid places %v, want %v", got, want)
	}

	c.queueErr = errReadFailed
	p.sweep(t.Context())
	if got := queues(); !maps.Equal(got, want) {
		t.Errorf("after a failed queue read the rows hold %v, want the last places %v", got, want)
	}
	p.viewers.watch(viewerTag, "", false)
	p.sweep(t.Context())
	if got := queues(); !maps.Equal(got, want) {
		t.Errorf("an unviewed cycle laid %v, want the held places %v", got, want)
	}

	c.authored = slices.DeleteFunc(c.authored, func(pr PR) bool { return pr.Number == 1 })
	p.sweep(t.Context())
	c.authored = append(c.authored, queuedRow("bob/app", 1))
	p.sweep(t.Context())
	if got := queues(); !maps.Equal(got, map[int]QueuePlace{2: want[2]}) {
		t.Errorf("after #1 left the list and came back unviewed the rows hold %v, want only #2's place", got)
	}
}

// A cycle reads the queues of at most fillBound repositories.
func TestFill_QueueReadsAreBounded(t *testing.T) {
	spec := githubRecord()
	c := newFillConn(&spec, forgeapi.FamilyGitHub)
	c.places = map[string]map[int]QueuePlace{}
	for n := 1; n <= fillBound+2; n++ {
		sel := "bob/app" + strconv.Itoa(n)
		c.authored = append(c.authored, queuedRow(sel, n))
		c.places[sel] = map[int]QueuePlace{}
	}
	p, _, _ := fillPoller(t, c)
	p.viewers.watch(viewerTag, "", true)

	p.sweep(t.Context())

	if len(c.queued) != fillBound {
		t.Errorf("a viewed cycle over %d queued repositories read %d queues, want %d", fillBound+2, len(c.queued), fillBound)
	}
}
