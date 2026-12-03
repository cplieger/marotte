package kirorelease

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/procgroup"
	"github.com/cplieger/marotte/internal/procout"
)

const (
	// stderrCap bounds stderr capture in RunStdoutCapped (logged, never returned).
	stderrCap = 32 * 1024

	// outputCap bounds Run's combined capture: a settings write answers a line or two.
	outputCap = 32 * 1024

	// waitDelay bounds Wait after a deadline kill. Short: the calls carry 2 to 20 s deadlines
	// and the settings writes hold a mutex across theirs.
	waitDelay = 2 * time.Second
)

// Runner runs one-shot kiro-cli commands in their own process session. Path is a function because the
// install manager selects, and can switch, the active version after construction; Env returns assignments
// that override the inherited environment, and a nil Env adds none. Dir returns the directory kiro-cli
// runs in: `settings list` merges <cwd>/.kiro/settings/cli.json, so a list run elsewhere misses the
// workspace's values. A nil Dir or a relative path keeps marotte's own directory.
type Runner struct {
	Path func() string
	Env  func() []string
	Dir  func() string
}

func (r *Runner) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, r.Path(), args...) //nolint:gosec // G204: binary path from the install manager, never user input
	procgroup.OwnSession(cmd, waitDelay)
	if r.Dir != nil {
		if d := r.Dir(); filepath.IsAbs(d) {
			cmd.Dir = d
		}
	}
	env := os.Environ()
	if r.Env != nil {
		// The overlay lands after the inherited environment: os/exec keeps the last value for a repeated key.
		env = append(env, r.Env()...)
	}
	SetCommandEnv(cmd, env)
	return cmd
}

// Run executes kiro-cli and returns its combined stdout and stderr, the last outputCap bytes of it.
func (r *Runner) Run(ctx context.Context, args ...string) ([]byte, error) {
	out := procout.NewBuffer(outputCap)
	cmd := r.command(ctx, args...)
	cmd.Stdout, cmd.Stderr = out, out
	err := cmd.Run()
	return out.Bytes(), err
}

// RunStdoutCapped executes kiro-cli capturing stdout only, stopping at limit bytes and reporting whether it
// truncated. stderr is captured separately, bounded and logged at Debug, never returned.
func (r *Runner) RunStdoutCapped(ctx context.Context, limit int, args ...string) (out []byte, truncated bool, err error) {
	stdout := procout.NewBuffer(limit)
	stderr := procout.NewBuffer(stderrCap)
	cmd := r.command(ctx, args...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err = cmd.Run()
	if stderr.Len() > 0 {
		slog.Debug("cli stderr captured", "args", args, "stderr", logsafe.Field(stderr.String()))
	}
	return stdout.Bytes(), stdout.Truncated(), err
}
