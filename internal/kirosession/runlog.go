package kirosession

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

// FreeRunLog detaches marotte's run log runs/<workflowID> under the config root through a log entry: begin, the
// log's intent, then settle moves it into the config root's trash, checks that no copy of the run exists (a copy
// keeps its log) and frees it. It answers whether the log was freed; no log is false with no entry.
func (r *Reaper) FreeRunLog(workflowID string) (bool, error) {
	if !runEntryID(workflowID) {
		return false, fmt.Errorf("%w: %q is not a workflow id", errBadName, workflowID)
	}
	if r.journal == nil {
		return false, fmt.Errorf("%w: no journal opened", ErrJournalUnread)
	}
	r.removeMu.Lock()
	defer r.removeMu.Unlock()
	if err := r.authority(r.workDirs()...); err != nil {
		return false, err
	}
	name, err := newEntryName(workflowID)
	if err != nil {
		return false, err
	}
	if !r.beginSettle(name) {
		return false, fmt.Errorf("%w: entry %s is registered", errBadName, name)
	}
	defer r.endSettle(name)
	runs, err := walkDirs(r.roots.Config, []string{runsDirName})
	if runs == nil || err != nil {
		return false, err
	}
	defer runs.close()
	_, err = statAt(runs, workflowID)
	switch {
	case errors.Is(err, unix.ENOENT):
		return false, nil
	case err != nil:
		return false, err
	}
	runsID, err := dirID(runs)
	if err != nil {
		return false, err
	}
	stamp, err := stampAt(runs, workflowID)
	if err != nil {
		return false, err
	}
	return r.freeRunLogIn(name, workflowID, runsID, *stamp.logIdentity())
}

// freeRunLogIn journals and settles the log under entry name; removeMu is held.
func (r *Reaper) freeRunLogIn(name, workflowID string, runsID fileID, logID logIdentity) (bool, error) {
	if err := r.journal.Append(&journalRow{Op: opBegin, E: name, Kind: kindLog, WorkflowID: workflowID}); err != nil {
		return false, err
	}
	e, _ := r.journal.Entry(name)
	var rep SettleReport
	s := r.newSettler(e, &rep)
	defer s.closeDirs()
	row := &journalRow{
		Op: opIntent, N: e.NextN(), Obj: objLog, Root: baseConfig, Dev: logID.Dev, Ino: logID.Ino, Size: logID.Size, MtimeNs: logID.MtimeNs,
		BtimeNs: logID.BtimeNs,
		Src:     &srcRecord{Base: baseConfig, Dir: runsDirName, Name: workflowID, ID: runsID},
	}
	if err := s.append(row); err != nil {
		return false, err
	}
	if err := s.run(); err != nil {
		return false, err
	}
	return e.Objects[row.N].Decided, nil
}
