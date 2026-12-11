package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync"

	"github.com/cplieger/go/keyenc"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/durable"
	"github.com/cplieger/marotte/internal/kascap"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
	"github.com/cplieger/marotte/internal/workflow"
)

// stepAddr is one step EXECUTION. A repeat's iterations share a node id, so the path and the session
// are what tell them apart, from the ask match to the record.
type stepAddr struct {
	workflowID string
	nodePath   string
	session    string
}

type stepNow struct {
	at stepAddr
	// nodeID is KAS's node id, the one a step's asks carry (marotte.DecisionNodeID).
	nodeID   string
	position string
	status   marotte.RunNodeStatus
	run      marotte.RunStatus
	// siblingsRunning is whether another step execution of the run reads running.
	siblingsRunning bool
}

type runNow struct {
	workflowID string
	run        marotte.RunStatus
	steps      []workflow.StepSession
}

// errStepUnreadable wraps a failed inspect, which the route grades the way the run read does.
var errStepUnreadable = errors.New("the run's state could not be read")

func (rs *Runs) readRun(ctx context.Context, workflowID string) (runNow, error) {
	raw, err := rs.rawInspect(ctx, workflowID)
	if err != nil {
		return runNow{}, fmt.Errorf("%w: %w", errStepUnreadable, err)
	}
	var res workflow.InspectResult
	if json.Unmarshal(raw, &res) != nil || res.State == nil {
		return runNow{}, errRunStateUndecodable
	}
	return runNow{workflowID: workflowID, run: marotte.RunStatus(res.State.Status), steps: workflow.Steps(res.State)}, nil
}

// stepsAt is every execution at nodePath: fan-out sessions can share one path.
func (n runNow) stepsAt(nodePath string) []stepNow {
	var out []stepNow
	for i, st := range n.steps {
		at := stepAddr{workflowID: n.workflowID, nodePath: workflow.PathKey(st.Path), session: st.SessionID}
		if at.nodePath == nodePath {
			out = append(out, stepNow{
				at: at, nodeID: st.NodeID, position: workflow.AskPosition(n.workflowID, &n.steps[i]),
				status: marotte.RunNodeStatus(st.Status), run: n.run,
				siblingsRunning: n.otherRunning(i),
			})
		}
	}
	return out
}

func (n runNow) otherRunning(self int) bool {
	for i, st := range n.steps {
		if i != self && marotte.RunNodeStatus(st.Status) == marotte.RunNodeStatusRunning {
			return true
		}
	}
	return false
}

// pickStep is the execution at nodePath the words go to, and the ask it holds. askID names the
// execution through its ask's position, and words naming an ask its execution no longer holds are
// refused as /answer refuses them; with no askID, the path must hold at most one live execution.
func pickStep(n runNow, asks []workflow.Ask, nodePath, askID string) (stepNow, *workflow.Ask, error) {
	steps := n.stepsAt(nodePath)
	if len(steps) == 0 {
		return stepNow{}, nil, errStepUnknown
	}
	now, err := namedStep(steps, asks, askID)
	if err != nil {
		return stepNow{}, nil, err
	}
	i := slices.IndexFunc(asks, func(a workflow.Ask) bool { return a.Position == now.position })
	switch {
	case i < 0 && askID != "":
		return stepNow{}, nil, errAskGone
	case i < 0:
		return now, nil, nil
	case askID != "" && asks[i].ID != askID:
		return stepNow{}, nil, errAskStale
	}
	return now, &asks[i], nil
}

// namedStep is the execution askID's position names, else the path's one live execution: a
// finished one takes no words, so it makes no message ambiguous.
func namedStep(steps []stepNow, asks []workflow.Ask, askID string) (stepNow, error) {
	if askID != "" {
		position := askedPosition(asks, askID)
		if i := slices.IndexFunc(steps, func(s stepNow) bool { return s.position == position }); i >= 0 {
			return steps[i], nil
		}
		return stepNow{}, errAskGone
	}
	started := slices.DeleteFunc(slices.Clone(steps), func(s stepNow) bool {
		_, refuse := stepMessageVerb(&s, false)
		return s.at.session == "" || refuse == marotte.RunStepFinished
	})
	switch len(started) {
	case 0:
		return steps[0], nil
	case 1:
		return started[0], nil
	}
	return stepNow{}, errAskUnnamed
}

