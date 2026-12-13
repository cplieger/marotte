// Package agentshell is the shell the agent's commands run in. The marotte binary, started through the image's link
// at Path, lowers its own CPU priority to Nice and raises its out-of-memory score to OOMScoreAdj, then replaces itself
// with bash (Exec), so everything the command forks inherits both. The engine and marotte keep their own values, and
// under CPU or memory pressure the agent's commands give way first. kiro-cli's agent server takes the shell for every
// command it hosts from SHELL; marotte's own terminal handler runs its commands through the link directly.
package agentshell

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/cplieger/marotte/internal/systembin"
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

// Shell is the image's bash, else POSIX sh. It goes through internal/systembin, not PATH, which an agent can write.
var Shell = sync.OnceValue(func() string {
	if p, ok := systembin.Resolve("bash"); ok {
		return p
	}
	return "/bin/sh"
})

// Exec lowers the process and replaces it with Shell, passing args[1:] and the environment unchanged, so the pid,
// session and process group stay the ones the caller started and signals. It returns only on failure.
func Exec(args []string) error {
	// Linux nice is per thread, and execve keeps only the calling thread.
	runtime.LockOSThread()
	lower(Nice, OOMScoreAdj)
	sh := Shell()
	return syscall.Exec(sh, shellArgv(sh, args), os.Environ()) // #nosec G702 -- bash runs the caller's own command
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
