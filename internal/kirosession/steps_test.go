//go:build linux

package kirosession

import (
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFinishedRunSteps(t *testing.T) {
	_, sessions := store(t)
	writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_done", bucket: "b1", status: "completed", parent: "sess_host",
		ended: longAgo, steps: []string{"sess_s1", "sess_s2", "sess_s3"},
	})
	writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_failed", bucket: "b1", status: "failed", ended: longAgo.Add(time.Hour), steps: []string{"sess_f1"},
	})
	writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_live", bucket: "b1", status: "running", ended: longAgo, steps: []string{"sess_l1"},
	})
	writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_empty", bucket: "b1", status: "completed", ended: longAgo, steps: []string{"sess_gone"},
	})
	if err := os.RemoveAll(filepath.Join(sessions, "steps", "sess_gone")); err != nil {
		t.Fatal(err)
	}
	// The launching session, another workspace's folder and another run's folder by the same id do not count.
	makeSessionIn(t, sessions, "steps", "sess_host", time.Hour, `{"workspacePaths":["`+testWorkspace+`"]}`)
	makeSessionIn(t, sessions, "other", "sess_s2", time.Hour, stepRecordIn("/elsewhere", "wf_done"))
	makeSessionIn(t, sessions, "third", "sess_s3", time.Hour, stepRecordIn(testWorkspace, "wf_other"))
	makeSessionIn(t, sessions, "fourth", "sess_s3", time.Hour, stepRecordIn(testWorkspace, "wf_done"))

	r := testReaper(t, sessions, testWorkspace)
	if got, err := r.FinishedRunSteps(); err != nil || len(got.Runs) != 0 {
		t.Errorf("FinishedRunSteps() before any pass = %v, %v; want no run, since none has a recorded end", got.Runs, err)
	}
	if _, err := r.RunCandidates(time.Hour); err != nil {
		t.Fatal(err)
	}
	got, err := r.FinishedRunSteps()
	if err != nil {
		t.Fatalf("FinishedRunSteps() error = %v", err)
	}
	byID := map[string]RunSteps{}
	for _, rs := range got.Runs {
		byID[rs.State.WorkflowID] = rs
	}
	if len(byID) != 2 {
		t.Errorf("FinishedRunSteps() runs = %v, want wf_done and wf_failed only (no live run, no run with no folder left)",
			idsOf(byID))
	}
	if want := map[string]int{"steps": 3, "fourth": 1}; !maps.Equal(byID["wf_done"].InBucket, want) {
		t.Errorf("wf_done InBucket = %v, want %v", byID["wf_done"].InBucket, want)
	}
	if want := map[string]int{"steps": 1}; !maps.Equal(byID["wf_failed"].InBucket, want) {
		t.Errorf("wf_failed InBucket = %v, want %v", byID["wf_failed"].InBucket, want)
	}
	if got := byID["wf_failed"].State.EndedAt; time.Duration(got-rAt(longAgo.Add(time.Hour))).Abs() > time.Second {
		t.Errorf("wf_failed EndedAt = %d, want the ledger's end, its state's mtime %d", got, rAt(longAgo.Add(time.Hour)))
	}
}

func idsOf(m map[string]RunSteps) []string {
	out := make([]string, 0, len(m))
	for id := range m {
		out = append(out, id)
	}
	return out
}

func TestSessionFolders(t *testing.T) {
	_, sessions := store(t)
	makeSessionIn(t, sessions, "b1", "sess_a", time.Hour, "")
	makeSessionIn(t, sessions, "b1", "sess_b", time.Hour, "")
	makeSessionIn(t, sessions, "b2", "sess_c", time.Hour, "")
	if err := os.MkdirAll(filepath.Join(sessions, "b2", "workflows", "wf_x"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := New(sessions, testWorkspace).SessionFolders()
	if err != nil {
		t.Fatalf("SessionFolders() error = %v", err)
	}
	if want := map[string]int{"b1": 2, "b2": 1}; !maps.Equal(got, want) {
		t.Errorf("SessionFolders() = %v, want %v (the cli sidecar dir and run dirs are no sessions)", got, want)
	}
}
