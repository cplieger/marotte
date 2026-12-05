package bridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cplieger/marotte/internal/kascap"
	"github.com/cplieger/marotte/internal/kasnode"
	"github.com/cplieger/marotte/internal/kirorelease"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/nodeopts"
	"github.com/cplieger/marotte/internal/procgroup"
	"golang.org/x/sys/unix"
)

const bridgeGroupGrace = 2 * time.Second

// stdinEOFGrace is how long a kiro-cli process whose stdin was closed gets to exit before it is signalled. On EOF KAS
// answers what it still owes for up to 2 s, finishes its session teardown (SessionEnd hooks and the lease release
// inside it) within 4.5 s of the close and exits 0; kiro-cli acp kills an engine still running about 5 s after EOF.
// 6 s covers both. A var for tests.
var stdinEOFGrace = 6 * time.Second

// bridgeTeardownGrace is how long a SIGTERMed tree gets before SIGKILL: after a SIGTERM kiro-cli ends its node engine
// in about 0.6 s, and nothing of KAS runs after that. A var for tests.
var bridgeTeardownGrace = 2 * time.Second

// StopCeiling is the longest Stop waits on the kiro-cli process before it sends SIGKILL.
func StopCeiling() time.Duration { return stdinEOFGrace + bridgeTeardownGrace }

// waitStatus renders cmd.Wait's error for a log line. nil is a clean exit(0), itself the anomaly for a relay that
// should outlive its sessions.
func waitStatus(err error) string {
	if err == nil {
		return "exit status 0"
	}
	return err.Error()
}

// sidecarExitOf renders the reaped process's own status as "exit_code=N" or "signal=NAME", or "" when unknown.
func sidecarExitOf(state *os.ProcessState) string {
	if state == nil {
		return ""
	}
	if ws, ok := state.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return "signal=" + ws.Signal().String()
	}
	return fmt.Sprintf("exit_code=%d", state.ExitCode())
}

// deathSignalOf is the signal state's process died of, or caught and exited 128+N for, the shell convention kiro-cli
// follows; 0 for any other end.
func deathSignalOf(state *os.ProcessState) syscall.Signal {
	if state == nil {
		return 0
	}
	if ws, ok := state.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return ws.Signal()
	}
	if code := state.ExitCode(); code > 128 && code <= 128+64 {
		return syscall.Signal(code - 128)
	}
	return 0
}

// reapProcess reaps the kiro-cli process's group, then the node engine's: a head-only kill leaves the kiro-cli process
// and its node child alive (procgroup.Kill), and the node engine leads its own group (sweepEngineGroups). When closed
// says teardown closed its stdin, a process that had not ended itself gets stdinEOFGrace to exit on that EOF; only one
// still alive after it does the SIGTERM do real work. pgid and owns are GroupOf's answer and endedItself is
// endedOnItsOwn's, both from before the stdin close.
func (e *Engine) reapProcess(pgid int, owns, endedItself, closed bool) {
	if closed && !endedItself {
		awaitExit(e.cmd.Process.Pid, stdinEOFGrace)
	}
	e.signalTree(pgid, owns)
	// Wait releases the process entry, so restarts leak no zombies.
	waitErr := e.cmd.Wait()
	e.mu.Lock()
	e.sidecarExit = sidecarExitOf(e.cmd.ProcessState)
	if endedItself {
		e.sidecarSignal = deathSignalOf(e.cmd.ProcessState)
	}
	status := e.sidecarExit
	e.mu.Unlock()
	e.earlyStderr.reapedWith(status, endedItself)
	e.closeStderrAfter(stderrDrainGrace)
	if endedItself {
		// The wait status is the only record of why.
		slog.Warn("kiro-cli ended on its own", "generation", e.generation, "wait", waitStatus(waitErr))
	} else {
		slog.Debug("kiro-cli reaped", "generation", e.generation, "wait", waitStatus(waitErr))
	}
	// A reaped head does not prove the tree went, and a surviving acp-server holds KAS's workflow lease against resumes.
	if owns && !procgroup.WaitGone(pgid, bridgeGroupGrace) {
		slog.Error("the engine's process group outlived it; it still holds any workflow lease it owned",
			"generation", e.generation, "pgid", pgid, "grace_ms", bridgeGroupGrace.Milliseconds())
	}
	e.sweepEngineGroups()
}

