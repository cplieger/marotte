package composition

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
)

func staleTemp(t *testing.T, dir, name string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(dir, name)
	if err := os.WriteFile(full, []byte("orphan"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(full, old, old); err != nil {
		t.Fatal(err)
	}
	return full
}

// TestSweepStaleTemps_reaches_every_config_subdir pins why configDir is swept
// recursively: a hand-kept list of dirs leaves the orphans of any unlisted location
// that writes atomically there forever.
func TestSweepStaleTemps_reaches_every_config_subdir(t *testing.T) {
	t.Parallel()
	configDir, workDir := t.TempDir(), t.TempDir()

	orphans := []string{
		staleTemp(t, configDir, ".atomicfile-1111111111.tmp"),
		staleTemp(t, filepath.Join(configDir, "chats"), ".atomicfile-2222222222.tmp"),
		staleTemp(t, filepath.Join(configDir, "chats", "archive"), ".atomicfile-3333333333.tmp"),
		staleTemp(t, filepath.Join(configDir, "checkpoints", "blobs"), ".atomicfile-4444444444.tmp"),
		staleTemp(t, workDir, ".atomicfile-5555555555.tmp"),
	}

	keep := filepath.Join(configDir, "chats", "c-abc.json")
	if err := os.WriteFile(keep, []byte(`{"id":"c-abc"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-72 * time.Hour)
	if err := os.Chtimes(keep, old, old); err != nil {
		t.Fatal(err)
	}

	sweepStaleTemps(t.Context(), configDir, workDir)

	for _, orphan := range orphans {
		if _, err := os.Stat(orphan); err == nil {
			t.Errorf("orphan survived the sweep: %s", orphan)
		}
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("a caller-owned chat file was removed: %v", err)
	}
}

// TestSweepStaleTemps_workDir_is_swept_flat pins the other half of the option's
// argument: workDir is the user's working tree, so descending it on every boot
// would walk an arbitrarily large checkout to find temps that only ever land at
// its top level. An orphan in a workDir SUBDIRECTORY is therefore left alone,
// and the two sweeps must not be "aligned".
func TestSweepStaleTemps_workDir_is_swept_flat(t *testing.T) {
	t.Parallel()
	configDir, workDir := t.TempDir(), t.TempDir()

	top := staleTemp(t, workDir, ".atomicfile-7777777777.tmp")
	nested := staleTemp(t, filepath.Join(workDir, "vendor", "deep"), ".atomicfile-8888888888.tmp")

	sweepStaleTemps(t.Context(), configDir, workDir)

	if _, err := os.Stat(top); err == nil {
		t.Errorf("an orphan at the top of workDir survived the sweep: %s", top)
	}
	if _, err := os.Stat(nested); err != nil {
		t.Errorf("the sweep descended into the user's working tree: %v", err)
	}
}

// TestSweepStaleTemps_spares_a_fresh_temp pins that a temp from a write still in
// flight is not reaped out from under it.
func TestSweepStaleTemps_spares_a_fresh_temp(t *testing.T) {
	t.Parallel()
	configDir, workDir := t.TempDir(), t.TempDir()
	fresh := filepath.Join(configDir, "chats", ".atomicfile-6666666666.tmp")
	if err := os.MkdirAll(filepath.Dir(fresh), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fresh, []byte("in flight"), 0o600); err != nil {
		t.Fatal(err)
	}

	sweepStaleTemps(t.Context(), configDir, workDir)

	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("a temp younger than the cutoff was removed: %v", err)
	}
}

// TestSweepStaleTemps_missing_dirs_are_not_fatal pins that a first run before either
// directory exists is a no-op rather than a panic, which would end the process.
func TestSweepStaleTemps_missing_dirs_are_not_fatal(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	sweepStaleTemps(t.Context(), filepath.Join(base, "nope"), filepath.Join(base, "also-nope"))
}

// TestSweepStaleTemps_reclaims_a_leaked_writability_probe asserts that a probe leaked by checkDirWritable's
// teardown is reclaimed by this sweep.
func TestSweepStaleTemps_reclaims_a_leaked_writability_probe(t *testing.T) {
	t.Parallel()
	configDir, workDir := t.TempDir(), t.TempDir()
	leaked := staleTemp(t, configDir, filesafe.TempName())
	strayShape := staleTemp(t, configDir, ".marotte-probe-4242")

	sweepStaleTemps(t.Context(), configDir, workDir)

	if _, err := os.Stat(leaked); err == nil {
		t.Errorf("a leaked writability probe survived the sweep: %s", leaked)
	}
	if _, err := os.Stat(strayShape); err != nil {
		t.Errorf("the sweep removed a non-atomicfile name it must never touch: %v", err)
	}
}

// TestBuild_DoesNotWaitForTheStaleTempCleanup asserts that a cleanup which takes long on a large config folder does
// not delay the build.
func TestBuild_DoesNotWaitForTheStaleTempCleanup(t *testing.T) {
	capture.SwapDefault(t, slog.Default())
	root := t.TempDir()
	testhome.SetVar(t, "HOME", filepath.Join(root, "home"))
	testhome.SetVar(t, "KIRO_HOME", filepath.Join(root, "home", ".kiro"))

	const held = 20 * time.Second
	var waitedOut atomic.Int64
	swapCleanup(t, func(ctx context.Context) {
		select {
		case <-ctx.Done():
		case <-time.After(held):
			waitedOut.Add(1)
		}
	})

	cfg := &Config{
		ConfigDir:       mkdir(t, root, "config"),
		WorkDir:         mkdir(t, root, "work"),
		Tools:           toolsRoot{dir: filepath.Join(root, "tools")},
		ToolCatalogPath: filepath.Join(root, "absent-catalog.json"),
		ToolCatalogURL:  "http://127.0.0.1:1/",
	}
	cfg.BrowseRoots = []filebrowse.Root{{Dir: cfg.WorkDir, Label: "KIRO_WORK_DIR"}}
	app, err := Build(t.Context(), cfg, fstest.MapFS{"static/index.html": {Data: []byte("x")}})
	if err != nil {
		t.Fatalf("Build = %v", err)
	}
	defer app.Shutdown()
	if n := waitedOut.Load(); n != 0 {
		t.Errorf("Build waited for %d whole cleanups, want none", n)
	}
}

// TestApp_ShutdownStopsTheStaleTempCleanup asserts that Shutdown cancels the cleanup and waits for its end.
func TestApp_ShutdownStopsTheStaleTempCleanup(t *testing.T) {
	entered := make(chan struct{})
	var ended atomic.Bool
	app := &App{stopTempSweep: runBackground(context.Background(), "stale temp cleanup", func(ctx context.Context) {
		close(entered)
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond) // the cleanup's last step
		ended.Store(true)
	})}
	<-entered
	app.Shutdown()
	if !ended.Load() {
		t.Error("Shutdown returned while the cleanup was still running")
	}
}

// swapCleanup replaces the cleanup's walk by hold for the test.
func swapCleanup(t *testing.T, hold func(context.Context)) {
	t.Helper()
	prev := cleanupStaleTemps
	t.Cleanup(func() { cleanupStaleTemps = prev })
	cleanupStaleTemps = func(ctx context.Context, _ string, _ time.Duration, _ ...filesafe.SweepOption) (filesafe.SweepResult, error) {
		hold(ctx)
		return filesafe.SweepResult{}, ctx.Err()
	}
}
