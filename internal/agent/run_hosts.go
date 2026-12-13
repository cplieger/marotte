package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/workflow"
)

// errRunHostStart marks a run whose launching session could not be loaded: a server fault, answered 500 without
// echoing an internal path.
var errRunHostStart = errors.New("the run's launching session could not be loaded")

// errRunHostSlow is a person's run verb that gave up waiting, for its run's launching session or for another verb
// holding the run, before anything was placed or sent. Answered 503.
var errRunHostSlow = errors.New(
	"the run's session is still loading, so nothing was sent to the run. Try again in a moment",
)

// Driving it from another session would drop the profile's presets from its steps. Answered 409.
var errLaunchSessionUnavailable = errors.New("the run's launching session cannot be opened here")

const launchSessionUnavailableText = "This run's launching session cannot be opened on this server."

// errLaunchedFromEarlierSession is a leased run whose launching session its chat left. Answered 409.
var errLaunchedFromEarlierSession = fmt.Errorf("%w: it was launched from an earlier session of its chat",
	errLaunchSessionUnavailable)

const launchedEarlierText = "This run was started from an earlier session of its chat. marotte tries to take the " +
	"chat back to that session once no run started from another of its sessions is still going and it is not replying. " +
	"If that session could not be reopened, resuming the run tries again."

// errRunNotListed means KAS's inventory does not list the run. Answered 404.
var errRunNotListed = errors.New("run not found")

// errRuntimeDraining refuses work asked for once Shutdown has begun.
var errRuntimeDraining = errors.New("marotte is shutting down")

// drivenHost is the resident session a driving verb writes on: the run's launching session, which holds the profile's
// presets its steps take. chatID is its lane's chat key (the chat's id, or the run's own run:<id>).
type drivenHost struct {
	sb     *sharedBridge
	chatID marotte.ChatID
}

// ensureResident makes the run's launching session resident, one load per run at a time: a chat-parented run's chat
// session through the chat's own open, a parentless run's host session loaded under run:<id> with the presets
// recorded at launch (hostPresets). A load runs to completion whatever ctx does, since a cancelled door would detach the
// session; ctx bounds only this caller's waits, for the run's lock and for the load. release ends a chat-parented
// run's open hold on its chat's session (openBridge); it is never nil, so the caller defers it before the error check.
func (rs *Runs) ensureResident(ctx context.Context, workflowID string) (host *drivenHost, release func(), err error) {
	unlock, err := rs.hosts.Lock(ctx, workflowID)
	if err != nil {
		return nil, func() {}, err
	}
	defer unlock()
	if sb := rs.residentRunHost(workflowID); sb != nil {
		return &drivenHost{sb: sb, chatID: marotte.RunHostChatID(workflowID)}, func() {}, nil
	}
	o := rs.originFromLease(ctx, workflowID)
	if o.err != nil {
		return nil, func() {}, o.err
	}
	if o.parent.chat != "" {
		sb, release, hErr := rs.hostOnChat(ctx, workflowID, o.parent)
		if hErr != nil {
			return nil, release, hErr
		}
		rs.router.registerOwner(workflowID, marotte.SessionID(o.parent.session))
		return &drivenHost{sb: sb, chatID: o.parent.chat}, release, nil
	}
	presets, err := rs.hostPresets(ctx, workflowID, o.parent.session)
	if err != nil {
		return nil, func() {}, err
	}
	sb, err := rs.loadHost(ctx, workflowID, o.parent.session, presets)
	if err != nil {
		return nil, func() {}, err
	}
	return &drivenHost{sb: sb, chatID: marotte.RunHostChatID(workflowID)}, func() {}, nil
}

// hostPresets is the presets a parentless run's host session loads with: its lease's, else, for a run whose lease is
// gone (a grant that never reached disk, then a restart), the launch's recorded security when marotte launched it.
func (rs *Runs) hostPresets(ctx context.Context, workflowID, session string) ([]string, error) {
	l, held := rs.lease(workflowID)
	if !held {
		host, err := rs.launchHostSecurity(ctx, workflowID, session)
		if err != nil {
			return nil, err
		}
		if host == nil {
			return nil, fmt.Errorf("%w: this run holds no lease, so the security profile its launching session needs is unknown",
				errLaunchSessionUnavailable)
		}
		return host.Presets, nil
	}
	presets, err := l.HostPresets()
	if err != nil {
		slog.Warn("a run's launching session was not loaded, because its lease recorded no security profile",
			"workflow_id", workflowID)
		return nil, err
	}
	return presets, nil
}

