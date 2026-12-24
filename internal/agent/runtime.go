// Package agent coordinates the server's per-chat runtime: SSE fan-out, the one agent engine and the ACP sessions on
// it, POST /api/command dispatch, the workspace services (engine calls and observer passes), agent terminals, the
// browser shell shim, and the MCP runtime registry.
package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/keylock"
	"github.com/cplieger/go/sse/v2"
	"github.com/cplieger/marotte/internal/agentshell"
	"github.com/cplieger/marotte/internal/buffer"
	"github.com/cplieger/marotte/internal/coalesce"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/durable"
	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/keyedrate"
	"github.com/cplieger/marotte/internal/kirorelease"
	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/launchrule"
	"github.com/cplieger/marotte/internal/liveness"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/specapproval"
	"github.com/cplieger/marotte/internal/subject"
	"github.com/cplieger/marotte/internal/tabs"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/trigger"
)

// The client watchdog is three of them and liveness.AliveWindow two. A var only for tests.
var keepaliveInterval = liveness.Keepalive

// Renaming it silences their watchdog.
const keepaliveEventName = "heartbeat"

// specChangedWindow is the spec_changed coalescing window: marks inside it
// collapse into one broadcast when it closes.
const specChangedWindow = 500 * time.Millisecond

const (
	replayBufSize = 1024
	// replayTTL bounds the ring in time: an older frame is not replayed, and a longer absence gets a fresh hello plus a digest.
	replayTTL = 10 * time.Minute
	// replyMaxEvents caps one resume's replay; past it the hello says gap_budget and the client reconciles via the digest.
	replyMaxEvents = 256

	// outputBufferLimit is the subprocess output ring budget: 64 KB covers a 200x50 screen with ANSI.
	outputBufferLimit = buffer.DefaultOutputCap
)

type lifetime struct {
	kiroDefaultModel  defaultModelFields
	shutdownCtx       context.Context
	kiroModelDefaults modelDefaultsFields
	kiroHookStatus    *cachedField[bool]
	workRoot          *os.Root
	kiroTelemetry     *cachedField[bool]
	answerBy          func() time.Time
	shutdownCancel    context.CancelFunc
	effortDefaults    *effortDefaultsWriter
	done              chan struct{}
	configDir         string
	workDir           string
	agentShell        string
	uploadsDir        string
	sensitive         filebrowse.Sensitive
	inflight          workGroup
	loops             sync.WaitGroup
	lanes             sync.WaitGroup
	answerBudget      time.Duration
	admissionWait     time.Duration
	drainGate         sync.RWMutex
	draining          atomic.Bool
}

// answerDeadline is when a person's verb starting now must have answered.
func (lt *lifetime) answerDeadline() time.Time {
	if lt.answerBy != nil {
		return lt.answerBy()
	}
	return time.Now().Add(lt.answerBudget)
}

// goUnlessDraining runs fn on inflight unless Shutdown has begun, reporting whether it did.
func (lt *lifetime) goUnlessDraining(fn func()) bool {
	return lt.goClaimed(func() func() { return fn })
}

// afterUnlessDraining runs fn on inflight after d unless Shutdown has begun by then: a bare AfterFunc body runs off
// inflight, so Shutdown would neither wait for its writes nor order its inflight Adds before Wait. A nil lt, a
// fixture with no runtime, runs fn bare.
func (lt *lifetime) afterUnlessDraining(d time.Duration, fn func()) *time.Timer {
	if lt == nil {
		return time.AfterFunc(d, fn)
	}
	return time.AfterFunc(d, func() { lt.goUnlessDraining(fn) })
}

// goClaimed runs claim, then the work it returns on inflight, unless Shutdown has begun, reporting whether work
// started. claim runs under the drain gate, so what it takes is waited for by Shutdown and what a refusal leaves
// stays for Shutdown's own teardown. A nil work runs nothing.
func (lt *lifetime) goClaimed(claim func() (work func())) bool {
	lt.drainGate.RLock()
	defer lt.drainGate.RUnlock()
	if lt.draining.Load() {
		return false
	}
	work := claim()
	if work == nil {
		return false
	}
	lt.inflight.spawn(work)
	return true
}

// goLoopUnlessDraining runs fn on loops unless Shutdown has begun: for a goroutine started after New that lives
// until done, which Shutdown signals before it waits on loops.
func (lt *lifetime) goLoopUnlessDraining(fn func()) {
	lt.drainGate.RLock()
	defer lt.drainGate.RUnlock()
	if lt.draining.Load() {
		return
	}
	lt.loops.Go(fn)
}

// goLaneUnlessDraining runs fn on lanes unless Shutdown has begun: for an engine-lane consumer, which lives as long as
// its engine.
func (lt *lifetime) goLaneUnlessDraining(fn func()) {
	lt.drainGate.RLock()
	defer lt.drainGate.RUnlock()
	if lt.draining.Load() {
		return
	}
	lt.lanes.Go(fn)
}

// enterUnlessDraining holds inflight for the caller's own synchronous work unless Shutdown has begun; release ends
// the hold. Only this Add(1) is ordered before Shutdown's Wait (it is taken under the drain gate); an inflight Add
// the work makes later is legal because the held count keeps inflight above zero until release.
func (lt *lifetime) enterUnlessDraining() (release func(), ok bool) {
	lt.drainGate.RLock()
	defer lt.drainGate.RUnlock()
	if lt.draining.Load() {
		return nil, false
	}
	lt.inflight.add(1)
	return lt.inflight.done, true
}

// admitUnlessDraining serves next held on inflight (enterUnlessDraining), answering 503 once Shutdown has begun. A nil
// lt, a fixture with no runtime, serves next bare. Never around a stream Shutdown ends only after its inflight wait:
// the stream would hold that wait to its deadline.
func (lt *lifetime) admitUnlessDraining(next http.Handler) http.Handler {
	if lt == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		release, ok := lt.enterUnlessDraining()
		if !ok {
			writeShuttingDown(w)
			return
		}
		defer release()
		next.ServeHTTP(w, r)
	})
}

// derivedContext returns a cancellable child of the process lifetime, for
// work that must outlive the request that started it.
func (lt *lifetime) derivedContext() (context.Context, context.CancelFunc) {
	return context.WithCancel(lt.shutdownCtx)
}