// askedPosition is the position askID was asked at, or "" when no ask and no split of it says: an
// id past keyenc.MaxComponentBytes is a hash.
func askedPosition(asks []workflow.Ask, askID string) string {
	if i := slices.IndexFunc(asks, func(a workflow.Ask) bool { return a.ID == askID }); i >= 0 {
		return asks[i].Position
	}
	if parts, err := keyenc.Split(askID); err == nil && len(parts) == 2 {
		return parts[0]
	}
	return ""
}

// A paused step on a run whose loop still runs is refused: KAS's reroute declines then and the prompt
// would run as a turn no run owns. With a running sibling that lasts until every sibling stops
// (kirodotdev/Kiro#12281), so it is waits_on_run, not a retryable busy.
func stepMessageVerb(s *stepNow, asked bool) (marotte.RunStepMessageVerb, marotte.RunStepMessageRefusal) {
	switch {
	case s.run.Terminal():
		return "", marotte.RunStepFinished
	case s.status == marotte.RunNodeStatusCompleted, s.status == marotte.RunNodeStatusFailed,
		s.status == marotte.RunNodeStatusAborted, s.status == marotte.RunNodeStatusSkipped:
		return "", marotte.RunStepFinished
	case s.at.session == "", s.status == marotte.RunNodeStatusPending:
		if s.run == marotte.RunStatusPaused {
			return "", marotte.RunStepRunPaused
		}
		return "", marotte.RunStepNotStarted
	case s.status == marotte.RunNodeStatusRunning:
		return marotte.RunStepMessageSteer, ""
	case s.status == marotte.RunNodeStatusPaused && asked:
		return marotte.RunStepMessageAnswer, ""
	case s.status == marotte.RunNodeStatusPaused && s.run == marotte.RunStatusPaused:
		return marotte.RunStepMessagePrompt, ""
	case s.status == marotte.RunNodeStatusPaused && s.siblingsRunning:
		return "", marotte.RunStepWaitsOnRun
	}
	return "", marotte.RunStepBusy
}

var stepRefusalText = map[marotte.RunStepMessageRefusal]string{
	marotte.RunStepNotStarted: "this step has not started yet",
	marotte.RunStepFinished:   "this step has finished, so it cannot take a message",
	marotte.RunStepRunPaused:  "the run is paused; resume it to message this step",
	marotte.RunStepBusy:       "this step cannot take a message right now; try again in a moment",
	marotte.RunStepWaitsOnRun: "Mark step done ends this step now; its lane moves on when the run's other steps finish, " +
		"or at once if you pause and resume the run, which interrupts them",
	marotte.RunStepFull: "too many unread messages are waiting for this step",
	marotte.RunStepHookBlocked: "a UserPromptSubmit hook in this workspace blocked this message; " +
		"its output is on the step's Hook fired card",
}

func stepRefusal(r marotte.RunStepMessageRefusal) error {
	return command.StatusErrorReason(http.StatusConflict, string(r), errors.New(stepRefusalText[r]))
}

type stepDecision struct {
	verb marotte.RunStepMessageVerb
	now  stepNow
}

// preRefuse answers, before a host session is resident, the refusals no ask can change: those
// every execution at nodePath gets. Its read is a session-less engine inspect, so it never decides
// on an ask.
func (rs *Runs) preRefuse(ctx context.Context, workflowID, nodePath string) error {
	n, err := rs.readRun(ctx, workflowID)
	if err != nil {
		return err
	}
	steps := n.stepsAt(nodePath)
	if len(steps) == 0 {
		return errStepUnknown
	}
	var first marotte.RunStepMessageRefusal
	for i := range steps {
		switch _, refuse := stepMessageVerb(&steps[i], false); refuse {
		case marotte.RunStepFinished, marotte.RunStepNotStarted, marotte.RunStepRunPaused:
			first = cmp.Or(first, refuse)
		default:
			return nil
		}
	}
	return stepRefusal(first)
}

