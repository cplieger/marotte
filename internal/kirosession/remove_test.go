package kirosession

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fixtureRun is one run on a temp store: its state, sessions.json and step folders.
type fixtureRun struct {
	ended         time.Time
	id, bucket    string
	status        string
	parent        string
	stopInitiator string
	steps         []string
	// workspace is the state's workspacePath: nil takes writeRun's ws, omitted drops the member, any other value is
	// written as is.
	workspace any
	// cleanup, when set, is written as checkpoint-cleanup.json's phase, with cleanupAt as its mtime.
	cleanup   string
	cleanupAt time.Time
}

// omitted is fixtureRun.workspace's value for a state with no workspacePath.
type omitted struct{}

// store is a temp KIRO_HOME: sessions/ under it, so the trash and leases sit beside it as on a real home.
func store(t *testing.T) (home, sessions string) {
	t.Helper()
	home = t.TempDir()
	sessions = filepath.Join(home, "sessions")
	if err := os.MkdirAll(sessions, 0o755); err != nil {
		t.Fatal(err)
	}
	return home, sessions
}

func stepRecordIn(ws, workflowID string) string {
	return `{"workspacePaths":["` + ws + `","/data"],"_meta":{"kiro":{"workflow":{"workflowId":"` + workflowID + `"}}}}`
}

func stateBody(f fixtureRun) string {
	children := make([]map[string]any, 0, len(f.steps))
	for i, id := range f.steps {
		children = append(children, map[string]any{"nodeId": "s" + string(rune('a'+i)), "type": "step", "sessionId": id})
	}
	root := map[string]any{"nodeId": f.id, "type": "sequence", "status": f.status, "children": children}
	if f.status == "completed" {
		root["endedAt"] = f.ended.UTC().Format(time.RFC3339Nano)
	}
	m := map[string]any{"workflowId": f.id, "status": f.status, "parentSessionId": f.parent, "root": root}
	if f.stopInitiator != "" {
		m["stopInitiator"] = f.stopInitiator
	}
	if _, omit := f.workspace.(omitted); f.workspace != nil && !omit {
		m["workspacePath"] = f.workspace
	}
	data, _ := json.MarshalIndent(m, "", "  ")
	return string(data)
}

// writeRun lays f out under sessions (or under ws's .kiro when f.bucket is empty) with step folders in stepBucket.
func writeRun(t *testing.T, sessions, ws string, f fixtureRun) string {
	t.Helper()
	base := filepath.Join(sessions, f.bucket)
	if f.bucket == "" {
		base = filepath.Join(ws, ".kiro")
	}
	if f.workspace == nil {
		f.workspace = ws
	}
	statePath := writeRunState(t, base, f.id, stateBody(f))
	dir := filepath.Dir(statePath)
	list := map[string]any{"workflowId": f.id, "sessions": []map[string]any{}}
	for _, id := range f.steps {
		list["sessions"] = append(list["sessions"].([]map[string]any), map[string]any{"sessionId": id})
		makeSessionIn(t, sessions, "steps", id, time.Hour, stepRecordIn(ws, f.id))
	}
	data, _ := json.Marshal(list)
	if err := os.WriteFile(filepath.Join(dir, sessionsListName), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if f.cleanup != "" {
		body := `{"version":1,"workflowId":"` + f.id + `","cleanup":{"phase":"` + f.cleanup + `"}}`
		p := filepath.Join(dir, runCleanupName)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		setMtime(t, p, f.cleanupAt)
	}
	setMtime(t, statePath, f.ended)
	return dir
}

func setMtime(t *testing.T, path string, when time.Time) {
	t.Helper()
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func liveStamp() string {
	return `{"v":1,"pid":` + strconv.Itoa(os.Getpid()) + `,"parentPid":1,"hostId":"` + hostID() + `"}`
}

func trashEmpty(t *testing.T, home string) bool {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(home, trashDirName))
	return errors.Is(err, os.ErrNotExist) || err == nil && len(entries) == 0
}

var (
	longAgo = time.Now().Add(-8 * 24 * time.Hour)
	cutoff  = time.Now().Add(-7 * 24 * time.Hour)
)

func TestRemoveFinishedRun_RemovesTheRunDirThenItsStepFolders(t *testing.T) {
	home, sessions := store(t)
	f := fixtureRun{
		id: "wf_a", bucket: "b1", status: "failed", parent: "sess_launch", ended: longAgo,
		steps: []string{"sess_s1", "sess_s2"},
	}
	runDir := writeRun(t, sessions, testWorkspace, f)
	makeSession(t, sessions, "chats", "sess_launch", time.Hour)
	makeSessionIn(t, sessions, "foreign", "sess_s1", time.Hour, stepRecordIn("/other", "wf_a"))
	makeSessionIn(t, sessions, "other", "sess_s2", time.Hour, stepRecordIn(testWorkspace, "wf_other"))

	got, err := New(sessions, testWorkspace).RemoveFinishedRun("wf_a", cutoff, RemoveOptions{})
	if err != nil {
		t.Fatalf("RemoveFinishedRun() error = %v", err)
	}
	if got.Steps != 2 || got.StepFailures != 0 {
		t.Errorf("RemoveFinishedRun() = %+v, want 2 steps and no failure", got)
	}
	if info, err := os.Lstat(runDir); err != nil || info.IsDir() {
		t.Errorf("run dir: %v, %v; want a tombstone file in its place", info, err)
	}
	for _, p := range []string{
		filepath.Join(sessions, "steps", "sess_s1"), filepath.Join(sessions, "steps", "sess_s2"),
	} {
		if exists(t, p) {
			t.Errorf("%s still exists", p)
		}
	}
	for _, p := range []string{
		filepath.Join(sessions, "chats", "sess_launch"), filepath.Join(sessions, "cli", "sess_launch.history"),
		filepath.Join(sessions, "foreign", "sess_s1"), filepath.Join(sessions, "other", "sess_s2"),
		filepath.Join(sessions, "cli", "sess_s1.history"), filepath.Join(sessions, "cli", "sess_s2.history"),
	} {
		if !exists(t, p) {
			t.Errorf("%s was removed: only this workspace's folders of this run go, and a sidecar stays while a same-id folder does", p)
		}
	}
	if !trashEmpty(t, home) {
		t.Error("the trash still holds the removal's entry")
	}
}

func TestRemoveFinishedRun_RemovesTheSidecarsOfMovedFolders(t *testing.T) {
	_, sessions := store(t)
	writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "completed", ended: longAgo,
		steps: []string{"sess_s1"},
	})

	if _, err := New(sessions, testWorkspace).RemoveFinishedRun("wf_a", cutoff, RemoveOptions{}); err != nil {
		t.Fatalf("RemoveFinishedRun() error = %v", err)
	}
	if exists(t, filepath.Join(sessions, "cli", "sess_s1.history")) {
		t.Error("the moved step's sidecar was left behind")
	}
}

