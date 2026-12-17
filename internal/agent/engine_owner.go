package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cplieger/marotte/internal/bridge"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/memlimit"
	"github.com/cplieger/marotte/internal/obs"
)

// errEngineUnavailable is the readiness answer while no kiro-cli is installed.
var errEngineUnavailable = errors.New("kiro-cli is not available yet: marotte is still installing it, or the install failed (see /healthz)")

const (
	respawnBaseDelay = time.Second
	respawnMaxDelay  = 60 * time.Second
	// respawnResetAfter: an engine that stayed ready this long resets the backoff, so a later crash retries at once.
	respawnResetAfter = 5 * time.Minute
	// restartDoorWait bounds how long a restart waits for session doors and engine calls already in flight.
	restartDoorWait = 10 * time.Second
)

// engineSpec is what one spawn resolves: the options and the fingerprint of everything in them that is not live.
// source says whether the options came from config.json, its last readable generation or the defaults.
type engineSpec struct {
	opts        *marotte.EngineOpts
	fingerprint map[marotte.EngineReason]string
	source      docSource
	// trustUnknown says opts.Untrusted is not the owner's choice: config.json was never read since boot, or its
	// workspace_trust holds neither value. storeResolveLocked settles it from the last known trust.
	trustUnknown bool
}

// errTrustSuperseded is a started generation's refusal by trustTightenedLocked; the supervisor reaps it and respawns
// at once.
var errTrustSuperseded = errors.New("engine start superseded: workspace trust moved to untrusted during it")

// errTrustUnknown fails a start whose workspace trust no read since boot settled; trusted would be a guess that loads
// repository content the owner may have turned off.
var errTrustUnknown = errors.New("the agent engine waits: config.json cannot be read, or its workspace_trust holds " +
	"neither trusted nor untrusted, so marotte does not know which Workspace trust to start with")

// exitCauseTrustUnknown is the EngineExit.Cause of a start errTrustUnknown failed; the down banner words its remedy.
const exitCauseTrustUnknown = "workspace_trust_unknown"

// errRestartHeld: a confirmed restart would apply queued reasons while config.json cannot be read.
var errRestartHeld = errors.New("engine restart held: config.json cannot be read")

// errRestartRunning: a restart is already running, or shutdown began.
var errRestartRunning = errors.New("engine restart already running")

type restartKind int

// The restart kinds.
const (
	restartAuto restartKind = iota + 1
	restartConfirmed
)

type restartCause struct {
	Reasons []marotte.EngineReason
	Kind    restartKind
}

// engineHooks are the runtime's parts of the engine's life, each wired once at construction.
type engineHooks struct {
	// resolve reads the current engine options and fingerprint; spawned runs before it, so the vault's promotion is
	// in the fingerprint.
	resolve func(ctx context.Context, path string) engineSpec
	spawned func()
	// trust runs after resolve with the trust the spawn applies, before the process starts; its error fails the start.
	trust func(ctx context.Context, untrusted bool) error
	// options are the bridge options of one generation (router, exit hook, detach handler); attach starts the
	// engine lane's consumer before Start writes initialize.
	options func(gen uint64) []bridge.Option
	attach  func(h engineHandle, gen uint64)
	// interrupt records what an end of generation gen interrupts (memory only, never blocking); held keeps a
	// restart's snapshot, which the end grows with start evidence read after it.
	interrupt func(gen uint64, held *interruptSet) interruptSet
	// claim marks each snapshotted chat's open turns interrupted by cause before the engine stops.
	claim func(set interruptSet, cause string)
	// resume drives the snapshotted runs once the next engine is ready.
	resume func(ctx context.Context, set interruptSet)
	// busy is what is running now: quiescence, the status's busy list and the exit line read it.
	busy func() engineBusy
	// publish broadcasts a status change.
	publish func(*marotte.EngineStatus)
	// ready runs once a generation is ready, on the supervisor, so it must not block; ended once a generation ended
	// and was reaped.
	ready func(gen uint64)
	ended func(gen uint64)
	// exit ends generation gen's authority as its engine ends: on the read loop before any of its requests fails,
	// and after a failed Start. It may run twice for one generation.
	exit func(gen uint64)
	// configReadable reads config.json through the configDoc owner and reports whether it reads; configHeld is that
	// owner's last verdict, true while it cannot be read, with no I/O. Nil means readable and not held.
	configReadable func(ctx context.Context) bool
	configHeld     func() bool
	// passClosed removes a closed observer pass's persisted session state, which nothing loads again; nil keeps it.
	passClosed func(id marotte.SessionID)
}

// engineBusy is what a restart now would interrupt, and whether anything else holds quiescence.
type engineBusy struct {
	turns []marotte.EngineBusyTurn
	runs  []marotte.EngineBusyRun
	// unsettled is true while a run mutation is in flight or unsettled.
	unsettled bool
	// launching is true while a run launch is in flight (Runs.launching).
	launching bool
	sessions  int
}

func (b *engineBusy) quiet() bool {
	return len(b.turns) == 0 && len(b.runs) == 0 && !b.unsettled && !b.launching
}

// interruptSet is what an engine end interrupted: the runs to resume and the chats whose open turns it ended.
type interruptSet struct {
	runs  []string
	chats []marotte.ChatID
}

