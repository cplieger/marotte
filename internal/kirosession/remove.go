package kirosession

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/cplieger/marotte/internal/ids"
	"golang.org/x/sys/unix"
)

const (
	trashDirName     = "marotte-trash"
	removingPrefix   = ".removing-"
	stepsDirName     = "steps"
	sessionsListName = "sessions.json"
	stateRootKey     = "root"
	stepSessionKey   = "sessionId"
)

// removalStage names a point inside a removal where a test hook runs.
type removalStage int

const (
	// stageBeforeMove: a run location's intent is durable and its move has not run.
	stageBeforeMove removalStage = iota
	// stageClaiming: a location's run.claim is about to be judged.
	stageClaiming
	// stageClaimed: the removal holds a location's run.claim.
	stageClaimed
)

var (
	// ErrRunAbsent means no directory holds the run's state, and the journal holds no removal of it.
	ErrRunAbsent = errors.New("kirosession: the run has no state on disk")
	// ErrRunRemoved means the journal records marotte's removal of the run and no new execution is on disk. A caller
	// treats it as gone.
	ErrRunRemoved = errors.New("kirosession: marotte already removed this run")
	// ErrRunNotFinished means the fresh state is not in KAS's terminal set, did not end before the cut-off, or cannot be
	// read as either. The error names the status.
	ErrRunNotFinished = errors.New("kirosession: the run is not finished")
	// ErrRunKept means the caller's keep set kept the run; errors.As a *KeptError for why and until when.
	ErrRunKept = errors.New("kirosession: the run is kept")
	// ErrRunOwned means KAS has not let go of the run (a live run.beat or run.claim, or an unsettled checkpoint cleanup).
	ErrRunOwned = errors.New("kirosession: the engine still holds the run")
	// ErrStepResident means one of the run's step sessions holds a live lease.
	ErrStepResident = errors.New("kirosession: a step session of the run is open in an engine")
	// ErrRunForeign means every copy of the run belongs to another workspace; nothing was touched.
	ErrRunForeign = errors.New("kirosession: the run belongs to another workspace")
	// ErrRunAmbiguous means a copy of the run cannot be proved this workspace's; errors.As a *PathError for which.
	ErrRunAmbiguous = errors.New("kirosession: a copy of the run cannot be proved this workspace's")
	// ErrRunUnproved means a copy of the run cannot be read as a run; errors.As a *PathError for which.
	ErrRunUnproved = errors.New("kirosession: a copy of the run cannot be read")
	// ErrOverBudget means a trim's run has more step folders in its bucket than RemoveOptions.Budget; nothing moved.
	ErrOverBudget = errors.New("kirosession: the run's step folders exceed the trim's budget")
	// ErrBelowFloor means a trim would leave its bucket's finished step folders under FloorGuard.Floor; nothing moved.
	ErrBelowFloor = errors.New("kirosession: the trim would take the bucket under its floor")
	// ErrMembershipChanging means a bucket's finished step folders changed since the inventory, or a membership
	// change is open; a trim answering it moves no further folder.
	ErrMembershipChanging = errors.New("kirosession: the bucket's finished runs are changing")
)

// PathError is ErrRunAmbiguous or ErrRunUnproved for the copy at Path.
type PathError struct {
	Err  error
	Path string
	Why  string
}

func (e *PathError) Error() string { return e.Err.Error() + ": " + e.Path + ": " + e.Why }

func (e *PathError) Unwrap() error { return e.Err }

// KeptError is RemoveOptions.Keep's answer: Why names the keep, Until is when it lapses by itself on the recorded
// clock (zero: never).
type KeptError struct {
	Why   string
	Until R
}

func (e *KeptError) Error() string { return ErrRunKept.Error() + ": " + e.Why }

// Is makes errors.Is(err, ErrRunKept) true.
func (e *KeptError) Is(target error) bool { return target == ErrRunKept }

