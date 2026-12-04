package composition

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"

	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/go/pathinside"
	"github.com/cplieger/marotte/internal/pathless"
)

// validateConfig performs fail-fast checks so a misconfiguration is a clear startup error naming
// the env var, never its value. kiro-cli is not checked: the manager installs it after this runs and
// reports through /healthz.
func validateConfig(ctx context.Context, cfg *Config) error {
	var errs []error
	if cfg.notifyErr != nil {
		errs = append(errs, cfg.notifyErr)
	}
	if cfg.listenErr != nil {
		errs = append(errs, cfg.listenErr)
	}

	// Both folders are written into the generated steering documents verbatim.
	for _, d := range []struct{ env, dir string }{{configDirVar, cfg.ConfigDir}, {workDirVar, cfg.WorkDir}} {
		if err := dirProblem(d.env, d.dir); err != nil {
			errs = append(errs, err)
		}
	}

	if err := checkDirWritable(ctx, cfg.ConfigDir, configDirVar); err != nil {
		errs = append(errs, err)
	}

	if info, err := os.Stat(cfg.WorkDir); err != nil {
		errs = append(errs, fmt.Errorf("KIRO_WORK_DIR: %w", pathless.Cause(err)))
	} else if !info.IsDir() {
		errs = append(errs, errors.New("KIRO_WORK_DIR: not a directory"))
	}
	if err := checkWorkDirOutsideConfig(cfg.WorkDir, cfg.ConfigDir); err != nil {
		errs = append(errs, err)
	}

	return errors.Join(errs...)
}

// checkWorkDirOutsideConfig refuses a workspace that is or contains the config directory, compared
// as written and as resolved: agents write anywhere in the workspace, and the config directory
// holds the settings that set their own permissions and the Kiro sign-in.
func checkWorkDirOutsideConfig(workDir, configDir string) error {
	for _, work := range spellings(workDir) {
		if slices.ContainsFunc(spellings(configDir), pathinside.Root(work).Contains) {
			return errors.New("KIRO_WORK_DIR is or contains KIRO_CONFIG_DIR, so agents could edit their own permission settings and the Kiro sign-in")
		}
	}
	return nil
}

// spellings is dir cleaned and, when it resolves elsewhere, resolved; an empty dir yields nothing.
func spellings(dir string) []string {
	if dir == "" {
		return nil
	}
	clean := filepath.Clean(dir)
	out := []string{clean}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != clean {
		out = append(out, resolved)
	}
	return out
}

// checkDirWritable verifies dir exists, is a directory and accepts a real write via
// filesafe.ProbeWritable, whose temp shape sweepStaleTemps reclaims. A directory that never
// accepted a write is fatal; a close or remove failure after a flushed write only warns, since the
// directory is usable.
// probeWritable is checkDirWritable's write probe; a var so a test can fail one deterministically, which a root
// test process cannot provoke with modes.
var probeWritable = filesafe.ProbeWritable

func checkDirWritable(ctx context.Context, dir, envVar string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("%s: %w", envVar, pathless.Cause(err))
	}
	if !info.IsDir() {
		return fmt.Errorf("%s: not a directory", envVar)
	}
	// Stat mode bits can lie (NFS, FUSE, volume permissions), so only a real write proves it.
	// WithMode matches the private writes this directory holds.
	res, err := probeWritable(ctx, dir, filesafe.WithMode(0o600))
	if err != nil {
		// Not a verdict on the directory: the probe was never attempted, so
		// writability is unproven and this stays fatal.
		return fmt.Errorf("%s: writability probe not attempted: %w", envVar, pathless.Cause(err))
	}
	if !res.Writable() {
		return fmt.Errorf("%s: not writable: %w", envVar, pathless.Cause(res.Err))
	}
	if !res.OK() {
		slog.Warn("directory accepts writes but refused probe cleanup",
			"env", envVar, "dir", res.Dir, "stage", res.Phase.String(),
			"probe", res.Name, "leaked", res.Leaked, "error", res.Err)
	}
	return nil
}
