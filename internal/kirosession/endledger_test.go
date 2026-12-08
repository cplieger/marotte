//go:build linux

package kirosession

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const day = 24 * time.Hour

// ledgerHost is a simulated host: true time, a wall skew from it, CLOCK_BOOTTIME and the boot id.
type ledgerHost struct {
	c    *fakeClock
	t    *testing.T
	cfg  *dirHandle
	path string
	now  time.Time
	skew time.Duration
	boot int
}

func newLedgerHost(t *testing.T, bootAge time.Duration) *ledgerHost {
	t.Helper()
	cfg, path := configRoot(t)
	h := &ledgerHost{t: t, c: newFakeClock(t), cfg: cfg, path: path, now: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)}
	h.c.boot = bootAge
	h.sync()
	prev := bootIDNow
	bootIDNow = func() (string, error) { return "boot-" + strconv.Itoa(h.boot), nil }
	t.Cleanup(func() { bootIDNow = prev })
	return h
}

func (h *ledgerHost) sync()           { h.c.wall = h.now.Add(h.skew) }
func (h *ledgerHost) wall() time.Time { return h.now.Add(h.skew) }

// run lets d of true time pass with the host up.
func (h *ledgerHost) run(d time.Duration) {
	h.now, h.c.boot = h.now.Add(d), h.c.boot+d
	h.sync()
}

// step moves the wall by d; true time and boottime stay.
func (h *ledgerHost) step(d time.Duration) {
	h.skew += d
	h.sync()
}

// reboot powers the host off for down and boots it a minute in, the wall at skew from true time.
func (h *ledgerHost) reboot(down, skew time.Duration) {
	h.boot++
	h.now, h.c.boot, h.skew = h.now.Add(down+time.Minute), time.Minute, skew
	h.sync()
}

func (h *ledgerHost) open() *endLedger {
	h.t.Helper()
	l, err := openEndLedger(h.cfg, func() time.Duration { return bootNow() })
	if err != nil {
		h.t.Fatalf("openEndLedger: %v", err)
	}
	return l
}

func (h *ledgerHost) pass(l *endLedger, reads ...locationRead) (PassClock, map[string]runEnd) {
	h.t.Helper()
	pc, ends, err := l.Pass(reads)
	if err != nil {
		h.t.Fatalf("Pass: %v", err)
	}
	return pc, ends
}

// state is a run's state.json as KAS writes it; a zero time leaves its stamp out. read gives it the mtime of its
// latest stamp, KAS's last write.
func state(status string, started, ended time.Time, extra string) string {
	root := `"nodeId":"wf_root","status":"` + status + `"`
	if !started.IsZero() {
		root += `,"startedAt":"` + started.UTC().Format(time.RFC3339Nano) + `"`
	}
	if !ended.IsZero() {
		root += `,"endedAt":"` + ended.UTC().Format(time.RFC3339Nano) + `"`
	}
	return `{"status":"` + status + `","workspacePath":"/w","root":{` + root + extra + `}}`
}

func (h *ledgerHost) read(key, body string) locationRead {
	h.t.Helper()
	s, ok := decodeRunState([]byte(body))
	if !ok {
		h.t.Fatalf("state does not decode: %s", body)
	}
	return locationRead{Key: key, State: &s, Mtime: time.Unix(0, s.Exec.MaxLatest)}
}

func doubtful(key string) locationRead { return locationRead{Key: key} }

// age is a finished location's age on R at a pass, and whether it has one.
func age(t *testing.T, pc PassClock, ends map[string]runEnd, key string) time.Duration {
	t.Helper()
	e, ok := ends[key]
	if !ok || e.Pending {
		t.Fatalf("%s has no recorded end (%+v, %v)", key, e, ok)
	}
	return time.Duration(pc.RNow - e.R)
}

func near(got, want time.Duration) bool { return got-want < time.Second && want-got < time.Second }

// fresh opens a first ledger on a boot older than a day and runs its pass, so later reads are ordinary.
func freshLedger(t *testing.T) (*ledgerHost, *endLedger) {
	t.Helper()
	h := newLedgerHost(t, 3*day)
	l := h.open()
	h.pass(l)
	return h, l
}

