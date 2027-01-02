package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/bridge"
	"github.com/cplieger/marotte/internal/kirorelease"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
)

// sessionFactory hands out the session each door opens; a factory returning one fake shares it across every door.
type sessionFactory func() engineSession

// fakeDoor is a test session that runs its own door; a session without one opens as handed out.
type fakeDoor interface {
	door(ctx context.Context, so *marotte.SessionOpts, eo *marotte.EngineOpts, load bool) error
}

// fakeEngineSource is an EngineSource whose every generation is a fakeEngine over one session factory. lane answers
// the engine's connection-level calls; observer serves observer passes, so a pass never closes a chat's shared fake.
type fakeEngineSource struct {
	factory  sessionFactory
	lane     *fakeBridge
	observer sessionFactory
	// startErr fails every engine Start; startGate holds it open.
	startErr  error
	startGate chan struct{}
	// badFlag fails a Start whose ExtraArgs hold it; flags are each Start's.
	badFlag string
	flags   []string
	// afterInitialize runs inside Start between the shell timeout's two reads; onStart at its top, before the gate.
	afterInitialize func()
	onStart         func()
	// stopHook runs at the top of every engine Stop, before anything ends.
	stopHook func()
	// exitGate, when set, holds every Exit until closed: the owner retires an ended generation only after it.
	exitGate chan struct{}
	// callGate, when set, sees every engine-lane call's scripted answer and returns the one the caller gets.
	callGate func(ctx context.Context, method string, resp *marotte.RPCResponse, err error) (*marotte.RPCResponse, error)
	// stalled, when set, is every engine's Stalled answer.
	stalled func() bool
	// withheld counts lane frames toward the position and never delivers them: a wedged engine lane.
	withheld bool
	// cliPath is what CLIPath answers; empty is the default path.
	cliPath string
	// noGovernance makes the default observer fakes withhold the governance frame (fakeBridge.noGovernance).
	noGovernance bool
	// account is the profile the default observer fakes report (reportAccount).
	account fakeAccount
	// exitHook stands in for the runtime's exit hook on a source with no runtime (an owner fixture).
	exitHook func(gen uint64)
	rt       *Runtime
	engines  []*fakeEngine
	mu       sync.Mutex
}

var (
	_ EngineSource  = (*fakeEngineSource)(nil)
	_ engineSpawner = (*fakeEngineSource)(nil)
	_ engineHandle  = (*fakeEngine)(nil)
)

// fakeEngineOf is a source over factory whose engine lane is lane, or a fresh fake when lane is nil.
func fakeEngineOf(factory sessionFactory, lane *fakeBridge) *fakeEngineSource {
	if lane == nil {
		lane = newFakeBridge()
	}
	return &fakeEngineSource{factory: factory, lane: lane}
}

func (s *fakeEngineSource) CLIPath() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cliPath == "" {
		return "/fake/kiro-cli"
	}
	return s.cliPath
}

func (*fakeEngineSource) Installed() <-chan struct{}     { return nil }
func (*fakeEngineSource) Env() []string                  { return nil }
func (*fakeEngineSource) EnvAllow() kirorelease.EnvAllow { return nil }

// setCLIPath moves the kiro-cli the next spawn runs, as an install of a new version does.
func (s *fakeEngineSource) setCLIPath(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cliPath = path
}

func (s *fakeEngineSource) spawnEngine(gen uint64, path string, _ ...bridge.Option) engineHandle {
	e := &fakeEngine{src: s, gen: gen, path: path, done: make(chan struct{}), watched: make(chan struct{}), notifCh: make(chan marotte.Notification, 16)}
	s.mu.Lock()
	s.engines = append(s.engines, e)
	s.mu.Unlock()
	return e
}

func (s *fakeEngineSource) withholdLane(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.withheld = on
}

// setFactory replaces the factory later doors open sessions from.
func (s *fakeEngineSource) setFactory(f sessionFactory) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.factory = f
}

func (s *fakeEngineSource) sessions() sessionFactory {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.factory
}

