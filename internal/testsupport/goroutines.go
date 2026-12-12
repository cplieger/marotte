package testsupport

import (
	"runtime"
	"strings"
	"sync/atomic"
)

// stackSize is the buffer the last full dump fit in, so a caller polling every millisecond stops the world once per
// call rather than once per doubling.
var stackSize atomic.Int64

// Goroutines is every goroutine's stack, one string each. The dump is never cut short: runtime.Stack stops at its
// buffer's end, and a full package run can hold more goroutines than any fixed buffer.
func Goroutines() []string {
	buf := make([]byte, max(stackSize.Load(), 1<<20))
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			stackSize.Store(int64(len(buf)))
			return strings.Split(string(buf[:n]), "\n\n")
		}
		buf = make([]byte, 2*len(buf))
	}
}
