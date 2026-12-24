package agent

// A turn ends by its own end, its bridge's death, or a marotte crash; the first two close here, the third is
// internal/chat's store-open closer.

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/durable"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/notice"
	"github.com/cplieger/marotte/internal/rpcerr"
	"github.com/cplieger/marotte/internal/sanitize"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/turnlog"
)

// turnCloser names the local step ending a turn rather than a stop reason.
type turnCloser int

const (
	closerPromptResponse turnCloser = iota
	// closerPromptFailure is the prompt call failing before the turn could end.
	closerPromptFailure
	// closerBridgeDeath is the bridge's stream ending, or a deliberate stop, with a turn open.
	closerBridgeDeath
	// closerWireEnd is the engine's own turn_end bracket, the ONLY closer setting WireEnded.
	closerWireEnd
	// closerBracketLost is a turn_start arriving while an acked own turn is open (a bound prompt, or a wire turn,
	// fold-opened included): its turn_end was lost or never sent (bindPending).
	closerBracketLost
	// closerCancelGrace and closerKASIdle are marotte ceasing to wait for a wire turn's turn_end: after a cancel
	// (ArmWireCancelGrace), or after KAS reported no turn running (WireTurnActivity). A turn_end arriving first wins
	// the claim.
	closerCancelGrace
	closerKASIdle
	// closerPromptHandoff is the send gate closing a fold-opened wire turn so an admitted prompt can own the chat
	// (AwaitPromptSend). KAS may have reported nothing, so it claims no idle.
	closerPromptHandoff
)

// kasIdleReason is what a turn closed by closerKASIdle says.
const kasIdleReason = "The agent went idle without ending this turn, so marotte closed it."

// promptHandoffReason is what a turn closed by closerPromptHandoff says.
const promptHandoffReason = "The agent's turn had no start marker, so marotte closed it to send your next prompt."

// deathInterruptCause is a turn's public sentence when the bridge's stream ended mid-turn. It claims only what was
// observed: nothing reads the exit status, so a closed pipe is not an exit.
const deathInterruptCause = "The connection to the agent closed before the turn finished."

// "type continue" is the remedy.
const shutdownInterruptCause marotte.InterruptCause = "The server restarted while this turn was running. Send the prompt again, or type continue."

// maxReasonBytes bounds a persisted failure reason, as rpcerr.Text does.
const maxReasonBytes = 2048

// reasonFor settles what a close says: the closer's cause, else the outcome's default, else nothing. Sanitized and
// capped: every non-constant source is upstream text.
func reasonFor(o marotte.TurnOutcome, supplied string) string {
	reason := supplied
	if reason == "" {
		reason = marotte.DefaultFailureReason(o)
	}
	if reason == "" {
		return ""
	}
	capped, _ := textsafe.SanitizeSingleLineCapped(sanitize.Output(reason), maxReasonBytes, "...")
	return capped
}

type turnClose struct {
	// Resp is the session/prompt response, on closerPromptResponse only.
	Resp *marotte.RPCResponse
	// Valid, on an id-scoped close, must still hold for the turn in the claim's own section (claimIfLocked).
	Valid func(lc *chatLifecycle, t *activeTurn) bool
	// Claimed is a turn its caller already claimed under mu (claimIfLocked); the close then neither waits nor claims.
	Claimed *activeTurn
	// Reason is the user-facing account; empty leaves the outcome's default sentence.
	Reason string
	// Kind is the classified failure, on closerPromptFailure only.
	Kind marotte.FailureKind
	// Turn names the ONE turn an id-scoped closer may end. Empty only with Own.
	Turn string
	// Stop is what the close concludes: the wire's on closerWireEnd, the command layer's (`interrupted` or
	// `cancelled` only) on closerPromptFailure and closerBridgeDeath, the backstop's on the grace closers.
	Stop marotte.StopReason
	// Seq is the reply's read-loop position on the prompt closers, waited for before closing; zero skips the wait.
	Seq uint64
	// Own spells "close the chat's own open turn, unless it is a prompt its turn_start has not bound" (claimBound),
	// for a closer describing the chat rather than an id it holds.
	Own    bool
	Closer turnCloser
}