func TestRemoveFinishedRun_SessionsJSONAbsentOrUnreadable(t *testing.T) {
	for _, tc := range []struct {
		name, list string
		wantWarn   bool
	}{
		{name: "absent"},
		{name: "undecodable", list: "{", wantWarn: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, sessions := store(t)
			dir := writeRun(t, sessions, testWorkspace, fixtureRun{
				id: "wf_a", bucket: "b1", status: "failed",
				ended: longAgo, steps: []string{"sess_s1"},
			})
			listPath := filepath.Join(dir, sessionsListName)
			if tc.list == "" {
				if err := os.Remove(listPath); err != nil {
					t.Fatal(err)
				}
			} else {
				writeFile(t, listPath, tc.list)
			}
			logs := captureLogs(t)

			got, err := New(sessions, testWorkspace).RemoveFinishedRun("wf_a", cutoff, RemoveOptions{})
			if err != nil || got.Steps != 1 {
				t.Errorf("RemoveFinishedRun() = %+v, %v; want the state tree's one step removed", got, err)
			}
			if warned := strings.Contains(logs.String(), "sessions.json cannot be read"); warned != tc.wantWarn {
				t.Errorf("WARN logged = %v, want %v", warned, tc.wantWarn)
			}
		})
	}
}

func TestRemoveFinishedRun_NeverRemovesALiveRun(t *testing.T) {
	for _, status := range []string{"running", "paused", "cancelled", "something-new", ""} {
		t.Run("status "+status, func(t *testing.T) {
			_, sessions := store(t)
			dir := writeRun(t, sessions, testWorkspace, fixtureRun{
				id: "wf_a", bucket: "b1", status: status,
				ended: longAgo, steps: []string{"sess_s1"},
			})

			_, err := New(sessions, testWorkspace).RemoveFinishedRun("wf_a", time.Now(), RemoveOptions{})

			if !errors.Is(err, ErrRunNotFinished) {
				t.Errorf("RemoveFinishedRun() error = %v, want ErrRunNotFinished", err)
			}
			if !exists(t, filepath.Join(dir, runStateFileName)) || !exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
				t.Error("a live run's state or step folder was removed")
			}
			if exists(t, filepath.Join(dir, runClaimName)) {
				t.Error("a claim was left on a live run")
			}
		})
	}
}

func TestRemoveFinishedRun_KeepsARunThatEndedAfterTheCutoff(t *testing.T) {
	_, sessions := store(t)
	writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "failed",
		ended: time.Now().Add(-2 * 24 * time.Hour), steps: []string{"sess_s1"},
	})

	_, err := New(sessions, testWorkspace).RemoveFinishedRun("wf_a", cutoff, RemoveOptions{})

	if !errors.Is(err, ErrRunNotFinished) {
		t.Errorf("RemoveFinishedRun() error = %v, want ErrRunNotFinished for a run that ended inside the window", err)
	}
}