// messageStep delivers the words to the step at nodePath by the verb its live state calls for; from is the API
// caller that sent them, nil for the user's own (recorded on the step's prompt or steer entry and its dock row), and
// resident is the residency wait of whoever waits on the answer.
// A refusal is a StatusErrorReason carrying a RunStepMessageRefusal or a RunAskRefusal.
//
// The verb is decided from a fresh read of the run's host under the run's serializer, so two sends
// to one paused step cannot both prompt it, and on a leased run a stop cannot overtake either.
// askID, when set, is the ask the words answer, and names which execution at nodePath gets them.
func (rs *Runs) messageStep(
	ctx context.Context, resident residentFn, workflowID, nodePath, raw, messageID, askID string, from *marotte.Caller,
) (out marotte.RunStepMessageResponse, err error) {
	text, steerID, err := command.ValidSteerText(raw, messageID)
	if err != nil {
		return out, err
	}
	if verb, ok, replayErr := rs.replayedVerb(workflowID, steerID); replayErr != nil || ok {
		return marotte.RunStepMessageResponse{Verb: verb}, replayErr
	}
	// A refusal no residency can change is answered before the run's session is loaded.
	if refused := rs.preRefuse(ctx, workflowID, nodePath); refused != nil {
		return out, refused
	}
	host, release, err := resident(ctx, workflowID)
	defer release()
	if err != nil {
		return out, err
	}
	lease, err := rs.life.admit(workflowID)
	if err != nil {
		return out, stepRefusal(marotte.RunStepBusy)
	}
	defer lease.end()
	d, err := rs.deliverStepMessage(ctx, host, workflowID, nodePath, text, steerID, askID, from)
	if err != nil {
		return out, err
	}
	out.Verb = d.verb
	if d.verb != marotte.RunStepMessageSteer {
		return out, nil
	}
	out.SteerID = steerID
	return out, rs.steerStep(ctx, lease, host.chatID, &d.now, steerID, text, from)
}

// deliverStepMessage decides the verb under the serializer and sends an answer or a prompt; a steer
// is left to the caller, whose send takes the steer op lock, which comes before the gate. The
// serializer is released before the send: a refused prompt runs a whole ordinary turn.
func (rs *Runs) deliverStepMessage(ctx context.Context, host *drivenHost, workflowID, nodePath, text, steerID, askID string, from *marotte.Caller) (stepDecision, error) {
	c, done := rs.verbCell(workflowID)
	defer done()
	defer rs.kickCell(c)
	if err := c.acquire(ctx); err != nil {
		return stepDecision{}, err
	}
	held := true
	release := func() {
		if held {
			held = false
			c.release()
		}
	}
	defer release()
	if refusal := c.holdRefusal(); refusal != nil {
		return stepDecision{}, refusal
	}
	p := rs.registerPending(ctx, c)
	d, err := rs.decideStep(ctx, c, nodePath, askID)
	if err != nil || d.verb == marotte.RunStepMessageSteer {
		rs.clearPending(ctx, c, p)
		release()
		if err == nil {
			if _, known := rs.steers.target(marotte.StepSteerKey(d.now.at.session)); !known {
				// This process never saw the step's node_start (a restart): bind it to its open turn now.
				rs.bindStepSteers(d.now.at, host.chatID)
			}
		}
		return d, err
	}
	unlock, err := rs.steers.lock(ctx, workflowID)
	if err != nil {
		rs.clearPending(ctx, c, p)
		return stepDecision{}, err
	}
	defer unlock()
	c.sendingPending(p, d.now.at.session)
	release()
	got, err := rs.sendStepWords(ctx, host, d.now.at, text, steerID, from)
	if got == kasRefused {
		rs.clearPending(ctx, c, p)
		return stepDecision{}, err
	}
	rs.repliedPending(ctx, c, p)
	// Under the lease, so a Delete's teardown runs after this and clears it.
	if errors.Is(err, errStepUnconfirmed) {
		rs.unconfirmed.note(workflowID, steerID, d.verb)
	}
	if err == nil {
		slog.Info("delivered words to a workflow step", "workflow_id", workflowID,
			"node_path", scrubLog(nodePath), "verb", string(d.verb))
	}
	return d, err
}