// fakeSourceOf is the fake engine source h was built on.
// reportAccount is kiro-cli reporting p as the account's profile: pushed now, and at every later observer door, as
// KAS reports the one account profile at each.
func reportAccount(t *testing.T, h *Runtime, p marotte.GovernanceStatePayload) {
	t.Helper()
	fakeSourceOf(t, h).account.set(p, false)
	h.config.SetGovernance(t.Context(), p)
}

func fakeSourceOf(tb testing.TB, h *Runtime) *fakeEngineSource {
	tb.Helper()
	src, ok := h.engine.source.(*fakeEngineSource)
	if !ok {
		tb.Fatalf("Setup: the runtime runs on %T, not a fake engine", h.engine.source)
	}
	return src
}

// current is the newest generation's fake, nil before the first spawn.
func (s *fakeEngineSource) current() *fakeEngine {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.engines) == 0 {
		return nil
	}
	return s.engines[len(s.engines)-1]
}

// generations counts the engines spawned.
func (s *fakeEngineSource) generations() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.engines)
}

// fakeEngine is one generation: its sessions come from the source's factory and its connection calls go to the
// source's lane. Stop runs the runtime's exit hook first, as the read loop does, then ends every session.
type fakeEngine struct {
	src  *fakeEngineSource
	opts *marotte.EngineOpts
	path string
	done chan struct{}
	// watched closes at the first Done call, which the supervisor makes once the generation's spawn has returned.
	watched  chan struct{}
	notifCh  chan marotte.Notification
	sessions []engineSession
	// closed is the one session Closed knows.
	closed marotte.SessionID
	exit   bridge.ExitInfo
	files  []string
	ms     int
	gen    uint64
	// contentCollection is the value initialize carried.
	contentCollection marotte.ContentCollection
	seq               uint64
	ended             bool
	// sessionsEnded is set when end takes its session snapshot; open refuses a session that arrives after it.
	sessionsEnded bool
	sendMu        sync.RWMutex
	stopOnce      sync.Once
	watchOnce     sync.Once
	mu            sync.Mutex
}

