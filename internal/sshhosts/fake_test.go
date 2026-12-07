package sshhosts

import (
	"context"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeRunner runs the real ssh-keygen confined to the test's directories and a scripted answer for every other
// binary. A call to an unscripted ssh or ssh-keyscan fails the test, so no test reaches a real host.
type fakeRunner struct {
	t      *testing.T
	script map[clientBin]func(args []string) (Output, error)
	// allowed are the directories a real ssh-keygen call may name in a path argument.
	allowed []string
	mu      sync.Mutex
	calls   []fakeCall
	// evals are the ssh -G runs over this process's memfd copies, kept apart from calls: they read only the
	// copies, connect nowhere and always run the real ssh, whatever the test scripted.
	evals [][]string
}

type fakeCall struct {
	bin  clientBin
	args []string
}

func newFakeRunner(t *testing.T, allowed ...string) *fakeRunner {
	t.Helper()
	for _, dir := range allowed {
		assertUnderTemp(t, dir)
	}
	return &fakeRunner{t: t, script: map[clientBin]func([]string) (Output, error){}, allowed: allowed}
}

func (f *fakeRunner) Run(ctx context.Context, cmd *Cmd) (Output, error) {
	bin, args := cmd.Bin, cmd.Args
	if bin == binSSH && len(args) > 2 && args[0] == "-F" && isOwnMemfd(args[1]) && args[2] == "-G" {
		f.mu.Lock()
		f.evals = append(f.evals, append([]string(nil), args...))
		f.mu.Unlock()
		return execRunner{}.Run(ctx, cmd)
	}
	f.mu.Lock()
	f.calls = append(f.calls, fakeCall{bin: bin, args: append([]string(nil), args...)})
	fn := f.script[bin]
	f.mu.Unlock()
	if fn != nil {
		return fn(args)
	}
	if bin != binKeygen {
		f.t.Errorf("unscripted %s call: %q", bin, args)
		return Output{Exit: 255}, nil
	}
	cwd := ""
	if cmd.Dir != nil {
		cwd, _ = os.Readlink("/proc/self/fd/" + strconv.Itoa(int(cmd.Dir.Fd())))
		if !f.inAllowed(cwd + "/") {
			f.t.Errorf("ssh-keygen working directory %s is outside the test directories", cwd)
			return Output{Exit: 255}, nil
		}
	}
	for _, a := range args {
		if rest, ok := strings.CutPrefix(a, "/proc/self/cwd/"); ok && cwd != "" {
			a = cwd + "/" + rest
		}
		if strings.HasPrefix(a, "/") && !f.inAllowed(a) && !isOwnMemfd(a) {
			f.t.Errorf("ssh-keygen path %s is outside the test directories", a)
			return Output{Exit: 255}, nil
		}
	}
	return execRunner{}.Run(ctx, cmd)
}

func (f *fakeRunner) inAllowed(path string) bool {
	for _, dir := range f.allowed {
		if strings.HasPrefix(path, dir+"/") {
			return true
		}
	}
	return false
}

// evalCalls are the snapshot evaluations run so far.
func (f *fakeRunner) evalCalls() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]string(nil), f.evals...)
}

// callsOf are the calls of bin other than snapshot evaluations.
func (f *fakeRunner) callsOf(bin clientBin) [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out [][]string
	for _, c := range f.calls {
		if c.bin == bin {
			out = append(out, c.args)
		}
	}
	return out
}

// isOwnMemfd reports whether path names a memfd of this test process, which has no name on any filesystem.
func isOwnMemfd(path string) bool {
	rest, ok := strings.CutPrefix(path, "/proc/"+strconv.Itoa(os.Getpid())+"/fd/")
	if !ok {
		return false
	}
	target, err := os.Readlink("/proc/self/fd/" + rest)
	return err == nil && strings.HasPrefix(target, "/memfd:")
}
