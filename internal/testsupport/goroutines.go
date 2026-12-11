package testsupport

import (
	"runtime"
	"strings"
)

// Goroutines is every goroutine's stack, one string each. The dump is never cut short: runtime.Stack stops at its
// buffer's end, and a full package run can hold more goroutines than any fixed buffer.
func Goroutines() []string {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			return strings.Split(string(buf[:n]), "\n\n")
		}
		buf = make([]byte, 2*len(buf))
	}
}