// signalTree SIGTERMs the kiro-cli process's group, then SIGKILLs it once bridgeTeardownGrace passes with the group
// still alive, or at once when owns says there is no group of its own to wait on.
func (e *Engine) signalTree(pgid int, owns bool) {
	termErr := procgroup.Kill(e.cmd.Process, syscall.SIGTERM)
	gone := procgroup.AlreadyGone(termErr)
	if termErr != nil && !gone {
		slog.Error("signal kiro-cli", "generation", e.generation, "error", termErr)
	}
	if gone || (owns && procgroup.WaitGone(pgid, bridgeTeardownGrace)) {
		return
	}
	if killErr := procgroup.Kill(e.cmd.Process, syscall.SIGKILL); killErr != nil && !procgroup.AlreadyGone(killErr) {
		slog.Error("kill kiro-cli", "generation", e.generation, "error", killErr)
	}
	if owns {
		slog.Warn("kiro-cli did not exit within the teardown grace; killed",
			"generation", e.generation, "grace_ms", bridgeTeardownGrace.Milliseconds())
	}
}

// exitSettle bounds the wait for a kiro-cli process whose stdout reached EOF to become waitable: the kernel closes an
// exiting process's files before it marks the exit, so a probe right after the EOF can fall in between.
const exitSettle = 100 * time.Millisecond

// endedOnItsOwn reports whether the kiro-cli process exited before marotte closed its stdin or signalled it. It must
// run before the stdin close, on which kiro-cli exits. A nil lifecycleCtx means no cmd.Cancel was installed.
func (e *Engine) endedOnItsOwn() bool {
	if e.lifecycleCtx != nil && e.lifecycleCtx.Err() != nil {
		return false
	}
	pid := e.cmd.Process.Pid
	e.mu.Lock()
	sawEOF := e.exitReason == ExitEnded
	e.mu.Unlock()
	if !sawEOF {
		return exitedUnreaped(pid)
	}
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	settled := time.After(exitSettle)
	for !exitedUnreaped(pid) {
		select {
		case <-settled:
			return false
		case <-tick.C:
		}
	}
	return true
}

// exitedUnreaped reports whether pid has exited, without reaping it: cmd.Wait stays the one reap, after the reads end
// (os/exec StdoutPipe).
func exitedUnreaped(pid int) bool {
	var info unix.Siginfo
	err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOHANG|unix.WNOWAIT, nil)
	return err == nil && info.Signo == int32(unix.SIGCHLD)
}

// awaitExit polls exitedUnreaped until pid has exited or d has passed.
func awaitExit(pid int, d time.Duration) {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(d)
	defer deadline.Stop()
	for !exitedUnreaped(pid) {
		select {
		case <-deadline.C:
			return
		case <-tick.C:
		}
	}
}

// noteEngineGroups adds the groups below the kiro-cli process to engineGroups. kiro-cli's node engine leads its own
// group, which its stdio MCP servers join, so the kiro-cli process's group kill misses them. It runs after initialize
// and again in teardown before the stdin close: once the kiro-cli process exits they are init's, and no walk finds them.
func (e *Engine) noteEngineGroups() {
	if e.cmd == nil || e.cmd.Process == nil {
		return
	}
	found := procgroup.GroupsBelow(e.cmd.Process.Pid)
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, g := range found {
		// The newer stamp wins: an id found again may now name a later group below the kiro-cli process.
		if i := slices.IndexFunc(e.engineGroups, func(n procgroup.Group) bool { return n.ID == g.ID }); i >= 0 {
			e.engineGroups[i] = g
		} else {
			e.engineGroups = append(e.engineGroups, g)
		}
	}
}

