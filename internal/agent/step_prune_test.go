package agent

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/testsupport"
)

// The step-log prune's tests share process-wide gauges, counters and the slog default, so none runs in parallel.

const stepBucket = "steps"

const (
	costSeries       = `marotte_retention_removed_total{kind="step_session",reason="cost"}`
	failureSeries    = "marotte_retention_removal_failures_total"
	indexWriteSeries = "marotte_engine_index_write_seconds"
	signalSeries     = "marotte_retention_index_signal_missing"
)

// pruneRig drives the step-log prune on a disk rig with a fake clock, a fake engine and kiro-cli's log in a temp dir.
type pruneRig struct {
	*diskRig
	now, since time.Time
	logDir     string
	ready      bool
}

func newPruneRig(t *testing.T) *pruneRig {
	t.Helper()
	p := &pruneRig{diskRig: newDiskRig(t), logDir: t.TempDir(), ready: true}
	p.now = time.Now()
	p.since = p.now.Add(-2 * time.Hour)
	p.h.prune.now = func() time.Time { return p.now }
	p.h.prune.engine = func() (string, time.Time, bool) { return p.logDir, p.since, p.ready }
	return p
}

// samples appends n index-write lines for bucket, costing ms each, stamped one second apart and ending at end.
func (p *pruneRig) samples(t *testing.T, bucket string, n, ms int, end time.Time) {
	t.Helper()
	var b strings.Builder
	for i := range n {
		at := end.Add(-time.Duration(n-1-i) * time.Second)
		fmt.Fprintf(&b, `{"timestamp":%q,"level":"info","message":"fs.sessionIndexRmw.ok {\"system\":\"fs\",\"bucket\":\"%s\",\"durationMs\":%d}"}`+"\n",
			at.UTC().Format("2006-01-02T15:04:05.000Z"), bucket, ms)
	}
	f, err := os.OpenFile(filepath.Join(p.logDir, "kiro.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("Setup: open kiro.log: %v", err)
	}
	defer f.Close()
	if _, err := f.WriteString(b.String()); err != nil {
		t.Fatalf("Setup: append kiro.log: %v", err)
	}
}

func (p *pruneRig) evaluate(t *testing.T) {
	t.Helper()
	p.h.PruneStepLogs(t.Context(), true)
}

// advance moves the fake clock by d.
func (p *pruneRig) advance(d time.Duration) { p.now = p.now.Add(d) }

// countedStore is the rig's store with FinishedRunSteps answering runs, which trims remove from.
type countedStore struct {
	runDiskStore
	runs []kirosession.RunSteps
	mu   sync.Mutex
}

func (s *countedStore) FinishedRunSteps() (kirosession.StepInventory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return kirosession.StepInventory{Runs: slices.Clone(s.runs)}, nil
}

func (s *countedStore) left() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, r := range s.runs {
		n += r.InBucket[stepBucket]
	}
	return n
}

// fakeTrims makes p's trims remove the run from store and answer its steps, unless answer names an error for it.
type fakeTrims struct {
	answer  map[string]error
	store   *countedStore
	trimmed []string
	cutoffs []kirosession.R
	mu      sync.Mutex
}

func (f *fakeTrims) trim(_ context.Context, id string, cutoff kirosession.R, _ string, _ map[string]struct{}) (kirosession.RunRemoval, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cutoffs = append(f.cutoffs, cutoff)
	if err := f.answer[id]; err != nil {
		return kirosession.RunRemoval{}, err
	}
	f.trimmed = append(f.trimmed, id)
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	for i, r := range f.store.runs {
		if r.State.WorkflowID == id {
			f.store.runs = slices.Delete(f.store.runs, i, i+1)
			return kirosession.RunRemoval{State: r.State, Steps: r.InBucket[stepBucket]}, nil
		}
	}
	return kirosession.RunRemoval{}, kirosession.ErrRunAbsent
}

func (f *fakeTrims) ids() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.trimmed)
}

// finishedRuns is n finished runs of steps step sessions each in the step bucket, ended a minute apart from from.
func finishedRuns(prefix string, n, steps int, from time.Time) []kirosession.RunSteps {
	out := make([]kirosession.RunSteps, n)
	for i := range out {
		out[i] = kirosession.RunSteps{
			State:    kirosession.RunState{WorkflowID: fmt.Sprintf("wf_%s%04d", prefix, i), Status: "completed", EndedAt: rOf(from.Add(time.Duration(i) * time.Minute))},
			InBucket: map[string]int{stepBucket: steps},
		}
	}
	return out
}

