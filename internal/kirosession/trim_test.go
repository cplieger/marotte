//go:build linux

package kirosession

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/go/kirocli"
)

func TestTrimRunSteps_TrimMovesOnlyTheJudgedBucket(t *testing.T) {
	_, sessions := store(t)
	runDir := writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "completed", ended: longAgo, steps: []string{"sess_s1", "sess_s2"},
	})
	for _, id := range []string{"sess_s1", "sess_s2"} {
		makeSessionIn(t, sessions, "b2", id, time.Hour, stepRecordIn(testWorkspace, "wf_a"))
	}
	r := testReaper(t, sessions, testWorkspace)

	got, err := r.TrimRunSteps("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true, Bucket: "steps"})

	if err != nil || got.Steps != 2 {
		t.Fatalf("TrimRunSteps(steps) = %+v, %v; want the two folders of steps", got, err)
	}
	for _, id := range []string{"sess_s1", "sess_s2"} {
		if exists(t, filepath.Join(sessions, "steps", id)) {
			t.Errorf("steps/%s survived the trim of its bucket", id)
		}
		if !exists(t, filepath.Join(sessions, "b2", id, kirocli.SessionRecordName)) {
			t.Errorf("b2/%s moved: a trim of steps took another bucket's folder", id)
		}
	}
	setMtime(t, filepath.Join(runDir, runClaimName), time.Now().Add(-claimTTL-time.Second))
	if got, err := r.TrimRunSteps("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true, Bucket: "b2"}); err != nil || got.Steps != 2 {
		t.Errorf("TrimRunSteps(b2) = %+v, %v; want b2's two folders", got, err)
	}
}

func TestTrimRunSteps_ARunOverItsBudgetMovesNothing(t *testing.T) {
	for _, tc := range []struct {
		name   string
		budget int
		err    error
		moved  int
	}{
		{name: "over the budget", budget: 2, err: ErrOverBudget},
		{name: "inside the budget", budget: 3, moved: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, sessions := store(t)
			steps := []string{"sess_s1", "sess_s2", "sess_s3"}
			writeRun(t, sessions, testWorkspace, fixtureRun{
				id: "wf_a", bucket: "b1", status: "completed", ended: longAgo, steps: steps,
			})
			makeSessionIn(t, sessions, "b2", "sess_s1", time.Hour, stepRecordIn(testWorkspace, "wf_a"))
			r := testReaper(t, sessions, testWorkspace)

			got, err := r.TrimRunSteps("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true, Bucket: "steps", Budget: tc.budget})

			if !errors.Is(err, tc.err) || got.Steps != tc.moved {
				t.Fatalf("TrimRunSteps(Budget %d) = %+v, %v; want %d moved, error %v", tc.budget, got, err, tc.moved, tc.err)
			}
			left := 0
			for _, id := range steps {
				if exists(t, filepath.Join(sessions, "steps", id)) {
					left++
				}
			}
			if left != len(steps)-tc.moved {
				t.Errorf("%d folders left in steps, want %d", left, len(steps)-tc.moved)
			}
		})
	}
}

// fakeClaimClock makes claimNow answer now plus whatever skew answers.
func fakeClaimClock(t *testing.T, skew func() time.Duration) {
	t.Helper()
	start := time.Now()
	claimNow = func() time.Time { return start.Add(skew()) }
	t.Cleanup(func() { claimNow = time.Now })
}

func TestTrimRunSteps_StopsWhenItsClaimLapses(t *testing.T) {
	_, sessions := store(t)
	runDir := writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "completed", ended: longAgo, steps: []string{"sess_s1", "sess_s2", "sess_s3"},
	})
	r := testReaper(t, sessions, testWorkspace)
	claim := filepath.Join(runDir, runClaimName)
	kas := `{"owner":"kiro-cli","leaseToken":"retry"}`
	took := false
	fakeClaimClock(t, func() time.Duration {
		if !took && !exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
			took = true
			if err := os.Rename(claim, claim+".lapsed"); err != nil {
				t.Fatal(err)
			}
			writeFile(t, claim, kas)
		}
		if took {
			return claimTTL + time.Second
		}
		return 0
	})

	got, err := r.TrimRunSteps("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true, Bucket: "steps"})

	if !errors.Is(err, ErrRunOwned) || got.Steps != 1 {
		t.Fatalf("TrimRunSteps() = %+v, %v; want the first folder trimmed, then ErrRunOwned", got, err)
	}
	for _, id := range []string{"sess_s2", "sess_s3"} {
		if !exists(t, filepath.Join(sessions, "steps", id, kirocli.SessionRecordName)) {
			t.Errorf("%s moved after the claim lapsed and KAS took the run", id)
		}
	}
	if data, _ := os.ReadFile(claim); string(data) != kas {
		t.Errorf("run.claim = %q, want KAS's claim left as it wrote it", data)
	}
}

func TestTrimRunSteps_AJudgementPastTheClaimBudgetMovesNothing(t *testing.T) {
	_, sessions := store(t)
	writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "completed", ended: longAgo, steps: []string{"sess_s1"},
	})
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_b", bucket: "b1", status: "running", ended: time.Now()})
	r := testReaper(t, sessions, testWorkspace)
	var skew time.Duration
	fakeClaimClock(t, func() time.Duration { return skew })
	claimed := false
	r.hook = func(st removalStage) { claimed = claimed || st == stageClaimed }
	statState = func(path string) (stateStamp, error) {
		if claimed && skew == 0 {
			skew = runClaimBudget
		}
		return statStamp(path)
	}
	t.Cleanup(func() { statState = statStamp })

	got, err := r.TrimRunSteps("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true, Bucket: "steps"})

	if !errors.Is(err, ErrRunOwned) || got.Steps != 0 {
		t.Fatalf("TrimRunSteps() = %+v, %v; want ErrRunOwned with nothing moved after a parent scan past the budget", got, err)
	}
	if !exists(t, filepath.Join(sessions, "steps", "sess_s1", kirocli.SessionRecordName)) {
		t.Error("a step folder moved after the judgement outlasted the claim's budget")
	}
	for _, row := range journalOps(t, sessions) {
		if row.Op == opBegin {
			t.Errorf("journal holds %+v: a removal began on a claim past its budget", row)
		}
	}
}