// finalizeTurn claims one turn and runs the turn end rule: claim, effects, publish, with mu held for none of the
// effects, so racing closers produce one set (the second loses the claim). It reports whether it closed the turn.
func (bc *bridgeCoordinator) finalizeTurn(ctx context.Context, chatID marotte.ChatID, tc *turnClose) bool {
	t := tc.Claimed
	if t == nil {
		// The wait precedes the claim: the claim makes folds wait, so the settle would block on itself. A failure's
		// wait only orders the close after a queued turn_end; a dead ctx or gone forward still closes.
		if tc.Seq > 0 && !bc.turns.awaitClosePosition(ctx, chatID, tc.Turn, tc.Seq) && tc.Closer != closerPromptFailure {
			return false
		}
		var won bool
		if t, won = bc.claimForCloser(ctx, chatID, tc); !won {
			return false
		}
	}
	// Detached here, below awaitPosition, whose only timed escape is ctx.Done(); both doors hand a shutdown-cancelled context.
	ctx = durable.Context(ctx)
	stop, reason, kind := tc.Stop, tc.Reason, tc.Kind
	claimed := false
	switch tc.Closer {
	case closerPromptResponse:
		stop = extractStopReason(tc.Resp)
	case closerBracketLost:
		stop = marotte.StopReasonUnknown
	case closerPromptFailure, closerBridgeDeath:
		// A cause claimed on the turn beats the closer's own account.
		if cause := bc.turns.interruptCause(t); cause != "" {
			reason, kind, claimed = string(cause), "", true
		}
	case closerWireEnd, closerCancelGrace, closerKASIdle, closerPromptHandoff:
		stop, reason, kind, claimed = openStopAccount(t, tc.Closer, stop, reason, kind)
	}
	if !claimed {
		reason, kind = bc.unclaimedAccount(t, stop, reason, kind)
	}
	var answerWait time.Duration
	if tc.Closer == closerPromptFailure && graceClosed(tc.Closer, stop) {
		answerWait = command.CancelGrace
	}
	result, outcome := bc.closeTurn(ctx, t, stop, reason, kind, tc.Closer)
	bc.closeSummaryMark(ctx, chatID)
	cf := bc.closeFactsOf(t, tc.Closer, outcome)
	cf.answerWait = answerWait
	retries := func() bool { return settings.RateLimitRetry(ctx, bc.lifecycle.configDir) }
	t.closeFacts = listCloseOf(t, tc.Closer, &cf, &result, retries)
	t.closeFacts.account = bc.signin.account()
	t.closeFacts.outcome = bc.attentionEnd(t, outcome, result.FailureKind)
	// Before finish, whose idle edge asks the release: the tail's hold must already stand there.
	lifeCtx, done, ok := bc.turns.beginTail(t.lc)
	bc.turns.finish(t, &result)
	bc.releaseRemediedDuring(t)
	bc.publishClose(lifeCtx, t, &cf, done, ok)
	return true
}

// unclaimedAccount is what a close no cause was claimed on says: a sign-in failure in the sign-in's words, else the
// closer's account, else the engine's latched one.
func (bc *bridgeCoordinator) unclaimedAccount(t *activeTurn, stop marotte.StopReason, reason string, kind marotte.FailureKind) (string, marotte.FailureKind) {
	if signedOutTurn(t, stop, kind) {
		return bc.signInAccount(t, reason, kind)
	}
	if reason == "" && kind == "" {
		return engineAccount(t, stop)
	}
	return reason, kind
}

