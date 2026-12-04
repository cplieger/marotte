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
// either may hold a miswired credential. Initialize answering logs earlyStderrMsg with the counts; an exit before it
// logs earlyExitMsg with the exit status and byte count once both the pipe drained and the reap recorded the status.
// The zero value holds nothing.
type earlyStderr struct {
	status  string
	mu      sync.Mutex
	lines   int
	bytes   int
	holding bool
	drained bool
	reaped  bool
}

func (h *earlyStderr) hold() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.status, h.lines, h.bytes = "", 0, 0
	h.holding, h.drained, h.reaped = true, false, false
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

// reapedWith records the reaped process's status (sidecarExitOf).
func (h *earlyStderr) reapedWith(status string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reaped, h.status = true, status
	h.logExitLocked()
}

func (h *earlyStderr) logExitLocked() {
	if !h.holding || !h.drained || !h.reaped {
		return
	}
	slog.Error(earlyExitMsg, "source", "kiro_cli_stderr", "status", h.status, "stderr_bytes", h.bytes)
	h.holding = false
}
