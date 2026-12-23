package command

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// closingParent is the merge host's admission with a close of the parent modelled as the gate does it: while a
// hold stands, AwaitNoClose parks and the parent's reserve is refused.
type closingParent struct {
	*mergeHost
	idle chan struct{}
	// afterClear runs once, when an AwaitNoClose finds no hold: a close committing right after it.
	afterClear func()
	// parked receives one value each time an AwaitNoClose parks on a hold.
	parked chan struct{}
	mu     sync.Mutex
	held   bool
	// closedSince makes the parent's next reserve answer a close that committed and ended since its stamp.
	closedSince bool
	// alwaysClosed makes every reserve of the parent answer a close with no hold standing, as a lifecycle left
	// marked closed does.
	alwaysClosed bool
}

func newClosingParent(h *mergeHost) *closingParent {
	return &closingParent{mergeHost: h, parked: make(chan struct{}, 8)}
}

func (c *closingParent) hold() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.held, c.idle = true, make(chan struct{})
}

func (c *closingParent) release() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.held = false
	close(c.idle)
}

func (c *closingParent) holding() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.held
}

func (c *closingParent) AwaitNoClose(ctx context.Context, chatID marotte.ChatID) (bool, error) {
	if chatID != "c-parent" {
		return false, nil
	}
	c.mu.Lock()
	if !c.held {
		hook := c.afterClear
		c.afterClear = nil
		c.mu.Unlock()
		if hook != nil {
			hook()
		}
		return false, nil
	}
	idle := c.idle
	c.mu.Unlock()
	c.parked <- struct{}{}
	select {
	case <-idle:
		return true, nil
	case <-ctx.Done():
		return true, ctx.Err()
	}
}

// ReserveTurn answers a close committed since the stamp while the parent's close is held, as the life gate does once
// the hold ends.
func (c *closingParent) ReserveTurn(ctx context.Context, chatID marotte.ChatID, source marotte.TurnOpenSource, stamp uint64, wait time.Duration) (IdleAdmission, Reservation) {
	if chatID == "c-parent" && (c.alwaysClosed || c.holding() || c.takeClosedSince()) {
		return IdleClosed, Reservation{}
	}
	return c.mergeHost.ReserveTurn(ctx, chatID, source, stamp, wait)
}

func (c *closingParent) takeClosedSince() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	was := c.closedSince
	c.closedSince = false
	return was
}

// closingQueue refuses an append while the parent's close is held, as AppendIfLive's gate read does.
// awaitMergeSettled also waits for the merge's goroutine to end: conclude reopens the parent's tab in the
// fixture's tab store after the record settles, and a write still running fails t.TempDir's cleanup.
func awaitMergeSettled(t *testing.T, f *mergeFixture) marotte.TangentMerge {
	t.Helper()
	var rec marotte.TangentMerge
	if !testsupport.Await(func() bool {
		var ok bool
		rec, ok = readMerge(t, f.merges, t.Context(), tangentOp1)
		return ok && rec.State != marotte.TangentMergeRunning
	}) {
		t.Fatalf("the merge never settled: %+v", rec)
	}
	f.host.waitInflight(t)
	return rec
}

func awaitParked(t *testing.T, c *closingParent) {
	t.Helper()
	select {
	case <-c.parked:
	case <-time.After(5 * time.Second):
		t.Fatal("the delivery never waited on the parent's close")
	}
}