func (bc *bridgeCoordinator) closeFactsOf(t *activeTurn, closer turnCloser, outcome marotte.TurnOutcome) closeFacts {
	cf := closeFacts{
		outcome: outcome, fence: fenceOf(t), turnID: t.ID,
		unattended: closer == closerKASIdle || closer == closerPromptHandoff || t.openStop != "",
	}
	if closer == closerBridgeDeath {
		cf.exit = bc.turns.forwardExit(t.Chat)
	}
	return cf
}

// planned reports whether t wrote a plan, which the reader saw.
func planned(t *activeTurn) bool { return t.Log != nil && t.Log.Planned() }

// promptBound reports whether kiro-cli received t's prompt (its turn_bind landed).
func promptBound(t *activeTurn) bool {
	if t.Log == nil {
		return false
	}
	select {
	case <-t.Log.Bound():
		return true
	default:
		return false
	}
}

// listCloseOf is the close's facts the run list reads at finish (runList.turnClosed): its grade and outcome, whether it
// failed on a model throttle and marotte continues it, whether the turn ended clean on the wire with nothing
// emitted, which re-sends a retry-marked prompt once, and the remedy a failure that kept its prompt from running
// waits on (runList.oweResend). retries is the Settings switch, read only for a throttled turn.
func listCloseOf(t *activeTurn, closer turnCloser, cf *closeFacts, result *marotte.TurnResult, retries func() bool) *listClose {
	throttled := cf.outcome == marotte.TurnOutcomeFailed && throttledTurn(t)
	return &listClose{
		clean:      command.CloseFacts{Outcome: cf.outcome, Unattended: cf.unattended}.Clean(),
		handoff:    closer == closerPromptHandoff,
		emptyRetry: result.WireEnded && result.Stop == marotte.StopReasonEndTurn && result.EmittedNothing,
		resend:     resendRemedyOf(result.FailureKind, result.EmittedNothing && !planned(t)),
		unbound:    !promptBound(t),
		at:         time.Now(),
		retryID:    "retry-" + t.ID,
		outcome:    cf.outcome,
		throttled:  throttled,
		// A Bot turn and a run's host session have nobody to continue for; a step's session has no run list.
		autoContinue: throttled && !t.automatic && !marotte.IsRunHostChat(t.Chat) && retries(),
	}
}

// releaseRemediedDuring releases t's resend at once when its remedy succeeded while t was open (remediedSince).
func (bc *bridgeCoordinator) releaseRemediedDuring(t *activeTurn) {
	if r := t.closeFacts.resend; r != resendNone && bc.remediedSince(t.lc, r, t.Opened) {
		bc.releaseResend(t.Chat, r)
	}
}

// throttledTurn reports a turn whose engine error is the account's model rate limit.
func throttledTurn(t *activeTurn) bool {
	e := t.Log.EngineError()
	return e != nil && rpcerr.Mapped{ErrorType: e.ErrorType, RetryErrorType: e.RetryErrorType}.Throttle()
}

// creditsSpentTurn reports a turn whose engine error says the account's credits are used up.
func creditsSpentTurn(t *activeTurn) bool {
	e := t.Log.EngineError()
	return e != nil && rpcerr.CreditsSpent(e.ErrorType, e.Message)
}

// attentionEnd is how a wake t carried ends: attnNeedsPerson when t failed on what only a person can clear, else t's
// outcome.
func (bc *bridgeCoordinator) attentionEnd(t *activeTurn, outcome marotte.TurnOutcome, kind marotte.FailureKind) marotte.TurnOutcome {
	if marotte.SeverityOf(outcome) == marotte.TurnSeverityBroken &&
		(creditsSpentTurn(t) || kind == marotte.FailureKindSignIn && bc.signin.signedOut()) {
		return attnNeedsPerson
	}
	return outcome
}

// graceClosed reports a close marotte's cancel grace made. A prompt's failure concludes `cancelled` only on
// command.ErrCancelGraceExpired.
func graceClosed(closer turnCloser, stop marotte.StopReason) bool {
	return closer == closerCancelGrace || closer == closerPromptFailure && stop == marotte.StopReasonCancelled
}