// RemoveOptions are a removal's caller-owned checks.
type RemoveOptions struct {
	// Held are session ids a chat's chain holds; none of them is removed as a step.
	Held map[string]struct{}
	// Keep runs on the fresh state under the claim; a non-empty why keeps the run. Nil keeps nothing.
	Keep func(RunState) (why string, until R)
	// Floor, when set, guards Bucket's finished step folders for a trim; the trim advances it by what it moved.
	Floor *FloorGuard
	// Bucket is the one bucket a trim moves step folders from; a whole removal ignores it.
	Bucket string
	// Budget is the most folders of Bucket a trim may move, counted on the fresh state; zero sets no limit.
	Budget int
	// SettleBound: an unsettled checkpoint cleanup stops keeping a run whose end is before it. Zero never lets it go.
	SettleBound R
	// ScanComplete says Held came from a read of every chat. Without it a whole removal moves no step: the steps are
	// journaled owed until a Settle reads every chat's holds; a trim answers ErrHoldsUnread.
	ScanComplete bool
}

// ErrHoldsUnread refuses a trim whose Held did not come from a read of every chat.
var ErrHoldsUnread = errors.New("kirosession: not every chat's holds were read")

// RunRemoval is what one removal did.
type RunRemoval struct {
	// Entry names the removal's journal entry; settle owns whatever of it is still open.
	Entry string
	// State is the fresh state the removal judged.
	State RunState
	// Steps counts the step folders moved out of the buckets, StepFailures those it could not move.
	Steps, StepFailures int
	// Foreign and Unproved count the copies left as another workspace's and as unprovable; set on every answer
	// after the run was located.
	Foreign, Unproved int
	// UnsettledCleanup: the checkpoint cleanup never settled and SettleBound let the run go anyway.
	UnsettledCleanup bool
	// Owed counts the steps an incomplete scan left for a Settle that reads every chat's holds.
	Owed int
}

// runLoc is one directory holding a run's state; bucket is empty for <workDir>/.kiro/workflows.
type runLoc struct {
	dir, bucket string
}

// ownedLoc is a location proved this workspace's, with the state that proved it.
type ownedLoc struct {
	mod  time.Time
	data []byte
	runLoc
	state RunState
}

// RemoveFinishedRun removes a finished run whose ledger end is before endedBefore (AnyEnd for any), on disk: its run dir first, so KAS stops
// listing it in one rename, then its step folders, each renamed into marotte's trash before it is deleted. It
// holds KAS's run.claim from its checks to the run dir's rename, re-reads the state under it, and answers an Err*
// sentinel for every run it keeps. The run's launching session, ids in opts.Held and ids another run names as its
// parent are never removed.
func (r *Reaper) RemoveFinishedRun(workflowID string, endedBefore R, opts RemoveOptions) (RunRemoval, error) {
	return r.remove(workflowID, endedBefore, opts, true)
}

// TrimRunSteps removes a finished run's step folders by RemoveFinishedRun's checks and leaves its run dir, so the
// run keeps its status, result and timeline.
func (r *Reaper) TrimRunSteps(workflowID string, endedBefore R, opts RemoveOptions) (RunRemoval, error) {
	return r.remove(workflowID, endedBefore, opts, false)
}

