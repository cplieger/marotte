package agent

import "context"

// freeRunLog deletes workflowID's log; freed is false while a copy of the run is on disk, which keeps it.
func (rs *Runs) freeRunLog(ctx context.Context, workflowID string) (freed bool, err error) {
	if rs.log == nil || rs.store == nil || !rs.store.GoneFromDisk(workflowID) {
		return false, nil
	}
	_, err = rs.log.db.DropRun(ctx, workflowID)
	return err == nil, err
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