// publishClose runs the turn's close tail on lifeCtx, counted and held by beginTail (done, ok), which it ends on
// every path that starts none.
func (bc *bridgeCoordinator) publishClose(lifeCtx context.Context, t *activeTurn, cf *closeFacts, done func(), ok bool) {
	if bc.onTurnClosed != nil {
		bc.onTurnClosed(t.Chat, t.ID)
	}
	if cf.outcome == marotte.TurnOutcomeCompleted && bc.onTurnCompleted != nil {
		bc.onTurnCompleted()
	}
	// Before the tail, whose hold keeps the chat's next turn from opening above the line.
	bc.landParkedProfile(lifeCtx, t.Chat)
	// The tail is the life's work: a turn closed once its life ended runs none.
	if !ok {
		done()
		return
	}
	// Its own goroutine, on inflight so a drained prompt joins a held count instead of racing Shutdown's Wait. None
	// once Shutdown began: a parked model pick lands at the next spawn, and the rest needs a live bridge.
	after := func() {
		defer done()
		bc.afterTurnClose(lifeCtx, t.lc, cf)
	}
	if bc.lifecycle == nil {
		go after()
		return
	}
	if !bc.lifecycle.goUnlessDraining(after) {
		done()
	}
}

// engineAccount is a broken turn's sentence when the closer supplied none: the engine's latched display_error,
// through the prompt-failure remedy table. A clean close ignores it, and so does a stop that classifies itself, as
// the replay projection does.
func engineAccount(t *activeTurn, stop marotte.StopReason) (string, marotte.FailureKind) {
	e := t.Log.EngineError()
	c := marotte.ConcludeStopReason(stop)
	if e == nil || c.FailureKind != "" || marotte.SeverityOf(c.Outcome) != marotte.TurnSeverityBroken {
		return "", ""
	}
	text, overflow := rpcerr.Account(rpcerr.Mapped{ErrorType: e.ErrorType, RetryErrorType: e.RetryErrorType}, e.Message)
	switch {
	case overflow:
		return text, marotte.FailureKindContextLimit
	case rpcerr.GatewayKeyClass(e.ErrorType):
		return text, marotte.FailureKindGatewayKey
	}
	return text, ""
}

// signedOutTurn reports a broken turn that failed on the Kiro sign-in: the command layer classified it so (kind), or
// the engine latched a refused-credential class on it, which beats the closer's own account of the reply.
func signedOutTurn(t *activeTurn, stop marotte.StopReason, kind marotte.FailureKind) bool {
	if kind.SignIn() {
		return true
	}
	e := t.Log.EngineError()
	c := marotte.ConcludeStopReason(stop)
	return kind == "" && e != nil && rpcerr.AuthClass(e.ErrorType) &&
		c.FailureKind == "" && marotte.SeverityOf(c.Outcome) == marotte.TurnSeverityBroken
}

// signInAccount is a sign-in failure's sentence and kind, drawn from the asks t depended on unless the command layer
// already knew the provider was down (the outage gate).
func (bc *bridgeCoordinator) signInAccount(t *activeTurn, reason string, kind marotte.FailureKind) (string, marotte.FailureKind) {
	if kind == marotte.FailureKindSignInUnreachable {
		return reason, kind
	}
	return bc.signin.turnFailure(t.askMark)
}

// closeFacts is what a won close hands its pipeline: the outcome, the closed turn's id and the fence naming it, a
// death's forwarder exit, whether no one asked for the stop (command.CloseFacts.Unattended), and, when the cancel grace
// gave up on the turn's prompt call, how long to wait for the answer KAS may still send (awaitAbandonedAnswer; zero
// waits for none).
type closeFacts struct {
	exit       <-chan struct{}
	outcome    marotte.TurnOutcome
	turnID     string
	fence      command.TurnFence
	answerWait time.Duration
	unattended bool
}

