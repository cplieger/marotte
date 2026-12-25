package kirosession

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fillJournal writes closed run removals, dated r, until the journal passes journalCompactSize.
func fillJournal(t *testing.T, env *settleEnv, r json.RawMessage) {
	t.Helper()
	var body strings.Builder
	for body.Len() <= journalCompactSize {
		for _, row := range closedRun(t, testEntry(t, testWF), r) {
			body.WriteString(line(t, row))
		}
	}
	env.j.Close()
	mustWrite(t, filepath.Join(env.cfg, journalName), body.String())
	env.restart(t)
}

func journalSize(t *testing.T, env *settleEnv) int64 {
	t.Helper()
	info, err := os.Stat(filepath.Join(env.cfg, journalName))
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

func at(env *settleEnv, now R, ok bool) { env.r.clock = func() (R, bool) { return now, ok } }

func TestSettle_ShortensTheJournal(t *testing.T) {
	day := R(24 * time.Hour)

	t.Run("a removal older than its TTL is forgotten, also after a restart", func(t *testing.T) {
		env := newSettleEnv(t)
		fillJournal(t, env, rOf(0))
		at(env, day-1, true)
		env.settle(t)
		if got := env.r.Resolve(testWF); got != PresenceRemoved || journalSize(t, env) <= journalCompactSize {
			t.Fatalf("within the TTL: presence %v, %d bytes; want the removal kept", got, journalSize(t, env))
		}
		at(env, day, true)
		env.settle(t)
		if got := journalSize(t, env); got != 0 {
			t.Errorf("journal is %d bytes after its TTL, want 0", got)
		}
		env.restart(t)
		if got := env.r.Resolve(testWF); got != PresenceAbsent {
			t.Errorf("presence %v, want absent", got)
		}
	})
	t.Run("a removal is kept while its run is back on disk", func(t *testing.T) {
		env := newSettleEnv(t)
		fillJournal(t, env, rOf(0))
		if err := os.Mkdir(filepath.Join(env.sessionsPath, "b2", "workflows", testWF), 0o700); err != nil {
			t.Fatal(err)
		}
		at(env, 9*day, true)
		env.settle(t)
		if got := env.r.Resolve(testWF); got != PresenceRemoved {
			t.Errorf("presence %v, want removed: the folder is a write-back", got)
		}
	})
	t.Run("with no clock only removals that name no run are dropped", func(t *testing.T) {
		env := newSettleEnv(t)
		fillJournal(t, env, rOf(0))
		before := journalSize(t, env)
		other := testEntry(t, testWF)
		mustAppend(t, env.j, abandoned(other, rOf(0))...)
		at(env, 0, false)
		env.settle(t)
		if got := journalSize(t, env); got != before {
			t.Errorf("journal is %d bytes, want the %d of the run removals", got, before)
		}
		env.restart(t)
		if _, ok := env.j.Entry(other); ok || env.r.Resolve(testWF) != PresenceRemoved {
			t.Errorf("the entry without a fact is there: %v, presence %v; want it gone and the run removed",
				ok, env.r.Resolve(testWF))
		}
	})
	t.Run("a claim given up before its begin row does not stop the pass", func(t *testing.T) {
		env := newSettleEnv(t)
		fillJournal(t, env, rOf(0))
		claim := testEntry(t, testWF)
		mustAppend(t, env.j,
			journalRow{E: claim, Op: opStage, N: 1, Root: baseHome, Name: claim + ".claim-1", SHA256: strings.Repeat("0", 64)},
			journalRow{E: claim, Op: opAbandon, R: rNull})
		at(env, 9*day, true)
		env.settle(t)
		if got := journalSize(t, env); got != 0 {
			t.Errorf("journal is %d bytes, want 0", got)
		}
	})
	t.Run("a removal closed without a date is dated, then forgotten", func(t *testing.T) {
		env := newSettleEnv(t)
		mustAppend(t, env.j, closedRun(t, testEntry(t, testWF), rNull)...)
		at(env, day, true)
		env.settle(t)
		at(env, 2*day-1, true)
		env.settle(t)
		if got := env.r.Resolve(testWF); got != PresenceRemoved {
			t.Errorf("presence %v within a TTL of its date, want removed", got)
		}
		at(env, 2*day, true)
		env.settle(t)
		if got := journalSize(t, env); got != 0 {
			t.Errorf("journal is %d bytes, want 0", got)
		}
	})
}

func TestJournal_CompactJudgesAnEntryOnce(t *testing.T) {
	env := newSettleEnv(t)
	fillJournal(t, env, rOf(0))
	asked := 0
	if _, err := env.j.Compact(R(48*time.Hour), true, func(string) bool { asked++; return asked%2 == 0 }); err != nil {
		t.Fatal(err)
	}
	env.restart(t)
	left := env.j.Entries()
	if len(left) == 0 {
		t.Fatal("no entry was kept")
	}
	for _, e := range left {
		if e.Bad || len(e.facts()) != 1 {
			t.Fatalf("a kept entry is bad %v with %d facts, want it whole", e.Bad, len(e.facts()))
		}
	}
}

func TestSettle_ShorteningLeavesAnotherCallersRemovalWhole(t *testing.T) {
	env := newSettleEnv(t)
	fillJournal(t, env, rOf(0))
	entry := testEntry(t, testWF)
	env.makeStep(t, "b1", "sess_1")
	rows := append([]journalRow{beginRun(entry, "b1")}, freedRun(entry)...)
	rows = append(rows, env.intent(t, entry, 2, objStep, baseHome, "sessions/b1", "sess_1"), journalRow{E: entry, Op: opMoved, N: 2})
	mustAppend(t, env.j, rows...)
	trash := env.trashPath(baseHome, entry, 2)
	if err := os.Rename(filepath.Join(env.sessionsPath, "b1", "sess_1"), trash); err != nil {
		t.Fatal(err)
	}
	at(env, R(48*time.Hour), true)
	inFree, release := make(chan struct{}), make(chan struct{})
	env.r.settleHook = func(point string, n int) error {
		if point == pointFree && n == 2 {
			close(inFree)
			<-release
		}
		return nil
	}
	first := make(chan SettleReport)
	go func() {
		rep, err := env.r.Settle()
		if err != nil {
			t.Errorf("first Settle: %v", err)
		}
		first <- rep
	}()
	<-inFree
	env.settle(t)
	if got := journalSize(t, env); got > 8192 {
		t.Errorf("journal is %d bytes, want it shortened while the other caller works", got)
	}
	close(release)
	if rep := <-first; rep.Closed != 1 || rep.Failures != 0 {
		t.Errorf("first = %+v, want its removal closed", rep)
	}
	env.restart(t)
	e, ok := env.j.Entry(entry)
	if !ok {
		t.Fatal("after a restart the journal no longer names the removal")
	}
	if e.Bad || e.Closed != opDone {
		t.Errorf("after a restart the entry is bad %v, closed %q; want it done", e.Bad, e.Closed)
	}
}
