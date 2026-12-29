package kirosession

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/cplieger/go/kirocli"
	"github.com/cplieger/marotte/internal/ids"
)

// RunState is one run as the state file KAS keeps for it records it.
type RunState struct {
	// EndedAt is when the run ended by its own record (root.endedAt), else when its state was written last. It means
	// nothing for a run that is not finished.
	EndedAt time.Time
	// written is the state file's mtime.
	written         time.Time
	WorkflowID      string
	ParentSessionID string
	Status          string
	workspacePath   string
	// parents are the launching sessions the state names at any depth, its own included.
	parents []string
}

// Finished reports whether the run is over for good.
func (s *RunState) Finished() bool { return FinishedStatus(s.Status) }

// FinishedStatus reports whether status is in KAS's terminal set (isTerminalWorkflowStatus): completed, failed or
// aborted. cancelled is not, since KAS keeps such a run registered and resumable.
func FinishedStatus(status string) bool {
	switch status {
	case "completed", "failed", "aborted":
		return true
	}
	return false
}

// readRunState reads the state file in dir with its mtime.
func readRunState(dir string) (data []byte, written time.Time, err error) {
	path := filepath.Join(dir, kirocli.RunStateName)
	info, err := os.Stat(path)
	if err != nil {
		return nil, time.Time{}, err
	}
	data, err = os.ReadFile(path)
	return data, info.ModTime(), err
}

