// Package bridge runs the one kiro-cli ACP engine process and the ACP sessions on it. The Engine owns the process,
// its pipe, its read loop and its write lock; a Session is one ACP session's handle and has no way to stop the
// process. Frames reach per-consumer lanes: a session's own by sessionId, the rest through a Router, else the engine
// lane.
package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/cplieger/marotte/internal/kascap"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/procgroup"
	"github.com/cplieger/marotte/internal/version"
)

// scannerLineCap is the per-frame cap on the engine's stdout: a full fsWriteCap (4 MiB) payload plus worst-case
// escaping. A larger frame is drained and dropped (bridge_frame.go).
const scannerLineCap = 16 << 20

// stdoutBufSize is the ReadSlice window, not the frame cap: a larger frame is assembled across ErrBufferFull reads.
const stdoutBufSize = 64 * 1024

// stderrLineCap bounds how much of one kiro-cli stderr line is classified; a longer one is drained through its newline
// so later lines still reach the log.
const stderrLineCap = 64 * 1024

// Aliases, so errors.Is holds at the call sites.
var (
	errBridgeExited     = marotte.ErrBridgeExited
	errBridgeNotStarted = marotte.ErrBridgeNotStarted
)

// ACP RPC method names, re-exported for package-local use; marotte/methods.go is canonical.
const (
	methodInitialize   = marotte.MethodInitialize
	methodSessionNew   = marotte.MethodSessionNew
	methodSessionLoad  = marotte.MethodSessionLoad
	methodSessionClose = marotte.MethodSessionClose
)

// KAS ignores, rather than rejects, a block one level off.
const metaKeyKiro = "kiro"

// kasLogging is initialize's agentCapabilities._meta.kiro.logging block, the one part of the advertisement marotte reads.
type kasLogging struct {
	LogDir string `json:"logDir"`
}

// stdinPipe wraps the process's write end so Engine.stdin is one atomically published word.
type stdinPipe struct{ w io.WriteCloser }

// exitReason is the engine-scoped evidence that ended an engine. Only these end it; a session's errors never do.
type exitReason string

const (
	// ExitEnded means stdout reached EOF without marotte asking, so the process ended itself.
	ExitEnded exitReason = "ended"
	// exitReadError means reading stdout failed.
	exitReadError exitReason = "read_error"
	// ExitStdinStalled means a write chunk was reaped by its stallWatch: no bytes in a writeStall window that saw no
	// engine CPU or a frame, or no bytes in writeStallCeiling.
	ExitStdinStalled exitReason = "stdin_stalled"
	// exitWriteFailed means a write to stdin failed or was short, so the frames after it cannot be read.
	exitWriteFailed exitReason = "write_failed"
	// ExitParseBreaker means too many consecutive frames failed to parse.
	ExitParseBreaker exitReason = "parse_breaker"
	// exitDrainExhausted means one frame never terminated within the drain budget.
	exitDrainExhausted exitReason = "drain_exhausted"
	// ExitLaneOverflow means the engine lane's notification backlog reached its hard cap.
	ExitLaneOverflow exitReason = "lane_overflow"
	// ExitStopped means marotte called Stop.
	ExitStopped exitReason = "stopped"
)

// ExitInfo describes an engine's end. OnExit receives it before the process is reaped, so SidecarExit is filled in
// only by Exit, after Done.
type ExitInfo struct {
	Reason exitReason
	// SidecarExit is the kiro-cli acp process's own status ("exit_code=N" or "signal=NAME"). A node child's exit code
	// passes through; a node child killed by a signal shows as exit_code=1, the code the relay's own errors exit with.
	SidecarExit string
	// StderrCause is the cause kiro-cli's last stderrWindow stderr lines name, "" for none (stderrCausePriority).
	StderrCause stderrCause
	// SidecarSignal is the signal that ended the kiro-cli process before marotte signalled it, from a signalled wait
	// status or the 128+N exit kiro-cli makes of a signal it catches (SIGTERM is 143); 0 when none did.
	SidecarSignal syscall.Signal
	Uptime        time.Duration
	// RSSPeakMiB is the node engine's highest sampled resident set high-water mark (VmHWM), 0 when never sampled.
	RSSPeakMiB int
	// HeapLimitMiB is the engine's effective JavaScript heap limit, 0 when unknown.
	HeapLimitMiB int
}