func (e *fakeEngine) Start(ctx context.Context, o *marotte.EngineOpts) error {
	e.src.mu.Lock()
	startErr, gate, after, entered := e.src.startErr, e.src.startGate, e.src.afterInitialize, e.src.onStart
	e.src.flags = append(e.src.flags, strings.Join(o.ExtraArgs, " "))
	if e.src.badFlag != "" && slices.Contains(o.ExtraArgs, e.src.badFlag) {
		startErr = errors.New("exit status 2")
	}
	e.src.mu.Unlock()
	if entered != nil {
		entered()
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if startErr != nil {
		return startErr
	}
	var files []string
	if o.IgnoreFiles != nil {
		files = o.IgnoreFiles(ctx)
	}
	ms := 0
	if o.TerminalTimeout != nil {
		ms = o.TerminalTimeout(ctx)
		if after != nil {
			after()
		}
		if again := o.TerminalTimeout(ctx); again != ms && e.src.lane.startSendLands(marotte.MethodTerminalSettingsChanged) {
			ms = again
		}
	}
	if len(files) == 0 || !e.src.lane.startSendLands(marotte.MethodPolicyIgnoreFilesChanged) {
		files = nil
	}
	var collect marotte.ContentCollection
	if o.ContentCollection != nil {
		collect = o.ContentCollection(ctx)
	}
	lane := e.src.lane
	lane.mu.Lock()
	lane.contentCollectionApplied, lane.contentCollectionKnown = collect, true
	lane.mu.Unlock()
	e.mu.Lock()
	e.opts, e.files, e.ms, e.contentCollection = o, files, ms, collect
	e.mu.Unlock()
	// The lifetime bounds the process, as the real engine's does.
	if o.Lifetime != nil {
		context.AfterFunc(o.Lifetime, func() { e.end(bridge.ExitInfo{Reason: bridge.ExitStopped}) })
	}
	return nil
}

// Stop ends the generation as a shutdown or a restart does.
func (e *fakeEngine) Stop() {
	e.src.mu.Lock()
	hook := e.src.stopHook
	e.src.mu.Unlock()
	if hook != nil {
		hook()
	}
	e.end(bridge.ExitInfo{Reason: bridge.ExitStopped})
}

// crash ends the generation as the engine ending itself does.
func (e *fakeEngine) crash() { e.end(bridge.ExitInfo{}) }

func (e *fakeEngine) end(info bridge.ExitInfo) {
	e.stopOnce.Do(func() {
		e.src.mu.Lock()
		rt, hook := e.src.rt, e.src.exitHook
		e.src.mu.Unlock()
		switch {
		case rt != nil:
			rt.engine.onExit(e.gen)
		case hook != nil:
			hook(e.gen)
		}
		e.mu.Lock()
		e.exit = info
		sessions := slices.Clone(e.sessions)
		e.sessionsEnded = true
		e.mu.Unlock()
		for _, s := range sessions {
			if f, ok := s.(interface{ end() }); ok {
				f.end()
			}
		}
		e.sendMu.Lock()
		e.mu.Lock()
		e.ended = true
		e.mu.Unlock()
		close(e.notifCh)
		e.sendMu.Unlock()
		close(e.done)
	})
}

func (e *fakeEngine) Done() <-chan struct{} {
	e.watchOnce.Do(func() { close(e.watched) })
	return e.done
}

func (e *fakeEngine) Exit() bridge.ExitInfo {
	e.src.mu.Lock()
	gate := e.src.exitGate
	e.src.mu.Unlock()
	if gate != nil {
		<-gate
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.exit
}

func (e *fakeEngine) EngineNotifCh() <-chan marotte.Notification { return e.notifCh }

func (e *fakeEngine) Call(ctx context.Context, method string, params any) (*marotte.RPCResponse, error) {
	if method == marotte.MethodPrompt {
		return nil, errFakePromptNotACall
	}
	resp, err := e.src.lane.callScript(ctx, method, params, e.deliver, nil)
	e.src.mu.Lock()
	gate := e.src.callGate
	e.src.mu.Unlock()
	if gate != nil {
		return gate(ctx, method, resp, err)
	}
	return resp, err
}

// CallAt answers from the lane's script; the frames the call carries arrive on the engine lane first.
func (e *fakeEngine) CallAt(ctx context.Context, method string, params any) (*marotte.RPCResponse, uint64, error) {
	resp, err := e.Call(ctx, method, params)
	e.mu.Lock()
	seq := e.seq
	e.mu.Unlock()
	return resp, seq, err
}

// deliver stamps the next engine-lane position and pushes msg, as the read loop does; nothing after the end.
func (e *fakeEngine) deliver(msg *marotte.RPCResponse) {
	e.sendMu.RLock()
	defer e.sendMu.RUnlock()
	e.mu.Lock()
	if e.ended {
		e.mu.Unlock()
		return
	}
	e.seq++
	n := marotte.Notification{Msg: msg, Seq: e.seq}
	e.mu.Unlock()
	e.src.mu.Lock()
	withheld := e.src.withheld
	e.src.mu.Unlock()
	if withheld {
		return
	}
	e.notifCh <- n
}

func (e *fakeEngine) Notify(ctx context.Context, method string, params any) error {
	return e.src.lane.Notify(ctx, method, params)
}

func (e *fakeEngine) Generation() uint64 { return e.gen }

func (e *fakeEngine) Respond(ctx context.Context, id int64, result any, err error) error {
	return e.src.lane.Respond(ctx, id, result, err)
}

func (e *fakeEngine) NewSession(ctx context.Context, o *marotte.SessionOpts, attach func(engineSession) error) (engineSession, error) {
	return e.open(ctx, o, attach, false)
}

func (e *fakeEngine) LoadSession(ctx context.Context, o *marotte.SessionOpts, attach func(engineSession) error) (engineSession, error) {
	return e.open(ctx, o, attach, true)
}

func (e *fakeEngine) open(ctx context.Context, o *marotte.SessionOpts, attach func(engineSession) error, load bool) (engineSession, error) {
	select {
	case <-e.done:
		return nil, marotte.ErrBridgeExited
	default:
	}
	factory := e.src.sessions()
	if o.Role == marotte.SessionRoleObserver {
		factory = e.src.observerFactory()
	}
	s := factory()
	if r, ok := s.(interface{ reopen() }); ok {
		r.reopen()
	}
	if g, ok := s.(interface{ openedBy(gen uint64) }); ok {
		g.openedBy(e.gen)
	}
	if attach != nil {
		if err := attach(s); err != nil {
			// The real door writes nothing for a refused attach and closes its handle.
			if f, ok := s.(interface{ end() }); ok {
				f.end()
			}
			return nil, err
		}
	}
	e.mu.Lock()
	eo := e.opts
	e.mu.Unlock()
	if d, ok := s.(fakeDoor); ok {
		if err := d.door(ctx, o, eo, load); err != nil {
			// A failed door's lane closes, so its attached forward ends.
			if f, ok := s.(interface{ end() }); ok {
				f.end()
			}
			return nil, err
		}
	}
	e.mu.Lock()
	if e.sessionsEnded {
		e.mu.Unlock()
		// The real door's write is refused once the read loop exited, and its failed door closes the lane
		// (bridge.Session.failDoor), so the attached forward ends.
		if f, ok := s.(interface{ end() }); ok {
			f.end()
		}
		return nil, marotte.ErrBridgeExited
	}
	e.sessions = append(e.sessions, s)
	e.mu.Unlock()
	return s, nil
}

// setObserver replaces the factory later observer passes open sessions from.
func (s *fakeEngineSource) setObserver(f sessionFactory) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.observer = f
}

// observerFactory serves observer passes from their own fake unless the test named one.
func (s *fakeEngineSource) observerFactory() sessionFactory {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.observer == nil {
		cold := s.noGovernance
		s.observer = func() engineSession {
			b := newFakeBridge()
			b.noGovernance, b.account = cold, &s.account
			return b
		}
	}
	return s.observer
}

func (e *fakeEngine) StartLive() (ignoreFiles []string, terminalTimeoutMs int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.files), e.ms
}

