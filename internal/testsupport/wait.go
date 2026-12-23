package testsupport

import (
	"flag"
	"time"
)

// binaryStart is read as the test binary starts, before any test or synctest bubble runs. t.Deadline panics
// inside a bubble, so WaitLimit places the binary's -timeout on the real clock itself.
var binaryStart = time.Now()

// WaitLimit fires when a test's wait should give up: at nine tenths of the test binary's -timeout, so the wait
// fails naming what it waited for before the binary's own timeout panic, which names only a stuck goroutine.
// Inside a synctest bubble, whose clock starts in 2000, it fires nine tenths of the -timeout after the call on
// the bubble's clock. It never fires under -timeout 0. A loaded runner slows the work under test, never this limit.
func WaitLimit() <-chan time.Time {
	f := flag.Lookup("test.timeout")
	if f == nil {
		return nil
	}
	timeout, _ := f.Value.(flag.Getter).Get().(time.Duration)
	if timeout <= 0 {
		return nil
	}
	limit := timeout * 9 / 10
	return time.After(min(time.Until(binaryStart.Add(limit)), limit))
}