// sweepEngineGroups gives each noted group bridgeGroupGrace to empty after the kiro-cli process's, then kills what is
// left: an MCP server that ignores stdin EOF outlives an abrupt engine death, and tini reaps zombies but signals no
// live orphan.
func (e *Engine) sweepEngineGroups() {
	e.mu.Lock()
	groups := slices.Clone(e.engineGroups)
	e.mu.Unlock()
	for _, g := range groups {
		// A stale id's members are a later group's, so neither its wait nor its refusal is ours.
		if g.Stale() || procgroup.WaitGone(g.ID, bridgeGroupGrace) {
			continue
		}
		survivors := procgroup.LiveMembers(g.ID)
		if err := procgroup.KillGroup(g, syscall.SIGKILL); err != nil {
			// A group that emptied since the wait is refused or ESRCH, and that is the outcome wanted.
			if !g.Stale() && procgroup.LiveMembers(g.ID) > 0 {
				slog.Error("kill kiro-cli engine group", "generation", e.generation, "pgid", g.ID, "error", err)
			}
			continue
		}
		slog.Warn("killed MCP and engine survivors after the engine ended",
			"generation", e.generation, "pgid", g.ID, "count", survivors, "grace_ms", bridgeGroupGrace.Milliseconds())
		if !procgroup.WaitGone(g.ID, bridgeGroupGrace) {
			slog.Error("the engine's process group outlived it; it still holds any workflow lease it owned",
				"generation", e.generation, "pgid", g.ID, "grace_ms", bridgeGroupGrace.Milliseconds())
		}
	}
}

// Stop ends the engine: it closes stdin, reaps the process tree, fails every pending request and closes every lane.
// Safe to call repeatedly and concurrently with an exit the engine caused itself; it returns once Done is closed.
func (e *Engine) Stop() {
	e.recordExit(ExitStopped)
	e.teardown()
	<-e.done
}

// recordExit keeps the first engine-scoped evidence; a later one does not relabel the end.
func (e *Engine) recordExit(reason exitReason) {
	e.mu.Lock()
	if e.exitReason == "" {
		e.exitReason = reason
	}
	e.mu.Unlock()
}

// fail records reason and starts the teardown off the caller's goroutine: the caller may hold writeMu, which the exit
// path waits on.
func (e *Engine) fail(reason exitReason) {
	e.recordExit(reason)
	go e.teardown()
}

// teardown is the one end of the engine. With a read loop running, the reap closes stdout and the loop runs the exit
// path; without one, teardown runs it itself.
func (e *Engine) teardown() {
	e.stopOnce.Do(func() {
		close(e.stopping)
		e.dropMemoryGauges()
		started := e.cmd != nil && e.cmd.Process != nil
		endedItself := started && e.endedOnItsOwn()
		var pgid int
		var owns bool
		if started {
			// Before the stdin close: on EOF the node engine exits and kiro-cli follows it, after which the node group
			// is init's and no walk finds it (procgroup.GroupOf).
			pgid, owns = procgroup.GroupOf(e.cmd.Process)
			e.noteEngineGroups()
		}
		closed := false
		if p := e.stdin.Load(); p != nil {
			e.stdinClosed.Store(true)
			_ = p.w.Close()
			closed = true
		}
		if started {
			e.reapProcess(pgid, owns, endedItself, closed)
		}
		if !e.readLoopStarted.Load() {
			e.exitPath()
		}
		<-e.exited
		close(e.done)
	})
}

// localeEnvVar is the locale variable every child of the engine inherits. Twin of internal/agent's termLocaleEnvVar,
// which cannot import this package; change both.
const localeEnvVar = "LANG"

// localeEnv pins the text encoding of everything kiro-cli spawns. The image has no locales package, so an unset LANG
// is glibc's C locale and git octal-escapes non-ASCII paths. C.UTF-8 is built in.
func localeEnv() []string {
	return []string{localeEnvVar + "=C.UTF-8"}
}

// toolkitTelemetryEnvVar is read by kiro-cli's Rust binary, not KAS, so it has no kascap row (the environment census
// admits only variables the KAS bundle reads). Set to any value, it skips the legacy toolkit telemetry client.
const toolkitTelemetryEnvVar = "KIRO_DISABLE_TOOLKIT_TELEMETRY"

func isToolkitTelemetryEnv(kv string) bool { return strings.HasPrefix(kv, toolkitTelemetryEnvVar+"=") }

