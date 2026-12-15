//go:build linux

package kirosession

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/go/kirocli"
	"golang.org/x/sys/unix"
)

// inode answers path's inode and mtime, failing the test when it cannot be read.
func inode(t *testing.T, path string) (uint64, time.Time) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("lstat %s: %v", path, err)
	}
	return info.Sys().(*syscall.Stat_t).Ino, info.ModTime()
}

// takeOver replaces path as KAS's claimMarker takes a stale claim over: the old marker renamed aside, a new one
// created exclusively.
func takeOver(t *testing.T, path string) {
	t.Helper()
	if err := os.Rename(path, path+".kas-aside"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"v":1,"owner":"kiro-cli","leaseToken":"kas"}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

func lastBegin(t *testing.T, sessions string) journalRow {
	t.Helper()
	var begin journalRow
	for _, row := range journalOps(t, sessions) {
		if row.Op == opBegin {
			begin = row
		}
	}
	return begin
}

func staleRun(t *testing.T, age time.Duration) (sessions, runDir, claim string) {
	t.Helper()
	_, sessions = store(t)
	runDir = writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "failed", ended: longAgo, steps: []string{"sess_s1"},
	})
	claim = filepath.Join(runDir, runClaimName)
	writeFile(t, claim, liveStamp())
	setMtime(t, claim, time.Now().Add(-age))
	return sessions, runDir, claim
}

func TestClaim_AMarkerMarotteLeftIsStaleAfter30s(t *testing.T) {
	_, sessions := store(t)
	runDir := writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "completed", ended: longAgo, steps: []string{"sess_s1"},
	})
	r := testReaper(t, sessions, testWorkspace)
	if _, err := r.TrimRunSteps("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true, Bucket: "steps"}); err != nil {
		t.Fatalf("TrimRunSteps() error = %v", err)
	}
	claim := filepath.Join(runDir, runClaimName)
	ino, _ := inode(t, claim)

	setMtime(t, claim, time.Now().Add(-10*time.Second))
	if _, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true}); !errors.Is(err, ErrRunOwned) {
		t.Fatalf("10 s after the trim: error = %v, want ErrRunOwned", err)
	}
	setMtime(t, claim, time.Now().Add(-31*time.Second))
	if _, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true}); err != nil {
		t.Fatalf("31 s after the trim: error = %v, want the run removed", err)
	}

	if exists(t, runDir) {
		t.Error("the run dir is still in its bucket")
	}
	if loc := lastBegin(t, sessions).Locations[0]; loc.Claim.Kind != claimStale || loc.Claim.Ino != ino {
		t.Errorf("begin claim = %+v, want marotte's lapsed marker (inode %d) recorded as stale", loc.Claim, ino)
	}
}

func TestClaim_AStaleKASClaimWithALivePidIsStale(t *testing.T) {
	sessions, runDir, claim := staleRun(t, 40*time.Second)
	ino, mtime := inode(t, claim)

	got, err := testReaper(t, sessions, testWorkspace).RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})

	if err != nil || got.Steps != 1 {
		t.Fatalf("RemoveFinishedRun() = %+v, %v; want a 40 s old claim of a live pid judged stale", got, err)
	}
	if exists(t, runDir) {
		t.Error("the run dir is still in its bucket")
	}
	want := claimRecord{Kind: claimStale, Dev: lastBegin(t, sessions).Locations[0].Claim.Dev, Ino: ino, MtimeNs: mtime.UnixNano()}
	if got := lastBegin(t, sessions).Locations[0].Claim; got != want {
		t.Errorf("begin claim = %+v, want %+v", got, want)
	}
}

func TestClaim_AMarkerThatIsNotStaleRefuses(t *testing.T) {
	for name, age := range map[string]time.Duration{"ten seconds old": 10 * time.Second, "ahead of the wall": -time.Hour} {
		t.Run(name, func(t *testing.T) {
			sessions, runDir, claim := staleRun(t, age)
			ino, mtime := inode(t, claim)

			_, err := testReaper(t, sessions, testWorkspace).RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})

			if !errors.Is(err, ErrRunOwned) {
				t.Fatalf("error = %v, want ErrRunOwned", err)
			}
			if gi, gm := inode(t, claim); gi != ino || !gm.Equal(mtime) || !exists(t, filepath.Join(runDir, kirocli.RunStateName)) {
				t.Error("the marker or the run changed")
			}
		})
	}
}

