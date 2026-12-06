// Package kirosession reaps the kiro-cli / KAS on-disk session state that backs session/load resume. It
// lives while something names it: a holder's answer (a chat's chain, a resident session), KAS's run state
// (a run's launching session), or its own record naming a run whose state exists (a step session). marotte
// is the sole retention authority: KAS's sessionEviction defaults to disabled and boot conformance keeps it so.
//
//	$KIRO_HOME/sessions/<workspace-hash>/{sess_<id>,workflows/<workflowId>}/ — a session dir, a run's state
//	<workspace>/.kiro/workflows/<workflowId>/          — a run's state KAS still finds by id
//	$KIRO_HOME/sessions/cli/sess_<id>.history         — its history sidecar ({json,jsonl,lock}: dead v2 files)
//	$KIRO_HOME/marotte-trash/<entry>/                 — removals in progress
//
// The workspace-hash dir is untracked, so a session is found as sessions/<bucket>/sess_<id> in every bucket,
// and each match must still name this workspace (belongsToWorkspace). Every folder
// marotte removes leaves its bucket in one rename into marotte-trash and is deleted there, so an interrupted
// removal never leaves a part-removed folder in a bucket.
package kirosession

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/ids"
)

// sessionPrefix is the v3 KAS session-id prefix. Anything without it is empty,
// garbage, or a dead v2-engine file the sweep reaps purely on age.
const sessionPrefix = "sess_"

// defaultGuard spares session state younger than this from the orphan sweep: it
// covers the create race, since KAS writes the session dir a moment before marotte
// persists the chat file that references it. Direct Reap is not subject to it —
// there the caller knows the chat is gone.
const defaultGuard = 10 * time.Minute

// sessionRecordName is the per-session file KAS writes its own metadata into. Its
// workspacePaths list is the subject record every removal here is checked against.
const sessionRecordName = "session.json"

// cliDirName is the directory under sessions/ that holds sidecars, not a workspace bucket.
const cliDirName = "cli"

// workflowsDirName is the per-bucket directory KAS keeps a workflow RUN's state in:
// sessions/<workspace-hash>/workflows/<workflowId>/.
const workflowsDirName = "workflows"

// runStateFileName is the file in a run's state directory that KAS's reader parses whole.
const runStateFileName = "workflow-state.json"

// stateParentKey is the top-level member of a run's state that names the session the run was launched from, the one
// a verb on that run loads. TestRunStateParentKeyMatchesBundle pins it to KAS's reader.
const stateParentKey = "parentSessionId"

// stateStatusKey is the top-level member of a run's state that holds its status.
const stateStatusKey = "status"

// stateWorkspaceKey is the state's top-level workspace root, the only proof of which workspace a bucket run is.
const stateWorkspaceKey = "workspacePath"

// Reaper removes on-disk KAS session state under sessionsDir, for the one
// workspace it is entitled to reap.
type Reaper struct {
	// parents and states, guarded by parentsMu, cache parentsNaming's scan and RunCandidates' decode of each run
	// state file while its stamp is unchanged and settled: every removal reads every other run's parents, and every
	// pass decodes every state for the end ledger.
	parents map[string]stateParents
	states  map[string]cachedState
	// gen and genAll are the floor generations (floor.go); membership counts open BeginMembership calls. All three
	// are read and written under removeMu.
	gen map[string]uint64
	// auth answers whether this process may remove anything; nil refuses everything.
	auth *Authority
	// journal, ledger, roots, refs, holds, clock, releaseLease and leaseStart are recovery's inputs (attachRecovery);
	// settling, guarded by inflightMu, holds the journal entries a caller is working, which no second caller works.
	journal      *removalJournal
	ledger       *endLedger
	refs         func(sessionID string) (bool, error)
	holds        func() ([]string, error)
	clock        func() (R, bool)
	releaseLease func(workflowID string, startedAt time.Time) error
	leaseStart   func(workflowID string) (startedAt time.Time, ok bool)
	settling     map[string]struct{}
	// settleHook, when set by a test, runs at each settle point; an error it answers ends the call there.
	settleHook func(point string, n int) error
	roots      rootSet
	// hook, when set by a test, runs at each removalStage.
	hook        func(removalStage)
	sessionsDir string
	// workspaceRoot is the workspace this reaper may delete sessions for. Every
	// removal reads the candidate's own workspacePaths and skips a session whose
	// list does not name it; an empty root names nothing, so it reaps nothing.
	workspaceRoot string
	guard         time.Duration
	parentsMu     sync.Mutex
	genAll        uint64
	membership    int
	// removeMu orders every journal append and every move into or out of KAS's store.
	removeMu   sync.Mutex
	inflightMu sync.Mutex
}

