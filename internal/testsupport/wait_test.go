package testsupport

import (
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
