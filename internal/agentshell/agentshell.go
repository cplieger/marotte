// Package agentshell is the shell the agent's commands run in. The marotte binary, started through the image's link
// at Path, lowers its own CPU priority to Nice, raises its out-of-memory score to OOMScoreAdj and lowers its data size
// limit to the one DataLimitVar names, then runs bash (Exec), so everything the command forks inherits all three. The
// engine and marotte keep their own values, and under CPU or memory pressure the agent's commands give way first.
// kiro-cli's agent server takes the shell for every command it hosts from SHELL; marotte's own terminal handler runs
// its commands through the link directly.
package agentshell

import (
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cplieger/go/core/systembin"
	"github.com/cplieger/marotte/internal/kirorelease"
	"golang.org/x/sys/unix"
)

const (
	// Name is the link's base name. kiro-cli reads the shell's dialect from SHELL's base name, so it stays bash.
	Name = "bash"
	// Path is the image's link to the marotte binary, on the read-only image path so an agent cannot swap it.
	Path = "/opt/marotte/agent-shell/" + Name
	// Nice is a floor, never an increment: a nested $SHELL re-enters the launcher, and an increment would climb to 19.
	Nice = 10
	// OOMScoreAdj is the kernel's maximum: the OOM killer picks an agent command before any unbiased process.
	OOMScoreAdj = 1000
	// EnvVar names the shell to programs the command runs, and to kiro-cli's agent server for every command it hosts.
	EnvVar = "SHELL"
	// DataLimitVar carries the data size limit in bytes (RLIMIT_DATA) for one command. The shell removes it before bash
	// starts, so a nested $SHELL leaves the limit as the command set it.
	DataLimitVar = "MAROTTE_AGENT_DATA_LIMIT"
)

const oomScoreAdjPath = "/proc/self/oom_score_adj"

// Invoked reports whether a process started with argv0 is the agent shell: Name, or a login shell's "-" + Name, the
// form tmux starts $SHELL in.
func Invoked(argv0 string) bool {
	return strings.TrimPrefix(filepath.Base(argv0), "-") == Name
}

// Resolve returns link when it is a symlink to the running executable, else "": a missing link or one to another
// binary would run commands that are never lowered.
func Resolve(link string, executable func() (string, error)) string {
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&fs.ModeSymlink == 0 {
		return ""
	}
	target, err := filepath.EvalSymlinks(link)
	if err != nil {
		return ""
	}
	exe, err := executable()
	if err != nil {
		return ""
	}
	if self, err := filepath.EvalSymlinks(exe); err != nil || self != target {
		return ""
	}
	return link
}

// Shell is bash through systembin.Path, never PATH, which an agent can write, else the absolute /bin/sh.
var Shell = sync.OnceValue(func() string {
	if p, err := systembin.Path("bash"); err == nil {
		return p
	}
	return "/bin/sh"
})

// Exec lowers the process and runs Shell with args[1:] and the environment less DataLimitVar and the API key that signs
// Kiro in. Without a data limit to
// lower it replaces itself with the shell, so the pid, session and process group stay the ones the caller started
// and signals. With one it waits for the shell as its child in the same process group, forwards the signals it
// receives, reports a process that ran near the limit on stderr (limitNotice) and exits as the shell did. It returns
// only on failure.
func Exec(args []string) error {
	// Linux nice is per thread, and execve and fork keep only the calling thread.
	runtime.LockOSThread()
	lower(Nice, OOMScoreAdj)
	limit, env := takeDataLimit(os.Environ())
	env = slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, kirorelease.KiroAPIKeyVar+"=") })
	sh := Shell()
	argv := shellArgv(sh, args)
	if limit == 0 || !lowerDataLimit(limit) {
		return syscall.Exec(sh, argv, env) // #nosec G702 -- bash runs the caller's own command
	}
	return superviseShell(sh, argv, env, limit)
}

// DataLimitEnv is the DataLimitVar entry that limits each process of a command to mib MiB of data; 0 is none.
func DataLimitEnv(mib int) []string {
	if mib <= 0 {
		return nil
	}
	return []string{DataLimitVar + "=" + strconv.FormatUint(uint64(mib)<<20, 10)}
}

// takeDataLimit returns DataLimitVar's value, 0 when it is absent or not a positive number, and env without it.
func takeDataLimit(env []string) (limit uint64, rest []string) {
	rest = env[:0:0]
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, DataLimitVar+"="); ok {
			limit, _ = strconv.ParseUint(v, 10, 64)
			continue
		}
		rest = append(rest, kv)
	}
	return limit, rest
}

