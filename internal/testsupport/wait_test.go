package testsupport

import (
	"testing"
	"testing/synctest"
	"time"
)

// Inside a bubble the limit runs on the bubble's clock, nine tenths of the binary's -timeout after the call; it
// must not read t.Deadline, which panics there.
func TestWaitLimit_InABubbleFiresAtNineTenthsOfTheTimeout(t *testing.T) {
	timeout := binaryTimeout()
	if timeout <= 0 {
		t.Skip("the binary runs with -timeout 0, so the limit never fires")
	}
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		<-WaitLimit()
		if got, want := time.Since(start), timeout-timeout/10; got != want {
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
		{"a wait at the start", start, 10 * time.Minute, 9 * time.Minute},
		{"a late wait keeps only what is left", start.Add(5 * time.Minute), 10 * time.Minute, 4 * time.Minute},
		{"a wait past the cutoff gives up at once", start.Add(9*time.Minute + 30*time.Second), 10 * time.Minute, -30 * time.Second},
		{"a tiny timeout", start, 10 * time.Millisecond, 9 * time.Millisecond},
		{"a bubble's clock, decades behind the start", time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), 10 * time.Minute, 9 * time.Minute},
		{"a timeout too large to multiply by nine", start, 300000 * time.Hour, 270000 * time.Hour},
	} {
		if got := waitLeft(start, tc.now, tc.timeout); got != tc.want {
			t.Errorf("%s: waitLeft = %v, want %v", tc.name, got, tc.want)
		}
	}
}