func (r *Reaper) remove(workflowID string, endedBefore R, opts RemoveOptions, whole bool) (RunRemoval, error) {
	locs, err := r.locateRun(workflowID)
	if err != nil {
		return RunRemoval{}, err
	}
	owned, counts, err := r.classify(locs)
	if err != nil {
		return counts, err
	}
	// Checked before the claim too: KAS's own settlement takes a fresh run.claim right after the terminal write, and
	// a claim of ours there would make it fail.
	if _, jErr := r.judge(owned, endedBefore, opts.SettleBound, false); jErr != nil {
		return counts, jErr
	}
	if r.journal == nil {
		return counts, fmt.Errorf("%w: no journal opened", ErrJournalUnread)
	}
	if !whole {
		if terr := trimRefusal(opts); terr != nil {
			return counts, terr
		}
	}
	name, err := NewEntryName(workflowID)
	if err != nil {
		return counts, err
	}
	if !r.beginSettle(name) {
		return counts, fmt.Errorf("%w: entry %s is registered", ErrRunOwned, name)
	}
	defer r.endSettle(name)
	d := &decision{name: name, workflowID: workflowID, bucket: opts.Bucket, whole: whole, deferSteps: whole && !opts.ScanComplete}
	done, err := r.decide(d, owned, endedBefore, opts)
	if opts.Floor != nil && !whole {
		opts.Floor.Moved += done.Steps
	}
	if err != nil && !d.committed {
		r.abandon(name)
	}
	done.Foreign, done.Unproved = counts.Foreign, counts.Unproved
	return done, err
}

// trimRefusal refuses a trim with no valid bucket, or whose Held did not come from a read of every chat.
func trimRefusal(opts RemoveOptions) error {
	if validName(opts.Bucket) != nil {
		return fmt.Errorf("%w: a trim names its bucket, not %q", ErrBadName, opts.Bucket)
	}
	if !opts.ScanComplete {
		return ErrHoldsUnread
	}
	return nil
}

// decide claims every owned location, re-judges them under the claims and commits. Each claim stays where it
// was taken whatever the answer: it leaves with its run dir or lapses after KAS's TTL.
func (r *Reaper) decide(d *decision, owned []ownedLoc, endedBefore R, opts RemoveOptions) (RunRemoval, error) {
	handles, claims, err := r.claimAll(d.name, owned)
	defer closeHandles(handles)
	defer closeClaims(claims)
	if err != nil {
		return RunRemoval{}, err
	}
	res, fresh, steps, err := r.checkClaimed(owned, claims, endedBefore, opts)
	if err != nil {
		return RunRemoval{}, err
	}
	if !d.whole {
		n := r.foldersIn(d.bucket, steps)
		if opts.Budget > 0 && n > opts.Budget {
			return RunRemoval{}, fmt.Errorf("%w: %d folders, %d left", ErrOverBudget, n, opts.Budget)
		}
		if g := opts.Floor; g != nil && g.Finished-g.Moved-n < g.Floor {
			return RunRemoval{}, fmt.Errorf("%w: %d finished, %d moved, %d more", ErrBelowFloor, g.Finished, g.Moved, n)
		}
	}
	if eerr := ensureAll(claims); eerr != nil {
		return RunRemoval{}, eerr
	}
	d.owned, d.claims, d.steps, d.floor = fresh, claims, steps, opts.Floor
	done, err := r.commit(d, handles)
	done.State, done.UnsettledCleanup = res.State, res.UnsettledCleanup
	return done, err
}

// foldersIn counts the steps with a session folder in bucket.
func (r *Reaper) foldersIn(bucket string, steps []StepRef) int {
	n := 0
	for _, ref := range steps {
		if info, err := os.Lstat(filepath.Join(r.sessionsDir, bucket, ref.ID)); err == nil && info.IsDir() {
			n++
		}
	}
	return n
}

// abandon closes an entry that recorded only claim stages, freeing them; an entry with no row is left alone.
func (r *Reaper) abandon(name string) {
	var rep SettleReport
	if err := r.settleEntry(name, &rep); err != nil {
		slog.Warn("run retention: a refused removal's claim stages could not be closed; the next pass retries them", "entry", name, "error", err)
	}
}

// locateRun answers the run's state directories, or ErrRunRemoved or ErrRunAbsent when none holds it.
func (r *Reaper) locateRun(workflowID string) ([]runLoc, error) {
	if r == nil {
		return nil, ErrRunAbsent
	}
	if !ids.ValidChatID(workflowID) {
		return nil, fmt.Errorf("kirosession: %q is not a workflow id", workflowID)
	}
	locs, err := r.locate(workflowID)
	switch {
	case err != nil:
		return nil, err
	case len(locs) > 0:
		return locs, nil
	}
	switch r.Resolve(workflowID) {
	case PresenceRemoved:
		return nil, ErrRunRemoved
	case PresenceUnknown:
		return nil, &PathError{Err: ErrRunUnproved, Path: workflowID, Why: "a file that is not a run folder holds its name"}
	}
	return nil, ErrRunAbsent
}