// DetachedSession is a session lane the engine cut loose because its consumer stopped reading: Requests are the
// requests it held, oldest first, each still owed exactly one answer; DroppedNotifications counts what was dropped.
type DetachedSession struct {
	SessionID            marotte.SessionID
	Requests             []*marotte.RPCResponse
	DroppedNotifications int
}

// Engine is the one kiro-cli ACP process. Safe for concurrent use; every write serializes on writeMu.
type Engine struct {
	startedAt time.Time
	// lifecycleCtx bounds the process: EngineOpts.Lifetime, required by Start. Never a request or turn context.
	lifecycleCtx context.Context
	router       Router
	cmd          *exec.Cmd
	pending      map[int64]*pendingEntry
	reapSession  func(marotte.SessionID)
	// contentCollection is EngineOpts.ContentCollection, immutable after Start. contentCollectionMu spans a resolve and
	// its notification, so KAS always ends on the newest resolution.
	contentCollection func(context.Context) (marotte.ContentCollection, bool)
	// stdin is the process's write end, published atomically: startProcess assigns it, writeFrame writes, teardown and
	// cmd.Cancel close it, on different goroutines.
	stdin      atomic.Pointer[stdinPipe]
	kasLog     atomic.Pointer[kasLogging]
	stdout     *frameReader
	onDetach   func(DetachedSession)
	engineLane *lane
	background func(func()) bool
	// cpuTicks is the engine's CPU-progress probe (engineCPU); a field so a test can stub it.
	cpuTicks func() (ticks uint64, ok bool)
	sessions map[marotte.SessionID]*Session
	// closedIDs is a ring of the sessions marotte let go of last, for Closed; lanesMu guards it and closedNext.
	closedIDs  [closedKept]marotte.SessionID
	closedNext int
	// envAllow re-permits names the credential screen would drop (kirorelease.ScreenEnv).
	envAllow map[string]struct{}
	// done closes once the engine has ended: lanes closed, pending failed, process reaped. stopping closes at the
	// first teardown; exited closes when the exit path finished.
	done     chan struct{}
	stopping chan struct{}
	exited   chan struct{}
	// stderrDrained closes when forwardStderr returns, so the reap can wait for the pipe's last lines.
	stderrDrained chan struct{}
	onExit        func(ExitInfo)
	// stderrPipe is the read end of kiro-cli's stderr, which marotte owns through the final drain. Guarded by mu.
	stderrPipe  *os.File
	sidecarExit string
	// stderrTail is the record ExitInfo's stderr fields come from. Guarded by mu.
	stderrTail stderrTail
	// exitReason is the first engine-scoped evidence recorded. Guarded by mu.
	exitReason exitReason
	workDir    string
	cliPath    string
	// stateDir is EngineOpts.StateDir, where the launcher keeps Node's compile cache.
	stateDir   string
	agentShell string
	extraArgs  []string
	authArgs   []string
	// extraEnv is appended to the engine's environment so the active install directory leads PATH. Empty leaves the
	// screened inherited env.
	extraEnv []string
	// nodeArgs are the node flags the launcher puts on the agent server's argv (withKASNodeLauncher), nil without it;
	// the flags leave once the launcher reports it ran node without them (noteLauncherFallback). Guarded by mu once
	// the process starts.
	nodeArgs []string
	// onThroughputOff is WithThroughputHook's.
	onThroughputOff func(marotte.ThroughputOff)
	// startIgnoreFiles and startTerminalTimeoutMs are what Start left KAS holding (StartLive). Guarded by mu.
	startIgnoreFiles []string
	// engineGroups are the process groups below kiro-cli's own (noteEngineGroups). Guarded by mu.
	engineGroups []procgroup.Group
	spawn        kascap.EngineSpawn
	earlyStderr  earlyStderr
	// startTerminalTimeoutMs: see startIgnoreFiles.
	startTerminalTimeoutMs int
	nextID                 atomic.Int64
	// lastFrame is when readLoop last read a frame, in unix nanoseconds; 0 before the first.
	lastFrame atomic.Int64
	heapMiB   int
	// agentMemoryMiB is EngineOpts.AgentMemoryMiB.
	agentMemoryMiB int
	// rssPeakMiB and heapLimitMiB are the memory sampler's record for ExitInfo. Guarded by mu.
	rssPeakMiB   int
	heapLimitMiB int
	// sidecarSignal is ExitInfo.SidecarSignal. Guarded by mu.
	sidecarSignal syscall.Signal
	generation    uint64
	// initializeID is the id of the initialize request, whose reply ends the stderr hold.
	initializeID        atomic.Int64
	stopOnce            sync.Once
	exitOnce            sync.Once
	lanesMu             sync.Mutex
	writeMu             sync.Mutex
	pendingMu           sync.Mutex
	mu                  sync.Mutex
	contentCollectionMu sync.Mutex
	// readerExited is the exit path's fence, taking no lock: once set, writeFrame (which loads it under writeMu)
	// writes nothing.
	readerExited atomic.Bool
	// stdinClosed is set by teardown just before it closes stdin: a frame written in the EOF window would hit the
	// closed pipe and log a false write failure.
	stdinClosed     atomic.Bool
	readLoopStarted atomic.Bool
	// contentCollectionApplied is the value KAS last took, at initialize or by notification; contentCollectionKnown is
	// false until initialize lands and again after a notification fails, which may or may not have reached KAS.
	// Guarded by mu.
	contentCollectionApplied marotte.ContentCollection
	contentCollectionKnown   bool
	debugLogs                bool
	highThroughput           bool
	// untrusted is EngineOpts.Untrusted.
	untrusted bool
}

