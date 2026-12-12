package agentshell

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// childVar makes the re-executed test binary run lowerChild: "<start nice> <start adj> <nice floor> <adj floor>".
const childVar = "AGENTSHELL_TEST_LOWER"

func TestMain(m *testing.M) {
	if Invoked(os.Args[0]) {
		_ = Exec(os.Args)
		os.Exit(127)
	}
	if spec, ok := os.LookupEnv(childVar); ok {
		os.Exit(lowerChild(spec))
	}
	os.Exit(m.Run())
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
	cmd := exec.Command(os.Args[0]) //nolint:gosec // G204: the test binary itself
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
