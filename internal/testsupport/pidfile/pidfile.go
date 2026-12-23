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

	"github.com/cplieger/marotte/internal/testsupport"
)

// Await returns the pid recorded at path, failing the test when none is recorded before the wait limit.
func Await(t testing.TB, path string) int {
	t.Helper()
	var raw []byte
	if !testsupport.Await(func() bool {
		var err error
		raw, err = os.ReadFile(path)
		return err == nil
	}) {
		t.Fatalf("no pid was recorded in %s", path)
	}
	return parse(t, path, raw)
}

// AwaitWithin returns the pid recorded at path, or false when none is recorded within d. It fails the test when the
// file holds no pid.
func AwaitWithin(t testing.TB, path string, d time.Duration) (int, bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		raw, err := os.ReadFile(path)
		if err == nil {
			return parse(t, path, raw), true
		}
		if !time.Now().Before(deadline) {
			return 0, false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// parse returns the pid in raw, read from path, failing the test when it holds none.
func parse(t testing.TB, path string, raw []byte) int {
	t.Helper()
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("parse the pid in %s, %q: %v", path, raw, err)
	}
	return pid
}