func TestRemoveFinishedRun_KeepsWhatKASStillHolds(t *testing.T) {
	for _, tc := range []struct {
		name    string
		plant   func(t *testing.T, home, runDir string)
		wantErr error
	}{
		{name: "a live run.beat", wantErr: ErrRunOwned, plant: func(t *testing.T, _, runDir string) {
			writeFile(t, filepath.Join(runDir, runBeatName), liveStamp())
		}},
		{name: "a fresh foreign run.claim", wantErr: ErrRunOwned, plant: func(t *testing.T, _, runDir string) {
			writeFile(t, filepath.Join(runDir, runClaimName), `{"v":1,"leaseToken":"kas"}`)
		}},
		{name: "a live step lease", wantErr: ErrStepResident, plant: func(t *testing.T, home, _ string) {
			writeFile(t, filepath.Join(home, leasesDirName, "sess_s1"+leaseFileSuffix), liveStamp())
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, sessions := store(t)
			runDir := writeRun(t, sessions, testWorkspace, fixtureRun{
				id: "wf_a", bucket: "b1", status: "failed",
				ended: longAgo, steps: []string{"sess_s1"},
			})
			tc.plant(t, home, runDir)

			_, err := New(sessions, testWorkspace).RemoveFinishedRun("wf_a", cutoff, RemoveOptions{})

			if !errors.Is(err, tc.wantErr) {
				t.Errorf("RemoveFinishedRun() error = %v, want %v", err, tc.wantErr)
			}
			if !exists(t, filepath.Join(runDir, runStateFileName)) || !exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
				t.Error("a held run's state or step folder was removed")
			}
		})
	}
}

func TestRemoveFinishedRun_KeepRunsOnTheFreshStateUnderTheClaim(t *testing.T) {
	_, sessions := store(t)
	runDir := writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "failed",
		ended: longAgo, steps: []string{"sess_s1"},
	})
	until := time.Now().Add(time.Hour)
	var sawClaim bool
	keep := func(s RunState) (string, time.Time) {
		sawClaim = exists(t, filepath.Join(runDir, runClaimName))
		if s.WorkflowID != "wf_a" || s.Status != "failed" {
			t.Errorf("Keep got %+v, want the fresh state of wf_a", s)
		}
		return "a retry is in flight", until
	}

	_, err := New(sessions, testWorkspace).RemoveFinishedRun("wf_a", cutoff, RemoveOptions{Keep: keep})

	var kept *KeptError
	if !errors.As(err, &kept) || !errors.Is(err, ErrRunKept) || kept.Why != "a retry is in flight" || !kept.Until.Equal(until) {
		t.Errorf("RemoveFinishedRun() error = %v, want a KeptError carrying why and until", err)
	}
	if !sawClaim {
		t.Error("Keep ran without the removal holding run.claim")
	}
	if exists(t, filepath.Join(runDir, runClaimName)) {
		t.Error("the claim was not released on a keep")
	}
	if !exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
		t.Error("a kept run's step folder was removed")
	}
}

func TestRemoveFinishedRun_PreChecksBeforeTheClaim(t *testing.T) {
	t.Run("a pending cleanup on a completed run answers owned and writes no claim", func(t *testing.T) {
		_, sessions := store(t)
		runDir := writeRun(t, sessions, testWorkspace, fixtureRun{
			id: "wf_a", bucket: "b1", status: "completed",
			ended: longAgo, cleanup: "pending", cleanupAt: longAgo.Add(-time.Second),
		})
		r := New(sessions, testWorkspace)
		claimed := false
		r.hook = func(st removalStage) { claimed = claimed || st == stageClaimed }

		_, err := r.RemoveFinishedRun("wf_a", cutoff, RemoveOptions{})

		if !errors.Is(err, ErrRunOwned) {
			t.Errorf("RemoveFinishedRun() error = %v, want ErrRunOwned", err)
		}
		if claimed {
			t.Error("the removal took run.claim on a run whose settlement KAS still owes, which would make that settlement fail")
		}
		if err := writeExclusive(filepath.Join(runDir, runClaimName), []byte(`{}`)); err != nil {
			t.Errorf("KAS's settlement claim after the refusal: %v, want it free", err)
		}
	})
	t.Run("with SettleBound after the end the pending cleanup lets the run go", func(t *testing.T) {
		_, sessions := store(t)
		writeRun(t, sessions, testWorkspace, fixtureRun{
			id: "wf_a", bucket: "b1", status: "completed",
			ended: longAgo, cleanup: "pending", cleanupAt: longAgo.Add(-time.Second),
		})

		got, err := New(sessions, testWorkspace).RemoveFinishedRun("wf_a", cutoff,
			RemoveOptions{SettleBound: time.Now().Add(-10 * time.Minute)})

		if err != nil || !got.UnsettledCleanup {
			t.Errorf("RemoveFinishedRun() = %+v, %v; want removed with UnsettledCleanup", got, err)
		}
	})
}