// faked installs runs as the finished step folders and a fake trimmer over them.
func (p *pruneRig) faked(runs ...[]kirosession.RunSteps) (*countedStore, *fakeTrims) {
	st := &countedStore{runDiskStore: p.h.runs.store, runs: slices.Concat(runs...)}
	p.h.runs.store = st
	ft := &fakeTrims{store: st, answer: map[string]error{}}
	p.h.prune.trim = ft.trim
	return st, ft
}

// padded makes FinishedRunSteps also answer a recent finished run of n step sessions, which no trim reaches, so a
// handful of real runs on disk clears the floor.
func (p *pruneRig) padded(n int) {
	pad := kirosession.RunSteps{
		State:    kirosession.RunState{WorkflowID: "wf_pad", Status: "completed", EndedAt: rOf(p.now.Add(-time.Hour))},
		InBucket: map[string]int{stepBucket: n},
	}
	p.h.runs.store = &paddedStore{runDiskStore: p.h.runs.store, pad: pad}
}

type paddedStore struct {
	runDiskStore
	pad kirosession.RunSteps
}

func (s *paddedStore) FinishedRunSteps() (kirosession.StepInventory, error) {
	inv, err := s.runDiskStore.FinishedRunSteps()
	inv.Runs = append(inv.Runs, s.pad)
	return inv, err
}

var tenDaysAgo = func() time.Time { return time.Now().Add(-10 * 24 * time.Hour) }

func TestPruneStepLogs_PrunesWhenTheMedianIsOverTheTarget(t *testing.T) {
	cases := []struct {
		name  string
		ms    int
		trims bool
	}{
		{name: "median 600 ms", ms: 600, trims: true},
		{name: "median at the target", ms: 500, trims: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newPruneRig(t)
			p.since = p.now.Add(-16 * time.Minute)
			_, ft := p.faked(finishedRuns("a", 200, 100, tenDaysAgo()))
			p.samples(t, stepBucket, 20, tc.ms, p.now)

			p.evaluate(t)

			if got := len(ft.ids()) > 0; got != tc.trims {
				t.Errorf("trimmed %d runs, want a batch %v", len(ft.ids()), tc.trims)
			}
			if got := testsupport.MetricValue(t, indexWriteSeries); got != float64(tc.ms)/1000 {
				t.Errorf("%s = %v, want the window's median %v", indexWriteSeries, got, float64(tc.ms)/1000)
			}
		})
	}
}

func TestPruneStepLogs_NeedsTwentySamples(t *testing.T) {
	p := newPruneRig(t)
	_, ft := p.faked(finishedRuns("a", 200, 100, tenDaysAgo()))
	p.samples(t, stepBucket, 19, 1000, p.now)

	p.evaluate(t)

	if n := len(ft.ids()); n != 0 {
		t.Errorf("trimmed %d runs on 19 samples, want no judgement", n)
	}
}

func TestPruneStepLogs_WaitsForTheEngineWarmup(t *testing.T) {
	cases := []struct {
		name  string
		since time.Duration
		ready bool
		// stamped is how long before now the samples end.
		stamped time.Duration
	}{
		{name: "ready 14 minutes", since: 14 * time.Minute, ready: true},
		{name: "not ready", since: time.Hour, ready: false},
		{name: "ready 20 minutes, samples from its first 15", since: 20 * time.Minute, ready: true, stamped: 6 * time.Minute},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newPruneRig(t)
			p.since, p.ready = p.now.Add(-tc.since), tc.ready
			_, ft := p.faked(finishedRuns("a", 200, 100, tenDaysAgo()))
			p.samples(t, stepBucket, 25, 1000, p.now.Add(-tc.stamped))

			p.evaluate(t)

			if n := len(ft.ids()); n != 0 {
				t.Errorf("trimmed %d runs, want no judgement during the warm-up", n)
			}
		})
	}
}

