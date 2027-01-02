package agentshell

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// childVar makes the re-executed test binary run lowerChild: "<start nice> <start adj> <nice floor> <adj floor>".
const childVar = "AGENTSHELL_TEST_LOWER"

// growVar makes the re-executed test binary run grow: "<touch|reserve> <MiB>".
const growVar = "AGENTSHELL_TEST_GROW"

func TestMain(m *testing.M) {
	if Invoked(os.Args[0]) {
		_ = Exec(os.Args)
		os.Exit(127)
	}
	if spec, ok := os.LookupEnv(childVar); ok {
		os.Exit(lowerChild(spec))
	}
	if spec, ok := os.LookupEnv(growVar); ok {
		os.Exit(grow(spec))
	}
	os.Exit(m.Run())
}

// grow allocates 16 MiB blocks up to mib MiB and exits 0, unless an allocation fails first. touch writes every page,
// so the resident set climbs with the data size; reserve writes none, so almost nothing is resident, and waits 10 ms
// a block, so it climbs the last eighth across several of the shell's samples: with no wait it reaches the limit
// within one and goes unnoticed.
func grow(spec string) int {
	var mode string
	var mib int
	if _, err := fmt.Sscan(spec, &mode, &mib); err != nil {
		return 2
	}
	var keep [][]byte
	for len(keep) < mib/16 {
		b := make([]byte, 16<<20)
		if mode == "touch" {
			for i := range b {
				b[i] = 1
			}
		} else {
			time.Sleep(10 * time.Millisecond)
		}
		keep = append(keep, b)
	}
	return 0
}

// lowerChild moves itself to the start values, which are never below the ones it inherited, runs lower and prints its
// thread's nice and its OOM score as the kernel reports them.
func lowerChild(spec string) int {
	var startNice, startAdj, niceFloor, adjFloor int
	if _, err := fmt.Sscan(spec, &startNice, &startAdj, &niceFloor, &adjFloor); err != nil {
		return 2
	}
	runtime.LockOSThread()
	if err := syscall.Setpriority(syscall.PRIO_PROCESS, 0, startNice); err != nil {
		return 3
	}
	if err := os.WriteFile(oomScoreAdjPath, []byte(strconv.Itoa(startAdj)), 0); err != nil {
		return 4
	}
	lower(niceFloor, adjFloor)
	stat, err := os.ReadFile("/proc/thread-self/stat")
	if err != nil {
		return 5
	}
	adj, err := readOOMScoreAdj()
	if err != nil {
		return 6
	}
	fmt.Printf("%d %d", statNice(string(stat)), adj)
	return 0
}

// statNice is field 19 of a /proc stat line, counted after the command name's closing parenthesis.
func statNice(stat string) int {
	fields := strings.Fields(stat[strings.LastIndexByte(stat, ')')+1:])
	n, err := strconv.Atoi(fields[16])
	if err != nil {
		return -100
	}
	return n
}

func ownNice(t *testing.T) int {
	t.Helper()
	stat, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		t.Fatal(err)
	}
	return statNice(string(stat))
}

// own returns the test's nice and OOM score, the lowest values a child can start at without a capability, and skips
// when either leaves no room for the test's three steps above it.
func own(t *testing.T) (nice, adj int) {
	t.Helper()
	adj, err := readOOMScoreAdj()
	if err != nil {
		t.Fatal(err)
	}
	if nice = ownNice(t); nice+6 > 19 || adj+6 > OOMScoreAdj {
		t.Skipf("the test runs at nice %d and oom_score_adj %d, with no room above them", nice, adj)
	}
	return nice, adj
}

// runLower runs lowerChild in a fresh process and returns the nice and OOM score it reports.
func runLower(t *testing.T, startNice, startAdj, niceFloor, adjFloor int) (nice, adj int) {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), fmt.Sprintf("%s=%d %d %d %d", childVar, startNice, startAdj, niceFloor, adjFloor))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("child %d %d %d %d: %v", startNice, startAdj, niceFloor, adjFloor, err)
	}
	if _, err := fmt.Sscan(string(out), &nice, &adj); err != nil {
		t.Fatalf("child output %q: %v", out, err)
	}
	return nice, adj
}