// RefreshContentCollection notifies the resolver's value unless the engine holds it, recording each attempt on the lane
// fake.
func (e *fakeEngine) RefreshContentCollection(ctx context.Context) (marotte.ContentCollection, error) {
	e.mu.Lock()
	o := e.opts
	e.mu.Unlock()
	if o == nil || o.ContentCollection == nil {
		return marotte.ContentCollection{}, nil
	}
	cc := o.ContentCollection(ctx)
	lane := e.src.lane
	lane.mu.Lock()
	applied, known := lane.contentCollectionApplied, lane.contentCollectionKnown
	lane.mu.Unlock()
	if known && applied == cc {
		return cc, nil
	}
	err := e.Notify(ctx, marotte.MethodContentCollectionSettingsChanged, marotte.ContentCollectionSettingsParams(cc))
	lane.mu.Lock()
	lane.contentCollectionWrites = append(lane.contentCollectionWrites, cc)
	lane.contentCollectionApplied, lane.contentCollectionKnown = cc, err == nil
	lane.mu.Unlock()
	return cc, err
}

func (*fakeEngine) KASLogDir() string { return "" }

func (e *fakeEngine) Closed(id marotte.SessionID) bool { return id != "" && id == e.closed }

// StallAware stands in for bridge.Engine's: the budget expires at d unless Stalled reads true then, and is
// checked again every d while it does. Expiry reports context.DeadlineExceeded, as the real one does.
func (e *fakeEngine) StallAware(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	inner, cancel := context.WithCancel(ctx)
	sc := &fakeStallCtx{Context: inner}
	go func() {
		timer := time.NewTimer(d)
		defer timer.Stop()
		for {
			select {
			case <-inner.Done():
				return
			case <-timer.C:
				if e.Stalled() {
					timer.Reset(d)
					continue
				}
				sc.mu.Lock()
				sc.err = context.DeadlineExceeded
				sc.mu.Unlock()
				cancel()
				return
			}
		}
	}()
	return sc, cancel
}

