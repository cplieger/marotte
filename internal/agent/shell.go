// The Shell panel's PTY sessions, the local shell and each sandbox target (shell_remote.go), with server-side VT
// parsing over /api/shell/ws (github.com/cplieger/web-terminal-engine/v6). Control messages are JSON prefixed with 0x00, which no terminal input starts with.

package agent

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/web-terminal-engine/v6/terminal"
)

// shutdownBudget bounds one PTY teardown, above the terminal engine's 5s reap ceiling (terminal.Handler.Shutdown) so expiry means a real hang.
const shutdownBudget = 10 * time.Second

// All three teardown paths use it, since engine v4's Shutdown blocks until the child is reaped. A
// spent ctx still signals: Shutdown closes first, then waits.
func retireHandler(ctx context.Context, h *terminal.Handler, why string) {
	ctx, cancel := context.WithTimeout(ctx, shutdownBudget)
	defer cancel()
	if err := h.Shutdown(ctx); err != nil {
		slog.Warn("shell teardown did not finish",
			"why", why, "budget", shutdownBudget, "error", err)
	}
}

// localShellTarget is the container's own shell, /api/shell/ws's target when the query names none.
const localShellTarget = "local"

// shellManager wraps terminal.Handler, which owns the PTY, VT parsing, wire encoding, fan-out and replay.
// The handler is single-use, so it is replaced on exit (spent) or on restart() for a wedged shell. Each opened
// sandbox shell is a target of its own in remotes (shell_remote.go), shared by every device that opens it.
type shellManager struct {
	handler *terminal.Handler
	// account names the signed-in account (signinLink.readingAccount); a remote minted for another one is refused.
	account func() (uint64, bool)
	remotes map[string]*remoteShell
	// opening is the session mint in flight per sandbox id, at most one.
	opening map[string]*shellMint
	workDir string
	mu      sync.Mutex
	// spent means the child exited, so this handler can never start another.
	spent bool
}

// newShellManager creates a ShellManager running bash --login in workDir. ctx is unused.
func newShellManager(_ context.Context, workDir string) *shellManager {
	sm := &shellManager{workDir: workDir, account: func() (uint64, bool) { return 0, true }}
	sm.handler = sm.newHandler()
	return sm
}

// bash --login sources Debian's /etc/profile, which assigns PATH over any inherited or passed one,
// so the /config entries reach this shell only through the image's profile.d drop-in, which
// restores the MAROTTE_LOGIN_PATH this process inherited (login-path.sh).
func (sm *shellManager) newHandler() *terminal.Handler {
	return terminal.NewHandler([]string{"bash", "--login"},
		terminal.WithWorkDir(sm.workDir),
		// Latch spent: the client reattaches on socket close and gets a fresh handler.
		terminal.WithOnProcessExit(func(err error) {
			sm.mu.Lock()
			sm.spent = true
			sm.mu.Unlock()
			slog.Info("shell: child exited", "error", err)
		}),
	)
}

// current returns the handler for this connection, replacing a spent one, and returns the old one for the
// caller to shut down after unlocking: Shutdown can run the exit callback, which takes this mutex.
func (sm *shellManager) current() (h, retire *terminal.Handler) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if sm.spent {
		retire = sm.handler
		sm.handler = sm.newHandler()
		sm.spent = false
	}
	return sm.handler, retire
}

// restart replaces the PTY unconditionally, for a wedged shell whose child never exits.
func (sm *shellManager) restart() {
	sm.mu.Lock()
	retire := sm.handler
	sm.handler = sm.newHandler()
	sm.spent = false
	sm.mu.Unlock()
	retireHandler(context.Background(), retire, "restart")
	slog.Info("shell: restarted")
}

// handleWS serves the target the query names, the local shell when it names none.
func (sm *shellManager) handleWS(w http.ResponseWriter, r *http.Request) {
	if target := r.URL.Query().Get("target"); target != "" && target != localShellTarget {
		sm.serveRemote(w, r, target)
		return
	}
	h, retire := sm.current()
	if retire != nil {
		retireHandler(context.Background(), retire, "spent")
	}
	h.ServeHTTP(w, r)
}

// handleShellRestart restarts the target the query names and no other: the local shell when it names none, else a
// fresh session for a sandbox in the latest available list. POST because it destroys running processes.
func (rt *Runtime) handleShellRestart(w http.ResponseWriter, r *http.Request) {
	target := r.URL.Query().Get("target")
	if target == "" || target == localShellTarget {
		rt.shellMgr.restart()
		httpserver.OK(w)
		return
	}
	if !validEnvironmentID(target) || !rt.environments.restartable(target) {
		refuseEnvironment(w, http.StatusNotFound, "This sandbox is no longer in Remote environments.", codeEnvironmentNotFound)
		return
	}
	rt.openRemoteShell(w, r, target, false)
}

// ReadShell answers a `#` terminal reference from the handler as it stands: current() would swap out a just-exited shell and lose its final output.
func (sm *shellManager) ReadShell(maxLines int) (command.ShellText, bool) {
	sm.mu.Lock()
	h := sm.handler
	sm.mu.Unlock()
	snap, ok := h.Text(maxLines)
	if !ok {
		return command.ShellText{}, false
	}
	return command.ShellText{Text: snap.Text, AltScreen: snap.AltScreen, Exited: h.Exited()}, true
}

// kill ends every PTY session and waits for its teardown, using the engine's blocking form (its one caller is
// Runtime.Shutdown). Read under the mutex: restart() can swap the handler.
func (sm *shellManager) kill(ctx context.Context) {
	sm.mu.Lock()
	h := sm.handler
	sm.mu.Unlock()
	retireHandler(ctx, h, "shutdown")
	sm.retireRemotes(ctx, "shutdown")
}