func TestLower_RaisesNiceAndOOMScoreToTheFloor(t *testing.T) {
	baseNice, baseAdj := own(t)
	nice, adj := runLower(t, baseNice+1, baseAdj+1, baseNice+3, baseAdj+3)
	if nice != baseNice+3 || adj != baseAdj+3 {
		t.Errorf("from nice %d and adj %d with floors 2 above: nice %d, adj %d; want %d and %d",
			baseNice+1, baseAdj+1, nice, adj, baseNice+3, baseAdj+3)
	}
}

// An increment would climb on every nested shell, and lowering either value fails without a capability.
func TestLower_KeepsValuesAlreadyAboveTheFloor(t *testing.T) {
	baseNice, baseAdj := own(t)
	nice, adj := runLower(t, baseNice+6, baseAdj+6, baseNice+3, baseAdj+3)
	if nice != baseNice+6 || adj != baseAdj+6 {
		t.Errorf("from nice %d and adj %d with floors 3 below: nice %d, adj %d; want both kept",
			baseNice+6, baseAdj+6, nice, adj)
	}
}

// agentShellLink is a link named Name to the test binary, which TestMain then runs as the launcher.
func agentShellLink(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), Name)
	if err := os.Symlink(exe, link); err != nil {
		t.Fatal(err)
	}
	return link
}

// The values must survive the exec into the shell, whose own process reports them. A test already at or above Nice
// proves only the OOM score.
func TestExec_RunsTheShellLowered(t *testing.T) {
	want := max(Nice, ownNice(t))
	out, err := exec.Command(agentShellLink(t), "-c", `cat /proc/$$/stat /proc/$$/oom_score_adj`).Output()
	if err != nil {
		t.Fatal(err)
	}
	stat, adj, _ := strings.Cut(string(out), "\n")
	if nice := statNice(stat); nice != want || strings.TrimSpace(adj) != strconv.Itoa(OOMScoreAdj) {
		t.Errorf("the shell ran at nice %d, oom_score_adj %q; want %d and %d", nice, adj, want, OOMScoreAdj)
	}
}

func TestExec_TheCommandHasNoAPIKey(t *testing.T) {
	cmd := exec.Command(agentShellLink(t), "-c", "env")
	cmd.Env = append(os.Environ(), "KIRO_API_KEY=made-up-key", "KIRO_API_KEY_NAME=kept")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "made-up-key") || !strings.Contains(string(out), "KIRO_API_KEY_NAME=kept") {
		t.Errorf("the command's environment = %q, want it without the key alone", out)
	}
}

// tmux and login start $SHELL with "-bash" as argv[0], which must reach the launcher and then bash as a login shell.
func TestExec_KeepsALoginShell(t *testing.T) {
	cmd := exec.Command(agentShellLink(t), "-c", `shopt -q login_shell && echo login`)
	cmd.Args[0] = "-" + Name
	out, err := cmd.Output()
	if err != nil || string(out) != "login\n" {
		t.Errorf("a %q start printed %q (%v), want a login shell", cmd.Args[0], out, err)
	}
}

func TestResolve_RequiresALinkToThisBinary(t *testing.T) {
	dir := t.TempDir()
	self := filepath.Join(dir, "marotte")
	other := filepath.Join(dir, "other")
	for _, p := range []string{self, other} {
		if err := os.WriteFile(p, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := func(name, target string) string {
		p := filepath.Join(dir, name)
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	executable := func() (string, error) { return self, nil }
	for name, tc := range map[string]struct {
		path string
		want bool
	}{
		"a missing path":           {path: filepath.Join(dir, "missing")},
		"a regular file":           {path: self},
		"a link to another binary": {path: link("to-other", other)},
		"a link to this binary":    {path: link("to-self", self), want: true},
	} {
		t.Run(name, func(t *testing.T) {
			got := Resolve(tc.path, executable)
			if want := map[bool]string{true: tc.path}[tc.want]; got != want {
				t.Errorf("Resolve(%s) = %q, want %q", tc.path, got, want)
			}
		})
	}
}

// limitedShell runs line in the agent shell with a data limit of mib MiB, as marotte starts an agent command.
func limitedShell(t *testing.T, mib int, line string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(agentShellLink(t), append([]string{"-c", line, Name}, args...)...)
	cmd.Env = append(os.Environ(), DataLimitEnv(mib)...)
	return cmd
}

func dataLimits(t *testing.T) syscall.Rlimit {
	t.Helper()
	var rl syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_DATA, &rl); err != nil {
		t.Fatal(err)
	}
	if rl.Cur <= 1<<30 {
		t.Skipf("the test runs under a data limit of %d bytes, with no room for one of 1 GiB below it", rl.Cur)
	}
	return rl
}

// runGrow runs the test binary's grow(spec) as the first stage of line's "$1" under a 1 GiB limit, and returns the
// command's stderr. A runaway gives up at 4 GiB, so a shell that sets no limit fails the test instead of the host.
func runGrow(t *testing.T, line, spec string) string {
	t.Helper()
	dataLimits(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := limitedShell(t, 1024, line, exe)
	cmd.Env = append(cmd.Env, growVar+"="+spec)
	return runStderr(t, cmd)
}

// runStderr runs cmd, which must exit 0 within a minute, and returns its stderr.
func runStderr(t *testing.T, cmd *exec.Cmd) string {
	t.Helper()
	var stderr strings.Builder
	cmd.Stderr = &stderr
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("the command exited %v, want 0", err)
		}
	case <-time.After(time.Minute):
		_ = cmd.Process.Kill()
		t.Fatal("the command did not end within a minute")
	}
	return stderr.String()
}

func wantNotice(t *testing.T, stderr string) {
	t.Helper()
	for _, want := range []string{"near the 1.0 GiB limit", "out-of-memory error", "ulimit -S -d"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want it to contain %q", stderr, want)
		}
	}
	if n := strings.Count(stderr, "\n"); n != 1 {
		t.Errorf("stderr has %d lines, want the one notice", n)
	}
}

