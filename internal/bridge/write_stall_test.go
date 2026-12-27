package bridge

import (
	"sync/atomic"
	"testing"
	"time"
)

// A first expiry that arrives past the window's end, its stallProbeAfter deadline fired late on a loaded host, has
// no reading to compare against: it takes one and waits a window rather than reaping an engine never measured.
func TestStallWatch_ALateFirstExpiryTakesTheBaselineInsteadOfReaping(t *testing.T) {
	shortenWriteStall(t, 100*time.Millisecond)
	shortenStallProbe(t, 20*time.Millisecond, 10*time.Second)
	start := time.Now()
	w := newStallWatch(advancingCPU(), &atomic.Int64{}, start)

	late := start.Add(writeStall + 50*time.Millisecond)
	if got := w.expired(late, 0); got != stallWait {
		t.Fatalf("first expiry past the window = %v, want stallWait (the baseline it lacked)", got)
	}
	if !w.next.After(late) {
		t.Fatalf("next deadline %v is not after the late expiry %v", w.next, late)
	}
	if got := w.expired(w.next, 0); got != stallBusy {
		t.Errorf("expiry one window later with CPU advancing = %v, want stallBusy", got)
	}
}

// An unreadable probe still buys no time: the late first expiry samples, and the window after it reaps.
func TestStallWatch_ALateFirstExpiryWithAnUnreadableProbeStillReaps(t *testing.T) {
	shortenWriteStall(t, 100*time.Millisecond)
	shortenStallProbe(t, 20*time.Millisecond, 10*time.Second)
	start := time.Now()
	w := newStallWatch(func() (uint64, bool) { return 0, false }, &atomic.Int64{}, start)

	w.expired(start.Add(writeStall+50*time.Millisecond), 0)
	if got := w.expired(w.next, 0); got != stallWedged {
		t.Errorf("expiry after the sampled window with no CPU reading = %v, want stallWedged", got)
	}
}
