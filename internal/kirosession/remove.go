package kirosession

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/cplieger/go/kirocli"
	"github.com/cplieger/marotte/internal/ids"
)

const (
	sessionsListName = "sessions.json"
	stateRootKey     = "root"
	stepSessionKey   = "sessionId"
	// deletingDirName is the folder that holds what is decided to go: each entry a folder of its own around the run or
	// session folder moved there.
	deletingDirName = "marotte-deleting"
)

var (
	// ErrRunAbsent means no directory holds the run.
	ErrRunAbsent = errors.New("kirosession: the run has no state on disk")
	// ErrRunBusy means the run is not over, or kiro-cli still holds it or one of its steps. A later try can pass.
	ErrRunBusy = errors.New("kirosession: the run is not over or the engine still holds it")
	// ErrRunKept means the run stays: RemoveOptions.Keep said so, or a copy of it is another workspace's or cannot be
	// read. The error names why.
	ErrRunKept = errors.New("kirosession: the run is kept")
	// ErrNotOurs means the Kiro home is another installation's, or this process does not hold it alone (New).
	ErrNotOurs = errors.New("kirosession: another marotte owns or uses this Kiro home, so no run is removed")
)

// justEnded is how long after the write that ended it a run is left to kiro-cli, which settles the run's checkpoints
// about 100 ms after that write.
const justEnded = 2 * time.Second

// RemoveOptions are a removal's caller-owned checks.
type RemoveOptions struct {
	// Before is the end a run must lie before; zero takes any.
	Before time.Time
	// Held answers the session ids a chat's chain holds, none of which is removed as a step. It is asked once the run is
	// gone, right before its steps go. Nil means that not every chat could be read: then the steps wait for a Finish that
	// knows them.
	Held func() map[string]struct{}
	// Keep is asked last, with the state just read; a non-empty answer keeps the run.
	Keep func(RunState) (why string)
}

// Removed is what one removal did: the state it judged and how many step folders went.
type Removed struct {
	State RunState
	Steps int
}

// runCopy is one directory of this workspace that holds the run.
type runCopy struct {
	dir   string
	data  []byte
	state RunState
}

// Remove deletes run workflowID from disk once it is over. Its folder is moved out of kiro-cli's store first, in one
// rename, so no engine finds a part of it; the moved folder still names the run's steps, which go next, and is the
// record from which Finish goes on after a kill. The run's launching session, a session another run was launched from
// and the ids in o.Held are no steps of it.
func (r *Reaper) Remove(workflowID string, o RemoveOptions) (Removed, error) {
	r.removeMu.Lock()
	defer r.removeMu.Unlock()
	copies, out, err := r.removable(workflowID, o)
	if err != nil {
		return out, err
	}
	moved := make([]string, 0, len(copies))
	for i := range copies {
		dir, err := r.moveRun(&copies[i])
		if err != nil {
			return out, err
		}
		moved = append(moved, dir)
	}
	held := o.Held()
	if held == nil || !r.GoneFromDisk(workflowID) {
		return out, nil
	}
	for _, dir := range moved {
		n, err := r.finishRun(dir, held)
		out.Steps += n
		if err != nil {
			// The run is gone for kiro-cli and for the caller; Finish goes on with the rest.
			slog.Warn("kirosession: a removed run's step logs are not all deleted yet", "workflow_id", workflowID, "error", err)
		}
	}
	return out, nil
}

