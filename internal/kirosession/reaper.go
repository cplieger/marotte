// Package kirosession reaps the kiro-cli / KAS on-disk session state that backs session/load resume. It
// lives while something names it: a holder's answer (a chat's chain, a resident session), KAS's run state
// (a run's launching session), or its own record naming a run whose state exists (a step session). marotte
// is the sole retention authority: KAS's sessionEviction defaults to disabled and boot conformance keeps it so.
//
//	$KIRO_HOME/sessions/<workspace-hash>/{sess_<id>,workflows/<workflowId>}/ — a session dir, a run's state
//	<workspace>/.kiro/workflows/<workflowId>/          — a run's state KAS still finds by id
//	$KIRO_HOME/sessions/cli/sess_<id>.history         — its history sidecar ({json,jsonl,lock}: dead v2 files)
//
// The workspace-hash dir is untracked, so a session is found as sessions/<bucket>/sess_<id> in every bucket,
// and each match must still name this workspace (belongsToWorkspace). Every folder
// marotte removes is moved to a marotte-deleting folder beside its store in one rename and deleted there, so a kill
// leaves no part-removed folder where kiro-cli looks (Finish).
package kirosession

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/go/kirocli"
	"github.com/cplieger/marotte/internal/ids"
)

// defaultGuard spares session state younger than this from the orphan sweep: it
// covers the create race, since KAS writes the session dir a moment before marotte
// persists the chat file that references it. Direct Reap is not subject to it —
// there the caller knows the chat is gone.
const defaultGuard = 10 * time.Minute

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
	// states caches each run state's decode while its file is unchanged (eachState), guarded by statesMu.
	states      map[string]cachedState
	sessionsDir string
	// workspaceRoot is the workspace this reaper may delete sessions for. Every
	// removal reads the candidate's own workspacePaths and skips a session whose
	// list does not name it; an empty root names nothing, so it reaps nothing.
	workspaceRoot string
	guard         time.Duration
	statesMu      sync.Mutex
	// removeMu lets one removal work at a time.
	removeMu sync.Mutex
	// removes says that the Kiro home is this installation's and held by this process alone; without it only Reap
	// removes anything.
	removes bool
}

// SessionFolders counts the session folders in each bucket. A listing failure but a missing directory is an error.
// A nil reaper answers none.
func (r *Reaper) SessionFolders() (map[string]int, error) {
	out := map[string]int{}
	if r == nil {
		return out, nil
	}
	buckets, err := dirsIn(r.sessionsDir)
	if err != nil {
		return nil, err
	}
	for _, b := range buckets {
		if b == kirocli.CLIDirName {
			continue
		}
		names, err := dirsIn(filepath.Join(r.sessionsDir, b))
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			if strings.HasPrefix(name, kirocli.SessionIDPrefix) {
				out[b]++
			}
		}
	}
	return out, nil
}