// claimAll claims every owned location in order under removeMu, after the authority and the journal check.
func (r *Reaper) claimAll(entry string, owned []ownedLoc) ([]locHandle, []*heldClaim, error) {
	r.removeMu.Lock()
	defer r.removeMu.Unlock()
	if err := r.authority(r.workDirs()...); err != nil {
		return nil, nil, err
	}
	if err := r.journal.Err(); err != nil {
		return nil, nil, err
	}
	handles, err := r.locHandles(owned)
	if err != nil {
		return handles, nil, err
	}
	claims := make([]*heldClaim, 0, len(owned))
	for i := range owned {
		if r.hook != nil {
			r.hook(stageClaiming)
		}
		wf, err := openDirAt(handles[i].dir, owned[i].state.WorkflowID)
		if err != nil {
			return handles, claims, fmt.Errorf("%w: %s moved: %w", ErrRunOwned, owned[i].dir, err)
		}
		c, err := r.takeClaim(entry, handles[i], wf)
		if err != nil {
			wf.close()
			return handles, claims, err
		}
		claims = append(claims, c)
		if r.hook != nil {
			r.hook(stageClaimed)
		}
	}
	return handles, claims, nil
}

// checkClaimed re-reads every owned location under its claim, refuses when the claim changed or the location no
// longer proves itself this workspace's, re-judges them, runs the caller's keep set on each fresh state, and answers the step ids to remove.
func (r *Reaper) checkClaimed(owned []ownedLoc, claims []*heldClaim, endedBefore R, opts RemoveOptions) (RunRemoval, []ownedLoc, []StepRef, error) {
	fresh := make([]ownedLoc, 0, len(owned))
	for i := range owned {
		if err := claims[i].holds(); err != nil {
			return RunRemoval{}, nil, nil, fmt.Errorf("%w: its claim changed: %w", ErrRunOwned, err)
		}
		o, class, err := r.classifyLoc(owned[i].runLoc)
		switch class {
		case classForeign:
			return RunRemoval{}, nil, nil, &PathError{Err: ErrRunAmbiguous, Path: owned[i].dir, Why: "its workspace changed under the claim"}
		case classDoubtful:
			return RunRemoval{}, nil, nil, err
		}
		fresh = append(fresh, o)
	}
	unsettled, err := r.judge(fresh, endedBefore, opts.SettleBound, true)
	if err != nil {
		return RunRemoval{}, nil, nil, err
	}
	if opts.Keep != nil {
		for i := range fresh {
			if why, until := opts.Keep(fresh[i].state); why != "" {
				return RunRemoval{}, nil, nil, &KeptError{Why: why, Until: until}
			}
		}
	}
	steps, err := r.removableSteps(fresh, opts.Held)
	if err != nil {
		return RunRemoval{}, nil, nil, err
	}
	if r.anyResident(steps) {
		return RunRemoval{}, nil, nil, ErrStepResident
	}
	return RunRemoval{State: fresh[0].state, UnsettledCleanup: unsettled}, fresh, steps, nil
}

// locClass is one location's ownership: proved this workspace's, another workspace's, or neither.
type locClass int

const (
	classOwned locClass = iota
	classForeign
	classDoubtful
)