func TestCleanupSettled(t *testing.T) {
	stateMod := time.Now().Add(-time.Hour)
	for _, tc := range []struct {
		name, status, initiator, phase string
		phaseAt                        time.Time
		body                           string
		want                           cleanupState
	}{
		{name: "completed, settled after the state", status: "completed", phase: "settled", phaseAt: stateMod.Add(time.Second), want: cleanupDone},
		{name: "completed, pending", status: "completed", phase: "pending", phaseAt: stateMod.Add(time.Second), want: cleanupPending},
		{name: "completed, settled before the state", status: "completed", phase: "settled", phaseAt: stateMod.Add(-time.Second), want: cleanupPending},
		{name: "completed, no file", status: "completed", want: cleanupDone},
		{name: "failed, pending", status: "failed", phase: "pending", phaseAt: stateMod, want: cleanupDone},
		{name: "aborted unattributed, pending", status: "aborted", phase: "pending", phaseAt: stateMod, want: cleanupDone},
		{name: "aborted by the user, pending", status: "aborted", initiator: "user", phase: "pending", phaseAt: stateMod, want: cleanupPending},
		{name: "completed, undecodable", status: "completed", body: "{", phaseAt: stateMod, want: cleanupUnreadable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			body := tc.body
			if body == "" && tc.phase != "" {
				body = `{"cleanup":{"phase":"` + tc.phase + `"}}`
			}
			if body != "" {
				p := filepath.Join(dir, runCleanupName)
				writeFile(t, p, body)
				setMtime(t, p, tc.phaseAt)
			}
			s := RunState{Status: tc.status, StopInitiator: tc.initiator}
			if got := cleanupSettledFor(dir, &s, stateMod); got != tc.want {
				t.Errorf("cleanupSettledFor() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRemoveFinishedRun_ReleasesAfterTheSettledCleanup(t *testing.T) {
	_, sessions := store(t)
	writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "aborted", stopInitiator: "user",
		ended: longAgo, cleanup: "settled", cleanupAt: longAgo.Add(50 * time.Millisecond),
	})

	if _, err := New(sessions, testWorkspace).RemoveFinishedRun("wf_a", cutoff, RemoveOptions{}); err != nil {
		t.Errorf("RemoveFinishedRun() error = %v, want a user-cancelled run with a settled cleanup removed", err)
	}
}

func TestRemoveFinishedRun_TakesKASsClaim(t *testing.T) {
	t.Run("a claim older than KAS's TTL is taken over", func(t *testing.T) {
		_, sessions := store(t)
		runDir := writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_a", bucket: "b1", status: "failed", ended: longAgo})
		claim := filepath.Join(runDir, runClaimName)
		writeFile(t, claim, `{"v":1,"leaseToken":"crashed"}`)
		setMtime(t, claim, time.Now().Add(-31*time.Second))

		if _, err := New(sessions, testWorkspace).RemoveFinishedRun("wf_a", cutoff, RemoveOptions{}); err != nil {
			t.Errorf("RemoveFinishedRun() error = %v, want a 31 s old claim taken over", err)
		}
	})
	t.Run("a claim another process wrote while ours was held is left in place on release", func(t *testing.T) {
		_, sessions := store(t)
		runDir := writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_a", bucket: "b1", status: "failed", ended: longAgo})
		claim := filepath.Join(runDir, runClaimName)
		keep := func(RunState) (string, time.Time) {
			writeFile(t, claim, `{"v":1,"leaseToken":"kas-took-over"}`)
			return "kept", time.Time{}
		}

		_, err := New(sessions, testWorkspace).RemoveFinishedRun("wf_a", cutoff, RemoveOptions{Keep: keep})

		data, rErr := os.ReadFile(claim)
		if !errors.Is(err, ErrRunKept) || rErr != nil || !strings.Contains(string(data), "kas-took-over") {
			t.Errorf("after release: err %v, claim %q, %v; want the other process's claim untouched", err, data, rErr)
		}
	})
	t.Run("our stamp names marotte", func(t *testing.T) {
		_, sessions := store(t)
		runDir := writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_a", bucket: "b1", status: "failed", ended: longAgo})
		var stamp map[string]any
		keep := func(RunState) (string, time.Time) {
			data, _ := os.ReadFile(filepath.Join(runDir, runClaimName))
			_ = json.Unmarshal(data, &stamp)
			return "kept", time.Time{}
		}

		_, _ = New(sessions, testWorkspace).RemoveFinishedRun("wf_a", cutoff, RemoveOptions{Keep: keep})

		if stamp["owner"] != "marotte" || stamp["hostId"] != hostID() || stamp["leaseToken"] == "" {
			t.Errorf("claim stamp = %v, want marotte's owner, host and a lease token", stamp)
		}
	})
}

func TestRemoveFinishedRun_LeavesATombstoneAndRestoresARecreatedRun(t *testing.T) {
	t.Run("a removed run reads as removed", func(t *testing.T) {
		_, sessions := store(t)
		writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_a", bucket: "b1", status: "failed", ended: longAgo})
		r := New(sessions, testWorkspace)

		if _, err := r.RemoveFinishedRun("wf_a", cutoff, RemoveOptions{}); err != nil {
			t.Fatalf("RemoveFinishedRun() error = %v", err)
		}
		runs, err := r.RunsOnDisk()
		if err != nil || len(runs) != 0 {
			t.Errorf("RunsOnDisk() = %v, %v; want the tombstone omitted", runs, err)
		}
		if !r.Tombstoned("wf_a") {
			t.Error("Tombstoned() = false after a removal")
		}
		if _, err := r.RemoveFinishedRun("wf_a", time.Now(), RemoveOptions{}); !errors.Is(err, ErrRunRemoved) {
			t.Errorf("second RemoveFinishedRun() error = %v, want ErrRunRemoved", err)
		}
	})
	t.Run("a run the engine re-created mid-removal is restored", func(t *testing.T) {
		_, sessions := store(t)
		runDir := writeRun(t, sessions, testWorkspace, fixtureRun{
			id: "wf_a", bucket: "b1", status: "failed",
			ended: longAgo, steps: []string{"sess_s1"},
		})
		r := New(sessions, testWorkspace)
		r.hook = func(st removalStage) {
			if st == stageRunMoved {
				writeFile(t, filepath.Join(runDir, runStateFileName), `{"status":"failed","rewritten":true}`)
			}
		}

		_, err := r.RemoveFinishedRun("wf_a", cutoff, RemoveOptions{})

		if !errors.Is(err, ErrRunReclaimed) {
			t.Fatalf("RemoveFinishedRun() error = %v, want ErrRunReclaimed", err)
		}
		state, _ := os.ReadFile(filepath.Join(runDir, runStateFileName))
		if !strings.Contains(string(state), "rewritten") {
			t.Errorf("state = %q, want the engine's write kept, not replaced", state)
		}
		if !exists(t, filepath.Join(runDir, sessionsListName)) {
			t.Error("sessions.json was not restored into the re-created run dir")
		}
		if exists(t, filepath.Join(runDir, runClaimName)) {
			t.Error("the removal's own claim was restored")
		}
		if !exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
			t.Error("a reclaimed run's step folder was moved")
		}
	})
}

func TestRemoveFinishedRun_ATombstoneOfAnotherProgramIsNotOurs(t *testing.T) {
	_, sessions := store(t)
	writeFile(t, filepath.Join(sessions, "b1", workflowsDirName, "wf_a"), "something else")
	r := New(sessions, testWorkspace)

	if r.Tombstoned("wf_a") {
		t.Error("Tombstoned() = true for a file marotte did not write")
	}
	if _, err := r.RemoveFinishedRun("wf_a", time.Now(), RemoveOptions{}); !errors.Is(err, ErrRunAbsent) {
		t.Errorf("RemoveFinishedRun() error = %v, want ErrRunAbsent", err)
	}
}

func TestRemoveFinishedRun_WorkDirRunGetsNoTombstone(t *testing.T) {
	_, sessions := store(t)
	work := t.TempDir()
	makeSessionIn(t, sessions, "b0", "sess_launch", time.Hour, `{}`)
	writeRun(t, sessions, work, fixtureRun{
		id: "wf_a", status: "failed", ended: longAgo, parent: "sess_launch", steps: []string{"sess_s1"},
	})

	got, err := New(sessions, work).RemoveFinishedRun("wf_a", cutoff, RemoveOptions{})

	if err != nil || got.Steps != 1 {
		t.Fatalf("RemoveFinishedRun() = %+v, %v; want the run and its step removed", got, err)
	}
	entries, _ := os.ReadDir(runStateIn(filepath.Join(work, ".kiro"), ""))
	if len(entries) != 0 {
		t.Errorf("the workspace's runs dir holds %v, want neither wf_a nor .removing-wf_a", entries)
	}
}

func TestRemoveFinishedRun_KeepsAStepAnotherRunLaunchedFrom(t *testing.T) {
	_, sessions := store(t)
	writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "failed", ended: longAgo,
		steps: []string{"sess_s1", "sess_s2"},
	})
	writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_child", bucket: "b1", status: "running", parent: "sess_s2",
		ended: time.Now(),
	})

	got, err := New(sessions, testWorkspace).RemoveFinishedRun("wf_a", cutoff, RemoveOptions{Held: map[string]struct{}{"sess_s1": {}}})

	if err != nil || got.Steps != 0 {
		t.Errorf("RemoveFinishedRun() = %+v, %v; want no step removed", got, err)
	}
	for _, id := range []string{"sess_s1", "sess_s2"} {
		if !exists(t, filepath.Join(sessions, "steps", id)) {
			t.Errorf("%s was removed: a held id and another run's launching session stay", id)
		}
	}
}

