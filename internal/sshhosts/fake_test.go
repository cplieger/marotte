package sshhosts

import (
	"context"
	"strings"
	"sync"
	"testing"
)

// fakeRunner runs the real ssh-keygen confined to the test's directories and a scripted answer for every other
// binary. A call to an unscripted ssh or ssh-keyscan fails the test, so no test reaches a real host.
type fakeRunner struct {
	t      *testing.T
	script map[Bin]func(args []string) (Output, error)
	// allowed are the directories a real ssh-keygen call may name in a path argument.
	allowed []string
	mu      sync.Mutex
	calls   []fakeCall
}

type fakeCall struct {
	bin  Bin
	args []string
}

func newFakeRunner(t *testing.T, allowed ...string) *fakeRunner {
	t.Helper()
	for _, dir := range allowed {
		assertUnderTemp(t, dir)
	}
	return &fakeRunner{t: t, script: map[Bin]func([]string) (Output, error){}, allowed: allowed}
}

func (f *fakeRunner) Run(ctx context.Context, bin Bin, args []string) (Output, error) {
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
	for _, a := range args {
		if strings.HasPrefix(a, "/") && !f.inAllowed(a) {
			f.t.Errorf("ssh-keygen path %s is outside the test directories", a)
			return Output{Exit: 255}, nil
		}
	}
	return execRunner{}.Run(ctx, bin, args)
}

func (f *fakeRunner) inAllowed(path string) bool {
	for _, dir := range f.allowed {
		if strings.HasPrefix(path, dir+"/") {
			return true
		}
	}
	return false
}

func (f *fakeRunner) callsOf(bin Bin) [][]string {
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