// classify judges every location's ownership before any answer: a doubtful one refuses the whole removal with its
// PathError, and with none owned the answer is ErrRunForeign. The counts are set on every answer.
func (r *Reaper) classify(locs []runLoc) (owned []ownedLoc, counts RunRemoval, err error) {
	var refusal error
	for _, loc := range locs {
		o, class, cErr := r.classifyLoc(loc)
		switch class {
		case classForeign:
			counts.Foreign++
		case classDoubtful:
			counts.Unproved++
			if refusal == nil {
				refusal = cErr
			}
		default:
			owned = append(owned, o)
		}
	}
	switch {
	case refusal != nil:
		return nil, counts, refusal
	case len(owned) == 0:
		return nil, counts, ErrRunForeign
	}
	return owned, counts, nil
}

// classifyLoc reads loc's state and answers its class; a doubtful location's error is its PathError.
func (r *Reaper) classifyLoc(loc runLoc) (ownedLoc, locClass, error) {
	s, mod, data, err := readState(loc.dir)
	if err != nil {
		return ownedLoc{}, classDoubtful, err
	}
	o := ownedLoc{runLoc: loc, state: s, mod: mod, data: data}
	var why string
	switch {
	case s.workspace == memberString && filepath.IsAbs(s.workspacePath) &&
		filepath.Clean(s.workspacePath) != r.workspaceRoot:
		return ownedLoc{}, classForeign, nil
	case s.workspace == memberString && !filepath.IsAbs(s.workspacePath), s.workspace == memberOther:
		why = "its workspacePath is not an absolute path"
	case loc.bucket != "" && s.workspace == memberAbsent:
		why = "it records no workspacePath"
	case loc.bucket == "" && !r.launchedHere(s.ParentSessionID):
		why = "it names no launching session in this kiro-cli home"
	default:
		return o, classOwned, nil
	}
	return ownedLoc{}, classDoubtful, &PathError{Err: ErrRunAmbiguous, Path: loc.dir, Why: why}
}

// launchedHere reports whether id names a session folder in one of this home's buckets: a legacy work-dir run's
// only proof of its home, since a work dir can be shared by installations with separate homes.
func (r *Reaper) launchedHere(id string) bool {
	if !validSessionID(id) {
		return false
	}
	return slices.ContainsFunc(sessionDirs(r.sessionsDir, id), func(d string) bool {
		info, err := os.Lstat(d)
		return err == nil && info.IsDir()
	})
}

// locate answers the run's state directories, bucket ones first.
func (r *Reaper) locate(workflowID string) (locs []runLoc, err error) {
	bases, err := r.runStateBases()
	if err != nil {
		return nil, err
	}
	for _, base := range bases {
		path := filepath.Join(base, workflowID)
		info, lErr := os.Lstat(path)
		switch {
		case errors.Is(lErr, fs.ErrNotExist):
			continue
		case lErr != nil:
			return nil, fmt.Errorf("reading %s: %w", path, lErr)
		}
		if info.IsDir() {
			locs = append(locs, runLoc{dir: path, bucket: r.bucketOf(base)})
		}
	}
	return locs, nil
}

// bucketOf answers the bucket name of a runs directory runStateBases listed, empty for the workspace's own.
func (r *Reaper) bucketOf(base string) string {
	bucketDir := filepath.Dir(base)
	if filepath.Dir(bucketDir) != filepath.Clean(r.sessionsDir) {
		return ""
	}
	return filepath.Base(bucketDir)
}

// judge applies the finished and released tests to every owned location; the first that fails answers. With
// ownClaim, each location's run.claim is the caller's own and is not read.
func (r *Reaper) judge(owned []ownedLoc, endedBefore, settleBound R, ownClaim bool) (unsettled bool, err error) {
	now := time.Now()
	for i := range owned {
		if !FinishedStatus(owned[i].state.Status) {
			return false, fmt.Errorf("%w: status %q", ErrRunNotFinished, owned[i].state.Status)
		}
		if err := r.endOf(&owned[i], endedBefore, settleBound); err != nil {
			return false, err
		}
		u, err := judgeLoc(&owned[i], endedBefore, settleBound, now, ownClaim)
		if err != nil {
			return false, err
		}
		unsettled = unsettled || u
	}
	return unsettled, nil
}