// residentFn makes a run's launching session resident for a verb: residentUntil when a person waits on the answer,
// ensureResident for marotte's own verbs.
type residentFn func(ctx context.Context, workflowID string) (host *drivenHost, release func(), err error)

// residentUntil is ensureResident for a person's verb that must answer by answerBy. It answers errRunHostSlow once
// answerBy passes first, or when the load ran out its own budget, so the browser reads a sentence rather than aborting.
func (rs *Runs) residentUntil(answerBy time.Time) residentFn {
	return func(ctx context.Context, workflowID string) (*drivenHost, func(), error) {
		bctx, cancel := context.WithDeadline(ctx, answerBy)
		defer cancel()
		host, release, err := rs.ensureResident(bctx, workflowID)
		if err != nil && ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			return nil, release, errRunHostSlow
		}
		return host, release, err
	}
}

// hostOnChat reaches a chat-parented run through the chat's own session, never a second one: that session must be
// the run's launching session, since openBridge can fall back to a new one. A chat resident on another session that a
// reload would take back to the run's (returnPending) reloads for this verb, unless a reply holds it; for marotte's
// own verb (asAutomaticVerb) only autoReturns' one retry reloads it. release is never nil.
func (rs *Runs) hostOnChat(ctx context.Context, workflowID string, parent runParent) (*sharedBridge, func(), error) {
	held, release, err := rs.coord.openBridge(ctx, parent.chat, "")
	if err != nil {
		return nil, release, fmt.Errorf("%w: %w", errRunHostStart, err)
	}
	if held.SessionID() == marotte.SessionID(parent.session) {
		return held, release, nil
	}
	release()
	earlier, back := rs.launchedEarlier(ctx, workflowID, parent)
	claim, finish := autoRetry, func() {}
	switch {
	case back && automaticVerb(ctx):
		claim, finish = rs.coord.autoReturns.claim(ctx, parent.chat, parent.session, rs.coord.markChatReload)
	case back:
		rs.coord.markChatReload(parent.chat)
	}
	if back && claim != autoSpent {
		held, release, err = rs.coord.openBridge(ctx, parent.chat, "")
		finish()
		if err != nil {
			return nil, release, fmt.Errorf("%w: %w", errRunHostStart, err)
		}
		if held.SessionID() == marotte.SessionID(parent.session) {
			return held, release, nil
		}
		release()
	}
	slog.Warn("a run's launching chat is open on another session, so the run was not driven",
		"workflow_id", workflowID, "chat_id", parent.chat,
		"launch_session", parent.session, "chat_session", held.SessionID())
	if earlier {
		return nil, func() {}, errLaunchedFromEarlierSession
	}
	return nil, func() {}, errLaunchSessionUnavailable
}

// automaticVerbKey marks a context as marotte's own verb on a run, one no person waits on (asAutomaticVerb).
type automaticVerbKey struct{}

// asAutomaticVerb is ctx for marotte's own verbs on runs, whose reloads of a chat back to a run's launching session
// autoReturns rations to one retry per failed door.
func asAutomaticVerb(ctx context.Context) context.Context {
	return context.WithValue(ctx, automaticVerbKey{}, true)
}

func automaticVerb(ctx context.Context) bool {
	marked, _ := ctx.Value(automaticVerbKey{}).(bool)
	return marked
}

// launchedEarlier reports whether parent.session, the session the run's lease names, is one its chat can return to
// (lostSessions.returnable), and back when a reload of the chat goes back to it (returnPending).
func (rs *Runs) launchedEarlier(ctx context.Context, workflowID string, parent runParent) (earlier, back bool) {
	if l, held := rs.lease(workflowID); !held || l.ParentSessionID != parent.session {
		return false, false
	}
	rec, to := rs.coord.returnPending(ctx, parent.chat)
	if rec == nil || !slices.Contains(rs.coord.lost.returnable(parent.chat, rec.PriorACPSessionIDs), parent.session) {
		return false, false
	}
	return true, to == parent.session
}