func TestClaim_NeverTakesAMarkerOver(t *testing.T) {
	renew := func(t *testing.T, claim string) { setMtime(t, claim, time.Now()) }
	cases := []struct {
		change      func(t *testing.T, claim string)
		name        string
		at          removalStage
		beforeBegin bool
	}{
		{name: "replaced by KAS before the open", at: stageClaiming, change: takeOver, beforeBegin: true},
		{name: "replaced by KAS after it was judged", at: stageClaimed, change: takeOver, beforeBegin: true},
		{name: "renewed after it was judged", at: stageClaimed, change: renew, beforeBegin: true},
		{name: "replaced by KAS after begin, before the move", at: stageBeforeMove, change: takeOver},
		{name: "renewed after begin, before the move", at: stageBeforeMove, change: renew},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sessions, runDir, claim := staleRun(t, 40*time.Second)
			oldIno, _ := inode(t, claim)
			r := testReaper(t, sessions, testWorkspace)
			changed := false
			r.hook = func(st removalStage) {
				if st == tc.at && !changed {
					changed = true
					tc.change(t, claim)
				}
			}
			var wantIno uint64
			var wantBytes []byte

			_, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})

			if !changed {
				t.Fatal("the removal never reached the change")
			}
			if !errors.Is(err, ErrRunOwned) {
				t.Errorf("error = %v, want ErrRunOwned", err)
			}
			wantIno, _ = inode(t, claim)
			wantBytes, _ = os.ReadFile(claim)
			if exists(t, claim+".kas-aside") {
				if ino, _ := inode(t, claim+".kas-aside"); ino != oldIno {
					t.Error("the marker KAS set aside was replaced")
				}
				if wantIno == oldIno || string(wantBytes) != `{"v":1,"owner":"kiro-cli","leaseToken":"kas"}` {
					t.Errorf("run.claim = inode %d %q, want KAS's replacement untouched", wantIno, wantBytes)
				}
			} else if wantIno != oldIno {
				t.Error("the renewed marker was replaced")
			}
			if !exists(t, filepath.Join(runDir, kirocli.RunStateName)) || !exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
				t.Error("the run or its step left its bucket")
			}
			ops := journalOps(t, sessions)
			if len(ops) > 0 && ops[len(ops)-1].Op != opAbandon && ops[len(ops)-1].Op != opDone {
				t.Errorf("last journal op = %q, want the entry closed", ops[len(ops)-1].Op)
			}
			if tc.beforeBegin && lastBegin(t, sessions).Op != "" {
				t.Error("a claim that changed under the removal reached begin; it must refuse before any record")
			}
		})
	}
	t.Run("a kept run leaves the stale marker as it found it", func(t *testing.T) {
		sessions, _, claim := staleRun(t, 40*time.Second)
		ino, mtime := inode(t, claim)
		before, _ := os.ReadFile(claim)
		keep := func(RunState) (string, R) { return "kept", 0 }

		_, err := testReaper(t, sessions, testWorkspace).RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true, Keep: keep})

		after, _ := os.ReadFile(claim)
		if gi, gm := inode(t, claim); !errors.Is(err, ErrRunKept) || gi != ino || !gm.Equal(mtime) || string(after) != string(before) {
			t.Errorf("error %v; marker inode %d mtime %v, want %d %v and its bytes", err, gi, gm, ino, mtime)
		}
	})
}