// lowerDataLimit lowers the soft RLIMIT_DATA to limit when it is above, and reports whether it did. The hard limit
// stays as inherited, so a command that needs more can raise its own (ulimit -S -d, or a script setting both limits).
func lowerDataLimit(limit uint64) bool {
	var rl syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_DATA, &rl); err != nil || rl.Cur <= limit {
		return false
	}
	rl.Cur = limit
	return syscall.Setrlimit(syscall.RLIMIT_DATA, &rl) == nil
}

// forwarded are the signals a caller may send the shell's pid alone. The shell shares this process group, so a
// group signal reaches it twice, directly and forwarded, and a trap on it runs twice.
var forwarded = []os.Signal{syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT}

// superviseShell runs the shell as a child and exits as it did. It returns only when the shell cannot start.
func superviseShell(sh string, argv, env []string, limit uint64) error {
	sigs := make(chan os.Signal, len(forwarded))
	for _, s := range forwarded {
		// A handler would replace an ignored disposition, which the shell inherits only while it stays ignored.
		if !signal.Ignored(s) {
			signal.Notify(sigs, s)
		}
	}
	// Files beyond these three keep their inherited state: ForkExec closes none, so non-close-on-exec ones stay open.
	// Pdeathsig follows this thread, which Exec keeps locked until the process exits.
	pid, err := syscall.ForkExec(sh, argv, &syscall.ProcAttr{ // #nosec G702 -- bash runs the caller's own command
		Env: env, Files: []uintptr{0, 1, 2}, Sys: &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL},
	})
	if err != nil {
		return err
	}
	go func() {
		for s := range sigs {
			if sig, ok := s.(syscall.Signal); ok {
				_ = syscall.Kill(pid, sig)
			}
		}
	}()
	stop := make(chan struct{})
	peak := watchData(pid, limit, stop)
	var ws syscall.WaitStatus
	for {
		if _, err = syscall.Wait4(pid, &ws, 0, nil); err != syscall.EINTR {
			break
		}
	}
	close(stop)
	if err != nil {
		return fmt.Errorf("wait for the shell: %w", err)
	}
	if notice := limitNotice(<-peak, limit); notice != "" {
		// A closed stderr must not turn the shell's status into a SIGPIPE death.
		signal.Ignore(syscall.SIGPIPE)
		_, _ = os.Stderr.WriteString(notice)
	}
	exitAs(ws)
	return nil
}

// sampleEvery is how often watchData reads the processes of the command past half the limit, and scanEvery how often
// it walks the whole tree for them, which costs a read per thread. A process stops within milliseconds of reaching
// the limit, so one that climbs the last eighth faster than sampleEvery, or from below half within scanEvery, can go
// unnoticed. Measured at 1 GiB, 10 runs each: all noticed for Python, Node.js and a Go program writing its pages or
// reserving an untouched 16 MiB block every 10 ms; none for a Go program reserving untouched blocks with no pause,
// which reaches the limit within one sample.
const (
	sampleEvery = 5 * time.Millisecond
	scanEvery   = 50 * time.Millisecond
)

// watchData reads the data size of the shell pid and its descendants until stop closes, then sends the largest it saw
// in a process whose soft data limit was limit. A process that raised its own limit never stops at this one, so its
// size says nothing about it. While no process is past half the limit it only walks the tree every scanEvery.
func watchData(pid int, limit uint64, stop <-chan struct{}) <-chan uint64 {
	peak := make(chan uint64, 1)
	go func() {
		var top uint64
		for {
			hot := treeAbove(pid, limit/2)
			wait := scanEvery
			if len(hot) > 0 {
				wait = sampleEvery
			}
			for range scanEvery / wait {
				top = largestUnder(hot, limit, top)
				select {
				case <-stop:
					peak <- top
					return
				case <-time.After(wait):
				}
			}
		}
	}()
	return peak
}

// largestUnder returns the largest data size above top among procs whose soft data limit is limit, else top.
func largestUnder(procs []int, limit, top uint64) uint64 {
	for _, p := range procs {
		if d := dataSize(p); d > top && softDataLimit(p) == limit {
			top = d
		}
	}
	return top
}

// treeAbove lists pid and its descendants whose data size is at least floor. A descendant whose parent exited before
// the walk reached it is no longer under pid.
func treeAbove(pid int, floor uint64) []int {
	var above []int
	for todo := []int{pid}; len(todo) > 0; {
		p := todo[len(todo)-1]
		todo = append(todo[:len(todo)-1], children(p)...)
		if dataSize(p) >= floor {
			above = append(above, p)
		}
	}
	return above
}