// loadHost loads a parentless run's host session under run:<id>, its forward attached before the door, and makes the
// router route the run's frames to it. The door runs under the runtime's lifetime, bounded by launchTimeout; ctx
// bounds only this caller's wait, and a later caller waits on a load still under way rather than starting another.
func (rs *Runs) loadHost(ctx context.Context, workflowID, session string, presets []string) (*sharedBridge, error) {
	chatID := marotte.RunHostChatID(workflowID)
	sb, existed := rs.bridges.orInsertRun(chatID, runHostLife{ctx: rs.lifecycle.shutdownCtx})
	// pending first: a load that settles after the caller's residency read is resident by the second test.
	if existed && (sb.settled.pending() || rs.residentRunHost(workflowID) == sb) {
		return awaitHost(ctx, sb)
	}
	if existed {
		rs.bridges.removeIfSame(chatID, sb)
		if sb, existed = rs.bridges.orInsertRun(chatID, runHostLife{ctx: rs.lifecycle.shutdownCtx}); existed {
			return nil, fmt.Errorf("%w: another load of this run's session is under way", errRunHostStart)
		}
	}
	if !rs.lifecycle.goUnlessDraining(func() { rs.openHost(workflowID, session, presets, sb) }) {
		rs.bridges.removeIfSame(chatID, sb)
		sb.settled.settle(errRuntimeDraining)
	}
	return awaitHost(ctx, sb)
}

// awaitHost waits for sb's load. A load that failed answers errRunHostStart, except a launching session kiro-cli holds
// no record of, which stays errLaunchSessionUnavailable alone: the run's state, not a server fault.
func awaitHost(ctx context.Context, sb *sharedBridge) (*sharedBridge, error) {
	err := sb.settled.wait(ctx)
	switch {
	case err == nil:
		return sb, nil
	case errors.Is(err, errLaunchSessionUnavailable):
		return nil, err
	}
	return nil, fmt.Errorf("%w: %w", errRunHostStart, err)
}

func (rs *Runs) openHost(workflowID, session string, presets []string, sb *sharedBridge) {
	chatID := marotte.RunHostChatID(workflowID)
	lctx, cancel := rs.engine.stallAware(rs.lifecycle.shutdownCtx, launchTimeout)
	defer cancel()
	_, _, release, err := rs.engine.loadSessionAfter(lctx, 0, &marotte.SessionOpts{
		SessionID: session, Role: marotte.SessionRoleHost, Presets: presets,
		AdditionalDirectories: rs.doorSettings(lctx).AdditionalDirectories,
	}, func(s engineSession) error {
		sb.attach(s)
		rs.coord.goRunForward(chatID, s)
		return nil
	})
	// A failed load holds no door, and its release is nil.
	loaded := err == nil
	if marotte.SessionRecordGone(err, session) {
		slog.Warn("kiro-cli holds no record of a run's launching session, so the run cannot be driven",
			"workflow_id", workflowID, "session_id", session)
		err = fmt.Errorf("%w: %w", errLaunchSessionUnavailable, err)
	}
	if err == nil {
		sb.setReady()
		// A session that ended before setReady was not retired by its forward (removeIfBridge).
		if !sb.open() {
			err = fmt.Errorf("%w: the run's launching session ended as it loaded", marotte.ErrBridgeExited)
		}
	}
	// The door goes back once the host is published or dropped and before the load answers: its caller may restart
	// the engine next, which waits for every door.
	if err != nil {
		rs.bridges.removeIfSame(chatID, sb)
		if loaded {
			release()
		}
		sb.settled.settle(err)
		return
	}
	rs.router.registerOwner(workflowID, marotte.SessionID(session))
	release()
	sb.settled.settle(nil)
	slog.Info("loaded a run's launching session", "workflow_id", workflowID, "session_id", session)
}

// residentRunHost is the run's own resident host session under run:<id>, or nil (also while loading).
func (rs *Runs) residentRunHost(workflowID string) *sharedBridge {
	if sb := rs.bridges.get(marotte.RunHostChatID(workflowID)); sb != nil && sb.startedPastOpen() && sb.open() {
		return sb
	}
	return nil
}

// call writes one driving verb on the host session and records it in the run-mutation registry.
func (h *drivenHost) call(ctx context.Context, rs *Runs, workflowID, method string, params map[string]any) (*marotte.RPCResponse, error) {
	return rs.drive(ctx, h.sb, workflowID, method, params, mutationDrive)
}

// drive writes method for workflowID on sb's session, the lane the run's frames reach, entered in the run-mutation
// registry immediately before the write: a restart or an engine end before its effect is observed keeps the run in
// the interrupted set. A driving write is run work (admitRunWork); a stop verb is not.
func (rs *Runs) drive(
	ctx context.Context, sb *sharedBridge, workflowID, method string, params map[string]any, kind mutationKind,
) (*marotte.RPCResponse, error) {
	if kind != mutationDrive {
		return rs.write(ctx, runAdmission{}, sb, workflowID, method, params, kind)
	}
	a, err := rs.admitRunWork(refuseClosed, workflowID, "")
	if err != nil {
		return nil, err
	}
	defer a.settle(workflowID)
	return rs.write(ctx, a, sb, workflowID, method, params, kind)
}