func TestRemoveFinishedRun_KeepsAStepALaterRunNamesAfterAnEarlierRemoval(t *testing.T) {
	_, sessions := store(t)
	r := New(sessions, testWorkspace)
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_old", bucket: "b1", status: "completed", ended: longAgo, steps: []string{"sess_o1"}})
	writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_b", bucket: "b1", status: "completed", ended: longAgo, steps: []string{"sess_b1", "sess_b2", "sess_b3"},
	})
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_other", bucket: "b1", status: "running", parent: "sess_x", ended: time.Now().Add(-time.Hour)})
	if _, err := r.RemoveFinishedRun("wf_old", cutoff, RemoveOptions{}); err != nil {
		t.Fatalf("Setup: RemoveFinishedRun(wf_old) = %v", err)
	}
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_child", bucket: "b1", status: "running", parent: "sess_b2", ended: time.Now()})
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_other", bucket: "b1", status: "running", parent: "sess_b3", ended: time.Now()})

	got, err := r.RemoveFinishedRun("wf_b", cutoff, RemoveOptions{})

	if err != nil || got.Steps != 1 {
		t.Errorf("RemoveFinishedRun(wf_b) = %+v, %v; want only sess_b1 removed", got, err)
	}
	for _, id := range []string{"sess_b2", "sess_b3"} {
		if !exists(t, filepath.Join(sessions, "steps", id)) {
			t.Errorf("%s was removed: a run created or rewritten after the reaper's last removal names it as its parent", id)
		}
	}
}

