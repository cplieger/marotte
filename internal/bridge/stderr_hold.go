package bridge

import (
	"bytes"
	"io"
	"log/slog"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	earlyExitMsg    = "kiro-cli exited before initialize; check the flags for kiro-cli in Settings, Permissions, and NODE_OPTIONS"
	earlyStderrMsg  = "kiro-cli wrote to stderr before initialize; the text is not logged, check the flags for kiro-cli in Settings, Permissions, and NODE_OPTIONS if the engine misbehaves"
	startNoticesMsg = "kiro-cli wrote only its own start notices (workspace trust, sandbox or running as root) to stderr before initialize; the text is not logged"
)

// startNotices begin the lines kiro-cli 3.14.0 writes at every start they apply to, whatever its flags and NODE_OPTIONS
// are; the last two are one notice.
var startNotices = []string{
	"workspace-trust: ",
	"[sandbox] ",
	"Warning: Kiro CLI is running as root.",
	"Hide this warning: kiro-cli settings app.warnOnElevatedPrivileges ",
}

func isStartNotice(line string) bool {
	return line == "" || slices.ContainsFunc(startNotices, func(p string) bool { return strings.HasPrefix(line, p) })
}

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

// earlyStderr keeps kiro-cli's stderr written before its initialize reply out of the log: kiro-cli quotes a flag it
// rejects and Node quotes NODE_OPTIONS, and either may hold a miswired credential. answer marks stderr's end at
// dispatch (bytes read plus bytes still unread in the pipe), or every byte when the pipe cannot say. Every byte before
// that mark is counted and hidden; the rest of a line such a byte begins is hidden too but not counted. took feeds both
// slices to lines, whose per-line hidden flag decides what is emitted. The zero value holds nothing and forwards every
// byte.
type earlyStderr struct {
	// rc is the held pipe's descriptor, nil when hold could not reach it.
	rc         syscall.RawConn
	status     string
	lines      stderrLines
	generation uint64
	mu         sync.Mutex
	// read counts bytes off the pipe in the same step as the read syscall, so answer's mark covers a chunk read but
	// not yet passed to took.
	read     int64
	taken    int64
	proved   int64
	bytes    int
	newlines int
	// unexpected is set by a held line that is none of kiro-cli's own start notices.
	unexpected bool
	holding    bool
	midLine    bool
	answered   bool
	decided    bool
	summarized bool
	drained    bool
	reaped     bool
	ownEnd     bool
}

func (h *earlyStderr) hold(pipe fdConn, generation uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.holding, h.generation = true, generation
	if rc, err := pipe.SyscallConn(); err == nil {
		h.rc = rc
	}
}

// attach wires lines, whose flag then runs under mu.
func (h *earlyStderr) attach(lines stderrLines) {
	h.mu.Lock()
	defer h.mu.Unlock()
	flag := lines.flag
	lines.flag = func(line []byte, hidden bool) {
		if hidden && !isStartNotice(string(line)) {
			h.unexpected = true
		}
		if flag != nil {
			flag(line, hidden)
		}
	}
	h.lines = lines
}

// reader is what forwardStderr reads r through: the held pipe, counted, or r itself when nothing is held or the
// descriptor is out of reach (answer then marks every byte).
func (h *earlyStderr) reader(r io.Reader) func([]byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.holding || h.rc == nil {
		return r.Read
	}
	return h.readPipe
}

func (h *earlyStderr) readPipe(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	var n int
	var readErr error
	if err := h.rc.Read(func(fd uintptr) bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		for {
			n, readErr = unix.Read(int(fd), p)
			if readErr != unix.EINTR {
				break
			}
		}
		if readErr == unix.EAGAIN {
			return false
		}
		h.read += int64(max(n, 0))
		return true
	}); err != nil {
		// RawConn.Read fails once the file is closed or the poller cannot wait on it; either ends the drain.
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

// took routes one chunk read from the pipe.
func (h *earlyStderr) took(b []byte) {
	if len(b) == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	start := h.taken
	h.taken += int64(len(b))
	if !h.holding {
		h.lines.feed(b, false)
		return
	}
	hidden := len(b)
	if h.answered {
		hidden = int(min(int64(len(b)), max(0, h.proved-start)))
	}
	if early := b[:hidden]; len(early) > 0 {
		h.bytes += len(early)
		h.newlines += bytes.Count(early, []byte{'\n'})
		h.midLine = early[len(early)-1] != '\n'
		h.lines.feed(early, true)
	}
	h.lines.feed(b[hidden:], false)
	h.summarizeLocked()
}

// unread is how many bytes the stderr pipe holds unread.
func (h *earlyStderr) unread() (n int, ok bool) {
	if h.rc == nil {
		return 0, false
	}
	return unreadOf(h.rc)
}

// answer records that kiro-cli answered initialize; it is called at dispatch, after the reply was read off stdout and
// before any caller sees it or the reap runs, so every stderr byte written before the reply is read or unread then.
func (h *earlyStderr) answer() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.decided {
		return
	}
	h.answered, h.proved = true, math.MaxInt64
	if n, ok := h.unread(); ok {
		h.proved = h.read + int64(n)
	}
	h.summarizeLocked()
	h.decideLocked()
}

// stdoutEnded is readLoop's end: with no answer before it, every stderr byte read or still to come stays hidden.
func (h *earlyStderr) stdoutEnded() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.decideLocked()
}

func (h *earlyStderr) decideLocked() {
	if h.decided {
		return
	}
	h.decided = true
	h.finishLocked()
}

// summarizeLocked logs the counts once every byte answer marked has been routed.
func (h *earlyStderr) summarizeLocked() {
	if h.holding && h.answered && h.taken >= h.proved && !h.summarized {
		h.summarized = true
		h.logCountsLocked()
	}
}

func (h *earlyStderr) logCountsLocked() {
	if h.bytes > 0 {
		msg := earlyStderrMsg
		if !h.unexpected && !h.midLine {
			msg = startNoticesMsg
		}
		slog.Info(msg, "source", "kiro_cli_stderr", "generation", h.generation,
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