// engineOwner owns the one agent engine: it spawns it, gates every session door and engine call on its readiness,
// respawns it after a crash, restarts it to apply engine-wide settings, and resumes the runs an end interrupted.
type engineOwner struct {
	hooks       engineHooks
	since       time.Time
	engine      engineHandle `wiring:"optional"`
	startErr    error        `wiring:"optional"`
	source      EngineSource
	held        *interruptSet `wiring:"optional"`
	spawnedWith map[marotte.EngineReason]string
	ready       chan struct{}
	// retired closes when exited clears the engine of the generation that made it; one per ready generation.
	retired chan struct{} `wiring:"optional"`
	// firstReady closes when the first generation is ready and never reopens.
	firstReady  chan struct{}
	lt          *lifetime
	doorsIdle   chan struct{}
	wake        chan struct{}
	restartWait chan struct{}
	cause       *restartCause `wiring:"optional"`
	// sleep waits d or until ctx ends, reporting false on the end; a seam for the backoff tests.
	sleep    func(ctx context.Context, d time.Duration) bool
	pending  map[uint64]interruptSet
	lastExit *marotte.EngineExit `wiring:"optional"`
	oomKill  func() (uint64, bool)
	now      func() time.Time
	state    marotte.EngineState
	// throughputOff is why the newest generation runs without the high throughput optimizations, "" while it runs with
	// them or the setting is off; reset at each spawn and set by its bridge.WithThroughputHook.
	throughputOff marotte.ThroughputOff
	// reasons is diffReasons(spawnedWith, latest), nil while spawnedWith is; written only with either, under mu.
	reasons []marotte.EngineReason
	// latest is the newest resolve's fingerprint and latestHeld whether its values were not config.json's; both are
	// written together by every resolve, under resolveLock and mu, so they describe the newest resolve in lock order.
	latest      map[marotte.EngineReason]string
	resolveLock surfaceLock
	liveLock    surfaceLock
	live        engineLive
	oomBaseline oomBaseline
	gen         uint64
	boot        int64
	statusSeq   uint64
	doors       int
	// agentMemoryMiB is the Agent command memory limit the newest generation was spawned with, set before its Start.
	agentMemoryMiB int
	firstOnce      sync.Once
	mu             sync.Mutex
	restartMu      sync.Mutex
	// statusMu orders whole snapshots, the busy read included, so a higher statusSeq never carries older state.
	statusMu sync.Mutex
	// unavailable: no kiro-cli at construction and no managed install to wait for, so the engine never starts.
	unavailable bool
	latestHeld  bool
	// recovering is set while the one recovery reconcile poke launched is in flight.
	recovering bool
	// heldPublished is the config verdict the last publish carried.
	heldPublished bool
	// untrusted is the workspace trust the newest generation was spawned with, set before its Start.
	untrusted bool
	// codeIntel is the Code intelligence value the newest generation was spawned with, set before its Start.
	codeIntel bool
	// knownUntrusted is the newest trust a resolve read for certain, valid when trustKnown; it stands in for a
	// resolve whose trust is unknown.
	knownUntrusted bool
	trustKnown     bool
}

func newEngineOwner(source EngineSource, lt *lifetime, hooks *engineHooks) *engineOwner {
	o := &engineOwner{
		source:     source,
		lt:         lt,
		hooks:      *hooks,
		oomKill:    memlimit.OOMKills,
		sleep:      sleepCtx,
		now:        time.Now,
		ready:      make(chan struct{}),
		firstReady: make(chan struct{}),
		wake:       make(chan struct{}, 1),
		pending:    map[uint64]interruptSet{},
		state:      marotte.EngineStarting,
	}
	o.since = o.now()
	o.boot = o.since.UnixMilli()
	o.unavailable = source.Installed() == nil && source.CLIPath() == ""
	if o.unavailable {
		o.state = marotte.EngineDown
	}
	return o
}

