package kirosession

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/sys/unix"
)

// ErrRunPartial means the run's first location moved and a later one could not; that location stays where KAS
// has it and is judged again like any run. errors.As a *PathError for which.
var ErrRunPartial = errors.New("kirosession: the run was removed from some of its locations")

// decision is one claimed, re-judged removal ready to be journaled.
type decision struct {
	workflowID string
	bucket     string
	owned      []ownedLoc
	claims     []*heldClaim
	steps      []StepRef
	whole      bool
}

// locHandle is an owned location's workflows directory, opened from its authorized root.
type locHandle struct {
	dir  *Dir
	base string
	path string
}

// commit journals the decision and makes it: begin, then for a run each location's intent and move into its trash
// root, for a trim each folder of its bucket with its sidecar set; settle then checks, moves the steps and frees.
// Every row is durable before the disk step it allows.
func (r *Reaper) commit(d *decision) (RunRemoval, error) {
	r.removeMu.Lock()
	defer r.removeMu.Unlock()
	if err := r.authority(r.workDirs()...); err != nil {
		return RunRemoval{}, err
	}
	if err := r.journal.Err(); err != nil {
		return RunRemoval{}, err
	}
	name, err := NewEntryName(d.workflowID)
	if err != nil {
		return RunRemoval{}, err
	}
	if !r.beginSettle(name) {
		return RunRemoval{}, fmt.Errorf("%w: entry %s is registered", ErrRunOwned, name)
	}
	defer r.endSettle(name)
	handles, err := r.locHandles(d.owned)
	defer closeHandles(handles)
	if err != nil {
		return RunRemoval{}, err
	}
	begin, err := r.beginRow(d, handles)
	if err != nil {
		return RunRemoval{}, err
	}
	begin.E = name
	if err := r.journal.Append(begin); err != nil {
		return RunRemoval{}, err
	}
	e, _ := r.journal.Entry(name)
	var rep SettleReport
	s := r.newSettler(e, &rep)
	defer s.closeDirs()
	var moveErr error
	if d.whole {
		moveErr = s.moveRuns(d, handles)
	} else {
		moveErr = s.trimFolders(d, handles)
	}
	if err := s.run(); err != nil {
		return s.result(), err
	}
	return s.result(), moveErr
}

