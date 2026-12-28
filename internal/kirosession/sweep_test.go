package kirosession

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/go/kirocli"
)

type holderFunc func(context.Context) ([]string, error)

func (f holderFunc) HeldSessions(ctx context.Context) ([]string, error) { return f(ctx) }

var _ Holder = holderFunc(nil)

func holding(ids ...string) Holder {
	return holderFunc(func(context.Context) ([]string, error) { return ids, nil })
}

func failing(err error) Holder {
	return holderFunc(func(context.Context) ([]string, error) { return nil, err })
}

const oldAge = 24 * time.Hour

func TestOrphanSweep_KeepsTheUnionOfItsHolders(t *testing.T) {
	_, root := store(t)
	for _, id := range []string{"sess_a", "sess_b", "sess_c", "sess_orphan"} {
		makeSession(t, root, "h", id, oldAge)
	}
	writeRunState(t, filepath.Join(root, "h2"), "wf_c", parentState("sess_c"))

	NewOrphanSweep(testReaper(t, root, testWorkspace), Holders{
		Records: []Holder{holding("sess_a")},
		Live:    []Holder{holding("sess_b")},
	}, time.Time{}).once(t.Context())

	for _, id := range []string{"sess_a", "sess_b", "sess_c"} {
		if !exists(t, filepath.Join(root, "h", id)) {
			t.Errorf("%s was reaped, though a holder names it", id)
		}
	}
	if exists(t, filepath.Join(root, "h", "sess_orphan")) {
		t.Error("sess_orphan survived, though no holder names it")
	}
}

func TestOrphanSweep_AHolderThatCannotAnswerReapsNothing(t *testing.T) {
	cause := errors.New("a chat file could not be read")
	for _, tc := range []struct {
		name     string
		records  Holder
		live     Holder
		loop     bool
		wantSkip bool
	}{
		{name: "a record holder fails", records: failing(cause), live: holding(), wantSkip: true},
		{name: "a live holder fails", records: holding("sess_a"), live: failing(cause), wantSkip: true},
		{name: "a run state cannot be read", records: holding("sess_a"), live: holding(), loop: true, wantSkip: true},
		{name: "every holder answers", records: holding("sess_a"), live: holding()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			_, root := store(t)
			makeSession(t, root, "h", "sess_a", oldAge)
			makeSession(t, root, "h", "sess_orphan", oldAge)
			want := cause.Error()
			if tc.loop {
				want = filepath.Join(runStateIn(filepath.Join(root, "h2"), "wf_loop"), kirocli.RunStateName)
				selfLoop(t, want)
			}

			NewOrphanSweep(testReaper(t, root, testWorkspace), Holders{Records: []Holder{tc.records}, Live: []Holder{tc.live}}, time.Time{}).
				once(t.Context())

			if survived := exists(t, filepath.Join(root, "h", "sess_orphan")); survived != tc.wantSkip {
				t.Errorf("sess_orphan survived = %v, want %v", survived, tc.wantSkip)
			}
			skipped := strings.Contains(logs.String(), "skipping orphan sweep") && strings.Contains(logs.String(), want)
			if skipped != tc.wantSkip {
				t.Errorf("a skip warning naming %q logged = %v, want %v; logs:\n%s", want, skipped, tc.wantSkip, logs)
			}
		})
	}
}

func TestOrphanSweep_ACorruptRunStateHoldsNothing(t *testing.T) {
	logs := captureLogs(t)
	_, root := store(t)
	makeSession(t, root, "h", "sess_anchor", oldAge)
	makeSession(t, root, "h", "sess_orphan", oldAge)
	bad := writeRunState(t, filepath.Join(root, "h"), "wf_bad", "not json")

	NewOrphanSweep(testReaper(t, root, testWorkspace), Holders{Records: []Holder{holding("sess_anchor")}}, time.Time{}).once(t.Context())

	if exists(t, filepath.Join(root, "h", "sess_orphan")) {
		t.Error("sess_orphan survived: a corrupt run state stopped the round")
	}
	out := logs.String()
	if got := strings.Count(out, "a run's state file is corrupt"); got != 1 {
		t.Errorf("corrupt-state warnings = %d, want 1; logs:\n%s", got, out)
	}
	if !strings.Contains(out, bad) {
		t.Errorf("the corrupt-state warning does not name %s; logs:\n%s", bad, out)
	}
}

