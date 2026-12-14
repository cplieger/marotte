//go:build linux

package kirosession

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/go/kirocli"
)

// floorStore lays out finished runs in bucket b1 whose step folders sit in steps, two folders a run, with their
// ends recorded, and answers the reaper and its inventory.
func floorStore(t *testing.T, ids ...string) (*Reaper, string, StepInventory) {
	t.Helper()
	_, sessions := store(t)
	for _, id := range ids {
		writeRun(t, sessions, testWorkspace, fixtureRun{
			id: id, bucket: "b1", status: "completed", ended: longAgo, steps: []string{"sess_" + id + "1", "sess_" + id + "2"},
		})
	}
	r := testReaper(t, sessions, testWorkspace)
	if _, err := r.RunCandidates(time.Hour); err != nil {
		t.Fatal(err)
	}
	inv, err := r.FinishedRunSteps()
	if err != nil || len(inv.Runs) != len(ids) {
		t.Fatalf("FinishedRunSteps() = %+v, %v; want %d runs", inv.Runs, err, len(ids))
	}
	return r, sessions, inv
}

func trimGuarded(r *Reaper, id string, g *FloorGuard) (RunRemoval, error) {
	return r.TrimRunSteps(id, rAt(cutoff), RemoveOptions{ScanComplete: true, Bucket: "steps", Floor: g})
}

func foldersLeft(t *testing.T, sessions, id string) int {
	t.Helper()
	n := 0
	for _, s := range []string{"1", "2"} {
		if exists(t, filepath.Join(sessions, "steps", "sess_"+id+s, kirocli.SessionRecordName)) {
			n++
		}
	}
	return n
}

func TestFloorGuard_ARunDirDetachWithNoFolderMoveStopsTheTrim(t *testing.T) {
	r, sessions, inv := floorStore(t, "wf_a", "wf_b")
	g := inv.Guard("steps", 2)
	held := map[string]struct{}{"sess_wf_a1": {}, "sess_wf_a2": {}}
	if _, err := r.RemoveFinishedRun("wf_a", AnyEnd, RemoveOptions{ScanComplete: true, Held: held}); err != nil {
		t.Fatalf("RemoveFinishedRun(wf_a) = %v", err)
	}
	if foldersLeft(t, sessions, "wf_a") != 2 {
		t.Fatal("wf_a's held step folders moved")
	}

	got, err := trimGuarded(r, "wf_b", g)

	if !errors.Is(err, ErrMembershipChanging) || got.Steps != 0 {
		t.Errorf("trim of wf_b = %+v, %v; want ErrMembershipChanging after wf_a left the finished set", got, err)
	}
	if foldersLeft(t, sessions, "wf_b") != 2 {
		t.Error("wf_b's folders moved on a stale inventory")
	}
}