// afterTurnClose runs the between-turns follow-ups in order: the wait for KAS to go idle (every later step is a
// session call), the steer ends, a model switch and the messaging choice, then the tail's end,
// after which the run list takes what runs next. Nothing once shutdown began. A turn_end is not KAS's boundary: KAS
// 2.37.1 continues the session/prompt while unread steering remains, and a clear before its idle report empties the
// buffer under that continuation. So the steer settle waits for idle and is skipped when a turn opens first, whose close resolves the
// end; a death settles at once. ctx is lc's life context, and each step first checks the life still stands, so no
// step begins once it ended.
func (bc *bridgeCoordinator) afterTurnClose(ctx context.Context, lc *chatLifecycle, cf *closeFacts) {
	chatID := lc.chatID
	if cf.exit != nil {
		bc.resolveCloseEnds(ctx, lc, cf)
	}
	bc.betweenTurns(ctx, lc, cf, func() {
		if bc.steerKASSettled != nil && !lc.endedNow() {
			bc.steerKASSettled(chatID)
		}
		if cf.exit == nil {
			bc.resolveCloseEnds(ctx, lc, cf)
		}
	})
}

// resolveCloseEnds settles the steer ends of the closed turn and older ones, then hands the run list the ends still
// owed (endsApplied). Nothing once shutdown began.
func (bc *bridgeCoordinator) resolveCloseEnds(ctx context.Context, lc *chatLifecycle, cf *closeFacts) {
	if bc.resolveEnds == nil || bc.draining() || lc.endedNow() {
		return
	}
	// A death drains its forwarder here, lock-free.
	if cf.exit != nil {
		waitForwarder(cf.exit)
	}
	// So a holder the resolve sees is another turn, not this close's prompt.
	lc.awaitReleased(ctx, cf.turnID, bc.lifecycle.admissionWait)
	if lc.endedNow() {
		return
	}
	bc.resolveEnds(ctx, lc.chatID, cf.fence)
	bc.endsApplied(lc)
}

// betweenTurns waits for KAS to go idle, then for an abandoned prompt's answer, runs atIdle once, applies a parked
// model and the chat's messaging choice, then ends the tail (endTail): the close's KAS hold is released and its run entry learns the tail ended, so
// a waiting take cannot reach the session before them. A release refused because KAS reported a run meanwhile
// repeats the wait. A wait that stood down (a turn opened, a teardown, shutdown) ends the hold and the entry with no
// take and skips atIdle.
func (bc *bridgeCoordinator) betweenTurns(ctx context.Context, lc *chatLifecycle, cf *closeFacts, atIdle func()) {
	chatID := lc.chatID
	for {
		if !lc.awaitKASIdle(ctx, cf.fence) ||
			cf.answerWait > 0 && !bc.awaitAbandonedAnswer(ctx, chatID, cf.fence, cf.answerWait) {
			lc.endTail(cf.turnID, cf.fence.Seq, true)
			return
		}
		if atIdle != nil {
			atIdle()
			atIdle = nil
		}
		if bc.applyPendingModel != nil && !lc.endedNow() {
			bc.applyPendingModel(ctx, chatID)
		}
		if bc.ensureMessaging != nil && !lc.endedNow() {
			bc.ensureMessaging(ctx, chatID)
		}
		if bc.releaseTail(lc, cf) {
			return
		}
	}
}

// releaseTail is a close tail's end at KAS idle (chatLifecycle.endTail), false when KAS reported a run meanwhile and
// the tail waits again.
func (bc *bridgeCoordinator) releaseTail(lc *chatLifecycle, cf *closeFacts) bool {
	if h := bc.turns.tailHook; h != nil {
		h(lc.chatID, false)
	}
	if !lc.endTail(cf.turnID, cf.fence.Seq, false) {
		return false
	}
	if h := bc.turns.tailHook; h != nil && !lc.endedNow() {
		h(lc.chatID, true)
	}
	return true
}

