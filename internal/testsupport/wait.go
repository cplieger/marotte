package testsupport

import (
	"flag"
	"time"
)

// binaryStart is read as the test binary starts, before any test or synctest bubble runs. t.Deadline panics
// inside a bubble, so WaitLimit places the binary's -timeout on the real clock itself.
var binaryStart = time.Now()

// WaitLimit fires when a test's wait should give up: nine tenths of the test binary's -timeout after the binary
// started, leaving the last tenth for the wait's own failure report (best effort: a stalled runner delays both).
// Inside a synctest bubble it fires nine tenths of the -timeout after the call, on the bubble's clock. It never
// fires under -timeout 0.
func WaitLimit() <-chan time.Time {
	timeout := binaryTimeout()
	if timeout <= 0 {
		return nil
	}
	return time.After(waitLeft(binaryStart, time.Now(), timeout))
}

// waitLeft is how long a wait starting at now may run: until nine tenths of timeout after start, and never longer
// than nine tenths of timeout, which is what a bubble's clock, decades behind start, gets.
func waitLeft(start, now time.Time, timeout time.Duration) time.Duration {
	limit := timeout - timeout/10
	return min(start.Add(limit).Sub(now), limit)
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
