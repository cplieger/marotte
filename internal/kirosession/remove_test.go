//go:build linux

package kirosession

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/go/kirocli"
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

// runIntentN is a one-location run removal's run intent: its claim stage is row 1.
const runIntentN = 2

// createExclusive creates path as KAS's claimMarker does, failing when any file holds the name.
func createExclusive(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	return f.Close()
}

func trashEmpty(t *testing.T, home string) bool {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(home, trashRootName))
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

	got, err := testReaper(t, sessions, testWorkspace).RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})
	if err != nil {
		t.Fatalf("RemoveFinishedRun() error = %v", err)
	}
	if got.Steps != 2 || got.StepFailures != 0 {
		t.Errorf("RemoveFinishedRun() = %+v, want 2 steps and no failure", got)
	}
	if info, err := os.Lstat(runDir); err == nil {
		t.Errorf("run dir: %v, %v; want it gone", info, err)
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

	if _, err := testReaper(t, sessions, testWorkspace).RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true}); err != nil {
		t.Fatalf("RemoveFinishedRun() error = %v", err)
	}
	if exists(t, filepath.Join(sessions, "cli", "sess_s1.history")) {
		t.Error("the moved step's sidecar was left behind")
	}
}

// TestRemoveFinishedRun_SyncsEachMoveOnce counts the directory syncs of a removal's moves: each source parent is
// synced once by the move that left it, never again by the check that follows a move this process saw land.
func TestRemoveFinishedRun_SyncsEachMoveOnce(t *testing.T) {
	_, sessions := store(t)
	runDir := writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "completed", ended: longAgo, steps: []string{"sess_s1", "sess_s2"},
	})
	r := testReaper(t, sessions, testWorkspace)
	var mu sync.Mutex
	syncs := map[string]int{}
	prev := fsync
	fsync = func(fd int) error {
		if p, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(fd)); err == nil {
			mu.Lock()
			syncs[p]++
			mu.Unlock()
		}
		return prev(fd)
	}
	t.Cleanup(func() { fsync = prev })

	if _, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true}); err != nil {
		t.Fatalf("RemoveFinishedRun() error = %v", err)
	}
	for dir, want := range map[string]int{
		filepath.Join(sessions, "steps"): 2, filepath.Join(sessions, "cli"): 2, filepath.Dir(runDir): 1,
	} {
		if got := syncs[dir]; got != want {
			t.Errorf("%s synced %d times; want %d, one per object moved out of it", dir, got, want)
		}
	}
}

// TestRemoveFinishedRun_AnUnsyncedRunMoveIsSyncedBeforeMoved: a run-dir move that landed while its parent's sync
// failed is not recorded moved until a later sync of that parent succeeds.
func TestRemoveFinishedRun_AnUnsyncedRunMoveIsSyncedBeforeMoved(t *testing.T) {
	_, sessions := store(t)
	runDir := writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "completed", ended: longAgo, steps: []string{"sess_s1"},
	})
	r := testReaper(t, sessions, testWorkspace)
	failSyncOf(t, filepath.Dir(runDir))

	_, _ = r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})
	for _, row := range journalOps(t, sessions) {
		if row.Op == opMoved && row.N == runIntentN {
			t.Fatal("the run dir was recorded moved while its parent's sync kept failing")
		}
	}
}