func (r *Reaper) locHandles(owned []ownedLoc) ([]locHandle, error) {
	out := make([]locHandle, 0, len(owned))
	for i := range owned {
		h := locHandle{base: baseHome, path: storeDirName + "/" + owned[i].bucket + "/" + workflowsDirName}
		root := r.roots.Home
		if owned[i].bucket == "" {
			h.base, h.path = r.workspaceRoot, ".kiro/"+workflowsDirName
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
// bucket, and the run log's identity when one exists.
func (r *Reaper) beginRow(d *decision, hs []locHandle) (*Row, error) {
	row := &Row{Op: opBegin, Kind: kindRun, WorkflowID: d.workflowID, Steps: d.steps}
	if !d.whole {
		row.Kind, row.Bucket = kindTrim, d.bucket
	}
	for i := range d.owned {
		loc, err := locationOf(&d.owned[i], hs[i])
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
	}
	return row, nil
}

func locationOf(o *ownedLoc, h locHandle) (Location, error) {
	loc := Location{Loc: locBucket, Bucket: o.bucket, Exec: o.state.Exec}
	if o.bucket == "" {
		loc.Loc, loc.Work = locWork, h.base
	}
	var err error
	if loc.Dir, err = dirID(h.dir); err != nil {
		return Location{}, err
	}
	run, err := statAt(h.dir, o.state.WorkflowID)
	if err != nil {
		return Location{}, err
	}
	loc.Run = statID(&run)
	wf, err := openDirAt(h.dir, o.state.WorkflowID)
	if err != nil {
		return Location{}, err
	}
	defer wf.close()
	claim, err := statAt(wf, runClaimName)
	if err != nil {
		return Location{}, fmt.Errorf("%w: its claim is gone: %w", ErrRunOwned, err)
	}
	id := statID(&claim)
	loc.Claim = Claim{Kind: claimOwn, Dev: id.Dev, Ino: id.Ino}
	return loc, nil
}

func statID(st *unix.Stat_t) FileID {
	return FileID{Dev: uint64(st.Dev), Ino: st.Ino} //nolint:unconvert // Stat_t.Dev's width differs between architectures.
}

// logID answers the run log's identity, nil when the run has none.
func (r *Reaper) logID(workflowID string) (*FileID, error) {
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
	id := statID(&st)
	return &id, nil
}

// moveRuns moves each location into its trash root after its intent. A move that never landed at the first
// location leaves the entry undecided, so settle abandons it; one at a later location is put back as a copy.
func (s *settler) moveRuns(d *decision, hs []locHandle) error {
	for i := range d.owned {
		loc := s.e.Begin.Locations[i]
		n := s.e.NextN()
		row := &Row{
			Op: opIntent, N: n, Obj: objRun, Loc: &i, Root: hs[i].base, Dev: loc.Run.Dev, Ino: loc.Run.Ino,
			Src: &Src{Base: hs[i].base, Dir: hs[i].path, Name: d.workflowID, ID: loc.Dir},
		}
		if err := s.append(row); err != nil {
			return err
		}
		if s.r.hook != nil {
			s.r.hook(stageBeforeMove)
		}
		trash, err := s.trash(hs[i].base)
		if err == nil {
			err = moveNoReplace(hs[i].dir, d.workflowID, trash, trashName(s.e.Name, n))
		}
		switch {
		case err == nil, errors.Is(err, ErrMovedUnsynced):
			d.claims[i].held = false
		case i == 0:
			return err
		default:
			return &PathError{Err: ErrRunPartial, Path: d.owned[i].dir, Why: err.Error()}
		}
	}
	return nil
}

// trimFolders moves each step folder the trim's bucket holds: intent with its sidecar set, move, the folder check,
// moved, the post-move claim check, final. A failed claim check puts the folder back and stops the trim.
func (s *settler) trimFolders(d *decision, hs []locHandle) error {
	dir := storeDirName + "/" + d.bucket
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
		if err := s.trimFolder(hs, src, trash, srcID, dir, ref.ID); err != nil {
			return err
		}
	}
	return nil
}

func (s *settler) trimFolder(hs []locHandle, src, trash *Dir, srcID FileID, dir, id string) error {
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
	row := &Row{
		Op: opIntent, N: s.e.NextN(), Obj: objStep, ID: id, Root: baseHome, Dev: fid.Dev, Ino: fid.Ino,
		Src: &Src{Base: baseHome, Dir: dir, Name: id, ID: srcID},
	}
	if s.check(row.N, &Object{Intent: *row, Phase: opIntent}, src, id) != verdictPass {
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
	if err := moveNoReplace(src, id, trash, tname); err != nil {
		if errors.Is(err, ErrNotMoved) {
			s.fault(n, "run retention: a step folder could not be moved; leaving it", err)
			return s.append(&Row{Op: opBack, N: n})
		}
		return nil
	}
	if s.check(n, s.e.Objects[n], trash, tname) != verdictPass {
		return s.putBack(n, src, trash, id, tname)
	}
	if err := s.append(&Row{Op: opMoved, N: n}); err != nil {
		return err
	}
	if !s.claimsHeld(hs) {
		if err := s.putBack(n, src, trash, id, tname); err != nil {
			return err
		}
		return fmt.Errorf("%w: its claim changed during the trim", ErrRunOwned)
	}
	return s.append(&Row{Op: opFinal, N: n})
}

// claimsHeld reports whether each trimmed location's canonical run.claim is still the inode its begin recorded.
func (s *settler) claimsHeld(hs []locHandle) bool {
	for i := range s.e.Begin.Locations {
		loc := &s.e.Begin.Locations[i]
		wf, err := openDirAt(hs[i].dir, s.e.Begin.WorkflowID)
		if err != nil {
			return false
		}
		st, err := statAt(wf, runClaimName)
		wf.close()
		if err != nil || statID(&st) != (FileID{Dev: loc.Claim.Dev, Ino: loc.Claim.Ino}) {
			return false
		}
	}
	return true
}

// result counts what the entry moved: decided step folders, and the faults settle counted.
func (s *settler) result() RunRemoval {
	res := RunRemoval{Entry: s.e.Name, StepFailures: s.rep.Failures}
	for _, o := range s.e.Objects {
		if o.Intent.Obj == objStep && o.Decided {
			res.Steps++
		}
	}
	return res
}