// A log 20 minutes behind is judged on its own stamps, once; samples older than the newest's window are not counted.
func TestPruneStepLogs_JudgesSamplesByTheirOwnTimestamps(t *testing.T) {
	p := newPruneRig(t)
	_, ft := p.faked(finishedRuns("a", 200, 100, tenDaysAgo()))
	newest := p.now.Add(-20 * time.Minute)
	// Cheap samples 40 minutes before the newest: counted, they would pull the median under the target.
	p.samples(t, stepBucket, 40, 100, newest.Add(-40*time.Minute))
	var b strings.Builder
	for i := range 25 {
		at := newest.Add(-time.Duration(24-i) * 36 * time.Second)
		fmt.Fprintf(&b, "%s\n", indexLine(at, 1000))
	}
	appendKiroLog(t, p.logDir, b.String())

	p.evaluate(t)
	first := len(ft.ids())
	p.advance(pruneCooldown + pruneEvery)
	p.evaluate(t)

	if first == 0 {
		t.Fatal("a late batch stamped 20 minutes ago was not judged, want one judgement on its own stamps")
	}
	if got := len(ft.ids()); got != first {
		t.Errorf("trims after re-reading the same log = %d, want still %d: consumed samples are never judged twice", got, first)
	}
}

func indexLine(at time.Time, ms int) string {
	return fmt.Sprintf(`{"timestamp":%q,"level":"info","message":"fs.sessionIndexRmw.ok {\"system\":\"fs\",\"bucket\":\"%s\",\"durationMs\":%d}"}`,
		at.UTC().Format("2006-01-02T15:04:05.000Z"), stepBucket, ms)
}

func appendKiroLog(t *testing.T, dir, text string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(dir, "kiro.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("Setup: open kiro.log: %v", err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatalf("Setup: append kiro.log: %v", err)
	}
}

func TestPruneStepLogs_LogsTheLagOnlyOnReadsWithNewSamples(t *testing.T) {
	rec := capture.Default(t)
	p := newPruneRig(t)
	p.faked()
	const lagMsg = "step-log prune: the engine's log is behind"

	p.samples(t, stepBucket, 3, 100, p.now.Add(-20*time.Minute))
	p.evaluate(t)
	p.advance(pruneEvery)
	p.samples(t, stepBucket, 3, 100, p.now.Add(-20*time.Minute))
	p.evaluate(t)
	if n := rec.Count(lagMsg); n != 1 {
		t.Errorf("lag INFO logged %d times over one late episode, want once", n)
	}
	for range 12 {
		p.advance(pruneEvery)
		p.evaluate(t)
	}
	if n := rec.Count(lagMsg); n != 1 {
		t.Errorf("lag INFO logged %d times after an idle hour, want still once: an idle engine is not behind", n)
	}
	p.samples(t, stepBucket, 3, 100, p.now)
	p.evaluate(t)
	p.samples(t, stepBucket, 3, 100, p.now.Add(-20*time.Minute))
	p.evaluate(t)
	if n := rec.Count(lagMsg); n != 2 {
		t.Errorf("lag INFO logged %d times, want a second one after the log caught up and fell behind again", n)
	}
}

func TestPruneStepLogs_BudgetIsAQuarterOfTheFinishedSteps(t *testing.T) {
	rec := capture.Default(t)
	costBefore := testsupport.MetricValue(t, costSeries)
	p := newPruneRig(t)
	st, ft := p.faked(finishedRuns("a", 200, 100, tenDaysAgo()))
	p.samples(t, stepBucket, 25, 1000, p.now)

	p.evaluate(t)

	if got := 20000 - st.left(); got != 5000 {
		t.Errorf("one batch removed %d step sessions of 20,000, want a quarter, 5,000", got)
	}
	if want := []string{"wf_a0000", "wf_a0049"}; len(ft.ids()) != 50 || ft.ids()[0] != want[0] || ft.ids()[49] != want[1] {
		t.Errorf("trimmed %v, want the 50 oldest runs, oldest first", ft.ids())
	}
	if got := testsupport.MetricValue(t, costSeries) - costBefore; got != 5000 {
		t.Errorf("%s moved by %v, want 5000", costSeries, got)
	}
	if got := testsupport.MetricValue(t, "marotte_retention_last_prune_step_sessions"); got != 5000 {
		t.Errorf("last prune step sessions = %v, want 5000", got)
	}
	if got := testsupport.MetricValue(t, "marotte_retention_last_prune_timestamp_seconds"); got != float64(p.now.Unix()) {
		t.Errorf("last prune timestamp = %v, want the judgement's time %d", got, p.now.Unix())
	}
	if !rec.HasAttr("step-log prune: removed the step logs of the oldest finished runs", "step_sessions_removed", "5000") {
		t.Errorf("no INFO naming the batch; messages: %v", rec.Messages())
	}
}