// decideStep reads the run and picks the verb for nodePath, refusing on the step's
// state or on its ask's wait.
func (rs *Runs) decideStep(ctx context.Context, c *askCell, nodePath, askID string) (stepDecision, error) {
	r, err := rs.readAsks(ctx, c)
	if err != nil {
		return stepDecision{}, fmt.Errorf("%w: %w", errStepUnreadable, err)
	}
	n := runNow{workflowID: c.workflowID, run: marotte.RunStatus(r.in.State.Status), steps: workflow.Steps(r.in.State)}
	now, ask, err := pickStep(n, r.asks, nodePath, askID)
	if err != nil {
		return stepDecision{}, err
	}
	verb, refuse := stepMessageVerb(&now, ask != nil)
	if refuse != "" {
		return stepDecision{}, stepRefusal(refuse)
	}
	if ask != nil {
		if wErr := waitRefusal[ask.Wait]; wErr != nil {
			return stepDecision{}, wErr
		}
	}
	return stepDecision{now: now, verb: verb}, nil
}

// replayedVerb answers a retry of a recorded unconfirmed send. Under a lease: a Delete takes that
// record with the run.
func (rs *Runs) replayedVerb(workflowID, steerID string) (marotte.RunStepMessageVerb, bool, error) {
	lease, err := rs.life.admit(workflowID)
	if err != nil {
		return "", false, stepRefusal(marotte.RunStepBusy)
	}
	defer lease.end()
	verb, ok := rs.unconfirmed.verb(workflowID, steerID)
	return verb, ok, nil
}

// steerStep admits the steer before its row is routed: a send that fails leaves the row where KAS may hold it, so a
// refusal after routing could not roll it back. A person's steer kiro-cli queued declines the step's own asks open
// when it was sent, filed under hostChat, as a chat's steer does its own (bus.SupersedeAsks).
func (rs *Runs) steerStep(
	ctx context.Context, lease runLease, hostChat marotte.ChatID, now *stepNow, steerID, text string, from *marotte.Caller,
) error {
	at := now.at
	a, err := rs.admitRunWork(refuseClosed, at.workflowID, "")
	if err != nil {
		return err
	}
	defer a.settle(at.workflowID)
	key := marotte.StepSteerKey(at.session)
	unlock, err := rs.steers.queue.LockSteerOps(ctx, key)
	if err != nil {
		return command.StatusError(http.StatusServiceUnavailable, err)
	}
	defer unlock()
	t := rs.steers.steerTarget(lease, a, at.session)
	open := rs.perms.stepAskRefs(hostChat, at.workflowID, now.nodeID, at.session)
	refuse, outcome, sendErr := command.SteerInto(ctx, t, command.SteerHolder{Held: true, Live: true}, steerID, text, from)
	if outcome == command.SteerHeld && from == nil && len(open) > 0 {
		rs.perms.SupersedeAsks(durable.Context(ctx), hostChat, open)
	}
	switch {
	case refuse == command.SteerRefuseFull:
		return stepRefusal(marotte.RunStepFull)
	case refuse != "", errors.Is(sendErr, errStepSteerEnded):
		// The step's turn ended since the decision; a retry decides again.
		return stepRefusal(marotte.RunStepBusy)
	case outcome == command.SteerBlocked:
		return stepRefusal(marotte.RunStepHookBlocked)
	case sendErr != nil:
		return command.StatusError(http.StatusBadGateway, sendErr)
	}
	slog.Info("steered a running workflow step", "workflow_id", at.workflowID, "node_path", scrubLog(at.nodePath),
		"steer_id", steerID)
	return nil
}

