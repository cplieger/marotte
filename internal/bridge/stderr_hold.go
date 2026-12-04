package bridge

import (
	"context"
	"log/slog"
	"sync"
)

// earlyStderrMaxLines bounds the stderr lines held before initialize; later ones are counted only.
const earlyStderrMaxLines = 64

const earlyExitMsg = "kiro-cli exited before initialize; check MAROTTE_KIRO_ACP_ARGS"

type heldLine struct {
	line  string
	level slog.Level
}

// earlyStderr holds kiro-cli's stderr lines until initialize answers while operator flags are on its argv: kiro-cli
// quotes a flag it rejects, and the flag may be a miswired credential. Initialize answering releases the lines to the
// log; an exit before it logs earlyExitMsg with the held byte count instead. The zero value holds nothing.
type earlyStderr struct {
	lines   []heldLine
	mu      sync.Mutex
	dropped int
	bytes   int
	holding bool
}

func (h *earlyStderr) hold(on bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.holding, h.lines, h.dropped, h.bytes = on, nil, 0, 0
}

// keep holds line and reports true while holding; false means the caller logs it.
func (h *earlyStderr) keep(level slog.Level, line string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.holding {
		return false
	}
	h.bytes += len(line) + 1
	if len(h.lines) < earlyStderrMaxLines {
		h.lines = append(h.lines, heldLine{line: line, level: level})
	} else {
		h.dropped++
	}
	return true
}

// release logs the held lines, as forwardStderr would have, and stops holding.
func (h *earlyStderr) release(ctx context.Context) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.holding {
		return
	}
	for _, l := range h.lines {
		logStderrLine(ctx, l.level, l.line)
	}
	if h.dropped > 0 {
		slog.Warn("kiro-cli stderr lines held before initialize were dropped", "source", "kiro_cli_stderr", "dropped", h.dropped)
	}
	h.holding, h.lines, h.dropped, h.bytes = false, nil, 0, 0
}

// exited is the stderr pipe's end: still holding means kiro-cli ended before initialize answered.
func (h *earlyStderr) exited() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.holding {
		return
	}
	slog.Error(earlyExitMsg, "source", "kiro_cli_stderr", "stderr_bytes", h.bytes)
	h.holding, h.lines, h.dropped, h.bytes = false, nil, 0, 0
}