func TestFloorGuard_ARemovalBetweenTrimsStopsTheWalk(t *testing.T) {
	for _, tc := range []struct {
		between func(t *testing.T, r *Reaper, sessions string)
		err     error
		name    string
	}{
		{name: "nothing between", err: nil},
		{name: "a run removed", err: ErrMembershipChanging, between: func(t *testing.T, r *Reaper, _ string) {
			if _, err := r.RemoveFinishedRun("wf_c", AnyEnd, RemoveOptions{ScanComplete: true}); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a chat folder of the bucket trashed", err: ErrMembershipChanging, between: func(t *testing.T, r *Reaper, sessions string) {
			makeSessionIn(t, sessions, "steps", "sess_chat", time.Hour, `{"workspacePaths":["`+testWorkspace+`"]}`)
			if moved, err := r.trashFolder(filepath.Join(sessions, "steps", "sess_chat")); !moved || err != nil {
				t.Fatalf("trashFolder = %v, %v", moved, err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, sessions, inv := floorStore(t, "wf_a", "wf_b", "wf_c")
			g := inv.Guard("steps", 2)
			if got, err := trimGuarded(r, "wf_a", g); err != nil || got.Steps != 2 || g.Moved != 2 {
				t.Fatalf("trim of wf_a = %+v, %v, guard %+v; want 2 moved", got, err, g)
			}
			if tc.between != nil {
				tc.between(t, r, sessions)
			}

			got, err := trimGuarded(r, "wf_b", g)

			if !errors.Is(err, tc.err) || (err == nil) != (got.Steps == 2) {
				t.Errorf("trim of wf_b = %+v, %v; want error %v", got, err, tc.err)
			}
			if want := map[bool]int{true: 0, false: 2}[err == nil]; foldersLeft(t, sessions, "wf_b") != want {
				t.Errorf("wf_b has %d folders left, want %d", foldersLeft(t, sessions, "wf_b"), want)
			}
		})
	}
}

func TestFloorGuard_RefusesATrimUnderTheFloor(t *testing.T) {
	r, sessions, inv := floorStore(t, "wf_a", "wf_b", "wf_c")
	if got, err := trimGuarded(r, "wf_a", inv.Guard("steps", 5)); !errors.Is(err, ErrBelowFloor) || got.Steps != 0 {
		t.Errorf("trim to 4 under a floor of 5 = %+v, %v; want ErrBelowFloor", got, err)
	}
	claim := filepath.Join(runStateIn(filepath.Join(sessions, "b1"), "wf_a"), runClaimName)
	setMtime(t, claim, time.Now().Add(-claimTTL-time.Second))
	g := inv.Guard("steps", 4)
	if got, err := trimGuarded(r, "wf_a", g); err != nil || got.Steps != 2 {
		t.Fatalf("trim to 4 under a floor of 4 = %+v, %v; want 2 moved", got, err)
	}

	got, err := trimGuarded(r, "wf_b", g)

	if !errors.Is(err, ErrBelowFloor) || got.Steps != 0 {
		t.Errorf("second trim to 2 under a floor of 4 = %+v, %v; want ErrBelowFloor", got, err)
	}
	if foldersLeft(t, sessions, "wf_b") != 2 {
		t.Error("wf_b's folders moved under the floor")
	}
}

func TestFloorGuard_AnUnsettledRetryBlocksTheInventory(t *testing.T) {
	r, _, _ := floorStore(t, "wf_a")
	end := r.BeginMembership()
	other := r.BeginMembership()

	if _, err := r.FinishedRunSteps(); !errors.Is(err, ErrMembershipChanging) {
		t.Errorf("FinishedRunSteps() during a retry = %v, want ErrMembershipChanging", err)
	}
	end()
	end()
	if _, err := r.FinishedRunSteps(); !errors.Is(err, ErrMembershipChanging) {
		t.Errorf("FinishedRunSteps() with one retry still open = %v, want ErrMembershipChanging (a repeated end changes nothing)", err)
	}
	other()
	if _, err := r.FinishedRunSteps(); err != nil {
		t.Errorf("FinishedRunSteps() after the retry settled = %v, want nil", err)
	}
	next := r.BeginMembership()
	if _, err := r.FinishedRunSteps(); !errors.Is(err, ErrMembershipChanging) {
		t.Errorf("FinishedRunSteps() during a second retry = %v, want ErrMembershipChanging (a repeated end changes nothing)", err)
	}
	next()
	inv, err := r.FinishedRunSteps()
	if err != nil {
		t.Fatalf("FinishedRunSteps() after both retries = %v", err)
	}
	if got, err := trimGuarded(r, "wf_a", inv.Guard("steps", 0)); err != nil || got.Steps != 2 {
		t.Errorf("trim on an inventory taken after the retries = %+v, %v; want 2 moved", got, err)
	}
}

func TestFloorGuard_AnOwnRetryDuringTheWalkStopsIt(t *testing.T) {
	for _, settled := range []bool{false, true} {
		t.Run(map[bool]string{false: "retry open", true: "retry settled"}[settled], func(t *testing.T) {
			r, sessions, inv := floorStore(t, "wf_a", "wf_b")
			g := inv.Guard("steps", 0)
			end := r.BeginMembership()
			if settled {
				end()
			}

			got, err := trimGuarded(r, "wf_a", g)

			if !errors.Is(err, ErrMembershipChanging) || got.Steps != 0 || foldersLeft(t, sessions, "wf_a") != 2 {
				t.Errorf("trim after a retry began = %+v, %v; want ErrMembershipChanging, nothing moved", got, err)
			}
		})
	}
}

func TestFloorGuard_APutBackBumpsTheGeneration(t *testing.T) {
	r, sessions, inv := floorStore(t, "wf_a", "wf_b")
	g := inv.Guard("steps", 0)
	calls := 0
	r.refs = func(id string) (bool, error) {
		if id != "sess_wf_a1" {
			return false, nil
		}
		calls++
		return calls == 2, nil
	}
	r.removeMu.Lock()
	before := r.genOf("steps")
	r.removeMu.Unlock()

	got, err := trimGuarded(r, "wf_a", g)

	r.removeMu.Lock()
	after := r.genOf("steps")
	r.removeMu.Unlock()
	if err != nil || got.Steps != 1 || !exists(t, filepath.Join(sessions, "steps", "sess_wf_a1", kirocli.SessionRecordName)) {
		t.Fatalf("trim = %+v, %v; want sess_wf_a1 put back after its post-move check, sess_wf_a2 moved", got, err)
	}
	if after-before != 3 || g.Gen != after {
		t.Errorf("generation %d to %d, guard %d; want three bumps (two moves, one put-back) all the trim's own", before, after, g.Gen)
	}
	if got, err := trimGuarded(r, "wf_b", g); err != nil || got.Steps != 2 {
		t.Errorf("next trim on the same guard = %+v, %v; want its own bumps not to stale it", got, err)
	}
}