// kasVerdict is what one call proves about KAS's state.
type kasVerdict int

const (
	// kasRefused: nothing changed, the call never reached KAS or KAS refused it.
	kasRefused kasVerdict = iota
	kasTook
	// kasUnconfirmed: written, with no answer read. Step words are recorded as taken, the way a chat
	// keeps a prompt it wrote, so a retry can never deliver them twice; an ask still owed reappears
	// on the next read of the run.
	kasUnconfirmed
)

var errStepUnconfirmed = errors.New("the run's agent stopped before confirming the message; " +
	"the step's record keeps it, and sending it again only checks it arrived")

// sendStepWords places the words, then sends and settles them detached from the request: a reader
// leaving after the write must not withdraw words KAS may hold.
func (rs *Runs) sendStepWords(ctx context.Context, host *drivenHost, at stepAddr, text, entryID string, from *marotte.Caller) (kasVerdict, error) {
	place, err := rs.placeStepMessage(ctx, at, entryID, text, from)
	if err != nil {
		return kasRefused, err
	}
	ctx = durable.Context(ctx)
	_, err = rs.drive(ctx, host.sb, at.workflowID, marotte.MethodPrompt, stepPromptParams(at.session, text), mutationDrive)
	got := verdictOf(err)
	if got == kasRefused {
		place.withdraw(rs)
		if rpcerr.PromptBlocked(err) {
			return got, stepRefusal(marotte.RunStepHookBlocked)
		}
		return got, err
	}
	// A fresh budget, as Resume gives.
	rs.armDeadline(ctx, at.workflowID)
	place.landed(ctx, rs, host.chatID)
	if got == kasUnconfirmed {
		slog.Warn("a workflow step's message was written but its reply was lost; recorded as sent",
			"workflow_id", at.workflowID, "node_path", scrubLog(at.nodePath), "error", err)
		return got, fmt.Errorf("%w: %w", errStepUnconfirmed, err)
	}
	return got, nil
}

// verdictOf owns the rule for a written request's lost answer. An engine that ended after the write may have taken it,
// and a run it took survives the restart paused (KAS's initialize sweep reconciles a running run to paused).
func verdictOf(err error) kasVerdict {
	switch {
	case err == nil:
		return kasTook
	case errors.Is(err, marotte.ErrNotWritten):
		return kasRefused
	case errors.Is(err, marotte.ErrBridgeExited), marotte.ReplyUnread(err):
		return kasUnconfirmed
	}
	return kasRefused
}

// unconfirmedSends holds, per run, the message ids sendStepWords recorded as kasUnconfirmed and the
// verb each went under; a retry is answered from here instead of being sent.
type unconfirmedSends struct {
	byRun map[string]map[string]marotte.RunStepMessageVerb
	mu    sync.Mutex
}

func (u *unconfirmedSends) note(workflowID, messageID string, verb marotte.RunStepMessageVerb) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.byRun == nil {
		u.byRun = make(map[string]map[string]marotte.RunStepMessageVerb)
	}
	if u.byRun[workflowID] == nil {
		u.byRun[workflowID] = make(map[string]marotte.RunStepMessageVerb)
	}
	u.byRun[workflowID][messageID] = verb
}

func (u *unconfirmedSends) verb(workflowID, messageID string) (marotte.RunStepMessageVerb, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	v, ok := u.byRun[workflowID][messageID]
	return v, ok
}

func (u *unconfirmedSends) forget(workflowID string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.byRun, workflowID)
}

func stepPromptParams(session, text string) map[string]any {
	return map[string]any{
		marotte.KeySessionID: session,
		marotte.KeyPrompt:    []any{marotte.TextBlock(text)},
		marotte.KeyMeta:      map[string]any{marotte.KeyKiro: kascap.PromptMeta(&kascap.Prompt{StepMessage: text})},
	}
}