// Option configures an Engine at construction time.
type Option func(*Engine)

// WithEnv appends environment variables to the engine's process, to put the active install directory first on PATH.
func WithEnv(env []string) Option { return func(e *Engine) { e.extraEnv = env } }

// WithEnvAllow re-permits credential-shaped names the inherit screen would drop (kirorelease.ParseEnvAllowlist).
func WithEnvAllow(allowed map[string]struct{}) Option {
	return func(e *Engine) { e.envAllow = allowed }
}

// WithRouter places the frames no session lane claims. Without one they all reach the engine lane.
func WithRouter(r Router) Option { return func(e *Engine) { e.router = r } }

// WithExitHook runs fn synchronously in the exit path, before any pending request fails or any lane closes, so a
// snapshot of what was running sees nothing the end changed. fn must not block.
func WithExitHook(fn func(ExitInfo)) Option { return func(e *Engine) { e.onExit = fn } }

// WithDetachHandler receives each session lane cut loose for overflow; the handler answers its requests once and
// closes the session.
func WithDetachHandler(fn func(DetachedSession)) Option { return func(e *Engine) { e.onDetach = fn } }

// WithThroughputHook is called with why the engine runs without the high throughput optimizations its setting asks
// for, at most once per engine and possibly on the stderr reader's goroutine.
func WithThroughputHook(fn func(marotte.ThroughputOff)) Option {
	return func(e *Engine) { e.onThroughputOff = fn }
}

// WithGeneration labels this engine's log lines with the owner's spawn count.
func WithGeneration(gen uint64) Option { return func(e *Engine) { e.generation = gen } }

// NewEngine returns an engine that runs `acp` on the kiro-cli at cliPath; call Start next. Its engine lane exists
// from here on, so a consumer can attach before Start writes initialize.
func NewEngine(cliPath, workDir string, opts ...Option) *Engine {
	e := &Engine{
		cliPath:    cliPath,
		workDir:    workDir,
		pending:    make(map[int64]*pendingEntry),
		sessions:   make(map[marotte.SessionID]*Session),
		engineLane: newLane(),
		done:       make(chan struct{}),
		stopping:   make(chan struct{}),
		exited:     make(chan struct{}),

		stderrDrained: make(chan struct{}),
	}
	e.cpuTicks = e.engineCPU
	for _, o := range opts {
		o(e)
	}
	return e
}

// EngineNotifCh yields the frames no session lane took, each stamped with its engine-lane position. It closes when
// the engine ends.
func (e *Engine) EngineNotifCh() <-chan marotte.Notification { return e.engineLane.out }

// Done closes once the engine has ended and its process is reaped.
func (e *Engine) Done() <-chan struct{} { return e.done }