// The refusal guards a config dir and a session tree on different volumes; the live and run-state holders read
// $KIRO_HOME's side, so their answers cannot lift it.
func TestOrphanSweep_RefusesWhenNoRecordHoldsASession(t *testing.T) {
	logs := captureLogs(t)
	_, root := store(t)
	for _, id := range []string{"sess_b", "sess_c", "sess_orphan"} {
		makeSession(t, root, "h", id, oldAge)
	}
	writeRunState(t, filepath.Join(root, "h"), "wf_c", parentState("sess_c"))

	NewOrphanSweep(testReaper(t, root, testWorkspace), Holders{
		Records: []Holder{holding()},
		Live:    []Holder{holding("sess_b")},
	}, time.Time{}).once(t.Context())

	for _, id := range []string{"sess_b", "sess_c", "sess_orphan"} {
		if !exists(t, filepath.Join(root, "h", id)) {
			t.Errorf("%s was reaped while no chat record held a session", id)
		}
	}
	if !strings.Contains(logs.String(), "REFUSING orphan sweep") {
		t.Errorf("no refusal logged; logs:\n%s", logs)
	}
}

// The reaper roots at $KIRO_HOME, so a boot that never owns its config dir must never read a keep-list to reap by.
func TestOrphanSweepRun_WaitsForItsGate(t *testing.T) {
	counting := func(calls *atomic.Int32) Holder {
		return holderFunc(func(context.Context) ([]string, error) {
			calls.Add(1)
			return []string{"sess_live"}, nil
		})
	}
	t.Run("a gate that never closes reads nothing", func(t *testing.T) {
		var calls atomic.Int32
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		NewOrphanSweep(New(t.TempDir(), testWorkspace, true), Holders{Records: []Holder{counting(&calls)}}, time.Time{}).
			Run(ctx, make(chan struct{}))

		if got := calls.Load(); got != 0 {
			t.Errorf("the keep-list was read %d time(s) behind a closed-off gate, want 0", got)
		}
	})
	t.Run("a closed gate releases the round", func(t *testing.T) {
		var calls atomic.Int32
		gate := make(chan struct{})
		close(gate)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			NewOrphanSweep(New(t.TempDir(), testWorkspace, true), Holders{Records: []Holder{counting(&calls)}}, time.Time{}).Run(ctx, gate)
		}()
		deadline := time.Now().Add(5 * time.Second)
		for calls.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
		<-done
		if calls.Load() == 0 {
			t.Error("no round ran after the gate closed, so nothing reclaims KAS session state")
		}
	})
}

func TestOrphanSweepRun_ReturnsWhenItsContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		NewOrphanSweep(New(t.TempDir(), testWorkspace, true), Holders{}, time.Time{}).Run(ctx, nil)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return within 5s of its context ending")
	}
}