// The incident's shape: a runaway whose stderr is discarded, in a pipeline whose last stage exits 0. It must stop at
// the limit, and the agent must still read why on the command's own stderr, whether its pages were resident or not.
func TestExec_StopsARunawayAtTheDataLimitAndSaysSo(t *testing.T) {
	for _, mode := range []string{"touch", "reserve"} {
		t.Run(mode, func(t *testing.T) {
			wantNotice(t, runGrow(t, `"$1" 2>/dev/null | cat`, mode+" 4096"))
		})
	}
}

// Node.js stops at the limit with about half of it resident.
func TestExec_SaysSoWhenNodeStopsAtTheDataLimit(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("no node on PATH")
	}
	dataLimits(t)
	wantNotice(t, runStderr(t, limitedShell(t, 1024,
		`node -e 'const xs = []; for (;;) xs.push(Buffer.alloc(1 << 20, 1))' >/dev/null 2>/dev/null | cat`)))
}

// A command that succeeds with a process more than an eighth below the limit, or with one that raised its own limit
// and grew past this one, gets no notice: neither stopped at the limit. The process is Python, not the test binary:
// a -race test binary maps the race detector's shadow memory as data too, so it cannot hold 0.6 of the limit.
func TestExec_NoNoticeForAProcessThatDidNotStopAtTheLimit(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3 on PATH")
	}
	dataLimits(t)
	for name, line := range map[string]string{
		"at 0.6 of the limit":    `python3 -c 'b = bytearray(640 << 20)'`,
		"past a limit it raised": `ulimit -S -d 2097152 && python3 -c 'b = bytearray(1536 << 20)'`,
	} {
		t.Run(name, func(t *testing.T) {
			if got := runStderr(t, limitedShell(t, 1024, line)); got != "" {
				t.Errorf("stderr = %q, want none", got)
			}
		})
	}
}

// A data limit already below the agent limit is kept, never raised to it.
func TestExec_KeepsALowerInheritedDataLimit(t *testing.T) {
	dataLimits(t)
	cmd := exec.Command("bash", "-c", `ulimit -S -d 524288 && exec "$0" -c 'ulimit -S -d'`, agentShellLink(t))
	cmd.Env = append(os.Environ(), DataLimitEnv(1024)...)
	out, err := cmd.Output()
	if err != nil || string(out) != "524288\n" {
		t.Errorf("under an inherited 512 MiB soft limit the command read %q (%v), want 524288 KiB", out, err)
	}
}

// The soft limit binds and the hard one stays open, so a command can raise its own; the variable is gone, so a
// nested shell leaves the limit alone. The shell, now a child, still runs lowered.
func TestExec_LowersOnlyTheSoftDataLimit(t *testing.T) {
	rl := dataLimits(t)
	out, err := limitedShell(t, 1024, `ulimit -S -d; ulimit -H -d; echo "${`+DataLimitVar+`-unset}"; `+
		`cut -d' ' -f19 /proc/$$/stat; cat /proc/$$/oom_score_adj`).Output()
	if err != nil {
		t.Fatal(err)
	}
	hard := "unlimited"
	if rl.Max != unix.RLIM_INFINITY {
		hard = strconv.FormatUint(rl.Max>>10, 10)
	}
	want := fmt.Sprintf("1048576\n%s\nunset\n%d\n%d\n", hard, max(Nice, ownNice(t)), OOMScoreAdj)
	if string(out) != want {
		t.Errorf("soft, hard, the variable, nice and oom_score_adj read %q, want %q", out, want)
	}
}

