package kirosession

import (
	"errors"
	"fmt"
	"strings"

	"github.com/cplieger/go/kirocli"
	"golang.org/x/sys/unix"
)

// ErrRunPartial means the run's first location moved and a later one could not; that location stays where KAS
// has it and is judged again like any run. errors.As a *PathError for which.
var ErrRunPartial = errors.New("kirosession: the run was removed from some of its locations")

// decision is one claimed, re-judged removal ready to be journaled.
type decision struct {
	name       string
	workflowID string
	bucket     string
	floor      *FloorGuard
	owned      []ownedLoc
	claims     []*heldClaim
	steps      []stepRef
	whole      bool
	// deferSteps journals the steps owed before the decision, so none moves on an incomplete chat scan.
	deferSteps bool
	// committed is set once begin is durable: from then on settle owns the entry, never the refusal path.
	committed bool
}

// locHandle is an owned location's workflows directory, opened from its authorized root.
type locHandle struct {
	dir  *dirHandle
	base string
	path string
}

// commit journals the decision and makes it: begin, then for a run each location's intent and move into its trash
// root, for a trim each folder of its bucket with its sidecar set; settle then checks, moves the steps and frees.
// Every row is durable before the disk step it allows.
func (r *Reaper) commit(d *decision, handles []locHandle) (RunRemoval, error) {
	r.removeMu.Lock()
	defer r.removeMu.Unlock()
	if err := r.authority(r.workDirs()...); err != nil {
		return RunRemoval{}, err
	}
	if err := r.journal.Err(); err != nil {
		return RunRemoval{}, err
	}
	// One check covers every folder: the trim holds removeMu from here to its last folder.
	if g := d.floor; g != nil && r.genOf(d.bucket) != g.Gen {
		return RunRemoval{}, fmt.Errorf("%w: bucket %s", ErrMembershipChanging, d.bucket)
	}
	begin, err := r.beginRow(d, handles)
	if err != nil {
		return RunRemoval{}, err
	}
	begin.E = d.name
	if err := r.journal.Append(begin); err != nil {
		return RunRemoval{}, err
	}
	d.committed = true
	if err := r.deferSteps(d); err != nil {
		return RunRemoval{}, err
	}
	e, _ := r.journal.Entry(d.name)
	var rep SettleReport
	s := r.newSettler(e, &rep)
	defer s.closeDirs()
	if d.floor != nil {
		defer func() { d.floor.Gen += s.bumped[d.bucket] }()
	}
	var moveErr error
	if d.whole {
		moveErr = s.moveRuns(d, handles)
	} else {
		moveErr = s.trimFolders(d)
	}
	if err := s.run(); err != nil {
		return s.result(), err
	}
	if moveErr == nil && d.whole {
		moveErr = s.wentBack(d)
	}
	return s.result(), moveErr
}

// deferSteps journals every step of d owed when its chat scan was incomplete, before any row that moves one.
func (r *Reaper) deferSteps(d *decision) error {
	if !d.deferSteps || len(d.steps) == 0 {
		return nil
	}
	owed := &journalRow{Op: opOwed, E: d.name}
	for _, ref := range d.steps {
		owed.IDs = append(owed.IDs, ref.ID)
	}
	return r.journal.Append(owed)
}

// wentBack answers a run location whose post-move check failed, so settle put it back where KAS has it: with
// none decided the run was not removed, else the removal is partial.
func (s *settler) wentBack(d *decision) error {
	decided := s.entryDecided()
	for _, o := range s.e.Objects {
		if o.Intent.Obj != objRun || o.Decided {
			continue
		}
		if !decided {
			return fmt.Errorf("%w: its claim changed before the move", ErrRunOwned)
		}
		return &PathError{Err: ErrRunPartial, Path: d.owned[*o.Intent.Loc].dir, Why: "its claim changed before the move"}
	}
	return nil
}

func (r *Reaper) locHandles(owned []ownedLoc) ([]locHandle, error) {
	out := make([]locHandle, 0, len(owned))
	for i := range owned {
		h := locHandle{base: baseHome, path: kirocli.SessionsDirName + "/" + owned[i].bucket + "/" + kirocli.WorkflowsDirName}
		root := r.roots.Home
		if owned[i].bucket == "" {
			h.base, h.path = r.workspaceRoot, ".kiro/"+kirocli.WorkflowsDirName
			root = r.roots.Work[r.workspaceRoot]
		}
		if root == nil {
			return out, fmt.Errorf("%w: %s is not an authorized root", ErrNotExclusive, h.base)
		}
		dir, err := walkDirs(root, splitPath(h.path))
		if err == nil && dir == nil {
			err = fmt.Errorf("%w: %s moved", ErrRunOwned, owned[i].dir)
		}
		if err != nil {
			return out, err
		}
		h.dir = dir
		out = append(out, h)
	}
	return out, nil
}