// TurnContext returns a turn's context and the teardown to defer. Detached from reqCtx's cancellation (the
// POST context dies on return) but keeping its values, and waiting for the engine as a read's request does not;
// shutdown re-attaches via AfterFunc.
func (lt *lifetime) TurnContext(reqCtx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(marotte.WithEngineWait(context.WithoutCancel(reqCtx)))
	stop := context.AfterFunc(lt.shutdownCtx, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

// InflightAdd increments the inflight counter Shutdown waits on.
func (lt *lifetime) InflightAdd(delta int) {
	lt.inflight.add(delta)
}

// InflightDone decrements the inflight counter.
func (lt *lifetime) InflightDone() {
	lt.inflight.done()
}

// GoUnlessDraining is goUnlessDraining for the command layer's background work.
func (lt *lifetime) GoUnlessDraining(fn func()) bool { return lt.goUnlessDraining(fn) }

type bridges struct {
	mgr *bridgeManager
}

// bus groups the SSE transport (cplieger/go/sse and its scope route), the connect replay and pending permissions.
type bus struct {
	fanout *sse.Hub
	// scope is fanout's ScopeHandler, the one writer of a live connection's scope.
	scope        http.Handler
	pendingPerms *pendingPermsTracker
	// presence receives the hub's connect feed and client acks (alive_route.go); nil drops both.
	presence presenceTable `wiring:"optional"`
	// steers is the record of mid-turn steers and KAS's buffer the connect replay serves; separate wire objects from pendingPerms.
	steers *steerRecords
	// chatStatus holds each chat's last self-declared status (chat_status.go).
	chatStatus *chatStatusCache
	// stageStatusDesc records a declared description on the open turn, for the agent_finished push.
	stageStatusDesc func(marotte.ChatID, string)
	// settleNotice ends the notices announcing an ask that settled (bridgeCoordinator.settleNotice).
	settleNotice func(subj marotte.PushSubject, ask string)
	// ownStopped reports a stop requested during the chat's current turn (turnRegistry.ownStopped).
	ownStopped func(marotte.ChatID) bool
	// askSettled hears that one of a chat session's asks settled (bridgeCoordinator.finishAskSettled).
	askSettled func(marotte.ChatID)
	// observe sees every event before it is published (Runs.noteRunEvent); it must not block.
	observe func(*marotte.ServerEvent)
	// runAsk hears each of a run's asks open and settle (Runs).
	runAsk runAskListener
	// searches is the running grep_search and file_search calls, ended by a turn cancel, a run's end or their session's.
	searches searchCancels
	// legacyConnects and v3Connects count connects by wire generation; a legacy one (no SSE-Wire header) is an
	// old bundle still running. Observability only.
	legacyConnects atomic.Uint64
	v3Connects     atomic.Uint64
	// closeAfter cuts the next connection after that many frames (sse_probe.go). Test-only.
	closeAfter atomic.Int64
}

// runAskListener hears a workflow step's ask open and settle, by run, node and ask id.
type runAskListener interface {
	askOpened(workflowID, nodeID string, askID int64)
	askSettled(workflowID, nodeID string, askID int64)
}

// Runtime is the central coordinator.
type Runtime struct {
	steerQueue steerQueue
	// teardownHook runs between cleanupChatState's steps, so a test can park a teardown; nil in production.
	teardownHook atomic.Pointer[func(step string)]
	// unowned is the session the last unowned-frame warning named.
	unowned lastUnowned
	// subagents is each sub-agent session's open turn under its parent chat.
	subagents *subagentLogs

	push      pushService
	chatStore chatRecords
	mcpConfig mcpNameSets
	// mcpRender carries an MCP wait change to KAS; nil leaves it for the next MCP render.
	mcpRender kasMCPRenderer
	// debugLogs and setDebugLogs read and move the process log level; nil leaves a debug-logs change for a restart.
	debugLogs    func() bool
	setDebugLogs func(on bool)
	lifecycle    *lifetime
	bridge       *bridges
	bus          *bus
	coord        *bridgeCoordinator
	// peerHolds keeps the frames of a chat another chat's message woke until that chat is resident.
	peerHolds peerHolds
	// localChildren wakes a peer hold whose target, a session a chat's agent created, got its chat.
	localChildren localChildren
	// versions is the digest registry: workspace stores and the chat store mint into it, the resolver and REST envelopes read it.
	versions *subject.Versions
	// digestSlots bounds concurrent digest resolutions (digestConcurrency).
	digestSlots digestSemaphore
	// digestHook runs inside a held slot; nil in production.
	digestHook func()

	catalog *catalog
	// slash is the slash menu, steeringIssues KAS's steering issues; both re-sent by KAS every session.
	slash          *slashCatalog
	slashRefresh   *slashRefresher
	steeringIssues *steeringIssues
	mcpRegistry    *mcpRegistry
	shellMgr       *shellManager
	environments   *environmentList
	// signInHealth owns the Kiro sign-in's state every surface reports.
	signInHealth       *signInHealth
	chatHandlers       map[string]chatHandler
	workspaceHandlers  map[string]workspaceHandler
	askHandlers        map[string]askHandler
	sessUpdateHandlers map[marotte.ACPUpdateKind]sessionUpdateHandler
	runStepHandlers    map[marotte.ACPUpdateKind]sessionUpdateHandler
	subagentHandlers   map[marotte.ACPUpdateKind]sessionUpdateHandler
	noopMethods        map[string]struct{}
	dispatcher         *command.Dispatcher
	translator         *translate.Translator
	// config owns the KAS configuration surface.
	config *Settings
	// engine is the one agent engine; router places its frames no session lane claims.
	engine *engineOwner
	router *engineRouter
	signin signinLink
	// standing is the configuration standing and agent load errors the Docs tab shows (config_standing.go).
	standing *configStanding
	// runs owns the workflow-run surface.
	runs *Runs
	// prune is the step-log prune's state (step_prune.go).
	prune     *stepPruner
	runRoutes *runRoutes
	inbound   *inbound
	// specs coalesces spec-directory marks into spec_changed broadcasts.
	specs         *coalesce.Notifier[string]
	replay        *replay
	sessionReaper *kirosession.Reaper
	lines         *buffer.LineTracker
	agentTerms    *agentTerminals
	// mcpApps is the mounted MCP App views (mcp_app_mount.go).
	mcpApps      *mcpAppMounts
	hookTriggers *hookTriggers

	// tabs is the open-tab set and the membership coordinator; nil without a store (unavailable). Held only for retention.
	tabs       *tabs.Store
	membership *command.Membership
	// rules is the rule engine (SetRuleEngine); nil before composition wires it.
	rules ruleEngine `wiring:"optional"`
	// ruleTests is Test this rule's per-Bot rate limit.
	ruleTests *keyedrate.Limiter
	// botImports is Import a Bot file's per-Bot rate limit.
	botImports *keyedrate.Limiter

	// specApprovals is the spec-phase approval record; nil means unavailable.
	specApprovals *specapproval.Store

	// steerLedger records the steers this server sent: the only way to tell the user's words from a workflow's in the same KAS buffer.
	steerLedger *command.SteerLedger

	// codeIntel holds the code-intelligence activation inputs (code_intel.go).
	codeIntel atomic.Pointer[codeIntelWiring]
	// locksHook runs when the governance lock map moves, after the runtime's own
	// follow-ups; nil when the composition root wires none.
	locksHook func(context.Context)
	// trustHook is WithEngineTrustHook's value; nil when the composition root wires none.
	trustHook func(ctx context.Context, untrusted bool) error
	// powersBackend is WithPowers' value, read once into powers.
	powersBackend powersBackend
	powers        *powersSurface
	// acpArgs are the filtered operator launch flags (WithACPArgs), the engine's.
	acpArgs []string
	// build is the embedded bundle's stamp (WithBuild), stated on every connect.
	build       string
	sessionSeen sessionBaseline
	processLive processLive
	// codeIndex is kiro-cli's latest code-index status per workspace root (code_index.go).
	codeIndex codeIndexStatuses
	// kiroNotices is the latest list of Kiro service notices (kiro_notices.go).
	kiroNotices kiroNotices
	// configDoc owns whether config.json reads and the values every spawn, restart decision and session door read.
	configDoc lastReadable
	// bootPass guards the boot observer pass (onEngineReady).
	bootPass sync.Once
	// sessionExportMu serializes session exports: KAS writes each to a fixed file name per process.
	sessionExportMu sync.Mutex
	ciBusy          atomic.Bool
}

// Option configures optional Runtime parameters.
type Option func(*Runtime)

// WithConfigDir sets the configuration directory for permissions,
// checkpoints, and ignore rules.
func WithConfigDir(dir string) Option {
	return func(h *Runtime) { h.lifecycle.configDir = dir }
}

// WithSensitive sets the deny list every agent file read, write, listing and search refuses, as the file browser does.
func WithSensitive(s filebrowse.Sensitive) Option {
	return func(h *Runtime) { h.lifecycle.sensitive = s }
}

// WithBuild sets the stamp of the bundle this process serves (buildstamp.Read over its static
// tree); absent, connect states "" and no page reloads for it.
func WithBuild(stamp string) Option {
	return func(h *Runtime) { h.build = stamp }
}

// WithACPArgs sets the operator kiro-cli flags appended to the agent engine's argv, pre-filtered by bridge.ParseACPArgs.
func WithACPArgs(args []string) Option {
	return func(h *Runtime) { h.acpArgs = args }
}

// WithTelemetryOffEnv names the kiro-cli telemetry opt-out variable set in marotte's environment ("" for none),
// which locks kiro-cli telemetry off from the first engine spawn.
func WithTelemetryOffEnv(name string) Option {
	return func(h *Runtime) { h.config.governance.setTelemetryOffVar(name) }
}

// WithGovernanceLocksHook wires a callback for when the governance lock map moves, for locks living outside
// the runtime; it reads the locks itself (Settings.GovernanceLocks).
func WithGovernanceLocksHook(fn func(context.Context)) Option {
	return func(h *Runtime) { h.locksHook = fn }
}

// WithEngineTrustHook wires a callback run on the engine supervisor before each spawn with whether that spawn is
// untrusted, so it must not block on the engine. It runs before the process starts, so no session of that spawn opens
// before it returns; an error fails that start, which the supervisor retries with backoff.
func WithEngineTrustHook(fn func(ctx context.Context, untrusted bool) error) Option {
	return func(h *Runtime) { h.trustHook = fn }
}

// WithLaunchRules wires the launch-rule store; absent, the launch-rule routes are not registered.
func WithLaunchRules(st *launchrule.Store) Option {
	return func(h *Runtime) { h.runs.launchRules = st }
}

// WithServerAddr names the host:port a process in the container reaches marotte's server at, which a run-attention
// wake names the health read at; absent, a wake names no read.
func WithServerAddr(addr string) Option {
	return func(h *Runtime) { h.runs.attention.serverAddr = addr }
}

// WithRunLeases wires the durable run-lease store. Absent falls back to memory (a lease carries the run's clock);
// this adds restart survival.
func WithRunLeases(st *runlease.Store) Option {
	return func(h *Runtime) { h.runs.leases = st }
}

// tabLister reads st's open tabs; nil without a store.
func tabLister(st *tabs.Store) func() []marotte.TabSubject {
	if st == nil {
		return nil
	}
	return func() []marotte.TabSubject { t, _ := st.List(); return t }
}

// WithTabs wires the open-tab set, enabling the tab commands, tabs_changed and retention's predicate.
// Absent, tab commands answer unavailable.
func WithTabs(st *tabs.Store) Option {
	return func(h *Runtime) { h.tabs = st }
}

// WithSpecApprovals wires the spec-phase approval record; absent, approve_spec_phase is unavailable.
func WithSpecApprovals(st *specapproval.Store) Option {
	return func(h *Runtime) { h.specApprovals = st }
}

// WithVersions wires the shared subject registry; absent, the runtime mints into a private one.
func WithVersions(v *subject.Versions) Option {
	return func(h *Runtime) { h.versions = v }
}

// WithPush wires the push notification service at construction time.
func WithPush(p pushService) Option {
	return func(h *Runtime) { h.push = p }
}

// WithPresence wires the push presence table; absent, every push is sent (fail-open).
func WithPresence(p presenceTable) Option {
	return func(h *Runtime) { h.bus.presence = p }
}

// WithMCPConfig wires the MCP config store, whose name sets attribute statuses and gate live control.
func WithMCPConfig(c mcpNameSets) Option {
	return func(h *Runtime) { h.mcpConfig = c }
}

// WithKASMCPRenderer wires the re-render that carries the MCP wait setting to open chats.
func WithKASMCPRenderer(r kasMCPRenderer) Option {
	return func(h *Runtime) { h.mcpRender = r }
}

// WithDebugLogs wires the process log level a debug_logs change moves: current reports it (logctl.Debug), set
// moves it (logctl.SetDebug).
func WithDebugLogs(current func() bool, set func(on bool)) Option {
	return func(h *Runtime) { h.debugLogs, h.setDebugLogs = current, set }
}

// WithSessionReaper wires the KAS session reaper a chat delete, an ended observer pass and the run-log sweep read.
func WithSessionReaper(r *kirosession.Reaper) Option {
	return func(h *Runtime) { h.sessionReaper = r }
}

// New constructs a Runtime over the agent engine source resolves; tool authorization is Cedar's. ctx is the required
// lifetime (nil panics in context.WithCancel); Shutdown cancels the runtime's own child. chatStore is required too.
// The engine starts once the runtime is built: at once for an unmanaged kiro-cli, when the managed install is active.
// A nil source never starts one.
func New(ctx context.Context, workDir string, source EngineSource, chatStore chatRecords, opts ...Option) *Runtime {
	if source == nil {
		source = noEngine{}
	}
	// The bus exists before its hub so the presence hook can close over it.
	sseP := &bus{
		pendingPerms: newPendingPermsTracker(),
		steers:       newSteerRecords(),
		chatStatus:   newChatStatusCache(),
	}
	// MustNew: every option is constant, so a bad set is a build defect the first test catches. The write timeout
	// is explicit so the listener's TCP_USER_TIMEOUT and the presence window agree.
	sseP.fanout = sse.MustNew(
		sse.WithReplay(replayBufSize),
		sse.WithReplayTTL(replayTTL),
		sse.WithReplyMaxEvents(replyMaxEvents),
		sse.WithKeepalive(keepaliveInterval),
		sse.WithKeepaliveEvent(keepaliveEventName),
		sse.WithWriteTimeout(liveness.AliveWindow),
		sse.WithReconnectDelay(liveness.ReconnectDelay),
		sse.WithPresence(func(ev sse.PresenceEvent) { sseP.forwardPresence(&ev) }),
	)
	// It fails only on a nil authorize, a build defect like a bad MustNew option.
	scope, err := sseP.fanout.ScopeHandler(ownsConnection)
	if err != nil {
		panic(err)
	}
	sseP.scope = scope
	lc := &lifetime{
		workDir:           workDir,
		uploadsDir:        marotte.DefaultUploadDir,
		done:              make(chan struct{}),
		kiroTelemetry:     newCachedField(kiroSettingsPath(), kiroTelemetryKey, kiroTelemetryDefault),
		kiroHookStatus:    newCachedField(kiroSettingsPath(), marotte.KiroHookStatusKey, true),
		kiroDefaultModel:  newDefaultModelFields(workDir),
		kiroModelDefaults: newModelDefaultsFields(workDir),
		effortDefaults: &effortDefaultsWriter{
			run:  &kirorelease.Runner{Path: source.CLIPath, Env: source.Env, Allow: source.EnvAllow()},
			path: source.CLIPath,
		},
		answerBudget:  defaultAnswerBudget,
		admissionWait: command.AdmissionWait,
		agentShell:    resolveAgentShell(),
	}
	lc.shutdownCtx, lc.shutdownCancel = context.WithCancel(ctx)
	// Best-effort: an unopenable workDir fails closed at the handlers, not at construction.
	if root, err := os.OpenRoot(workDir); err != nil {
		slog.Error("workspace root: open failed; agent filesystem requests will be refused",
			"work_dir", workDir, "error", err)
	} else {
		lc.workRoot = root
	}

	// Locals first, so the run surface names its two collaborators rather than a *Runtime.
	bridgeP := &bridges{mgr: newBridgeManager()}
	configP := newSettings(lc, nil) // broadcast assigned below, with the rest
	runs := &Runs{
		bridges:   bridgeP.mgr,
		lifecycle: lc,
		workDir:   workDir,
		chats:     chatStore,
		perms:     sseP,
		bus:       sseP,

		cancelRetryBase:       defaultCancelRetryBase,
		sweepRetryBase:        defaultSweepRetryBase,
		releaseRetryBase:      defaultReleaseRetryBase,
		orphanResumeDelay:     defaultOrphanResumeDelay,
		healBaseDelay:         defaultHealBaseDelay,
		now:                   time.Now,
		unattendedAskBudget:   unattendedApprovalBudget,
		unattendedPauseBudget: unattendedApprovalBudget,
		mutations:             newRunMutations(),
		hosts:                 keylock.New(cmp.Compare[string]),
		resumes:               keylock.New(cmp.Compare[string]),
		launchLocks:           keylock.New(cmp.Compare[string]),
		sweep:                 gateSweep{turns: keylock.New(cmp.Compare[string])},
		attention:             newRunAttention(),
	}
	runs.attention.host = runs
	runs.recipes.refreshed = func() {
		runs.bus.Broadcast(lc.shutdownCtx, marotte.NewEvent(marotte.EventRecipesChanged, "", marotte.RecipesChangedPayload{}))
	}

	h := &Runtime{
		lifecycle:      lc,
		bridge:         bridgeP,
		bus:            sseP,
		runs:           runs,
		config:         configP,
		chatStore:      chatStore,
		catalog:        &catalog{},
		slash:          newSlashCatalog(),
		slashRefresh:   &slashRefresher{},
		steeringIssues: newSteeringIssues(),
		versions:       &subject.Versions{},
		digestSlots:    newDigestSemaphore(digestConcurrency),
		chatHandlers:   make(map[string]chatHandler),
		noopMethods:    make(map[string]struct{}),
		mcpApps:        newMcpAppMounts(lc.afterUnlessDraining),
		ruleTests:      keyedrate.New(keyedrate.Config{Burst: ruleTestsPerMinute, Every: time.Minute / ruleTestsPerMinute}),
		botImports:     keyedrate.New(keyedrate.Config{Burst: botImportsPerMinute, Every: time.Minute / botImportsPerMinute}),
	}
	h.mcpApps.counter = h.recordAppCounter
	// Options may write the run surface's two stores, so they run after it exists.
	for _, o := range opts {
		o(h)
	}
	if h.push != nil {
		h.push.SetFrames(func(chatID marotte.ChatID, n marotte.NotificationPayload) {
			sseP.emit(marotte.NewEvent(marotte.EventNotification, chatID, n))
		})
	}
	// After the options and before anything can mint.
	sseP.pendingPerms.versions = h.versions
	sseP.steers.versions = h.versions
	sseP.chatStatus.versions = h.versions
	runs.asks.versions = h.versions
	runs.asks.epoch = h.Epoch
	runs.signInAsks = h.signin.asks
	runs.leaseStore().BindInventory(h.versions, sseP.announceLiveRun)
	// After the options, so the leases are the durable store's: the first pending_snapshot names every run.
	runs.asks.seed(runs.leaseStore().List())
	h.catalog.versions = h.versions
	h.slash.refresh = h.RefreshSlashCommands
	// Construction, then wiring, never interleaved: roles bind by value, so a nil at the literal stays nil.
	// TestNew_EveryTranslateRoleIsWired pins it.
	h.router = newEngineRouter()
	h.router.replayOpen = runs.stepReplays.isOpen
	hooks := h.engineHooks()
	h.engine = newEngineOwner(source, lc, &hooks)
	lc.kiroDefaultModel.untrusted, lc.kiroModelDefaults.untrusted = h.engine.untrustedNow, h.engine.untrustedNow
	runs.engine, runs.router = h.engine, h.router
	runs.answerEarly = h.answerEarly
	if h.sessionReaper != nil {
		runs.store = h.sessionReaper
	}
	h.prune = newStepPruner(h)
	runs.doorSettings = h.readSessionSettings
	bridgeP.mgr.closeSession = h.closeSession
	runs.mutations.covered = func(wf string) bool { return runs.bounded(wf) || (runs.log != nil && runs.log.hasOpen(wf)) }
	runs.mutations.executing = runs.bounded
	runs.mutations.inspect = runs.observeInspected
	runs.mutations.ctx = func() context.Context { return lc.shutdownCtx }
	runs.mutations.after = lc.afterUnlessDraining
	runs.mutations.onSettle(h.engine.poke)
	standingScope, _ := translate.DocKeyFromAbs(filepath.Join(workDir, ".kiro"))
	h.standing = newConfigStanding(lc, standingScope, func(c context.Context) (json.RawMessage, error) {
		return h.engine.workspaceConfigurationRaw(c, []string{workDir})
	}, func(c context.Context) {
		sseP.Broadcast(c, marotte.NewEvent(marotte.EventConfigStandingChanged, "", marotte.ConfigStandingChangedPayload{}))
	})
	h.runRoutes = &runRoutes{runs: runs, epoch: h.Epoch}
	h.mcpRegistry = newMCPRegistry(h.engine, sseP, lc, h.mcpConfig, mcpStamps{versions: h.versions, epoch: h.Epoch}, func(c marotte.ChatID) (marotte.SessionID, bool) {
		if b := bridgeP.mgr.get(c); b != nil {
			return b.SessionID(), true
		}
		return "", false
	}, configP.setMCPRegistry)
	runs.dropMCPSessions = h.mcpRegistry.dropSessions
	runs.resetFailedMCP = h.mcpRegistry.resetFailedForLaunch
	h.powers = &powersSurface{
		backend: h.powersBackend, engine: h.engine,
		broadcast: sseP.Broadcast,
		locks:     configP.GovernanceLocks, adminKnown: configP.adminPolicyKnown,
		refreshAdmin: configP.refreshAdminPolicy,
		detach:       lc.TurnContext, wake: make(chan struct{}, 1),
	}
	h.replay = &replay{
		chats: chatStore, lifetime: lc, workDir: workDir,
		projections: map[marotte.ChatID]*loadProjection{},
		broadcast:   sseP.Broadcast,
	}
	if lc.configDir != "" {
		runs.useLog(newRunLog(lc.configDir))
	}
	h.coord = newBridgeCoordinator(h)
	h.coord.onAttentionClosed, h.coord.onAttentionRead = runs.attention.closed, runs.attention.read
	h.coord.onTurnCompleted = runs.attention.unblock
	h.coord.onSessionRetired = h.mcpApps.endChat
	if runs.log != nil {
		runs.log.steps = h.coord.turns
	}
	h.coord.turns.onIdle = func(chatID marotte.ChatID, rev marotte.LiveRev) {
		if !marotte.IsRunHostChat(chatID) {
			h.coord.broadcast(context.Background(), marotte.NewEvent(marotte.EventTurnIdle, chatID, marotte.TurnIdlePayload{LiveRev: rev}))
		}
		h.engine.poke()
		h.coord.releaseIfUnheld(chatID)
	}
	h.coord.reconcileSessions = func(ctx context.Context, deadline time.Time) {
		h.reconcileSessionSettings(ctx, "session settings", deadline)
	}
	h.coord.compact = newCompactPresses(h.coord)
	sseP.stageStatusDesc = h.coord.turns.stageStatusDescription
	sseP.settleNotice = h.coord.settleNotice
	sseP.ownStopped = h.coord.turns.ownStopped
	sseP.askSettled = h.coord.finishAskSettled
	h.coord.readBound = newReadBound(h.chatStore.ReadBound, runs.RunReadBound, noticeRunBoundTimeout)
	sseP.runAsk = runs
	// Built here because coord and the ignore matcher do not exist at the literal. Workspace-global: spec mode
	// writes its documents from its own session, but a run step or another chat can write the same spec.
	h.specs = coalesce.New(specChangedWindow, func(dir string) {
		sseP.Broadcast(context.Background(), marotte.NewEvent(marotte.EventSpecChanged, "", marotte.SpecChangedPayload{Dir: dir}))
	})
	secrets, secretsErr := openSecretStore(lc.configDir)
	h.inbound = &inbound{
		lifetime: lc, coord: h.coord,
		bus: sseP, specs: h.specs,
		signIns: h.mcpRegistry, stepRun: h.router.StepRun,
		secrets: secrets, secretsErr: secretsErr,
		openTabs: tabLister(h.tabs),
	}
	h.mcpRegistry.clientSecrets, h.mcpRegistry.credentials = h.inbound.secrets != nil, h.inbound.secrets.Credentials
	h.shellMgr = newShellManager(lc.shutdownCtx, workDir)
	h.environments = newEnvironmentList()
	h.lines = buffer.NewLineTracker()
	h.agentTerms = newAgentTerminals(bridgeP.mgr, lc, sseP.Broadcast, h.coord.turns.currentTurn, source.EnvAllow())
	h.agentTerms.memoryMiB = h.engine.agentMemoryMiBNow
	// A method value on the built Runtime (load_projection.go).
	h.replay.onProjection = h.replay.swapProjectedTranscript
	h.replay.underLifecycle = func(ctx context.Context, chatID marotte.ChatID, fn func() error) error {
		return h.coord.turns.withLifecycle(ctx, chatID, func(*chatLifecycle) error { return fn() })
	}
	runs.servedModels = h.servedModels
	runs.coord = h.coord
	sseP.observe = runs.noteRunEvent
	configP.engine = h.engine
	configP.observe = h.observe
	h.mcpRegistry.observe = h.observe
	configP.sessionRoots = h.sessionRoots
	configP.broadcast = sseP.Broadcast
	configP.onLocksChanged = h.onGovernanceLocksChanged
	configP.onDeviceMemoryChanged = h.reloadOpenChatsOnLessMemory
	configP.onGatewayKeyChanged = func() { h.coord.releaseResends(resendGatewayKey) }
	configP.onAdminResolved = h.powers.requestSync

	// Before both consumers.
	h.steerLedger = command.NewSteerLedger()
	runs.steers = newStepSteers(sseP.steers, h.steerLedger)
	runs.steers.engine = h.engine
	h.steerQueue = steerQueue{recs: sseP.steers, coord: h.coord, locks: keylock.New(cmp.Compare[marotte.ChatID]), steps: runs.steers}
	// After the literal: steerQueue is a value, so the copy the step side holds must carry steps.
	runs.steers.queue = h.steerQueue
	sseP.steers.onRunFacts = func(chatID marotte.ChatID) { h.coord.spawnRun(func() { h.coord.runFactsChanged(chatID) }) }
	h.coord.steerFacts = sseP.steers.runFacts
	h.coord.takeEntryFates = sseP.steers.takeEntryFates
	h.wireSteerRecords()
	h.hookTriggers = newHookTriggers(lc.shutdownCtx, configP.hooksListRaw, lc.goUnlessDraining)
	h.replay.hookTriggers, runs.hookTriggers = h.hookTriggers, h.hookTriggers
	h.subagents = newSubagentLogs(chatStore, sseP)
	h.translator = translate.New(h.translateRoles())
	h.coord.compact.begin = h.translator.BeginPressCompaction
	h.steerLedger.OnUnqueued(h.translator.SteerUnqueued)
	runs.translate = h.translator
	h.dispatcher = command.New()
	runs.notifyChat = func(ctx context.Context, chat marotte.ChatID, text string) (command.NotifyReceipt, error) {
		return h.dispatcher.Notify(ctx, chat, text, &marotte.Caller{Kind: marotte.CallerKindMarotte, Label: "marotte"}, command.NotifyOptions{})
	}
	h.registerCommandHandlers()
	runs.runEnded = h.membership.WakeRetention
	h.initDispatch()
	h.signin.onChange(h.onSignInChange)
	h.shellMgr.account = h.signin.readingAccount
	h.signin.onChange(h.onShellAccountChange)
	h.kiroNotices.boot = h.engine.boot
	h.signInHealth = newSignInHealth(lc, h.signin, h.engine.boot,
		func(ctx context.Context, s marotte.SignInHealth) {
			sseP.Broadcast(ctx, marotte.NewEvent(marotte.EventSignInHealth, "", s))
		},
		func(ctx context.Context, n *marotte.NotificationPayload) { h.coord.Notify(ctx, "", n) })
	runs.signIn = h.signInHealth
	configP.kiroAccount = h.kiroAccountSignedIn
	runs.gate.wire(h.signin.answerability())
	h.signin.onAnswerability(runs.gateMoved)
	requireCollaborators(h)
	h.sessionSeen.chat, _ = h.sessionFingerprint(lc.shutdownCtx)
	lc.loops.Go(func() { h.powers.syncLoop(lc.shutdownCtx, lc.done) })
	lc.loops.Go(func() { runs.attention.loop(lc.done) })
	h.engine.start()
	return h
}

// resolveAgentShell is the agent shell's link, or "" with one WARN when the image lacks it.
func resolveAgentShell() string {
	link := agentshell.Resolve(agentshell.Path, os.Executable)
	if link == "" {
		slog.Warn("agent shell: the agent's commands run at the engine's CPU priority and out-of-memory rank",
			"reason", "the link is missing or does not point to this binary", "path", agentshell.Path)
	}
	return link
}

// sessionRoots is the workspace roots a chat session door opens over: its cwd, then the additional directories.
func (rt *Runtime) sessionRoots(ctx context.Context) []string {
	return append([]string{rt.lifecycle.workDir}, rt.readSessionSettings(ctx).AdditionalDirectories...)
}

// MCPRegistry returns the MCP runtime registry as a RouteRegistrar.
func (rt *Runtime) MCPRegistry() RouteRegistrar { return rt.mcpRegistry }

// EngineReady is closed once the first agent engine is ready; it never closes when none can start.
func (rt *Runtime) EngineReady() <-chan struct{} { return rt.engine.firstReady }

// RefreshConfigStanding re-reads the configuration standing and returns at once. The file-change reaction calls it
// after marotte writes a skill or agent file, so the loaded set judges the new bytes.
func (rt *Runtime) RefreshConfigStanding() { rt.standing.refetchSoon() }

// MCPSnapshot returns, sorted by name, every MCP server some session has connected, whatever its row shows.
func (rt *Runtime) MCPSnapshot() []marotte.MCPSnapshotServer {
	names := rt.mcpRegistry.connectedNames()
	out := make([]marotte.MCPSnapshotServer, 0, len(names))
	for _, n := range names {
		out = append(out, marotte.MCPSnapshotServer{Name: n})
	}
	return out
}

// SetMCPOnChange wires a callback fired on every MCP registry change (main.go regenerates environment.md).
func (rt *Runtime) SetMCPOnChange(fn func()) { rt.mcpRegistry.setOnChange(fn) }

// SetPreSessionOpen wires a callback run synchronously before each chat session door (refreshing `environment.md`,
// which KAS reads as steering at the door), so it must be fast; its error fails the open before any door. It lives on
// the coordinator, which would otherwise capture a nil at construction.
func (rt *Runtime) SetPreSessionOpen(fn func(context.Context) error) { rt.coord.preSessionOpen = fn }

// SetEventRuleChecker installs the save-time forge reads of an event rule; unset, an event rule save is refused.
// It is set after construction because the forge connections are built from the runtime, and before the routes serve.
func (rt *Runtime) SetEventRuleChecker(c eventRuleChecker) { rt.runs.eventRules = c }

// SetTriggerBudget installs the budget an enabled event rule's save is priced against, before the routes serve.
func (rt *Runtime) SetTriggerBudget(b *trigger.Budget) { rt.runs.triggerBudget = b }

// SetChatSteering installs the chat-only steering renderer, on the coordinator for SetPreSessionOpen's reason.
func (rt *Runtime) SetChatSteering(fn func(context.Context) []marotte.ClientSteeringDoc) {
	rt.coord.chatSteering = fn
}

// RegisterRoutes wires /api/events (SSE), /api/command (POST) and /api/shell/ws (WebSocket PTY).
func (rt *Runtime) RegisterRoutes(mux *http.ServeMux) {
	mux.Handle("/api/events", rt.refuseWhenDraining(http.HandlerFunc(rt.handleSSE)))
	mux.Handle("/api/command", rt.lifecycle.admitUnlessDraining(rt.dispatcher))
	// Behind the same drain gate, under a RouteTimeout so a resolution parked on a lock frees its slot.
	mux.Handle("POST /api/sync", rt.lifecycle.admitUnlessDraining(
		httpreply.RouteTimeout(rt.digestHandler(), digestTimeout, "digest timed out"),
	))
	// Not drain-gated: a late receipt changes nothing.
	mux.HandleFunc("POST /api/events/alive", rt.handleAlive)
	mux.HandleFunc("POST /api/events/view", rt.handleView)
	mux.HandleFunc("POST /api/events/notice", rt.handleNotice)
	// A plain path, so a wrong method gets the scope handler's own 405 (sse docs/wire.md). Not drain-gated: a live
	// stream may still narrow, and after the hub's Shutdown the handler answers 404 scope_conn.
	mux.Handle("/api/events/scope", rt.bus.scope)
	mux.HandleFunc("/api/shell/ws", rt.shellMgr.handleWS)
	mux.HandleFunc("POST /api/shell/restart", rt.handleShellRestart)
	mux.HandleFunc("/api/file-changes", rt.handleFileChanges)
	rt.config.registerKnowledgeRoutes(mux)
	rt.config.registerMemoryRoutes(mux)
	rt.config.registerCodeReviewRoutes(mux)
	rt.config.registerHooksRoutes(mux)
	rt.config.registerGovernanceRoutes(mux)
	rt.powers.register(mux)
	rt.runRoutes.register(mux)
	rt.registerEngineRoutes(mux)
	rt.registerEnvironmentRoutes(mux)
	rt.registerSubagentRoutes(mux)
	rt.registerBotRoutes(mux)
	rt.registerMcpAppRoutes(mux)
	// The pre-session catalog (kiro-cli 2.14 _kiro/config/template).
	mux.HandleFunc("GET /api/config-template", rt.handleConfigTemplate)
	mux.HandleFunc("GET /api/sessions", rt.handleSessionList)
	mux.HandleFunc("GET /api/chats/{id}/kiro-session", rt.handleKiroSessionExport)
	// A GET, but reading a running merge an ended process left resumes it.
	mux.Handle("GET /api/chats/{id}/merges/{op}", rt.lifecycle.admitUnlessDraining(http.HandlerFunc(rt.dispatcher.ServeMergeStatus)))
	mux.HandleFunc("GET /api/slash-commands", rt.handleSlashCommands)
	mux.HandleFunc("GET /api/steering/issues", rt.handleSteeringIssues)
}

// Shutdown drains in-flight prompts and stops the agent engine, bounded by ctx. The engine stops before the
// inflight wait, since a stuck Call returns only through the engine's teardown. ctx is the only bound:
// httpserver.Run's pre-drain hook is synchronous. The error names the first wait to exceed it.
func (rt *Runtime) Shutdown(ctx context.Context) error {
	slog.Info("agent runtime draining")
	rt.lifecycle.drainGate.Lock()
	rt.lifecycle.draining.Store(true)
	rt.lifecycle.drainGate.Unlock()

	// 0. Stop the tickers first, so no late sweep races the engine's teardown.
	select {
	case <-rt.lifecycle.done:
		// Already closed (re-entrant shutdown in tests).
	default:
		close(rt.lifecycle.done)
	}

	// 1. Stop the engine so in-flight Calls unblock, the cause claimed first on every chat: one stop for every session.
	bridges := rt.bridge.mgr.drain()
	for chatID := range bridges {
		rt.coord.claimShutdownCause(chatID)
	}
	teardownErr := rt.engine.stop(ctx)

	// 1a. Cancelled after the drain: drain() empties the map first, so no session reaches the death closer with a dead context.
	rt.lifecycle.shutdownCancel()

	// 1c. Unblock pending browser pushes rather than draining their 10s timeouts.
	if rt.push != nil {
		rt.push.Close()
	}

	// Each wait below is bounded by ctx; an expired one is abandoned, not cancelled.

	// 1d. After the cancel, which ends a generation spawned too late for step 1, so every lane's channel closes.
	lanesErr := awaitBounded(ctx, "engine lanes", rt.lifecycle.lanes.Wait)
	if teardownErr == nil {
		teardownErr = lanesErr
	}

	// 2. Wait for in-flight prompt handlers to clean up. Never after an unjoined lane, whose next inflight Add would race Wait.
	if lanesErr == nil {
		if handlersErr := awaitBounded(ctx, "in-flight handlers", rt.lifecycle.inflight.wait); teardownErr == nil {
			teardownErr = handlersErr
		}
	}

	// Once the lanes are joined, or abandoned at the shutdown bound, the children's open turns seal what they streamed.
	rt.subagents.endGeneration(durable.Context(ctx))

	// 2a. The unread steers the skipped death closer would have recorded, durably. The gone flag refuses a late fold.
	for chatID := range bridges {
		rt.holdUnreadSteers(ctx, chatID)
	}
	for _, chatID := range rt.coord.turns.chatIDs() {
		if _, ok := bridges[chatID]; !ok {
			rt.recordRestart(durable.Context(ctx), chatID, rt.coord.cutSteers(chatID))
		}
	}

	// 2b. Join the background loops; step 0 signalled them.
	if teardownErr == nil {
		teardownErr = awaitBounded(ctx, "background loops", rt.lifecycle.loops.Wait)
	}

	// 4b. Kill agent terminals; their exit waiters decrement inflight, so this has its own bound.
	if teardownErr == nil {
		teardownErr = awaitBounded(ctx, "agent terminals", rt.agentTerms.drainAll)
	}

	// 5. Shell and SSE teardown run whatever the budget did: signals first, then waits.
	rt.shellMgr.kill(ctx)
	if err := rt.bus.fanout.Shutdown(ctx); err != nil {
		slog.Warn("sse hub shutdown", "error", err)
	}
	if teardownErr != nil {
		return teardownErr
	}
	slog.Info("runtime shutdown complete")
	return nil
}

// The lifecycle is re-fenced first; the forward exit is awaited within ctx. Every live row of the
// steer record and every steer or wake the run list cut gets its restart entry (recordRestart).
func (rt *Runtime) holdUnreadSteers(ctx context.Context, chatID marotte.ChatID) {
	rt.coord.turns.refence(chatID)
	if exit := rt.coord.turns.forwardExit(chatID); exit != nil {
		select {
		case <-exit:
		case <-ctx.Done():
		}
	}
	lockCtx, cancel := context.WithTimeout(context.Background(), command.ResendBridgeWait)
	unlock, err := rt.steerQueue.LockSteerOps(lockCtx, chatID)
	cancel()
	if err != nil {
		slog.Warn("shutdown: a steer operation still held the chat; taking its steers anyway", "chat_id", chatID)
	} else {
		defer unlock()
	}
	rows := append(rt.bus.steers.shutdownTake(chatID), rt.coord.cutSteers(chatID)...)
	rt.recordRestart(durable.Context(ctx), chatID, rows)
}

// recordRestart gives each row a shutdown cut its dropped/restart entry, the words only where kiro-cli's log cannot
// hold them: the merge with that log decides the rest at the next load.
func (rt *Runtime) recordRestart(ctx context.Context, chatID marotte.ChatID, rows []shutdownRow) {
	if len(rows) == 0 {
		return
	}
	resent := rt.resentKeys(ctx, chatID)
	for _, r := range rows {
		if resent[r.Key] {
			continue
		}
		steer := &marotte.EntrySteer{
			Origin: marotte.SteerOriginUser, State: marotte.SteerStateDropped, Reason: marotte.SteerReasonRestart,
			Caller: r.Caller, Typed: r.Typed,
		}
		switch {
		case r.Agent:
			steer.Origin = marotte.SteerOriginAgent
		case !r.KASHeld:
			steer.Text = r.Text
		}
		rt.coord.recordSteer(ctx, chatID, r.Key, steer)
	}
}

// An unreadable log answers none.
func (rt *Runtime) resentKeys(ctx context.Context, chatID marotte.ChatID) map[string]bool {
	keys, err := rt.coord.chatStore.ResentKeys(ctx, chatID)
	if err != nil {
		slog.Warn("steer handoff: the chat's log could not be read; no steer counts as resent", "chat_id", chatID, "error", err)
		return nil
	}
	return keys
}

// awaitBounded runs wait until it completes or ctx expires, naming what still ran. The goroutine makes a
// WaitGroup or channel range cancellable.
func awaitBounded(ctx context.Context, what string, wait func()) error {
	done := make(chan struct{})
	go func() {
		defer close(done)
		wait()
	}()
	// AwaitDone: a bare select would sometimes report a just-finished wait as hung.
	if httpserver.AwaitDone(ctx, done) {
		return nil
	}
	return fmt.Errorf("%s still running: %w", what, ctx.Err())
}

// Broadcast sends a ServerEvent to every SSE client: the app-facing door; in-package code uses h.bus.Broadcast.
func (rt *Runtime) Broadcast(_ context.Context, evt marotte.ServerEvent) {
	rt.bus.emit(evt)
}

// Notify shows n on the page and as a Web Push, as every notification in the app is shown.
func (rt *Runtime) Notify(ctx context.Context, n *marotte.NotificationPayload) {
	rt.coord.Notify(ctx, n.ChatID, n)
}

// Epoch is the hub's current epoch, stamped on every REST envelope so a client refuses a previous epoch's response.
func (rt *Runtime) Epoch() string {
	return rt.bus.fanout.Position().Epoch
}

// HoldUnlessDraining holds Shutdown's in-flight wait for a caller off the runtime's own goroutines (a background loop
// the app stops after Shutdown), until release; ok is false, and nothing is held, once Shutdown has begun.
func (rt *Runtime) HoldUnlessDraining() (release func(), ok bool) {
	return rt.lifecycle.enterUnlessDraining()
}

// refuseWhenDraining answers 503 once Shutdown flips draining, holding nothing: for the event stream, which Shutdown
// ends after its inflight wait, so it must not be admitted (admitUnlessDraining). A route wrapper, so health,
// version and static stay up; httpserver's own gate flips later, at srv.Shutdown.
func (rt *Runtime) refuseWhenDraining(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rt.lifecycle.draining.Load() {
			writeShuttingDown(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeShuttingDown(w http.ResponseWriter) {
	httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable, httpreply.ErrorJSON("shutting down"))
}

// HeldSessions returns every resident session's id, chat and run host alike, and never fails.
func (rt *Runtime) HeldSessions(context.Context) ([]string, error) {
	var ids []string
	for _, sb := range rt.bridge.mgr.all() {
		if id := string(sb.SessionID()); id != "" {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// configDocument is every config.json value a spawn, a restart decision or a session door reads, through the configDoc
// owner. While config.json cannot be read it answers the last readable generation, or the defaults when none was.
func (rt *Runtime) configDocument(ctx context.Context) (configDocument, docSource) {
	return rt.configDoc.read(ctx, rt.lifecycle.configDir, readConfigDocument)
}
