package agent

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/testsupport"
)

// A trim that moved folders and then stopped counts them: the batch never takes more than its budget.
func TestPruneStepLogs_CountsWhatAStoppedTrimMoved(t *testing.T) {
	rec := capture.Default(t)
	costBefore := testsupport.MetricValue(t, costSeries)
	p := newPruneRig(t)
	st, ft := p.faked(finishedRuns("a", 200, 100, tenDaysAgo()))
	ft.answer["wf_a0000"], ft.moved["wf_a0000"] = kirosession.ErrRunOwned, 60
	p.samples(t, stepBucket, 25, 1000, p.now)

	p.evaluate(t)

	// 60 of the first run, then 49 runs of 100: a 50th would pass the 5,000 budget.
	if got := 60 + 20000 - st.left(); got != 4960 {
		t.Errorf("the batch removed %d step sessions, want 4,960 within its 5,000 budget", got)
	}
	if got := testsupport.MetricValue(t, costSeries) - costBefore; got != 4960 {
		t.Errorf("%s moved by %v, want 4960", costSeries, got)
	}
	if !rec.HasAttr("step-log prune: removed the step logs of the oldest finished runs", "step_sessions_removed", "4960") {
		t.Errorf("no INFO naming 4,960 removed; messages: %v", rec.Messages())
	}
}

// Each trim gets the budget the batch has left and the bucket's floor guard.
func TestPruneStepLogs_PassesTheBudgetLeftAndTheFloorGuard(t *testing.T) {
	p := newPruneRig(t)
	_, ft := p.faked(finishedRuns("a", 200, 100, tenDaysAgo()))
	p.samples(t, stepBucket, 25, 1000, p.now)

	p.evaluate(t)

	if len(ft.limits) != 50 {
		t.Fatalf("%d trims, want 50", len(ft.limits))
	}
	for i, lim := range ft.limits {
		if want := 5000 - 100*i; lim.budget != want {
			t.Errorf("trim %d got budget %d, want %d", i, lim.budget, want)
		}
		if lim.bucket != stepBucket {
			t.Errorf("trim %d got bucket %q, want %q", i, lim.bucket, stepBucket)
		}
	}
	g := ft.limits[0].floor
	if g == nil || g.Finished != 20000 || g.Floor != pruneFloor {
		t.Errorf("first trim's floor guard = %+v, want 20,000 finished and floor %d", g, pruneFloor)
	}
	if g != ft.limits[49].floor {
		t.Error("the trims got different guards, want one guard for the walk")
	}
}

// A trim that refuses for the budget, the floor or a changing bucket ends the walk.
func TestPruneStepLogs_ARefusalForTheBoundsEndsTheWalk(t *testing.T) {
	for _, err := range []error{kirosession.ErrOverBudget, kirosession.ErrBelowFloor, kirosession.ErrMembershipChanging} {
		t.Run(strings.TrimPrefix(err.Error(), "kirosession: "), func(t *testing.T) {
			rec := capture.Default(t)
			p := newPruneRig(t)
			_, ft := p.faked(finishedRuns("a", 200, 100, tenDaysAgo()))
			ft.answer["wf_a0002"] = err
			p.samples(t, stepBucket, 25, 1000, p.now)

			p.evaluate(t)

			if got := fmt.Sprint(ft.ids()); got != "[wf_a0000 wf_a0001]" {
				t.Errorf("trimmed %s, want the two runs before the refusal and none after it", got)
			}
			if len(ft.limits) != 3 {
				t.Errorf("%d trims tried, want 3", len(ft.limits))
			}
			if !rec.HasAttr("step-log prune: removed the step logs of the oldest finished runs", "step_sessions_removed", "200") {
				t.Errorf("no INFO naming 200 removed; messages: %v", rec.Messages())
			}
		})
	}
}

// removingStore removes a run right after the inventory is read, as a person's delete would.
type removingStore struct {
	runDiskStore
	remove func()
}

func (s *removingStore) FinishedRunSteps() (kirosession.StepInventory, error) {
	inv, err := s.runDiskStore.FinishedRunSteps()
	s.remove()
	return inv, err
}

