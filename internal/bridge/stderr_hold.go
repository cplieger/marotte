package bridge

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"math"
	"os"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	earlyExitMsg   = "kiro-cli exited before initialize; check MAROTTE_KIRO_ACP_ARGS and NODE_OPTIONS"
	earlyStderrMsg = "kiro-cli wrote to stderr before initialize; the text is not logged, check MAROTTE_KIRO_ACP_ARGS and NODE_OPTIONS if the engine misbehaves"
)

// Bounds on what waits for the initialize reply's offset; past either, what was read counts as early (sampleLocked).
const (
	maxOrderSamples  = 4096
	maxPendingStderr = 1 << 20
)

// fdConn is a pipe end whose unread length the hold asks the kernel for (FIONREAD, which Linux names TIOCINQ).
type fdConn interface {
	SyscallConn() (syscall.RawConn, error)
}

// unreadOf is how many bytes the pipe holds unread; ok is false when the descriptor does not say.
func unreadOf(rc syscall.RawConn) (n int, ok bool) {
	var ioctlErr error
	if err := rc.Control(func(fd uintptr) { n, ioctlErr = unix.IoctlGetInt(int(fd), unix.TIOCINQ) }); err != nil {
		return 0, false
	}
	return n, ioctlErr == nil
}

// stdoutOrder reads kiro-cli's stdout and counts each read in the same step as the read syscall, so written is the
// exact number of bytes kiro-cli had written to stdout at the instant it answers.
type stdoutOrder struct {
	rc    syscall.RawConn
	mu    sync.Mutex
	taken int64
	eof   bool
}

func stdoutOrderOf(r io.Reader) (*stdoutOrder, error) {
	f, ok := r.(fdConn)
	if !ok {
		return nil, errors.New("not a file")
	}
	rc, err := f.SyscallConn()
	if err != nil {
		return nil, err
	}
	return &stdoutOrder{rc: rc}, nil
}

func (o *stdoutOrder) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	var n int
	var readErr error
	if err := o.rc.Read(func(fd uintptr) bool {
		o.mu.Lock()
		defer o.mu.Unlock()
		for {
			n, readErr = unix.Read(int(fd), p)
			if readErr != unix.EINTR {
				break
			}
		}
		if readErr == unix.EAGAIN {
			return false
		}
		o.taken += int64(max(n, 0))
		o.eof = readErr == nil && n == 0
		return true
	}); err != nil {
		// RawConn.Read fails only once the file is closed: no deadline is ever set on it.
		return 0, os.ErrClosed
	}
	switch {
	case readErr != nil:
		return 0, os.NewSyscallError("read", readErr)
	case n == 0:
		return 0, io.EOF
	}
	return n, nil
}

// written is final once stdout reached its end, when Wait may already have closed the descriptor.
func (o *stdoutOrder) written() (int64, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.eof {
		return o.taken, true
	}
	n, ok := unreadOf(o.rc)
	return o.taken + int64(n), ok
}

// frameEnd is the stdout offset just past the frame readLoop last read, when buffered bytes still wait in its buffer.
func (o *stdoutOrder) frameEnd(buffered int) int64 {
	if o == nil {
		return 0
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.taken - int64(buffered)
}

// stdoutCount is how many bytes kiro-cli had written to stdout at the instant it answers; ok is false when unknown.
type stdoutCount interface {
	written() (n int64, ok bool)
}

// orderSample is one instant seen from both pipes: stderr's end (bytes read plus unread) taken before stdout's count.
type orderSample struct {
	stderrEnd, stdoutEnd int64
}

// earlyStderr keeps kiro-cli's stderr written before its initialize reply out of the log: kiro-cli quotes a flag it
// rejects and Node quotes NODE_OPTIONS, and either may hold a miswired credential. After each stderr read it samples
// stderr's end, then stdout's written count; a sample whose stdout count is below the reply's end proves every stderr
// byte before its stderr end was written before the reply, read now or later. Those bytes are counted, never logged,
// and neither is the rest of a line they begin. Every other byte is post-initialize and goes to lines. While the
// reply's end is unknown, read bytes wait in pending. The zero value holds nothing and forwards every byte.
type earlyStderr struct {
	pipe       fdConn
	stdout     stdoutCount
	status     string
	samples    []orderSample
	pending    []byte
	lines      stderrLines
	generation uint64
	mu         sync.Mutex
	taken      int64
	proved     int64
	bytes      int
	newlines   int
	holding    bool
	midLine    bool
	answered   bool
	decided    bool
	summarized bool
	drained    bool
	reaped     bool
	ownEnd     bool
}

func (h *earlyStderr) hold(pipe fdConn, stdout stdoutCount, generation uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.holding, h.pipe, h.stdout, h.generation = true, pipe, stdout, generation
}

func (h *earlyStderr) attach(lines stderrLines) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lines = lines
}

