package testsupport

import (
	"flag"
	"testing"
	"testing/synctest"
	"time"
)

// Inside a bubble the limit runs on the bubble's clock, nine tenths of the binary's -timeout after the call; it
// must not read t.Deadline, which panics there.
func TestWaitLimit_InABubbleFiresAtNineTenthsOfTheTimeout(t *testing.T) {
	timeout, _ := flag.Lookup("test.timeout").Value.(flag.Getter).Get().(time.Duration)
	if timeout <= 0 {
		t.Skip("the binary runs with -timeout 0, so the limit never fires")
	}
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		<-WaitLimit()
		if got, want := time.Since(start), timeout*9/10; got != want {
			t.Errorf("the limit fired %v after the call, want %v", got, want)
		}
	})
}

// Outside a bubble the limit leaves a wait the binary's -timeout, less the tenth kept for the report.
func TestWaitLimit_LeavesAWaitTheBinarysTimeout(t *testing.T) {
	if _, ok := t.Deadline(); !ok {
		t.Skip("the binary runs with -timeout 0, so the limit never fires")
	}
	select {
	case <-WaitLimit():
		t.Fatal("the limit fired at once, with the binary's -timeout still ahead")
	case <-time.After(10 * time.Millisecond):
	}
}