// A run 13 h old at a reboot ages by uptime alone: 13 h, 19 h and 36 h at boot+0, +6 h and +23 h, removed at Days
// kept 1 at the first pass after boot+11 h; a second reboot inside the first day counts the first boot once.
func TestRetentionClock_SeveralPassesAfterAReboot(t *testing.T) {
	h, l := freshLedger(t)
	h.pass(l, h.read("wf_a", state("completed", h.now.Add(-time.Hour), h.now, "")))
	h.run(13 * time.Hour)
	done := state("completed", h.now.Add(-14*time.Hour), h.now.Add(-13*time.Hour), "")
	h.pass(l, h.read("wf_a", done))
	h.reboot(time.Minute, 0)
	for _, c := range []struct {
		after time.Duration
		want  time.Duration
	}{{0, 13 * time.Hour}, {6 * time.Hour, 19 * time.Hour}, {17 * time.Hour, 36 * time.Hour}} {
		h.run(c.after)
		pc, ends := h.pass(l, h.read("wf_a", done))
		got := age(t, pc, ends, "wf_a")
		if !near(got, c.want) {
			t.Errorf("age after %s more = %s, want %s", c.after, got, c.want)
		}
		if removed := got >= day; removed != (c.want >= day) {
			t.Errorf("age %s removable = %v at Days kept 1", got, removed)
		}
	}
	t.Run("a second reboot", func(t *testing.T) {
		h.reboot(time.Minute, 0)
		pc, ends := h.pass(l, h.read("wf_a", done))
		if got := age(t, pc, ends, "wf_a"); !near(got, 36*time.Hour) {
			t.Errorf("age after a second reboot = %s, want 36h", got)
		}
	})
}

// An 8-day shutdown with a correct wall adds nothing: run A, ended an hour before it, and run B, ended at boot+23 h,
// each age only while the host runs, across two short boots too.
func TestRetentionClock_DowntimeIsNeverCounted(t *testing.T) {
	h, l := freshLedger(t)
	a := state("failed", h.now.Add(-2*time.Hour), time.Time{}, "")
	h.pass(l, h.read("wf_a", a))
	h.run(time.Hour)
	h.pass(l, h.read("wf_a", a))
	h.reboot(8*day, 0)
	h.pass(l, h.read("wf_a", a))
	h.run(23 * time.Hour)
	b := state("completed", h.now.Add(-time.Hour), h.now, "")
	h.pass(l, h.read("wf_a", a), h.read("wf_b", b))
	h.run(time.Hour)
	pc, ends := h.pass(l, h.read("wf_a", a), h.read("wf_b", b))
	if got := age(t, pc, ends, "wf_a"); !near(got, 25*time.Hour) {
		t.Errorf("A's age at boot+24h = %s, want 1h plus 24h of uptime (its wall age is 9 d)", got)
	}
	if got := age(t, pc, ends, "wf_b"); !near(got, time.Hour) {
		t.Errorf("B's age at boot+24h = %s, want 1h", got)
	}
	t.Run("two short boots", func(t *testing.T) {
		before := age(t, pc, ends, "wf_a")
		for range 2 {
			h.reboot(3*day, 0)
			h.pass(l, h.read("wf_a", a), h.read("wf_b", b))
			h.run(time.Hour)
			pc, ends = h.pass(l, h.read("wf_a", a), h.read("wf_b", b))
		}
		if got := age(t, pc, ends, "wf_a"); !near(got, before+2*time.Hour) {
			t.Errorf("A's age after two boots = %s, want %s plus the two boots' uptime", got, before)
		}
		if got := age(t, pc, ends, "wf_a"); got >= 7*day {
			t.Errorf("A removable at %s on R, its wall age %s: downtime was counted", got, 15*day)
		}
	})
}

// The wall 10 d ahead at boot and corrected after the first pass: a run 2 d old on R keeps aging on R.
func TestRetentionClock_AWallAheadAtBootCorrectedByNTP(t *testing.T) {
	h, l := freshLedger(t)
	done := state("completed", h.now.Add(-time.Hour), h.now, "")
	h.pass(l, h.read("wf_a", done))
	h.run(2 * day)
	h.pass(l, h.read("wf_a", done))
	h.reboot(0, 10*day)
	pc, ends := h.pass(l, h.read("wf_a", done))
	if got := age(t, pc, ends, "wf_a"); !near(got, 2*day) {
		t.Errorf("age at a boot with the wall 10 d ahead = %s, want 2d", got)
	}
	h.run(time.Hour)
	h.step(-10 * day)
	pc, ends = h.pass(l, h.read("wf_a", done))
	if got := age(t, pc, ends, "wf_a"); !near(got, 2*day+time.Hour) {
		t.Errorf("age after NTP's correction = %s, want 2d1h", got)
	}
	h.run(5*day - 2*time.Hour)
	pc, ends = h.pass(l, h.read("wf_a", done))
	if got := age(t, pc, ends, "wf_a"); got >= 7*day {
		t.Errorf("age %s removable an hour before 7 d on R", got)
	}
	h.run(time.Hour)
	pc, ends = h.pass(l, h.read("wf_a", done))
	if got := age(t, pc, ends, "wf_a"); got < 7*day {
		t.Errorf("age %s at 7 d on R, want removable", got)
	}
}