// took routes one chunk read from the pipe.
func (h *earlyStderr) took(b []byte) {
	if len(b) == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.taken += int64(len(b))
	if !h.holding {
		h.lines.feed(b, false)
		return
	}
	h.pending = append(h.pending, b...)
	if !h.decided {
		h.sampleLocked()
	}
	h.settleLocked()
}

// sampleLocked records one instant. An instant with nothing on stdout yet, one the descriptors cannot give, or one past
// the hold's bounds counts every stderr byte up to it as early: unordered text fails closed.
func (h *earlyStderr) sampleLocked() {
	n, ok := h.unread()
	end := h.taken + int64(n)
	w, wok := h.stdout.written()
	if !ok || !wok || w == 0 || len(h.samples) >= maxOrderSamples || len(h.pending) > maxPendingStderr {
		h.proved = max(h.proved, end)
		return
	}
	h.samples = append(h.samples, orderSample{stderrEnd: end, stdoutEnd: w})
}

// unread is how many bytes the stderr pipe holds unread.
func (h *earlyStderr) unread() (n int, ok bool) {
	if h.pipe == nil {
		return 0, false
	}
	rc, err := h.pipe.SyscallConn()
	if err != nil {
		return 0, false
	}
	return unreadOf(rc)
}

// answer records that kiro-cli answered initialize with a reply ending at stdout offset replyEnd; it is called at
// dispatch, before any caller sees the answer and before the reap.
func (h *earlyStderr) answer(replyEnd int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.answered {
		return
	}
	h.answered = true
	for _, s := range h.samples {
		if s.stdoutEnd < replyEnd {
			h.proved = max(h.proved, s.stderrEnd)
		}
	}
	h.decideLocked()
}

// stdoutEnded is readLoop's end: with no answer before it, every stderr byte read or still to come was written before
// one.
func (h *earlyStderr) stdoutEnded() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.answered {
		h.proved = math.MaxInt64
	}
	h.decideLocked()
}

func (h *earlyStderr) decideLocked() {
	if h.decided {
		return
	}
	h.decided, h.samples = true, nil
	if h.holding {
		h.settleLocked()
	}
	h.finishLocked()
}

// settleLocked passes on the pending bytes it can decide: those before proved are counted and hidden, and once the
// reply's end is known the rest is forwarded.
func (h *earlyStderr) settleLocked() {
	start := h.taken - int64(len(h.pending))
	early := h.pending[:min(int64(len(h.pending)), max(0, h.proved-start))]
	if len(early) > 0 {
		h.bytes += len(early)
		h.newlines += bytes.Count(early, []byte{'\n'})
		h.midLine = early[len(early)-1] != '\n'
		h.lines.feed(early, true)
	}
	h.pending = h.pending[len(early):]
	if !h.decided {
		return
	}
	if h.answered && h.taken >= h.proved && !h.summarized {
		h.summarized = true
		h.logCountsLocked()
	}
	h.lines.feed(h.pending, false)
	h.pending = nil
}

func (h *earlyStderr) logCountsLocked() {
	if h.bytes > 0 {
		slog.Info(earlyStderrMsg, "source", "kiro_cli_stderr", "generation", h.generation,
			"stderr_lines", h.lineCount(), "stderr_bytes", h.bytes)
	}
}

func (h *earlyStderr) lineCount() int {
	if h.midLine {
		return h.newlines + 1
	}
	return h.newlines
}

// exited is the stderr pipe's end, which can come before readLoop dispatches the reply that orders it.
func (h *earlyStderr) exited() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.drained = true
	if !h.holding {
		h.decided = true
	}
	h.finishLocked()
}

func (h *earlyStderr) finishLocked() {
	if !h.drained || !h.decided {
		return
	}
	h.lines.flush()
	h.logExitLocked()
}

// reapedWith records the reaped process's status (sidecarExitOf) and whether it ended on its own (endedOnItsOwn).
func (h *earlyStderr) reapedWith(status string, endedItself bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reaped, h.status, h.ownEnd = true, status, endedItself
	h.logExitLocked()
}

// logExitLocked reports what the hold kept once the drain, the order and the reap are in: an exit kiro-cli made on its
// own before initialize answered blames the operator's inputs; any other end only reports what was held.
func (h *earlyStderr) logExitLocked() {
	if !h.holding || h.summarized || !h.drained || !h.decided || !h.reaped {
		return
	}
	h.summarized = true
	if h.ownEnd && !h.answered {
		slog.Error(earlyExitMsg, "source", "kiro_cli_stderr", "generation", h.generation,
			"status", h.status, "stderr_bytes", h.bytes)
		return
	}
	h.logCountsLocked()
}