// toolkitTelemetryEnv follows the telemetryEnabled row: off sets the variable, on leaves it unset, kiro-cli's default.
func toolkitTelemetryEnv(disable bool) []string {
	if !disable {
		return nil
	}
	return []string{toolkitTelemetryEnvVar + "=1"}
}

// kasLogLevelEnvVar is read by KAS at each log call (unknown values mean info) and by kiro-cli's Rust binary. Bridge
// spawn state, not a kascap row: the environment census admits only KIRO_FEATURE_* and KIRO_DISABLE_* names.
const kasLogLevelEnvVar = "KIRO_LOG_LEVEL"

func isKASLogLevelEnv(kv string) bool { return strings.HasPrefix(kv, kasLogLevelEnvVar+"=") }

// kasLogLevelEnv follows the Debug logs setting: on spawns KAS at debug, off leaves kiro-cli's default, info.
func kasLogLevelEnv(debug bool) []string {
	if !debug {
		return nil
	}
	return []string{kasLogLevelEnvVar + "=debug"}
}

const nodeOptionsVar = "NODE_OPTIONS"

// nodeOptionsRefusal refuses the start over a NODE_OPTIONS value Node would refuse too: Node's own refusal, on
// kiro-cli's stderr, quotes the option.
func nodeOptionsRefusal(err error) error {
	return fmt.Errorf("the engine cannot start because %s is malformed (%w); fix the variable", nodeOptionsVar, err)
}

// withHeapLimit rewrites env's NODE_OPTIONS to carry mib (nodeopts.WithHeapLimit). A malformed inherited value refuses
// the start (nodeOptionsRefusal). mib 0 returns env unchanged.
func withHeapLimit(env []string, mib int) ([]string, error) {
	if mib == 0 {
		return env, nil
	}
	composed, err := nodeopts.WithHeapLimit(nodeOptionsOf(env), mib)
	if err != nil {
		return nil, nodeOptionsRefusal(err)
	}
	out := slices.DeleteFunc(slices.Clone(env), func(kv string) bool { return strings.HasPrefix(kv, nodeOptionsVar+"=") })
	return append(out, nodeOptionsVar+"="+composed), nil
}

// heapLimitEnv applies mib to the engine's node. With the launcher (nodeArgs non-nil) the limit goes on node's argv
// through kasnode.HeapLimitVar, so the programs the agent runs, which inherit NODE_OPTIONS, keep their own heap.
// Without it kiro-cli starts node itself, and NODE_OPTIONS is the only way in; so too when NODE_OPTIONS carries a
// heap percentage, which V8 ranks above any size flag. A malformed NODE_OPTIONS refuses the start whatever mib is.
func heapLimitEnv(env, nodeArgs []string, mib int) (outEnv, outArgs []string, err error) {
	pct, pctErr := nodeopts.SetsHeapPercentage(nodeOptionsOf(env))
	if pctErr != nil {
		return nil, nil, nodeOptionsRefusal(pctErr)
	}
	if mib == 0 {
		return env, nodeArgs, nil
	}
	if nodeArgs != nil && !pct {
		return append(env, kasnode.HeapLimitVar+"="+strconv.Itoa(mib)), append(nodeArgs, kasnode.HeapLimitArg(mib)), nil
	}
	outEnv, err = withHeapLimit(env, mib)
	return outEnv, nodeArgs, err
}

// buildACPArgs assembles the engine's argv: the v3 engine, then the sign-in backend's declared arguments, once. The
// operator's flags follow (startProcess), and refuseReason keeps an auth flag out of them.
func buildACPArgs(authArgs []string) []string {
	return append([]string{"acp", "--agent-engine", marotte.AgentEngineV3}, authArgs...)
}