// A run first observed during a same-boot jump records R_now; after the correction it ages from there.
func TestRetentionClock_ARunFirstObservedDuringTheJump(t *testing.T) {
	h, l := freshLedger(t)
	h.run(time.Hour)
	h.step(30 * day)
	pc, _ := h.pass(l)
	if pc.Trusted || !l.JumpOpen() {
		t.Fatalf("a +30 d step: Trusted %v, JumpOpen %v; want the jump quarantine open", pc.Trusted, l.JumpOpen())
	}
	done := state("completed", h.wall().Add(-time.Hour), h.wall(), "")
	pc, ends := h.pass(l, h.read("wf_a", done))
	if got := age(t, pc, ends, "wf_a"); got != 0 {
		t.Errorf("first observation during the jump: age %s, want 0 (R_now), whatever its 30 d ahead stamp says", got)
	}
	h.run(time.Hour)
	h.step(-30 * day)
	h.run(day)
	pc, ends = h.pass(l, h.read("wf_a", done))
	if got := age(t, pc, ends, "wf_a"); !near(got, 25*time.Hour) {
		t.Errorf("age after the correction = %s, want 25h", got)
	}
}

// ±30 d jumps between passes move no age; each jump's WARN is logged once and its quarantine opens.
func TestRetentionClock_ASameBootJumpMovesNoAge(t *testing.T) {
	h, l := freshLedger(t)
	done := state("completed", h.now.Add(-time.Hour), h.now, "")
	h.pass(l, h.read("wf_a", done))
	logs := captureLogs(t)
	for i, jump := range []time.Duration{30 * day, -30 * day} {
		h.run(time.Hour)
		h.step(jump)
		pc, ends := h.pass(l, h.read("wf_a", done))
		h.run(time.Hour)
		pc2, ends2 := h.pass(l, h.read("wf_a", done))
		want := time.Duration(2*i+1) * time.Hour
		if got := age(t, pc, ends, "wf_a"); !near(got, want) {
			t.Errorf("jump %s: age %s, want %s on boottime", jump, got, want)
		}
		if got := age(t, pc2, ends2, "wf_a"); !near(got, want+time.Hour) {
			t.Errorf("jump %s, next pass: age %s, want %s", jump, got, want+time.Hour)
		}
		if !l.JumpOpen() || pc2.Trusted {
			t.Errorf("jump %s: JumpOpen %v Trusted %v, want the quarantine open", jump, l.JumpOpen(), pc2.Trusted)
		}
	}
	if n := strings.Count(logs.String(), "the system clock jumped"); n != 2 {
		t.Errorf("jump WARN logged %d times for two jumps, want 2:\n%s", n, logs)
	}
	h.run(day)
	if pc, _ := h.pass(l); !pc.Trusted || l.JumpOpen() {
		t.Errorf("24 h after the last jump: Trusted %v JumpOpen %v, want trusted", pc.Trusted, l.JumpOpen())
	}
}

// A reboot after 3 d uptime and 1 d downtime with a correct wall compares nothing: no WARN, no jump quarantine. A
// +3 h step between the boot's second and third passes opens it.
func TestRetentionClock_ARebootIsNotAJump(t *testing.T) {
	h, l := freshLedger(t)
	h.run(3 * day)
	h.pass(l)
	logs := captureLogs(t)
	h.reboot(day, 0)
	h.pass(l)
	h.run(time.Hour)
	h.pass(l)
	if strings.Contains(logs.String(), "jumped") || l.JumpOpen() || l.file.Clock.Boot.JumpUntil != 0 {
		t.Errorf("a reboot read as a jump: JumpUntil %s\n%s", l.file.Clock.Boot.JumpUntil, logs)
	}
	h.run(time.Hour)
	h.step(3 * time.Hour)
	h.pass(l)
	if !l.JumpOpen() {
		t.Error("a +3 h step between the boot's second and third passes did not open the jump quarantine")
	}
}

