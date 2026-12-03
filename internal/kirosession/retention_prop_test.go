//go:build retentioninvariant

// Built with -tags retentioninvariant until the recorded retention clock replaces the wall-clock rule this test is
// red against; the tag then goes and the test runs in every suite.

package kirosession

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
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

// wallRetention is the wall-clock age rule: PurgeFinishedRuns' cutoff over RunCandidates and purgeKeep.
type wallRetention struct {
	world    *retentionWorld
	sessions string
	reaper   *Reaper
}

func newWallRetention(t *testing.T, w *retentionWorld) retentionSystem {
	t.Helper()
	_, sessions := store(t)
	return &wallRetention{world: w, sessions: sessions, reaper: New(sessions, testWorkspace)}
}

func (s *wallRetention) finish(t *testing.T, id, status string) {
	t.Helper()
	wall := s.world.wall()
	root := `{"nodeId":"` + id + `","status":"` + status + `","startedAt":"` + wall.Add(-time.Minute).UTC().Format(time.RFC3339Nano) + `"`
	if status == "completed" {
		root += `,"endedAt":"` + wall.UTC().Format(time.RFC3339Nano) + `"`
	}
	body := `{"workflowId":"` + id + `","status":"` + status + `","workspacePath":"` + testWorkspace + `","root":` + root + `}}`
	path := filepath.Join(s.sessions, "b1", workflowsDirName, id, runStateFileName)
	writeFile(t, path, body)
	setMtime(t, path, wall)
}

func (s *wallRetention) pass(t *testing.T, daysKept int) []string {
	t.Helper()
	cut := s.world.wall().Add(-max(time.Duration(daysKept)*24*time.Hour, invariantSettle))
	cands, err := s.reaper.RunCandidates(cut)
	if err != nil {
		t.Fatal(err)
	}
	var freed []string
	for _, r := range cands.Runs {
		if !FinishedStatus(r.Status) || !r.EndedAt.Before(cut) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(s.sessions, "b1", workflowsDirName, r.WorkflowID)); err != nil {
			t.Fatal(err)
		}
		freed = append(freed, r.WorkflowID)
	}
	return freed
}

// retentionSystems are the rules the invariant is checked on.
var retentionSystems = map[string]func(*testing.T, *retentionWorld) retentionSystem{
	"wall": newWallRetention,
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
			for seed := range uint64(64) {
				t.Run("seed "+strconv.FormatUint(seed, 10), func(t *testing.T) {
					rng := rand.New(rand.NewPCG(seed, 0x6d61726f747465))
					s := newSchedule(t, mk, daysChoices[rng.IntN(len(daysChoices))])
					for range 400 {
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
