package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cplieger/marotte/internal/kirosession"
)

// testSessionsDir is a temp Kiro home's sessions folder.
func testSessionsDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "sessions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// diskReaper is the reaper of a marotte that has the Kiro home of sessionsDir to itself.
func diskReaper(t *testing.T, sessionsDir, workDir string) *kirosession.Reaper {
	t.Helper()
	mkdirAll(t, sessionsDir)
	return kirosession.New(sessionsDir, workDir, true)
}