func TestPruneStepLogs_NeverGoesBelowTheFloor(t *testing.T) {
	old := tenDaysAgo()
	cases := []struct {
		name    string
		runs    [][]kirosession.RunSteps
		trimmed []string
		left    int
	}{
		{name: "2,000 finished", runs: [][]kirosession.RunSteps{finishedRuns("a", 20, 100, old)}, left: 2000},
		{name: "5,044 in 194-step runs", runs: [][]kirosession.RunSteps{finishedRuns("a", 26, 194, old)}, left: 5044},
		{
			name: "the oldest run would cross the floor, the next does not",
			runs: [][]kirosession.RunSteps{
				finishedRuns("a", 1, 194, old), finishedRuns("b", 1, 50, old.Add(time.Hour)),
				finishedRuns("c", 1, 4856, old.Add(2*time.Hour)),
			},
			trimmed: []string{"wf_b0000"}, left: 5050,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := capture.Default(t)
			p := newPruneRig(t)
			st, ft := p.faked(tc.runs...)
			p.samples(t, stepBucket, 25, 1000, p.now)

			p.evaluate(t)

			if !slices.Equal(ft.ids(), tc.trimmed) {
				t.Errorf("trimmed %v, want %v", ft.ids(), tc.trimmed)
			}
			if st.left() != tc.left {
				t.Errorf("%d finished step sessions left, want %d", st.left(), tc.left)
			}
			if tc.trimmed == nil && !rec.HasAttr("nothing can be pruned", "why", "floor") {
				t.Errorf("no INFO naming the floor; messages: %v", rec.Messages())
			}
		})
	}
}

func TestPruneStepLogs_NeverPrunesARunThatEndedInTheLastDay(t *testing.T) {
	rec := capture.Default(t)
	p := newPruneRig(t)
	_, ft := p.faked(finishedRuns("a", 200, 100, p.now.Add(-23*time.Hour)))
	p.samples(t, stepBucket, 25, 1000, p.now)

	p.evaluate(t)

	if n := len(ft.ids()); n != 0 {
		t.Errorf("trimmed %d runs that ended within a day, want none", n)
	}
	if !rec.HasAttr("nothing can be pruned", "why", "recent") {
		t.Errorf("no INFO naming the recent window; messages: %v", rec.Messages())
	}
}

func TestPruneStepLogs_CoolsDownThirtyMinutes(t *testing.T) {
	rec := capture.Default(t)
	p := newPruneRig(t)
	_, ft := p.faked(finishedRuns("a", 400, 100, tenDaysAgo()))
	p.samples(t, stepBucket, 25, 1000, p.now)
	p.evaluate(t)
	batch := len(ft.ids())
	if batch == 0 {
		t.Fatal("Setup: the first judgement trimmed nothing")
	}

	for range 5 {
		p.advance(pruneEvery)
		p.samples(t, stepBucket, 25, 1000, p.now)
		p.evaluate(t)
	}
	if got := len(ft.ids()); got != batch {
		t.Errorf("trims within the cooldown = %d, want still %d", got, batch)
	}

	p.advance(pruneEvery)
	p.samples(t, stepBucket, 5, 1000, p.now)
	p.evaluate(t)
	second := len(ft.ids())
	if second == batch {
		t.Fatal("no judgement after the cooldown on the samples stamped since the last one")
	}

	// After the next cooldown, late lines stamped just before that judgement's newest sample are not judged again.
	p.advance(pruneCooldown)
	p.samples(t, stepBucket, 25, 1000, p.now.Add(-pruneCooldown-time.Second))
	p.evaluate(t)
	if got := len(ft.ids()); got != second {
		t.Errorf("trims = %d after late samples from before the last judgement, want still %d", got, second)
	}

	// A judgement that removes nothing cools down too.
	q := newPruneRig(t)
	q.faked(finishedRuns("a", 20, 100, tenDaysAgo()))
	q.samples(t, stepBucket, 25, 1000, q.now)
	q.evaluate(t)
	q.advance(pruneEvery)
	q.samples(t, stepBucket, 25, 1000, q.now)
	q.evaluate(t)
	if n := rec.Count("nothing can be pruned"); n != 1 {
		t.Errorf("a removing-nothing judgement logged %d times within its cooldown, want once", n)
	}
}

