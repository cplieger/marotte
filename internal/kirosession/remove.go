package kirosession

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/marotte/internal/ids"
)

const (
	trashDirName     = "marotte-trash"
	removingPrefix   = ".removing-"
	tombstonePrefix  = "marotte removed this run at "
	stepsDirName     = "steps"
	sessionsListName = "sessions.json"
	stateRootKey     = "root"
	stepSessionKey   = "sessionId"

	// runTombstoneTTL is the least time a removed bucket run's tombstone stands: far past the longest KAS stall
	// measured (95 minutes), so a load that read the state before the removal cannot write it back after. It also
	// stands while the engine process that may hold the run in memory runs (FinishRemovals' engineStart): KAS answers
	// inspect and resume from memory for a run it loaded before the removal.
	runTombstoneTTL = 24 * time.Hour
	// runClaimBudget bounds how long a removal holds KAS's run.claim before its run dir's rename: under claimTTL,
	// after which KAS would take the claim over mid-removal.
	runClaimBudget = 20 * time.Second
)

// removalStage names a point inside a removal where a test hook runs.
type removalStage int

const (
	// stageEntryMade: a trash entry exists and is registered, and nothing is renamed into it yet.
	stageEntryMade removalStage = iota
	// stageRunMoved: a bucket run dir is in the trash and its tombstone is not written yet.
	stageRunMoved
	// stageFolderMoved: trashFolder's folder is in its entry and not deleted yet.
	stageFolderMoved
	// stageClaimed: the removal holds run.claim.
	stageClaimed
	// stageStepFound: a step folder was found and is not moved yet.
	stageStepFound
	// stageTombstoneFound: an expired tombstone was found and is not removed yet.
	stageTombstoneFound
)

var (
	// ErrRunAbsent means no directory holds the run's state, and no tombstone of marotte's stands for it.
	ErrRunAbsent = errors.New("kirosession: the run has no state on disk")
	// ErrRunRemoved means marotte removed the run and its tombstone still stands, so KAS answers its verbs with errors
	// rather than not-found. A caller treats it as gone.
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
	// ErrRunReclaimed means the engine re-created the run dir while it was being removed, and the removal restored it.
	ErrRunReclaimed = errors.New("kirosession: the engine re-created the run while it was being removed")
	// ErrRunForeign means every copy of the run belongs to another workspace; nothing was touched.
	ErrRunForeign = errors.New("kirosession: the run belongs to another workspace")
	// ErrRunAmbiguous means a copy of the run cannot be proved this workspace's; errors.As a *PathError for which.
	ErrRunAmbiguous = errors.New("kirosession: a copy of the run cannot be proved this workspace's")
	// ErrRunUnproved means a copy of the run cannot be read as a run; errors.As a *PathError for which.
	ErrRunUnproved = errors.New("kirosession: a copy of the run cannot be read")
)

// PathError is ErrRunAmbiguous or ErrRunUnproved for the copy at Path.
type PathError struct {
	Err  error
	Path string
	Why  string
}

func (e *PathError) Error() string { return e.Err.Error() + ": " + e.Path + ": " + e.Why }

func (e *PathError) Unwrap() error { return e.Err }

// KeptError is RemoveOptions.Keep's answer: Why names the keep, Until is when it lapses by itself (zero: never).
type KeptError struct {
	Until time.Time
	Why   string
}

func (e *KeptError) Error() string { return ErrRunKept.Error() + ": " + e.Why }

// Is makes errors.Is(err, ErrRunKept) true.
func (e *KeptError) Is(target error) bool { return target == ErrRunKept }

// RemoveOptions are a removal's caller-owned checks.
type RemoveOptions struct {
	// SettleBound: an unsettled checkpoint cleanup stops keeping a run whose end is before it. Zero never lets it go.
	SettleBound time.Time
	// Held are session ids a chat's chain holds; none of them is removed as a step.
	Held map[string]struct{}
	// Keep runs on the fresh state under the claim; a non-empty why keeps the run. Nil keeps nothing.
	Keep func(RunState) (why string, until time.Time)
}