// New returns a Reaper rooted at sessionsDir (typically
// filepath.Join(workspace.KiroHome(), "sessions")) and confined to workspaceRoot
// (the agent engine's cwd).
func New(sessionsDir, workspaceRoot string) *Reaper {
	root := workspaceRoot
	if root != "" {
		root = filepath.Clean(root)
	}
	return &Reaper{sessionsDir: sessionsDir, workspaceRoot: root, guard: defaultGuard}
}

// authority answers nil only while this process holds its storage alone (design section 3, "Storage
// authority"); every destructive entry point calls it before any write.
func (r *Reaper) authority(work ...*dirHandle) error {
	if r.auth == nil {
		return &NotExclusiveError{Reason: "no storage authority opened"}
	}
	return r.auth.check(work...)
}

// A mismatch is a skip and so is DOUBT (unreadable record, empty list): a wrong skip costs disk, a
// wrong removal another workspace's history.
func (r *Reaper) belongsToWorkspace(sessionDir string) bool {
	paths, _, ok := readSessionRecord(sessionDir)
	if !ok {
		return false
	}
	return namesRoot(paths, r.workspaceRoot)
}

// Split out so the sweep's one-read path applies the same rule rather than a second copy.
func namesRoot(paths []string, root string) bool {
	for _, p := range paths {
		if p != "" && filepath.Clean(p) == root {
			return true
		}
	}
	return false
}

// readSessionRecord decodes the two facts this package reads from a session's session.json: the
// workspace roots it claims and the workflow RUN it was created for (empty for non-step sessions);
// ok is false when absent or undecodable. One reader, so two reads cannot disagree.
func readSessionRecord(sessionDir string) (workspacePaths []string, workflowID string, ok bool) {
	data, err := os.ReadFile(filepath.Join(sessionDir, sessionRecordName))
	if err != nil {
		return nil, "", false
	}
	rec, ok := decodeSessionRecord(data)
	return rec.WorkspacePaths, rec.WorkflowID, ok
}

// sessionRecord is what this package reads of a session.json.
type sessionRecord struct {
	ID             string
	WorkflowID     string
	WorkspacePaths []string
}

// decodeSessionRecord is the one decoder of a session.json, for readSessionRecord and recovery's handle reads.
func decodeSessionRecord(data []byte) (sessionRecord, bool) {
	var rec struct {
		ID   string `json:"id"`
		Meta struct {
			Kiro struct {
				Workflow struct {
					WorkflowID string `json:"workflowId"`
				} `json:"workflow"`
			} `json:"kiro"`
		} `json:"_meta"`
		WorkspacePaths []string `json:"workspacePaths"`
	}
	if json.Unmarshal(data, &rec) != nil {
		return sessionRecord{}, false
	}
	return sessionRecord{ID: rec.ID, WorkflowID: rec.Meta.Kiro.Workflow.WorkflowID, WorkspacePaths: rec.WorkspacePaths}, true
}

// WorkspacePaths is the workspace roots KAS recorded for sessionID under sessionsDir, in its
// order: the session's cwd, then its additional directories. ok is false for a malformed id and
// when no record names an absolute root list.
func WorkspacePaths(sessionsDir, sessionID string) (paths []string, ok bool) {
	if !validSessionID(sessionID) {
		return nil, false
	}
	dirs := sessionDirs(sessionsDir, sessionID)
	for _, dir := range dirs {
		paths, _, ok := readSessionRecord(dir)
		if ok && len(paths) > 0 && !slices.ContainsFunc(paths, func(p string) bool { return !filepath.IsAbs(p) }) {
			return paths, true
		}
	}
	return nil, false
}