// A cost proportional to the finished step sessions keeps pruning a quarter every cooldown until it is under the
// target, then stops.
func TestPruneStepLogs_KeepsPruningWhileTheCostStaysHigh(t *testing.T) {
	rec := capture.Default(t)
	p := newPruneRig(t)
	st, _ := p.faked(finishedRuns("a", 180, 100, tenDaysAgo()))
	cost := func() int { return st.left() * 800 / 18000 }
	var batches []time.Duration
	start := p.now
	for range 36 {
		left := st.left()
		p.samples(t, stepBucket, 30, cost(), p.now)
		p.evaluate(t)
		if st.left() != left {
			batches = append(batches, p.now.Sub(start))
		}
		p.advance(pruneEvery)
	}

	// 18,000 at 0.8 s loses 4,500; 13,500 at 0.6 s loses 33 runs of 100 (34 would pass the 3,375 budget); 10,200
	// is at 0.453 s, under the target.
	if want := []time.Duration{0, pruneCooldown}; !slices.Equal(batches, want) {
		t.Errorf("batches at %v, want %v", batches, want)
	}
	if st.left() != 10200 {
		t.Errorf("%d finished step sessions left, want 10,200", st.left())
	}
	if !rec.HasAttr("step-log prune: index write cost after the last prune", "cost_after_ms", "453") {
		t.Errorf("no INFO with the cost after the last batch; messages: %v", rec.Messages())
	}
}

// Through kiro-cli's own line: durationMs 400 removes nothing, 1000 removes the quarter budget.
func TestPruneStepLogs_StopsWhenTheCostIsUnderTheTarget(t *testing.T) {
	for _, tc := range []struct {
		ms, removed int
	}{{ms: 400, removed: 0}, {ms: 1000, removed: 5000}} {
		t.Run(fmt.Sprint(tc.ms), func(t *testing.T) {
			p := newPruneRig(t)
			st, _ := p.faked(finishedRuns("a", 200, 100, tenDaysAgo()))
			p.samples(t, stepBucket, 25, tc.ms, p.now)

			p.evaluate(t)

			if got := 20000 - st.left(); got != tc.removed {
				t.Errorf("removed %d step sessions at %d ms, want %d", got, tc.ms, tc.removed)
			}
		})
	}
}

func TestPruneStepLogs_IgnoresChatBuckets(t *testing.T) {
	rec := capture.Default(t)
	p := newPruneRig(t)
	_, ft := p.faked(finishedRuns("a", 200, 100, tenDaysAgo()))
	p.samples(t, "chats", 25, 1000, p.now)

	p.evaluate(t)

	if n := len(ft.ids()); n != 0 {
		t.Errorf("a slow chat bucket trimmed %d runs, want none", n)
	}
	for _, m := range rec.Messages() {
		if strings.HasPrefix(m, "step-log prune:") {
			t.Errorf("a chat bucket logged %q, want nothing", m)
		}
	}
}

func TestPruneStepLogs_SwitchOffPrunesNothing(t *testing.T) {
	p := newPruneRig(t)
	_, ft := p.faked(finishedRuns("a", 200, 100, tenDaysAgo()))
	p.samples(t, stepBucket, 25, 1000, p.now)

	p.h.PruneStepLogs(t.Context(), false)

	if n := len(ft.ids()); n != 0 {
		t.Errorf("trimmed %d runs with the switch off, want none", n)
	}
}

func TestPruneStepLogs_TrimSkipsAbsentAndRemovedRuns(t *testing.T) {
	rec := capture.Default(t)
	failures := testsupport.MetricValue(t, failureSeries)
	p := newPruneRig(t)
	_, ft := p.faked(finishedRuns("a", 200, 100, tenDaysAgo()))
	ft.answer["wf_a0000"] = kirosession.ErrRunAbsent
	ft.answer["wf_a0001"] = kirosession.ErrRunRemoved
	p.samples(t, stepBucket, 25, 1000, p.now)

	p.evaluate(t)

	if got := testsupport.MetricValue(t, failureSeries) - failures; got != 0 {
		t.Errorf("%s moved by %v, want 0: a run a delete removed meanwhile is no failure", failureSeries, got)
	}
	if n := rec.CountLevel(slog.LevelWarn, "step-log prune"); n != 0 {
		t.Errorf("%d WARN lines, want none; messages: %v", n, rec.Messages())
	}
	if ids := ft.ids(); len(ids) != 50 || ids[0] != "wf_a0002" {
		t.Errorf("trimmed %v, want the walk to go on past the two gone runs", ids)
	}
}