// The findings are the parent record's across its lives: a close of the parent is waited out and the delivery
// lands in its next life; a close after the delivery's turn opened ends the merge as a delivery failure; a parent
// deleted meanwhile settles as gone.
func TestTangentMerge_AParentClosedDuringTheSummaryGetsTheFindingsAfterItsTeardown(t *testing.T) {
	findings := &fakeTangents{parent: "c-parent", reply: "The cache halves the load."}
	setup := func(t *testing.T) (*mergeFixture, *closingParent, *launchingRun) {
		t.Helper()
		f := newMergeFixture(t)
		c := newClosingParent(f.host)
		f.roles.admission = c
		return f, c, f.queue
	}

	t.Run("closed before the delivery", func(t *testing.T) {
		f, c, q := setup(t)
		c.hold()
		if _, err := f.merge(t, findings); err != nil {
			t.Fatalf("CmdMergeTangent = %v, want accepted", err)
		}
		awaitParked(t, c)
		if n := f.host.promptCount(); n != 1 {
			t.Errorf("prompts opened while the parent's close is held = %d, want the summary alone", n)
		}
		c.release()

		rec := awaitMergeSettled(t, f)
		if rec.State != marotte.TangentMergeSucceeded {
			t.Errorf("merge = %+v, want succeeded after the close", rec)
		}
		if n := f.host.promptCount(); n != 2 {
			t.Errorf("prompts opened = %d, want the summary then the findings in the parent's next life", n)
		}
		if rows := q.queued(); len(rows) != 0 {
			t.Errorf("queued rows = %+v, want none: the parent was idle after its close", rows)
		}
	})

	t.Run("a close between the wait and the reserve", func(t *testing.T) {
		f, c, q := setup(t)
		c.afterClear = func() {
			c.hold()
			go func() {
				select {
				case <-c.parked:
				case <-time.After(5 * time.Second):
				}
				c.release()
			}()
		}
		if _, err := f.merge(t, findings); err != nil {
			t.Fatalf("CmdMergeTangent = %v, want accepted", err)
		}

		rec := awaitMergeSettled(t, f)
		if rec.State != marotte.TangentMergeSucceeded {
			t.Errorf("merge = %+v, want succeeded in the next life", rec)
		}
		if rows := q.queued(); len(rows) != 0 {
			t.Errorf("queued rows = %+v, want nothing queued into the closing life", rows)
		}
		if n := f.host.promptCount(); n != 2 {
			t.Errorf("prompts opened = %d, want the summary then the findings", n)
		}
	})

	t.Run("a close that ended between the stamp and the reserve", func(t *testing.T) {
		f, c, q := setup(t)
		c.closedSince = true
		if _, err := f.merge(t, findings); err != nil {
			t.Fatalf("CmdMergeTangent = %v, want accepted", err)
		}

		rec := awaitMergeSettled(t, f)
		if rec.State != marotte.TangentMergeSucceeded {
			t.Errorf("merge = %+v, want succeeded in the next life", rec)
		}
		if rows := q.queued(); len(rows) != 0 {
			t.Errorf("queued rows = %+v, want the findings prompted, not queued", rows)
		}
		if n := f.host.promptCount(); n != 2 {
			t.Errorf("prompts opened = %d, want the summary then the findings", n)
		}
	})

	t.Run("a parent whose every reserve answers a close", func(t *testing.T) {
		f, c, q := setup(t)
		c.alwaysClosed = true
		if _, err := f.merge(t, findings); err != nil {
			t.Fatalf("CmdMergeTangent = %v, want accepted", err)
		}

		rec := awaitMergeSettled(t, f)
		if rec.State != marotte.TangentMergeFailed || rec.Message != deliveryFailure("") {
			t.Errorf("merge = %+v, want failed with the delivery failure, the findings kept in the tangent", rec)
		}
		if rows := q.queued(); len(rows) != 0 {
			t.Errorf("queued rows = %+v, want nothing queued", rows)
		}
	})

	t.Run("closed during the delivery's turn", func(t *testing.T) {
		f, _, q := setup(t)
		f.host.unbound["c-parent"] = ""
		if _, err := f.merge(t, findings); err != nil {
			t.Fatalf("CmdMergeTangent = %v, want accepted", err)
		}

		rec := awaitMergeSettled(t, f)
		if rec.State != marotte.TangentMergeFailed || rec.Message != deliveryFailure("") {
			t.Errorf("merge = %+v, want failed with the delivery failure, the findings kept in the tangent", rec)
		}
		if rows := q.queued(); len(rows) != 0 {
			t.Errorf("queued rows = %+v, want no findings row in the parent", rows)
		}
	})

	t.Run("deleted during the wait", func(t *testing.T) {
		f, c, _ := setup(t)
		c.hold()
		if _, err := f.merge(t, findings); err != nil {
			t.Fatalf("CmdMergeTangent = %v, want accepted", err)
		}
		awaitParked(t, c)
		f.host.openErr = chat.ErrTombstoned
		c.release()

		rec := awaitMergeSettled(t, f)
		if rec.State != marotte.TangentMergeFailed || rec.Message != mergeParentGone {
			t.Errorf("merge = %+v, want failed as the parent gone", rec)
		}
		if n := f.host.promptCount(); n != 1 {
			t.Errorf("prompts opened = %d, want the summary alone", n)
		}
		for _, e := range f.host.mergeFrames() {
			if p, ok := e.Payload.(marotte.ErrorPayload); ok && strings.HasPrefix(p.Message, deliveryFailure("")) {
				t.Errorf("merge frame %+v reads as a delivery failure, want the parent gone", p)
			}
		}
	})
}
