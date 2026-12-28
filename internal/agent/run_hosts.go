package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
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

// drivenHost is the resident session a driving verb writes on: the session of the run's chat, which holds the profile's
// presets its steps take.
type drivenHost struct {
	sb     *sharedBridge
	chatID marotte.ChatID
}

// ensureResident makes the run's launching session resident, its chat's own, through the chat's open. release ends the
// open hold on that session (openBridge); it is never nil, so the caller defers it before the error check. A run no
// chat here started is refused (errNoChatHere).
func (rs *Runs) ensureResident(ctx context.Context, workflowID string) (host *drivenHost, release func(), err error) {
	unlock, err := rs.hosts.Lock(ctx, workflowID)
	if err != nil {
		return nil, func() {}, err
	}
	defer unlock()
	o := rs.originFromLease(ctx, workflowID)
	if o.err != nil {
		return nil, func() {}, o.err
	}
	if o.parent.chat == "" {
		return nil, func() {}, errNoChatHere()
	}
	sb, release, err := rs.hostOnChat(ctx, workflowID, o.parent)
	if err != nil {
		return nil, release, err
	}
	rs.router.registerOwner(workflowID, marotte.SessionID(o.parent.session))
	return &drivenHost{sb: sb, chatID: o.parent.chat}, release, nil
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

// hostOnChat reaches a run through its chat's own session, never a second one: that session must be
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

// call writes one driving verb on the run's launching session and records it in the run-mutation registry.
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
