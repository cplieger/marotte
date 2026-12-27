package trigger

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/marotte/internal/launchrule"
)

// pollStart is the first poll's start in every test; later polls advance from it.
var pollStart = time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)

const (
	testConn     = "github:github.com"
	testRepo     = "cplieger/animap"
	testWorkflow = ".github/workflows/weekly.yaml"
	testLabel    = "report:fast"
)

// harness polls a real launch-rule store in a temporary config dir through a fake source.
type harness struct {
	t     *testing.T
	store *launchrule.Store
	c     *Confirmer
	src   *fakeSource
	marks *launchMarks
	// leases is what each reopen's boot load reads; nil reads none.
	leases Leases
	budget *Budget
	// p is the poller every poll runs through until a reopen, as the runner keeps one for its life.
	p   *poller
	now time.Time
	dir string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, dir: t.TempDir(), src: &fakeSource{}, now: pollStart, budget: NewBudget()}
	h.reopen()
	return h
}

// reopen loads the store again from disk, as a restart does.
func (h *harness) reopen() {
	h.t.Helper()
	st, w, err := launchrule.NewStore(h.dir)
	if err != nil {
		h.t.Fatalf("Setup: NewStore: %v", err)
	}
	h.store, h.c = st, NewConfirmer(st, w, h.leases)
	h.marks, h.p = h.c.marks, nil
}

func (h *harness) create(ev *launchrule.EventSpec) launchrule.Rule {
	h.t.Helper()
	r, err := h.store.Create(h.t.Context(), &launchrule.Rule{
		Source: "bundled://weekly", Name: "weekly", Enabled: true, When: launchrule.When{Event: ev},
	})
	if err != nil {
		h.t.Fatalf("Setup: Create: %v", err)
	}
	return r
}

// poll runs one poll of every feed at h.now, then moves h.now on by five minutes.
func (h *harness) poll() {
	h.t.Helper()
	if h.p == nil {
		h.p = &poller{src: h.src, c: h.c, now: func() time.Time { return h.now }}
	}
	h.p.budget = h.budget
	for _, fr := range groupFeeds(h.store.List()) {
		h.p.poll(h.t.Context(), fr)
	}
	h.now = h.now.Add(5 * time.Minute)
}

func (h *harness) state(ruleID string) eventState {
	h.t.Helper()
	st, err := h.store.State(ruleID)
	if err != nil {
		h.t.Fatalf("State(%s): %v", ruleID, err)
	}
	es, err := decodeState(&st)
	if err != nil {
		h.t.Fatalf("decodeState(%s): %v", ruleID, err)
	}
	return es
}

// seed makes es the rule's state, written through the Confirmer as a poll's change is.
func (h *harness) seed(ruleID string, es *eventState) {
	h.t.Helper()
	h.c.update(ruleID, anyGeneration, func(cur *eventState) bool {
		*cur = *es
		return true
	})
}

func (h *harness) queued(ruleID string) []queueEntry {
	h.t.Helper()
	return h.state(ruleID).queue
}

func (h *harness) cursorOf(ruleID string) *repoCursor {
	h.t.Helper()
	return h.state(ruleID).cursor[Feed{Selector: testRepo}.repoID()]
}

// The pages below are each one complete call of their list, served in order across polls.

func (h *harness) issuePage(items ...forgeapi.Issue) {
	h.src.issues = append(h.src.issues, forgeapi.Page[forgeapi.Issue]{Items: items})
}

func (h *harness) prPage(items ...forgeapi.PullRequest) {
	h.src.prs = append(h.src.prs, forgeapi.Page[forgeapi.PullRequest]{Items: items})
}

func (h *harness) runPage(items ...forgeapi.Run) {
	h.src.runs = append(h.src.runs, forgeapi.Page[forgeapi.Run]{Items: items})
}

func issue(number int, author string, labels ...string) forgeapi.Issue {
	ls := make([]forgeapi.Label, 0, len(labels))
	for _, l := range labels {
		ls = append(ls, forgeapi.Label{Name: l})
	}
	return forgeapi.Issue{Ref: forgeapi.IssueRef{Number: number}, Author: author, Labels: ls}
}

func pull(number int, author, target string, labels ...string) forgeapi.PullRequest {
	ls := make([]forgeapi.Label, 0, len(labels))
	for _, l := range labels {
		ls = append(ls, forgeapi.Label{Name: l})
	}
	return forgeapi.PullRequest{Ref: forgeapi.PRRef{Number: number}, Author: author, TargetBranch: target, Labels: ls}
}

const testSHA = "acb5820ced9479c074f688cc328bf03f341a511d"

// run is a run of the test workflow on main, started by a push: in progress for CheckPending, else completed with
// result as its conclusion.
func run(id int64, result forgeapi.CheckState, created time.Time) forgeapi.Run {
	r := forgeapi.Run{
		Ref: forgeapi.RunRef{ID: id, Number: 7}, WorkflowPath: testWorkflow, Branch: "main", HeadSHA: testSHA,
		CreatedAt: created, State: forgeapi.RunCompleted, Conclusion: result, Trigger: forgeapi.TriggerPush,
	}
	if result == forgeapi.CheckPending {
		r.State, r.Conclusion = forgeapi.RunInProgress, forgeapi.CheckUnknown
	}
	return r
}

func labeledSpec() *launchrule.EventSpec {
	return &launchrule.EventSpec{
		Connection: testConn, Repo: testRepo, Kind: launchrule.KindIssueLabeled,
		Filter: launchrule.Filter{Label: testLabel},
	}
}

func openedSpec(authors ...string) *launchrule.EventSpec {
	return &launchrule.EventSpec{
		Connection: testConn, Repo: testRepo, Kind: launchrule.KindIssueOpened,
		Filter: launchrule.Filter{Authors: authors},
	}
}

func runSpec(results ...string) *launchrule.EventSpec {
	return &launchrule.EventSpec{
		Connection: testConn, Repo: testRepo, Kind: launchrule.KindRunConcluded,
		Filter: launchrule.Filter{Workflow: testWorkflow, Branch: "main", Result: results},
	}
}

func inputOf(q []queueEntry, name string) []string {
	out := make([]string, 0, len(q))
	for i := range q {
		out = append(out, q[i].Inputs[name])
	}
	return out
}

func eq[T comparable](got, want []T) bool { return slices.Equal(got, want) }

// partialIssues is a call that stopped short for the budget, which ends the walk partial.
func partialIssues(items ...forgeapi.Issue) forgeapi.Page[forgeapi.Issue] {
	return forgeapi.Page[forgeapi.Issue]{Items: items, Partial: &forgeapi.Partial{Reason: forgeapi.PartialBudget}}
}

var errFake = errors.New("the forge answered 502")