// decodeRunState reads the members RunState names off a run state, ok false when the file is not a JSON object, root
// is present and not an object, or a member marotte reads is not a string; parents are answered either way. Members are
// looked up by their exact keys: a struct tag's decode would also match a differently-cased key KAS's reader ignores.
func decodeRunState(data []byte, written time.Time) (s RunState, ok bool) {
	s = RunState{EndedAt: written, written: written, parents: parentIDs(data)}
	var m map[string]json.RawMessage
	if json.Unmarshal(data, &m) != nil || m == nil {
		return s, false
	}
	if !decodeStrings(m, map[string]*string{
		stateParentKey: &s.ParentSessionID, stateStatusKey: &s.Status, stateWorkspaceKey: &s.workspacePath,
	}) {
		return s, false
	}
	raw, present := m[stateRootKey]
	if !present {
		return s, true
	}
	var root map[string]json.RawMessage
	var ended string
	if json.Unmarshal(raw, &root) != nil || !decodeStrings(root, map[string]*string{"endedAt": &ended}) {
		return s, false
	}
	if t, err := time.Parse(time.RFC3339Nano, ended); err == nil {
		s.EndedAt = t
	}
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

// cachedState is one state file's decode at the size and mtime it was read at; ok is false for a file that did not
// decode.
type cachedState struct {
	written time.Time
	state   RunState
	size    int64
	ok      bool
}

// ownRuns is the workspace's own runs directory, which kiro-cli's list never scans but its verbs still find.
func (r *Reaper) ownRuns() string { return runStateIn(filepath.Join(r.workspaceRoot, ".kiro"), "") }

// eachState calls fn with every run state on disk, from the cache while the file is unchanged. ok is false for a
// state that does not decode; one that cannot be read ends the walk with an error naming it.
func (r *Reaper) eachState(fn func(s RunState, dir string, ok bool)) error {
	r.statesMu.Lock()
	defer r.statesMu.Unlock()
	seen := map[string]cachedState{}
	err := r.eachRunState(func(workflowID, dir string) error {
		path := filepath.Join(dir, kirocli.RunStateName)
		info, err := os.Stat(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading run state %s: %w", path, err)
		}
		c, hit := r.states[path]
		if !hit || c.size != info.Size() || !c.written.Equal(info.ModTime()) || time.Since(c.written) < stateSettles {
			data, rErr := os.ReadFile(path)
			if errors.Is(rErr, fs.ErrNotExist) {
				return nil
			}
			if rErr != nil {
				return fmt.Errorf("reading run state %s: %w", path, rErr)
			}
			c = cachedState{size: info.Size(), written: info.ModTime()}
			c.state, c.ok = decodeRunState(data, c.written)
			c.state.WorkflowID = workflowID
		}
		seen[path] = c
		fn(c.state, dir, c.ok)
		return nil
	})
	if err == nil {
		r.states = seen
	}
	return err
}

// stateSettles is how long after its last write a state's size and mtime vouch for its content: a rewrite inside one
// timestamp tick keeps both, and a tick is up to 2 s (git's racy-index rule, https://git-scm.com/docs/racy-git).
const stateSettles = 5 * time.Second

// RunsOnDisk answers every run whose state file KAS keeps. A state file that exists but cannot be read is an error,
// since it may name any session; one that does not decode is left out, since KAS's reader rejects it too and no verb
// can load that run. A nil reaper answers none.
func (r *Reaper) RunsOnDisk() ([]RunState, error) {
	if r == nil {
		return nil, nil
	}
	var out []RunState
	err := r.eachState(func(s RunState, _ string, ok bool) {
		if ok {
			out = append(out, s)
		}
	})
	return out, err
}

// UnfinishedParents answers every session that started a workflow, at any depth, which runs or waits, or ended or was
// cancelled since then. A state that does not decode counts as one that runs. A nil reaper answers none.
func (r *Reaper) UnfinishedParents(since time.Time) (map[string]struct{}, error) {
	out := map[string]struct{}{}
	if r == nil {
		return out, nil
	}
	err := r.eachState(func(s RunState, _ string, ok bool) {
		if ok && (s.Finished() || s.Status == "cancelled") && s.EndedAt.Before(since) {
			return
		}
		for _, id := range s.parents {
			out[id] = struct{}{}
		}
	})
	return out, err
}

// FinishedRuns answers this workspace's finished runs, the one that ended first in front, a run with two copies once by
// its later end. A nil reaper answers none.
func (r *Reaper) FinishedRuns() ([]RunState, error) {
	if r == nil {
		return nil, nil
	}
	byID := map[string]RunState{}
	err := r.eachState(func(s RunState, dir string, ok bool) {
		if ok && s.Finished() && r.ownsRun(&s, dir) && !s.EndedAt.Before(byID[s.WorkflowID].EndedAt) {
			byID[s.WorkflowID] = s
		}
	})
	out := slices.Collect(maps.Values(byID))
	slices.SortStableFunc(out, func(a, b RunState) int {
		return cmp.Or(a.EndedAt.Compare(b.EndedAt), cmp.Compare(a.WorkflowID, b.WorkflowID))
	})
	return out, err
}

// runParents answers the launching session of every run KAS keeps state for. Every bucket is read, because a run's
// state sits in its workspace's bucket and its launching session in the launcher's. A state that reads but does not
// decode holds nothing and is listed in corrupt.
func (r *Reaper) runParents() (held map[string]struct{}, corrupt []string, err error) {
	held = map[string]struct{}{}
	err = r.eachState(func(s RunState, dir string, ok bool) {
		if !ok {
			corrupt = append(corrupt, filepath.Join(dir, kirocli.RunStateName))
		} else if s.ParentSessionID != "" {
			held[s.ParentSessionID] = struct{}{}
		}
	})
	return held, corrupt, err
}

// parentsBeside answers every launching session a run other than workflowID names anywhere in its state, an
// undecodable one included.
func (r *Reaper) parentsBeside(workflowID string) (map[string]struct{}, error) {
	out := map[string]struct{}{}
	err := r.eachState(func(s RunState, _ string, _ bool) {
		if s.WorkflowID != workflowID {
			for _, id := range s.parents {
				out[id] = struct{}{}
			}
		}
	})
	return out, err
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

// RunSteps is one finished run on disk and how many of its step folders each bucket holds.
type RunSteps struct {
	InBucket map[string]int
	State    RunState
}

// FinishedRunSteps answers FinishedRuns with the step folders each still has, a run with none left out.
func (r *Reaper) FinishedRunSteps() ([]RunSteps, error) {
	runs, err := r.FinishedRuns()
	if err != nil {
		return nil, err
	}
	out := make([]RunSteps, 0, len(runs))
	for i := range runs {
		in, err := r.stepsPerBucket(&runs[i])
		if err != nil {
			return nil, err
		}
		if len(in) > 0 {
			out = append(out, RunSteps{State: runs[i], InBucket: in})
		}
	}
	return out, nil
}

// stepsPerBucket counts the run's step folders in each bucket; a run that is gone or kept by now has none.
func (r *Reaper) stepsPerBucket(s *RunState) (map[string]int, error) {
	copies, err := r.copiesOf(s.WorkflowID)
	if errors.Is(err, ErrRunAbsent) || errors.Is(err, ErrRunKept) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	dirs, err := r.stepFoldersOf(copies)
	in := map[string]int{}
	for dir := range dirs {
		in[filepath.Base(filepath.Dir(dir))]++
	}
	return in, err
}

// isStepOf reports whether the session folder's own record names workflowID and this workspace.
func (r *Reaper) isStepOf(dir, workflowID string) bool {
	rec, err := kirocli.ReadSessionRecord(context.Background(), dir)
	return err == nil && rec.WorkflowID == workflowID && namesRoot(rec.WorkspacePaths, r.workspaceRoot)
}

// GoneFromDisk reports that no directory holds the run; a listing that fails is no proof of it. A nil reaper cannot
// say.
func (r *Reaper) GoneFromDisk(workflowID string) bool {
	if r == nil {
		return false
	}
	return !ids.ValidChatID(workflowID) || !r.stands(workflowID)
}

// stands reports whether a runs directory holds name, and any doubt says yes.
func (r *Reaper) stands(name string) bool {
	bases, err := r.runStateBases()
	return err != nil || slices.ContainsFunc(bases, func(base string) bool {
		_, err := os.Lstat(filepath.Join(base, name))
		return !errors.Is(err, fs.ErrNotExist)
	})
}