// TestRemoveFinishedRun_ListsSessionsCLIOnce counts a removal's listings of sessions/cli: one for the run, however
// many steps it moves, and every moved step's sidecars still go, a same-prefix session's stay.
func TestRemoveFinishedRun_ListsSessionsCLIOnce(t *testing.T) {
	_, sessions := store(t)
	writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "completed", ended: longAgo,
		steps: []string{"sess_s1", "sess_s2", "sess_s3"},
	})
	writeFile(t, filepath.Join(sessions, "cli", "sess_s1.json"), "{}")
	writeFile(t, filepath.Join(sessions, "cli", "sess_s10.history"), "x")
	r := testReaper(t, sessions, testWorkspace)
	cli := filepath.Join(sessions, "cli")
	listings := 0
	prev := listNames
	listNames = func(d *dirHandle) ([]string, error) {
		if d.path == cli {
			listings++
		}
		return prev(d)
	}
	t.Cleanup(func() { listNames = prev })

	if _, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true}); err != nil {
		t.Fatalf("RemoveFinishedRun() error = %v", err)
	}
	if listings != 1 {
		t.Errorf("sessions/cli listed %d times; want once for the removal's 3 steps", listings)
	}
	for _, name := range []string{"sess_s1.history", "sess_s1.json", "sess_s2.history", "sess_s3.history"} {
		if exists(t, filepath.Join(cli, name)) {
			t.Errorf("%s stayed; want every moved step's sidecar gone", name)
		}
	}
	if !exists(t, filepath.Join(cli, "sess_s10.history")) {
		t.Error("sess_s10.history went with sess_s1; want only a step's own sidecars")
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

			got, err := testReaper(t, sessions, testWorkspace).RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})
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

			_, err := testReaper(t, sessions, testWorkspace).RemoveFinishedRun("wf_a", rAt(time.Now()), RemoveOptions{ScanComplete: true})

			if !errors.Is(err, ErrRunNotFinished) {
				t.Errorf("RemoveFinishedRun() error = %v, want ErrRunNotFinished", err)
			}
			if !exists(t, filepath.Join(dir, kirocli.RunStateName)) || !exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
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

	_, err := testReaper(t, sessions, testWorkspace).RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})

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

			_, err := testReaper(t, sessions, testWorkspace).RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})

			if !errors.Is(err, tc.wantErr) {
				t.Errorf("RemoveFinishedRun() error = %v, want %v", err, tc.wantErr)
			}
			if !exists(t, filepath.Join(runDir, kirocli.RunStateName)) || !exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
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
	until := rAt(time.Now().Add(time.Hour))
	var sawClaim bool
	keep := func(s RunState) (string, R) {
		sawClaim = exists(t, filepath.Join(runDir, runClaimName))
		if s.WorkflowID != "wf_a" || s.Status != "failed" {
			t.Errorf("Keep got %+v, want the fresh state of wf_a", s)
		}
		return "a retry is in flight", until
	}

	_, err := testReaper(t, sessions, testWorkspace).RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true, Keep: keep})

	var kept *KeptError
	if !errors.As(err, &kept) || !errors.Is(err, ErrRunKept) || kept.Why != "a retry is in flight" || kept.Until != until {
		t.Errorf("RemoveFinishedRun() error = %v, want a KeptError carrying why and until", err)
	}
	if !sawClaim {
		t.Error("Keep ran without the removal holding run.claim")
	}
	if !exists(t, filepath.Join(runDir, runClaimName)) {
		t.Error("the published claim was removed on a keep; it must stay until it lapses")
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
		r := testReaper(t, sessions, testWorkspace)
		claimed := false
		r.hook = func(st removalStage) { claimed = claimed || st == stageClaimed }

		_, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})

		if !errors.Is(err, ErrRunOwned) {
			t.Errorf("RemoveFinishedRun() error = %v, want ErrRunOwned", err)
		}
		if claimed {
			t.Error("the removal took run.claim on a run whose settlement KAS still owes, which would make that settlement fail")
		}
		if err := createExclusive(filepath.Join(runDir, runClaimName)); err != nil {
			t.Errorf("KAS's settlement claim after the refusal: %v, want it free", err)
		}
	})
	t.Run("with SettleBound before the end the pending cleanup keeps the run", func(t *testing.T) {
		_, sessions := store(t)
		writeRun(t, sessions, testWorkspace, fixtureRun{
			id: "wf_a", bucket: "b1", status: "completed",
			ended: longAgo, cleanup: "pending", cleanupAt: longAgo.Add(-time.Second),
		})

		_, err := testReaper(t, sessions, testWorkspace).RemoveFinishedRun("wf_a", rAt(cutoff),
			RemoveOptions{ScanComplete: true, SettleBound: rAt(longAgo.Add(-time.Minute))})

		if !errors.Is(err, ErrRunOwned) {
			t.Errorf("RemoveFinishedRun() error = %v, want ErrRunOwned: the bound is a minute before the run's end", err)
		}
	})
	t.Run("with SettleBound after the end the pending cleanup lets the run go", func(t *testing.T) {
		_, sessions := store(t)
		writeRun(t, sessions, testWorkspace, fixtureRun{
			id: "wf_a", bucket: "b1", status: "completed",
			ended: longAgo, cleanup: "pending", cleanupAt: longAgo.Add(-time.Second),
		})

		got, err := testReaper(t, sessions, testWorkspace).RemoveFinishedRun("wf_a", rAt(cutoff),
			RemoveOptions{ScanComplete: true, SettleBound: rAt(time.Now().Add(-10 * time.Minute))})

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

	if _, err := testReaper(t, sessions, testWorkspace).RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true}); err != nil {
		t.Errorf("RemoveFinishedRun() error = %v, want a user-cancelled run with a settled cleanup removed", err)
	}
}