// A delete in the bucket between the inventory and the trims changes its finished count: the walk trims nothing on
// the stale count.
func TestPruneStepLogs_ADeleteAfterTheInventoryStopsTheWalk(t *testing.T) {
	rec := capture.Default(t)
	p := newPruneRig(t)
	p.write(t, diskRun{id: "wf_old", status: "completed", parent: "sess_host", ended: daysAgo(10), steps: []string{"sess_o1"}})
	p.write(t, diskRun{id: "wf_other", status: "completed", parent: "sess_host", ended: p.now.Add(-2 * time.Hour), steps: []string{"sess_x1"}})
	p.padded(20000)
	store := p.h.runs.store
	p.h.runs.store = &removingStore{runDiskStore: store, remove: func() {
		if _, err := store.RemoveFinishedRun("wf_other", kirosession.AnyEnd, kirosession.RemoveOptions{ScanComplete: true}); err != nil {
			t.Errorf("Setup: remove wf_other: %v", err)
		}
	}}
	p.samples(t, stepBucket, 25, 1000, p.now)

	p.evaluate(t)

	if p.stepExists(t, "sess_x1") {
		t.Error("Setup: the delete after the inventory left its step")
	}
	if !p.stepExists(t, "sess_o1") {
		t.Error("the walk trimmed wf_old on an inventory a delete had changed, want it kept until the next judgement")
	}
	if !rec.HasAttr("nothing can be pruned", "why", "changing") {
		t.Errorf("no INFO naming the changed bucket; messages: %v", rec.Messages())
	}
}

// A slow bucket that holds no finished run's step folder is no judgement: its next window logs no cost after.
func TestPruneStepLogs_AChatBucketLeavesNoOutcome(t *testing.T) {
	rec := capture.Default(t)
	p := newPruneRig(t)
	p.faked(finishedRuns("a", 200, 100, tenDaysAgo()))
	p.samples(t, "chats", 25, 1000, p.now)
	p.evaluate(t)
	p.advance(pruneCooldown + pruneEvery)
	p.samples(t, "chats", 25, 1000, p.now)
	p.evaluate(t)

	for _, m := range rec.Messages() {
		if strings.HasPrefix(m, "step-log prune:") {
			t.Errorf("two chat-bucket windows logged %q, want nothing", m)
		}
	}
}

// staleStore answers an inventory that read one run's folders in bucket when it had fewer.
type staleStore struct {
	runDiskStore
	id    string
	steps int
}

func (s *staleStore) FinishedRunSteps() (kirosession.StepInventory, error) {
	inv, err := s.runDiskStore.FinishedRunSteps()
	for i := range inv.Runs {
		if inv.Runs[i].State.WorkflowID == s.id {
			inv.Runs[i].InBucket[stepBucket] = s.steps
		}
	}
	return inv, err
}

// A run with more folders on disk than the batch has left moves none of them, even where the floor allows it.
func TestPruneStepLogs_ATrimOverTheBudgetLeftMovesNothing(t *testing.T) {
	p := newPruneRig(t)
	steps := make([]string, 1700)
	for i := range steps {
		steps[i] = fmt.Sprintf("sess_g%04d", i)
	}
	p.write(t, diskRun{id: "wf_big", status: "completed", parent: "sess_host", ended: daysAgo(10), steps: steps})
	// 6,701 finished and a budget of 1,675: the 1,700 folders pass the budget but leave 5,001, over the floor.
	p.padded(6700)
	p.h.runs.store = &staleStore{runDiskStore: p.h.runs.store, id: "wf_big", steps: 1}
	p.samples(t, stepBucket, 25, 1000, p.now)

	p.evaluate(t)

	for _, id := range []string{steps[0], steps[1699]} {
		if !p.stepExists(t, id) {
			t.Errorf("%s was trimmed, want every folder of a run over the budget left kept", id)
		}
	}
}

// changingStore answers ErrMembershipChanging for its first n inventories, as while a run is being retried.
type changingStore struct {
	runDiskStore
	n int
}

func (s *changingStore) FinishedRunSteps() (kirosession.StepInventory, error) {
	if s.n > 0 {
		s.n--
		return kirosession.StepInventory{}, kirosession.ErrMembershipChanging
	}
	return s.runDiskStore.FinishedRunSteps()
}

// A slow window that meets no inventory is judged again at the next evaluation: it is neither consumed nor cooled
// down.
func TestPruneStepLogs_NoInventoryLeavesTheWindowForTheNextEvaluation(t *testing.T) {
	p := newPruneRig(t)
	_, ft := p.faked(finishedRuns("a", 400, 100, tenDaysAgo()))
	p.h.runs.store = &changingStore{runDiskStore: p.h.runs.store, n: 1}
	p.samples(t, stepBucket, 25, 1000, p.now)
	p.evaluate(t)
	if got := len(ft.ids()); got != 0 {
		t.Fatalf("Setup: %d trims with no inventory, want 0", got)
	}

	p.advance(pruneEvery)
	p.samples(t, stepBucket, 25, 1000, p.now)
	p.evaluate(t)
	if len(ft.ids()) == 0 {
		t.Error("no trim at the evaluation after a missing inventory, want the slow window judged again")
	}
}