// Exit describes the engine's end; complete once Done is closed.
func (e *Engine) Exit() ExitInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.exitInfoLocked()
}

func (e *Engine) exitInfoLocked() ExitInfo {
	info := ExitInfo{
		Reason:        e.exitReason,
		SidecarExit:   e.sidecarExit,
		SidecarSignal: e.sidecarSignal,
		RSSPeakMiB:    e.rssPeakMiB,
		HeapLimitMiB:  e.heapLimitMiB,
		StderrCause:   e.stderrTail.cause(),
	}
	if !e.startedAt.IsZero() {
		info.Uptime = time.Since(e.startedAt)
	}
	return info
}

// StartLive reports what Start left KAS holding of the two connection-scoped live settings: the ignore list its send
// delivered, nil when none was sent or the send failed, and the shell timeout initialize carried, or the one sent
// after it once that send landed.
func (e *Engine) StartLive() (ignoreFiles []string, terminalTimeoutMs int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.startIgnoreFiles, e.startTerminalTimeoutMs
}

// KASLogDir returns the log directory the backend advertised at initialize, or "".
func (e *Engine) KASLogDir() string {
	if p := e.kasLog.Load(); p != nil {
		return p.LogDir
	}
	return ""
}

// goBackground runs fn on the runtime's tracked goroutines when it has them; false means it drains and fn did not run.
func (e *Engine) goBackground(fn func()) bool {
	if e.background != nil {
		return e.background(fn)
	}
	go fn()
	return true
}

// A turn may run for hours, a handshake may not. A backstop, so not a setting; a var for tests. Sized for the first
// start after a version change, when KAS unpacks its runtime.
var handshakeBudget = 120 * time.Second

// replayBudget bounds a session/load: KAS streams the whole transcript before the load response, a length nothing
// here bounds. If a transcript outgrows it, add an activity-reset deadline in the frame reader, not a timer on the
// replay settle (load_projection.go).
var replayBudget = 300 * time.Second

// handshakeTimeout rewrites an expired budget into an actionable error and returns others unchanged. The raw
// `session/new: context deadline exceeded` hides that sending again is the whole recovery; errors.Is(err,
// context.DeadlineExceeded) still holds.
func handshakeTimeout(err error, phase string, budget time.Duration) error {
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("%s did not finish within %s. kiro-cli stopped answering. Send again to retry, and check /healthz if it keeps happening: %w",
		phase, budget, err)
}

