//go:build linux

package kirosession

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/go/kirocli"
)

// journalOps reads the journal on disk as its ops in file order.
func journalOps(t *testing.T, sessions string) []journalRow {
	t.Helper()
	f, err := os.Open(filepath.Join(filepath.Dir(sessions), ".test-config", journalName))
	if err != nil {
		t.Fatalf("open journal: %v", err)
	}
	defer f.Close()
	var out []journalRow
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var row journalRow
		if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
			t.Fatalf("journal line %q: %v", sc.Text(), err)
		}
		out = append(out, row)
	}
	return out
}

func TestRemoveFinishedRun_RecordsEveryMoveBeforeItLands(t *testing.T) {
	_, sessions := store(t)
	runDir := writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "failed", ended: longAgo, steps: []string{"sess_s1"},
	})
	r := testReaper(t, sessions, testWorkspace)
	var atMove []journalRow
	var stillThere bool
	r.hook = func(st removalStage) {
		if st == stageBeforeMove {
			atMove, stillThere = journalOps(t, sessions), exists(t, runDir)
		}
	}

	got, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})

	if err != nil || got.Steps != 1 {
		t.Fatalf("RemoveFinishedRun() = %+v, %v; want the run and its step removed", got, err)
	}
	if len(atMove) != 3 || atMove[0].Op != opStage || atMove[1].Op != opBegin || atMove[2].Op != opIntent ||
		atMove[2].Obj != objRun || !stillThere {
		t.Fatalf("journal at the move = %+v, run dir present %v; want the claim stage, begin and the run's intent, the dir not yet moved", atMove, stillThere)
	}
	begin := atMove[1]
	if len(begin.Locations) != 1 || begin.Locations[0].Bucket != "b1" || begin.Locations[0].Claim.Kind != claimOwn ||
		begin.Locations[0].Exec.NodeID != "wf_a" || len(begin.Steps) != 1 || begin.Steps[0].ID != "sess_s1" {
		t.Errorf("begin = %+v, want the b1 location with its own claim and execution, and the step sess_s1", begin)
	}
	ops := journalOps(t, sessions)
	if last := ops[len(ops)-1]; last.Op != opDone {
		t.Errorf("last journal op = %q, want done", last.Op)
	}
	if exists(t, runDir) {
		t.Error("the run dir is still in its bucket")
	}
}

func TestRemoveFinishedRun_AnUnreadableJournalMovesNothing(t *testing.T) {
	_, sessions := store(t)
	runDir := writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "failed", ended: longAgo, steps: []string{"sess_s1"},
	})
	r := testReaper(t, sessions, testWorkspace)
	r.journal.fail(errors.New("a failed sync"))

	_, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})

	if !errors.Is(err, ErrJournalUnread) {
		t.Errorf("RemoveFinishedRun() error = %v, want ErrJournalUnread", err)
	}
	if !exists(t, filepath.Join(runDir, kirocli.RunStateName)) || !exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
		t.Error("a removal with no durable record moved the run or its step")
	}
}

func TestRemoveFinishedRun_AFirstMoveThatNeverLandsIsAbandoned(t *testing.T) {
	home, sessions := store(t)
	runDir := writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "failed", ended: longAgo, steps: []string{"sess_s1"},
	})
	r := testReaper(t, sessions, testWorkspace)
	trash := filepath.Join(home, trashRootName)
	r.hook = func(st removalStage) {
		if st != stageBeforeMove {
			return
		}
		if err := os.RemoveAll(trash); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), trash); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true}); !errors.Is(err, ErrTrashRedirected) {
		t.Fatalf("RemoveFinishedRun() error = %v, want ErrTrashRedirected", err)
	}
	if !exists(t, filepath.Join(runDir, kirocli.RunStateName)) {
		t.Fatal("the run left its bucket though its move never landed")
	}
	if err := os.Remove(trash); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Settle(); err != nil {
		t.Fatalf("Settle: %v", err)
	}
	ops := journalOps(t, sessions)
	if last := ops[len(ops)-1]; last.Op != opAbandon {
		t.Errorf("last journal op = %q, want abandon", last.Op)
	}
	if !exists(t, filepath.Join(runDir, kirocli.RunStateName)) || !exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
		t.Error("recovery of an undecided removal touched the run or its step")
	}
	if r.Resolve("wf_a") != presenceReal {
		t.Errorf("Resolve() = %v, want the kept run real", r.Resolve("wf_a"))
	}
}