// Reap removes all on-disk state for a single session id, immediately and
// regardless of age; used on chat delete. A no-op for an empty or malformed id, or
// a nil reaper. A cli/ sidecar left once no folder of the id remains goes too: a
// sidecar whose dir is already gone must still be reclaimable.
func (r *Reaper) Reap(sessionID string) {
	if r == nil || !validSessionID(sessionID) {
		return
	}
	// Session dir under an untracked per-workspace-hash subdir: look in each. Each
	// match still has to say it belongs to this workspace before it is removed.
	dirs := sessionDirs(r.sessionsDir, sessionID)
	for _, d := range dirs {
		if !r.belongsToWorkspace(d) {
			slog.Debug("kirosession: skipped a session dir that does not name this workspace",
				"session", sessionID, "path", d, "workspace", r.workspaceRoot)
			continue
		}
		if _, err := r.trashFolder(d); err != nil {
			slog.Warn("kirosession: remove session dir", "session", sessionID, "path", d, "error", err)
		}
	}
	names, err := r.cliNames()
	if err != nil {
		slog.Warn("kirosession: list cli sidecars", "session", sessionID, "error", err)
		return
	}
	if byID := cliEntries(names); len(byID[sessionID]) > 0 {
		if _, err := r.trashCLIFiles(sessionID, byID[sessionID]); err != nil {
			slog.Warn("kirosession: remove cli sidecars", "session", sessionID, "error", err)
		}
	}
}

// sweep removes orphaned session state: any session dir or cli sidecar whose id is not in
// referenced and is older than the guard, plus dead v2-engine files. Returns the number reaped.
// `referenced` must be OrphanSweep's complete union and nothing less, or live history goes; an
// empty one refuses while sessions exist on disk.
func (r *Reaper) sweep(referenced map[string]struct{}) int {
	if r == nil {
		return 0
	}
	if len(referenced) == 0 {
		// Only a refusal when there is something to lose. An empty keep-list
		// against an empty tree is an ordinary no-op on a fresh volume.
		if n := r.countSessions(); n > 0 {
			slog.Error("kirosession: REFUSING orphan sweep, keep-list is empty but sessions exist on disk",
				"sessions_on_disk", n,
				"sessions_dir", r.sessionsDir,
				"hint", "no chat names a session: either the chat store and the Kiro home sit on different volumes (set KIRO_HOME under the same root as KIRO_CONFIG_DIR), or no chat holds one (only Runs-page, scheduled or triggered runs, or every chat deleted)")
			return 0
		}
		return 0
	}
	round := &sweepRound{referenced: referenced, cutoff: time.Now().Add(-r.guard), runs: r.newRunLookup()}
	reaped := r.sweepSessionDirs(round)
	reaped += r.sweepCLI(round)
	if reaped > 0 {
		slog.Info("kirosession: orphan sweep reaped sessions", "count", reaped)
	}
	return reaped
}

// countSessions counts `sess_*` entries under every workspace-hash directory,
// answering only "is there anything here to lose" for the empty-keep-list guard.
func (r *Reaper) countSessions() int {
	hashes, err := os.ReadDir(r.sessionsDir)
	if err != nil {
		// Unreadable root: report a non-zero count so the guard errs toward refusing.
		// A sweep could not enumerate anything to delete anyway.
		if !errors.Is(err, os.ErrNotExist) {
			return 1
		}
		return 0
	}
	n := 0
	for _, h := range hashes {
		// Skip "cli": it holds per-session SIDECARS, so counting it as a workspace
		// hash double-counts every session and overstates what is at stake.
		if !h.IsDir() || h.Name() == cliDirName {
			continue
		}
		entries, dErr := os.ReadDir(filepath.Join(r.sessionsDir, h.Name()))
		if dErr != nil {
			continue
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), sessionPrefix) {
				n++
			}
		}
	}
	return n
}

// sweepRound is one sweep's inputs: the keep-list, the guard's cutoff and the round's run lookup.
type sweepRound struct {
	cutoff     time.Time
	referenced map[string]struct{}
	runs       *runLookup
}

func (r *Reaper) sweepSessionDirs(round *sweepRound) int {
	hashDirs, err := os.ReadDir(r.sessionsDir)
	if err != nil {
		return 0
	}
	reaped := 0
	for _, hd := range hashDirs {
		if !hd.IsDir() || hd.Name() == cliDirName {
			continue // "cli" is handled by sweepCLI; skip non-dirs
		}
		reaped += r.sweepHashDir(filepath.Join(r.sessionsDir, hd.Name()), round)
	}
	return reaped
}

func (r *Reaper) sweepHashDir(sub string, round *sweepRound) int {
	sessDirs, err := os.ReadDir(sub)
	if err != nil {
		return 0
	}
	reaped := 0
	for _, sd := range sessDirs {
		if r.reapOrphanSessionDir(sub, sd, round) {
			reaped++
		}
	}
	return reaped
}

