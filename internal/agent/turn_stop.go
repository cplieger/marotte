package agent

// A chat stop acts on the turns that ran when it was asked for, captured in one section, never on whatever
// holds the chat once its session/cancel has gone out.

import (
	"context"
	"log/slog"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/durable"
	"github.com/cplieger/marotte/internal/marotte"
)

func refOf(t *activeTurn) command.TurnRef { return command.TurnRef{Chat: t.Chat, Turn: t.ID} }

// requestStop records the stop and its cause on the open sequence and on stopCount, which refuses the write of a send
// the gate already let go and any later attempt of it (sendStops), holds the chat's sends until releaseStop, and
// captures its targets. An unsent prompt, or an admitted one whose turn has not opened, is the target only when nothing
// else runs: own is none, closing or the prompt itself, and KAS reports no run, so the send gate would send it next.
// Behind a running turn it waits, and goes once that turn ends. No lifecycle, no stop.
//
// The newest stop's cause wins, except that a teardown's outlives a later stop of the same turns: that stop can land
// before the clear the teardown's session/cancel produced is folded, and the clear's fate is the teardown's.
func (r *turnRegistry) requestStop(chatID marotte.ChatID, cause marotte.TurnStopCause) *command.TurnStop {
	lc, ok := r.lookup(chatID)
	if !ok {
		return &command.TurnStop{Chat: chatID}
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	return r.requestStopLocked(lc, r.stopTokens.Add(1), cause)
}

// requestStopLocked is requestStop's section, under the stop token the caller minted (a run list stop stamps what it
// changed with it). Caller holds lc.mu.
func (*turnRegistry) requestStopLocked(lc *chatLifecycle, token uint64, cause marotte.TurnStopCause) *command.TurnStop {
	stop := &command.TurnStop{Chat: lc.chatID, Token: token}
	if lc.stopSeq != lc.nextSeq || lc.stopCause != marotte.TurnStopTeardown {
		lc.stopCause = cause
	}
	lc.stopSeq = lc.nextSeq
	lc.stopCount.Add(1)
	if lc.stops == nil {
		lc.stops = make(map[uint64]struct{})
	}
	lc.stops[stop.Token] = struct{}{}
	if o := lc.own; o != nil {
		stop.Own = refOf(o)
		stop.Wire = o.Source == marotte.TurnSourceWireTurnStart && !o.finalizing
	}
	if c := lc.call; c != nil {
		stop.Call = refOf(c)
	}
	lc.captureUnsentLocked(stop)
	return stop
}

// captureUnsentLocked captures requestStop's unsent target, the pending prompt. Caller holds mu.
func (lc *chatLifecycle) captureUnsentLocked(stop *command.TurnStop) {
	o, u := lc.own, lc.pending
	if (o != nil && o != u && !o.finalizing) || !lc.kas.may().admit {
		return
	}
	if u != nil && u.awaitsSend() && !u.finalizing {
		stop.Next = refOf(u)
	}
}

// releaseStop lifts one stop's send hold. A lifecycle forgotten meanwhile took the hold with it.
func (r *turnRegistry) releaseStop(stop *command.TurnStop) {
	lc, ok := r.lookup(stop.Chat)
	if !ok || stop.Token == 0 {
		return
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	if _, held := lc.stops[stop.Token]; held {
		delete(lc.stops, stop.Token)
		lc.wakeLocked()
	}
}

// ownStopped reports whether a stop was requested while the chat's current turn was open.
func (r *turnRegistry) ownStopped(chatID marotte.ChatID) bool {
	lc, ok := r.lookup(chatID)
	if !ok {
		return false
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	return lc.own != nil && lc.stoppedAfterLocked(lc.own.ID)
}

// RequestStop records a stop for cause and captures what it targets (requestStop).
func (bc *bridgeCoordinator) RequestStop(chatID marotte.ChatID, cause marotte.TurnStopCause) *command.TurnStop {
	return bc.turns.requestStop(chatID, cause)
}

// ReleaseStop lifts the stop's hold on the chat's sends.
func (bc *bridgeCoordinator) ReleaseStop(stop *command.TurnStop) {
	bc.turns.releaseStop(stop)
}

// ArmStopGrace acts on each captured target still live, in one section: Next is kept unsent, a call
// KAS has not answered within d is cancelled with command.ErrCancelGraceExpired, so the prompt-failure path closes
// its turn, and an open turn KAS started closes as cancelled at d unless its turn_end comes first, so a lost
// bracket, or a fold-opened turn no turn_end is owed for, cannot hold the chat's sends.
func (bc *bridgeCoordinator) ArmStopGrace(stop *command.TurnStop, d time.Duration) bool {
	lc, ok := bc.turns.lookup(stop.Chat)
	if !ok {
		return false
	}
	lc.mu.Lock()
	acted := lc.keepUnsentLocked(stop)
	if c := lc.call; stop.Call.Named() && c != nil && c.ID == stop.Call.Turn && c.cancel != nil {
		lc.armCallGraceLocked(c, d)
		acted = true
	}
	wire := ""
	if t := lc.liveLocked(stop.Own.Turn); stop.Wire && t != nil && !t.finalizing {
		wire = t.ID
		acted = true
	}
	lc.mu.Unlock()
	if wire != "" {
		bc.armWireGrace(stop.Chat, wire, d)
	}
	return acted
}

// keepUnsentLocked marks the stop's unsent target Next still unsent. Caller holds mu.
func (lc *chatLifecycle) keepUnsentLocked(stop *command.TurnStop) bool {
	stopTurn := func(t *activeTurn) bool {
		if t == nil || !t.awaitsSend() || t.finalizing {
			return false
		}
		t.stopped = true
		lc.wakeLocked()
		return true
	}
	return stop.Next.Named() && stopTurn(lc.liveLocked(stop.Next.Turn))
}

// armCallGraceLocked cancels t's call at d unless it ended first (endPromptCall). Caller holds mu.
func (lc *chatLifecycle) armCallGraceLocked(t *activeTurn, d time.Duration) {
	if t.graceTimer != nil {
		t.graceTimer.Stop()
	}
	t.graceTimer = time.AfterFunc(d, func() {
		lc.mu.Lock()
		cancel := t.cancel
		lc.mu.Unlock()
		if cancel == nil {
			return
		}
		slog.Warn("cancel unacked within grace; cancelled the prompt's call", "chat_id", t.Chat, "turn", t.ID, "grace", d)
		cancel(command.ErrCancelGraceExpired)
	})
}

// armWireGrace closes the named turn KAS started as cancelled at d; the close names the turn, so it never reaches a
// later one. Refused once Shutdown began: it closes its own turns, with its own account.
func (bc *bridgeCoordinator) armWireGrace(chatID marotte.ChatID, turnID string, d time.Duration) {
	bc.lifecycle.afterUnlessDraining(d, func() {
		if bc.finalizeTurn(context.Background(), chatID, &turnClose{Closer: closerCancelGrace, Stop: marotte.StopReasonCancelled, Turn: turnID}) {
			slog.Warn("cancel unacked within grace; closed the agent's turn", "chat_id", chatID, "turn", turnID, "grace", d)
		}
	})
}

// endPromptCall forgets the named turn's call once it returned: its cancel, its grace and its hold on lc.call.
func (bc *bridgeCoordinator) endPromptCall(turn command.TurnRef) {
	lc, ok := bc.turns.lookup(turn.Chat)
	if !ok {
		return
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	t := lc.turnLocked(turn.Turn)
	if lc.call != nil && lc.call.ID == turn.Turn {
		t = lc.call
		lc.call = nil
	}
	if t == nil {
		return
	}
	t.cancel = nil
	if t.graceTimer != nil {
		t.graceTimer.Stop()
		t.graceTimer = nil
	}
}

// chainStopReason is what a wake turn stopped at the chain cap says (stopChain).
const chainStopReason = "Stopped: 3 automatic turns in a row led here, so marotte did not wake this Bot. Send a message to carry on."

// stopChain stops t, a wake turn past rule.MaxDepth, as it opens: KAS's wake of an idle parent is a prompt of its own,
// so its session/cancel leaves no notice to wake the Bot again. Unlike the reader's Stop it pauses no queued row.
func (bc *bridgeCoordinator) stopChain(ctx context.Context, chatID marotte.ChatID, t *activeTurn) {
	stop := bc.turns.requestStop(chatID, marotte.TurnStopChain)
	ctx = durable.Context(ctx)
	started := bc.goUnlessDraining(func() {
		defer bc.turns.releaseStop(stop)
		sb := bc.bridgeFor(chatID)
		if sb == nil {
			return
		}
		if err := sb.Notify(ctx, marotte.MethodCancel, map[string]any{marotte.KeySessionID: sb.SessionID()}); err != nil {
			slog.Warn("chain stop: the wake turn's cancel was not delivered", "chat_id", chatID, "turn", t.ID, "error", err)
			return
		}
		slog.Info("chain stop: stopped a wake turn past the automatic chain cap", "chat_id", chatID, "turn", t.ID)
		bc.ArmStopGrace(stop, command.CancelGrace)
	})
	if !started {
		bc.turns.releaseStop(stop)
	}
}

// chainStopped reports a close that ends a chain-stopped wake turn on its cancel: KAS's cancelled end or the grace.
func chainStopped(t *activeTurn, closer turnCloser, stop marotte.StopReason) bool {
	return t.chainStop && (closer == closerCancelGrace || closer == closerWireEnd && stop == marotte.StopReasonCancelled)
}

// chainAccount is the close account of a turn closer ended: a chain-stopped wake's cancel closes interrupted with the
// chain sentence, claimed, and any other close keeps the closer's own account.
func chainAccount(t *activeTurn, closer turnCloser, stop marotte.StopReason, reason string, kind marotte.FailureKind) (marotte.StopReason, string, marotte.FailureKind, bool) {
	if chainStopped(t, closer, stop) {
		return marotte.StopReasonInterrupted, chainStopReason, "", true
	}
	return stop, reason, kind, false
}