// errAbandonedAnswerLate ends the wait for a cancelled prompt's answer: KAS owes none, so the chat must not wedge.
var errAbandonedAnswerLate = errors.New("kiro-cli did not answer the cancelled prompt within the cancel grace")

// errHoldSuperseded ends the wait for a cancelled prompt's answer where awaitKASIdle would stand down.
var errHoldSuperseded = errors.New("a turn opened or the chat was re-fenced")

// awaitAbandonedAnswer waits until the answer to the prompt the cancel grace abandoned, and every frame KAS wrote
// before it, are folded. KAS writes that answer after the cancelled execution's other frames, its idle report
// included, so releasing the hold on the report alone can let the next prompt own the chat and take a trailing
// turn_completion's credits and request ids. Bounded by wait from the idle report; false where awaitKASIdle stands
// down.
func (bc *bridgeCoordinator) awaitAbandonedAnswer(
	lifeCtx context.Context, chatID marotte.ChatID, fence command.TurnFence, wait time.Duration,
) bool {
	sb := bc.bridge.mgr.get(chatID)
	if sb == nil {
		return true
	}
	held, cancel := context.WithCancelCause(lifeCtx)
	ctx, stop := context.WithTimeoutCause(held, wait, errAbandonedAnswerLate)
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		bc.turns.cancelWhenSuperseded(ctx, chatID, fence, cancel)
	}()
	defer func() {
		stop()
		cancel(nil)
		<-watched
	}()
	if seq, answered := sb.awaitAbandonedPrompt(ctx); answered {
		if bc.turns.awaitPosition(ctx, chatID, seq) {
			return true
		}
	} else if ctx.Err() == nil {
		return true
	}
	if errors.Is(context.Cause(ctx), errAbandonedAnswerLate) {
		slog.Warn("kiro-cli sent no answer to a cancelled prompt within the cancel grace; the chat's prompts go ahead",
			"chat_id", chatID, "grace", wait)
		return true
	}
	return false
}

func (bc *bridgeCoordinator) draining() bool {
	return bc.lifecycle != nil && bc.lifecycle.draining.Load()
}

// waitForwarder waits for a dead bridge's forward goroutine, bounded like the
// resolver's own wait.
func waitForwarder(exit <-chan struct{}) {
	timer := time.NewTimer(command.ResendBridgeWait)
	defer timer.Stop()
	select {
	case <-exit:
	case <-timer.C:
	}
}

// claimForCloser claims the turn a closer ends: an id that turn, Own the chat's own. Neither opens a turn, so a late
// bracket makes no phantom; an empty id closes nothing.
func (bc *bridgeCoordinator) claimForCloser(ctx context.Context, chatID marotte.ChatID, tc *turnClose) (*activeTurn, bool) {
	if tc.Own {
		return bc.turns.claimBound(ctx, chatID)
	}
	if tc.Turn == "" {
		slog.Warn("a turn closer named no turn, so it closed nothing",
			"chat_id", chatID, "closer", tc.Closer)
		return nil, false
	}
	t, won := bc.turns.claimTurn(ctx, chatID, tc.Turn, &claimRule{
		valid:      tc.Valid,
		graceClose: graceClosed(tc.Closer, tc.Stop),
	})
	if !won {
		// Two closers racing one fault (turn_end and the prompt response): the first won.
		slog.Debug("a turn closer lost its claim", "chat_id", chatID, "closer", tc.Closer, "turn", tc.Turn)
	}
	return t, won
}