func TestRemoveFinishedRun_ARemovedRunReadsAsRemoved(t *testing.T) {
	t.Run("nothing at its name", func(t *testing.T) {
		_, sessions := store(t)
		writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_a", bucket: "b1", status: "failed", ended: longAgo})
		r := testReaper(t, sessions, testWorkspace)

		if _, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true}); err != nil {
			t.Fatalf("RemoveFinishedRun() error = %v", err)
		}
		if got := r.Resolve("wf_a"); got != PresenceRemoved {
			t.Errorf("Resolve() = %v, want PresenceRemoved", got)
		}
		if _, err := r.RemoveFinishedRun("wf_a", rAt(time.Now()), RemoveOptions{ScanComplete: true}); !errors.Is(err, ErrRunRemoved) {
			t.Errorf("second RemoveFinishedRun() error = %v, want ErrRunRemoved", err)
		}
	})
	t.Run("a write-back after the move is a copy that keeps the steps", func(t *testing.T) {
		_, sessions := store(t)
		f := fixtureRun{id: "wf_a", bucket: "b1", status: "failed", ended: longAgo, steps: []string{"sess_s1"}}
		runDir := writeRun(t, sessions, testWorkspace, f)
		r := testReaper(t, sessions, testWorkspace)
		r.settleHook = func(point string, n int) error {
			if point == pointSource && n == runIntentN {
				writeFile(t, filepath.Join(runDir, kirocli.RunStateName), stateBody(f))
			}
			return nil
		}

		got, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})

		if err != nil || got.Steps != 0 {
			t.Fatalf("RemoveFinishedRun() = %+v, %v; want the run removed and its step kept", got, err)
		}
		if !exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
			t.Error("a step the written-back copy names was moved")
		}
		if got := r.Resolve("wf_a"); got != PresenceRemoved {
			t.Errorf("Resolve() = %v, want PresenceRemoved for the removed execution written back", got)
		}
	})
}

// Every run read asks Resolve, so with no removal of the id a run directory answers Real without its state being
// read: one that does not decode proves the state was never parsed.
func TestResolve_ARunNoRemovalNamesIsRealWithoutReadingItsState(t *testing.T) {
	_, sessions := store(t)
	writeFile(t, filepath.Join(sessions, "b1", kirocli.WorkflowsDirName, "wf_a", kirocli.RunStateName), "{not json")
	r := testReaper(t, sessions, testWorkspace)

	if got := r.Resolve("wf_a"); got != presenceReal {
		t.Errorf("Resolve() = %v, want presenceReal", got)
	}
}

func TestRemoveFinishedRun_ANonDirectoryAtTheNameIsUnproved(t *testing.T) {
	_, sessions := store(t)
	writeFile(t, filepath.Join(sessions, "b1", kirocli.WorkflowsDirName, "wf_a"), "something else")
	r := testReaper(t, sessions, testWorkspace)

	if got := r.Resolve("wf_a"); got != presenceUnknown {
		t.Errorf("Resolve() = %v, want presenceUnknown", got)
	}
	if _, err := r.RemoveFinishedRun("wf_a", rAt(time.Now()), RemoveOptions{ScanComplete: true}); !errors.Is(err, ErrRunUnproved) {
		t.Errorf("RemoveFinishedRun() error = %v, want ErrRunUnproved", err)
	}
}

