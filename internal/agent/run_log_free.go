package agent

// freeRunLog frees workflowID's run directory through the store's journaled log entry; freed is false with no
// store, no directory, or a copy of the run on disk, which keeps its log.
func (rs *Runs) freeRunLog(workflowID string) (freed bool, err error) {
	if rs.store == nil {
		return false, nil
	}
	return rs.store.FreeRunLog(workflowID)
}

// admitLog is runLog.admit: the run's delete hold, refused once the run is gone from disk.
func (rs *Runs) admitLog(workflowID string) (end func(), err error) {
	lease, err := rs.life.admit(workflowID)
	if err != nil {
		return nil, err
	}
	if rs.goneOnDisk(workflowID) {
		lease.end()
		return nil, errRunLogRemoved
	}
	return lease.end, nil
}
