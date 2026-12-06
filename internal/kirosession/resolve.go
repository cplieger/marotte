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
	// presenceUnknown is a location holding something that cannot be read as a run, with no removal explaining it.
	presenceUnknown
	// PresenceRemoved is marotte's removal of the run, with whatever a location holds being that execution written back.
	PresenceRemoved
)

// Resolve answers the run's presence. A directory whose state proves a new execution against every removed fact
// of the id is Real; with no removed fact, any directory is Real, and a non-directory or an undecodable state is
// Unknown. With a removed fact, a write-back of the removed execution, an undecodable state or no location at all
// is Removed. Every by-id reader takes Removed and Absent as gone.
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
		}
		s, _, _, sErr := readState(path)
		switch {
		case sErr != nil:
			unknown = unknown || len(facts) == 0
		case len(facts) == 0 || newAgainstAll(facts, &s):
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