// dirsIn names the directories in dir; a missing one holds none.
func dirsIn(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("listing %s: %w", dir, err)
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// New returns a Reaper rooted at sessionsDir (typically
// filepath.Join(workspace.KiroHome(), kirocli.SessionsDirName)) and confined to workspaceRoot
// (the agent engine's cwd). removes is whether the Kiro home is this installation's and held by this
// process alone: a marotte takes the sessions no chat of its own names for orphans.
func New(sessionsDir, workspaceRoot string, removes bool) *Reaper {
	root := workspaceRoot
	if root != "" {
		root = filepath.Clean(root)
	}
	return &Reaper{sessionsDir: sessionsDir, workspaceRoot: root, guard: defaultGuard, removes: removes}
}

// A mismatch is a skip and so is DOUBT (unreadable record, empty list): a wrong skip costs disk, a
// wrong removal another workspace's history.
func (r *Reaper) belongsToWorkspace(sessionDir string) bool {
	rec, err := kirocli.ReadSessionRecord(context.Background(), sessionDir)
	return err == nil && namesRoot(rec.WorkspacePaths, r.workspaceRoot)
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

// WorkspacePaths is the workspace roots KAS recorded for sessionID under sessionsDir, in its
// order: the session's cwd, then its additional directories. ok is false for a malformed id and
// when no record names an absolute root list.
func WorkspacePaths(sessionsDir, sessionID string) (paths []string, ok bool) {
	id, err := kirocli.ParseSessionID(sessionID)
	if err != nil {
		return nil, false
	}
	dirs, err := kirocli.SessionDirs(sessionsDir, id)
	if err != nil {
		return nil, false
	}
	for _, dir := range dirs {
		rec, err := kirocli.ReadSessionRecord(context.Background(), dir)
		if err == nil && len(rec.WorkspacePaths) > 0 && !slices.ContainsFunc(rec.WorkspacePaths, func(p string) bool { return !filepath.IsAbs(p) }) {
			return rec.WorkspacePaths, true
		}
	}
	return nil, false
}

// Reap removes all on-disk state for a single session id, immediately and
// regardless of age; used on chat delete. A no-op for an empty or malformed id, or
// a nil reaper. A cli/ sidecar left once no folder of the id remains goes too: a
// sidecar whose dir is already gone must still be reclaimable.
func (r *Reaper) Reap(sessionID string) {
	if r == nil {
		return
	}
	id, err := kirocli.ParseSessionID(sessionID)
	if err != nil {
		return
	}
	// Session dir under an untracked per-workspace-hash subdir: look in each. Each
	// match still has to say it belongs to this workspace before it is removed.
	dirs, err := kirocli.SessionDirs(r.sessionsDir, id)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("kirosession: list session store", "session", sessionID, "error", err)
	}
	for _, d := range dirs {
		if !r.belongsToWorkspace(d) {
			slog.Debug("kirosession: skipped a session dir that does not name this workspace",
				"session", sessionID, "path", d, "workspace", r.workspaceRoot)
			continue
		}
		if err := r.removeDir(d); err != nil {
			slog.Warn("kirosession: remove session dir", "session", sessionID, "path", d, "error", err)
		}
	}
	cli, cliErr := r.cliFiles()
	if cliErr == nil {
		cliErr = r.removeCLI(sessionID, cli)
	}
	if cliErr != nil {
		slog.Warn("kirosession: remove cli sidecars", "session", sessionID, "error", cliErr)
	}
}

// sweep removes orphaned session state: any session dir or cli sidecar whose id is not in
// referenced and is older than the guard, plus dead v2-engine files. Returns the number reaped.
// A session made before since stays: it may belong to a chat this store never held. `referenced` must be OrphanSweep's
// complete union and nothing less, or live history goes; an empty one refuses while sessions exist on disk.
func (r *Reaper) sweep(referenced map[string]struct{}, since time.Time) int {
	if r == nil || !r.removes {
		return 0
	}
	if len(referenced) == 0 {
		// Only a refusal when there is something to lose. An empty keep-list
		// against an empty tree is an ordinary no-op on a fresh volume.
		if n := r.countSessions(); n > 0 {
			slog.Error("kirosession: REFUSING orphan sweep, keep-list is empty but sessions exist on disk",
				"sessions_on_disk", n,
				"sessions_dir", r.sessionsDir,
				"hint", "no chat names a session: either the chat store and the Kiro home sit on different volumes (set KIRO_HOME under the same root as KIRO_CONFIG_DIR), or no chat holds one (every chat deleted, or none has sent a message yet)")
			return 0
		}
		return 0
	}
	// No run is moved while the round judges its steps.
	r.removeMu.Lock()
	defer r.removeMu.Unlock()
	round := &sweepRound{referenced: referenced, since: since, cutoff: time.Now().Add(-r.guard), runs: r.newRunLookup()}
	round.cli, round.cliErr = r.cliFiles()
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
		if !h.IsDir() || h.Name() == kirocli.CLIDirName {
			continue
		}
		entries, dErr := os.ReadDir(filepath.Join(r.sessionsDir, h.Name()))
		if dErr != nil {
			continue
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), kirocli.SessionIDPrefix) {
				n++
			}
		}
	}
	return n
}

// sweepRound is one sweep's inputs: the keep-list, the guard's cutoff, the round's run lookup and cliFiles' answer.
type sweepRound struct {
	cliErr     error
	cli        map[string][]string
	cutoff     time.Time
	since      time.Time
	referenced map[string]struct{}
	runs       *runLookup
}