func splitPath(p string) []string { return strings.Split(p, "/") }

func closeHandles(hs []locHandle) {
	for _, h := range hs {
		if h.dir != nil {
			h.dir.close()
		}
	}
}

// beginRow records each location's identities and claim, the steps with the locations naming them, a trim's
// bucket, and for a whole run the run log's identity and the lease row's start when each exists.
func (r *Reaper) beginRow(d *decision, hs []locHandle) (*journalRow, error) {
	row := &journalRow{Op: opBegin, Kind: kindRun, WorkflowID: d.workflowID, Steps: d.steps}
	if !d.whole {
		row.Kind, row.Bucket = kindTrim, d.bucket
	}
	for i := range d.owned {
		loc, err := locationOf(&d.owned[i], hs[i], d.claims[i])
		if err != nil {
			return nil, err
		}
		row.Locations = append(row.Locations, loc)
	}
	if d.whole {
		log, err := r.logID(d.workflowID)
		if err != nil {
			return nil, err
		}
		row.Log = log
		if r.leaseStart != nil {
			if at, ok := r.leaseStart(d.workflowID); ok {
				row.LeaseStartedAt = &at
			}
		}
	}
	return row, nil
}

// locationOf records a claimed location: its run dir must still be the directory the claim was taken in.
func locationOf(o *ownedLoc, h locHandle, c *heldClaim) (runLocation, error) {
	loc := runLocation{Loc: locBucket, Bucket: o.bucket, Exec: o.state.Exec, Claim: c.claim}
	if o.bucket == "" {
		loc.Loc, loc.Work = locWork, h.base
	}
	var err error
	if loc.Dir, err = dirID(h.dir); err != nil {
		return runLocation{}, err
	}
	run, err := statAt(h.dir, o.state.WorkflowID)
	if err != nil {
		return runLocation{}, err
	}
	loc.Run = statID(&run)
	if held, err := dirID(c.wf); err != nil || held != loc.Run {
		return runLocation{}, fmt.Errorf("%w: %s was replaced under the claim", ErrRunOwned, o.dir)
	}
	return loc, nil
}

func statID(st *unix.Stat_t) fileID {
	return fileID{Dev: uint64(st.Dev), Ino: st.Ino} //nolint:unconvert // Stat_t.Dev's width differs between architectures.
}

// logID answers the run log's identity, nil when the run has none.
func (r *Reaper) logID(workflowID string) (*logIdentity, error) {
	runs, err := walkDirs(r.roots.Config, []string{runsDirName})
	if runs == nil || err != nil {
		return nil, err
	}
	defer runs.close()
	st, err := statAt(runs, workflowID)
	switch {
	case errors.Is(err, unix.ENOENT):
		return nil, nil
	case err != nil:
		return nil, err
	case st.Mode&unix.S_IFMT != unix.S_IFREG:
		return nil, nil
	}
	stamp, err := stampAt(runs, workflowID)
	if err != nil {
		return nil, err
	}
	return stamp.logIdentity(), nil
}

// moveRuns moves each location into its trash root after its intent. A move that never landed at the first
// location leaves the entry undecided, so settle abandons it; one at a later location is put back as a copy.
func (s *settler) moveRuns(d *decision, hs []locHandle) error {
	for i := range d.owned {
		loc := s.e.Begin.Locations[i]
		n := s.e.NextN()
		row := &journalRow{
			Op: opIntent, N: n, Obj: objRun, Loc: &i, Root: hs[i].base, Dev: loc.Run.Dev, Ino: loc.Run.Ino,
			Src: &srcRecord{Base: hs[i].base, Dir: hs[i].path, Name: d.workflowID, ID: loc.Dir},
		}
		if err := d.claims[i].ensure(); err != nil {
			return s.notMoved(i, d, err)
		}
		if err := s.append(row); err != nil {
			return err
		}
		if s.r.hook != nil {
			s.r.hook(stageBeforeMove)
		}
		trash, err := s.trash(hs[i].base)
		if err == nil {
			s.bump(n)
			err = moveNoReplace(hs[i].dir, d.workflowID, trash, trashName(s.e.Name, n))
		}
		if err != nil && !errors.Is(err, errMovedUnsynced) {
			return s.notMoved(i, d, err)
		}
		s.synced[n] = err == nil
	}
	return nil
}

