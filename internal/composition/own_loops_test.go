package composition

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/conditions"
	"github.com/cplieger/marotte/internal/watched"
)

// A job that hangs is named by /healthz, /metrics and the page, and one that waits for its next turn is none.
func TestOwnLoops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		own, err := newOwnLoops()
		if err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithCancel(t.Context())
		go own.run(ctx)
		var hangs atomic.Value
		for _, j := range ownJobs {
			go func() {
				ctx := own.watch(ctx, j.id)
				for {
					select {
					case <-ctx.Done():
						return
					case <-watched.Tick(ctx):
						if j.id != hangs.Load() {
							watched.Turned(ctx)
						}
					}
				}
			}()
		}
		w, err := conditions.NewWatch(nil, own.wrong)
		if err != nil {
			t.Fatal(err)
		}
		red := func() (why []string) {
			for _, c := range own.checks() {
				if !c.Signal.Healthy() {
					why = append(why, c.Name+" "+c.Reason)
				}
			}
			return why
		}
		time.Sleep(24 * time.Hour)
		synctest.Wait()
		if w.Again(ctx); red() != nil || len(own.now(w)) != 0 {
			t.Errorf("after a day of waiting %q hang, and %v", red(), own.now(w))
		}
		for _, job := range []string{loopKeyFile, loopConditions} {
			hangs.Store(job)
			time.Sleep(time.Hour)
			synctest.Wait()
			if job != loopConditions {
				w.Again(ctx)
			}
			if why := red(); len(why) != 1 || !strings.HasPrefix(why[0], job+" loop_stalled: marotte no longer looks for ") {
				t.Errorf("%s hangs, and /healthz says %q", job, why)
			}
			found := false
			for _, c := range own.now(w) {
				found = found || c.Code == conditions.LoopStalled && c.ID == job
				if err := conditions.Codes.Check(c); err != nil {
					t.Error(err)
				}
			}
			if !found {
				t.Errorf("%s hangs, and only %v is known", job, own.now(w))
			}
		}
		stop()
		synctest.Wait()
	})
}