// closeTurn runs the turn end rule on a claimed turn: the accumulator seals lanes, aborts unsettled calls and
// appends the turn_close with its aggregate; sealed entries are announced, the header counters follow, and the
// push fires. It returns the outcome the turn_close states.
func (bc *bridgeCoordinator) closeTurn(ctx context.Context, t *activeTurn, stop marotte.StopReason, reason string, kind marotte.FailureKind, closer turnCloser) (marotte.TurnResult, marotte.TurnOutcome) {
	chatID := t.Chat
	c := bc.concludeStop(chatID, stop, reason, kind)
	if closer == closerPromptResponse && stop == marotte.StopReasonEndTurn && !t.Log.Emitted() && t.unbracketedPrompt() {
		c = c.Unobserved()
	}
	statusDesc := bc.turns.statusDescription(t)
	sealed, err := t.Log.Close(ctx, c)
	translate.PublishSealed(ctx, broadcastFunc(bc.broadcast), chatID, "", sealed)
	if bc.steerTurnEnded != nil {
		end := command.SteerTurnEnd{TurnID: t.ID, Source: t.Source, TurnSeq: t.Seq, BridgeDeath: closer == closerBridgeDeath}
		if end.BridgeDeath {
			end.Exit = bc.turns.forwardExit(chatID)
		}
		bc.steerTurnEnded(chatID, end)
	}
	switch {
	case errors.Is(err, turnlog.ErrClosed):
		// Another closer wrote the turn_close first; the record must still finish.
		slog.Warn("a turn closer found the turn_close already on disk", "chat_id", chatID, "turn", t.ID, "closer", closer)
	case err != nil:
		slog.Error("close a turn in the entry log", "chat_id", chatID, "turn", t.ID, "closer", closer, "error", err)
	}
	if err := bc.chatStore.WriteCounters(ctx, chatID); err != nil {
		slog.Warn("turn closed but the header's counters did not follow", "chat_id", chatID, "turn", t.ID, "error", err)
	}
	// After WriteCounters: the engine reads LastTurnEndedAt for an idle trigger's anchor.
	if bc.turns.rules != nil {
		bc.turns.rules.TurnClosed(chatID, t.ID, t.caller)
	}
	// The push reads the turn_close's outcome, so a silent end_turn graded `empty` is not a clean finish.
	concluded := c.WithContent(t.Log.Emitted())
	concluded.CreditsSpent = creditsSpentTurn(t)
	bc.pushTurnOutcome(ctx, chatID, concluded, statusDesc, t.caller, t.automatic)
	var engineClass string
	if e := t.Log.EngineError(); e != nil {
		engineClass = e.ErrorType
	}
	return marotte.TurnResult{
		Stop:            stop,
		Reason:          c.Reason,
		FailureKind:     c.FailureKind,
		EmittedNothing:  !t.Log.Emitted(),
		WireEnded:       closer == closerWireEnd,
		EngineErrorType: engineClass,
	}, concluded.Outcome
}

type broadcastFunc func(ctx context.Context, e marotte.ServerEvent)

// Broadcast publishes e.
func (f broadcastFunc) Broadcast(ctx context.Context, e marotte.ServerEvent) { f(ctx, e) }

// A closer's own reason or kind replaces the stop's account as a pair. An unmapped stop logs once per value.
func (bc *bridgeCoordinator) concludeStop(
	chatID marotte.ChatID,
	stop marotte.StopReason,
	reason string,
	kind marotte.FailureKind,
) marotte.TurnConclusion {
	c := marotte.ConcludeStopReason(stop)
	if reason != "" || kind != "" {
		c.Reason, c.FailureKind = reason, kind
	}
	c.EmptyIfSilent = stop == marotte.StopReasonEndTurn
	if !c.Known {
		if _, seen := bc.unknownStops.LoadOrStore(stop, struct{}{}); !seen {
			slog.Warn("a turn ended on a stop reason marotte does not map",
				"chat_id", chatID, "stop_reason", stop)
		}
	}
	c.Reason = reasonFor(c.Outcome, c.Reason)
	if c.Reason == "" && marotte.SeverityOf(c.Outcome) == marotte.TurnSeverityBroken {
		// Unreachable while DefaultFailureReason covers every broken outcome; logged since the cost is a bodiless red card.
		slog.Warn("a broken turn closed with no reason to show",
			"chat_id", chatID, "outcome", c.Outcome, "stop_reason", stop)
	}
	return c
}

