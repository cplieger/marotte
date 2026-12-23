package testsupport

import (
	"fmt"
	"testing"
	"testing/synctest"
	"time"
)

// Inside a bubble the limit runs on the bubble's clock, the binary's -timeout less its reserve after the call; it
// must not read t.Deadline, which panics there.
func TestWaitLimit_InABubbleFiresAtTheTimeoutLessItsReserve(t *testing.T) {
	timeout := binaryTimeout()
	if timeout <= 0 {
		t.Skip("the binary runs with -timeout 0, so the limit never fires")
	}
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		<-WaitLimit()
		if got, want := time.Since(start), timeout-min(timeout/10, 10*time.Second); got != want {
			t.Errorf("the limit fired %v after the call, want %v", got, want)
		}
	})
}

// Await keeps checking until the condition holds, however long that takes short of the limit.
func TestAwait_HoldsOnceTheConditionDoes(t *testing.T) {
	timeout := binaryTimeout()
	if timeout <= 0 {
		t.Skip("the binary runs with -timeout 0, so the limit never fires")
	}
	synctest.Test(t, func(t *testing.T) {
		ready := time.Now().Add((timeout - min(timeout/10, 10*time.Second)) / 2)
		if !Await(func() bool { return !time.Now().Before(ready) }) {
			t.Fatal("Await gave up on a condition that held halfway to the limit")
		}
		if late := time.Since(ready); late > pollEvery {
			t.Errorf("Await saw the condition %v after it held, want at most %v", late, pollEvery)
		}
	})
}

// Await gives up when the limit fires.
func TestAwait_GivesUpAtTheLimit(t *testing.T) {
	timeout := binaryTimeout()
	if timeout <= 0 {
		t.Skip("the binary runs with -timeout 0, so the limit never fires")
	}
	left := timeout - min(timeout/10, 10*time.Second)
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		if Await(func() bool { return false }) {
			t.Fatal("Await reported a condition that never held")
		}
		if got := time.Since(start); got != left {
			t.Errorf("Await gave up %v after the call, want %v", got, left)
		}
	})
}

// A condition met as the limit fires still counts: the limit has fired here before the first tick, so only the check
// at the limit can see the condition, and it comes with no tick.
func TestAwait_ChecksOnceMoreAtTheLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fired := make(chan time.Time)
		close(fired)
		start := time.Now()
		checks := 0
		if !await(func() bool { checks++; return checks > 1 }, fired) {
			t.Fatal("await missed a condition that held when the limit fired")
		}
		if waited := time.Since(start); waited != 0 {
			t.Errorf("the check at the limit came %v after the call, want at once", waited)
		}
	})
}

// A limit and a tick both ready when the wait looks take one final check, whichever the select picks: the check at
// once and the final one, never a third. The first check outlasts both, so both are ready together; the select picks
// at random, so many rounds let the tick win at least once.
func TestAwait_ALimitReadyWithATickTakesOneFinalCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for round := range 64 {
			limit := time.After(pollEvery)
			checks := 0
			held := await(func() bool {
				checks++
				if checks == 1 {
					time.Sleep(2 * pollEvery) // the tick and the limit both fire meanwhile
				}
				if checks > 2 {
					t.Fatalf("round %d: await made check %d with the limit and a tick both ready", round, checks)
				}
				return false
			}, limit)
			if held || checks != 2 {
				t.Fatalf("round %d: await = %v after %d checks, want false after 2", round, held, checks)
			}
		}
	})
}

// A limit that fires between two ticks ends the wait when it fires, not at the next tick.
func TestAwait_ALimitBetweenTicksEndsTheWaitWhenItFires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		at := pollEvery + pollEvery/2
		checks := 0
		held := await(func() bool {
			checks++
			if checks > 3 {
				t.Fatalf("await made check %d, past the limit at %v", checks, at)
			}
			return false
		}, time.After(at))
		if held || checks != 3 {
			t.Errorf("await = %v after %d checks, want false after 3 (at once, the first tick, the limit)", held, checks)
		}
		if got := time.Since(start); got != at {
			t.Errorf("await ended %v after the call, want %v, when the limit fired", got, at)
		}
	})
}

// With no limit (-timeout 0) the wait lasts until the condition holds.
func TestAwait_WithNoLimitWaitsForTheCondition(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		checks := 0
		if !await(func() bool { checks++; return checks == 3 }, nil) {
			t.Fatal("await gave up with no limit")
		}
		if got, want := time.Since(start), 2*pollEvery; got != want {
			t.Errorf("the condition held %v after the call, want %v (two ticks)", got, want)
		}
	})
}

// failRecorder is a testing.TB whose Fatalf records the message instead of stopping the test.
type failRecorder struct {
	testing.TB
	msg string
}

func (r *failRecorder) Fatalf(format string, args ...any) { r.msg = fmt.Sprintf(format, args...) }

func TestEventually_FailsNamingWhatItWaitedFor(t *testing.T) {
	if binaryTimeout() <= 0 {
		t.Skip("the binary runs with -timeout 0, so the limit never fires")
	}
	synctest.Test(t, func(t *testing.T) {
		r := &failRecorder{TB: t}
		Eventually(r, "the door to open", func() bool { return false })
		if want := "timed out waiting for the door to open"; r.msg != want {
			t.Errorf("Eventually failed with %q, want %q", r.msg, want)
		}
		r = &failRecorder{TB: t}
		Eventually(r, "nothing", func() bool { return true })
		if r.msg != "" {
			t.Errorf("Eventually failed with %q on a condition that held", r.msg)
		}
	})
}

func TestWaitLeft(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name    string
		now     time.Time
		timeout time.Duration
		want    time.Duration
	}{
		{"a wait at the start keeps all but 10 s", start, 10 * time.Minute, 9*time.Minute + 50*time.Second},
		{"a late wait keeps only what is left", start.Add(5 * time.Minute), 10 * time.Minute, 4*time.Minute + 50*time.Second},
		{"a wait inside the reserve gives up at once", start.Add(9*time.Minute + 55*time.Second), 10 * time.Minute, -5 * time.Second},
		{"a timeout under 100 s keeps a tenth", start, 40 * time.Second, 36 * time.Second},
		{"a 100 s timeout keeps 10 s either way", start, 100 * time.Second, 90 * time.Second},
		{"a tiny timeout", start, 10 * time.Millisecond, 9 * time.Millisecond},
		{"a bubble's clock, decades behind the start", time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), 10 * time.Minute, 9*time.Minute + 50*time.Second},
		{"a huge timeout", start, 300000 * time.Hour, 300000*time.Hour - 10*time.Second},
	} {
		if got := waitLeft(start, tc.now, tc.timeout); got != tc.want {
			t.Errorf("%s: waitLeft = %v, want %v", tc.name, got, tc.want)
		}
	}
}
