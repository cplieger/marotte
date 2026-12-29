package kirorelease

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/cplieger/marotte/internal/procgroup"
	"github.com/cplieger/marotte/internal/procout"
)

const (
	// stderrCap bounds stderr capture in RunStdoutCapped (counted in the log, never returned).
	stderrCap = 32 * 1024

	// outputCap bounds Run's combined capture: a settings write answers a line or two.
	outputCap = 32 * 1024

	// waitDelay bounds Wait after a deadline kill. Short: the calls carry 2 to 20 s deadlines
	// and the settings writes hold a mutex across theirs.
	waitDelay = 2 * time.Second
)

// Runner runs one-shot kiro-cli commands in their own process session. Path is a function because the
// install manager selects, and can switch, the active version after construction. kiro-cli inherits the
// environment through ScreenEnv, with Allow its allowlist; Env returns assignments that override it, and a
// nil Env adds none. Dir returns the directory kiro-cli runs in: `settings list` merges
// <cwd>/.kiro/settings/cli.json, so a list run elsewhere misses the workspace's values. A nil Dir or a
// relative path keeps marotte's own directory.
type Runner struct {
	Path  func() string
	Env   func() []string
	Dir   func() string
	Allow map[string]struct{}
}

func (r *Runner) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, r.Path(), args...) //nolint:gosec // G204: binary path from the install manager, never user input
	procgroup.OwnSession(cmd, waitDelay)
	if r.Dir != nil {
		if d := r.Dir(); filepath.IsAbs(d) {
			cmd.Dir = d
		}
	}
	env, _ := ScreenEnv(os.Environ(), r.Allow)
	if r.Env != nil {
		// The overlay lands after the inherited environment: os/exec keeps the last value for a repeated key.
		env = append(env, r.Env()...)
	}
	SetCommandEnv(cmd, env)
	return cmd
}

// Run executes kiro-cli and returns its combined stdout and stderr, the first outputCap bytes of it. A failed run's
// error is a *runError carrying how many bytes kiro-cli wrote (OutputBytes).
func (r *Runner) Run(ctx context.Context, args ...string) ([]byte, error) {
	out := procout.NewBuffer(outputCap)
	cmd := r.command(ctx, args...)
	cmd.Stdout, cmd.Stderr = out, out
	if err := procgroup.WaitErr(cmd.Run()); err != nil {
		return out.Bytes(), &runError{Err: err, OutputBytes: out.Written()}
	}
	return out.Bytes(), nil
}

// runError is a failed Run: the process's own error and every byte kiro-cli wrote, counted before the capture cap.
type runError struct {
	Err         error
	OutputBytes int
}

func (e *runError) Error() string { return e.Err.Error() }

func (e *runError) Unwrap() error { return e.Err }

// OutputBytes is how many bytes a failed run wrote: a *runError's count, else the length of the out it returned.
func OutputBytes(err error, out []byte) int {
	if re, ok := errors.AsType[*runError](err); ok {
		return re.OutputBytes
	}
	return len(out)
}

// commandLabel names a run's verb for a log line, a fixed label when it was given none.
func commandLabel(args []string) string {
	if len(args) == 0 {
		return "(no verb)"
	}
	return args[0]
}

// RunStdoutCapped executes kiro-cli capturing stdout only, stopping at limit bytes and reporting whether it
// truncated. stderr is captured separately and bounded; the Debug log gets its byte count, never its text.
func (r *Runner) RunStdoutCapped(ctx context.Context, limit int, args ...string) (out []byte, truncated bool, err error) {
	stdout := procout.NewBuffer(limit)
	stderr := procout.NewBuffer(stderrCap)
	cmd := r.command(ctx, args...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err = procgroup.WaitErr(cmd.Run())
	if stderr.Written() > 0 {
		slog.Debug("cli stderr captured", "command", commandLabel(args), "bytes", stderr.Written())
	}
	return stdout.Bytes(), stdout.Truncated(), err
}

// ExitDetail names how a failed run ended from the process state alone (an exit status, a signal, a deadline or a
// failed start), so a log line can carry it where kiro-cli's own text, which can echo a credential, must not go.
func ExitDetail(err error) string {
	var exit *exec.ExitError
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline exceeded"
	case errors.As(err, &exit):
		return exit.String()
	}
	return "start failed"
}