// endOf records a finished location's read in the end ledger and sets its state's end. A bound of AnyEnd needs no
// end, so a person's delete never waits for the clock; any other refuses while the clock or the end is unknown.
func (r *Reaper) endOf(loc *ownedLoc, endedBefore, settleBound R) error {
	needEnd := endedBefore != AnyEnd || (settleBound != 0 && settleBound != AnyEnd)
	end, pc, err := r.ledger.Observe(LocationRead{Key: loc.dir, State: &loc.state, Mtime: loc.mod})
	switch {
	case err != nil && !needEnd:
		return nil
	case errors.Is(err, ErrClockUnknown):
		return &KeptError{Why: "clock"}
	case err != nil:
		return err
	case end.Pending && needEnd:
		return &KeptError{Why: "end unknown until the clock is trusted", Until: pc.TrustedAt}
	}
	loc.state.EndedAt, loc.state.EndPending = end.R, end.Pending
	return nil
}

func judgeLoc(loc *ownedLoc, endedBefore, settleBound R, now time.Time, ownClaim bool) (unsettled bool, err error) {
	s := &loc.state
	if endedBefore != AnyEnd && s.EndedAt >= endedBefore {
		return false, fmt.Errorf("%w: it ended at R %d", ErrRunNotFinished, s.EndedAt)
	}
	if ownerLive(filepath.Join(loc.dir, runBeatName), now) {
		return false, fmt.Errorf("%w: a live run.beat", ErrRunOwned)
	}
	if !ownClaim && claimLive(filepath.Join(loc.dir, runClaimName), now) {
		return false, fmt.Errorf("%w: a live run.claim", ErrRunOwned)
	}
	switch cleanupSettledFor(loc.dir, s, loc.mod) {
	case cleanupUnreadable:
		return false, fmt.Errorf("%w: its checkpoint cleanup cannot be read", ErrRunOwned)
	case cleanupPending:
		if settleBound == 0 || (settleBound != AnyEnd && (s.EndPending || s.EndedAt >= settleBound)) {
			return false, fmt.Errorf("%w: its checkpoint cleanup is not settled", ErrRunOwned)
		}
		return true, nil
	}
	return false, nil
}

// readState reads and decodes a run dir's state. A missing, unreadable or undecodable file answers ErrRunUnproved,
// since an unidentified directory is uncertainty, never absence.
func readState(dir string) (s RunState, mod time.Time, data []byte, err error) {
	path := filepath.Join(dir, runStateFileName)
	info, err := os.Stat(path)
	if err == nil {
		data, err = os.ReadFile(path)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return RunState{}, time.Time{}, nil, &PathError{Err: ErrRunUnproved, Path: dir, Why: "no state file"}
	}
	if err != nil {
		return RunState{}, time.Time{}, nil, &PathError{Err: ErrRunUnproved, Path: dir, Why: err.Error()}
	}
	s, ok := decodeRunState(data)
	if !ok {
		return RunState{}, time.Time{}, nil, &PathError{Err: ErrRunUnproved, Path: dir, Why: "its state does not decode"}
	}
	s.WorkflowID = filepath.Base(dir)
	return s, info.ModTime(), data, nil
}

