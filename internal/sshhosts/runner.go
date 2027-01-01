package sshhosts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/go/core/systembin"
	"github.com/cplieger/marotte/internal/kirorelease"
	"github.com/cplieger/marotte/internal/procgroup"
	"github.com/cplieger/marotte/internal/procout"
)

// errSSHUnavailable is an OpenSSH client binary missing from the image's system directories.
var errSSHUnavailable = errors.New("the OpenSSH client is not installed")

// clientBin names one OpenSSH client binary.
type clientBin string

// The binaries a Runner runs.
const (
	binSSH     clientBin = "ssh"
	binKeygen  clientBin = "ssh-keygen"
	binKeyscan clientBin = "ssh-keyscan"
)

// Cmd is one run of an OpenSSH client binary.
type Cmd struct {
	Bin  clientBin
	Args []string
	// Dir is the operation directory the child starts in, reached through its descriptor so a moved ~/.ssh name
	// cannot redirect it. Nil leaves the child in the server's working directory.
	Dir *os.File
	// Stdin is the child's standard input; nil is /dev/null.
	Stdin []byte
	// OutputCap bounds each of stdout and stderr; 0 is maxOutputBytes.
	OutputCap int
}

// Output is one finished run. Truncated reports that either stream reached its cap.
type Output struct {
	Stdout    []byte
	Stderr    []byte
	Exit      int
	Truncated bool
}

const maxOutputBytes = 64 << 10

// Runner runs one OpenSSH client binary. err is a start failure (errSSHUnavailable among them) or the context's
// error; a non-zero exit is Output.Exit with a nil error.
type Runner interface {
	Run(ctx context.Context, cmd *Cmd) (Output, error)
}

// execRunner is the production Runner. It spawns the binary from the system directories in its own session, so a
// ProxyJump child dies with it.
type execRunner struct {
	envAllow kirorelease.EnvAllow
}

// NewRunner is the Runner that runs OpenSSH. envAllow names the credential-shaped variables its children still get
// (settings.KeyBridgeEnv).
func NewRunner(envAllow kirorelease.EnvAllow) Runner { return execRunner{envAllow: envAllow} }

var _ Runner = execRunner{}

// Run implements Runner.
func (r execRunner) Run(ctx context.Context, c *Cmd) (Output, error) {
	cmd, err := systembin.Command(ctx, string(c.Bin), c.Args...)
	if err != nil {
		return Output{}, fmt.Errorf("%w: %s", errSSHUnavailable, c.Bin)
	}
	procgroup.OwnSession(cmd, 2*time.Second)
	env, _ := kirorelease.ScreenEnv(os.Environ(), r.envAllow)
	cmd.Env = childEnv(env)
	if c.Dir != nil {
		// Go's fork changes directory in the child before exec, while the descriptor is still open there, so the
		// kernel resolves the magic link to the opened object whatever its name is now.
		cmd.Dir = "/proc/self/fd/" + strconv.Itoa(int(c.Dir.Fd()))
	}
	if c.Stdin != nil {
		cmd.Stdin = bytes.NewReader(c.Stdin)
	}
	limit := c.OutputCap
	if limit <= 0 {
		limit = maxOutputBytes
	}
	stdout, stderr := procout.NewBuffer(limit), procout.NewBuffer(limit)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err = procgroup.WaitErr(cmd.Run())
	runtime.KeepAlive(c.Dir)
	out := Output{Stdout: stdout.Bytes(), Stderr: stderr.Bytes(), Truncated: stdout.Truncated() || stderr.Truncated()}
	var exit *exec.ExitError
	switch {
	case err == nil:
		return out, nil
	case ctx.Err() != nil:
		return out, ctx.Err()
	case errors.As(err, &exit):
		// ExitCode is -1 for a signal death.
		out.Exit = exit.ExitCode()
		return out, nil
	}
	return out, fmt.Errorf("run %s: %w", c.Bin, err)
}

// childEnv is env with C-locale messages and no agent socket: marotte's children parse ssh's English diagnostics
// and never use an agent. The identity mapping (HOME, NSS_WRAPPER_*, LD_PRELOAD) passes through.
func childEnv(env []string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if name == "SSH_AUTH_SOCK" || name == "LC_ALL" {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "LC_ALL=C")
}