func TestPruneStepLogs_CountsAFailedTrim(t *testing.T) {
	rec := capture.Default(t)
	failures := testsupport.MetricValue(t, failureSeries)
	p := newPruneRig(t)
	_, ft := p.faked(finishedRuns("a", 200, 100, tenDaysAgo()))
	ft.answer["wf_a0000"] = os.ErrPermission
	p.samples(t, stepBucket, 25, 1000, p.now)

	p.evaluate(t)

	if got := testsupport.MetricValue(t, failureSeries) - failures; got != 1 {
		t.Errorf("%s moved by %v, want 1", failureSeries, got)
	}
	if n := rec.CountLevel(slog.LevelWarn, "step-log prune: removing a run's step logs failed"); n != 1 {
		t.Errorf("%d WARN lines for the failed trim, want 1", n)
	}
	if ids := ft.ids(); len(ids) == 0 || ids[0] != "wf_a0001" {
		t.Errorf("trimmed %v, want the walk to go on past the failure", ids)
	}
}

// Days kept does not bound the prune: runs well inside 14 days lose their step folders and keep their run state.
func TestPruneStepLogs_TrimsInsideDaysKept(t *testing.T) {
	p := newPruneRig(t)
	p.write(t, diskRun{id: "wf_2d", status: "completed", parent: "sess_host", ended: daysAgo(2), steps: []string{"sess_a1", "sess_a2"}})
	p.write(t, diskRun{id: "wf_10d", status: "completed", parent: "sess_host", ended: daysAgo(10), steps: []string{"sess_b1"}})
	p.padded(20000)
	p.samples(t, stepBucket, 25, 1000, p.now)

	p.evaluate(t)
	p.h.PurgeFinishedRuns(t.Context(), fourteenDays)

	for _, id := range []string{"sess_a1", "sess_a2", "sess_b1"} {
		if p.stepExists(t, id) {
			t.Errorf("%s survived the prune, want it removed though its run is inside Days kept", id)
		}
	}
	for _, id := range []string{"wf_2d", "wf_10d"} {
		if p.runRemoved(t, id) {
			t.Errorf("%s's run dir was removed, want it kept for History", id)
		}
	}
}

// A completed run whose cleanup file reads settled but older than its state is trimmed, as the age pass removes it.
func TestPruneStepLogs_TrimPrunesAnUnsettledLookingRun(t *testing.T) {
	p := newPruneRig(t)
	p.write(t, diskRun{
		id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(8), steps: []string{"sess_s1"},
		cleanup: "settled", cleanupAfter: -time.Hour,
	})
	p.padded(20000)
	p.samples(t, stepBucket, 25, 1000, p.now)

	p.evaluate(t)

	if p.stepExists(t, "sess_s1") || p.runRemoved(t, "wf_1") {
		t.Errorf("step kept %v, run removed %v; want the step trimmed and the run kept", p.stepExists(t, "sess_s1"), p.runRemoved(t, "wf_1"))
	}
}

func TestPruneStepLogs_PrunesFailedAndAbortedRuns(t *testing.T) {
	p := newPruneRig(t)
	p.write(t, diskRun{id: "wf_f", status: "failed", parent: "sess_host", ended: daysAgo(3), steps: []string{"sess_f1"}})
	p.write(t, diskRun{id: "wf_a", status: "aborted", stopInitiator: "user", parent: "sess_host", ended: daysAgo(3), steps: []string{"sess_a1"}})
	p.padded(20000)
	p.samples(t, stepBucket, 25, 1000, p.now)

	p.evaluate(t)

	if p.stepExists(t, "sess_f1") || p.stepExists(t, "sess_a1") {
		t.Errorf("failed step kept %v, aborted step kept %v; want both trimmed", p.stepExists(t, "sess_f1"), p.stepExists(t, "sess_a1"))
	}
}