func (r *Reaper) reapOrphanSessionDir(sub string, sd os.DirEntry, round *sweepRound) bool {
	name := sd.Name()
	if !sd.IsDir() || !strings.HasPrefix(name, sessionPrefix) {
		return false
	}
	if _, keep := round.referenced[name]; keep {
		return false
	}
	info, err := sd.Info()
	if err != nil || info.ModTime().After(round.cutoff) {
		return false // spare young orphans (create race)
	}
	path := filepath.Join(sub, name)
	switch r.spareReason(round.runs, path) {
	case spareForeignWorkspace:
		slog.Debug("kirosession sweep: skipped a session that does not name this workspace",
			"path", path, "workspace", r.workspaceRoot)
		return false
	case spareLiveRun:
		slog.Debug("kirosession sweep: spared a workflow step session whose run still exists",
			"path", path)
		return false
	case spareNone:
	}
	moved, err := r.trashFolder(path)
	if err != nil {
		slog.Warn("kirosession sweep: remove session dir", "path", path, "error", err)
		return false
	}
	return moved
}

// sweepSpare names why the orphan sweep must leave a session alone, or spareNone
// when it may be reaped. Typed rather than a bool because two callers report it
// differently, and constant rather than a string for attribute-keyed log filters.
type sweepSpare int

const (
	// spareNone: the sweep may reap this session.
	spareNone sweepSpare = iota
	// spareForeignWorkspace: its own record does not name this workspace, or
	// could not be read at all (doubt retains, this package's posture).
	spareForeignWorkspace
	// spareLiveRun: it is a workflow step whose run some location still keeps.
	spareLiveRun
)

// A step session is referenced by no chat, so without the second question a sweep would reap it
// mid-run, or before Days kept from its run's end.
func (r *Reaper) spareReason(runs *runLookup, path string) sweepSpare {
	paths, workflowID, ok := readSessionRecord(path)
	// The sweep enumerates every bucket, so a session belonging to another workspace
	// root under this $KIRO_HOME is unreferenced by construction.
	if !ok || !namesRoot(paths, r.workspaceRoot) {
		return spareForeignWorkspace
	}
	if workflowID == "" || !runs.keeps(workflowID, filepath.Base(path)) {
		return spareNone
	}
	return spareLiveRun
}

// runLookup answers, for one sweep round, whether any location of a run keeps a step: KAS stores a run's state in
// any bucket's runs directory or the workspace's .kiro/workflows, wherever its steps' folders are.
type runLookup struct {
	err   error
	runs  map[string]runKeep
	bases []string
}

// runKeep is one run's verdict across its locations: all keeps every step, else named holds the ids a finished
// location names.
type runKeep struct {
	named map[string]struct{}
	all   bool
}

func (r *Reaper) newRunLookup() *runLookup {
	bases, err := r.runStateBases()
	return &runLookup{bases: bases, err: err, runs: map[string]runKeep{}}
}

// keeps reports whether a location of run workflowID keeps step id. Any doubt keeps it: an unlistable store, a run
// directory that cannot be stat'ed, or a state that cannot be read or decoded.
func (l *runLookup) keeps(workflowID, id string) bool {
	k, ok := l.runs[workflowID]
	if !ok {
		k = l.judge(workflowID)
		l.runs[workflowID] = k
	}
	_, named := k.named[id]
	return k.all || named
}

func (l *runLookup) judge(workflowID string) runKeep {
	if l.err != nil {
		slog.Debug("kirosession sweep: the run directories cannot be listed; sparing step sessions", "error", l.err)
		return runKeep{all: true}
	}
	k := runKeep{named: map[string]struct{}{}}
	for _, base := range l.bases {
		dir := filepath.Join(base, workflowID)
		info, err := os.Stat(dir)
		switch {
		case errors.Is(err, fs.ErrNotExist), err == nil && !info.IsDir():
			continue
		case err != nil:
			slog.Debug("kirosession sweep: run dir could not be stat'ed; sparing its step sessions", "path", dir, "error", err)
			return runKeep{all: true}
		}
		if !locationNames(dir, k.named) {
			return runKeep{all: true}
		}
	}
	return k
}

