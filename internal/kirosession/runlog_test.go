//go:build linux

package kirosession

import (
	"os"
	"path/filepath"
	"testing"
)

// runLogDir writes a run log under the test reaper's config root, as marotte's run log lays it out.
func runLogDir(t *testing.T, sessions, workflowID string) string {
	t.Helper()
	dir := filepath.Join(filepath.Dir(sessions), ".test-config", runsDirName, workflowID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(dir, "entries.jsonl"), "{}\n")
	mustWrite(t, filepath.Join(dir, "host"), "sess_1")
	return dir
}

// logEntries answers, per log entry of workflowID, whether its log object was freed and whether the entry closed.
func logEntries(t *testing.T, sessions, workflowID string) (freed, done map[string]bool) {
	t.Helper()
	freed, done = map[string]bool{}, map[string]bool{}
	logN := map[string]int{}
	for _, row := range journalOps(t, sessions) {
		switch {
		case row.Op == opBegin && row.Kind == kindLog && row.WorkflowID == workflowID:
			freed[row.E], logN[row.E] = false, -1
		case row.Op == opIntent && row.Obj == objLog && logN[row.E] == -1:
			logN[row.E] = row.N
		case row.Op == opFreed && logN[row.E] == row.N:
			freed[row.E] = true
		case row.Op == opDone:
			if _, ok := freed[row.E]; ok {
				done[row.E] = true
			}
		}
	}
	return freed, done
}

func TestFreeRunLog_FreesTheLogThroughAJournaledEntry(t *testing.T) {
	t.Run("a log no run backs is moved, freed and its entry closed", func(t *testing.T) {
		_, sessions := store(t)
		dir := runLogDir(t, sessions, testWF)

		freed, err := testReaper(t, sessions, testWorkspace).FreeRunLog(testWF)
		if err != nil || !freed {
			t.Fatalf("FreeRunLog = %v, %v; want true, nil", freed, err)
		}
		if exists(t, dir) {
			t.Errorf("%s still exists; want it moved and freed", dir)
		}
		gotFreed, gotDone := logEntries(t, sessions, testWF)
		if len(gotFreed) != 1 {
			t.Fatalf("log entries = %v; want one", gotFreed)
		}
		for e := range gotFreed {
			if !gotFreed[e] || !gotDone[e] {
				t.Errorf("entry %s: freed %v, done %v; want both", e, gotFreed[e], gotDone[e])
			}
		}
	})

	t.Run("a log whose run has a copy is kept", func(t *testing.T) {
		_, sessions := store(t)
		dir := runLogDir(t, sessions, testWF)
		writeRunState(t, filepath.Join(sessions, "b1"), testWF, `{"workflowId":"`+testWF+`","status":"completed"}`)

		freed, err := testReaper(t, sessions, testWorkspace).FreeRunLog(testWF)
		if err != nil || freed {
			t.Fatalf("FreeRunLog = %v, %v; want false, nil", freed, err)
		}
		if !exists(t, filepath.Join(dir, "entries.jsonl")) {
			t.Errorf("%s was moved; a run copy keeps its log", dir)
		}
	})

	t.Run("no log is no entry", func(t *testing.T) {
		_, sessions := store(t)
		r := testReaper(t, sessions, testWorkspace)
		// Another run's log keeps the runs folder present, so the missing log is the log's own absence.
		runLogDir(t, sessions, "wf_other")

		freed, err := r.FreeRunLog(testWF)
		if err != nil || freed {
			t.Fatalf("FreeRunLog = %v, %v; want false, nil", freed, err)
		}
		if got, _ := logEntries(t, sessions, testWF); len(got) != 0 {
			t.Errorf("log entries = %v; want none", got)
		}
	})

	t.Run("an id that is not a workflow id is refused", func(t *testing.T) {
		_, sessions := store(t)
		if _, err := testReaper(t, sessions, testWorkspace).FreeRunLog("../x"); err == nil {
			t.Error("FreeRunLog(../x) = nil; want a refusal")
		}
	})
}