// stepPlacement is where the words that resume a paused step are recorded. KAS continues a step's open
// turn, so they join it as a read mid-turn entry; a turn that closed (a parentless run's host session closes
// when it pauses) reopens on KAS's next node_start, which takes them as its prompt. Staged before the
// send: that node_start can arrive before the send returns.
type stepPlacement struct {
	from   *marotte.Caller
	at     stepAddr
	id     string
	text   string
	staged bool
}

// errStepUnrecorded refuses words the run's record cannot hold: nothing is sent that the step's
// transcript would not show.
var errStepUnrecorded = errors.New("the run's record could not be written, so the message was not sent")

func (rs *Runs) placeStepMessage(ctx context.Context, at stepAddr, entryID, text string, from *marotte.Caller) (stepPlacement, error) {
	p := stepPlacement{at: at, id: entryID, text: text, from: from}
	if rs.log == nil {
		return p, nil
	}
	if at.nodePath == "" {
		slog.Error("run log: the words for a step name no step path to record them at, so they were not sent",
			"run", at.workflowID, "session", scrubLog(at.session))
		return p, errStepUnrecorded
	}
	staged, err := rs.log.stagePrompt(ctx, at.workflowID, at.nodePath, &marotte.EntryPrompt{ID: entryID, Text: text, Caller: from})
	if err != nil {
		slog.Error("run log: the words for a step could not be placed in its record, so they were not sent",
			"run", at.workflowID, "node_path", scrubLog(at.nodePath), "error", err)
		return p, fmt.Errorf("%w: %w", errStepUnrecorded, err)
	}
	p.staged = staged
	return p, nil
}

func (p *stepPlacement) withdraw(rs *Runs) {
	if p.staged {
		rs.log.unstagePrompt(p.at.workflowID, p.at.nodePath, p.id)
	}
}

func (p *stepPlacement) landed(ctx context.Context, rs *Runs, host marotte.ChatID) {
	if p.staged || p.at.nodePath == "" {
		return
	}
	rs.RunSteer(ctx, p.at.workflowID, p.at.nodePath, p.id, &marotte.EntrySteer{
		Text: p.text, Origin: marotte.SteerOriginUser, State: marotte.SteerStateRead, Caller: p.from,
	})
	rs.bindStepSteers(p.at, host)
}

func (rs *Runs) bindStepSteers(at stepAddr, host marotte.ChatID) {
	if rs.log == nil || at.session == "" {
		return
	}
	if t := rs.log.turn(at.workflowID, at.nodePath); t != nil {
		rs.steers.bind(at.workflowID, at.nodePath, at.session, host, t.ID())
	}
}

// removeStepSteer deletes one unread row from a step's dock, as the chat's steer_remove does.
func (rs *Runs) removeStepSteer(ctx context.Context, workflowID, nodePath, steerID string) error {
	if steerID == "" {
		return command.StatusError(http.StatusBadRequest, command.ErrInvalidPayload)
	}
	// A removal of a row KAS may hold resubmits the rows it keeps as one steer.
	resends := func(key marotte.ChatID) bool { return rs.steers.queue.removeResends(key, steerID) }
	return rs.withStepSteers(ctx, workflowID, nodePath, resends, func(t command.SteerTarget) error {
		return command.RemoveSteerFrom(ctx, t, steerID, rs.endStepSteerOp(t.Key))
	})
}

// clearStepSteers discards every unread row of a step's dock, as the chat's steer_clear does.
func (rs *Runs) clearStepSteers(ctx context.Context, workflowID, nodePath string) error {
	return rs.withStepSteers(ctx, workflowID, nodePath, nil, func(t command.SteerTarget) error {
		_, err := command.ClearSteersIn(ctx, t, rs.endStepSteerOp(t.Key))
		return err
	})
}

