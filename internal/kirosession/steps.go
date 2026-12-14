package kirosession

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/cplieger/go/kirocli"
)

// RunSteps is one finished run on disk and how many of its step folders each bucket holds.
type RunSteps struct {
	// InBucket maps a bucket's directory name to the run's step folders there whose session.json names this run and
	// this workspace, the folders TrimRunSteps would move.
	InBucket map[string]int
	State    RunState
}

// FinishedRunSteps answers every finished run (finishedStatus) whose step folders are still on disk and whose end
// the ledger records, with their count per bucket. A state file that cannot be read or decoded is left out, as is a
// run with no step folder left. It answers ErrMembershipChanging while a BeginMembership is open; a change while
// the states are read stales the inventory's guards instead. A listing failure but a missing directory is an error.
// A nil reaper answers none.
func (r *Reaper) FinishedRunSteps() (StepInventory, error) {
	if r == nil {
		return StepInventory{}, nil
	}
	gen, all, err := r.gens()
	if err != nil {
		return StepInventory{}, err
	}
	where, err := r.sessionFolderBuckets()
	if err != nil {
		return StepInventory{}, err
	}
	inv := StepInventory{gen: gen, all: all}
	err = r.eachRunState(func(workflowID, dir string) error {
		if rs, ok := r.runSteps(workflowID, dir, where); ok {
			inv.Runs = append(inv.Runs, rs)
		}
		return nil
	})
	if err != nil {
		return StepInventory{}, err
	}
	return inv, nil
}

func (r *Reaper) runSteps(workflowID, dir string, where map[string][]string) (RunSteps, bool) {
	data, err := os.ReadFile(filepath.Join(dir, kirocli.RunStateName))
	if err != nil {
		return RunSteps{}, false
	}
	s, ok := decodeRunState(data)
	if !ok || !finishedStatus(s.Status) {
		return RunSteps{}, false
	}
	s.WorkflowID = workflowID
	end, recorded := r.ledger.Lookup(dir)
	if !recorded || end.Pending {
		return RunSteps{}, false
	}
	s.EndedAt = end.R
	in := map[string]int{}
	for _, id := range stepIDs(dir, data, s.ParentSessionID) {
		for _, b := range where[id] {
			rec, err := kirocli.ReadSessionRecord(context.Background(), filepath.Join(r.sessionsDir, b, id))
			if err == nil && rec.WorkflowID == workflowID && namesRoot(rec.WorkspacePaths, r.workspaceRoot) {
				in[b]++
			}
		}
	}
	if len(in) == 0 {
		return RunSteps{}, false
	}
	return RunSteps{State: s, InBucket: in}, true
}

// stepIDs is the valid session ids sessions.json and the state's root tree name, the launching session left out.
func stepIDs(runDir string, state []byte, parent string) []string {
	set := map[string]struct{}{}
	for _, id := range sessionsListIDs(runDir) {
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

// sessionFolderBuckets maps every session folder name to the buckets holding one by that name, from one listing of
// each bucket rather than a glob per id.
func (r *Reaper) sessionFolderBuckets() (map[string][]string, error) {
	out := map[string][]string{}
	err := r.eachBucket(func(bucket string, entries []os.DirEntry) {
		for _, e := range entries {
			if e.IsDir() && strings.HasPrefix(e.Name(), kirocli.SessionIDPrefix) {
				out[e.Name()] = append(out[e.Name()], bucket)
			}
		}
	})
	return out, err
}

// SessionFolders counts the session folders in each bucket. A listing failure but a missing directory is an error.
// A nil reaper answers none.
func (r *Reaper) SessionFolders() (map[string]int, error) {
	out := map[string]int{}
	if r == nil {
		return out, nil
	}
	err := r.eachBucket(func(bucket string, entries []os.DirEntry) {
		for _, e := range entries {
			if e.IsDir() && strings.HasPrefix(e.Name(), kirocli.SessionIDPrefix) {
				out[bucket]++
			}
		}
	})
	return out, err
}

// eachBucket calls fn with each bucket's name and listing; the cli sidecar dir is no bucket.
func (r *Reaper) eachBucket(fn func(bucket string, entries []os.DirEntry)) error {
	buckets, err := os.ReadDir(r.sessionsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("listing %s: %w", r.sessionsDir, err)
	}
	for _, b := range buckets {
		if !b.IsDir() || b.Name() == kirocli.CLIDirName {
			continue
		}
		dir := filepath.Join(r.sessionsDir, b.Name())
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("listing %s: %w", dir, err)
		}
		fn(b.Name(), entries)
	}
	return nil
}
