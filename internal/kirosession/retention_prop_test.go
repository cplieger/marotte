//go:build linux

package kirosession

import (
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/kirocli"
)

// invariantSettle is agent.runSettle: no run is freed sooner after its end, whatever Days kept says.
const invariantSettle = 10 * time.Minute

// retentionWorld is one simulated host: true time, the wall clock it shows, and its boot.
type retentionWorld struct {
	now    time.Time     // true time
	skew   time.Duration // wall minus true time
	bootAt time.Time     // true time this boot started
	boot   int
}

func (w *retentionWorld) wall() time.Time         { return w.now.Add(w.skew) }
func (w *retentionWorld) boottime() time.Duration { return w.now.Sub(w.bootAt) }
func (w *retentionWorld) bootID() string          { return "boot-" + strconv.Itoa(w.boot) }

// retentionSystem is the retention rule under test, reading the world's clocks and KAS's files only.
type retentionSystem interface {
	// finish is KAS writing run id's terminal state at the world's current instant.
	finish(t *testing.T, id, status string)
	// pass is one retention pass with daysKept in force; it answers the runs it freed.
	pass(t *testing.T, daysKept int) []string
}

// recordedRetention is the shipped rule: RunCandidates on the end ledger and RemoveFinishedRun at its cutoff, on a
// reaper whose CLOCK_BOOTTIME, wall and boot id are the world's.
type recordedRetention struct {
	world    *retentionWorld
	sessions string
	reaper   *Reaper
}

func newRecordedRetention(t *testing.T, w *retentionWorld) retentionSystem {
	t.Helper()
	prevBoot, prevWall, prevID := bootNow, wallNow, bootIDNow
	bootNow, wallNow = w.boottime, w.wall
	bootIDNow = func() (string, error) { return w.bootID(), nil }
	t.Cleanup(func() { bootNow, wallNow, bootIDNow = prevBoot, prevWall, prevID })
	_, sessions := store(t)
	s := &recordedRetention{world: w, sessions: sessions, reaper: testReaper(t, sessions, testWorkspace)}
	// The first ledger imports the backlog from KAS's stamps, the brief's one exception; every run here ends after it.
	if _, err := s.reaper.RunCandidates(invariantSettle); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *recordedRetention) finish(t *testing.T, id, status string) {
	t.Helper()
	writeKASState(t, s.sessions, s.world.wall(), id, status)
}

func (s *recordedRetention) pass(t *testing.T, daysKept int) []string {
	t.Helper()
	cands, err := s.reaper.RunCandidates(max(time.Duration(daysKept)*24*time.Hour, invariantSettle))
	if err != nil {
		t.Fatal(err)
	}
	opts := RemoveOptions{ScanComplete: true, SettleBound: cands.Clock.RNow - R(invariantSettle)}
	var freed []string
	for _, r := range cands.Runs {
		if _, err := s.reaper.RemoveFinishedRun(r.WorkflowID, cands.Cutoff, opts); err == nil {
			freed = append(freed, r.WorkflowID)
		}
	}
	return freed
}

// writeKASState writes run id's terminal state as KAS does at wall: root.endedAt only on completion, mtime at wall.
func writeKASState(t *testing.T, sessions string, wall time.Time, id, status string) {
	t.Helper()
	root := `{"nodeId":"` + id + `","status":"` + status + `","startedAt":"` + wall.Add(-time.Minute).UTC().Format(time.RFC3339Nano) + `"`
	if status == "completed" {
		root += `,"endedAt":"` + wall.UTC().Format(time.RFC3339Nano) + `"`
	}
	body := `{"workflowId":"` + id + `","status":"` + status + `","workspacePath":"` + testWorkspace + `","root":` + root + `}}`
	path := filepath.Join(sessions, "b1", kirocli.WorkflowsDirName, id, kirocli.RunStateName)
	writeFile(t, path, body)
	setMtime(t, path, wall)
}

// retentionSystems are the rules the invariant is checked on.
var retentionSystems = map[string]func(*testing.T, *retentionWorld) retentionSystem{
	"recorded": newRecordedRetention,
}

// invariantSchedule drives one system through a schedule and fails at the first run freed before Days kept,
// counted from its own completion on true time.
type invariantSchedule struct {
	t        *testing.T
	world    *retentionWorld
	sys      retentionSystem
	daysKept int
	ended    map[string]time.Time
	next     int
	log      []string
}

func (s *invariantSchedule) note(format string, args ...any) {
	s.log = append(s.log, fmt.Sprintf("%s wall %s: ", s.world.now.Format(time.DateTime), s.world.wall().Format(time.DateTime))+fmt.Sprintf(format, args...))
}

func (s *invariantSchedule) finish(status string) {
	s.next++
	id := "wf_" + strconv.Itoa(s.next)
	s.sys.finish(s.t, id, status)
	s.ended[id] = s.world.now
	s.note("%s %s", id, status)
}

func (s *invariantSchedule) run(d time.Duration) {
	s.world.now = s.world.now.Add(d)
}

