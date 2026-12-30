package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// A trim that moved folders and then stopped counts them: the batch never takes more than its budget.
func TestPruneStepLogs_CountsWhatAStoppedTrimMoved(t *testing.T) {
	rec := capture.Default(t)
	costBefore := testsupport.MetricValue(t, costSeries)
	p := newPruneRig(t)
	st, ft := p.faked(finishedRuns("a", 200, 100, tenDaysAgo()))
	ft.answer["wf_a0000"], ft.moved["wf_a0000"] = kirosession.ErrRunBusy, 60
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

// Each trim names the last day as its limit, for the run's state may have changed since the inventory.
func TestPruneStepLogs_EachTrimIsHeldToTheLastDay(t *testing.T) {
	p := newPruneRig(t)
	_, ft := p.faked(finishedRuns("a", 200, 100, tenDaysAgo()))
	p.samples(t, stepBucket, 25, 1000, p.now)

	p.evaluate(t)

	if len(ft.options) != 50 {
		t.Fatalf("%d trims, want 50", len(ft.options))
	}
	for i, o := range ft.options {
		if !o.Before.Equal(p.now.Add(-pruneRecentWindow)) {
			t.Errorf("trim %d got limit %v, want %v", i, o.Before, p.now.Add(-pruneRecentWindow))
		}
	}
}

func TestTrimHeld_LeavesTheStepAChatHolds(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(8), steps: []string{"sess_s1", "sess_held"}})
	cs := d.h.chatStore.(*testChatStore)
	cs.seed(t, "c-held", func(c *marotte.Chat) { c.RecordSession("sess_held") })
	cs.ownerScan = func(context.Context, chat.OwnerScan) chat.OwnerScan { return chat.OwnerScan{} }

	rem, err := d.h.trimHeld(t.Context(), "wf_1", "steps", kirosession.RemoveOptions{})
	if !errors.Is(err, kirosession.ErrRunKept) || rem.Steps != 0 || !d.stepExists(t, "sess_s1") || !d.stepExists(t, "sess_held") {
		t.Errorf("trimHeld() while a chat cannot be read = %+v, %v; want every step kept", rem, err)
	}

	cs.ownerScan = nil
	rem, err = d.h.trimHeld(t.Context(), "wf_1", "steps", kirosession.RemoveOptions{})

	if err != nil || rem.Steps != 1 || d.stepExists(t, "sess_s1") || !d.stepExists(t, "sess_held") || d.runRemoved(t, "wf_1") {
		t.Errorf("trimHeld() = %+v, %v; want sess_s1 alone gone", rem, err)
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

// unreadStore answers no inventory for its first n reads, as while a run's state cannot be read.
type unreadStore struct {
	runDiskStore
	n int
}

func (s *unreadStore) FinishedRunSteps() ([]kirosession.RunSteps, error) {
	if s.n > 0 {
		s.n--
		return nil, errors.New("reading run state: input/output error")
	}
	return s.runDiskStore.FinishedRunSteps()
}

// A slow window that meets no inventory is judged again at the next evaluation: it is neither consumed nor cooled
// down.
func TestPruneStepLogs_NoInventoryLeavesTheWindowForTheNextEvaluation(t *testing.T) {
	p := newPruneRig(t)
	_, ft := p.faked(finishedRuns("a", 400, 100, tenDaysAgo()))
	p.h.runs.store = &unreadStore{runDiskStore: p.h.runs.store, n: 1}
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