// write is drive past the sign-in gate, for a stop verb (a zero a) or a write its caller admitted under a.
func (rs *Runs) write(
	ctx context.Context, a runAdmission, sb *sharedBridge, workflowID, method string, params map[string]any,
	kind mutationKind,
) (*marotte.RPCResponse, error) {
	_, gen := rs.engine.current()
	m := rs.mutations.enter(workflowID, kind, gen)
	var (
		resp *marotte.RPCResponse
		seq  uint64
		err  error
	)
	err = sb.useRun(a.bind(ctx), func(ctx context.Context, s engineSession) error {
		var cErr error
		if method == marotte.MethodPrompt {
			// A step's words: no chat turn's stop orders them, so the write commits nothing.
			resp, seq, cErr = s.PromptAt(ctx, params, nil)
		} else {
			resp, seq, cErr = s.CallAt(ctx, method, params)
		}
		return cErr
	})
	if errors.Is(err, marotte.ErrSessionClosed) || errors.Is(err, marotte.ErrSessionClosing) ||
		errors.Is(err, marotte.ErrNotWritten) || errors.Is(err, errRunWorkUnadmitted) {
		// Refused before the write.
		m.unwritten()
		return nil, err
	}
	m.replied(resp, err, laneRef{session: sb.responder()}, seq)
	return resp, workflow.Classify(err)
}

// stopVerb writes a stop verb (pause, cancel) for workflowID positioned on the lane its lifecycle frames reach: the
// resident owner session's, or the engine lane's for a run whose owner is not resident.
func (rs *Runs) stopVerb(ctx context.Context, workflowID, method string, params map[string]any) error {
	if owner, ok := rs.residentOwner(workflowID); ok {
		_, err := rs.drive(ctx, owner.sb, workflowID, method, params, mutationStop)
		return err
	}
	h, gen, release, err := rs.engine.acquire(ctx)
	if err != nil {
		return err
	}
	defer release()
	m := rs.mutations.enter(workflowID, mutationStop, gen)
	resp, seq, err := h.CallAt(ctx, method, params)
	m.replied(resp, err, laneRef{gen: gen}, seq)
	return workflow.Classify(err)
}

// residentOwner is the resident session the run's frames route to, with no load.
func (rs *Runs) residentOwner(workflowID string) (*drivenHost, bool) {
	if sb := rs.residentRunHost(workflowID); sb != nil {
		return &drivenHost{sb: sb, chatID: marotte.RunHostChatID(workflowID)}, true
	}
	l, held := rs.lease(workflowID)
	if !held || l.ChatID == "" || l.ParentSessionID == "" {
		return nil, false
	}
	chatID := marotte.ChatID(l.ChatID)
	sb := rs.bridges.get(chatID)
	if sb == nil || !sb.startedPastOpen() || !sb.open() || string(sb.SessionID()) != l.ParentSessionID {
		return nil, false
	}
	return &drivenHost{sb: sb, chatID: chatID}, true
}

// hostSecurityOf is a parentless launch's recorded presets, nil for a chat-parented one.
func hostSecurityOf(presets []string) *runlease.HostSecurity {
	if presets == nil {
		presets = []string{}
	}
	return &runlease.HostSecurity{Presets: presets}
}

// hostRelay holds a new host session's frames until its run's id names its lane: KAS's requests during the door are
// answered at once, and every notification is delivered to the forward once it starts, in lane order.
type hostRelay struct {
	engineSession
	out   chan marotte.Notification
	start chan struct{}
}

// newHostRelay relays s's frames; early answers the requests that arrive before start.
func newHostRelay(s engineSession, early func(msg *marotte.RPCResponse)) *hostRelay {
	r := &hostRelay{engineSession: s, out: make(chan marotte.Notification), start: make(chan struct{})}
	go r.run(early)
	return r
}

func (r *hostRelay) NotifCh() <-chan marotte.Notification { return r.out }

// begin lets the forward read: everything held is delivered first.
func (r *hostRelay) begin() { close(r.start) }

func (r *hostRelay) run(early func(msg *marotte.RPCResponse)) {
	defer close(r.out)
	src := r.engineSession.NotifCh()
	var held []marotte.Notification
	for {
		select {
		case n, ok := <-src:
			if !ok {
				return
			}
			if n.Msg != nil && n.Msg.ID != nil && n.Msg.Method != "" {
				early(n.Msg)
				continue
			}
			held = append(held, n)
			continue
		case <-r.start:
		}
		break
	}
	for _, n := range held {
		r.out <- n
	}
	for n := range src {
		r.out <- n
	}
}