func TestClaim_AClaimLinkThatFailsMovesNothing(t *testing.T) {
	for _, errno := range []unix.Errno{unix.ENOSPC, unix.EIO} {
		t.Run(errno.Error(), func(t *testing.T) {
			home, sessions := store(t)
			runDir := writeRun(t, sessions, testWorkspace, fixtureRun{
				id: "wf_a", bucket: "b1", status: "failed", ended: longAgo, steps: []string{"sess_s1"},
			})
			before, _ := os.ReadFile(filepath.Join(runDir, kirocli.RunStateName))
			r := testReaper(t, sessions, testWorkspace)
			linkat = func(oldfd int, oldpath string, newfd int, newpath string, flags int) error {
				if newpath == runClaimName {
					return errno
				}
				return unix.Linkat(oldfd, oldpath, newfd, newpath, flags)
			}
			t.Cleanup(func() { linkat = unix.Linkat })

			_, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})

			if !errors.Is(err, errno) {
				t.Errorf("error = %v, want %v reported", err, errno)
			}
			after, _ := os.ReadFile(filepath.Join(runDir, kirocli.RunStateName))
			if string(after) != string(before) || !exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
				t.Error("the run state or its step changed")
			}
			if exists(t, filepath.Join(runDir, runClaimName)) {
				t.Error("a claim was published")
			}
			ops := journalOps(t, sessions)
			if len(ops) != 2 || ops[0].Op != opStage || ops[1].Op != opAbandon {
				t.Errorf("journal = %+v, want the stage then abandon", ops)
			}
			if !trashEmpty(t, home) {
				t.Error("the claim stage was left in the trash")
			}
		})
	}
}

func TestClaim_ARecoveryFinishesARunThatLeftWithItsStaleMarker(t *testing.T) {
	home, sessions := store(t)
	runDir := writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "failed", ended: longAgo, steps: []string{"sess_s1"},
	})
	claim := filepath.Join(runDir, runClaimName)
	writeFile(t, claim, `{"v":1,"owner":"kiro-cli"}`)
	setMtime(t, claim, time.Now().Add(-time.Minute))
	r := testReaper(t, sessions, testWorkspace)
	r.settleHook = func(point string, _ int) error {
		if point == pointSource {
			return errSettleStop
		}
		return nil
	}
	if _, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true}); !errors.Is(err, errSettleStop) {
		t.Fatalf("RemoveFinishedRun() error = %v, want the stop after the run moved", err)
	}
	if exists(t, runDir) {
		t.Fatal("the run dir did not move before the stop")
	}

	r.settleHook = nil
	rep, err := testReaper(t, sessions, testWorkspace).Settle()

	if err != nil || rep.Closed != 1 || rep.Failures != 0 {
		t.Errorf("Settle() = %+v, %v; want the entry closed with no failure", rep, err)
	}
	if ops := journalOps(t, sessions); ops[len(ops)-1].Op != opDone {
		t.Errorf("last journal op = %q, want done", ops[len(ops)-1].Op)
	}
	if exists(t, filepath.Join(sessions, "steps", "sess_s1")) || !trashEmpty(t, home) {
		t.Error("the step or the moved run survived the recovery")
	}
}