// start runs the supervisor under the runtime's loops; an unavailable runtime never starts one.
func (o *engineOwner) start() {
	if o.unavailable {
		return
	}
	o.lt.settleObs().running()
	o.lt.loops.Go(o.supervise)
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func (o *engineOwner) supervise() {
	ctx := o.lt.shutdownCtx
	defer o.lt.settleObs().parked()
	if inst := o.source.Installed(); inst != nil {
		o.lt.settleObs().parked(inst, ctx.Done())
		select {
		case <-inst:
		case <-ctx.Done():
			return
		}
		o.lt.settleObs().running()
	}
	attempt := 0
	for o.supervising(ctx) {
		var failed bool
		attempt, failed = o.runGeneration(ctx, attempt)
		if !o.supervising(ctx) {
			return
		}
		if attempt > 0 || failed {
			if !o.backoff(ctx, attempt) {
				return
			}
			attempt++
			continue
		}
		attempt = 1
	}
}

func (o *engineOwner) supervising(ctx context.Context) bool {
	return ctx.Err() == nil && !o.lt.draining.Load()
}

// runGeneration spawns one generation and waits out its life, reporting the attempt count the backoff continues from
// (0 after a restart or a generation that stayed up respawnResetAfter) and whether its start failed.
func (o *engineOwner) runGeneration(ctx context.Context, attempt int) (next int, failed bool) {
	h, gen, err := o.spawn(ctx)
	if errors.Is(err, errTrustSuperseded) {
		o.superseded(h, gen)
		return 0, false
	}
	if err != nil {
		o.startFailed(h, gen, attempt, err)
		return attempt, true
	}
	readyAt := o.now()
	done := h.Done()
	o.lt.settleObs().parked(done)
	<-done
	o.lt.settleObs().running()
	if o.exited(h, gen) || o.now().Sub(readyAt) >= respawnResetAfter {
		return 0, false
	}
	return attempt, false
}

// backoffDelay is the wait before respawn attempt n (1-based): 1 s doubling to 60 s.
func backoffDelay(n int) time.Duration {
	d := respawnBaseDelay
	for i := 1; i < n && d < respawnMaxDelay; i++ {
		d *= 2
	}
	return min(d, respawnMaxDelay)
}

// backoff waits before a respawn; a confirmed restart wakes it at once.
func (o *engineOwner) backoff(ctx context.Context, attempt int) bool {
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	o.lt.settleObs().backoff(wctx.Done())
	go func() {
		select {
		case <-o.wake:
			cancel()
			o.lt.settleObs().acked()
		case <-wctx.Done():
		}
	}()
	o.sleep(wctx, backoffDelay(max(attempt, 1)))
	o.lt.settleObs().running()
	return ctx.Err() == nil
}

// resolveSpawn resolves generation gen's spec and records the trust it applies; the trust hook's error fails the
// start.
func (o *engineOwner) resolveSpawn(ctx context.Context, path string, gen uint64) (engineSpec, error) {
	o.resolveLock.lock(context.WithoutCancel(ctx))
	spec := o.hooks.resolve(ctx, path)
	o.mu.Lock()
	o.storeResolveLocked(&spec)
	o.codeIntel = spec.opts.Features.CodeIntelligence
	o.agentMemoryMiB = spec.opts.AgentMemoryMiB
	if !spec.trustUnknown {
		o.untrusted = spec.opts.Untrusted
	}
	o.mu.Unlock()
	o.resolveLock.unlock()
	if spec.trustUnknown {
		return spec, errTrustUnknown
	}
	if o.hooks.trust != nil {
		if err := o.hooks.trust(ctx, spec.opts.Untrusted); err != nil {
			return spec, err
		}
	}
	if spec.source != fromDocument {
		from := "last readable"
		if spec.source == fromDefaults {
			from = "defaults"
		}
		slog.Warn("engine starting while config.json cannot be read", "generation", gen, "settings", from)
	}
	return spec, nil
}

// spawn starts one generation. Start's failure is returned with its handle, which the caller reaps.
func (o *engineOwner) spawn(ctx context.Context) (engineHandle, uint64, error) {
	path := o.source.CLIPath()
	o.mu.Lock()
	o.gen++
	gen := o.gen
	o.state = marotte.EngineStarting
	o.throughputOff = ""
	o.mu.Unlock()
	o.publish()
	if path == "" {
		return nil, gen, errEngineUnavailable
	}
	if o.hooks.spawned != nil {
		o.hooks.spawned()
	}
	spec, err := o.resolveSpawn(ctx, path, gen)
	if err != nil {
		return nil, gen, err
	}
	opts := o.hooks.options(gen)
	var h engineHandle
	if sp, ok := o.source.(engineSpawner); ok {
		h = sp.spawnEngine(gen, path, opts...)
	} else {
		h = bridgeEngine{bridge.NewEngine(path, o.lt.workDir,
			append(opts, bridge.WithEnv(o.source.Env()), bridge.WithEnvAllow(o.source.EnvAllow()))...)}
	}
	h = guardedEngine{h}
	if o.hooks.attach != nil {
		o.hooks.attach(h, gen)
	}
	oomAtSpawn, oomKnown := o.oomKill()
	if err := h.Start(ctx, spec.opts); err != nil {
		return h, gen, err
	}
	files, ms := h.StartLive()
	o.mu.Lock()
	if o.trustTightenedLocked(spec.fingerprint) {
		o.mu.Unlock()
		return h, gen, errTrustSuperseded
	}
	o.engine = h
	o.retired = make(chan struct{})
	// A resolve during Start stored after this spawn's, so its reason stays queued.
	o.spawnedWith = spec.fingerprint
	o.reasons = diffReasons(o.spawnedWith, o.latest)
	queued := len(o.reasons) > 0
	o.startErr = nil
	o.state = marotte.EngineReady
	o.since = o.now()
	o.oomBaseline = oomBaseline{count: oomAtSpawn, known: oomKnown}
	close(o.ready)
	held := o.pending
	o.pending = map[uint64]interruptSet{}
	o.mu.Unlock()
	o.liveLock.lock(context.Background())
	o.live = engineLive{ignoreFiles: slices.Clone(files), terminalTimeoutMs: ms, terminalKnown: true}
	o.liveLock.unlock()
	o.publish()
	// ready only starts tracked work, so firstReady closing after it means that work is already in flight.
	if o.hooks.ready != nil {
		o.hooks.ready(gen)
	}
	o.firstOnce.Do(func() { close(o.firstReady) })
	if o.hooks.resume != nil {
		for _, set := range held {
			o.lt.goUnlessDraining(func() { o.hooks.resume(o.lt.shutdownCtx, set) })
		}
	}
	// Unguarded on held: onExit records a set for every ended generation, and poke's own door and busy checks see a
	// resumed run.
	if queued {
		o.lt.goUnlessDraining(o.poke)
	}
	return h, gen, nil
}

// storeResolveLocked records spec as the newest resolve and re-diffs the queue against it, first settling an unknown
// trust from the last known one when a resolve read one. o.mu and resolveLock must be held.
func (o *engineOwner) storeResolveLocked(spec *engineSpec) {
	switch {
	case !spec.trustUnknown:
		o.knownUntrusted, o.trustKnown = spec.opts != nil && spec.opts.Untrusted, true
	case o.trustKnown:
		spec.opts.Untrusted, spec.trustUnknown = o.knownUntrusted, false
		spec.fingerprint[reasonWorkspaceTrust] = strconv.FormatBool(o.knownUntrusted)
	}
	o.latest = spec.fingerprint
	o.latestHeld = spec.source != fromDocument
	if o.spawnedWith != nil {
		o.reasons = diffReasons(o.spawnedWith, o.latest)
	}
}

// trustTightenedLocked reports whether a resolve stored during the Start of a generation spawned on spawned moved the
// workspace trust to untrusted. Admitting that generation would let the doors waiting at it, and the runs held for it,
// open on the repository content the owner just turned off; a move to trusted is an ordinary queued reason. o.mu must
// be held.
func (o *engineOwner) trustTightenedLocked(spawned map[marotte.EngineReason]string) bool {
	return fingerprintUntrusted(o.latest) && !fingerprintUntrusted(spawned)
}

// fingerprintUntrusted reports whether fp, a resolve's restart fingerprint, holds an untrusted workspace trust.
func fingerprintUntrusted(fp map[marotte.EngineReason]string) bool {
	return fp[reasonWorkspaceTrust] == strconv.FormatBool(true)
}

// superseded reaps a started generation trustTightenedLocked refused, the gate still closed and the held interrupt
// sets kept, so the respawn that follows at once takes both.
func (o *engineOwner) superseded(h engineHandle, gen uint64) {
	h.Stop()
	<-h.Done()
	if o.hooks.exit != nil {
		o.hooks.exit(gen)
	}
	slog.Info("engine generation superseded before it was ready: Workspace trust moved to untrusted during its start",
		"generation", gen)
}

// startFailed reaps a generation whose Start failed; the gate stays closed and callers keep waiting.
func (o *engineOwner) startFailed(h engineHandle, gen uint64, attempt int, err error) {
	logDir := ""
	var info bridge.ExitInfo
	if h != nil {
		logDir = h.KASLogDir()
		h.Stop()
		<-h.Done()
		info = h.Exit()
	}
	if o.hooks.exit != nil {
		o.hooks.exit(gen)
	}
	o.mu.Lock()
	o.startErr = err
	o.state = marotte.EngineDown
	o.lastExit = engineExit("initialize_failed", &info, o.now())
	if errors.Is(err, errTrustUnknown) {
		o.lastExit.Cause = exitCauseTrustUnknown
	}
	o.mu.Unlock()
	slog.Error("engine start failed", "generation", gen, "attempt", attempt+1,
		"kas_log_dir", logsafe.Field(logDir), "sidecar_exit", info.SidecarExit,
		"stderr_cause", string(info.StderrCause), "error", err)
	o.publish()
}

// engineExit is the status record of an end named reason.
func engineExit(reason string, info *bridge.ExitInfo, at time.Time) *marotte.EngineExit {
	return &marotte.EngineExit{
		Reason: reason, At: at, Exit: info.SidecarExit, Cause: string(info.StderrCause),
	}
}

// exited records a generation's end: the gate closes, one engine exited line logs, and the status moves. It reports
// whether a restart ended it, which respawns with no backoff.
func (o *engineOwner) exited(h engineHandle, gen uint64) (restarted bool) {
	info := h.Exit()
	busy := o.busyNow()
	o.mu.Lock()
	base := o.oomBaseline
	o.mu.Unlock()
	oomKills, oomKnown := o.oomKillsSince(base)
	o.mu.Lock()
	cause := exitCause(&info, o.cause, o.lt.draining.Load(), oomKnown && oomKills == 0)
	restarted = o.cause != nil
	o.cause = nil
	o.held = nil
	if o.engine == h {
		o.engine = nil
		close(o.retired)
	}
	// A restart already closed the gate on a fresh channel its waiters hold.
	select {
	case <-o.ready:
		o.ready = make(chan struct{})
	default:
	}
	o.state = marotte.EngineDown
	if restarted {
		o.state = marotte.EngineRestarting
	}
	o.lastExit = engineExit(cause, &info, o.now())
	if o.restartWait != nil {
		close(o.restartWait)
		o.restartWait = nil
	}
	o.mu.Unlock()
	o.recordExit(&info, gen, cause, oomKills, oomKnown, &busy, logsafe.Field(h.KASLogDir()))
	if o.hooks.ended != nil {
		o.hooks.ended(gen)
	}
	o.publish()
	return restarted
}

// oomBaseline is the container's oom_kill count at a generation's spawn.
type oomBaseline struct {
	count uint64
	known bool
}

// externalStopSignals are the signals another process sends to stop one; a SIGSEGV or SIGABRT is the engine's own
// fault.
var externalStopSignals = []syscall.Signal{syscall.SIGHUP, syscall.SIGINT, syscall.SIGKILL, syscall.SIGTERM}

// exitCause names an engine's end for the exit line, its counter and /api/engine. A SIGKILL is an external stop only
// when the container's OOM count is known and unchanged (oomClear): the OOM killer sends SIGKILL, so an unknown count
// stays a crash.
func exitCause(info *bridge.ExitInfo, restart *restartCause, draining, oomClear bool) string {
	switch info.Reason {
	case bridge.ExitStopped:
		switch {
		case restart != nil && restart.Kind == restartConfirmed:
			return "restart_confirmed"
		case restart != nil:
			return "restart_auto"
		case draining:
			return "shutdown"
		}
		return "stopped"
	case bridge.ExitStdinStalled:
		return "stdin_stalled"
	case bridge.ExitParseBreaker:
		return "parse_breaker"
	case bridge.ExitLaneOverflow:
		return "lane_overflow"
	case bridge.ExitEnded:
	}
	if slices.Contains(externalStopSignals, info.SidecarSignal) && (info.SidecarSignal != syscall.SIGKILL || oomClear) {
		return "external_stop"
	}
	return "crash"
}

// oomKillsSince is the container's OOM kills since base, false when either count is unknown.
func (o *engineOwner) oomKillsSince(base oomBaseline) (uint64, bool) {
	now, ok := o.oomKill()
	if !ok || !base.known || now < base.count {
		return 0, false
	}
	return now - base.count, true
}

// recordExit writes the one engine exited line per generation and counts the exit under its cause; the line is a WARN
// when the engine ended itself. container_oom_kills counts every process in the container the kernel killed for
// memory during the engine's life, so it is coincident evidence, not proof the engine was the victim.
func (*engineOwner) recordExit(
	info *bridge.ExitInfo, gen uint64, cause string, oomKills uint64, oomKnown bool, busy *engineBusy, logDir any,
) {
	obs.EngineExited(cause)
	attrs := []any{
		"uptime_s", int64(info.Uptime.Seconds()),
		"generation", gen,
		"sessions", busy.sessions,
		"open_turns", len(busy.turns),
		"executing_runs", len(busy.runs),
		"kas_log_dir", logDir,
		"cause", cause,
		"sidecar_exit", info.SidecarExit,
		"stderr_cause", string(info.StderrCause),
		"rss_peak_mib", info.RSSPeakMiB,
		"heap_limit_mib", info.HeapLimitMiB,
	}
	if oomKnown {
		attrs = append(attrs, "container_oom_kills", oomKills)
	}
	level := slog.LevelInfo
	if !obs.RequestedStop(cause) {
		level = slog.LevelWarn
	}
	slog.Log(context.Background(), level, "engine exited", attrs...)
}

// onExit is the engine's exit hook: it runs on the read loop before any pending request fails or lane closes, so
// the snapshot sees nothing the end changed. A restart's own snapshot is kept and grown.
func (o *engineOwner) onExit(gen uint64) {
	if o.hooks.exit != nil {
		o.hooks.exit(gen)
	}
	if o.hooks.interrupt == nil {
		return
	}
	o.mu.Lock()
	held := o.held
	o.mu.Unlock()
	set := o.hooks.interrupt(gen, held)
	o.mu.Lock()
	o.pending[gen] = set
	o.mu.Unlock()
}

// acquire waits for the engine to be ready, bounded by ctx (or not at all under marotte.WithoutEngineWait), and counts the caller as an in-flight door until release.
func (o *engineOwner) acquire(ctx context.Context) (h engineHandle, gen uint64, release func(), err error) {
	return o.acquireAfter(ctx, 0)
}

// acquireAfter is acquire for a generation later than after: a ready engine of an earlier one has ended, and is
// waited out until the supervisor retires it.
func (o *engineOwner) acquireAfter(ctx context.Context, after uint64) (h engineHandle, gen uint64, release func(), err error) {
	for {
		var w acquireWait
		h, gen, w, err = o.tryAcquire(after)
		switch {
		case err != nil:
			return nil, 0, nil, err
		case h != nil:
			return h, gen, o.releaseDoor, nil
		case marotte.EngineWaitRefused(ctx):
			if w.startErr != nil {
				return nil, 0, nil, fmt.Errorf("%w: %w", marotte.ErrBridgeExited, w.startErr)
			}
			return nil, 0, nil, fmt.Errorf("%w: the agent engine is not ready", marotte.ErrBridgeExited)
		}
		select {
		case <-w.ch:
		case <-ctx.Done():
			if w.startErr != nil {
				return nil, 0, nil, fmt.Errorf("%w: %w", marotte.ErrBridgeExited, w.startErr)
			}
			return nil, 0, nil, fmt.Errorf("%w: the agent engine is not ready: %w", marotte.ErrBridgeExited, ctx.Err())
		}
	}
}

// acquireWait is what an acquire that found no usable engine waits on: the readiness gate, or the retirement of a
// ready generation no later than the caller's floor.
type acquireWait struct {
	ch       <-chan struct{}
	startErr error
}

// tryAcquire takes a door on the ready engine of a generation later than after, or says what to wait on.
func (o *engineOwner) tryAcquire(after uint64) (h engineHandle, gen uint64, w acquireWait, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	ready := o.engine != nil && o.state == marotte.EngineReady
	switch {
	case o.unavailable:
		return nil, 0, w, &marotte.TransportError{Err: errEngineUnavailable, Retryable: true}
	case ready && o.gen <= after:
		return nil, 0, acquireWait{ch: o.retired}, nil
	case ready:
		o.doors++
		return o.engine, o.gen, w, nil
	}
	return nil, 0, acquireWait{ch: o.ready, startErr: o.startErr}, nil
}

// tryDoor takes a door on the ready engine without waiting, for a caller that answers "no engine" at once; a restart
// waits for the door as for any other.
func (o *engineOwner) tryDoor() (h engineHandle, release func(), ok bool) {
	h, _, _, err := o.tryAcquire(0)
	if err != nil || h == nil {
		return nil, nil, false
	}
	return h, o.releaseDoor, true
}

// engineDrain is a live engine draining for a restart, whose runs still run: ready closes if the restart is
// cancelled, retired once the engine ends.
type engineDrain struct {
	ready   <-chan struct{}
	retired <-chan struct{}
}

// tryDoorOrDrain is tryDoor that, on a live engine draining for a restart, reports the drain instead, in one
// reading; neither means no engine is live, and one starting or ended runs no run.
func (o *engineOwner) tryDoorOrDrain() (release func(), drain *engineDrain) {
	o.mu.Lock()
	defer o.mu.Unlock()
	switch {
	case o.unavailable || o.engine == nil:
		return nil, nil
	case o.state == marotte.EngineReady:
		o.doors++
		return o.releaseDoor, nil
	case o.state == marotte.EngineRestarting:
		return nil, &engineDrain{ready: o.ready, retired: o.retired}
	}
	return nil, nil
}

// doorOrDrain is tryDoorOrDrain that also hands back the ready engine.
func (o *engineOwner) doorOrDrain() (h engineHandle, release func(), drain *engineDrain) {
	o.mu.Lock()
	defer o.mu.Unlock()
	switch {
	case o.unavailable || o.engine == nil:
		return nil, nil, nil
	case o.state == marotte.EngineReady:
		o.doors++
		return o.engine, o.releaseDoor, nil
	case o.state == marotte.EngineRestarting:
		return nil, nil, &engineDrain{ready: o.ready, retired: o.retired}
	}
	return nil, nil, nil
}

func (o *engineOwner) releaseDoor() {
	o.mu.Lock()
	o.doors--
	var zero chan struct{}
	if o.doors == 0 && o.doorsIdle != nil {
		zero, o.doorsIdle = o.doorsIdle, nil
	}
	o.mu.Unlock()
	if zero != nil {
		close(zero)
	}
	o.poke()
}

// openSession creates a session on the engine under an id it mints; see engineHandle.NewSession for attach. An
// opened session comes with its door still held, and the caller releases it; until then an automatic restart waits
// for it. A failed open has released it.
func (o *engineOwner) openSession(
	ctx context.Context, so *marotte.SessionOpts, attach func(engineSession) error,
) (session engineSession, release func(), err error) {
	h, _, release, err := o.acquire(ctx)
	if err != nil {
		return nil, nil, err
	}
	if session, err = h.NewSession(ctx, so, attach); err != nil {
		release()
		return nil, nil, err
	}
	return session, release, nil
}

// loadSessionAfter loads so.SessionID on a generation later than after, reporting the generation it ran on, its
// door held as openSession's is.
func (o *engineOwner) loadSessionAfter(
	ctx context.Context, after uint64, so *marotte.SessionOpts, attach func(engineSession) error,
) (session engineSession, gen uint64, release func(), err error) {
	h, gen, release, err := o.acquireAfter(ctx, after)
	if err != nil {
		return nil, 0, nil, err
	}
	if session, err = h.LoadSession(ctx, so, attach); err != nil {
		release()
		return session, gen, nil, err
	}
	return session, gen, release, nil
}

// callAt is one connection-level request on the engine lane.
func (o *engineOwner) callAt(ctx context.Context, method string, params any) (*marotte.RPCResponse, drainPoint, error) {
	h, gen, release, err := o.acquire(ctx)
	if err != nil {
		return nil, drainPoint{}, err
	}
	defer release()
	resp, seq, err := h.CallAt(ctx, method, params)
	return resp, drainPoint{gen: gen, seq: seq}, err
}

// readyLog is the ready engine's log dir and when it became ready; ready is false while none is.
func (o *engineOwner) readyLog() (logDir string, since time.Time, ready bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.state != marotte.EngineReady || o.engine == nil {
		return "", time.Time{}, false
	}
	return o.engine.KASLogDir(), o.since, true
}

// current is the ready engine and its generation, or nil when none is.
func (o *engineOwner) current() (h engineHandle, gen uint64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.state != marotte.EngineReady {
		return nil, o.gen
	}
	return o.engine, o.gen
}

// stallAware bounds an engine call by d, extended through a stall of the ready engine (bridge.Engine.StallAware);
// with no engine ready it is a plain timeout.
func (o *engineOwner) stallAware(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if h, _ := o.current(); h != nil {
		return h.StallAware(ctx, d)
	}
	return context.WithTimeout(ctx, d)
}

// stop ends the engine at shutdown and waits for its reap, bounded by ctx; the supervisor sees draining and stops.
func (o *engineOwner) stop(ctx context.Context) error {
	o.mu.Lock()
	h := o.engine
	o.mu.Unlock()
	if h == nil {
		return nil
	}
	return awaitBounded(ctx, "agent engine teardown", h.Stop)
}

// reconcile is refresh, then poke: it restarts at once when quiescent and config.json reads.
func (o *engineOwner) reconcile(ctx context.Context) {
	o.refresh(ctx)
	o.poke()
}

// refresh resolves under resolveLock and stores the result as the newest resolve, so two refreshes, or a refresh and
// a spawn's resolve, never store out of order; it never restarts. It reports whether the stored values were not
// config.json's (the queue was computed held). The lock is taken past ctx's end, so a caller re-reads before deciding.
func (o *engineOwner) refresh(ctx context.Context) (held bool) {
	if o.hooks.resolve == nil {
		return o.configHeld()
	}
	rctx := context.WithoutCancel(ctx)
	o.resolveLock.lock(rctx)
	spec := o.hooks.resolve(rctx, o.source.CLIPath())
	configHeld := o.configHeld()
	o.mu.Lock()
	before := o.reasons
	o.storeResolveLocked(&spec)
	held = o.latestHeld
	changed := !slices.Equal(before, o.reasons) || o.heldPublished != configHeld
	o.mu.Unlock()
	o.resolveLock.unlock()
	if changed {
		o.publish()
	}
	return held
}

func (o *engineOwner) configHeld() bool {
	return o.hooks.configHeld != nil && o.hooks.configHeld()
}

func (o *engineOwner) configReadable(ctx context.Context) bool {
	return o.hooks.configReadable == nil || o.hooks.configReadable(ctx)
}

// diffReasons is every key whose value differs, in a stable order.
func diffReasons(spawned, now map[marotte.EngineReason]string) []marotte.EngineReason {
	var out []marotte.EngineReason
	for _, k := range slices.Sorted(maps.Keys(now)) {
		if spawned[k] != now[k] {
			out = append(out, k)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(spawned)) {
		if _, ok := now[k]; !ok {
			out = append(out, k)
		}
	}
	return out
}

// poke is the edge-triggered quiescence check: every edge that can end the last running thing calls it. While
// config.json cannot be read, or the queue was computed while it could not, it recovers instead of applying.
func (o *engineOwner) poke() {
	configHeld := o.configHeld()
	o.mu.Lock()
	held := configHeld || o.latestHeld
	o.mu.Unlock()
	if held {
		o.recover()
		return
	}
	o.apply()
}

// recover re-reads config.json; once it reads, it launches one reconcile off the caller, whose refresh re-diffs the
// queue on the repaired values before its poke applies anything. At most one runs: recovering is cleared by that
// reconcile, or at once when the launch is refused.
func (o *engineOwner) recover() {
	if !o.configReadable(o.lt.shutdownCtx) {
		o.mu.Lock()
		pending := len(o.reasons) > 0
		o.mu.Unlock()
		if pending {
			o.publish()
		}
		return
	}
	o.mu.Lock()
	if o.recovering {
		o.mu.Unlock()
		return
	}
	o.recovering = true
	o.mu.Unlock()
	if !o.lt.goUnlessDraining(func() {
		o.reconcile(o.lt.shutdownCtx)
		o.clearRecovering()
	}) {
		o.clearRecovering()
	}
}

func (o *engineOwner) clearRecovering() {
	o.mu.Lock()
	o.recovering = false
	o.mu.Unlock()
}

// apply requests an automatic restart for a pending queue on a ready, quiescent engine. Its config.json probe catches
// a file that broke since the last read before restart closes the gate.
func (o *engineOwner) apply() {
	o.mu.Lock()
	pending := len(o.reasons) > 0
	ready := o.state == marotte.EngineReady
	doors := o.doors
	reasons := slices.Clone(o.reasons)
	o.mu.Unlock()
	if !pending || !ready || doors > 0 {
		if pending {
			o.publish()
		}
		return
	}
	if busy := o.busyNow(); !busy.quiet() {
		o.publish()
		return
	}
	if !o.configReadable(o.lt.shutdownCtx) {
		o.publish()
		return
	}
	o.requestRestart(restartCause{Kind: restartAuto, Reasons: reasons})
}

func (o *engineOwner) quiescent() bool {
	o.mu.Lock()
	doors := o.doors
	o.mu.Unlock()
	busy := o.busyNow()
	return doors == 0 && busy.quiet()
}

func (o *engineOwner) busyNow() engineBusy {
	if o.hooks.busy == nil {
		return engineBusy{}
	}
	return o.hooks.busy()
}

// requestRestart admits a restart onto the runtime's lifetime and returns at once; it never runs under the caller's
// context. One restart runs at a time: a request while one runs, or once shutdown began, is refused.
func (o *engineOwner) requestRestart(cause restartCause) (admitted bool) {
	return o.lt.goClaimed(func() func() {
		if !o.restartMu.TryLock() {
			return nil
		}
		return func() {
			defer o.restartMu.Unlock()
			o.restart(&cause)
		}
	})
}

// restart: close the gate, let doors in flight finish, snapshot, claim the interrupt on open turns, then stop the
// engine; the supervisor respawns and resumes. No session/cancel and no permission answer is written: a cancelled
// permission would let KAS run on with a refused tool, and a resumed step would carry the refusal.
func (o *engineOwner) restart(cause *restartCause) {
	o.mu.Lock()
	h, gen := o.engine, o.gen
	if h == nil || o.state != marotte.EngineReady {
		o.mu.Unlock()
		select {
		case o.wake <- struct{}{}:
			o.lt.settleObs().woke()
		default:
		}
		return
	}
	if cause.Kind == restartAuto && len(o.reasons) == 0 {
		o.mu.Unlock()
		return
	}
	o.state = marotte.EngineRestarting
	o.cause = cause
	o.ready = make(chan struct{})
	idle := o.doorsIdleLocked()
	done := make(chan struct{})
	o.restartWait = done
	o.mu.Unlock()
	o.publish()
	t := time.NewTimer(restartDoorWait)
	select {
	case <-idle:
	case <-t.C:
	}
	t.Stop()
	if cause.Kind == restartAuto && !o.quiescent() {
		o.cancelRestart()
		return
	}
	reasons, ok := o.reread(cause.Kind)
	if !ok {
		o.cancelRestart()
		return
	}
	cause.Reasons = reasons
	if o.hooks.interrupt != nil {
		set := o.hooks.interrupt(gen, nil)
		o.mu.Lock()
		o.held = &set
		o.mu.Unlock()
		if o.hooks.claim != nil {
			o.hooks.claim(set, engineInterruptCause(cause))
		}
	}
	slog.Info("engine restarting", "generation", gen, "confirmed", cause.Kind == restartConfirmed,
		"reasons", cause.Reasons)
	h.Stop()
	<-done
}

// reread is every restart's last check: it refreshes and decides on the queue it re-diffed, so none applies while
// config.json cannot be read and none applies as computed while it could not. ok is false for a restart to cancel: held
// with a queue, or automatic and held or with the queue now empty.
func (o *engineOwner) reread(kind restartKind) (reasons []marotte.EngineReason, ok bool) {
	held := o.refresh(o.lt.shutdownCtx)
	o.mu.Lock()
	defer o.mu.Unlock()
	queued := len(o.reasons) > 0
	if (held && (kind == restartAuto || queued)) || (kind == restartAuto && !queued) {
		return nil, false
	}
	return slices.Clone(o.reasons), true
}

// cancelRestart reopens the gate of a restart whose premise no longer holds; the queued reasons stay.
func (o *engineOwner) cancelRestart() {
	o.mu.Lock()
	o.state = marotte.EngineReady
	o.cause = nil
	close(o.ready)
	o.restartWait = nil
	o.mu.Unlock()
	o.publish()
}

func (o *engineOwner) doorsIdleLocked() <-chan struct{} {
	if o.doors == 0 {
		c := make(chan struct{})
		close(c)
		return c
	}
	if o.doorsIdle == nil {
		o.doorsIdle = make(chan struct{})
	}
	return o.doorsIdle
}

// confirmRestart admits the person's restart. A ready engine first re-reads config.json (refresh), so a repaired file
// releases the hold and the restart applies the queue on the repaired values; over an unreadable file a queue is
// refused with errRestartHeld. A down or starting engine only has its respawn woken.
func (o *engineOwner) confirmRestart(ctx context.Context) error {
	o.mu.Lock()
	ready := o.state == marotte.EngineReady
	o.mu.Unlock()
	if ready {
		o.refresh(ctx)
	}
	configHeld := o.configHeld()
	o.mu.Lock()
	held := configHeld || o.latestHeld
	ready = o.state == marotte.EngineReady
	queued := len(o.reasons) > 0
	reasons := slices.Clone(o.reasons)
	o.mu.Unlock()
	if ready && held && queued {
		return errRestartHeld
	}
	if !o.requestRestart(restartCause{Kind: restartConfirmed, Reasons: reasons}) {
		return errRestartRunning
	}
	return nil
}

// engineInterruptCause is the text an interrupted turn records for an engine end.
func engineInterruptCause(cause *restartCause) string {
	if cause == nil {
		return "The agent engine stopped unexpectedly before the turn finished"
	}
	names := make([]string, 0, len(cause.Reasons))
	for _, r := range cause.Reasons {
		names = append(names, engineReasonLabel(r))
	}
	if len(names) == 0 {
		return "The agent engine restarted"
	}
	return "The agent engine restarted to apply: " + strings.Join(names, ", ")
}

// recipeTrust is how an unattended launch of a repository recipe stands on the engine's trust: blocked on a ready
// untrusted engine, unsettled while no engine is ready and its last start or the newest resolve was untrusted (the
// next one may be trusted, or not), else clear.
func (o *engineOwner) recipeTrust() (blocked, unsettled bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.state == marotte.EngineReady {
		return o.untrusted, false
	}
	return false, o.untrusted || fingerprintUntrusted(o.latest)
}

// untrustedNow reports whether the running (or last) engine process was spawned untrusted; a stored trust change moves
// it only at the next spawn.
func (o *engineOwner) untrustedNow() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.untrusted
}

// codeIntelligenceNow reports whether the running (or last) engine process was spawned with KAS's code tool; a stored
// change moves it only at the next spawn.
func (o *engineOwner) codeIntelligenceNow() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.codeIntel
}