// Start launches the engine process and initializes the connection; no session verb runs here. ctx bounds the
// handshake, capped by handshakeBudget (StallAware); o.Lifetime bounds the process and is required. On an error the
// caller owns the teardown: Stop, then wait on Done.
func (e *Engine) Start(ctx context.Context, o *marotte.EngineOpts) error {
	if o.Lifetime == nil {
		return errors.New("bridge: EngineOpts.Lifetime is required: it bounds the kiro-cli process, and every default for it is a process nothing can cancel")
	}
	e.lifecycleCtx = o.Lifetime
	e.background = o.Background
	e.reapSession = o.ReapSession
	e.contentCollection = o.ContentCollection
	e.extraArgs = o.ExtraArgs
	e.authArgs = o.AuthArgs
	e.untrusted = o.Untrusted
	e.heapMiB = o.HeapMiB
	e.agentMemoryMiB = o.AgentMemoryMiB
	e.debugLogs = o.DebugLogs
	e.highThroughput = o.HighThroughput
	e.stateDir = o.StateDir
	e.agentShell = o.AgentShell
	e.spawn = kascap.EngineSpawn{
		InfraSafety:              o.Features.InfraSafety,
		AutoRouting:              o.Features.AutoRouting,
		AutoDelegation:           o.Features.AutoDelegation,
		TerminalCommandTimeoutMs: o.Features.TerminalCommandTimeoutMs,
		SecretStorage:            o.SecretStorage,
		Knowledge:                o.Knowledge,
		SteeringReminders:        o.Features.SteeringReminders,
		CodeAnalysis:             o.Features.CodeAnalysis,
		CodeIntelligence:         o.Features.CodeIntelligence,
		CodeReview:               o.Features.CodeReview,
		DisableTelemetry:         o.DisableTelemetry,
		ModelFallback:            o.Features.ModelFallback,
		MessageDeliveryLimit:     o.Features.MessageDeliveryLimit,
		KnowledgeTuning:          o.Features.Knowledge,
	}
	if err := e.startProcess(); err != nil {
		return err
	}
	start := time.Now()
	hctx, cancel := e.StallAware(ctx, handshakeBudget)
	defer cancel()
	e.resolveTerminalTimeout(hctx, o.TerminalTimeout)
	if e.contentCollection != nil {
		e.spawn.ContentCollection, _ = e.contentCollection(hctx)
	}
	if err := e.initialize(hctx); err != nil {
		return handshakeTimeout(err, "agent engine start", handshakeBudget)
	}
	e.mu.Lock()
	e.contentCollectionApplied, e.contentCollectionKnown = e.spawn.ContentCollection, true
	e.mu.Unlock()
	go e.watchMemory()
	// Between initialize and the first session: KAS scopes the ignore list to the connection and pushes it into every
	// session, so the first turn already enforces it.
	ignoreFiles := e.applyIgnoreFiles(hctx, o.IgnoreFiles)
	terminalTimeoutMs := e.reapplyTerminalTimeout(hctx, o.TerminalTimeout)
	// A save landing during the start has no other channel; an unmoved value sends nothing.
	if cc, err := e.RefreshContentCollection(hctx); err != nil {
		slog.Error("content collection not pushed; model requests may still be opted in",
			"generation", e.generation, "enabled", cc.Enabled, "opt_in", cc.OptIn, "error", err)
	}
	e.mu.Lock()
	e.startIgnoreFiles, e.startTerminalTimeoutMs = ignoreFiles, terminalTimeoutMs
	e.mu.Unlock()
	slog.Info("engine started",
		"generation", e.generation,
		"work_dir", e.workDir,
		"kas_log_dir", logsafe.Field(e.KASLogDir()),
		"elapsed_ms", time.Since(start).Milliseconds(),
	)
	return nil
}

// decodeKASLogging returns the zero value for any result it cannot decode: the block is diagnostic, so a malformed
// advertisement must not fail the handshake.
func decodeKASLogging(result json.RawMessage) kasLogging {
	var envelope struct {
		AgentCapabilities struct {
			Meta struct {
				Kiro struct {
					Logging kasLogging `json:"logging"`
				} `json:"kiro"`
			} `json:"_meta"`
		} `json:"agentCapabilities"`
	}
	if json.Unmarshal(result, &envelope) != nil {
		return kasLogging{}
	}
	return envelope.AgentCapabilities.Meta.Kiro.Logging
}

const initializeRefusedMsg = "kiro-cli refused initialize; its message is not shown, check MAROTTE_KIRO_ACP_ARGS and NODE_OPTIONS"

func (e *Engine) initialize(ctx context.Context) error {
	initStart := time.Now()
	// Declared in internal/kascap. This is the connection door; the session door is built from the same table.
	kiroMeta := kascap.Capabilities(&e.spawn)

	// fs and terminal route file access and command execution through marotte. No elicitation key: it advertises ACP's
	// standard elicitation/create, which marotte does not serve; the _kiro/mcp/elicitation request marotte does serve is
	// declared as kascap's mcpElicitation row.
	resp, err := e.Call(ctx, methodInitialize, map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"fs": map[string]any{
				"readTextFile":  true,
				"writeTextFile": true,
				// Claiming KAS's stat, readDirectory and delete confines rather than grants: otherwise KAS uses its own filesystem
				// with no marotte path check. readFile/writeFile stay absent: claiming writeFile brings range edits in UTF-16 offsets
				// marotte would have to splice.
				"_meta": map[string]any{metaKeyKiro: map[string]any{
					"stat":          true,
					"readDirectory": true,
					"delete":        true,
				}},
			},
			// terminal routes agent shell commands through marotte's terminal/* handlers, which own the pid, argv and output.
			// Registering a client tool in KAS's CORE_IO_TOOL_IDS flips hasClientIOTools and silently unbounds ExecuteBash.
			"terminal": true,
			// ACP's session compaction RFD field, which KAS reads before its _meta.kiro.compactionUpdates twin ({} is the
			// whole contract): without it KAS drops every compaction_update, marotte's one compaction-lifecycle reader.
			"session": map[string]any{"compaction": map[string]any{}},
			"_meta":   map[string]any{metaKeyKiro: kiroMeta},
		},
		"clientInfo": map[string]any{
			"name": kascap.ClientName, "title": kascap.ClientTitle, "version": version.Build,
		},
	})
	if rpcErr, ok := errors.AsType[*marotte.RPCError](err); ok && rpcErr != undecodedResp.Error {
		// kiro-cli's message can quote an operand of MAROTTE_KIRO_ACP_ARGS or NODE_OPTIONS.
		return fmt.Errorf("initialize: ACP error %d: %w", rpcErr.Code, &marotte.RPCError{Code: rpcErr.Code, Message: initializeRefusedMsg})
	}
	if err != nil {
		return fmt.Errorf("initialize: %w", err)
	}
	logging := decodeKASLogging(resp.Result)
	e.kasLog.Store(&logging)
	// The engine answered, so it exists, and the relay still links it.
	e.noteEngineGroups()
	slog.Debug("ACP initialize RPC completed",
		"version", version.Build,
		"elapsed_ms", time.Since(initStart).Milliseconds(),
	)
	return nil
}