// RunRemoval is what one removal did.
type RunRemoval struct {
	// State is the fresh state the removal judged.
	State RunState
	// Steps counts the step folders moved out of the buckets, StepFailures those it could not move.
	Steps, StepFailures int
	// Foreign and Unproved count the copies left as another workspace's and as unprovable; set on every answer
	// after the run was located.
	Foreign, Unproved int
	// UnsettledCleanup: the checkpoint cleanup never settled and SettleBound let the run go anyway.
	UnsettledCleanup bool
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

// RemoveFinishedRun removes a finished run that ended before endedBefore, on disk: its run dir first, so KAS stops
// listing it in one rename, then its step folders, each renamed into marotte's trash before it is deleted. It
// holds KAS's run.claim from its checks to the run dir's rename, re-reads the state under it, and answers an Err*
// sentinel for every run it keeps. The run's launching session, ids in opts.Held and ids another run names as its
// parent are never removed.
func (r *Reaper) RemoveFinishedRun(workflowID string, endedBefore time.Time, opts RemoveOptions) (RunRemoval, error) {
	return r.remove(workflowID, endedBefore, opts, true)
}

// TrimRunSteps removes a finished run's step folders by RemoveFinishedRun's checks and leaves its run dir, so the
// run keeps its status, result and timeline.
func (r *Reaper) TrimRunSteps(workflowID string, endedBefore time.Time, opts RemoveOptions) (RunRemoval, error) {
	return r.remove(workflowID, endedBefore, opts, false)
}

func (r *Reaper) remove(workflowID string, endedBefore time.Time, opts RemoveOptions, whole bool) (RunRemoval, error) {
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
	claims, err := r.claimAll(owned)
	if err != nil {
		return counts, err
	}
	defer releaseAll(claims)
	res, steps, err := r.checkClaimed(owned, endedBefore, opts)
	res.Foreign, res.Unproved = counts.Foreign, counts.Unproved
	if err != nil {
		return counts, err
	}
	entry, err := r.newEntry(workflowID)
	if err != nil {
		return counts, err
	}
	defer r.dropEntry(entry)
	var removing []string
	if whole {
		if time.Since(claims[0].at) > runClaimBudget {
			return counts, fmt.Errorf("%w: the checks outlasted the claim budget", ErrRunOwned)
		}
		removing, err = r.moveRunDirs(workflowID, owned, claims, entry)
		if err != nil {
			return counts, err
		}
	}
	res.Steps, res.StepFailures = r.moveSteps(workflowID, steps, entry)
	for _, p := range removing {
		if rmErr := os.RemoveAll(p); rmErr != nil {
			slog.Warn("kirosession: remove a run dir being removed", "path", p, "error", rmErr)
		}
	}
	return res, nil
}

// locateRun answers the run's state directories, or ErrRunRemoved or ErrRunAbsent when none holds it.
func (r *Reaper) locateRun(workflowID string) ([]runLoc, error) {
	if r == nil {
		return nil, ErrRunAbsent
	}
	if !ids.ValidChatID(workflowID) {
		return nil, fmt.Errorf("kirosession: %q is not a workflow id", workflowID)
	}
	locs, tombstoned, err := r.locate(workflowID)
	switch {
	case err != nil:
		return nil, err
	case len(locs) > 0:
		return locs, nil
	case tombstoned:
		return nil, ErrRunRemoved
	}
	return nil, ErrRunAbsent
}

// heldClaim is a run.claim the removal took; release puts it down unless the run dir's rename carried it away.
type heldClaim struct {
	at         time.Time
	dir, token string
	held       bool
}

func (r *Reaper) claim(dir string) (*heldClaim, error) {
	token, err := takeClaim(dir)
	if err != nil {
		return nil, err
	}
	if r.hook != nil {
		r.hook(stageClaimed)
	}
	return &heldClaim{at: time.Now(), dir: dir, token: token, held: true}, nil
}

func (c *heldClaim) release() {
	if c.held {
		releaseClaim(c.dir, c.token)
	}
}

// claimAll claims every owned location in order; on a refusal it puts down the claims already taken.
func (r *Reaper) claimAll(owned []ownedLoc) ([]*heldClaim, error) {
	claims := make([]*heldClaim, 0, len(owned))
	for i := range owned {
		c, err := r.claim(owned[i].dir)
		if err != nil {
			releaseAll(claims)
			return nil, err
		}
		claims = append(claims, c)
	}
	return claims, nil
}

func releaseAll(claims []*heldClaim) {
	for _, c := range claims {
		c.release()
	}
}

// checkClaimed re-reads every owned location under its claim, refuses when one no longer proves itself this
// workspace's, re-judges them, runs the caller's keep set on each fresh state, and answers the step ids to remove.
func (r *Reaper) checkClaimed(owned []ownedLoc, endedBefore time.Time, opts RemoveOptions) (RunRemoval, []string, error) {
	fresh := make([]ownedLoc, 0, len(owned))
	for i := range owned {
		o, class, err := r.classifyLoc(owned[i].runLoc)
		switch class {
		case classForeign:
			return RunRemoval{}, nil, &PathError{Err: ErrRunAmbiguous, Path: owned[i].dir, Why: "its workspace changed under the claim"}
		case classDoubtful:
			return RunRemoval{}, nil, err
		}
		fresh = append(fresh, o)
	}
	unsettled, err := r.judge(fresh, endedBefore, opts.SettleBound, true)
	if err != nil {
		return RunRemoval{}, nil, err
	}
	if opts.Keep != nil {
		for i := range fresh {
			if why, until := opts.Keep(fresh[i].state); why != "" {
				return RunRemoval{}, nil, &KeptError{Why: why, Until: until}
			}
		}
	}
	steps, err := r.removableSteps(fresh, opts.Held)
	if err != nil {
		return RunRemoval{}, nil, err
	}
	if r.anyResident(steps) {
		return RunRemoval{}, nil, ErrStepResident
	}
	return RunRemoval{State: fresh[0].state, UnsettledCleanup: unsettled}, steps, nil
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

// locate answers the run's state directories, bucket ones first, and whether a bucket holds its tombstone.
func (r *Reaper) locate(workflowID string) (locs []runLoc, tombstoned bool, err error) {
	bases, err := r.runStateBases()
	if err != nil {
		return nil, false, err
	}
	for _, base := range bases {
		path := filepath.Join(base, workflowID)
		info, lErr := os.Lstat(path)
		switch {
		case errors.Is(lErr, fs.ErrNotExist):
			continue
		case lErr != nil:
			return nil, false, fmt.Errorf("reading %s: %w", path, lErr)
		}
		bucket := r.bucketOf(base)
		switch {
		case info.IsDir():
			locs = append(locs, runLoc{dir: path, bucket: bucket})
		case bucket != "" && isTombstone(path):
			tombstoned = true
		}
	}
	return locs, tombstoned, nil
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
func (r *Reaper) judge(owned []ownedLoc, endedBefore, settleBound time.Time, ownClaim bool) (unsettled bool, err error) {
	now := time.Now()
	for i := range owned {
		u, err := judgeLoc(&owned[i], endedBefore, settleBound, now, ownClaim)
		if err != nil {
			return false, err
		}
		unsettled = unsettled || u
	}
	return unsettled, nil
}

func judgeLoc(loc *ownedLoc, endedBefore, settleBound, now time.Time, ownClaim bool) (unsettled bool, err error) {
	s := &loc.state
	if !FinishedStatus(s.Status) {
		return false, fmt.Errorf("%w: status %q", ErrRunNotFinished, s.Status)
	}
	if !s.EndedAt.Before(endedBefore) {
		return false, fmt.Errorf("%w: it ended at %s", ErrRunNotFinished, s.EndedAt.Format(time.RFC3339))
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
		if settleBound.IsZero() || !s.EndedAt.Before(settleBound) {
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
	s.EndedAt = laterOf(s.EndedAt, info.ModTime())
	return s, info.ModTime(), data, nil
}

// takeClaim creates dir's run.claim exclusively, as KAS's claimMarker does: a held claim refuses every KAS
// mutation of the run from any client (retry, resume, update, delete, settlement). A claim younger than claimTTL
// answers ErrRunOwned; an older one is taken over by KAS's own rename-then-delete.
func takeClaim(dir string) (token string, err error) {
	var raw [16]byte
	if _, rErr := rand.Read(raw[:]); rErr != nil {
		return "", rErr
	}
	token = hex.EncodeToString(raw[:])
	stamp, err := json.Marshal(map[string]any{
		"v": 1, "pid": os.Getpid(), "hostId": hostID(), "owner": "marotte", "leaseToken": token,
	})
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, runClaimName)
	for attempt := range 2 {
		err = writeExclusive(path, stamp)
		if !errors.Is(err, fs.ErrExist) {
			return token, err
		}
		if attempt > 0 || claimLive(path, time.Now()) {
			break
		}
		stale := path + "." + token
		if rErr := os.Rename(path, stale); rErr == nil {
			_ = os.Remove(stale)
		}
	}
	return "", fmt.Errorf("%w: a live run.claim", ErrRunOwned)
}

func writeExclusive(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, wErr := f.Write(data)
	if cErr := f.Close(); wErr == nil {
		wErr = cErr
	}
	if wErr != nil {
		_ = os.Remove(path)
	}
	return wErr
}

// releaseClaim releases dir's run.claim as KAS does: rename it aside, delete it only while it still carries token,
// and put back a claim another process took over meanwhile.
func releaseClaim(dir, token string) {
	path := filepath.Join(dir, runClaimName)
	aside := path + ".release." + token
	if err := os.Rename(path, aside); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("kirosession: release a run claim", "path", path, "error", err)
		}
		return
	}
	var st struct {
		LeaseToken string `json:"leaseToken"`
	}
	if data, err := os.ReadFile(aside); err == nil && json.Unmarshal(data, &st) == nil && st.LeaseToken == token {
		_ = os.Remove(aside)
		return
	}
	if err := os.Rename(aside, path); err != nil {
		slog.Warn("kirosession: restore another process's run claim", "path", path, "error", err)
	}
}

// removableSteps answers the owned locations' step session ids: each one's sessions.json and every sessionId in its
// state's root tree, minus every location's launching session, held ids, and any id another run directory on disk
// names as its parent.
func (r *Reaper) removableSteps(owned []ownedLoc, held map[string]struct{}) ([]string, error) {
	set := map[string]struct{}{}
	launchers := map[string]struct{}{}
	moving := map[string]struct{}{}
	for i := range owned {
		loc := &owned[i]
		for _, id := range sessionsListIDs(loc.dir) {
			set[id] = struct{}{}
		}
		var m map[string]any
		if json.Unmarshal(loc.data, &m) == nil {
			collectSessionIDs(m[stateRootKey], set)
		}
		launchers[loc.state.ParentSessionID] = struct{}{}
		moving[loc.dir] = struct{}{}
	}
	for id := range set {
		_, launcher := launchers[id]
		_, h := held[id]
		if !validSessionID(id) || launcher || h {
			delete(set, id)
		}
	}
	if len(set) == 0 {
		return nil, nil
	}
	parents, err := r.parentsNaming(moving)
	if err != nil {
		return nil, err
	}
	for id := range parents {
		delete(set, id)
	}
	return slices.Sorted(maps.Keys(set)), nil
}

// sessionsListIDs reads a run's sessions.json. Absent names none; unreadable or undecodable names none with a WARN,
// leaving the state tree's ids, as KAS's own reader does.
func sessionsListIDs(runDir string) []string {
	path := filepath.Join(runDir, sessionsListName)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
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
		slog.Warn("kirosession: a run's sessions.json cannot be read; using its state's step ids", "path", path, "error", err)
		return nil
	}
	out := make([]string, 0, len(list.Sessions))
	for _, e := range list.Sessions {
		out = append(out, e.SessionID)
	}
	return out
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

// stateParents is one state file's parent ids as read at its size and mtime.
type stateParents struct {
	mod  time.Time
	ids  []string
	size int64
}

// stateParentsOf answers path's parent ids from the cache while its stamp is unchanged, else from a fresh read. The
// stat comes before the read, so a write between them leaves a stamp older than the content, which re-reads next time.
func (r *Reaper) stateParentsOf(path string) (sp stateParents, found bool, err error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return stateParents{}, false, nil
	}
	if err != nil {
		return stateParents{}, false, fmt.Errorf("reading run state %s: %w", path, err)
	}
	if c, ok := r.parents[path]; ok && c.size == info.Size() && c.mod.Equal(info.ModTime()) {
		return c, true, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return stateParents{}, false, nil
	}
	if err != nil {
		return stateParents{}, false, fmt.Errorf("reading run state %s: %w", path, err)
	}
	sp = stateParents{mod: info.ModTime(), size: info.Size()}
	key := []byte(`"` + stateParentKey + `"`)
	for rest := data; ; {
		i := bytes.Index(rest, key)
		if i < 0 {
			break
		}
		rest = rest[i+len(key):]
		if id, ok := stringValue(rest); ok {
			sp.ids = append(sp.ids, id)
		}
	}
	return sp, true, nil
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
func (r *Reaper) anyResident(steps []string) bool {
	leases := filepath.Join(filepath.Dir(r.sessionsDir), leasesDirName)
	now := time.Now()
	return slices.ContainsFunc(steps, func(id string) bool {
		return ownerLive(filepath.Join(leases, id+leaseFileSuffix), now)
	})
}

// trashEntry is one removal's directory under marotte-trash.
type trashEntry struct {
	name, path string
}

func (r *Reaper) trashDir() string {
	return filepath.Join(filepath.Dir(r.sessionsDir), trashDirName)
}

// newEntry registers then makes a fresh trash entry named for prefix. Registration comes first so FinishRemovals
// never deletes an entry a removal is filling.
func (r *Reaper) newEntry(prefix string) (trashEntry, error) {
	trash := r.trashDir()
	if err := os.MkdirAll(trash, 0o700); err != nil {
		return trashEntry{}, err
	}
	for n := 0; ; n++ {
		name := prefix + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
		if n > 0 {
			name += "-" + strconv.Itoa(n)
		}
		r.mu.Lock()
		_, taken := r.inFlight[name]
		if !taken {
			r.inFlight[name] = struct{}{}
		}
		r.mu.Unlock()
		if taken {
			continue
		}
		e := trashEntry{name: name, path: filepath.Join(trash, name)}
		err := os.Mkdir(e.path, 0o700)
		if err == nil {
			if r.hook != nil {
				r.hook(stageEntryMade)
			}
			return e, nil
		}
		r.unregister(name)
		if !errors.Is(err, fs.ErrExist) {
			return trashEntry{}, err
		}
	}
}

func (r *Reaper) unregister(name string) {
	r.mu.Lock()
	delete(r.inFlight, name)
	r.mu.Unlock()
}

// dropEntry deletes a trash entry and unregisters it; one it cannot delete is left for FinishRemovals.
func (r *Reaper) dropEntry(e trashEntry) {
	if err := os.RemoveAll(e.path); err != nil {
		slog.Warn("kirosession: remove a trash entry; the next pass finishes it", "path", e.path, "error", err)
	}
	r.unregister(e.name)
}

// trashFolder moves path out of its bucket into a trash entry, then deletes it there. moved is false when path was
// already gone (another remover took it).
func (r *Reaper) trashFolder(path string) (moved bool, err error) {
	e, err := r.newEntry("session-" + filepath.Base(path))
	if err != nil {
		return false, err
	}
	defer r.dropEntry(e)
	if err := os.Rename(path, filepath.Join(e.path, filepath.Base(path))); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if r.hook != nil {
		r.hook(stageFolderMoved)
	}
	return true, nil
}

// moveRunDirs moves each owned dir out of KAS's view: a bucket one into the trash entry, followed by its
// tombstone, a work-dir one to .removing-<id> beside it, answered in removing for the caller to delete. A dir that
// moved carried its claim away, so claims[i] is no longer released.
func (r *Reaper) moveRunDirs(workflowID string, owned []ownedLoc, claims []*heldClaim, e trashEntry) (removing []string, err error) {
	for i := range owned {
		loc := &owned[i]
		if loc.bucket == "" {
			dst := filepath.Join(filepath.Dir(loc.dir), removingPrefix+workflowID)
			if err := os.Rename(loc.dir, dst); err != nil {
				return removing, err
			}
			claims[i].held = false
			removing = append(removing, dst)
			continue
		}
		dst := filepath.Join(e.path, "run-"+loc.bucket)
		if err := os.Rename(loc.dir, dst); err != nil {
			return removing, err
		}
		claims[i].held = false
		if r.hook != nil {
			r.hook(stageRunMoved)
		}
		// A load from disk re-serialises a finished state with mkdir -p and takes no claim; a regular file at the
		// path makes that write, and every later KAS verb on the run, fail at once instead of resurrecting it.
		tErr := writeExclusive(loc.dir, []byte(tombstonePrefix+time.Now().UTC().Format(time.RFC3339)))
		if errors.Is(tErr, fs.ErrExist) {
			restoreRun(dst, loc.dir)
			slog.Warn("run retention: the engine re-created a run while it was being removed; restoring it",
				"workflow_id", workflowID)
			return removing, ErrRunReclaimed
		}
		if tErr != nil {
			slog.Warn("kirosession: write a removed run's tombstone", "path", loc.dir, "error", tErr)
		}
	}
	return removing, nil
}

// restoreRun moves each entry of a trashed run dir back into the run dir the engine re-created, where that name is
// absent, never replacing a file. The removal's own claim stays behind.
func restoreRun(trashed, recreated string) {
	entries, err := os.ReadDir(trashed)
	if err != nil {
		slog.Warn("kirosession: read a trashed run dir to restore it", "path", trashed, "error", err)
		return
	}
	for _, e := range entries {
		if e.Name() == runClaimName {
			continue
		}
		src, dst := filepath.Join(trashed, e.Name()), filepath.Join(recreated, e.Name())
		if _, lErr := os.Lstat(dst); !errors.Is(lErr, fs.ErrNotExist) {
			continue
		}
		if e.IsDir() {
			err = os.Rename(src, dst)
		} else if err = os.Link(src, dst); err == nil {
			err = os.Remove(src)
		}
		if err != nil && !errors.Is(err, fs.ErrExist) {
			slog.Warn("kirosession: restore a file of a re-created run", "path", dst, "error", err)
		}
	}
}

// moveSteps moves every folder of the given step ids whose own record names this workspace and this run into the
// trash entry. A folder another remover took first (ENOENT) is neither moved nor a failure. Sidecars go with the
// last folder of an id.
func (r *Reaper) moveSteps(workflowID string, steps []string, e trashEntry) (moved, failures int) {
	if len(steps) == 0 {
		return 0, 0
	}
	into := filepath.Join(e.path, stepsDirName)
	if err := os.Mkdir(into, 0o700); err != nil {
		slog.Warn("kirosession: make a trash entry's steps dir", "path", into, "error", err)
		return 0, len(steps)
	}
	for _, id := range steps {
		m, f := r.moveStep(workflowID, id, into)
		moved, failures = moved+m, failures+f
		if m > 0 && len(sessionDirs(r.sessionsDir, id)) == 0 {
			r.removeCLISidecars(id)
		}
	}
	return moved, failures
}

func (r *Reaper) moveStep(workflowID, id, into string) (moved, failures int) {
	dirs := sessionDirs(r.sessionsDir, id)
	for _, d := range dirs {
		paths, wf, ok := readSessionRecord(d)
		if !ok || wf != workflowID || !namesRoot(paths, r.workspaceRoot) {
			continue
		}
		if r.hook != nil {
			r.hook(stageStepFound)
		}
		err := os.Rename(d, filepath.Join(into, filepath.Base(filepath.Dir(d))+"-"+id))
		switch {
		case err == nil:
			moved++
		case errors.Is(err, fs.ErrNotExist):
		default:
			failures++
			slog.Warn("kirosession: move a removed run's step folder", "path", d, "error", err)
		}
	}
	return moved, failures
}

// Tombstoned reports whether a bucket holds marotte's tombstone for workflowID, so KAS answers its verbs on that
// run with ENOTDIR or WorkflowSourceUnresolvableError rather than not-found.
func (r *Reaper) Tombstoned(workflowID string) bool {
	if r == nil || !ids.ValidChatID(workflowID) {
		return false
	}
	bases, err := r.runStateBases()
	if err != nil {
		return false
	}
	return slices.ContainsFunc(bases, func(base string) bool {
		return r.bucketOf(base) != "" && isTombstone(filepath.Join(base, workflowID))
	})
}

func isTombstone(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, len(tombstonePrefix))
	n, _ := f.Read(head)
	return string(head[:n]) == tombstonePrefix
}

// FinishRemovals deletes what interrupted removals left: every trash entry and work-dir .removing- dir no removal
// in this process is still working on, and every tombstone older than runTombstoneTTL and written before engineStart,
// when the engine process now running started (zero while none runs: every tombstone stays). It answers how many it
// finished and how many it could not delete.
func (r *Reaper) FinishRemovals(engineStart time.Time) (finished, failures int) {
	if r == nil {
		return 0, 0
	}
	leftovers := r.claimLeftovers()
	for _, p := range leftovers {
		if err := os.RemoveAll(p); err != nil {
			failures++
			slog.Warn("kirosession: finish an interrupted removal", "path", p, "error", err)
		} else {
			finished++
		}
	}
	r.mu.Lock()
	for _, p := range leftovers {
		delete(r.inFlight, leftoverKey(p))
	}
	r.mu.Unlock()
	f, fl := r.removeOldTombstones(engineStart)
	return finished + f, failures + fl
}

func leftoverKey(path string) string { return "leftover:" + path }

// claimLeftovers lists the leftovers under the mutex and registers each, so neither a removal starting meanwhile nor
// another pass shares one with this pass.
func (r *Reaper) claimLeftovers() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	trash := r.trashDir()
	if entries, err := os.ReadDir(trash); err == nil {
		for _, e := range entries {
			p := filepath.Join(trash, e.Name())
			if _, busy := r.inFlight[e.Name()]; !busy && !r.leftoverClaimed(p) {
				out = append(out, p)
			}
		}
	}
	if r.workspaceRoot != "" {
		base := runStateIn(filepath.Join(r.workspaceRoot, ".kiro"), "")
		entries, _ := os.ReadDir(base)
		for _, e := range entries {
			id, ok := strings.CutPrefix(e.Name(), removingPrefix)
			p := filepath.Join(base, e.Name())
			if ok && e.IsDir() && !r.removalInFlight(id) && !r.leftoverClaimed(p) {
				out = append(out, p)
			}
		}
	}
	for _, p := range out {
		r.inFlight[leftoverKey(p)] = struct{}{}
	}
	return out
}

