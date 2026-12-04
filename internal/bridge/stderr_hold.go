package bridge

import (
	"log/slog"
	"sync"
)

const (
	earlyExitMsg   = "kiro-cli exited before initialize; check MAROTTE_KIRO_ACP_ARGS and NODE_OPTIONS"
	earlyStderrMsg = "kiro-cli wrote to stderr before initialize; the text is not logged, check MAROTTE_KIRO_ACP_ARGS and NODE_OPTIONS if the engine misbehaves"
)

// earlyStderr counts kiro-cli's stderr until initialize answers and never keeps the text: kiro-cli quotes a flag it
// rejects and Node quotes NODE_OPTIONS (an option it refuses, a size out of bounds, after which it may run on), and
// either may hold a miswired credential. Initialize answering logs earlyStderrMsg with the counts. Once both the pipe
// drained and the reap recorded the status, an exit kiro-cli made on its own logs earlyExitMsg with the status and
// byte count; a stop marotte made (a cancelled Start, a handshake timeout, a shutdown) logs only earlyStderrMsg, and
// only when something was held, since the operator's inputs did not cause it. The zero value holds nothing.
type earlyStderr struct {
	status  string
	mu      sync.Mutex
	lines   int
	bytes   int
	holding bool
	drained bool
	reaped  bool
	ownEnd  bool
}

func (h *earlyStderr) hold() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.holding = true
}

// keep counts line and reports true while holding; false means the caller logs it.
func (h *earlyStderr) keep(line string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.holding {
		return false
	}
	h.lines++
	h.bytes += len(line) + 1
	return true
}

// release ends the hold once initialize answered, logging the counts of what it held.
func (h *earlyStderr) release() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.holding {
		return
	}
	if h.lines > 0 {
		slog.Info(earlyStderrMsg, "source", "kiro_cli_stderr", "stderr_lines", h.lines, "stderr_bytes", h.bytes)
	}
	h.holding = false
}

// exited is the stderr pipe's end.
func (h *earlyStderr) exited() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.drained = true
	h.logExitLocked()
}

// reapedWith records the reaped process's status (sidecarExitOf) and whether it ended on its own (endedOnItsOwn).
func (h *earlyStderr) reapedWith(status string, endedItself bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reaped, h.status, h.ownEnd = true, status, endedItself
	h.logExitLocked()
}

func (h *earlyStderr) logExitLocked() {
	if !h.holding || !h.drained || !h.reaped {
		return
	}
	h.holding = false
	if h.ownEnd {
		slog.Error(earlyExitMsg, "source", "kiro_cli_stderr", "status", h.status, "stderr_bytes", h.bytes)
	} else if h.lines > 0 {
		slog.Info(earlyStderrMsg, "source", "kiro_cli_stderr", "stderr_lines", h.lines, "stderr_bytes", h.bytes)
	}
}