// TestOrphanSweep_ReapsStepFoldersOfARemovedRun runs the sweep with a nonempty keep-list over a step folder in the
// steps bucket whose run's state sits elsewhere: another bucket, or the workspace's own .kiro/workflows. Only a run
// gone from every location, or a finished one naming the step nowhere, leaves the step to the sweep.
func TestOrphanSweep_ReapsStepFoldersOfARemovedRun(t *testing.T) {
	naming := `{"workflowId":"wf_x","status":"%s","root":{"nodeId":"wf_x","status":"%[1]s",` +
		`"children":[{"nodeId":"a","type":"step","sessionId":"sess_step"}]}}`
	silent := `{"workflowId":"wf_x","status":"%s","root":{"nodeId":"wf_x","status":"%[1]s","children":[]}}`
	for _, tc := range []struct {
		desc  string
		state string
		where string // "bucket" (b1/workflows), "work" (<ws>/.kiro/workflows), "moved" or "" for no run anywhere
		list  string // the run's sessions.json, none when empty
		kept  bool
	}{
		{desc: "a completed run in another bucket keeps its step", state: fmt.Sprintf(naming, "completed"), where: "bucket", kept: true},
		{desc: "a paused run in another bucket keeps its step", state: fmt.Sprintf(naming, "paused"), where: "bucket", kept: true},
		{desc: "a running run that names no step yet keeps it", state: fmt.Sprintf(silent, "running"), where: "bucket", kept: true},
		{desc: "a run state that cannot be decoded keeps it", state: "{", where: "bucket", kept: true},
		{desc: "a completed legacy work-dir run keeps its step", state: fmt.Sprintf(naming, "completed"), where: "work", kept: true},
		{desc: "a paused legacy work-dir run keeps its step", state: fmt.Sprintf(naming, "paused"), where: "work", kept: true},
		{desc: "a finished run naming the step in sessions.json keeps it", state: fmt.Sprintf(silent, "failed"), where: "bucket", list: `{"sessions":[{"sessionId":"sess_step"}]}`, kept: true},
		{desc: "a finished run whose sessions.json cannot be decoded keeps it", state: fmt.Sprintf(silent, "failed"), where: "bucket", list: "{", kept: true},
		{desc: "a finished run naming the step nowhere leaves it", state: fmt.Sprintf(silent, "failed"), where: "bucket", kept: false},
		{desc: "a run removed a moment ago keeps its step", state: fmt.Sprintf(silent, "failed"), where: "moved", kept: true},
		{desc: "a run gone for good leaves its step", kept: false},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			ws := t.TempDir()
			_, root := store(t)
			makeSessionIn(t, root, "h", "sess_anchor", 30*time.Minute, `{"workspacePaths":["`+ws+`"]}`)
			makeSessionIn(t, root, "steps", "sess_step", 30*time.Minute, stepRecordIn(ws, "wf_x"))
			var state string
			switch tc.where {
			case "bucket":
				state = writeRunState(t, filepath.Join(root, "b1"), "wf_x", tc.state)
			case "work":
				state = writeRunState(t, filepath.Join(ws, ".kiro"), "wf_x", tc.state)
			case "moved":
				if _, err := testReaper(t, root, ws).move(filepath.Dir(writeRunState(t, filepath.Join(root, "b1"), "wf_x", tc.state))); err != nil {
					t.Fatal(err)
				}
			}
			if tc.list != "" {
				if err := os.WriteFile(filepath.Join(filepath.Dir(state), sessionsListName), []byte(tc.list), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			NewOrphanSweep(testReaper(t, root, ws), Holders{Records: []Holder{holding("sess_anchor")}}, time.Time{}).once(t.Context())

			if got := exists(t, filepath.Join(root, "steps", "sess_step")); got != tc.kept {
				t.Errorf("step folder present = %v, want %v", got, tc.kept)
			}
			if got := exists(t, filepath.Join(root, kirocli.CLIDirName, "sess_step.history")); got != tc.kept {
				t.Errorf("step sidecar present = %v, want %v", got, tc.kept)
			}
			if !exists(t, filepath.Join(root, "h", "sess_anchor")) {
				t.Error("the held session was reaped")
			}
		})
	}
}

// After the update to a new store its records name none of the chats from before, whose sessions Kiro can still open.
func TestOrphanSweep_SparesWhatKiroMadeBeforeTheStore(t *testing.T) {
	since := time.Now().Add(-oldAge)
	for name, tc := range map[string]struct {
		created string
		spared  bool
	}{
		"made before, written to since": {since.Add(-time.Hour).UTC().Format(time.RFC3339Nano), true},
		"no word on when":               {"", true},
		"made after":                    {since.Add(time.Hour).UTC().Format(time.RFC3339Nano), false},
	} {
		t.Run(name, func(t *testing.T) {
			_, root := store(t)
			record := map[string]any{"id": "sess_x", "workspacePaths": []string{testWorkspace}}
			if tc.created != "" {
				record["createdAt"] = tc.created
			}
			text, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			makeSessionIn(t, root, "h", "sess_x", 2*time.Hour, string(text))

			NewOrphanSweep(testReaper(t, root, testWorkspace), Holders{Records: []Holder{holding("sess_anchor")}}, since).once(t.Context())

			for what, path := range map[string]string{
				"the session": filepath.Join(root, "h", "sess_x"), "its prompt history": filepath.Join(root, "cli", "sess_x.history"),
			} {
				if got := exists(t, path); got != tc.spared {
					t.Errorf("%s is there = %v, want %v", what, got, tc.spared)
				}
			}
		})
	}
}
