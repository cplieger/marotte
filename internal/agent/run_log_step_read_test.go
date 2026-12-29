package agent

import (
	"fmt"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
	"github.com/cplieger/marotte/internal/translate"
)

// stepReadLog opens `steps` step turns of `perStep` sealed entries each on run wf1 and leaves the
// last one open. It answers the path of the first step.
func stepReadLog(t *testing.T, r *runLog, steps, perStep int) string {
	t.Helper()
	ctx := t.Context()
	for i := range steps {
		path := fmt.Sprintf("root/lane-%d:build", i)
		turn, _, err := r.open(ctx, &translate.RunStep{RunID: "wf1", NodePath: path, SessionID: fmt.Sprintf("sess-%d", i)}, "c-1")
		if err != nil {
			t.Fatalf("Setup: open %s: %v", path, err)
		}
		for j := range perStep - 1 {
			if _, err := turn.ModelSwitched(ctx, &marotte.EntryModelSwitched{From: fmt.Sprintf("m-%d", j), To: fmt.Sprintf("m-%d", j+1)}); err != nil {
				t.Fatalf("Setup: append to %s: %v", path, err)
			}
		}
	}
	return "root/lane-0:build"
}

// A step read decodes the step's turns, not the run's log: its cost is the same on a run of one
// step and on a run of 200.
func TestRunLog_AStepReadCostsTheStepNotTheRun(t *testing.T) {
	if !testsupport.Alone(t) {
		return
	}
	small := newRunLog(testsupport.ChatDB(t, t.TempDir()))
	path := stepReadLog(t, small, 1, 40)
	large := newRunLog(testsupport.ChatDB(t, t.TempDir()))
	stepReadLog(t, large, 200, 40)
	ctx := t.Context()
	read := func(r *runLog) func() {
		return func() {
			entries, _, _, found, err := r.stepTurns(ctx, "wf1", path)
			if err != nil || !found || len(entries) != 40 {
				t.Fatalf("stepTurns = %d entries, found %v, err %v; want the step's 40", len(entries), found, err)
			}
		}
	}

	one := testing.AllocsPerRun(3, read(small))
	many := testing.AllocsPerRun(3, read(large))

	if many > one*2 {
		t.Fatalf("a step read allocates %.0f times on a 200-step run against %.0f on a 1-step run; want the step's cost on both", many, one)
	}
}

// A live frame of the run is never held behind a step read's decode: the decode runs outside the
// run log's lock and the entry log's.
func TestRunLog_AnAppendLandsWhileAStepReadDecodes(t *testing.T) {
	r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
	path := stepReadLog(t, r, 3, 200)
	live := r.turn("wf1", "root/lane-2:build")
	ctx := t.Context()
	appended := make(chan error, 1)
	reached := false
	stepReadHook = func() {
		reached = true
		go func() {
			_, err := live.ModelSwitched(ctx, &marotte.EntryModelSwitched{From: "a", To: "b"})
			appended <- err
		}()
		select {
		case err := <-appended:
			if err != nil {
				t.Errorf("append during the decode: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("an append waited on a step read's decode")
		}
	}
	t.Cleanup(func() { stepReadHook = nil })

	entries, _, _, found, err := r.stepTurns(ctx, "wf1", path)

	if !reached {
		t.Fatal("the step read never decoded outside its locks")
	}
	if err != nil || !found || len(entries) != 200 {
		t.Fatalf("stepTurns = %d entries, found %v, err %v; want the step's 200", len(entries), found, err)
	}
}

// A live frame of the run is never held behind a turn range read's decode either.
func TestRunLog_AnAppendLandsWhileATurnRangeDecodes(t *testing.T) {
	r := newRunLog(testsupport.ChatDB(t, t.TempDir()))
	path := stepReadLog(t, r, 3, 200)
	live := r.turn("wf1", "root/lane-2:build")
	ctx := t.Context()
	whole, _, _, _, err := r.stepTurns(ctx, "wf1", path)
	if err != nil || len(whole) != 200 {
		t.Fatalf("Setup: stepTurns = %d entries, err %v; want the step's 200", len(whole), err)
	}
	turn, from := whole[0].Turn, whole[1].Seq
	appended := make(chan error, 1)
	reached := false
	stepReadHook = func() {
		reached = true
		go func() {
			_, err := live.ModelSwitched(ctx, &marotte.EntryModelSwitched{From: "a", To: "b"})
			appended <- err
		}()
		select {
		case err := <-appended:
			if err != nil {
				t.Errorf("append during the decode: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("an append waited on a turn range read's decode")
		}
	}
	t.Cleanup(func() { stepReadHook = nil })

	entries, _, _, found, err := r.turnRange(ctx, "wf1", turn, from)

	if !reached {
		t.Fatal("the turn range read never decoded outside its locks")
	}
	if err != nil || !found || len(entries) != 199 {
		t.Fatalf("turnRange(from its second entry) = %d entries, found %v, err %v; want the turn's 199 past its turn_open", len(entries), found, err)
	}
}