func TestTrimRunSteps_KeepsTheRunState(t *testing.T) {
	_, sessions := store(t)
	runDir := writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "completed",
		ended: longAgo, steps: []string{"sess_s1", "sess_s2"},
	})
	before, _ := os.ReadFile(filepath.Join(runDir, runStateFileName))
	r := New(sessions, testWorkspace)

	got, err := r.TrimRunSteps("wf_a", cutoff, RemoveOptions{})

	if err != nil || got.Steps != 2 {
		t.Fatalf("TrimRunSteps() = %+v, %v; want both steps removed", got, err)
	}
	after, _ := os.ReadFile(filepath.Join(runDir, runStateFileName))
	if string(after) != string(before) || exists(t, filepath.Join(runDir, runClaimName)) {
		t.Error("the trim changed the run state or left its claim")
	}
	if got, err := r.RemoveFinishedRun("wf_a", cutoff, RemoveOptions{}); err != nil || got.Steps != 0 {
		t.Errorf("a later RemoveFinishedRun() = %+v, %v; want the run dir removed with no steps left", got, err)
	}
	if exists(t, filepath.Join(runDir, runStateFileName)) {
		t.Error("the trimmed run's state survived its removal")
	}
}

func TestFinishRemovals(t *testing.T) {
	t.Run("a partly removed step folder in the trash is finished", func(t *testing.T) {
		home, sessions := store(t)
		left := filepath.Join(home, trashDirName, "wf_a-1", stepsDirName, "b1-sess_s1", "snapshots")
		writeFile(t, filepath.Join(left, "x"), "x")

		finished, failures := New(sessions, testWorkspace).FinishRemovals(time.Now())

		if finished != 1 || failures != 0 || !trashEmpty(t, home) {
			t.Errorf("FinishRemovals(time.Now()) = %d, %d; want the one entry finished", finished, failures)
		}
	})
	t.Run("a work-dir run left mid-removal is finished", func(t *testing.T) {
		_, sessions := store(t)
		work := t.TempDir()
		left := filepath.Join(runStateIn(filepath.Join(work, ".kiro"), ""), removingPrefix+"wf_a")
		writeFile(t, filepath.Join(left, runStateFileName), "{}")

		finished, _ := New(sessions, work).FinishRemovals(time.Now())

		if finished != 1 || exists(t, left) {
			t.Errorf("FinishRemovals(time.Now()) finished %d; %s exists = %v", finished, left, exists(t, left))
		}
	})
	t.Run("an entry a removal is filling is skipped", func(t *testing.T) {
		home, sessions := store(t)
		writeRun(t, sessions, testWorkspace, fixtureRun{
			id: "wf_a", bucket: "b1", status: "failed", ended: longAgo,
			steps: []string{"sess_s1"},
		})
		r := New(sessions, testWorkspace)
		var raced int
		r.hook = func(st removalStage) {
			if st == stageEntryMade {
				raced, _ = r.FinishRemovals(time.Now())
			}
		}

		got, err := r.RemoveFinishedRun("wf_a", cutoff, RemoveOptions{})

		if err != nil || got.Steps != 1 || got.StepFailures != 0 || raced != 0 {
			t.Errorf("RemoveFinishedRun() = %+v, %v with %d finished under it; want a clean removal", got, err, raced)
		}
		if exists(t, filepath.Join(sessions, "steps", "sess_s1")) || !trashEmpty(t, home) {
			t.Error("the removal left its step folder or its trash entry")
		}
	})
	t.Run("a tombstone goes after its TTL", func(t *testing.T) {
		_, sessions := store(t)
		young := filepath.Join(sessions, "b1", workflowsDirName, "wf_young")
		old := filepath.Join(sessions, "b1", workflowsDirName, "wf_old")
		writeFile(t, young, tombstonePrefix+"x")
		writeFile(t, old, tombstonePrefix+"x")
		setMtime(t, young, time.Now().Add(-23*time.Hour))
		setMtime(t, old, time.Now().Add(-25*time.Hour))

		New(sessions, testWorkspace).FinishRemovals(time.Now())

		if !exists(t, young) || exists(t, old) {
			t.Errorf("young kept = %v, old removed = %v; want 23 h kept and 25 h removed", exists(t, young), !exists(t, old))
		}
	})
	// KAS answers inspect and resume from memory for a run it loaded before the removal, so a tombstone past its TTL
	// stays while the engine process that may hold the run runs.
	t.Run("a tombstone past its TTL stays while the engine that started before it runs", func(t *testing.T) {
		_, sessions := store(t)
		before := filepath.Join(sessions, "b1", workflowsDirName, "wf_before")
		after := filepath.Join(sessions, "b1", workflowsDirName, "wf_after")
		writeFile(t, before, tombstonePrefix+"x")
		writeFile(t, after, tombstonePrefix+"x")
		setMtime(t, before, time.Now().Add(-50*time.Hour))
		setMtime(t, after, time.Now().Add(-30*time.Hour))
		r := New(sessions, testWorkspace)

		r.FinishRemovals(time.Time{})
		if !exists(t, before) || !exists(t, after) {
			t.Fatalf("with no engine: kept %v %v; want both tombstones kept", exists(t, before), exists(t, after))
		}
		r.FinishRemovals(time.Now().Add(-40 * time.Hour))

		if exists(t, before) || !exists(t, after) {
			t.Errorf("written before the engine start removed = %v, written after it kept = %v; want both true",
				!exists(t, before), exists(t, after))
		}
	})
	t.Run("a tombstone another pass removed first counts as neither removed nor failed", func(t *testing.T) {
		_, sessions := store(t)
		old := filepath.Join(sessions, "b1", workflowsDirName, "wf_old")
		writeFile(t, old, tombstonePrefix+"x")
		setMtime(t, old, time.Now().Add(-25*time.Hour))
		r := New(sessions, testWorkspace)
		r.hook = func(st removalStage) {
			if st == stageTombstoneFound {
				_ = os.Remove(old)
			}
		}

		finished, failures := r.FinishRemovals(time.Now())

		if finished != 0 || failures != 0 {
			t.Errorf("FinishRemovals(time.Now()) = %d, %d; want 0, 0 for a tombstone already gone", finished, failures)
		}
	})
	t.Run("two passes at once never share a leftover", func(t *testing.T) {
		home, sessions := store(t)
		writeFile(t, filepath.Join(home, trashDirName, "wf_a-1", "x"), "x")
		r := New(sessions, testWorkspace)
		leftovers := r.claimLeftovers()

		finished, failures := r.FinishRemovals(time.Now())

		if len(leftovers) != 1 || finished != 0 || failures != 0 {
			t.Errorf("first claim %d, a second pass meanwhile finished %d failed %d; want 1, 0, 0",
				len(leftovers), finished, failures)
		}
	})
}

