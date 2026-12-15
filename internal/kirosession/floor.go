package kirosession

import (
	"fmt"
	"maps"
	"strings"

	"github.com/cplieger/go/kirocli"
)

// FloorGuard is one bucket's finished step folders as an inventory read them, for a walk of trims in that bucket.
// A trim refuses with ErrBelowFloor when its folders would leave fewer than Floor of Finished, and with
// ErrMembershipChanging when the bucket's generation is no longer Gen; it adds what it moved to Moved and its own
// generation bumps to Gen.
type FloorGuard struct {
	Finished, Floor, Moved int
	Gen                    uint64
}

// StepInventory is FinishedRunSteps' answer: the runs and the generation of every bucket before they were read.
type StepInventory struct {
	gen  map[string]uint64
	Runs []RunSteps
	all  uint64
}

// Guard answers the FloorGuard of bucket for this inventory.
func (inv *StepInventory) Guard(bucket string, floor int) *FloorGuard {
	g := &FloorGuard{Floor: floor, Gen: inv.gen[bucket] + inv.all}
	for i := range inv.Runs {
		g.Finished += inv.Runs[i].InBucket[bucket]
	}
	return g
}

// BeginMembership marks a retry, resume or update marotte is about to send: every guard taken before it is stale,
// and every inventory is refused until end runs, so none is read while the run may leave the finished set. end is
// safe to call more than once.
func (r *Reaper) BeginMembership() (end func()) {
	r.removeMu.Lock()
	r.genAll++
	r.membership++
	r.removeMu.Unlock()
	ended := false
	return func() {
		r.removeMu.Lock()
		defer r.removeMu.Unlock()
		if !ended {
			ended = true
			r.membership--
		}
	}
}

// genOf is bucket's generation; removeMu is held.
func (r *Reaper) genOf(bucket string) uint64 { return r.gen[bucket] + r.genAll }

// gens snapshots the generations, refusing while a membership change is open; removeMu is not held.
func (r *Reaper) gens() (gen map[string]uint64, all uint64, err error) {
	r.removeMu.Lock()
	defer r.removeMu.Unlock()
	if r.membership > 0 {
		return nil, 0, fmt.Errorf("%w: a retry is unsettled", ErrMembershipChanging)
	}
	return maps.Clone(r.gen), r.genAll, nil
}

// bump moves the generation an object's move or put-back changes, before the rename: a step or folder its
// bucket's, a run dir every bucket's, since a detach whose scan left folders behind cannot name their buckets.
// removeMu is held.
func (s *settler) bump(n int) {
	o := s.e.Objects[n]
	switch o.Intent.Obj {
	case objRun:
		s.r.genAll++
	case objStep, objFolder:
		b := strings.TrimPrefix(o.Intent.Src.Dir, kirocli.SessionsDirName+"/")
		if s.r.gen == nil {
			s.r.gen = map[string]uint64{}
		}
		s.r.gen[b]++
		s.bumped[b]++
	}
}
