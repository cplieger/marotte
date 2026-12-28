package agent

// freeRunLog deletes workflowID's run directory; freed is false while a copy of the run is on disk, which keeps its
// log.
func (rs *Runs) freeRunLog(workflowID string) (freed bool, err error) {
	if rs.log == nil || rs.store == nil || !rs.store.GoneFromDisk(workflowID) {
		return false, nil
	}
	dir, err := rs.log.dir(workflowID)
	if err != nil {
		return false, err
	}
	return true, rs.log.remove(dir)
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
