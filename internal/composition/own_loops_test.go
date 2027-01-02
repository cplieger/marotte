package composition

import (
	"context"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/beat"
	"github.com/cplieger/marotte/internal/conditions"
)

// The leases begin once the files are open: an update of a large database takes longer than some of them.
func TestBuild_TheLeasesBeginAfterTheStoreIsOpen(t *testing.T) {
	src, err := os.ReadFile("composition.go")
	if err != nil {
		t.Fatal(err)
	}
	opens, begin := strings.Index(string(src), " store.Open("), strings.Index(string(src), " newOwnLoops()")
	if opens < 0 || begin < opens {
		t.Errorf("newOwnLoops stands at %d and store.Open at %d, want it behind", begin, opens)
	}
}

// A job that hangs is named by /healthz, /metrics and the page, and one that waits for its next turn is none.
func TestOwnLoops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		own := newOwnLoops()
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
					case <-beat.Tick(ctx):
						if j.id != hangs.Load() {
							beat.Turned(ctx)
						}
					}
				}
			}()
		}
		w := conditions.NewWatch(nil, own.wrong)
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
		w.Again(ctx) // the long look ends, and only then the job beats
		hangs.Store("")
		time.Sleep(conditions.Every)
		synctest.Wait()
		if all := own.now(w); len(all) != 0 {
			t.Errorf("after one long look %v stands until the next", all)
		}
		stop()
		synctest.Wait()
	})
}