// RemoveSteps deletes the run's step folders in bucket by Remove's checks and leaves the run, which keeps its status,
// result and timeline.
func (r *Reaper) RemoveSteps(workflowID, bucket string, o RemoveOptions) (Removed, error) {
	r.removeMu.Lock()
	defer r.removeMu.Unlock()
	copies, out, err := r.removable(workflowID, o)
	if err != nil {
		return out, err
	}
	held := o.Held()
	if held == nil {
		return out, fmt.Errorf("%w: a chat that may hold a step could not be read", ErrRunKept)
	}
	for i := range copies {
		n, err := r.removeSteps(&copies[i], bucket, held)
		out.Steps += n
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

// Finish deletes everything an earlier removal moved and could not delete, held being RemoveOptions.Held's answer, nil
// leaving each run. A run that stands in kiro-cli's store again, or in a second copy, waits until that is gone too, so
// no run is listed without its steps. It answers how many entries went.
func (r *Reaper) Finish(held map[string]struct{}) (int, error) {
	if r == nil || !r.removes {
		return 0, nil
	}
	r.removeMu.Lock()
	defer r.removeMu.Unlock()
	done := 0
	var errs []error
	for _, root := range []string{deletingBeside(r.sessionsDir), deletingBeside(r.ownRuns())} {
		entries, err := os.ReadDir(root)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
		for _, e := range entries {
			gone, err := r.finishEntry(filepath.Join(root, e.Name()), held)
			if gone {
				done++
			}
			errs = append(errs, err)
		}
	}
	return done, errors.Join(errs...)
}

// finishEntry deletes one entry of a deleting folder, first the steps of a run in it.
func (r *Reaper) finishEntry(entry string, held map[string]struct{}) (gone bool, err error) {
	inner, err := dirsIn(entry)
	if err != nil {
		return false, err
	}
	for _, name := range inner {
		dir := filepath.Join(entry, name)
		if _, statErr := os.Lstat(filepath.Join(dir, kirocli.RunStateName)); statErr != nil {
			continue
		}
		if held == nil || !r.GoneFromDisk(name) {
			return false, nil
		}
		_, err = r.finishRun(dir, held)
		return err == nil, err
	}
	err = os.RemoveAll(entry)
	return err == nil, err
}

// removable answers every copy of the run, or why it stays: it is not over, somebody holds it, or o.Keep keeps it.
func (r *Reaper) removable(workflowID string, o RemoveOptions) ([]runCopy, Removed, error) {
	if !r.removes {
		return nil, Removed{}, ErrNotOurs
	}
	copies, err := r.copiesOf(workflowID)
	if err != nil {
		return nil, Removed{}, err
	}
	out := Removed{State: copies[0].state}
	for i := range copies {
		if err := r.judge(&copies[i], o.Before); err != nil {
			return nil, out, err
		}
	}
	if o.Keep != nil {
		if why := o.Keep(out.State); why != "" {
			return nil, out, fmt.Errorf("%w: %s", ErrRunKept, why)
		}
	}
	return copies, out, nil
}

// copiesOf reads every copy of the run, the one that ended last first. A copy of another workspace, or one that cannot
// be read, keeps the run.
func (r *Reaper) copiesOf(workflowID string) ([]runCopy, error) {
	if !ids.ValidChatID(workflowID) {
		return nil, ErrRunAbsent
	}
	bases, err := r.runStateBases()
	if err != nil {
		return nil, err
	}
	var out []runCopy
	for _, base := range bases {
		dir := filepath.Join(base, workflowID)
		if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		data, written, err := readRunState(dir)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrRunKept, err)
		}
		s, ok := decodeRunState(data, written)
		if !ok {
			return nil, fmt.Errorf("%w: %s does not decode", ErrRunKept, dir)
		}
		if !r.ownsRun(&s, dir) {
			return nil, fmt.Errorf("%w: %s is not this workspace's", ErrRunKept, dir)
		}
		s.WorkflowID = workflowID
		out = append(out, runCopy{dir: dir, data: data, state: s})
	}
	if len(out) == 0 {
		return nil, ErrRunAbsent
	}
	slices.SortStableFunc(out, func(a, b runCopy) int { return b.state.EndedAt.Compare(a.state.EndedAt) })
	return out, nil
}