func TestRemoveFinishedRun_RemovesAWorkDirRun(t *testing.T) {
	_, sessions := store(t)
	work := t.TempDir()
	makeSessionIn(t, sessions, "b0", "sess_launch", time.Hour, `{}`)
	writeRun(t, sessions, work, fixtureRun{
		id: "wf_a", status: "failed", ended: longAgo, parent: "sess_launch", steps: []string{"sess_s1"},
	})

	got, err := testReaper(t, sessions, work).RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})

	if err != nil || got.Steps != 1 {
		t.Fatalf("RemoveFinishedRun() = %+v, %v; want the run and its step removed", got, err)
	}
	entries, _ := os.ReadDir(runStateIn(filepath.Join(work, ".kiro"), ""))
	if len(entries) != 0 {
		t.Errorf("the workspace's runs dir holds %v, want it empty", entries)
	}
	if trash, _ := os.ReadDir(filepath.Join(work, ".kiro", trashRootName)); len(trash) != 0 {
		t.Errorf("the work dir's trash holds %v, want the run freed", trash)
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

	got, err := testReaper(t, sessions, testWorkspace).RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true, Held: map[string]struct{}{"sess_s1": {}}})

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
	r := testReaper(t, sessions, testWorkspace)
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_old", bucket: "b1", status: "completed", ended: longAgo, steps: []string{"sess_o1"}})
	writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_b", bucket: "b1", status: "completed", ended: longAgo, steps: []string{"sess_b1", "sess_b2", "sess_b3"},
	})
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_other", bucket: "b1", status: "running", parent: "sess_x", ended: time.Now().Add(-time.Hour)})
	if _, err := r.RemoveFinishedRun("wf_old", rAt(cutoff), RemoveOptions{ScanComplete: true}); err != nil {
		t.Fatalf("Setup: RemoveFinishedRun(wf_old) = %v", err)
	}
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_child", bucket: "b1", status: "running", parent: "sess_b2", ended: time.Now()})
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_other", bucket: "b1", status: "running", parent: "sess_b3", ended: time.Now()})

	got, err := r.RemoveFinishedRun("wf_b", rAt(cutoff), RemoveOptions{ScanComplete: true})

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
	before, _ := os.ReadFile(filepath.Join(runDir, kirocli.RunStateName))
	r := testReaper(t, sessions, testWorkspace)

	got, err := r.TrimRunSteps("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true, Bucket: "steps"})

	if err != nil || got.Steps != 2 {
		t.Fatalf("TrimRunSteps() = %+v, %v; want both steps removed", got, err)
	}
	after, _ := os.ReadFile(filepath.Join(runDir, kirocli.RunStateName))
	if string(after) != string(before) {
		t.Error("the trim changed the run state")
	}
	setMtime(t, filepath.Join(runDir, runClaimName), time.Now().Add(-claimTTL-time.Second))
	if got, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true}); err != nil || got.Steps != 0 {
		t.Errorf("a later RemoveFinishedRun() = %+v, %v; want the run dir removed with no steps left", got, err)
	}
	if exists(t, filepath.Join(runDir, kirocli.RunStateName)) {
		t.Error("the trimmed run's state survived its removal")
	}
}

func TestRemoveFinishedRun_AStepAnotherRemoverTookIsNoFailure(t *testing.T) {
	_, sessions := store(t)
	writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "failed", ended: longAgo,
		steps: []string{"sess_s1"},
	})
	r := testReaper(t, sessions, testWorkspace)
	r.settleHook = func(point string, n int) error {
		if point == pointSource && n == runIntentN {
			return os.RemoveAll(filepath.Join(sessions, "steps", "sess_s1"))
		}
		return nil
	}
	logs := captureLogs(t)

	got, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})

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
		r := testReaper(t, sessions, testWorkspace)
		logs := captureLogs(t)
		var wg sync.WaitGroup
		var got RunRemoval
		var err error
		start := make(chan struct{})
		wg.Go(func() {
			<-start
			got, err = r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})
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
	r := testReaper(t, sessions, testWorkspace)
	var inBucket, inTrash, freeing bool
	r.settleHook = func(point string, _ int) error {
		// The folder is freed before its sidecar, so the first free is the folder's.
		if point == pointFree && !freeing {
			freeing = true
			inBucket = exists(t, filepath.Join(sessions, "h", "sess_gone"))
			matches, _ := filepath.Glob(filepath.Join(home, trashRootName, "sess_gone-*", kirocli.SessionRecordName))
			inTrash = len(matches) == 1
		}
		return nil
	}

	r.Reap("sess_gone")

	if inBucket || !inTrash {
		t.Errorf("before deletion: in bucket %v, whole in trash %v; want it moved out whole", inBucket, inTrash)
	}
	if !trashEmpty(t, home) {
		t.Error("the trash entry survived the reap")
	}
}

