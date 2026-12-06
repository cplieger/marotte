package agent

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/kirosession"
)

// testSessionsDir is a temp KIRO_HOME's sessions folder, the only sessions folder a reaper attaches over.
func testSessionsDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "sessions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// attachedReaper is a reaper over sessionsDir with a storage authority and a removal journal attached, as
// composition attaches them; its config folder sits beside the home, and holds is AttachOptions.Holds. The temp
// folders must be on a local filesystem, or the authority refuses every removal.
func attachedReaper(t *testing.T, sessionsDir, workDir string, holds func() ([]string, error)) *kirosession.Reaper {
	t.Helper()
	if err := os.MkdirAll(sessionsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	home := filepath.Dir(sessionsDir)
	cfg := reaperConfig(sessionsDir)
	if err := os.MkdirAll(cfg, 0o700); err != nil {
		t.Fatal(err)
	}
	a, err := kirosession.OpenAuthority(kirosession.AuthorityConfig{ConfigDir: cfg, KiroHome: home, Claimed: true})
	if err != nil {
		t.Fatalf("Setup: OpenAuthority: %v", err)
	}
	t.Cleanup(a.Close)
	r := kirosession.New(sessionsDir, workDir)
	// A first ledger on a boot under a day old holds every backlog run pending; the rig stands on a two-day-old boot.
	start := time.Now()
	boot := func() time.Duration { return 48*time.Hour + time.Since(start) }
	if err := r.Attach(a, kirosession.AttachOptions{Refs: r.RunNamesParent, Holds: holds, Boottime: boot}); err != nil {
		t.Fatalf("Setup: Attach: %v", err)
	}
	t.Cleanup(r.Detach)
	return r
}

// reaperConfig is attachedReaper's config root, where a run log the reaper frees must live.
func reaperConfig(sessionsDir string) string { return filepath.Dir(sessionsDir) + "-config" }

// rOf is wall instant t on an attached reaper's recorded clock: its first ledger, on a host booted more than a day
// ago, starts R at the wall, so the two agree to within the test's runtime.
func rOf(t time.Time) kirosession.R { return kirosession.R(t.UnixNano()) }
