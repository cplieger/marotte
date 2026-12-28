package kirosession

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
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

	got, err := testReaper(t, sessions, testWorkspace).FinishedRunSteps()
	if err != nil {
		t.Fatalf("FinishedRunSteps() error = %v", err)
	}
	ids := make([]string, len(got))
	for i := range got {
		ids[i] = got[i].State.WorkflowID
	}
	if !slices.Equal(ids, []string{"wf_done", "wf_failed"}) {
		t.Fatalf("FinishedRunSteps() = %v, want wf_done then wf_failed (no live run, no run with no folder left)", ids)
	}
	if want := map[string]int{"steps": 3, "fourth": 1}; !maps.Equal(got[0].InBucket, want) {
		t.Errorf("wf_done has %v, want %v", got[0].InBucket, want)
	}
	if want := map[string]int{"steps": 1}; !maps.Equal(got[1].InBucket, want) {
		t.Errorf("wf_failed has %v, want %v", got[1].InBucket, want)
	}
}

func TestSessionFolders(t *testing.T) {
	_, sessions := store(t)
	makeSessionIn(t, sessions, "b1", "sess_a", time.Hour, "")
	makeSessionIn(t, sessions, "b1", "sess_b", time.Hour, "")
	makeSessionIn(t, sessions, "b2", "sess_c", time.Hour, "")
	if err := os.MkdirAll(filepath.Join(sessions, "b2", "workflows", "wf_x"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := testReaper(t, sessions, testWorkspace).SessionFolders()
	if err != nil {
		t.Fatalf("SessionFolders() error = %v", err)
	}
	if want := map[string]int{"b1": 2, "b2": 1}; !maps.Equal(got, want) {
		t.Errorf("SessionFolders() = %v, want %v (the cli sidecar dir and run dirs are no sessions)", got, want)
	}
}