type fakeStallCtx struct {
	context.Context
	err error
	mu  sync.Mutex
}

func (c *fakeStallCtx) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	return c.Context.Err()
}

func (e *fakeEngine) Stalled() bool {
	e.src.mu.Lock()
	stalled := e.src.stalled
	e.src.mu.Unlock()
	return stalled != nil && stalled()
}

// newRuntimeOn builds a runtime over src and binds src's exit hook to it; Shutdown it from the test. A first engine
// that is coming up is waited for with its boot work (awaitBoot), since that work reads the fakes a test then edits.
func newRuntimeOn(ctx context.Context, workDir string, src *fakeEngineSource, chats chatRecords, opts ...Option) *Runtime {
	src.mu.Lock()
	gate := src.startGate
	src.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		default:
			panic("newRuntimeOn: the source holds the first start; build the runtime with newRuntimeUnbooted")
		}
	}
	h := newRuntimeUnbooted(ctx, workDir, src, chats, opts...)
	awaitBoot(h)
	return h
}

// runLogsBeside gives a runtime with a config folder the database its chats lie in, as the app does.
func runLogsBeside(chats chatRecords) Option {
	return func(h *Runtime) {
		if s, ok := chats.(interface{ database() *store.DB }); ok && h.db == nil && h.lifecycle.configDir != "" {
			h.db = s.database()
		}
	}
}

// newRuntimeUnbooted is newRuntimeOn without the wait for the boot, for a test that holds the first start or a boot
// pass: the test releases it and calls awaitBoot itself, or never does.
func newRuntimeUnbooted(ctx context.Context, workDir string, src *fakeEngineSource, chats chatRecords, opts ...Option) *Runtime {
	// The settle watch first, before any option or the runtime's own wiring can Add on inflight.
	opts = append(append([]Option{withSettleWatch(), parkedHeals()}, opts...), kiroSettingsInConfigDir(), runLogsBeside(chats))
	h := New(ctx, workDir, src, chats, opts...)
	src.mu.Lock()
	src.rt = h
	src.mu.Unlock()
	// Park the cancel-retry ladder: its untracked timers outlive the test.
	h.runs.cancelRetryBase = time.Hour
	return h
}

// parkedHeals parks the heal ladder past any test run, so a heal timer cannot outlive its test; a test that needs it
// to fire passes withHealBaseDelay after it.
func parkedHeals() Option { return withHealBaseDelay(time.Hour) }

// withHealBaseDelay sets the runtime's first automatic resume delay.
func withHealBaseDelay(d time.Duration) Option { return func(h *Runtime) { h.runs.healBaseDelay = d } }

// withHealClock sets the clock the runtime dates a resume's output by.
func withHealClock(now func() time.Time) Option { return func(h *Runtime) { h.runs.now = now } }

// withUnattendedAskBudget sets the runtime's floor wait on one ask nobody watches.
func withUnattendedAskBudget(d time.Duration) Option {
	return func(h *Runtime) { h.runs.unattendedAskBudget = d }
}

// laneOf is s as the engine lane when it is a plain fake, so one fake answers session and connection calls alike.
func laneOf(s engineSession) *fakeBridge {
	if f, ok := s.(*fakeBridge); ok {
		return f
	}
	return nil
}

// awaitEngine blocks until h's first engine is ready, forever when none can start: call it only for a hub whose
// engine is ready or coming.
func awaitEngine(h *Runtime) { <-h.EngineReady() }

// startSendLands reports whether a connection notification the engine sends at start would land on b.
func (b *fakeBridge) startSendLands(method string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.notifyErrs[method] == nil
}

// oneObserver makes every later observer pass of h open on one fake, which a door reopens after each pass's close.
func oneObserver(t testing.TB, h *Runtime) *fakeBridge {
	t.Helper()
	src := fakeSourceOf(t, h)
	o := newFakeBridge()
	o.account = &src.account
	src.setObserver(func() engineSession { return o })
	return o
}

// restartPending reports whether the running engine's spawn differs from what the settings now resolve to.
func (o *engineOwner) restartPending() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.reasons) > 0
}
