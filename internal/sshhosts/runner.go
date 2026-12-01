package sshhosts

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"

	"github.com/cplieger/marotte/internal/procgroup"
	"github.com/cplieger/marotte/internal/procout"
	"github.com/cplieger/marotte/internal/systembin"
)

// ErrSSHUnavailable is an OpenSSH client binary missing from the image's system directories.
var ErrSSHUnavailable = errors.New("the OpenSSH client is not installed")

// Bin names one OpenSSH client binary.
type Bin string

// The binaries a Runner runs.
const (
	BinSSH     Bin = "ssh"
	BinKeygen  Bin = "ssh-keygen"
	BinKeyscan Bin = "ssh-keyscan"
)

// Output is one finished run. Each stream is capped at maxOutputBytes.
type Output struct {
	Stdout []byte
	Stderr []byte
	Exit   int
}

const maxOutputBytes = 64 << 10

// Runner runs one OpenSSH client binary with empty stdin. err is a start failure (ErrSSHUnavailable among them) or
// the context's error; a non-zero exit is Output.Exit with a nil error.
type Runner interface {
	Run(ctx context.Context, bin Bin, args []string) (Output, error)
}

// ExecRunner is the production Runner. It spawns the binary from the system directories in its own session, so a
// ProxyJump child dies with it.
type ExecRunner struct{}

var _ Runner = ExecRunner{}

// Run implements Runner.
func (ExecRunner) Run(ctx context.Context, bin Bin, args []string) (Output, error) {
	path, ok := systembin.Resolve(string(bin))
	if !ok {
		return Output{}, fmt.Errorf("%w: %s", ErrSSHUnavailable, bin)
	}
	cmd := exec.CommandContext(ctx, path, args...)
	procgroup.OwnSession(cmd, 2*time.Second)
	stdout, stderr := procout.NewBuffer(maxOutputBytes), procout.NewBuffer(maxOutputBytes)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err := cmd.Run()
	out := Output{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}
	var exit *exec.ExitError
	switch {
	case err == nil, errors.Is(err, exec.ErrWaitDelay):
		return out, nil
	case ctx.Err() != nil:
		return out, ctx.Err()
	case errors.As(err, &exit):
		// ExitCode is -1 for a signal death.
		out.Exit = exit.ExitCode()
		return out, nil
	}
	return out, fmt.Errorf("run %s: %w", bin, err)
}