func TestRemoveFinishedRun_AStepAnotherRemoverTookIsNoFailure(t *testing.T) {
	_, sessions := store(t)
	writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "failed", ended: longAgo,
		steps: []string{"sess_s1"},
	})
	r := New(sessions, testWorkspace)
	r.hook = func(st removalStage) {
		if st == stageStepFound {
			if err := os.RemoveAll(filepath.Join(sessions, "steps", "sess_s1")); err != nil {
				t.Error(err)
			}
		}
	}
	logs := captureLogs(t)

	got, err := r.RemoveFinishedRun("wf_a", cutoff, RemoveOptions{})

	if err != nil || got.Steps != 0 || got.StepFailures != 0 {
		t.Errorf("RemoveFinishedRun() = %+v, %v; want nothing moved and no failure", got, err)
	}
	if strings.Contains(logs.String(), "level=WARN") {
		t.Errorf("logs = %q, want no WARN", logs.String())
	}
}

func TestRemovers_ConcurrentOnOneStepFolder(t *testing.T) {
	for range 20 {
		_, sessions := store(t)
		writeRun(t, sessions, testWorkspace, fixtureRun{
			id: "wf_a", bucket: "b1", status: "failed", ended: longAgo,
			steps: []string{"sess_s1"},
		})
		r := New(sessions, testWorkspace)
		logs := captureLogs(t)
		var wg sync.WaitGroup
		var got RunRemoval
		var err error
		start := make(chan struct{})
		wg.Go(func() {
			<-start
			got, err = r.RemoveFinishedRun("wf_a", cutoff, RemoveOptions{})
		})
		wg.Go(func() {
			<-start
			r.Reap("sess_s1")
		})
		close(start)
		wg.Wait()

		if err != nil || got.StepFailures != 0 {
			t.Fatalf("RemoveFinishedRun() = %+v, %v; want no failure when another remover takes the folder", got, err)
		}
		if exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
			t.Fatal("the step folder survived both removers")
		}
		if out := logs.String(); strings.Contains(out, "level=WARN") {
			t.Fatalf("logs = %q, want no WARN from either remover", out)
		}
	}
}