// dataSize is the data size of process p in bytes, the 6th field of statm, which is the data segment RLIMIT_DATA
// limits plus the main thread's stack; 0 when p is gone.
func dataSize(p int) uint64 {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(p) + "/statm") // #nosec G703 -- a pid under /proc
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(b))
	if len(fields) < 6 {
		return 0
	}
	pages, _ := strconv.ParseUint(fields[5], 10, 64)
	return pages * uint64(os.Getpagesize()) // #nosec G115 -- a page size is positive
}

// children lists the children of every thread of process p; a thread's children file names only those it forked.
func children(p int) []int {
	dir := "/proc/" + strconv.Itoa(p) + "/task/"
	tasks, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var kids []int
	for _, t := range tasks {
		b, err := os.ReadFile(dir + t.Name() + "/children") // #nosec G703 -- a pid and a thread id under /proc
		if err != nil {
			continue
		}
		for f := range strings.FieldsSeq(string(b)) {
			if k, err := strconv.Atoi(f); err == nil {
				kids = append(kids, k)
			}
		}
	}
	return kids
}

func softDataLimit(p int) uint64 {
	var rl unix.Rlimit
	if unix.Prlimit(p, unix.RLIMIT_DATA, nil, &rl) != nil {
		return 0
	}
	return rl.Cur
}

// limitNotice is the line the agent reads when the largest process of the command under the limit (peak, its data
// size, which watchData sampled) came within an eighth of limit, else "". A process stops at the limit with its data
// size at it, whatever its resident set: measured at 1 GiB, Python, Go and Node.js all stopped at 0.99 to 1.00 of
// it, while Node.js's resident set was 0.49. Everyday tools stay far below: a whole-module golangci-lint run of 4.3
// GiB under the 8 GiB limit of a 16 GB machine.
func limitNotice(peak, limit uint64) string {
	if peak < limit-limit/8 {
		return ""
	}
	return fmt.Sprintf("marotte: a process in this command used %s of memory, near the %s limit for each process of "+
		"an agent command, so it may have stopped with an out-of-memory error. Raise the limit for one command with "+
		"`ulimit -S -d <KiB>` in it, or in Settings > General > Agent command memory limit.\n", gib(peak), gib(limit))
}

func gib(n uint64) string {
	return strconv.FormatFloat(float64(n)/(1<<30), 'f', 1, 64) + " GiB"
}

// exitAs ends the process with the shell's status: its exit code, the same death for a signal that ends a Go program
// silently, and otherwise 128 plus the signal, the code bash itself reports for a command a signal killed.
func exitAs(ws syscall.WaitStatus) {
	if !ws.Signaled() {
		os.Exit(ws.ExitStatus())
	}
	s := ws.Signal()
	switch s {
	case syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM, syscall.SIGKILL:
		signal.Reset(s)
		// To this thread, so the signal lands before the fallback below runs.
		_ = syscall.Tgkill(syscall.Getpid(), syscall.Gettid(), s)
	}
	os.Exit(128 + int(s))
}

// lower raises nice to niceFloor and the OOM score to adjFloor, each only when it is below. A raised nice cannot be
// lowered without a capability the container lacks; the OOM score is only the value written at start, because the
// process may rewrite its own oom_score_adj. Errors are ignored, so the command runs at the values it inherited, and
// its stdout and stderr belong to the command.
func lower(niceFloor, adjFloor int) {
	// Go returns the kernel's raw 20-nice.
	if prio, err := syscall.Getpriority(syscall.PRIO_PROCESS, 0); err == nil && 20-prio < niceFloor {
		_ = syscall.Setpriority(syscall.PRIO_PROCESS, 0, niceFloor)
	}
	if adj, err := readOOMScoreAdj(); err == nil && adj < adjFloor {
		_ = os.WriteFile(oomScoreAdjPath, []byte(strconv.Itoa(adjFloor)), 0)
	}
}

func readOOMScoreAdj() (int, error) {
	b, err := os.ReadFile(oomScoreAdjPath)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(b)))
}

// shellArgv keeps a login shell's leading "-" on argv[0], which bash reads as --login.
func shellArgv(sh string, args []string) []string {
	argv0 := sh
	if len(args) > 0 && strings.HasPrefix(filepath.Base(args[0]), "-") {
		argv0 = "-" + filepath.Base(sh)
	}
	if len(args) < 2 {
		return []string{argv0}
	}
	return append([]string{argv0}, args[1:]...)
}