// No ledger on a boot older than a day: the backlog ages from KAS's stamps, so a run that ended 30 d ago goes at
// Days kept 14; the next pass compares against the seeded offset and opens no quarantine.
func TestEndLedger_TheFirstLedgerSeedsTheBacklogFromKAS(t *testing.T) {
	h := newLedgerHost(t, 3*day)
	logs := captureLogs(t)
	l := h.open()
	old := state("completed", h.now.Add(-31*day), h.now.Add(-30*day), "")
	pc, ends := h.pass(l, h.read("wf_old", old))
	if got := age(t, pc, ends, "wf_old"); !near(got, 30*day) || !pc.Trusted {
		t.Errorf("first ledger on an old boot: age %s trusted %v, want 30d and trusted", got, pc.Trusted)
	}
	h.run(time.Hour)
	if pc, _ := h.pass(l, h.read("wf_old", old)); !pc.Trusted || l.JumpOpen() {
		t.Errorf("second pass: Trusted %v JumpOpen %v, want no quarantine", pc.Trusted, l.JumpOpen())
	}
	if strings.Contains(logs.String(), "WARN") {
		t.Errorf("a first initialization logged a WARN:\n%s", logs)
	}
}

// A first ledger at boottime 1 h with the wall 10 d ahead, corrected at boot+2 h: both backlog runs stay pending
// until the first trusted pass at boot+26 h, where each is recorded at its true age.
func TestEndLedger_TheFirstLedgerOnAYoungBootWaitsForTheClock(t *testing.T) {
	setup := func(t *testing.T, skew time.Duration) (*ledgerHost, *endLedger, string, string) {
		h := newLedgerHost(t, time.Hour)
		h.step(skew)
		l := h.open()
		return h, l, state("completed", h.now.Add(-6*day), h.now.Add(-5*day), ""),
			state("failed", h.now.Add(-30*day), time.Time{}, `,"children":[{"status":"failed","endedAt":"`+
				h.now.Add(-30*day).Format(time.RFC3339Nano)+`"}]`)
	}
	t.Run("the wall 10 d ahead", func(t *testing.T) {
		h, l, five, thirty := setup(t, 10*day)
		reads := func() []locationRead { return []locationRead{h.read("wf_5", five), h.read("wf_30", thirty)} }
		pc, ends := h.pass(l, reads()...)
		if !ends["wf_5"].Pending || !ends["wf_30"].Pending || pc.Trusted {
			t.Fatalf("young first ledger: ends %+v trusted %v, want both pending", ends, pc.Trusted)
		}
		h.run(time.Hour)
		h.step(-10 * day)
		pc, ends = h.pass(l, reads()...)
		trustedAt := pc.RNow + R(day)
		if pc.TrustedAt != trustedAt || !ends["wf_30"].Pending {
			t.Errorf("after the correction: TrustedAt %d, want %d (boot+26h); ends %+v", pc.TrustedAt, trustedAt, ends)
		}
		h.run(day - time.Minute)
		if pc, ends = h.pass(l, reads()...); pc.Trusted || !ends["wf_30"].Pending {
			t.Errorf("a minute before boot+26h: trusted %v ends %+v, want still pending", pc.Trusted, ends)
		}
		h.run(time.Minute)
		pc, ends = h.pass(l, reads()...)
		if got := age(t, pc, ends, "wf_5"); !near(got, 5*day+26*time.Hour-time.Hour) {
			t.Errorf("5 d run at the trusted pass: age %s, want its true age", got)
		} else if got >= 14*day {
			t.Errorf("5 d run removable at Days kept 14")
		}
		if got := age(t, pc, ends, "wf_30"); got < 14*day {
			t.Errorf("30 d run at the trusted pass: age %s, want removable at Days kept 14", got)
		}
		if l.file.Clock.First != nil {
			t.Errorf("first = %+v after every pending entry converted, want null", l.file.Clock.First)
		}
	})
	t.Run("a correct wall", func(t *testing.T) {
		h, l, _, thirty := setup(t, 0)
		h.pass(l, h.read("wf_30", thirty))
		h.run(23*time.Hour - time.Minute)
		if _, ends := h.pass(l, h.read("wf_30", thirty)); !ends["wf_30"].Pending {
			t.Errorf("before boot+24h: %+v, want pending", ends)
		}
		h.run(time.Minute)
		pc, ends := h.pass(l, h.read("wf_30", thirty))
		if got := age(t, pc, ends, "wf_30"); !near(got, 30*day+23*time.Hour) {
			t.Errorf("at boot+24h: age %s, want its true age", got)
		}
	})
	t.Run("a doubtful read stays pending", func(t *testing.T) {
		h, l, five, _ := setup(t, 0)
		h.pass(l, h.read("wf_5", five))
		h.run(day)
		pc, ends := h.pass(l, doubtful("wf_5"))
		if _, has := ends["wf_5"]; has || !pc.Trusted || !l.file.Runs["wf_5"].Pending || l.file.Clock.First == nil {
			t.Fatalf("doubtful at the trusted pass: ends %+v entry %+v first %v", ends, l.file.Runs["wf_5"], l.file.Clock.First)
		}
		h.run(time.Hour)
		pc, ends = h.pass(l, h.read("wf_5", five))
		if got := age(t, pc, ends, "wf_5"); !near(got, 5*day+25*time.Hour) {
			t.Errorf("readable at the next trusted pass: age %s, want its true age", got)
		}
		if l.file.Clock.First != nil {
			t.Error("first kept after the last pending entry converted")
		}
	})
	t.Run("the wall 10 d behind, a run stamped during this boot", func(t *testing.T) {
		h := newLedgerHost(t, time.Hour)
		h.step(-10 * day)
		h.run(time.Hour)
		done := state("completed", h.wall().Add(-time.Minute), h.wall(), "")
		h.run(time.Hour)
		l := h.open()
		h.pass(l, h.read("wf_a", done))
		h.run(time.Hour)
		h.step(10 * day)
		h.pass(l, h.read("wf_a", done))
		h.run(day)
		pc, ends := h.pass(l, h.read("wf_a", done))
		if got := age(t, pc, ends, "wf_a"); !near(got, 26*time.Hour) {
			t.Errorf("age at the trusted pass = %s, want its true 26h (the corrected wall alone says 10d26h)", got)
		}
	})
	t.Run("a pre-boot run, the wall 3 d behind at the first ledger", func(t *testing.T) {
		h := newLedgerHost(t, time.Hour)
		done := state("completed", h.now.Add(-2*day), h.now.Add(-2*day), "")
		h.step(-3 * day)
		l := h.open()
		h.pass(l, h.read("wf_a", done))
		h.run(time.Hour)
		h.step(3 * day)
		h.pass(l, h.read("wf_a", done))
		h.run(day)
		pc, ends := h.pass(l, h.read("wf_a", done))
		trueAge := 2*day + 25*time.Hour
		if got := age(t, pc, ends, "wf_a"); got > trueAge {
			t.Errorf("age %s over its true age %s", got, trueAge)
		}
	})
	t.Run("a reboot before the trusted pass", func(t *testing.T) {
		h, l, five, _ := setup(t, 0)
		h.pass(l, h.read("wf_5", five))
		h.run(time.Hour)
		h.pass(l, h.read("wf_5", five))
		h.reboot(day, 0)
		h.pass(l, h.read("wf_5", five))
		h.run(day)
		pc, ends := h.pass(l, h.read("wf_5", five))
		trueAge := 5*day + time.Hour + day + time.Minute + day
		if got := age(t, pc, ends, "wf_5"); got > trueAge || !near(got, trueAge-day-time.Minute) {
			t.Errorf("age %s, want its true age %s less the downtime", got, trueAge)
		}
	})
}