// locationNames adds the step ids a finished run location names to into; false when the location keeps every step:
// a run not finished, whose tree may name a step it has not recorded yet, or a state or sessions.json that cannot be
// read or decoded.
func locationNames(dir string, into map[string]struct{}) bool {
	data, err := os.ReadFile(filepath.Join(dir, runStateFileName))
	if err != nil {
		return false
	}
	s, ok := decodeRunState(data)
	if !ok || !finishedStatus(s.Status) {
		return false
	}
	listed, err := readSessionsList(dir)
	if err != nil {
		return false
	}
	for _, id := range listed {
		into[id] = struct{}{}
	}
	var m map[string]any
	if json.Unmarshal(data, &m) != nil {
		return false
	}
	collectSessionIDs(m[stateRootKey], into)
	return true
}

// runStateIn is where KAS keeps run workflowID's state in bucket; an empty workflowID names the bucket's runs
// directory.
func runStateIn(bucket, workflowID string) string {
	return filepath.Join(bucket, workflowsDirName, workflowID)
}

// eachRunState calls fn with every run directory KAS keeps state in: each bucket's runs directory and the
// workspace's own .kiro/workflows, where KAS still finds a run by id for inspect, retry and delete though its list
// never scans it. A missing directory holds none; any other listing failure, or fn's error, ends the walk with it.
func (r *Reaper) eachRunState(fn func(workflowID, dir string) error) error {
	bases, err := r.runStateBases()
	if err != nil {
		return err
	}
	for _, base := range bases {
		if err := eachRunIn(base, fn); err != nil {
			return err
		}
	}
	return nil
}

// runStateBases answers every runs directory eachRunState walks, whether it exists or not.
func (r *Reaper) runStateBases() ([]string, error) {
	buckets, err := os.ReadDir(r.sessionsDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("listing %s: %w", r.sessionsDir, err)
	}
	bases := make([]string, 0, len(buckets)+1)
	for _, b := range buckets {
		if b.IsDir() && b.Name() != cliDirName {
			bases = append(bases, runStateIn(filepath.Join(r.sessionsDir, b.Name()), ""))
		}
	}
	if r.workspaceRoot != "" {
		bases = append(bases, runStateIn(filepath.Join(r.workspaceRoot, ".kiro"), ""))
	}
	return bases, nil
}