func (e *Engine) startProcess() error {
	if e.cliPath == "" {
		// No active version: the first install is running or failed with no fallback. The client shows this message;
		// /healthz carries the same verdict.
		return errors.New("kiro-cli is not available yet: the pinned version is still installing or its install failed (see /healthz)")
	}
	// Operator flags follow the derived ones, so they are initial values: kiro-cli takes the last spelling. Filtered in
	// acp_args.go.
	args := append(buildACPArgs(e.authArgs), e.extraArgs...)
	// Stop owns teardown; lifecycleCtx (the runtime's shutdown context) is the backstop if Stop races or panics. Start
	// refuses a nil Lifetime.
	e.cmd = exec.CommandContext(e.lifecycleCtx, e.cliPath, args...) //nolint:gosec // G204: binary path from the install manager, never user input
	// Own session, so a hook or MCP server the engine runs reads an id that never names marotte's; its leader also
	// leads its group, which teardown reclaims (procgroup.Kill), since closing stdin alone does not reclaim it.
	e.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	env, err := e.processEnv()
	if err != nil {
		return err
	}
	e.cmd.Env = env
	e.stderrRedactor = newOperandRedactor(e.extraArgs, nodeOptionsOf(env))
	// Backstop when lifecycleCtx ends before Stop: the same staged stop Stop runs, recorded as one marotte asked for.
	// fail tears down on its own goroutine, so os/exec's watcher never blocks on it.
	e.cmd.Cancel = func() error {
		e.fail(ExitStopped)
		return nil
	}
	// os/exec's own SIGKILL must not land inside the stop's EOF window.
	e.cmd.WaitDelay = StopCeiling()
	stdin, err := e.cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("stdin pipe: %w", err)
	}
	stdoutPipe, err := e.cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return fmt.Errorf("stdout pipe: %w", err)
	}
	// Not StderrPipe: Wait closes that under the reader, losing what a writer that outlives kiro-cli still sends.
	stderrPipe, stderrWrite, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdoutPipe.Close()
		return fmt.Errorf("stderr pipe: %w", err)
	}
	e.cmd.Stderr = stderrWrite
	// A frameReader, because an oversize frame must be survivable (bridge_frame.go).
	e.stdout = newFrameReader(bufio.NewReaderSize(stdoutPipe, stdoutBufSize))
	startErr := e.cmd.Start()
	_ = stderrWrite.Close()
	if startErr != nil {
		_ = stdin.Close()
		_ = stdoutPipe.Close()
		_ = stderrPipe.Close()
		return fmt.Errorf("start kiro-cli acp: %w", startErr)
	}
	// Published only once Start returned: a failed write starts a teardown that reads cmd.Process, which Start writes.
	e.stdin.Store(&stdinPipe{w: stdin})
	e.mu.Lock()
	e.startedAt = time.Now()
	e.stderrPipe = stderrPipe
	e.mu.Unlock()
	e.earlyStderr.hold(stderrPipe)
	go func() {
		e.forwardStderr(stderrPipe)
		_ = stderrPipe.Close()
	}()
	e.readLoopStarted.Store(true)
	go e.readLoop()
	return nil
}

// processEnv builds the engine's environment. Always set: a nil Env inherits the parent implicitly, which would
// bypass the credential screen. err refuses the start (withHeapLimit).
func (e *Engine) processEnv() ([]string, error) {
	env, dropped := screenBridgeEnv(os.Environ(), e.extraEnv, e.envAllow)
	// A setting decides these even when it withholds them (kascap.OwnsEnv), so no inherited value survives.
	env = slices.DeleteFunc(env, func(kv string) bool {
		return kascap.OwnsEnv(kv) || isToolkitTelemetryEnv(kv) || isKASLogLevelEnv(kv)
	})
	env = append(env, kascap.ChildEnv(&e.spawn)...)
	env = append(env, toolkitTelemetryEnv(e.spawn.DisableTelemetry)...)
	env = append(env, kasLogLevelEnv(e.debugLogs)...)
	// After the screen and the door: os/exec keeps a key's last value.
	env = kirorelease.SpawnEnv(append(env, localeEnv()...))
	env, e.nodeArgs = e.withKASNodeLauncher(env)
	var err error
	env, e.nodeArgs, err = heapLimitEnv(env, e.nodeArgs, e.heapMiB)
	if err != nil {
		return nil, err
	}
	if len(dropped) > 0 {
		// Names only: the values are the credentials.
		slog.Warn("dropped credential-shaped variables from the kiro-cli process; agent shell commands still inherit them",
			"variables", strings.Join(dropped, ","),
			"hint", "keep credentials out of the server environment, or allow the name via "+EnvAllowVar)
	}
	return env, nil
}

