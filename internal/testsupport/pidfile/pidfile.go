// Package pidfile reads the pid a test's fake program records for a child it forks. The writer records it with a write
// to path+".tmp" and a rename to path (`echo $$ > "P.tmp" && mv "P.tmp" "P"`), so a file that exists holds the whole
// pid.
package pidfile

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Await returns the pid recorded at path, failing the test when none is recorded within 5 seconds.
func Await(t testing.TB, path string) int {
	t.Helper()
	pid, ok := AwaitWithin(t, path, 5*time.Second)
	if !ok {
		t.Fatalf("no pid was recorded in %s", path)
	}
	return pid
}

// AwaitWithin returns the pid recorded at path, or false when none is recorded within d. It fails the test when the
// file holds no pid.
func AwaitWithin(t testing.TB, path string, d time.Duration) (int, bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		raw, err := os.ReadFile(path)
		if err == nil {
			pid, cErr := strconv.Atoi(strings.TrimSpace(string(raw)))
			if cErr != nil {
				t.Fatalf("parse the pid in %s, %q: %v", path, raw, cErr)
			}
			return pid, true
		}
		if !time.Now().Before(deadline) {
			return 0, false
		}
		time.Sleep(10 * time.Millisecond)
	}
}