// eachRunIn calls fn with every run directory in base whose name is a workflow id; a missing base holds none.
func eachRunIn(base string, fn func(workflowID, dir string) error) error {
	runs, err := os.ReadDir(base)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("listing %s: %w", base, err)
	}
	for _, e := range runs {
		if !e.IsDir() || !ids.ValidChatID(e.Name()) {
			continue
		}
		if err := fn(e.Name(), filepath.Join(base, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// RunStates answers the workflow ids KAS keeps run state for (eachRunState's places). Any listing failure but a
// missing directory is an error, because an id it could not list may be live. A nil reaper answers none.
func (r *Reaper) RunStates() (map[string]struct{}, error) {
	out := map[string]struct{}{}
	if r == nil {
		return out, nil
	}
	if err := r.eachRunState(func(workflowID, _ string) error {
		out[workflowID] = struct{}{}
		return nil
	}); err != nil {
		return nil, err
	}
	return out, nil
}

// RunState is one run as the state file KAS keeps for it records it.
type RunState struct {
	// rootEnded is root.endedAt, zero when absent or not RFC 3339.
	rootEnded time.Time
	// content is the status and timestamp strings of every node under root, by JSON path (nodeContent).
	content         map[string]string
	WorkflowID      string
	ParentSessionID string
	Status          string
	// StopInitiator is who stopped an aborted run ("user" for marotte's cancel).
	StopInitiator string
	workspacePath string
	// Exec is the execution the state shows (ExecOf's rule in newExecution).
	Exec Exec
	// EndedAt is the location's end on the recorded clock, from the end ledger; zero where no read recorded one
	// (RunsOnDisk, a live run). EndPending is a young first ledger's backlog, whose end is unknown until a trusted
	// pass.
	EndedAt    R
	workspace  member
	EndPending bool
}

// member is how a state file carries one optional member.
type member int

const (
	memberAbsent member = iota
	memberString
	// memberOther is present and not a JSON string (null included).
	memberOther
)

// finishedStatus reports whether status is in KAS's terminal set (isTerminalWorkflowStatus): completed, failed or
// aborted. cancelled is not, since KAS keeps such a run registered and resumable.
func finishedStatus(status string) bool {
	switch status {
	case "completed", "failed", "aborted":
		return true
	}
	return false
}

// RunsOnDisk answers every run whose state file KAS keeps (eachRunState's places), each file read whole. A state file
// that exists but cannot be read is an error, since it may name any session; one that does not decode is left out,
// since KAS's reader rejects it too and no verb can load that run. A nil reaper answers none.
func (r *Reaper) RunsOnDisk() ([]RunState, error) {
	if r == nil {
		return nil, nil
	}
	var out []RunState
	if _, err := r.eachDecodedRunState(func(s RunState) { out = append(out, s) }); err != nil {
		return nil, err
	}
	return out, nil
}

// runParents answers the launching session of every run KAS keeps state for. Every bucket is read, because a run's
// state sits in its workspace's bucket and its launching session in the launcher's. A state file that exists but
// cannot be read is an error naming it; one that reads but does not decode holds nothing and is listed in corrupt,
// since KAS's reader rejects it too and no verb can load that run.
func (r *Reaper) runParents() (held map[string]struct{}, corrupt []string, err error) {
	held = map[string]struct{}{}
	corrupt, err = r.eachDecodedRunState(func(s RunState) {
		if s.ParentSessionID != "" {
			held[s.ParentSessionID] = struct{}{}
		}
	})
	if err != nil {
		return nil, nil, err
	}
	return held, corrupt, nil
}

// eachDecodedRunState calls fn with every run state file that decodes, answering the paths of those that do not. A
// directory with no state file holds none; a state file that cannot be read ends the walk with an error naming it.
func (r *Reaper) eachDecodedRunState(fn func(RunState)) (corrupt []string, err error) {
	err = r.eachRunState(func(workflowID, dir string) error {
		path := filepath.Join(dir, runStateFileName)
		data, rErr := os.ReadFile(path)
		if errors.Is(rErr, fs.ErrNotExist) {
			return nil
		}
		if rErr != nil {
			return fmt.Errorf("reading run state %s: %w", path, rErr)
		}
		s, ok := decodeRunState(data)
		if !ok {
			corrupt = append(corrupt, path)
			return nil
		}
		s.WorkflowID = workflowID
		fn(s)
		return nil
	})
	return corrupt, err
}

func laterOf(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// AnyEnd is an endedBefore and a SettleBound that every end passes, a recorded or pending one alike: a person's
// delete reads no age.
const AnyEnd = R(math.MaxInt64)

// RunCandidates is one pass's read of every run location on disk, recorded in the end ledger.
type RunCandidates struct {
	// Waiting maps each finished run whose end is at or after Cutoff to its latest location's end.
	Waiting map[string]R
	// Runs are the finished locations whose end is before Cutoff, oldest end first.
	Runs []RunState
	// Pending names the finished runs a young first ledger holds with no end yet.
	Pending []string
	// Unreadable names the state files that could not be stat'ed or read, and Corrupt those that did not decode.
	Unreadable, Corrupt []string
	// Clock is the pass's reading of the recorded clock; Cutoff is Clock.RNow less the window.
	Clock     PassClock
	Cutoff    R
	Locations int
}

// cachedState is one state file's decode at its stamp; ok is false for a file that did not decode.
type cachedState struct {
	state RunState
	stamp stateStamp
	racy  bool
	ok    bool
}

// RunCandidates reads every run location on disk, records each in the end ledger (endLedger.Pass), and answers the
// finished locations whose end is more than window before the pass's R_now. A location that cannot be read or
// decoded is recorded as doubtful, which keeps its entry. A listing failure but a missing directory is an error,
// and so is a ledger that cannot be written: that pass has no clock. A nil reaper answers none.
func (r *Reaper) RunCandidates(window time.Duration) (RunCandidates, error) {
	out := RunCandidates{Waiting: map[string]R{}}
	if r == nil {
		return out, nil
	}
	if r.ledger == nil {
		return RunCandidates{}, errClockUnknown
	}
	var reads []locationRead
	err := r.eachRunState(func(workflowID, dir string) error {
		rd := locationRead{Key: dir}
		s, mod, why := r.decodedState(filepath.Join(dir, runStateFileName))
		switch why {
		case stateUnreadable:
			out.Unreadable = append(out.Unreadable, filepath.Join(dir, runStateFileName))
		case stateCorrupt:
			out.Corrupt = append(out.Corrupt, filepath.Join(dir, runStateFileName))
		case stateRead:
			s.WorkflowID = workflowID
			rd.State, rd.Mtime = &s, mod
		}
		reads = append(reads, rd)
		return nil
	})
	if err != nil {
		return RunCandidates{}, err
	}
	pc, ends, err := r.ledger.Pass(reads)
	if err != nil {
		return RunCandidates{}, err
	}
	out.Clock, out.Cutoff, out.Locations = pc, pc.RNow-R(max(window, 0)), len(reads)
	for i := range reads {
		e, finished := ends[reads[i].Key]
		if !finished {
			continue
		}
		s := *reads[i].State
		switch {
		case e.Pending:
			out.Pending = append(out.Pending, s.WorkflowID)
		case e.R < out.Cutoff:
			s.EndedAt = e.R
			out.Runs = append(out.Runs, s)
		default:
			out.Waiting[s.WorkflowID] = max(out.Waiting[s.WorkflowID], e.R)
		}
	}
	slices.SortStableFunc(out.Runs, func(a, b RunState) int { return cmp.Compare(a.EndedAt, b.EndedAt) })
	return out, nil
}

// stateRead and its siblings are how decodedState found a state file.
const (
	stateRead = iota
	stateMissing
	stateUnreadable
	stateCorrupt
)

// decodedState answers path's decode from the cache while its stamp is unchanged and settled (stateParentsOf's
// rule), else from a fresh read, with the file's mtime.
func (r *Reaper) decodedState(path string) (s RunState, mod time.Time, why int) {
	at := time.Now()
	stamp, err := statState(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return RunState{}, time.Time{}, stateMissing
	case err != nil:
		return RunState{}, time.Time{}, stateUnreadable
	}
	mod = time.Unix(0, stamp.mtimeNs)
	r.parentsMu.Lock()
	c, hit := r.states[path]
	r.parentsMu.Unlock()
	if !hit || c.racy || c.stamp != stamp {
		data, rErr := os.ReadFile(path)
		switch {
		case errors.Is(rErr, fs.ErrNotExist):
			return RunState{}, time.Time{}, stateMissing
		case rErr != nil:
			return RunState{}, time.Time{}, stateUnreadable
		}
		c = cachedState{stamp: stamp, racy: stamp.ctimeNs > at.Add(-stampSettle).UnixNano()}
		c.state, c.ok = decodeRunState(data)
		r.parentsMu.Lock()
		if r.states == nil {
			r.states = map[string]cachedState{}
		}
		r.states[path] = c
		r.parentsMu.Unlock()
	}
	if !c.ok {
		return RunState{}, time.Time{}, stateCorrupt
	}
	return c.state, mod, stateRead
}

// decodeRunState reads stateParentKey, stateStatusKey, stopInitiator, stateWorkspaceKey and root.endedAt off a run
// state, ok false when the file is not a JSON object, root is present and not an object, or any of those members but
// stateWorkspaceKey is not a string; a non-string stateWorkspaceKey is recorded as memberOther.
// Members are looked up by their exact keys: a struct tag cannot name a constant, and its decode would also match a
// differently-cased key KAS's reader ignores. An endedAt that is not RFC 3339 leaves rootEnded zero.
func decodeRunState(data []byte) (s RunState, ok bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(data, &m) != nil || m == nil {
		return RunState{}, false
	}
	if !decodeStrings(m, map[string]*string{
		stateParentKey: &s.ParentSessionID, stateStatusKey: &s.Status, "stopInitiator": &s.StopInitiator,
	}) {
		return RunState{}, false
	}
	if raw, present := m[stateWorkspaceKey]; present {
		s.workspace = memberOther
		if len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &s.workspacePath) == nil {
			s.workspace = memberString
		}
	}
	raw, present := m["root"]
	if !present {
		return s, true
	}
	var root map[string]json.RawMessage
	if json.Unmarshal(raw, &root) != nil {
		return RunState{}, false
	}
	var ended string
	if !decodeStrings(root, map[string]*string{keyEndedAt: &ended}) {
		return RunState{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, ended); err == nil {
		s.rootEnded = t
	}
	var tree any
	_ = json.Unmarshal(raw, &tree)
	s.Exec = execOf(root, tree)
	s.content = map[string]string{}
	nodeContent("root", tree, s.content)
	return s, true
}

// decodeStrings decodes each present member of m named in dst into its string, false when one is not a string.
func decodeStrings(m map[string]json.RawMessage, dst map[string]*string) bool {
	for key, d := range dst {
		if raw, present := m[key]; present && json.Unmarshal(raw, d) != nil {
			return false
		}
	}
	return true
}

// sweepCLI reaps orphaned files under sessions/cli/: v3 sess_<id>.* sidecars whose
// id is unreferenced, and dead v2-engine files, both gated on the guard window, one
// entry per id. Reports how many v3 SESSIONS were reaped; dead v2 files are not counted.
func (r *Reaper) sweepCLI(round *sweepRound) int {
	names, err := r.cliNames()
	if err != nil {
		return 0
	}
	byID := cliEntries(names)
	reaped := 0
	for _, id := range slices.Sorted(maps.Keys(byID)) {
		files := r.orphanCLIFiles(id, byID[id], round)
		if len(files) == 0 {
			continue
		}
		n, err := r.trashCLIFiles(id, files)
		if err != nil {
			slog.Warn("kirosession sweep: remove cli files", "session", id, "error", err)
		}
		if n > 0 && strings.HasPrefix(id, sessionPrefix) {
			reaped++
		}
	}
	return reaped
}

// cliNames lists sessions/cli; a missing one holds nothing.
func (r *Reaper) cliNames() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(r.sessionsDir, cliDirName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names, err
}

// cliEntries groups sessions/cli names by the id before the first dot: a v3 session
// id, or a dead v2-engine file's stem ids.ValidSessionID accepts. A name with no such
// id is left in place.
func cliEntries(names []string) map[string][]string {
	out := map[string][]string{}
	for _, name := range names {
		id, _, _ := strings.Cut(name, ".") // "sess_<id>.history" → "sess_<id>"; uuids carry no dots
		v3 := strings.HasPrefix(name, sessionPrefix)
		if (v3 && !validSessionID(id)) || (!v3 && !ids.ValidSessionID(id)) || !sidecarOf(id, name) {
			slog.Debug("kirosession sweep: left a cli file whose name gives no entry id", "file", name)
			continue
		}
		out[id] = append(out[id], name)
	}
	return out
}

// orphanCLIFiles answers id's files the sweep may reap: older than the guard and, for
// a v3 sidecar, unreferenced and owned by no folder this sweep must spare.
func (r *Reaper) orphanCLIFiles(id string, names []string, round *sweepRound) []string {
	if strings.HasPrefix(id, sessionPrefix) {
		if _, keep := round.referenced[id]; keep {
			return nil // live v3 session
		}
		if !r.sidecarReapable(round.runs, id) {
			slog.Debug("kirosession sweep: skipped a cli sidecar whose session names another workspace",
				"session", id, "workspace", r.workspaceRoot)
			return nil
		}
	}
	var out []string
	for _, name := range names {
		info, err := os.Lstat(filepath.Join(r.sessionsDir, cliDirName, name))
		if err == nil && !info.ModTime().After(round.cutoff) {
			out = append(out, name)
		}
	}
	return out
}

// A sidecar carries no workspacePaths, so its session DIR answers; a sidecar with no dir anywhere
// is stranded (a crash between removals) and stays reclaimable.
func (r *Reaper) sidecarReapable(runs *runLookup, sessionID string) bool {
	dirs := sessionDirs(r.sessionsDir, sessionID)
	stranded := true
	for _, d := range dirs {
		info, err := os.Stat(d)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false // a dir that exists but cannot be judged keeps its sidecar
		}
		if err != nil || !info.IsDir() {
			continue
		}
		stranded = false
		if r.spareReason(runs, d) == spareNone {
			return true
		}
	}
	return stranded
}

// sessionDirs answers sessionsDir/<bucket>/<id> for every bucket holding an entry named id, in bucket order. Not
// filepath.Glob(sessionsDir/*/id): Glob reads and sorts each bucket's whole listing to match a literal name, so a
// removal of S steps from a bucket of N sessions would cost S*N.
func sessionDirs(sessionsDir, id string) []string {
	buckets, err := os.ReadDir(sessionsDir)
	if err != nil {
		return nil
	}
	var out []string
	for _, b := range buckets {
		p := filepath.Join(sessionsDir, b.Name(), id)
		if _, err := os.Lstat(p); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// validSessionID reports whether id is a well-formed KAS session id safe to use in
// a filesystem glob: the sess_ prefix plus id-safe chars (hex, dashes,
// underscores — no glob metacharacters, path separators or dots).
func validSessionID(id string) bool {
	rest, ok := strings.CutPrefix(id, sessionPrefix)
	if !ok || rest == "" {
		return false
	}
	for _, c := range rest {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}