// What the age pass keeps, the prune keeps: a tab, a pinned tab, a lease row, a running or paused run. Younger
// prunable runs are trimmed instead.
func TestPruneStepLogs_KeepsWhatTheAgePassKeeps(t *testing.T) {
	p := newPruneRig(t)
	kept := map[string]string{"wf_tab": "sess_t1", "wf_pin": "sess_p1", "wf_lease": "sess_l1", "wf_run": "sess_r1", "wf_pause": "sess_q1"}
	for id, step := range kept {
		status := map[string]string{"wf_run": "running", "wf_pause": "paused"}[id]
		if status == "" {
			status = "completed"
		}
		p.write(t, diskRun{id: id, status: status, parent: "sess_host", ended: daysAgo(30), steps: []string{step}})
	}
	p.write(t, diskRun{id: "wf_young", status: "completed", parent: "sess_host", ended: daysAgo(3), steps: []string{"sess_y1"}})
	for _, id := range []string{"wf_tab", "wf_pin"} {
		p.inspectable(id, "sess_host")
		opened, err := p.h.Membership().OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindRun, Ref: id}, "op-"+id)
		if err != nil {
			t.Fatalf("Setup: OpenTab(%s): %v", id, err)
		}
		if id == "wf_pin" {
			if _, err := p.tabs.SetPinned(t.Context(), opened.Subject.ID, true); err != nil {
				t.Fatalf("Setup: SetPinned: %v", err)
			}
		}
	}
	l := runlease.Lease{WorkflowID: "wf_lease", Origin: runlease.OriginManual}
	if err := p.h.runs.leaseStore().Put(t.Context(), &l); err != nil {
		t.Fatalf("Setup: lease: %v", err)
	}
	p.padded(20000)
	p.samples(t, stepBucket, 25, 1000, p.now)

	p.evaluate(t)

	for id, step := range kept {
		if !p.stepExists(t, step) {
			t.Errorf("%s's step folder was trimmed, want it kept", id)
		}
	}
	if p.stepExists(t, "sess_y1") {
		t.Error("the younger prunable run was not trimmed")
	}
}

func TestPruneStepLogs_SignalMissingGauge(t *testing.T) {
	p := newPruneRig(t)
	p.faked()
	mkdirAll(t, filepath.Join(p.sessions, stepBucket, "sess_x1"))
	p.evaluate(t)
	mkdirAll(t, filepath.Join(p.sessions, stepBucket, "sess_x2"))
	p.advance(pruneEvery)
	p.evaluate(t)
	if got := testsupport.MetricValue(t, signalSeries); got != 1 {
		t.Errorf("%s = %v with new folders and no sample in 15 minutes, want 1", signalSeries, got)
	}

	mkdirAll(t, filepath.Join(p.sessions, stepBucket, "sess_x3"))
	p.samples(t, stepBucket, 1, 100, p.now)
	p.advance(pruneEvery)
	p.evaluate(t)
	if got := testsupport.MetricValue(t, signalSeries); got != 0 {
		t.Errorf("%s = %v with a sample stamped 5 minutes ago, want 0", signalSeries, got)
	}

	p.h.PruneStepLogs(t.Context(), false)
	if got := testsupport.MetricValue(t, signalSeries); got != 0 {
		t.Errorf("%s = %v with the switch off, want 0", signalSeries, got)
	}
}

// A run tab that closes is trimmed at the next judgement, as the age pass removes it.
func TestPruneStepLogs_TrimsARunOnceItsTabCloses(t *testing.T) {
	p := newPruneRig(t)
	p.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(3), steps: []string{"sess_s1"}})
	p.inspectable("wf_1", "sess_host")
	opened, err := p.h.Membership().OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "wf_1"}, "op-open")
	if err != nil {
		t.Fatalf("Setup: OpenTab: %v", err)
	}
	p.padded(20000)
	p.samples(t, stepBucket, 25, 1000, p.now)
	p.evaluate(t)
	if !p.stepExists(t, "sess_s1") {
		t.Fatal("a run a tab shows was trimmed")
	}
	if code := postCloseTabOp(t, p.h, opened.Subject, "op-close"); code != http.StatusOK {
		t.Fatalf("Setup: close_tab = %d", code)
	}
	p.advance(pruneCooldown)
	p.lapseClaim(t, "wf_1")
	p.samples(t, stepBucket, 25, 1000, p.now)
	p.evaluate(t)

	if p.stepExists(t, "sess_s1") {
		t.Error("after its tab closed the run's step folder was kept, want it trimmed")
	}
}