func TestRunCandidates(t *testing.T) {
	_, sessions := store(t)
	r := testReaper(t, sessions, testWorkspace)
	failedEnd := time.Now().Add(-2 * 24 * time.Hour)
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_failed", bucket: "b1", status: "failed", ended: failedEnd})
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_done", bucket: "b1", status: "completed", ended: longAgo})
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_live", bucket: "b1", status: "running", ended: time.Now()})
	writeFile(t, filepath.Join(sessions, "b1", kirocli.WorkflowsDirName, "wf_torn", kirocli.RunStateName), "{")

	got, err := r.RunCandidates(3 * 24 * time.Hour)
	if err != nil {
		t.Fatalf("RunCandidates() error = %v", err)
	}
	if len(got.Runs) != 1 || got.Runs[0].WorkflowID != "wf_done" {
		t.Fatalf("RunCandidates().Runs = %+v, want only wf_done past the window", got.Runs)
	}
	if d := time.Duration(got.Runs[0].EndedAt - rAt(longAgo)); d < -time.Second || d > time.Second {
		t.Errorf("EndedAt = %d, want the first ledger's backlog seed, its mtime %d", got.Runs[0].EndedAt, rAt(longAgo))
	}
	if end, ok := got.Waiting["wf_failed"]; !ok || time.Duration(end-rAt(failedEnd)).Abs() > time.Second {
		t.Errorf("Waiting = %v, want wf_failed at its mtime %d", got.Waiting, rAt(failedEnd))
	}
	if _, ok := got.Waiting["wf_live"]; ok {
		t.Error("a live run is waiting; only finished runs have an end")
	}
	if got.Locations != 4 || len(got.Corrupt) != 1 {
		t.Errorf("Locations = %d, Corrupt = %v; want every location read and the torn state listed", got.Locations, got.Corrupt)
	}
	if d := time.Duration(got.Cutoff - (got.Clock.RNow - R(3*24*time.Hour))); d != 0 {
		t.Errorf("Cutoff = %d, want R_now less the window", got.Cutoff)
	}

	// After the first pass an end is the first observation's R_now, whatever KAS stamped.
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_new", bucket: "b2", status: "completed", ended: longAgo})
	next, err := r.RunCandidates(3 * 24 * time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if end, ok := next.Waiting["wf_new"]; !ok || end < got.Clock.RNow {
		t.Errorf("Waiting[wf_new] = %d, %v; want an end at or after the last pass's R_now %d", end, ok, got.Clock.RNow)
	}
	if len(next.Runs) != 1 || next.Runs[0].EndedAt != got.Runs[0].EndedAt {
		t.Errorf("Runs = %+v, want wf_done at its recorded end %d", next.Runs, got.Runs[0].EndedAt)
	}

	if _, err := New(sessions, testWorkspace).RunCandidates(time.Hour); !errors.Is(err, errClockUnknown) {
		t.Errorf("RunCandidates() with no ledger error = %v, want errClockUnknown", err)
	}
}

// The end ledger keys a location by its run dir, so two locations of one id keep their own ends, and a run whose
// copies end apart is a candidate by each.
func TestRunCandidates_EachLocationKeepsItsOwnEnd(t *testing.T) {
	_, sessions := store(t)
	r := testReaper(t, sessions, testWorkspace)
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_a", bucket: "b1", status: "completed", ended: longAgo})
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_a", bucket: "b2", status: "completed", ended: time.Now().Add(-time.Hour)})

	got, err := r.RunCandidates(3 * 24 * time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Runs) != 1 || got.Runs[0].WorkflowID != "wf_a" {
		t.Fatalf("Runs = %+v, want the old copy", got.Runs)
	}
	if _, ok := got.Waiting["wf_a"]; !ok {
		t.Errorf("Waiting = %v, want the recent copy of wf_a", got.Waiting)
	}
}

// A state rewritten with its stamp unchanged inside one timestamp tick is decoded again: the cache serves a stamp
// only once it has settled.
func TestRunCandidates_ARecentStampIsDecodedAgain(t *testing.T) {
	_, sessions := store(t)
	r := testReaper(t, sessions, testWorkspace)
	path := filepath.Join(sessions, "b1", kirocli.WorkflowsDirName, "wf_a", kirocli.RunStateName)
	writeFile(t, path, `{"status":"running","workspacePath":"`+testWorkspace+`"}`)
	held, err := statStamp(path)
	if err != nil {
		t.Fatal(err)
	}
	prev := statState
	statState = func(string) (stateStamp, error) { return held, nil }
	t.Cleanup(func() { statState = prev })
	if _, err := r.RunCandidates(time.Hour); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, `{"status":"failed","workspacePath":"`+testWorkspace+`"}`)

	got, err := r.RunCandidates(time.Hour)
	if _, ok := got.Waiting["wf_a"]; err != nil || !ok {
		t.Errorf("RunCandidates() = %+v, %v; want the rewritten failed state read, not the cached running one", got, err)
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
			if tc.name == "an endedAt string" && !s.rootEnded.Equal(time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)) {
				t.Errorf("rootEnded = %v, want 2026-11-01T10:00Z", s.rootEnded)
			}
		})
	}
}

