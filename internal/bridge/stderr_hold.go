package bridge

import (
	"bytes"
	"log/slog"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	earlyExitMsg   = "kiro-cli exited before initialize; check MAROTTE_KIRO_ACP_ARGS and NODE_OPTIONS"
	earlyStderrMsg = "kiro-cli wrote to stderr before initialize; the text is not logged, check MAROTTE_KIRO_ACP_ARGS and NODE_OPTIONS if the engine misbehaves"
)

// releaseAckWait bounds how long release waits for the stderr reader to end the hold; the reader answers at once
// unless it has already stopped.
const releaseAckWait = 2 * time.Second

// heldPipe is the read end of kiro-cli's stderr pipe as the hold needs it at release: a read deadline wakes the
// reader, and the descriptor answers how many bytes the pipe holds unread (FIONREAD, which Linux names TIOCINQ).
type heldPipe interface {
	SetReadDeadline(t time.Time) error
	SyscallConn() (syscall.RawConn, error)
}

// earlyStderr counts kiro-cli's stderr until initialize answers and never keeps the text: kiro-cli quotes a flag it
// rejects and Node quotes NODE_OPTIONS (an option it refuses, a size out of bounds, after which it may run on), and
// either may hold a miswired credential. kiro-cli writes that text before its answer, so at release the reader also
// drops what the pipe still holds unread and the rest of a line the hold cut, then logs earlyStderrMsg with raw
// counts. Once both the pipe drained and the reap recorded the status, an exit kiro-cli made on its own logs
// earlyExitMsg with the status and byte count; a stop marotte made logs only earlyStderrMsg, and only when something
// was held, since the operator's inputs did not cause it. The zero value holds nothing.
type earlyStderr struct {
	pipe      heldPipe
	acked     chan struct{}
	status    string
	mu        sync.Mutex
	newlines  int
	bytes     int
	holding   bool
	releasing bool
	midLine   bool
	skipLine  bool
	answered  bool
	drained   bool
	reaped    bool
	ownEnd    bool
}

// hold starts holding; pipe is nil when the stream is no pipe, and then the hold never ends, since nothing can tell
// what it still holds unread.
func (h *earlyStderr) hold(pipe heldPipe) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.holding, h.pipe = true, pipe
}

// release asks the reader to end the hold once initialize answered and waits for it, so the counts precede any line
// written after the answer.
func (h *earlyStderr) release() {
	h.mu.Lock()
	if !h.holding || h.releasing || h.pipe == nil {
		h.mu.Unlock()
		return
	}
	if h.drained {
		h.endHoldLocked()
		h.mu.Unlock()
		return
	}
	if err := h.pipe.SetReadDeadline(time.Now()); err != nil {
		h.mu.Unlock()
		slog.Warn("kiro-cli stderr stays unlogged: the reader could not be woken", "error", err)
		return
	}
	h.releasing = true
	h.acked = make(chan struct{})
	acked := h.acked
	h.mu.Unlock()
	select {
	case <-acked:
	case <-time.After(releaseAckWait):
	}
}

// split parts a chunk read from the pipe into what the hold drops and what the reader forwards.
func (h *earlyStderr) split(b []byte) (held, kept []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.holding {
		h.countLocked(b)
		return b, nil
	}
	if h.skipLine {
		_, rest, found := bytes.Cut(b, []byte{'\n'})
		if !found {
			return nil, nil
		}
		h.skipLine = false
		return nil, rest
	}
	return nil, b
}

func (h *earlyStderr) countLocked(b []byte) {
	if len(b) == 0 {
		return
	}
	h.bytes += len(b)
	h.newlines += bytes.Count(b, []byte{'\n'})
	h.midLine = b[len(b)-1] != '\n'
}

func (h *earlyStderr) count(b []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.countLocked(b)
}

func (h *earlyStderr) releaseDue() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.holding && h.releasing
}

// unread is how many bytes the pipe holds unread; ok is false when the descriptor does not say.
func (h *earlyStderr) unread() (n int, ok bool) {
	rc, err := h.pipe.SyscallConn()
	if err != nil {
		return 0, false
	}
	var ioctlErr error
	if err := rc.Control(func(fd uintptr) { n, ioctlErr = unix.IoctlGetInt(int(fd), unix.TIOCINQ) }); err != nil {
		return 0, false
	}
	return n, ioctlErr == nil
}

// stayHeld ends a release the reader cannot complete: the hold goes on and nothing more is logged.
func (h *earlyStderr) stayHeld() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.releasing, h.answered = false, true
	slog.Warn("kiro-cli stderr stays unlogged: its unread length is unknown")
	close(h.acked)
}

func (h *earlyStderr) endHold() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.endHoldLocked()
}

func (h *earlyStderr) endHoldLocked() {
	h.holding, h.skipLine = false, h.midLine
	if h.bytes > 0 {
		slog.Info(earlyStderrMsg, "source", "kiro_cli_stderr", "stderr_lines", h.lines(), "stderr_bytes", h.bytes)
	}
	if h.releasing {
		h.releasing = false
		close(h.acked)
	}
}

func (h *earlyStderr) lines() int {
	if h.midLine {
		return h.newlines + 1
	}
	return h.newlines
}

// exited is the stderr pipe's end.
func (h *earlyStderr) exited() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.drained = true
	if h.holding && h.releasing {
		h.endHoldLocked()
		return
	}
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
	if !h.holding || h.releasing || !h.drained || !h.reaped {
		return
	}
	h.holding = false
	if h.ownEnd && !h.answered {
		slog.Error(earlyExitMsg, "source", "kiro_cli_stderr", "status", h.status, "stderr_bytes", h.bytes)
	} else if h.bytes > 0 {
		slog.Info(earlyStderrMsg, "source", "kiro_cli_stderr", "stderr_lines", h.lines(), "stderr_bytes", h.bytes)
	}
}