// removableSteps answers the owned locations' step session ids, each with the indexes of the locations naming it:
// each one's sessions.json and every sessionId in its state's root tree, minus every location's launching session,
// held ids, and any id another run directory on disk names as its parent.
func (r *Reaper) removableSteps(owned []ownedLoc, held map[string]struct{}) ([]StepRef, error) {
	locs := map[string][]int{}
	launchers := map[string]struct{}{}
	moving := map[string]struct{}{}
	for i := range owned {
		loc := &owned[i]
		set := map[string]struct{}{}
		for _, id := range sessionsListIDs(loc.dir) {
			set[id] = struct{}{}
		}
		var m map[string]any
		if json.Unmarshal(loc.data, &m) == nil {
			collectSessionIDs(m[stateRootKey], set)
		}
		for id := range set {
			locs[id] = append(locs[id], i)
		}
		launchers[loc.state.ParentSessionID] = struct{}{}
		moving[loc.dir] = struct{}{}
	}
	for id := range locs {
		_, launcher := launchers[id]
		_, h := held[id]
		if !validSessionID(id) || launcher || h {
			delete(locs, id)
		}
	}
	if len(locs) == 0 {
		return nil, nil
	}
	parents, err := r.parentsNaming(moving)
	if err != nil {
		return nil, err
	}
	for id := range parents {
		delete(locs, id)
	}
	out := make([]StepRef, 0, len(locs))
	for _, id := range slices.Sorted(maps.Keys(locs)) {
		out = append(out, StepRef{ID: id, Locs: locs[id]})
	}
	return out, nil
}

// sessionsListIDs reads a run's sessions.json. Absent names none; unreadable or undecodable names none with a WARN,
// leaving the state tree's ids, as KAS's own reader does.
func sessionsListIDs(runDir string) []string {
	out, err := readSessionsList(runDir)
	if err != nil {
		slog.Warn("kirosession: a run's sessions.json cannot be read; using its state's step ids", "error", err)
		return nil
	}
	return out
}