func TestReap_MovesTheFolderOutOfTheBucketBeforeRemovingIt(t *testing.T) {
	home, sessions := store(t)
	makeSession(t, sessions, "h", "sess_gone", 0)
	r := New(sessions, testWorkspace)
	var inBucket, inTrash bool
	r.hook = func(st removalStage) {
		if st != stageFolderMoved {
			return
		}
		inBucket = exists(t, filepath.Join(sessions, "h", "sess_gone"))
		matches, _ := filepath.Glob(filepath.Join(home, trashDirName, "*", "sess_gone", sessionRecordName))
		inTrash = len(matches) == 1
	}

	r.Reap("sess_gone")

	if inBucket || !inTrash {
		t.Errorf("before deletion: in bucket %v, whole in trash %v; want it moved out whole", inBucket, inTrash)
	}
	if !trashEmpty(t, home) {
		t.Error("the trash entry survived the reap")
	}
}

func TestOrphanSweep_ReapsStepFoldersOfARemovedRun(t *testing.T) {
	_, sessions := store(t)
	makeSessionIn(t, sessions, "b1", "sess_left", 30*time.Minute, stepRecord("wf_gone"))
	writeFile(t, filepath.Join(sessions, "b1", workflowsDirName, "wf_gone"), tombstonePrefix+"x")

	if n := New(sessions, testWorkspace).sweep(map[string]struct{}{"sess_live": {}}); n != 1 {
		t.Errorf("sweep() = %d, want the step folder of a tombstoned run reaped", n)
	}
}

func TestRunCandidates(t *testing.T) {
	_, sessions := store(t)
	r := New(sessions, testWorkspace)
	failedEnd := time.Now().Add(-2 * 24 * time.Hour)
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_failed", bucket: "b1", status: "failed", ended: failedEnd})
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_done", bucket: "b1", status: "completed", ended: longAgo})
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_live", bucket: "b1", status: "running", ended: time.Now()})

	got, err := r.RunCandidates(time.Now().Add(-3 * 24 * time.Hour))
	if err != nil {
		t.Fatalf("RunCandidates() error = %v", err)
	}
	if len(got.Runs) != 1 || got.Runs[0].WorkflowID != "wf_done" {
		t.Fatalf("RunCandidates().Runs = %+v, want only wf_done decoded", got.Runs)
	}
	if !got.Runs[0].EndedAt.Equal(longAgo) {
		t.Errorf("EndedAt = %v, want %v", got.Runs[0].EndedAt, longAgo)
	}
	if _, ok := got.Skipped["wf_live"]; !ok {
		t.Errorf("Skipped = %v, want wf_live", got.Skipped)
	}
	if ts, ok := got.Skipped["wf_failed"]; !ok || !ts.Equal(failedEnd) {
		t.Errorf("Skipped[wf_failed] = %v, want its mtime %v", ts, failedEnd)
	}

	later := longAgo.Add(time.Hour)
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_skew", bucket: "b2", status: "completed", ended: later})
	setMtime(t, filepath.Join(sessions, "b2", workflowsDirName, "wf_skew", runStateFileName), longAgo)
	skew, err := New(filepath.Join(sessions), testWorkspace).RunCandidates(time.Now().Add(-3 * 24 * time.Hour))
	for _, s := range skew.Runs {
		if s.WorkflowID == "wf_skew" && (err != nil || !s.EndedAt.Equal(later)) {
			t.Errorf("EndedAt = %v, %v; want root.endedAt %v, the later of it and the mtime", s.EndedAt, err, later)
		}
	}
	if err := os.RemoveAll(filepath.Join(sessions, "b2")); err != nil {
		t.Fatal(err)
	}

	all, err := r.RunCandidates(time.Time{})
	if err != nil || len(all.Runs) != 3 {
		t.Fatalf("RunCandidates(zero) = %+v, %v; want every run decoded", all.Runs, err)
	}
	for _, s := range all.Runs {
		if s.WorkflowID == "wf_failed" && !s.EndedAt.Equal(failedEnd) {
			t.Errorf("a failed run's EndedAt = %v, want its state mtime %v: it carries no root.endedAt", s.EndedAt, failedEnd)
		}
	}
}

func TestDecodeRunState_RootMembers(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		ok         bool
	}{
		{name: "an endedAt string", body: `{"status":"completed","root":{"endedAt":"2026-11-01T10:00:00.000Z"}}`, ok: true},
		{name: "no root", body: `{"status":"failed"}`, ok: true},
		{name: "a root that is not an object", body: `{"status":"failed","root":7}`},
		{name: "an endedAt that is not a string", body: `{"status":"failed","root":{"endedAt":7}}`},
		{name: "a stopInitiator that is not a string", body: `{"status":"aborted","stopInitiator":1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, ok := decodeRunState([]byte(tc.body))
			if ok != tc.ok {
				t.Errorf("decodeRunState() ok = %v, want %v", ok, tc.ok)
			}
			if tc.name == "an endedAt string" && !s.EndedAt.Equal(time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)) {
				t.Errorf("EndedAt = %v, want 2026-11-01T10:00Z", s.EndedAt)
			}
		})
	}
}

func TestFinishedStatus(t *testing.T) {
	for status, want := range map[string]bool{
		"completed": true, "failed": true, "aborted": true,
		"running": false, "paused": false, "cancelled": false, "": false, "pending": false,
	} {
		if got := FinishedStatus(status); got != want {
			t.Errorf("FinishedStatus(%q) = %v, want %v", status, got, want)
		}
	}
}