// finishAskSettled hears that one of chatID's chat-session asks settled, which may release its parked finish. Off
// the tracker's call, which holds its own lock.
func (bc *bridgeCoordinator) finishAskSettled(chatID marotte.ChatID) {
	bc.spawnRun(func() { bc.releaseFinish(context.Background(), chatID) })
}

// dropFinish drops chatID's parked finish: its last tab closed.
func (bc *bridgeCoordinator) dropFinish(chatID marotte.ChatID) {
	bc.finishMu.Lock()
	defer bc.finishMu.Unlock()
	delete(bc.finishes, chatID)
}

// releaseFinish raises chatID's parked finish once the chat has neither an open turn nor a pending ask, and drops
// it once the chat is gone. The reads run before finishMu: the chat store and the turn registry take locks of their own.
func (bc *bridgeCoordinator) releaseFinish(ctx context.Context, chatID marotte.ChatID) {
	_, exists, err := bc.chatStore.Lookup(ctx, chatID)
	if err != nil {
		// An unread record may still exist: the finish stays parked for the next release.
		slog.Warn("finish notice: chat record unreadable, kept parked", "chat_id", chatID, "error", err)
		return
	}
	waits := exists && (bc.turns.turnOpen(chatID) || bc.chatHasAsk(chatID))
	if waits {
		return
	}
	bc.finishMu.Lock()
	n, ok := bc.finishes[chatID]
	delete(bc.finishes, chatID)
	bc.finishMu.Unlock()
	if ok && exists {
		bc.Notify(ctx, chatID, &n)
	}
}

// pushTurnOutcome parks a finished turn's notification in the chat's finish slot, reading the severity so it never
// claims success, then releases the slot if nothing holds it. Every close releases, so a finish parked behind a turn
// that closes under a live run or stopped is still raised. caller is the opening prompt's caller; an automatic turn
// (activeTurn.automatic) notifies a clean end under bot_rule.
func (bc *bridgeCoordinator) pushTurnOutcome(
	ctx context.Context,
	chatID marotte.ChatID,
	c marotte.TurnConclusion,
	statusDesc string,
	caller *marotte.Caller,
	automatic bool,
) {
	defer bc.releaseFinish(ctx, chatID)
	severity := marotte.SeverityOf(c.Outcome)
	// The turn ended but a run it launched is still on the wire (`run_workflow` returns at creation); the run's
	// own `run_outcome` push covers it. Not a Bot's broken turn, nor one that failed on spent credits: the run's push
	// says nothing about the turn failing, and only a person can add credits.
	if bc.chatHasLiveRun != nil && bc.chatHasLiveRun(chatID) &&
		(severity != marotte.TurnSeverityBroken || !c.CreditsSpent && !bc.isBot(ctx, chatID)) {
		slog.Debug("withholding the turn notification: a run this chat launched is still live",
			"chat_id", chatID, "outcome", c.Outcome)
		return
	}
	var n marotte.NotificationPayload
	switch severity {
	case marotte.TurnSeverityClean:
		if automatic {
			n = notice.RuleTurnFinished(bc.NoticeTarget(ctx, chatID, ""), caller, statusDesc)
		} else {
			n = notice.TurnFinished(bc.NoticeTarget(ctx, chatID, ""), statusDesc)
		}
	case marotte.TurnSeverityBroken:
		n = notice.TurnFailed(bc.NoticeTarget(ctx, chatID, ""), c.Reason)
	case marotte.TurnSeverityStopped, marotte.TurnSeverityRunning:
		// A cancel was asked for and an unreadable end says nothing, so neither pushes; `running` cannot close.
		return
	}
	bc.finishMu.Lock()
	if bc.finishes == nil {
		bc.finishes = make(map[marotte.ChatID]marotte.NotificationPayload)
	}
	bc.finishes[chatID] = n
	bc.finishMu.Unlock()
}