// ownsRun reports whether the run in dir is this workspace's and this Kiro home's: a bucket is the home's and its state
// has to name the workspace; the workspace's own .kiro/workflows may hold runs of another home, so there the session
// that launched the run has to be one of this home's.
func (r *Reaper) ownsRun(s *RunState, dir string) bool {
	named := r.workspaceRoot != "" && filepath.Clean(s.workspacePath) == r.workspaceRoot
	if filepath.Dir(dir) != r.ownRuns() {
		return named
	}
	id, err := kirocli.ParseSessionID(s.ParentSessionID)
	if err != nil || !named && s.workspacePath != "" {
		return false
	}
	dirs, err := kirocli.SessionDirs(r.sessionsDir, id)
	return err == nil && len(dirs) > 0
}

// judge answers ErrRunBusy unless the copy is finished, ended before the limit, zero being none, and is, with every
// step it names, out of kiro-cli's hands.
func (r *Reaper) judge(c *runCopy, before time.Time) error {
	now := time.Now()
	switch {
	case !c.state.Finished():
		return fmt.Errorf("%w: its status is %q", ErrRunBusy, c.state.Status)
	case !before.IsZero() && !c.state.EndedAt.Before(before):
		return fmt.Errorf("%w: it ended at %s", ErrRunBusy, c.state.EndedAt)
	case now.Sub(c.state.written).Abs() < justEnded:
		return fmt.Errorf("%w: it has just ended", ErrRunBusy)
	case inHands(c.dir, now):
		return fmt.Errorf("%w: a live run.beat or run.claim", ErrRunBusy)
	}
	leases := filepath.Join(filepath.Dir(r.sessionsDir), leasesDirName)
	for _, id := range stepIDs(c.dir, c.data, c.state.ParentSessionID) {
		if ownerLive(filepath.Join(leases, id+leaseFileSuffix), now) {
			return fmt.Errorf("%w: its step %s is open", ErrRunBusy, id)
		}
	}
	return nil
}

// moveRun moves the copy's folder out of kiro-cli's store and answers where it lies. An engine that took the run
// between the look and the move has left its mark or a new state in it: then the folder goes back.
func (r *Reaper) moveRun(c *runCopy) (string, error) {
	moved, err := r.move(c.dir)
	if err != nil {
		return "", err
	}
	data, _, err := readRunState(moved)
	if err != nil || !bytes.Equal(data, c.data) || inHands(moved, time.Now()) {
		if back := os.Rename(moved, c.dir); back != nil {
			return "", errors.Join(err, back)
		}
		return "", errors.Join(err, os.Remove(filepath.Dir(moved)), fmt.Errorf("%w: an engine has just taken it", ErrRunBusy))
	}
	// Before a step goes, so that a power cut does not bring the run back without its steps.
	entry := filepath.Dir(moved)
	for _, dir := range []string{entry, filepath.Dir(entry), filepath.Dir(c.dir)} {
		syncDir(dir)
	}
	return moved, nil
}

// finishRun deletes the steps of the run moved to dir, then dir with the entry around it.
func (r *Reaper) finishRun(dir string, held map[string]struct{}) (steps int, err error) {
	data, written, err := readRunState(dir)
	if err != nil {
		return 0, err
	}
	c := runCopy{dir: dir, data: data}
	c.state, _ = decodeRunState(data, written)
	c.state.WorkflowID = filepath.Base(dir)
	if steps, err = r.removeSteps(&c, "", held); err != nil {
		return steps, err
	}
	entry := filepath.Dir(dir)
	err = os.RemoveAll(entry)
	if root := filepath.Dir(entry); root != deletingBeside(r.sessionsDir) {
		// The workspace is the user's: no empty folder of marotte's stays in it.
		_ = os.Remove(root)
	}
	return steps, err
}