// The stderr lines that name an engine end's cause; the node child writes to the kiro-cli process's stderr pipe.
const (
	jsHeapOOMLine         = "JavaScript heap out of memory"
	relayWriteTimeoutLine = "timed out writing to the v3 engine's stdin"
)

// stderrReadSize is one read from kiro-cli's stderr pipe; the hold counts raw bytes per read.
const stderrReadSize = 32 * 1024

// stderrDrainGrace is how long the stderr reader may go on after the reap: a process kiro-cli started outside its
// group can hold the pipe open for good.
const stderrDrainGrace = 2 * time.Second

// closeStderrAfter closes the stderr pipe once grace passes, ending a reader still waiting on a writer that outlived
// kiro-cli; a reader that already ended closed it itself.
func (e *Engine) closeStderrAfter(grace time.Duration) {
	e.mu.Lock()
	pipe := e.stderrPipe
	e.mu.Unlock()
	if pipe != nil {
		time.AfterFunc(grace, func() { _ = pipe.Close() })
	}
}

// forwardStderr drains kiro-cli's stderr line by line into slog at the classified level with a source field, so crash
// traces keep their level and kiro-cli cannot forge slog-shaped JSON into marotte's stderr. It also flags the two lines
// the engine-exit record names; what kiro-cli wrote before initialize is counted, never logged (earlyStderr). The
// goroutine ends at the pipe's end, on a read error, or when closeStderrAfter closes the pipe.
func (e *Engine) forwardStderr(r io.Reader) {
	defer e.earlyStderr.exited()
	var held stderrLines
	kept := stderrLines{redact: e.stderrRedactor}
	buf := make([]byte, stderrReadSize)
	for {
		n, err := r.Read(buf)
		heldPart, keptPart := e.earlyStderr.split(buf[:n])
		held.feed(heldPart, e.flagStderrLine)
		kept.feed(keptPart, e.forwardStderrLine)
		if e.earlyStderr.releaseDue() {
			e.settleHold(r, buf, &held)
		}
		if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			held.flush(e.flagStderrLine)
			kept.flush(e.forwardStderrLine)
			return
		}
	}
}

// settleHold ends the hold at initialize's answer. kiro-cli wrote its pre-answer text before the answer marotte read,
// so what the pipe holds unread now is pre-answer text too, and is dropped with the held count.
func (e *Engine) settleHold(r io.Reader, buf []byte, held *stderrLines) {
	h := &e.earlyStderr
	if err := h.pipe.SetReadDeadline(time.Time{}); err != nil {
		h.stayHeld()
		return
	}
	n, ok := h.unread()
	if !ok {
		h.stayHeld()
		return
	}
	for n > 0 {
		k, err := r.Read(buf[:min(n, len(buf))])
		h.count(buf[:k])
		held.feed(buf[:k], e.flagStderrLine)
		n -= k
		if err != nil {
			break
		}
	}
	held.flush(e.flagStderrLine)
	h.endHold()
}

func (e *Engine) flagStderrLine(line string) {
	if strings.Contains(line, jsHeapOOMLine) {
		e.jsHeapOOM.Store(true)
	}
	if strings.Contains(line, relayWriteTimeoutLine) {
		e.relayWriteTimeout.Store(true)
	}
}

func (e *Engine) forwardStderrLine(line string) {
	e.flagStderrLine(line)
	logStderrLine(e.lifecycleCtx, classifyStderrLevel(line), line)
}

func logStderrLine(ctx context.Context, level slog.Level, line string) {
	slog.Log(ctx, level, "kiro-cli stderr", "source", "kiro_cli_stderr", "line", line)
}

const stderrTruncationMarker = "... [truncated]"

// stderrLines assembles a byte stream into LF or CRLF terminated lines of at most stderrLineCap bytes; a longer line
// keeps its head and ends in stderrTruncationMarker. redact runs before the cut, and the cut drops an operand's head.
type stderrLines struct {
	redact    *operandRedactor
	buf       []byte
	truncated bool
}