// notMoved answers a location that stayed where KAS has it: the first one leaves nothing moved, a later one is a
// partial removal.
func (*settler) notMoved(i int, d *decision, err error) error {
	if i == 0 {
		return err
	}
	return &PathError{Err: ErrRunPartial, Path: d.owned[i].dir, Why: err.Error()}
}

// trimFolders moves each step folder the trim's bucket holds: intent with its sidecar set, move, the folder check,
// moved, the post-move claim check, final. A failed claim check puts the folder back and stops the trim.
func (s *settler) trimFolders(d *decision) error {
	dir := kirocli.SessionsDirName + "/" + d.bucket
	src, err := s.walk(baseHome, dir)
	if src == nil || err != nil {
		return err
	}
	srcID, err := dirID(src)
	if err != nil {
		return err
	}
	trash, err := s.trash(baseHome)
	if err != nil {
		return err
	}
	for _, ref := range d.steps {
		if err := ensureAll(d.claims); err != nil {
			return err
		}
		if err := s.trimFolder(d.claims, src, trash, srcID, dir, ref.ID); err != nil {
			return err
		}
	}
	return nil
}

func (s *settler) trimFolder(claims []*heldClaim, src, trash *dirHandle, srcID fileID, dir, id string) error {
	st, err := statAt(src, id)
	switch {
	case errors.Is(err, unix.ENOENT):
		return nil
	case err != nil:
		s.fault(0, "run retention: a step folder cannot be read; leaving it", err)
		return nil
	case st.Mode&unix.S_IFMT != unix.S_IFDIR:
		return nil
	}
	fid := statID(&st)
	row := &journalRow{
		Op: opIntent, N: s.e.NextN(), Obj: objStep, ID: id, Root: baseHome, Dev: fid.Dev, Ino: fid.Ino,
		Src: &srcRecord{Base: baseHome, Dir: dir, Name: id, ID: srcID},
	}
	if s.check(row.N, &journalObject{Intent: *row, Phase: opIntent}, src, id) != verdictPass {
		return nil
	}
	if row.Sidecars, err = s.sidecarSet(id); err != nil {
		s.fault(0, "run retention: a step's sidecars cannot be listed; leaving it", err)
		return nil
	}
	if err := s.append(row); err != nil {
		return err
	}
	n, tname := row.N, trashName(s.e.Name, row.N)
	s.bump(n)
	if err := moveNoReplace(src, id, trash, tname); err != nil {
		if errors.Is(err, errNotMoved) {
			s.fault(n, "run retention: a step folder could not be moved; leaving it", err)
			return s.append(&journalRow{Op: opBack, N: n})
		}
		return nil
	}
	if s.check(n, s.e.Objects[n], trash, tname) != verdictPass {
		return s.putBack(n, src, trash, id, tname)
	}
	if err := s.append(&journalRow{Op: opMoved, N: n}); err != nil {
		return err
	}
	if !claimsHeld(claims) {
		if err := s.putBack(n, src, trash, id, tname); err != nil {
			return err
		}
		return fmt.Errorf("%w: its claim changed during the trim", ErrRunOwned)
	}
	return s.append(&journalRow{Op: opFinal, N: n})
}

// claimsHeld reports whether each trimmed location's run.claim is still exactly the claim its begin recorded.
func claimsHeld(claims []*heldClaim) bool {
	for _, c := range claims {
		if c.holds() != nil {
			return false
		}
	}
	return true
}

// result counts what the entry moved: decided step folders, the faults settle counted and the owed steps still at
// their source.
func (s *settler) result() RunRemoval {
	res := RunRemoval{StepFailures: s.rep.Failures}
	moved := map[string]bool{}
	for _, o := range s.e.Objects {
		if o.Intent.Obj == objStep && o.Decided {
			res.Steps++
			moved[o.Intent.ID] = true
		}
	}
	for _, id := range s.e.Owed {
		if !moved[id] {
			res.Owed++
		}
	}
	return res
}