func TestResolve_ANewExecutionAtARemovedRunsNameIsReal(t *testing.T) {
	_, sessions := store(t)
	f := fixtureRun{id: "wf_a", bucket: "b1", status: "completed", ended: longAgo}
	runDir := writeRun(t, sessions, testWorkspace, f)
	r := testReaper(t, sessions, testWorkspace)
	if _, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true}); err != nil {
		t.Fatalf("Setup: RemoveFinishedRun: %v", err)
	}
	for _, tc := range []struct {
		name string
		run  fixtureRun
		want RunPresence
	}{
		{name: "the same execution written back", run: f, want: PresenceRemoved},
		{name: "a retry that finished later", run: fixtureRun{id: "wf_a", bucket: "b1", status: "completed", ended: time.Now()}, want: presenceReal},
		{name: "a retry still running", run: fixtureRun{id: "wf_a", bucket: "b1", status: "running", ended: longAgo}, want: presenceReal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeFile(t, filepath.Join(runDir, kirocli.RunStateName), stateBody(tc.run))
			if got := r.Resolve("wf_a"); got != tc.want {
				t.Errorf("Resolve() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTrimRunSteps_AClaimTakenDuringTheTrimPutsTheFolderBack(t *testing.T) {
	_, sessions := store(t)
	runDir := writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "completed", ended: longAgo, steps: []string{"sess_s1"},
	})
	r := testReaper(t, sessions, testWorkspace)
	calls := 0
	r.refs = func(string) (bool, error) {
		calls++
		if calls == 2 {
			claim := filepath.Join(runDir, runClaimName)
			if err := os.Rename(claim, claim+".aside"); err != nil {
				return false, err
			}
			writeFile(t, claim, `{"owner":"kiro-cli"}`)
		}
		return false, nil
	}

	_, err := r.TrimRunSteps("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true, Bucket: "steps"})

	if !errors.Is(err, ErrRunOwned) {
		t.Errorf("TrimRunSteps() error = %v, want ErrRunOwned", err)
	}
	if !exists(t, filepath.Join(sessions, "steps", "sess_s1", kirocli.SessionRecordName)) {
		t.Error("a step folder moved after another client took the run's claim")
	}
}

// An incomplete chat scan removes the run and moves no step: the steps are journaled owed before the decision, and
// a Settle moves them only once every chat's holds read, leaving each id a chat holds, a fresh reaper included.
func TestRemoveFinishedRun_AnIncompleteScanLeavesTheStepsOwed(t *testing.T) {
	_, sessions := store(t)
	runDir := writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "failed", ended: longAgo, steps: []string{"sess_s1", "sess_s2"},
	})
	s1, s2 := filepath.Join(sessions, "steps", "sess_s1"), filepath.Join(sessions, "steps", "sess_s2")
	unread := func() ([]string, error) { return nil, errors.New("a chat file cannot be read") }
	r := testReaper(t, sessions, testWorkspace)
	r.holds = unread

	got, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{})

	if err != nil || got.Steps != 0 || got.Owed != 2 {
		t.Fatalf("RemoveFinishedRun() = %+v, %v; want the run removed, no step moved and 2 owed", got, err)
	}
	if exists(t, runDir) || !exists(t, s1) || !exists(t, s2) {
		t.Fatalf("run dir %v, sess_s1 %v, sess_s2 %v: want the run gone and both steps kept",
			exists(t, runDir), exists(t, s1), exists(t, s2))
	}
	ops := journalOps(t, sessions)
	var owedAt, intentAt int
	for i, row := range ops {
		switch {
		case row.Op == opOwed:
			owedAt = i
			if len(row.IDs) != 2 || row.IDs[0] != "sess_s1" || row.IDs[1] != "sess_s2" {
				t.Errorf("owed row = %v, want sess_s1 and sess_s2", row.IDs)
			}
		case row.Op == opIntent && intentAt == 0:
			intentAt = i
		}
	}
	if owedAt == 0 || owedAt > intentAt {
		t.Errorf("journal = %+v; want the owed row after begin and before the run's intent", ops)
	}

	if _, err := r.Settle(); err != nil {
		t.Fatalf("Settle() with the chats unread = %v", err)
	}
	if !exists(t, s1) || !exists(t, s2) || journalOps(t, sessions)[len(journalOps(t, sessions))-1].Op == opDone {
		t.Fatal("a Settle that could not read every chat moved a step or closed the entry")
	}

	fresh := testReaper(t, sessions, testWorkspace)
	fresh.holds = func() ([]string, error) { return []string{"sess_s1"}, nil }
	if _, err := fresh.Settle(); err != nil {
		t.Fatalf("Settle() with the chats read = %v", err)
	}
	if !exists(t, s1) || exists(t, s2) {
		t.Errorf("sess_s1 %v, sess_s2 %v: want the held step kept and the other moved", exists(t, s1), exists(t, s2))
	}
	if last := journalOps(t, sessions); last[len(last)-1].Op != opDone {
		t.Errorf("last journal op = %q, want done", last[len(last)-1].Op)
	}
}

// A trim moves folders at once, so it needs every chat's holds: without them it refuses before any claim.
func TestTrimRunSteps_AnIncompleteScanMovesNothing(t *testing.T) {
	_, sessions := store(t)
	runDir := writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "failed", ended: longAgo, steps: []string{"sess_s1"},
	})
	r := testReaper(t, sessions, testWorkspace)

	_, err := r.TrimRunSteps("wf_a", rAt(cutoff), RemoveOptions{Bucket: "steps"})

	if !errors.Is(err, errHoldsUnread) {
		t.Fatalf("TrimRunSteps() = %v, want errHoldsUnread", err)
	}
	if !exists(t, runDir) || !exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
		t.Error("a refused trim moved the run or its step")
	}
	if _, err := os.Stat(filepath.Join(runDir, runClaimName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused trim left a claim: %v", err)
	}
}