// leftoverClaimed reports whether another FinishRemovals is deleting path; r.mu must be held.
func (r *Reaper) leftoverClaimed(path string) bool {
	_, ok := r.inFlight[leftoverKey(path)]
	return ok
}

// removalInFlight reports whether a trash entry of workflowID's removal is registered; r.mu must be held.
func (r *Reaper) removalInFlight(workflowID string) bool {
	for name := range r.inFlight {
		if strings.HasPrefix(name, workflowID+"-") {
			return true
		}
	}
	return false
}

func (r *Reaper) removeOldTombstones(engineStart time.Time) (removed, failures int) {
	bases, err := r.runStateBases()
	if err != nil {
		return 0, 0
	}
	// A zero engineStart is the earliest cutoff, so no tombstone goes while no engine runs.
	cutoff := time.Now().Add(-runTombstoneTTL)
	if engineStart.Before(cutoff) {
		cutoff = engineStart
	}
	for _, base := range bases {
		if r.bucketOf(base) == "" {
			continue
		}
		rm, fl := r.removeTombstonesIn(base, cutoff)
		removed += rm
		failures += fl
	}
	return removed, failures
}

// removeTombstonesIn removes base's tombstones last written before cutoff.
func (r *Reaper) removeTombstonesIn(base string, cutoff time.Time) (removed, failures int) {
	entries, _ := os.ReadDir(base)
	for _, e := range entries {
		path := filepath.Join(base, e.Name())
		info, iErr := e.Info()
		if e.IsDir() || iErr != nil || !info.ModTime().Before(cutoff) || !isTombstone(path) {
			continue
		}
		if r.hook != nil {
			r.hook(stageTombstoneFound)
		}
		switch err := os.Remove(path); {
		case err == nil:
			removed++
		case errors.Is(err, fs.ErrNotExist):
		default:
			failures++
			slog.Warn("kirosession: remove a removed run's tombstone", "path", path, "error", err)
		}
	}
	return removed, failures
}