func TestFinishedStatus(t *testing.T) {
	for status, want := range map[string]bool{
		"completed": true, "failed": true, "aborted": true,
		"running": false, "paused": false, "cancelled": false, "": false, "pending": false,
	} {
		if got := finishedStatus(status); got != want {
			t.Errorf("finishedStatus(%q) = %v, want %v", status, got, want)
		}
	}
}

// youngReaper is a test reaper whose first ledger lands on a boot an hour old, so the backlog waits for a trusted
// pass; the boot id is boot-1 until the test changes *id.
func youngReaper(t *testing.T, sessions string) (*Reaper, *fakeClock, *string) {
	t.Helper()
	c := newFakeClock(t)
	id := "boot-1"
	prevID := bootIDNow
	bootIDNow = func() (string, error) { return id, nil }
	t.Cleanup(func() { bootIDNow = prevID })
	return testReaper(t, sessions, testWorkspace), c, &id
}

// A young first ledger holds the backlog pending: no candidate, no aged removal until the clock is trusted, while a
// person's delete, which reads no age, removes it.
func TestRunCandidates_AYoungFirstLedgerHoldsTheBacklogPending(t *testing.T) {
	_, sessions := store(t)
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_old", bucket: "b1", status: "failed", ended: longAgo})
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_del", bucket: "b1", status: "failed", ended: longAgo})
	r, _, _ := youngReaper(t, sessions)

	got, err := r.RunCandidates(time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got.Pending)
	if len(got.Runs) != 0 || !slices.Equal(got.Pending, []string{"wf_del", "wf_old"}) || got.Clock.Trusted {
		t.Errorf("Runs = %+v, Pending = %v, Trusted = %v; want both runs pending on an untrusted clock",
			got.Runs, got.Pending, got.Clock.Trusted)
	}

	_, err = r.RemoveFinishedRun("wf_old", got.Cutoff, RemoveOptions{ScanComplete: true})
	var kept *KeptError
	if !errors.As(err, &kept) || kept.Until != got.Clock.TrustedAt {
		t.Errorf("aged removal of a pending run = %v, want ErrRunKept until the clock is trusted at %d", err, got.Clock.TrustedAt)
	}
	if _, err := r.RemoveFinishedRun("wf_del", AnyEnd, RemoveOptions{ScanComplete: true}); err != nil {
		t.Errorf("a person's delete of a pending run = %v, want it removed", err)
	}
}

// After a reboot no pass has set the new boot's base, so an aged removal keeps the run and a person's delete still
// removes.
func TestRemoveFinishedRun_AnUnknownClockKeepsAnAgedRemoval(t *testing.T) {
	_, sessions := store(t)
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_a", bucket: "b1", status: "failed", ended: longAgo})
	r, c, id := youngReaper(t, sessions)
	c.boot = 2 * day
	*id = "boot-2"

	_, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})

	var kept *KeptError
	if !errors.As(err, &kept) || kept.Why != "clock" {
		t.Errorf("aged removal with no clock = %v, want ErrRunKept for the clock", err)
	}
	if _, err := r.RemoveFinishedRun("wf_a", AnyEnd, RemoveOptions{ScanComplete: true}); err != nil {
		t.Errorf("a person's delete with no clock = %v, want it removed", err)
	}
}