// A script that sets its own cap as both limits (ulimit -d) may set it above the agent limit.
func TestExec_ACommandSetsItsOwnHigherLimit(t *testing.T) {
	if rl := dataLimits(t); rl.Max != unix.RLIM_INFINITY && rl.Max < 24<<30 {
		t.Skipf("the hard data limit, %d bytes, leaves no room for 24 GiB", rl.Max)
	}
	out, err := limitedShell(t, 1024, `ulimit -d 25165824 && ulimit -S -d && ulimit -H -d`).Output()
	if err != nil || string(out) != "25165824\n25165824\n" {
		t.Errorf("raising both limits to 24 GiB printed %q (%v), want both at 25165824 KiB", out, err)
	}
}

func TestExec_ExitsAsTheShellDid(t *testing.T) {
	dataLimits(t)
	for name, tc := range map[string]struct {
		line   string
		code   int
		signal syscall.Signal
	}{
		"an exit code":        {line: "exit 3", code: 3},
		"a signal Go dies of": {line: "kill -TERM $$", code: -1, signal: syscall.SIGTERM},
		"a signal Go ignores": {line: "kill -USR1 $$", code: 128 + int(syscall.SIGUSR1)},
	} {
		t.Run(name, func(t *testing.T) {
			err := limitedShell(t, 1024, tc.line).Run()
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("Run = %v, want an exit status", err)
			}
			ws := exit.Sys().(syscall.WaitStatus)
			if exit.ExitCode() != tc.code || (tc.signal != 0 && ws.Signal() != tc.signal) {
				t.Errorf("exit code %d, signal %v; want %d and %v", exit.ExitCode(), ws.Signal(), tc.code, tc.signal)
			}
		})
	}
}

// A caller that signals the pid alone, not the group, still reaches the shell.
func TestExec_ForwardsASignalToTheShell(t *testing.T) {
	dataLimits(t)
	cmd := limitedShell(t, 1024, `trap 'exit 7' TERM; echo ready; while :; do sleep 0.1; done`)
	// Its own group, so a shell the signal never reached is still killed when the test ends.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || line != "ready\n" {
		_ = cmd.Process.Kill()
		t.Fatalf("read %q (%v), want ready", line, err)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 7 {
			t.Errorf("Wait = %v, want the shell's trap to exit 7", err)
		}
	case <-time.After(10 * time.Second):
		t.Error("the shell did not get the signal within 10 s")
	}
}

func TestLimitNotice_OnlyInTheTopEighthOfTheLimit(t *testing.T) {
	const limit = 16 << 30
	for peak, want := range map[uint64]bool{
		0:                   false,
		limit - limit/8 - 1: false,
		limit - limit/8:     true,
		limit:               true,
	} {
		if got := limitNotice(peak, limit) != ""; got != want {
			t.Errorf("limitNotice(%d of %d) notices %v, want %v", peak, uint64(limit), got, want)
		}
	}
	if got := limitNotice(limit, limit); !strings.HasPrefix(got, "marotte: a process in this command used 16.0 GiB of memory, near the 16.0 GiB limit") {
		t.Errorf("limitNotice = %q", got)
	}
}

func TestDataLimitEnv_RoundTripsThroughTheShell(t *testing.T) {
	if got := DataLimitEnv(0); got != nil {
		t.Errorf("DataLimitEnv(0) = %q, want none", got)
	}
	env := append([]string{"A=1"}, DataLimitEnv(16384)...)
	limit, rest := takeDataLimit(append(env, "B=2"))
	if limit != 16<<30 || !slices.Equal(rest, []string{"A=1", "B=2"}) {
		t.Errorf("takeDataLimit = %d, %q; want 16 GiB and the rest", limit, rest)
	}
	if limit, rest := takeDataLimit([]string{DataLimitVar + "=lots"}); limit != 0 || len(rest) != 0 {
		t.Errorf("takeDataLimit(not a number) = %d, %q; want 0 and the variable dropped", limit, rest)
	}
}