func TestClaim_EnsureKeepsTheClaimInsideItsBudget(t *testing.T) {
	now := time.Now()
	claimNow = func() time.Time { return now }
	t.Cleanup(func() { claimNow = time.Now })
	for name, c := range map[string]*heldClaim{
		"past its renewal budget": {taken: now.Add(-runClaimBudget), renewed: now.Add(-runClaimBudget)},
		"past its longest hold":   {taken: now.Add(-runClaimMaxHold), renewed: now},
	} {
		t.Run(name, func(t *testing.T) {
			if err := c.ensure(); !errors.Is(err, ErrRunOwned) {
				t.Errorf("ensure() = %v, want ErrRunOwned", err)
			}
		})
	}
	t.Run("a trim renews from 5 s and stops past the budget", func(t *testing.T) {
		_, sessions := store(t)
		runDir := writeRun(t, sessions, testWorkspace, fixtureRun{
			id: "wf_a", bucket: "b1", status: "completed", ended: longAgo, steps: []string{"sess_s1", "sess_s2", "sess_s3"},
		})
		r := testReaper(t, sessions, testWorkspace)
		claim := filepath.Join(runDir, runClaimName)
		sentinel := time.Unix(1_000_000_000, 0)
		var renewed []bool
		advance := []time.Duration{3 * time.Second, 10 * time.Second, 25 * time.Second}
		r.refs = func(string) (bool, error) {
			if i := len(renewed); i < len(advance) {
				_, m := inode(t, claim)
				renewed = append(renewed, !m.Equal(sentinel))
				setMtime(t, claim, sentinel)
				now = now.Add(advance[i])
			}
			return false, nil
		}
		setMtimeOnClaim := func(st removalStage) {
			if st == stageClaimed {
				setMtime(t, claim, sentinel)
			}
		}
		r.hook = setMtimeOnClaim

		got, err := r.TrimRunSteps("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true, Bucket: "steps"})

		if !errors.Is(err, ErrRunOwned) || got.Steps != 2 {
			t.Fatalf("TrimRunSteps() = %+v, %v; want two folders trimmed, then ErrRunOwned", got, err)
		}
		if want := []bool{false, false, true}; !slices.Equal(renewed, want) {
			t.Errorf("renewed before each folder = %v, want %v (none under 5 s, one at 13 s)", renewed, want)
		}
	})
}

func TestClaim_AMarkerJudgedOnTheDescriptorItOpens(t *testing.T) {
	cases := map[string]func(t *testing.T, claim string){
		"a marker 10 s old made after the pre-check": func(t *testing.T, claim string) {
			writeFile(t, claim, liveStamp())
			setMtime(t, claim, time.Now().Add(-10*time.Second))
		},
		"a directory at run.claim": func(t *testing.T, claim string) {
			if err := os.Mkdir(claim, 0o755); err != nil {
				t.Fatal(err)
			}
			setMtime(t, claim, time.Now().Add(-time.Hour))
		},
		"a symlink at run.claim": func(t *testing.T, claim string) {
			old := claim + ".target"
			writeFile(t, old, liveStamp())
			setMtime(t, old, time.Now().Add(-time.Hour))
			if err := os.Symlink(old, claim); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, plant := range cases {
		t.Run(name, func(t *testing.T) {
			_, sessions := store(t)
			runDir := writeRun(t, sessions, testWorkspace, fixtureRun{
				id: "wf_a", bucket: "b1", status: "failed", ended: longAgo, steps: []string{"sess_s1"},
			})
			claim := filepath.Join(runDir, runClaimName)
			r := testReaper(t, sessions, testWorkspace)
			r.hook = func(st removalStage) {
				if st == stageClaiming {
					plant(t, claim)
				}
			}

			_, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})

			if !errors.Is(err, ErrRunOwned) {
				t.Errorf("error = %v, want ErrRunOwned", err)
			}
			if !exists(t, filepath.Join(runDir, kirocli.RunStateName)) || lastBegin(t, sessions).Op != "" {
				t.Error("the run moved or its removal reached begin")
			}
		})
	}
}

func TestClaim_ARunDirReplacedUnderTheClaimRefuses(t *testing.T) {
	_, sessions := store(t)
	runDir := writeRun(t, sessions, testWorkspace, fixtureRun{
		id: "wf_a", bucket: "b1", status: "failed", ended: longAgo, steps: []string{"sess_s1"},
	})
	r := testReaper(t, sessions, testWorkspace)
	r.hook = func(st removalStage) {
		if st != stageClaimed {
			return
		}
		aside := runDir + ".aside"
		if err := os.Rename(runDir, aside); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(runDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{kirocli.RunStateName, sessionsListName} {
			b, err := os.ReadFile(filepath.Join(aside, name))
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(runDir, name), string(b))
		}
		setMtime(t, filepath.Join(runDir, kirocli.RunStateName), longAgo)
	}

	_, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})

	if !errors.Is(err, ErrRunOwned) {
		t.Errorf("error = %v, want ErrRunOwned", err)
	}
	if !exists(t, filepath.Join(runDir, kirocli.RunStateName)) || lastBegin(t, sessions).Op != "" {
		t.Error("the replacement moved or its removal reached begin")
	}
}

