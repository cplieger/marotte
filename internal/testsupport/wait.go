package testsupport

import (
	"flag"
	"testing"
	"time"
)

// binaryStart is read as the test binary starts, before any test or synctest bubble runs. t.Deadline panics
// inside a bubble, so WaitLimit places the binary's -timeout on the real clock itself.
var binaryStart = time.Now()

// WaitLimit fires when a test's wait should give up: at the test binary's -timeout after the binary started, less a
// reserve for the wait's own failure report of a tenth of the timeout, at most 10 s (best effort: a stalled runner
// delays both). Inside a synctest bubble it fires the timeout less that reserve after the call, on the bubble's
// clock. It never fires under -timeout 0.
func WaitLimit() <-chan time.Time {
	timeout := binaryTimeout()
	if timeout <= 0 {
		return nil
	}
	return time.After(waitLeft(binaryStart, time.Now(), timeout))
}

// waitLeft is how long a wait starting at now may run: until timeout less its reserve after start, and never longer
// than that, which is what a bubble's clock, decades behind start, gets.
func waitLeft(start, now time.Time, timeout time.Duration) time.Duration {
	limit := timeout - min(timeout/10, 10*time.Second)
	return min(start.Add(limit).Sub(now), limit)
}

// pollEvery is how often Await checks its condition.
const pollEvery = 5 * time.Millisecond

// Eventually fails tb, naming what it waited for, unless cond holds before WaitLimit fires.
func Eventually(tb testing.TB, what string, cond func() bool) {
	tb.Helper()
	if !Await(cond) {
		tb.Fatalf("timed out waiting for %s", what)
	}
}

// Await reports whether cond holds before WaitLimit fires. It checks cond at once, then at each tick every few
// milliseconds, and once more when it sees the limit has fired, so a condition met as the limit fires still counts.
// cond runs on the caller's goroutine and must return promptly.
func Await(cond func() bool) bool {
	return await(cond, WaitLimit())
}

func await(cond func() bool, limit <-chan time.Time) bool {
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for !cond() {
		select {
		case <-limit:
			return cond()
		case <-tick.C:
			// A limit that fired with this tick ends the wait: the tick buys no extra check.
			select {
			case <-limit:
				return cond()
			default:
			}
		}
	}
	return true
}

// binaryTimeout is the test binary's -timeout, zero outside go test.
func binaryTimeout() time.Duration {
	f := flag.Lookup("test.timeout")
	if f == nil {
		return 0
	}
	d, _ := f.Value.(flag.Getter).Get().(time.Duration)
	return d
}