func TestPendingAge_TakesTheMinimum(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name  string
		first Anchor
		rNow  R
		wall  time.Time
		seed  time.Time
		want  time.Duration
	}{
		{
			"wall ahead at the first ledger",
			Anchor{R: 0, Wall: t0.Add(10 * day).UnixNano()},
			R(day), t0.Add(day),
			t0.Add(-5 * day), 6 * day,
		},
		{
			"wall behind, stamped during the boot",
			Anchor{R: 0, Wall: t0.Add(-10 * day).UnixNano()},
			R(day), t0.Add(day),
			t0.Add(-10*day - time.Hour), day + time.Hour,
		},
		{
			"wall behind, stamped before the boot",
			Anchor{R: 0, Wall: t0.Add(-3 * day).UnixNano()},
			R(day), t0.Add(day),
			t0.Add(-2 * day), 0,
		},
		{"a future seed", Anchor{R: 0, Wall: t0.UnixNano()}, R(day), t0.Add(day), t0.Add(30 * day), 0},
		{
			"downtime before the trusted pass",
			Anchor{R: 0, Wall: t0.UnixNano()},
			R(day), t0.Add(2 * day),
			t0.Add(-day), 2 * day,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := pendingAge(c.first, c.rNow, c.wall, c.seed); got != c.want {
				t.Errorf("pendingAge = %s, want %s", got, c.want)
			}
		})
	}
}

func writeLedgerFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func asides(t *testing.T, dir string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, ledgerName+unreadInfix+"*"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// An unreadable ledger is set aside and reseeded: R continues from its r_last when that parses, every location
// records R_now, the boot window is open, and the WARN is logged.
func TestRetentionClock_AnUnreadLedgerReseedsTheClock(t *testing.T) {
	t.Run("r_last parses", func(t *testing.T) {
		h := newLedgerHost(t, 3*day)
		writeLedgerFile(t, h.path, ledgerName, `{"version":1,"clock":{"r_last":123456789`)
		logs := captureLogs(t)
		l := h.open()
		if l.file.Clock.Boot.R0 != 123456789 || l.file.Clock.Boot.WindowUntil != runClockQuarantine {
			t.Errorf("reseed boot = %+v, want r0 from r_last and the window open", l.file.Clock.Boot)
		}
		if len(asides(t, h.path)) != 1 || !strings.Contains(logs.String(), "could not be read") {
			t.Errorf("asides %v, logs %s; want one set-aside and the WARN", asides(t, h.path), logs)
		}
		old := state("completed", h.now.Add(-31*day), h.now.Add(-30*day), "")
		pc, ends := h.pass(l, h.read("wf_old", old))
		if got := age(t, pc, ends, "wf_old"); got != 0 {
			t.Errorf("a reseeded location's age = %s, want 0 (R_now)", got)
		}
	})
	t.Run("r_last does not parse", func(t *testing.T) {
		h := newLedgerHost(t, 3*day)
		writeLedgerFile(t, h.path, ledgerName, `garbage`)
		if l := h.open(); l.file.Clock.Boot.R0 != R(h.wall().UnixNano()) {
			t.Errorf("r0 = %d, want wall_now %d", l.file.Clock.Boot.R0, h.wall().UnixNano())
		}
	})
	t.Run("a missing ledger beside the journal", func(t *testing.T) {
		h := newLedgerHost(t, 3*day)
		writeLedgerFile(t, h.path, journalName, "")
		writeLedgerFile(t, h.path, ledgerName+unreadInfix+"5", `{"clock":{"r_last":42}}`)
		writeLedgerFile(t, h.path, ledgerName+unreadInfix+"9", `{"clock":{"r_last":77}}`)
		l := h.open()
		if l.file.Seed != seedReseed || l.file.Clock.Boot.R0 != 77 {
			t.Errorf("seed %q r0 %d, want a reseed from the newest set-aside's r_last 77", l.file.Seed, l.file.Clock.Boot.R0)
		}
	})
	t.Run("a missing ledger beside the journal alone", func(t *testing.T) {
		h := newLedgerHost(t, 3*day)
		writeLedgerFile(t, h.path, journalName, "")
		l := h.open()
		old := state("completed", h.now.Add(-31*day), h.now.Add(-30*day), "")
		pc, ends := h.pass(l, h.read("wf_old", old))
		if got := age(t, pc, ends, "wf_old"); got != 0 {
			t.Errorf("age = %s, want 0: the journal proves a ledger existed, so this is a reseed", got)
		}
	})
	t.Run("a crash between the set-aside and the rename", func(t *testing.T) {
		h := newLedgerHost(t, 3*day)
		writeLedgerFile(t, h.path, ledgerName, `garbage`)
		h.open()
		raw, err := os.ReadFile(filepath.Join(h.path, ledgerName))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(h.path, ledgerName), filepath.Join(h.path, ledgerName+reseedSuffix)); err != nil {
			t.Fatal(err)
		}
		writeLedgerFile(t, h.path, ledgerName, `garbage again`)
		l := h.open()
		if l.file.Seed != seedReseed || len(asides(t, h.path)) != 2 {
			t.Errorf("seed %q asides %v, want the staged reseed finished and the unreadable file set aside", l.file.Seed, asides(t, h.path))
		}
		if got, _ := os.ReadFile(filepath.Join(h.path, ledgerName)); string(got) != string(raw) {
			t.Errorf("ledger = %s, want the staged reseed %s", got, raw)
		}
	})
	t.Run("Days kept N through a jump and a reboot", func(t *testing.T) {
		h := newLedgerHost(t, 5*time.Minute)
		h.step(-3 * day)
		writeLedgerFile(t, h.path, ledgerName, `garbage`)
		l := h.open()
		done := state("completed", h.now.Add(-7*day), h.now.Add(-6*day), "")
		h.pass(l, h.read("wf_a", done))
		h.run(time.Hour)
		h.step(3 * day)
		h.pass(l, h.read("wf_a", done))
		h.run(9 * time.Hour)
		h.reboot(time.Hour, 0)
		h.run(7*day - 10*time.Hour - time.Minute)
		pc, ends := h.pass(l, h.read("wf_a", done))
		if got := age(t, pc, ends, "wf_a"); got >= 7*day {
			t.Errorf("age %s: a run aged 6 d by its old end freed before 7 more days on R", got)
		}
	})
}