func TestClaim_ALaterLocationPastTheBudgetStaysWhereItIs(t *testing.T) {
	_, sessions := store(t)
	var dirs []string
	for _, b := range []string{"b1", "b2"} {
		dirs = append(dirs, writeRun(t, sessions, testWorkspace, fixtureRun{
			id: "wf_a", bucket: b, status: "failed", ended: longAgo, steps: []string{"sess_" + b},
		}))
	}
	now := time.Now()
	claimNow = func() time.Time { return now }
	t.Cleanup(func() { claimNow = time.Now })
	r := testReaper(t, sessions, testWorkspace)
	moves := 0
	r.hook = func(st removalStage) {
		if st == stageBeforeMove {
			moves++
			if moves == 1 {
				now = now.Add(runClaimBudget)
			}
		}
	}

	_, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})

	if !errors.Is(err, ErrRunPartial) || moves != 1 {
		t.Errorf("error = %v after %d moves, want ErrRunPartial after one", err, moves)
	}
	if exists(t, dirs[0]) || !exists(t, filepath.Join(dirs[1], kirocli.RunStateName)) {
		t.Error("want the first location moved and the second left where KAS has it")
	}
}

func TestClaim_AStageOnlyEntryIsAbandonedByRecovery(t *testing.T) {
	home, sessions := store(t)
	writeRun(t, sessions, testWorkspace, fixtureRun{id: "wf_a", bucket: "b1", status: "failed", ended: longAgo})
	r := testReaper(t, sessions, testWorkspace)
	name, err := newEntryName("wf_a")
	if err != nil {
		t.Fatal(err)
	}
	stamp := []byte(`{"v":1,"owner":"marotte"}`)
	sum := sha256.Sum256(stamp)
	stageName := name + ".claim-1"
	mustAppend(t, r.journal, journalRow{E: name, Op: opStage, N: 1, Root: baseHome, Name: stageName, SHA256: hex.EncodeToString(sum[:])})
	trash, err := trashOf(r.roots.Home)
	if err != nil {
		t.Fatal(err)
	}
	defer trash.close()
	if err := writeStaged(trash, stageName, stamp); err != nil {
		t.Fatal(err)
	}

	rep, err := testReaper(t, sessions, testWorkspace).Settle()

	if err != nil || rep.Closed != 1 {
		t.Errorf("Settle() = %+v, %v; want the stage-only entry closed", rep, err)
	}
	if ops := journalOps(t, sessions); ops[len(ops)-1].Op != opAbandon {
		t.Errorf("last journal op = %q, want abandon", ops[len(ops)-1].Op)
	}
	if !trashEmpty(t, home) {
		t.Error("the claim stage was left in the trash")
	}
}

func TestClaim_NoMarkerIsStaleDuringAJumpQuarantine(t *testing.T) {
	for _, tc := range []struct {
		name string
		jump time.Duration
		want error
	}{
		{name: "the wall stepped back an hour", jump: -time.Hour, want: ErrRunOwned},
		{name: "the wall stepped forward an hour", jump: time.Hour, want: ErrRunOwned},
		{name: "slew inside the tolerance", jump: time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newFakeClock(t)
			c.boot = 2 * day
			prevID := bootIDNow
			bootIDNow = func() (string, error) { return "boot-1", nil }
			t.Cleanup(func() { bootIDNow = prevID })
			sessions, runDir, claim := staleRun(t, 40*time.Second)
			ino, mtime := inode(t, claim)
			r := testReaper(t, sessions, testWorkspace)
			for _, step := range []time.Duration{0, tc.jump} {
				c.wall = c.wall.Add(step)
				if _, err := r.RunCandidates(time.Hour); err != nil {
					t.Fatalf("RunCandidates: %v", err)
				}
			}

			_, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})

			if tc.want == nil {
				if err != nil || exists(t, runDir) {
					t.Fatalf("RemoveFinishedRun() error = %v, run dir kept = %v; want the stale marker's run removed",
						err, exists(t, runDir))
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("RemoveFinishedRun() error = %v, want %v while the jump is quarantined", err, tc.want)
			}
			if gotIno, gotMtime := inode(t, claim); gotIno != ino || !gotMtime.Equal(mtime) {
				t.Errorf("run.claim = inode %d mtime %v, want the marker left as found (%d, %v)", gotIno, gotMtime, ino, mtime)
			}
			if !exists(t, runDir) {
				t.Error("the run dir left its bucket")
			}
		})
	}
}