// removeSteps deletes the folders of the sessions c names as its steps, in bucket alone when set.
func (r *Reaper) removeSteps(c *runCopy, bucket string, held map[string]struct{}) (n int, err error) {
	launched, err := r.parentsBeside(c.state.WorkflowID)
	if err != nil {
		return 0, err
	}
	for _, id := range stepIDs(c.dir, c.data, c.state.ParentSessionID) {
		_, chats := held[id]
		_, launcher := launched[id]
		if chats || launcher {
			continue
		}
		dirs, err := r.stepFolders(c.state.WorkflowID, id, bucket)
		if err != nil {
			return n, err
		}
		for _, dir := range dirs {
			if err := r.removeDir(dir); err != nil {
				return n, err
			}
			n++
		}
		if err := r.removeCLI(id); err != nil {
			return n, err
		}
	}
	return n, nil
}

// stepFolders answers the folders named id whose record names workflowID and this workspace, in bucket alone when set.
func (r *Reaper) stepFolders(workflowID, id, bucket string) ([]string, error) {
	sid, err := kirocli.ParseSessionID(id)
	if err != nil {
		return nil, nil
	}
	dirs, err := kirocli.SessionDirs(r.sessionsDir, sid)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return slices.DeleteFunc(dirs, func(dir string) bool {
		return bucket != "" && filepath.Base(filepath.Dir(dir)) != bucket || !r.isStepOf(dir, workflowID)
	}), nil
}

// removeCLI deletes a session's files under sessions/cli unless a folder of the session is left.
func (r *Reaper) removeCLI(id string) error {
	sid, err := kirocli.ParseSessionID(id)
	if err != nil {
		return nil
	}
	dirs, err := kirocli.SessionDirs(r.sessionsDir, sid)
	if len(dirs) > 0 || err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	names, err := r.cliNames()
	if err != nil {
		return err
	}
	return r.removeCLIFiles(cliEntries(names)[id])
}

func (r *Reaper) removeCLIFiles(names []string) error {
	var errs []error
	for _, name := range names {
		if err := os.Remove(filepath.Join(r.sessionsDir, kirocli.CLIDirName, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// removeDir moves dir out of kiro-cli's store, so a kill leaves no part of it there, and deletes it.
func (r *Reaper) removeDir(dir string) error {
	moved, err := r.move(dir)
	if err != nil {
		return err
	}
	return os.RemoveAll(filepath.Dir(moved))
}

// move renames dir into an entry of its own in the deleting folder of its store and answers where it lies.
func (r *Reaper) move(dir string) (string, error) {
	root := deletingBeside(r.sessionsDir)
	if filepath.Dir(dir) == r.ownRuns() {
		root = deletingBeside(r.ownRuns())
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	entry, err := os.MkdirTemp(root, "")
	if err != nil {
		return "", err
	}
	moved := filepath.Join(entry, filepath.Base(dir))
	if err := os.Rename(dir, moved); err != nil {
		return "", errors.Join(err, os.Remove(entry))
	}
	return moved, nil
}

// deletingBeside is the folder beside store that what goes from it is moved to: a rename does not cross from one mount to
// another, and the workspace and the Kiro home are two in the image.
func deletingBeside(store string) string {
	return filepath.Join(filepath.Dir(store), deletingDirName)
}

// syncDir writes dir's entries to the disk where its file system can; not every one can, and SQLite ignores that too.
func syncDir(dir string) {
	if f, err := os.Open(dir); err == nil {
		_ = f.Sync()
		_ = f.Close()
	}
}

// stepIDs is the valid session ids sessions.json and the state's root tree name, the launching session left out.
func stepIDs(runDir string, state []byte, parent string) []string {
	set := map[string]struct{}{}
	listed, err := readSessionsList(runDir)
	if err != nil {
		// kiro-cli's own reader goes on with the tree's ids too.
		slog.Warn("kirosession: a run's sessions.json cannot be read; using its state's step ids", "error", err)
	}
	for _, id := range listed {
		set[id] = struct{}{}
	}
	var m map[string]any
	if json.Unmarshal(state, &m) == nil {
		collectSessionIDs(m[stateRootKey], set)
	}
	out := make([]string, 0, len(set))
	for id := range set {
		if _, err := kirocli.ParseSessionID(id); err == nil && id != parent {
			out = append(out, id)
		}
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