// withStepSteers runs op, clear and resubmit alike, under one lease. Where sends (nil: never) reports that op may send
// a steer, it is admitted first; sends reads under the steer op lock (LockSteerOps), so no other send moves a row
// into KAS before op runs. It never opens a host session: a step with rows is running, and a dead host's rows were already
// retired.
func (rs *Runs) withStepSteers(
	ctx context.Context, workflowID, nodePath string, sends func(marotte.ChatID) bool, op func(command.SteerTarget) error,
) error {
	sessions := rs.steers.sessionsAt(workflowID, nodePath)
	if nodePath == "" || len(sessions) == 0 {
		return command.StatusErrorReason(http.StatusNotFound, command.SteerRefuseNotWaiting,
			errors.New("that message is no longer waiting"))
	}
	var a runAdmission
	defer func() { a.settle(workflowID) }()
	lease, err := rs.life.admit(workflowID)
	if err != nil {
		return command.StatusErrorReason(http.StatusConflict, string(marotte.RunStepBusy),
			errors.New("the run is being deleted, so its waiting messages cannot change now"))
	}
	defer lease.end()
	key := marotte.StepSteerKey(sessions[0])
	unlock, err := rs.steers.queue.LockSteerOps(ctx, key)
	if err != nil {
		return command.StatusError(http.StatusServiceUnavailable, err)
	}
	defer unlock()
	if sends != nil && sends(key) {
		if a, err = rs.admitRunWork(refuseClosed, workflowID, ""); err != nil {
			return err
		}
	}
	return op(rs.steers.steerTarget(lease, a, sessions[0]))
}

// A step's rows are never rerouted: its turn end already retired them.
func (rs *Runs) endStepSteerOp(key marotte.ChatID) func(opID string) {
	return func(opID string) { rs.steers.queue.EndOp(key, opID) }
}

func (rt *Runtime) runStepSteerJob(job command.SteerJob) {
	rt.lifecycle.inflight.Go(func() {
		ctx, cancel := rt.lifecycle.TurnContext(context.Background())
		defer cancel()
		steers := rt.runs.steers
		t, ok := steers.target(job.Chat)
		if !ok {
			return
		}
		a, ok := rt.runs.admitStepFlush(ctx, job.Chat, t.workflowID)
		if !ok {
			return
		}
		defer a.settle(t.workflowID)
		// A flush scheduled during a Delete waits for its outcome rather than dropping the rows.
		lease, err := rt.runs.life.admitWhenSettled(ctx, t.workflowID)
		if err != nil {
			return
		}
		defer lease.end()
		unlock, err := steers.queue.LockSteerOps(ctx, job.Chat)
		if err != nil {
			return
		}
		defer unlock()
		_, ok = steers.target(job.Chat)
		session, _ := job.Chat.StepSession()
		if !ok {
			return
		}
		command.SendPlanned(ctx, steers.steerTarget(lease, a, session), steers.queue.PlanFlush(job.Chat))
	})
}

// admitStepFlush admits a step's flush, waiting while the gate refuses it rather than dropping the job: the plan moves
// the rows it sends to where KAS may hold them, so it is made only once admitted. False at ctx's end or once the
// step's steering target is gone: a retirement wakes the wait, as a gate move does.
func (rs *Runs) admitStepFlush(ctx context.Context, key marotte.ChatID, workflowID string) (runAdmission, bool) {
	for logged := false; ; logged = true {
		// Both taken before the reads they wake, so a move or retirement between a read and the wait is not lost.
		moved, retired := rs.gate.moves(), rs.steers.retired()
		if _, ok := rs.steers.target(key); !ok {
			return runAdmission{}, false
		}
		a, err := rs.admitRunWork(refuseClosed, workflowID, "")
		if err == nil {
			return a, true
		}
		if !logged {
			slog.Info("a step's waiting messages wait until the agent's sign-in can be answered",
				"workflow_id", workflowID, "chat", key, "error", err)
		}
		select {
		case <-moved:
		case <-retired:
		case <-ctx.Done():
			return runAdmission{}, false
		}
	}
}