// old reports a sidecar the round may judge: past the guard, and not from before the store.
func (s *sweepRound) old(at time.Time) bool { return !at.After(s.cutoff) && !at.Before(s.since) }

func (r *Reaper) sweepSessionDirs(round *sweepRound) int {
	hashDirs, err := os.ReadDir(r.sessionsDir)
	if err != nil {
		return 0
	}
	reaped := 0
	for _, hd := range hashDirs {
		if !hd.IsDir() || hd.Name() == kirocli.CLIDirName {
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
	if !sd.IsDir() || !strings.HasPrefix(name, kirocli.SessionIDPrefix) {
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
	switch r.spareReason(round, path) {
	case spareForeignWorkspace:
		slog.Debug("kirosession sweep: skipped a session that does not name this workspace",
			"path", path, "workspace", r.workspaceRoot)
		return false
	case spareLiveRun:
		slog.Debug("kirosession sweep: spared a workflow step session whose run still exists",
			"path", path)
		return false
	case spareOlder:
		slog.Debug("kirosession sweep: spared a session from before the chats' store", "path", path)
		return false
	case spareNone:
	}
	if err := r.removeDir(path); err != nil {
		slog.Warn("kirosession sweep: remove session dir", "path", path, "error", err)
		return false
	}
	if err := errors.Join(round.cliErr, r.removeCLI(name, round.cli)); err != nil {
		slog.Warn("kirosession sweep: remove cli sidecars", "session", name, "error", err)
	}
	return true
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
	// spareOlder: KAS made it before the chats' store, or does not say when, so it may belong to a chat that store
	// never held.
	spareOlder
	// spareLiveRun: it is a workflow step whose run some location still keeps.
	spareLiveRun
)

// A step session is referenced by no chat, so without the second question a sweep would reap it
// mid-run, or before Days kept from its run's end.
func (r *Reaper) spareReason(round *sweepRound, path string) sweepSpare {
	rec, err := kirocli.ReadSessionRecord(context.Background(), path)
	// The sweep enumerates every bucket, so a session belonging to another workspace
	// root under this $KIRO_HOME is unreferenced by construction.
	if err != nil || !namesRoot(rec.WorkspacePaths, r.workspaceRoot) {
		return spareForeignWorkspace
	}
	if created, err := sessionCreated(path); err != nil || created.Before(round.since) {
		return spareOlder
	}
	if rec.WorkflowID == "" || !round.runs.keeps(rec.WorkflowID, filepath.Base(path)) {
		return spareNone
	}
	return spareLiveRun
}

// sessionCreated is when KAS made the session, by its own record: a folder's time moves with every later write.
func sessionCreated(sessionDir string) (time.Time, error) {
	data, err := os.ReadFile(filepath.Join(sessionDir, kirocli.SessionRecordName))
	if err != nil {
		return time.Time{}, err
	}
	var rec struct {
		CreatedAt time.Time `json:"createdAt"`
	}
	err = json.Unmarshal(data, &rec)
	return rec.CreatedAt, err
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

// newRunLookup starts a round: a removed run whose steps still rest keeps them all.
func (r *Reaper) newRunLookup() *runLookup {
	bases, err := r.runStateBases()
	moved, movedErr := r.MovedRuns()
	l := &runLookup{bases: bases, err: errors.Join(err, movedErr), runs: map[string]runKeep{}}
	for id := range moved {
		l.runs[id] = runKeep{all: true}
	}
	return l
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
	data, written, err := readRunState(dir)
	if err != nil {
		return false
	}
	s, ok := decodeRunState(data, written)
	if !ok || !FinishedStatus(s.Status) {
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
	return filepath.Join(bucket, kirocli.WorkflowsDirName, workflowID)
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
		if b.IsDir() && b.Name() != kirocli.CLIDirName {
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

// sweepCLI reaps orphaned files under sessions/cli/: v3 sess_<id>.* sidecars whose
// id is unreferenced, and dead v2-engine files, both gated on the guard window, one
// entry per id. Reports how many v3 SESSIONS were reaped; dead v2 files are not counted.
func (r *Reaper) sweepCLI(round *sweepRound) int {
	if round.cliErr != nil {
		return 0
	}
	reaped := 0
	for _, id := range slices.Sorted(maps.Keys(round.cli)) {
		files := r.orphanCLIFiles(id, round.cli[id], round)
		if len(files) == 0 {
			continue
		}
		if err := r.removeCLIFiles(files); err != nil {
			slog.Warn("kirosession sweep: remove cli files", "session", id, "error", err)
			continue
		}
		if strings.HasPrefix(id, kirocli.SessionIDPrefix) {
			reaped++
		}
	}
	return reaped
}

// cliFiles lists sessions/cli by cliEntries' ids; a missing one holds nothing. The folder can be large, so a caller lists
// once for all its sessions.
func (r *Reaper) cliFiles() (map[string][]string, error) {
	entries, err := os.ReadDir(filepath.Join(r.sessionsDir, kirocli.CLIDirName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err // never the half it read
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return cliEntries(names), nil
}

// cliEntries groups sessions/cli names by the id before the first dot: a v3 session
// id, or a dead v2-engine file's stem ids.ValidSessionID accepts. A name with no such
// id is left in place.
func cliEntries(names []string) map[string][]string {
	out := map[string][]string{}
	for _, name := range names {
		id, _, _ := strings.Cut(name, ".") // "sess_<id>.history" → "sess_<id>"; uuids carry no dots
		valid := ids.ValidSessionID(id)
		if strings.HasPrefix(name, kirocli.SessionIDPrefix) {
			_, err := kirocli.ParseSessionID(id)
			valid = err == nil
		}
		if !valid || !sidecarOf(id, name) {
			slog.Debug("kirosession sweep: left a cli file whose name gives no entry id", "file", name)
			continue
		}
		out[id] = append(out[id], name)
	}
	return out
}

// sidecarOf reports whether name is one of session id's files under sessions/cli: the id, a dot, then a suffix.
func sidecarOf(id, name string) bool {
	suffix, ok := strings.CutPrefix(name, id+".")
	return ok && suffix != ""
}

// orphanCLIFiles answers id's files the sweep may reap: older than the guard and, for
// a v3 sidecar, unreferenced and owned by no folder this sweep must spare.
func (r *Reaper) orphanCLIFiles(id string, names []string, round *sweepRound) []string {
	if strings.HasPrefix(id, kirocli.SessionIDPrefix) {
		if _, keep := round.referenced[id]; keep {
			return nil // live v3 session
		}
		if !r.sidecarReapable(round, id) {
			slog.Debug("kirosession sweep: skipped a cli sidecar whose session names another workspace",
				"session", id, "workspace", r.workspaceRoot)
			return nil
		}
	}
	var out []string
	for _, name := range names {
		info, err := os.Lstat(filepath.Join(r.sessionsDir, kirocli.CLIDirName, name))
		if err == nil && round.old(info.ModTime()) {
			out = append(out, name)
		}
	}
	return out
}

// A sidecar carries no workspacePaths, so its session DIR answers; a sidecar with no dir anywhere
// is stranded (a crash between removals) and stays reclaimable. Each bucket's candidate is stat'ed here, not found
// through kirocli.SessionDirs, which passes over a link and any entry Lstat cannot read, so would call that sidecar
// stranded.
func (r *Reaper) sidecarReapable(round *sweepRound, sessionID string) bool {
	id, err := kirocli.ParseSessionID(sessionID)
	if err != nil {
		return false
	}
	buckets, err := os.ReadDir(r.sessionsDir)
	if err != nil {
		return false // a store that cannot be listed cannot prove the sidecar stranded
	}
	stranded := true
	for _, b := range buckets {
		if !b.IsDir() || b.Name() == kirocli.CLIDirName {
			continue
		}
		d, err := kirocli.SessionDir(filepath.Join(r.sessionsDir, b.Name()), id)
		if err != nil {
			return false
		}
		info, err := os.Stat(d)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return false // a dir that exists but cannot be judged keeps its sidecar
		case !info.IsDir():
			continue
		}
		stranded = false
		if r.spareReason(round, d) == spareNone {
			return true
		}
	}
	return stranded
}