// A corrupt ledger reseeds from observation: a run 30 d old by KAS's stamps starts at R_now.
func TestEndLedger_ACorruptLedgerSeedsFromObservation(t *testing.T) {
	h := newLedgerHost(t, 3*day)
	writeLedgerFile(t, h.path, ledgerName, `{"version":1,"runs":{"wf_a":null},"clock":{"boot":{"id":"x"}}}`)
	l := h.open()
	old := state("completed", h.now.Add(-31*day), h.now.Add(-30*day), "")
	pc, ends := h.pass(l, h.read("wf_old", old))
	if got := age(t, pc, ends, "wf_old"); got != 0 {
		t.Errorf("age = %s, want 0: a reseed never reads KAS's stamps", got)
	}
}

// The backlog seed is root.endedAt when KAS stamped one, whatever a later re-serialise did to the mtime, else the
// later of the latest stamp and the mtime.
func TestEndLedger_MtimeSeedsOnlyAStateWithoutTimestamps(t *testing.T) {
	h := newLedgerHost(t, 3*day)
	l := h.open()
	ended := h.read("wf_done", state("completed", h.now.Add(-21*day), h.now.Add(-20*day), ""))
	bare := h.read("wf_bare", `{"status":"failed","root":{"nodeId":"n","status":"failed"}}`)
	bare.Mtime = h.now.Add(-9 * day)
	ended.Mtime = h.now.Add(-time.Hour)
	started := h.read("wf_started", state("aborted", h.now.Add(-12*day), time.Time{}, ""))
	started.Mtime = h.now.Add(-15 * day)
	pc, ends := h.pass(l, ended, bare, started)
	for key, want := range map[string]time.Duration{"wf_done": 20 * day, "wf_bare": 9 * day, "wf_started": 12 * day} {
		if got := age(t, pc, ends, key); !near(got, want) {
			t.Errorf("%s: age %s, want %s", key, got, want)
		}
	}
}

// A retry after the clock is set back 30 d, every stamp at or below max_latest but a new root.startedAt, is a new
// execution, so its end is R_now and the old end never expires it.
func TestEndLedger_ABackwardJumpBeforeARetryIsANewExecution(t *testing.T) {
	h, l := freshLedger(t)
	h.pass(l, h.read("wf_a", state("failed", h.now.Add(-time.Hour), time.Time{}, "")))
	h.run(10 * day)
	h.step(-30 * day)
	retry := state("completed", h.wall().Add(-time.Hour), h.wall(), "")
	pc, ends := h.pass(l, h.read("wf_a", retry))
	if got := age(t, pc, ends, "wf_a"); got != 0 {
		t.Errorf("retry's age = %s, want 0 (a new execution at R_now)", got)
	}
}

// A read that adds a root.startedAt later than every stamp is a new execution, not a write-back.
func TestEndLedger_ALaterStartIsANewExecution(t *testing.T) {
	h, l := freshLedger(t)
	end := h.now
	h.pass(l, h.read("wf_a", state("completed", time.Time{}, end, "")))
	h.run(day)
	pc, ends := h.pass(l, h.read("wf_a", state("completed", h.now, end, "")))
	if got := age(t, pc, ends, "wf_a"); got != 0 {
		t.Errorf("age = %s, want 0 (R_now): a start after every stamp is a retry", got)
	}
}

// Reads that drop, reorder or restore fields keep the first end.
func TestEndLedger_AlternatingFieldsNeverPostpone(t *testing.T) {
	h, l := freshLedger(t)
	start, end := h.now.Add(-time.Hour), h.now
	full := state("completed", start, end, `,"children":[{"status":"completed","startedAt":"`+start.Format(time.RFC3339Nano)+`"}]`)
	h.pass(l, h.read("wf_a", full))
	thin := `{"workspacePath":"/w","root":{"endedAt":"` + end.Format(time.RFC3339Nano) + `","status":"completed","nodeId":"wf_root"},"status":"completed"}`
	for i := range 6 {
		h.run(day)
		body := full
		if i%2 == 0 {
			body = thin
		}
		pc, ends := h.pass(l, h.read("wf_a", body))
		if got, want := age(t, pc, ends, "wf_a"), time.Duration(i+1)*day; !near(got, want) {
			t.Fatalf("pass %d: age %s, want %s", i, got, want)
		}
	}
}

// A claimless write-back that adds a missing root.startedAt keeps the end.
func TestEndLedger_AWriteBackAddsStartedAtWithNoReset(t *testing.T) {
	h, l := freshLedger(t)
	end := h.now
	h.pass(l, h.read("wf_a", state("completed", time.Time{}, end, "")))
	h.run(day)
	pc, ends := h.pass(l, h.read("wf_a", state("completed", end.Add(-time.Hour), end, "")))
	if got := age(t, pc, ends, "wf_a"); !near(got, day) {
		t.Errorf("age after the write-back = %s, want 1d", got)
	}
}