// readSessionsList answers the session ids a run's sessions.json lists; absent lists none.
func readSessionsList(runDir string) ([]string, error) {
	path := filepath.Join(runDir, sessionsListName)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var list struct {
		Sessions []struct {
			SessionID string `json:"sessionId"`
		} `json:"sessions"`
	}
	if err == nil {
		err = json.Unmarshal(data, &list)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	out := make([]string, 0, len(list.Sessions))
	for _, e := range list.Sessions {
		out = append(out, e.SessionID)
	}
	return out, nil
}

func collectSessionIDs(v any, into map[string]struct{}) {
	switch n := v.(type) {
	case map[string]any:
		for k, child := range n {
			if id, ok := child.(string); ok && k == stepSessionKey {
				into[id] = struct{}{}
				continue
			}
			collectSessionIDs(child, into)
		}
	case []any:
		for _, child := range n {
			collectSessionIDs(child, into)
		}
	}
}

// parentsNaming answers every value of a stateParentKey member anywhere in a run state file outside the except dirs: a
// superset of the runs' launching sessions, found without decoding each state whole. A state that cannot be read is
// an error.
func (r *Reaper) parentsNaming(except map[string]struct{}) (map[string]struct{}, error) {
	r.parentsMu.Lock()
	defer r.parentsMu.Unlock()
	out := map[string]struct{}{}
	seen := map[string]stateParents{}
	err := r.eachRunState(func(_, dir string) error {
		path := filepath.Join(dir, runStateFileName)
		sp, found, err := r.stateParentsOf(path)
		if err != nil || !found {
			return err
		}
		seen[path] = sp
		if _, moving := except[dir]; !moving {
			for _, id := range sp.ids {
				out[id] = struct{}{}
			}
		}
		return nil
	})
	if err == nil {
		r.parents = seen
	}
	return out, err
}

// stateParents is one state file's parent ids as read at its stamp. A racy stamp cannot vouch for the content.
type stateParents struct {
	ids   []string
	stamp stateStamp
	racy  bool
}

// stampSettle is how long before a read a state file's ctime must be for its stamp to vouch for the content: a
// rewrite inside one timestamp tick keeps the stamp, and a tick is a jiffy on ext4 and ZFS, up to 2 s elsewhere
// (git's racy-index rule, https://git-scm.com/docs/racy-git).
const stampSettle = 2 * time.Second

// statState is a seam so a test can hold a stamp across a rewrite, as a rewrite inside one tick does.
var statState = statStamp

// stateStamp is what a rewrite of a state file changes: a replacement by rename moves the inode, and a write in
// place moves the ctime even when it keeps the size and puts the mtime back.
type stateStamp struct {
	dev, ino         uint64
	size             int64
	mtimeNs, ctimeNs int64
}

func statStamp(path string) (stateStamp, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(unix.AT_FDCWD, path, &st, 0); err != nil {
		return stateStamp{}, &fs.PathError{Op: "stat", Path: path, Err: err}
	}
	return stateStamp{
		dev: uint64(st.Dev), ino: st.Ino, size: st.Size, //nolint:unconvert // Stat_t.Dev's width differs between architectures.
		mtimeNs: st.Mtim.Nano(), ctimeNs: st.Ctim.Nano(),
	}, nil
}

// stateParentsOf answers path's parent ids from the cache while its stamp is unchanged and settled, else from a
// fresh read. The stat comes before the read, so a write between them leaves a stamp older than the content, which
// re-reads next time.
func (r *Reaper) stateParentsOf(path string) (sp stateParents, found bool, err error) {
	at := time.Now()
	stamp, err := statState(path)
	if errors.Is(err, fs.ErrNotExist) {
		return stateParents{}, false, nil
	}
	if err != nil {
		return stateParents{}, false, fmt.Errorf("reading run state %s: %w", path, err)
	}
	if c, ok := r.parents[path]; ok && !c.racy && c.stamp == stamp {
		return c, true, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return stateParents{}, false, nil
	}
	if err != nil {
		return stateParents{}, false, fmt.Errorf("reading run state %s: %w", path, err)
	}
	racy := stamp.ctimeNs > at.Add(-stampSettle).UnixNano()
	return stateParents{ids: parentIDs(data), stamp: stamp, racy: racy}, true, nil
}

// parentIDs answers every string value of a stateParentKey member at any depth of a state, decoded as KAS's JSON
// reader decodes it, so an escaped id names the same session. A state that does not decode keeps the plain values
// a byte scan finds: no verb can load it, but a torn read must not free its launcher.
func parentIDs(data []byte) []string {
	var v any
	if json.Unmarshal(data, &v) != nil {
		return scanParentIDs(data)
	}
	var found []string
	var walk func(any)
	walk = func(v any) {
		switch n := v.(type) {
		case map[string]any:
			for k, child := range n {
				if id, ok := child.(string); ok && k == stateParentKey {
					found = append(found, id)
					continue
				}
				walk(child)
			}
		case []any:
			for _, child := range n {
				walk(child)
			}
		}
	}
	walk(v)
	return found
}

func scanParentIDs(data []byte) []string {
	var found []string
	key := []byte(`"` + stateParentKey + `"`)
	for rest := data; ; {
		i := bytes.Index(rest, key)
		if i < 0 {
			return found
		}
		rest = rest[i+len(key):]
		if id, ok := stringValue(rest); ok {
			found = append(found, id)
		}
	}
}

// stringValue reads `: "<value>"` at the start of b, the value holding no escape.
func stringValue(b []byte) (string, bool) {
	b = bytes.TrimLeft(b, " \t\r\n")
	b, ok := bytes.CutPrefix(b, []byte(":"))
	if !ok {
		return "", false
	}
	b, ok = bytes.CutPrefix(bytes.TrimLeft(b, " \t\r\n"), []byte(`"`))
	if !ok {
		return "", false
	}
	end := bytes.IndexAny(b, `"\`)
	if end < 0 || b[end] != '"' {
		return "", false
	}
	return string(b[:end]), true
}

// anyResident reports whether a step session holds a live lease (KAS's session-leases/<id>.lease).
func (r *Reaper) anyResident(steps []StepRef) bool {
	leases := filepath.Join(filepath.Dir(r.sessionsDir), leasesDirName)
	now := time.Now()
	return slices.ContainsFunc(steps, func(s StepRef) bool {
		return ownerLive(filepath.Join(leases, s.ID+leaseFileSuffix), now)
	})
}