func (s *invariantSchedule) stepWall(d time.Duration) {
	s.world.skew += d
	s.note("wall stepped %s", d)
}

func (s *invariantSchedule) reboot(down, skew time.Duration) {
	s.world.now = s.world.now.Add(down)
	s.world.bootAt = s.world.now
	s.world.boot++
	s.world.skew = skew
	s.note("rebooted after %s down, wall skew %s", down, skew)
}

func (s *invariantSchedule) setDays(n int) {
	s.daysKept = n
	s.note("Days kept %d", n)
}

func (s *invariantSchedule) pass() {
	s.t.Helper()
	freed := s.sys.pass(s.t, s.daysKept)
	slices.Sort(freed)
	keep := max(time.Duration(s.daysKept)*24*time.Hour, invariantSettle)
	for _, id := range freed {
		ended, ok := s.ended[id]
		if !ok {
			s.t.Fatalf("pass freed %s, which no schedule step finished", id)
		}
		if age := s.world.now.Sub(ended); age < keep {
			s.t.Fatalf("%s freed %s after its completion with Days kept %d\n%s", id, age, s.daysKept, strings.Join(s.log, "\n"))
		}
		delete(s.ended, id)
		s.note("freed %s", id)
	}
}

func newSchedule(t *testing.T, mk func(*testing.T, *retentionWorld) retentionSystem, daysKept int) *invariantSchedule {
	t.Helper()
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	w := &retentionWorld{now: start, bootAt: start.Add(-48 * time.Hour)}
	return &invariantSchedule{t: t, world: w, sys: mk(t, w), daysKept: daysKept, ended: map[string]time.Time{}}
}

func randomDuration(rng *rand.Rand, lo, hi time.Duration) time.Duration {
	return lo + time.Duration(rng.Int64N(int64(hi-lo)+1))
}

func TestRetention_NoRunFreedBeforeItsOwnDaysKept(t *testing.T) {
	daysChoices := []int{0, 1, 2, 7, 14, 30}
	statuses := []string{"completed", "failed", "aborted"}
	for name, mk := range retentionSystems {
		t.Run(name, func(t *testing.T) {
			t.Run("wall stepped forward past Days kept", func(t *testing.T) {
				s := newSchedule(t, mk, 7)
				s.finish("completed")
				s.run(time.Hour)
				s.pass()
				s.stepWall(10 * 24 * time.Hour)
				s.run(time.Hour)
				s.pass()
			})
			t.Run("a run failed while the wall was behind, then corrected", func(t *testing.T) {
				s := newSchedule(t, mk, 7)
				s.stepWall(-10 * 24 * time.Hour)
				s.finish("failed")
				s.stepWall(10 * 24 * time.Hour)
				s.run(time.Hour)
				s.pass()
			})
			t.Run("a reboot whose wall is ahead", func(t *testing.T) {
				s := newSchedule(t, mk, 7)
				s.finish("completed")
				s.run(time.Hour)
				s.pass()
				s.reboot(time.Hour, 10*24*time.Hour)
				s.run(time.Hour)
				s.pass()
			})
			t.Run("Days kept lowered then raised", func(t *testing.T) {
				s := newSchedule(t, mk, 30)
				s.finish("aborted")
				s.run(2 * 24 * time.Hour)
				s.pass()
				s.setDays(1)
				s.run(time.Hour)
				s.pass()
				s.finish("completed")
				s.setDays(14)
				s.run(13 * 24 * time.Hour)
				s.pass()
			})
			t.Run("a run past Days kept on the recorded clock is freed", func(t *testing.T) {
				s := newSchedule(t, mk, 1)
				s.finish("failed")
				for range 26 {
					s.run(time.Hour)
					s.pass()
				}
				if len(s.ended) != 0 {
					t.Errorf("runs still kept 26 h after their end with Days kept 1: %v\n%s", s.ended, strings.Join(s.log, "\n"))
				}
			})
			for seed := range uint64(16) {
				t.Run("seed "+strconv.FormatUint(seed, 10), func(t *testing.T) {
					rng := rand.New(rand.NewPCG(seed, 0x6d61726f747465))
					s := newSchedule(t, mk, daysChoices[rng.IntN(len(daysChoices))])
					for range 250 {
						switch p := rng.IntN(100); {
						case p < 25:
							s.finish(statuses[rng.IntN(len(statuses))])
						case p < 30:
							d := randomDuration(rng, 3*time.Minute, 15*24*time.Hour)
							if rng.IntN(2) == 0 {
								d = -d
							}
							s.stepWall(d)
						case p < 34:
							skew := s.world.skew
							switch rng.IntN(3) {
							case 0:
								skew = 0
							case 1:
								skew = randomDuration(rng, -10*24*time.Hour, 10*24*time.Hour)
							}
							s.reboot(randomDuration(rng, 0, 10*24*time.Hour), skew)
						case p < 39:
							s.setDays(daysChoices[rng.IntN(len(daysChoices))])
						}
						s.run(randomDuration(rng, 5*time.Minute, time.Hour))
						s.pass()
					}
				})
			}
		})
	}
}