// applyIgnoreFiles tells KAS which ignore files to enforce, once per engine before the first session: the value is
// connection-scoped. Resolved here, since a settings write during the start reaches this engine. Nil or empty sends
// nothing: `{files: []}` clears the list. Best-effort at Warn. Returns the list sent, nil when none was.
func (e *Engine) applyIgnoreFiles(ctx context.Context, resolve func(context.Context) []string) []string {
	if resolve == nil {
		return nil
	}
	names := resolve(ctx)
	if len(names) == 0 {
		return nil
	}
	if err := e.Notify(ctx, marotte.MethodPolicyIgnoreFilesChanged, map[string]any{
		marotte.ParamIgnoreFiles: names,
	}); err != nil {
		slog.Warn("apply agent ignore files", "files", names, "error", err)
		return nil
	}
	return names
}

// Nil keeps the captured value.
func (e *Engine) resolveTerminalTimeout(ctx context.Context, resolve func(context.Context) int) {
	if resolve != nil {
		e.spawn.TerminalCommandTimeoutMs = resolve(ctx)
	}
}

// reapplyTerminalTimeout re-reads the timeout after initialize and sends a changed one: a save landing during the
// start has no other channel. Best-effort at Warn. Returns the timeout KAS holds.
func (e *Engine) reapplyTerminalTimeout(ctx context.Context, resolve func(context.Context) int) int {
	held := e.spawn.TerminalCommandTimeoutMs
	if resolve == nil {
		return held
	}
	ms := resolve(ctx)
	if ms == held {
		return held
	}
	if err := e.Notify(ctx, marotte.MethodTerminalSettingsChanged, marotte.TerminalSettingsParams(ms)); err != nil {
		slog.Warn("apply terminal settings", "command_timeout_ms", ms, "error", err)
		return held
	}
	e.spawn.TerminalCommandTimeoutMs = ms
	return ms
}

// RefreshContentCollection notifies KAS of the resolved content-collection value when KAS does not hold it. KAS keeps
// one value per process, so no session carries it. Over unreadable settings it keeps the value KAS holds. It reports
// the resolved value; no resolver sends nothing.
func (e *Engine) RefreshContentCollection(ctx context.Context) (marotte.ContentCollection, error) {
	if e.contentCollection == nil {
		return marotte.ContentCollection{}, nil
	}
	e.contentCollectionMu.Lock()
	defer e.contentCollectionMu.Unlock()
	cc, readable := e.contentCollection(ctx)
	e.mu.Lock()
	applied, known := e.contentCollectionApplied, e.contentCollectionKnown
	e.mu.Unlock()
	if known && (!readable || applied == cc) {
		return cc, nil
	}
	err := e.Notify(ctx, marotte.MethodContentCollectionSettingsChanged, marotte.ContentCollectionSettingsParams(cc))
	e.mu.Lock()
	e.contentCollectionApplied, e.contentCollectionKnown = cc, err == nil
	e.mu.Unlock()
	return cc, err
}