// agentMemoryMiBNow is the Agent command memory limit the running (or last) engine process was spawned with, which the
// commands it hosts start with; a stored change moves it only at the next spawn.
func (o *engineOwner) agentMemoryMiBNow() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.agentMemoryMiB
}

// throughputDegraded records why generation gen runs without the high throughput optimizations, when gen is the
// newest.
func (o *engineOwner) throughputDegraded(gen uint64, code marotte.ThroughputOff) {
	o.mu.Lock()
	newest := gen == o.gen
	if newest {
		o.throughputOff = code
	}
	o.mu.Unlock()
	if newest {
		o.publish()
	}
}

// isReady reports whether the engine is in its ready state now.
func (o *engineOwner) isReady() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.state == marotte.EngineReady
}

// status is the engine's state as GET /api/engine and engine_status carry it, and it sets marotte_engine_up from that
// state: statusMu orders the gauge's writes as it orders the snapshots, so the last write is the newest state.
func (o *engineOwner) status() marotte.EngineStatus {
	o.statusMu.Lock()
	defer o.statusMu.Unlock()
	busy := o.busyNow()
	held := o.configHeld()
	o.mu.Lock()
	defer o.mu.Unlock()
	obs.EngineUp(o.state == marotte.EngineReady)
	var off marotte.ThroughputOff
	if o.state == marotte.EngineReady {
		off = o.throughputOff
	}
	obs.EngineThroughputOff(string(off))
	o.statusSeq++
	st := marotte.EngineStatus{
		Version: marotte.EngineStatusVersion{BootMS: o.boot, Seq: o.statusSeq},
		State:   o.state,
		Since:   o.since,
		Restart: marotte.EngineRestart{Pending: len(o.reasons) > 0, Reasons: slices.Clone(o.reasons), ConfigUnreadable: held},
		Busy:    marotte.EngineBusy{Turns: busy.turns, Runs: busy.runs},

		Unavailable:       o.unavailable,
		HighThroughputOff: off,
		Untrusted:         o.untrusted,
	}
	if st.Restart.Reasons == nil {
		st.Restart.Reasons = []marotte.EngineReason{}
	}
	if st.Busy.Turns == nil {
		st.Busy.Turns = []marotte.EngineBusyTurn{}
	}
	if st.Busy.Runs == nil {
		st.Busy.Runs = []marotte.EngineBusyRun{}
	}
	if o.lastExit != nil {
		e := *o.lastExit
		st.LastExit = &e
	}
	return st
}

// publish takes a status snapshot even with no publish hook, because the snapshot is what moves marotte_engine_up.
func (o *engineOwner) publish() {
	st := o.status()
	if o.hooks.publish == nil {
		return
	}
	o.mu.Lock()
	o.heldPublished = st.Restart.ConfigUnreadable
	o.mu.Unlock()
	o.hooks.publish(&st)
}
