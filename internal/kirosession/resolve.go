package kirosession

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/cplieger/marotte/internal/ids"
)

// RunPresence is what the disk and the journal together say of a run id.
type RunPresence int

const (
	// PresenceAbsent is no location holding the id and no removal of it in the journal.
	PresenceAbsent RunPresence = iota
	// presenceReal is a location holding a run that is no removed execution.
	presenceReal
	// presenceUnknown is a non-directory or an entry that cannot be read at the id, or run locations that cannot be
	// listed.
	presenceUnknown
	// PresenceRemoved is marotte's removal of the run, with whatever a location holds being that execution written back.
	PresenceRemoved
)

// Resolve answers the run's presence. With no removed fact of the id, any directory is Real and a non-directory
// Unknown, read with no state decode: every run read asks this, and a state can be megabytes. With a removed fact, a
// directory whose state proves a new execution against every fact is Real, and a write-back of the removed
// execution, an undecodable state or no location at all is Removed. Every by-id reader takes Removed and Absent as
// gone.
func (r *Reaper) Resolve(workflowID string) RunPresence {
	if r == nil || !ids.ValidChatID(workflowID) {
		return PresenceAbsent
	}
	facts := r.removedFacts(workflowID)
	bases, err := r.runStateBases()
	if err != nil {
		return presenceUnknown
	}
	unknown := false
	for _, base := range bases {
		path := filepath.Join(base, workflowID)
		info, lErr := os.Lstat(path)
		switch {
		case errors.Is(lErr, fs.ErrNotExist):
			continue
		case lErr != nil, !info.IsDir():
			unknown = true
			continue
		case len(facts) == 0:
			return presenceReal
		}
		if s, _, _, sErr := readState(path); sErr == nil && newAgainstAll(facts, &s) {
			return presenceReal
		}
	}
	switch {
	case unknown:
		return presenceUnknown
	case len(facts) > 0:
		return PresenceRemoved
	}
	return PresenceAbsent
}

func newAgainstAll(facts []removedFact, s *RunState) bool {
	for i := range facts {
		if !newExecution(facts[i].Loc.Exec, s) {
			return false
		}
	}
	return true
}

func (r *Reaper) removedFacts(workflowID string) []removedFact {
	if r.journal == nil {
		return nil
	}
	r.removeMu.Lock()
	defer r.removeMu.Unlock()
	return r.journal.Removed(workflowID)
}