func (s *stderrLines) feed(b []byte, emit func(string)) {
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			s.add(b)
			return
		}
		s.add(b[:i])
		s.end(emit)
		b = b[i+1:]
	}
}

func (s *stderrLines) add(p []byte) {
	if room := stderrLineCap - len(s.buf); len(p) > room {
		p = p[:room]
		s.truncated = true
	}
	s.buf = append(s.buf, p...)
}

func (s *stderrLines) end(emit func(string)) {
	line := s.redact.apply(bytes.TrimSuffix(s.buf, []byte{'\r'}))
	if s.truncated {
		head := s.redact.trimCutOperand(line[:min(len(line), stderrLineCap-len(stderrTruncationMarker))])
		line = append(slices.Clip(head), stderrTruncationMarker...)
	}
	emit(string(line))
	s.buf, s.truncated = s.buf[:0], false
}

// flush emits an unterminated last line.
func (s *stderrLines) flush(emit func(string)) {
	if len(s.buf) > 0 || s.truncated {
		s.end(emit)
	}
}

var jsonLevelMap = map[string]slog.Level{
	"ERROR":   slog.LevelError,
	"WARN":    slog.LevelWarn,
	"WARNING": slog.LevelWarn,
	"DEBUG":   slog.LevelDebug,
}

type stderrKeywordRule struct {
	Keyword string
	Level   slog.Level
}

// First match wins.
var stderrKeywordRules = []stderrKeywordRule{
	{"panic", slog.LevelError},
	{"fatal", slog.LevelError},
	{"error", slog.LevelError},
	{"warn", slog.LevelWarn},
}

func classifyStderrLevel(line string) slog.Level {
	// A structured line with a "level" field.
	if line != "" && line[0] == '{' {
		var structured struct {
			Level string `json:"level"`
		}
		if json.Unmarshal([]byte(line), &structured) == nil && structured.Level != "" {
			if lvl, ok := jsonLevelMap[strings.ToUpper(structured.Level)]; ok {
				return lvl
			}
			return slog.LevelInfo
		}
	}
	if isNodeProcessWarning(line) {
		return slog.LevelWarn
	}
	// Word-boundary matching for unstructured lines.
	low := strings.ToLower(line)
	for _, rule := range stderrKeywordRules {
		if matchesKeyword(low, rule.Keyword) {
			return rule.Level
		}
	}
	return slog.LevelInfo
}

// isNodeProcessWarning reports a Node.js process warning, "(node:PID) [CODE] NameWarning: message" with the code
// optional, which KAS relays under its own bracket tag, [ERROR] included, because Node writes it to stderr.
func isNodeProcessWarning(line string) bool {
	rest := line
	if strings.HasPrefix(rest, "[") {
		_, afterTag, ok := strings.Cut(rest, "] ")
		if !ok {
			return false
		}
		rest = afterTag
	}
	rest, ok := strings.CutPrefix(rest, "(node:")
	if !ok {
		return false
	}
	pid, rest, ok := strings.Cut(rest, ") ")
	if !ok || pid == "" || strings.Trim(pid, "0123456789") != "" {
		return false
	}
	if strings.HasPrefix(rest, "[") {
		if _, rest, ok = strings.Cut(rest, "] "); !ok {
			return false
		}
	}
	name, _, ok := strings.Cut(rest, ": ")
	return ok && strings.HasSuffix(name, "Warning") && !strings.Contains(name, " ")
}

// matchesKeyword reports whether keyword appears at a word boundary followed by a colon, bracket or separator, so
// substrings like "errors" do not match.
func matchesKeyword(low, keyword string) bool {
	idx := 0
	for {
		pos := strings.Index(low[idx:], keyword)
		if pos < 0 {
			return false
		}
		pos += idx
		if pos > 0 && low[pos-1] >= 'a' && low[pos-1] <= 'z' {
			idx = pos + len(keyword)
			continue
		}
		end := pos + len(keyword)
		if end >= len(low) {
			return true
		}
		ch := low[end]
		if ch == ':' || ch == '[' || ch == ']' || ch == ' ' || ch == '=' {
			return true
		}
		idx = end
	}
}