// No terminal stamp backdates an end: a run started 10 d ago that fails now, a missing-start retry after a backward
// step, and two opposite steps between passes.
func TestEndLedger_AnOldStartIsNoTerminalEnd(t *testing.T) {
	t.Run("an old start failing now", func(t *testing.T) {
		h, l := freshLedger(t)
		pc, ends := h.pass(l, h.read("wf_a", state("failed", h.now.Add(-10*day), time.Time{}, "")))
		if got := age(t, pc, ends, "wf_a"); got != 0 {
			t.Errorf("age = %s, want 0", got)
		}
	})
	t.Run("a missing-start retry after a backward step", func(t *testing.T) {
		h, l := freshLedger(t)
		node := func(at time.Time) string {
			return `,"children":[{"status":"failed","endedAt":"` + at.Format(time.RFC3339Nano) + `"}]`
		}
		h.pass(l, h.read("wf_a", state("failed", time.Time{}, time.Time{}, node(h.now))))
		h.run(10 * day)
		h.step(-15 * day)
		pc, ends := h.pass(l, h.read("wf_a", state("failed", time.Time{}, time.Time{}, node(h.wall()))))
		if got := age(t, pc, ends, "wf_a"); got != 0 {
			t.Errorf("age = %s, want 0: a rewritten stamp is a fresh observation", got)
		}
	})
	t.Run("two opposite steps between passes", func(t *testing.T) {
		h, l := freshLedger(t)
		done := state("completed", h.now.Add(-time.Hour), h.now, "")
		h.pass(l, h.read("wf_a", done))
		h.run(time.Hour)
		h.step(5 * day)
		h.run(time.Hour)
		h.step(-5 * day)
		h.run(time.Hour)
		pc, ends := h.pass(l, h.read("wf_a", done))
		if got := age(t, pc, ends, "wf_a"); !near(got, 3*time.Hour) {
			t.Errorf("age = %s, want 3h", got)
		}
	})
}

// A location no longer listed is dropped; a doubtful one keeps its entry.
func TestEndLedger_DropsOnlyLocationsGoneFromDisk(t *testing.T) {
	h, l := freshLedger(t)
	done := state("completed", h.now.Add(-time.Hour), h.now, "")
	h.pass(l, h.read("wf_a", done), h.read("wf_b", done))
	h.run(time.Hour)
	h.pass(l, doubtful("wf_a"))
	if _, ok := l.file.Runs["wf_b"]; ok {
		t.Error("wf_b's entry kept after its location left the disk")
	}
	h.run(time.Hour)
	pc, ends := h.pass(l, h.read("wf_a", done))
	if got := age(t, pc, ends, "wf_a"); !near(got, 2*time.Hour) {
		t.Errorf("wf_a after a doubtful read: age %s, want 2h", got)
	}
	l2 := h.open()
	h.run(time.Hour)
	pc, ends = h.pass(l2, h.read("wf_a", done))
	if got := age(t, pc, ends, "wf_a"); !near(got, 3*time.Hour) {
		t.Errorf("after a reopen: age %s, want 3h", got)
	}
}

// A read between passes that proves a new execution records R_now and writes it, so the next open reads it; an
// unchanged read keeps the recorded end.
func TestEndLedger_ObserveRecordsANewExecution(t *testing.T) {
	h, l := freshLedger(t)
	h.pass(l, h.read("wf_a", state("failed", h.now.Add(-time.Hour), time.Time{}, "")))
	first, ok := l.Lookup("wf_a")
	if !ok {
		t.Fatal("Setup: no end recorded for wf_a")
	}
	h.run(2 * day)

	same, _, err := l.Observe(h.read("wf_a", state("failed", h.now.Add(-2*day-time.Hour), time.Time{}, "")))
	if err != nil || same != first {
		t.Errorf("Observe(unchanged) = %+v, %v; want the recorded end %+v", same, err, first)
	}
	got, pc, err := l.Observe(h.read("wf_a", state("failed", h.now.Add(-time.Minute), time.Time{}, "")))
	if err != nil || got.R != pc.RNow {
		t.Fatalf("Observe(retried) = %+v, %v; want the end at R_now %d", got, err, pc.RNow)
	}
	if again, ok := h.open().Lookup("wf_a"); !ok || again != got {
		t.Errorf("reopened Lookup = %+v, %v; want the observed end %+v written", again, ok, got)
	}
}
