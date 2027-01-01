package agent

import (
	"context"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
)

// bridgeRole adapts the coordinator to command.bridgeAccess, checking for a nil *sharedBridge,
// which would become a non-nil interface.
type bridgeRole struct{ coord *bridgeCoordinator }

// Bridge returns the chat's bridge once its door has attached a session, or nil: a record still
// in its door has no session to address, so a command sees no bridge there.
func (b bridgeRole) Bridge(chatID marotte.ChatID) command.Bridge {
	sb := b.coord.bridgeFor(chatID)
	if sb == nil || !sb.hasSession() {
		return nil
	}
	return sb
}

// OpenBridge ensures a bridge exists for the chat (typed-nil checked), with the caller's open hold on it.
func (b bridgeRole) OpenBridge(ctx context.Context, chatID marotte.ChatID, model string) (command.Bridge, func(), error) {
	sb, release, err := b.coord.openBridge(ctx, chatID, model)
	if err != nil || sb == nil {
		return nil, release, err
	}
	return sb, release, nil
}

// OpenBridgeAt is OpenBridge for the holder of res.
func (b bridgeRole) OpenBridgeAt(
	ctx context.Context, chatID marotte.ChatID, model string, res command.Reservation,
) (command.Bridge, func(), error) {
	sb, release, err := b.coord.openBridgeAt(ctx, chatID, model, res)
	if err != nil || sb == nil {
		return nil, release, err
	}
	return sb, release, nil
}

// RefreshForRetry abandons the empty turn's session as one lease on its entry (bridgeCoordinator.refreshForRetry).
func (b bridgeRole) RefreshForRetry(ctx context.Context, chatID marotte.ChatID, sb command.Bridge) error {
	entry, ok := sb.(*sharedBridge)
	if !ok {
		return marotte.ErrSessionClosed
	}
	return b.coord.refreshForRetry(ctx, chatID, entry)
}

// BridgeLive reports a bridge for the chat that is past its session open.
func (b bridgeRole) BridgeLive(chatID marotte.ChatID) bool { return b.coord.bridgeLive(chatID) }

// CallBudget is the engine owner's stall-aware budget (engineOwner.stallAware).
func (b bridgeRole) CallBudget(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return b.coord.engine.stallAware(ctx, d)
}

// DeleteChatStateByChain deletes a chat's runs and KAS sessions from a captured chain. Order is the contract: runs
// before sessions (KAS refuses a session owning a live run), sessions before the bridge closes, then Reap.
func (rt *Runtime) DeleteChatStateByChain(ctx context.Context, chatID marotte.ChatID, sessionChain []string, cause command.RunStopCause) {
	stop := runStop{}
	switch cause {
	case command.RunStopTabClosed:
		stop = userStop(stopWhyTabClosed)
	case command.RunStopChatDeleted:
		stop = userStop(stopWhyChatDeleted)
	case command.RunStopRetention:
	}
	rt.beginSteerTeardown(ctx, chatID, false)
	rt.AwaitSessionLeases(ctx, chatID)
	rt.runs.deleteForSessions(ctx, chatID, sessionChain, stop)
	rt.deleteSessions(ctx, chatID, sessionChain)
	rt.cleanupChatState(ctx, chatID)
	rt.translator.EndSummaryStreak(chatID)
	rt.translator.ForgetCompaction(chatID)
	rt.reapSessions(sessionChain)
	rt.router.forgetChildren(sessionChain)
	rt.translator.ForgetSubagents(chatID)
	rt.subagents.forgetChat(chatID)
}

// CloseChatState tears down in-memory state without touching the KAS session, so a reopen session/loads it, and
// stops the chat's runs too with stopRuns, a person's close (Runs.stopChatRuns).
func (rt *Runtime) CloseChatState(ctx context.Context, chatID marotte.ChatID, stopRuns bool) {
	rt.beginSteerTeardown(ctx, chatID, true)
	if stopRuns {
		rt.runs.stopChatRuns(ctx, chatID)
	}
	rt.cleanupChatState(ctx, chatID)
}

// DischargeWaiting ends a chat's retained waiting_on_user claim and broadcasts the clear.
func (rt *Runtime) DischargeWaiting(ctx context.Context, chatID marotte.ChatID) {
	if !rt.bus.chatStatus.clearWaiting(chatID) {
		return
	}
	rt.bus.Broadcast(ctx, marotte.NewEvent(marotte.EventChatStatus, chatID, marotte.ChatStatusPayload{}))
}

// OpenTurn appends the turn_open and creates the registry record together; an answering source
// discharges the waiting claim.
func (rt *Runtime) OpenTurn(ctx context.Context, chatID marotte.ChatID, open command.TurnOpen) (string, error) {
	id, err := rt.coord.openTurn(ctx, chatID, open)
	if err == nil && open.UserAnswered() {
		rt.DischargeWaiting(ctx, chatID)
	}
	return id, err
}

// StartTurn stamps the model and credit baseline onto the turn, with the bridge live, just before the call.
func (rt *Runtime) StartTurn(ctx context.Context, turn command.TurnRef, cancel context.CancelCauseFunc) bool {
	return rt.coord.startTurn(ctx, turn, cancel)
}

// EndPromptCall forgets the turn's call once it returned.
func (rt *Runtime) EndPromptCall(turn command.TurnRef) {
	rt.coord.endPromptCall(turn)
}

// LifeStamp is the life gate's position now.
func (rt *Runtime) LifeStamp() uint64 { return rt.coord.LifeStamp() }

// AwaitNoClose waits until no close or empty-turn refresh of chatID is held.
func (rt *Runtime) AwaitNoClose(ctx context.Context, chatID marotte.ChatID) (bool, error) {
	return rt.coord.AwaitNoClose(ctx, chatID)
}

// ReleaseTurnReservation frees the chat's admission slot and wakes waiters.
func (rt *Runtime) ReleaseTurnReservation(res command.Reservation) {
	rt.coord.ReleaseTurnReservation(res)
}

// AwaitTurn blocks until the named turn has finalized and reports what it did.
func (rt *Runtime) AwaitTurn(ctx context.Context, chatID marotte.ChatID, turnID string) (marotte.TurnResult, error) {
	return rt.coord.awaitTurn(ctx, chatID, turnID)
}

// AwaitTurnBound blocks until KAS binds the named turn's prompt or the turn finalizes unbound.
func (rt *Runtime) AwaitTurnBound(ctx context.Context, chatID marotte.ChatID, turnID string) (bool, error) {
	return rt.coord.awaitTurnBound(ctx, chatID, turnID)
}

// ReleaseTurn gives up the completion handle OpenTurn issued.
func (rt *Runtime) ReleaseTurn(chatID marotte.ChatID, turnID string) {
	rt.coord.releaseTurn(chatID, turnID)
}

// SettleTurnOnResponse closes the turn on its settling response once the queue behind it is consumed, unless turn_end got there first.
func (rt *Runtime) SettleTurnOnResponse(ctx context.Context, chatID marotte.ChatID, turnID string, seq uint64, resp *marotte.RPCResponse) {
	rt.coord.settleTurnOnResponse(ctx, chatID, turnID, seq, resp)
}

// TurnIsOpen reports whether turnID is an open, non-finalizing turn of the chat's live lifecycle.
func (rt *Runtime) TurnIsOpen(chatID marotte.ChatID, turnID string) bool {
	return rt.coord.turns.isOpen(chatID, turnID)
}

// RequestStop records a stop for cause and captures the turns it targets.
func (rt *Runtime) RequestStop(chatID marotte.ChatID, cause marotte.TurnStopCause) *command.TurnStop {
	return rt.coord.RequestStop(chatID, cause)
}

// ReleaseStop lifts the stop's hold on the chat's sends.
func (rt *Runtime) ReleaseStop(stop *command.TurnStop) {
	rt.coord.ReleaseStop(stop)
}

// ArmStopGrace backstops the stop's captured targets with the grace budget d.
func (rt *Runtime) ArmStopGrace(stop *command.TurnStop, d time.Duration) bool {
	return rt.coord.ArmStopGrace(stop, d)
}

// AdmissionHolderSource reports who holds the admission slot: the open turn, else the reservation.
func (rt *Runtime) AdmissionHolderSource(chatID marotte.ChatID) (marotte.TurnOpenSource, bool) {
	return rt.coord.AdmissionHolderSource(chatID)
}

// RequestCompact is the reader's Compact press (compactPresses.request).
func (rt *Runtime) RequestCompact(
	ctx context.Context, chatID marotte.ChatID, instructions string,
) (command.CompactOutcome, error) {
	return rt.coord.compact.request(ctx, chatID, instructions)
}

// AbandonInFlightTurn finalizes a turn that failed before it could end.
func (rt *Runtime) AbandonInFlightTurn(ctx context.Context, chatID marotte.ChatID, turnID string, stop marotte.StopReason, reason string, kind marotte.FailureKind, seq uint64) {
	rt.coord.abandonInFlightTurn(ctx, chatID, turnID, stop, reason, kind, seq)
}

// TurnBlocked reports whether the identity provider stayed down through one bounded reprobe.
func (rt *Runtime) TurnBlocked(ctx context.Context) bool { return rt.signin.turnBlocked(ctx) }

var _ command.ProcessNotes = (*Runtime)(nil)

// SteerProcessNotes steers the chat's held stopped-processes note (stoppedProcesses.steerChat) and the ends of jobs its
// agent never heard of (steerLostJobEnds).
func (rt *Runtime) SteerProcessNotes(ctx context.Context, chatID marotte.ChatID, caller command.SessionCaller) {
	rt.stoppedProcesses().steerChat(ctx, chatID, caller)
	rt.steerLostJobEnds(ctx, chatID, caller)
}

var _ command.SessionRenamer = (*Runtime)(nil)

// RenameSession renames a session, resident or not, with an engine call.
func (rt *Runtime) RenameSession(ctx context.Context, sessionID, title string) error {
	raw, err := rt.engine.renameSessionRaw(ctx, sessionID, title)
	if err != nil {
		return err
	}
	return command.RenameResultOutcome(raw)
}

// Submit places a sent message on the chat's run list.
func (rt *Runtime) Submit(ctx context.Context, chatID marotte.ChatID, stamp uint64, s *command.Submission) (command.SubmitAnswer, error) {
	return rt.coord.Submit(ctx, chatID, stamp, s)
}

// TakeIdle takes the chat for a revert or a summary, which run now or not at all.
func (rt *Runtime) TakeIdle(
	ctx context.Context, chatID marotte.ChatID, kind command.IdleKind, stamp uint64,
) (command.IdleAdmission, command.Reservation, string) {
	return rt.coord.TakeIdle(ctx, chatID, kind, stamp)
}

// SummaryLaunched reports a granted summary's open, or its refusal before the open.
func (rt *Runtime) SummaryLaunched(chatID marotte.ChatID, entryID string, res command.Reservation, turnID string, err error) {
	rt.coord.SummaryLaunched(chatID, entryID, res, turnID, err)
}

// SendNow moves a queued row to the front and stops the turn the press was drawn against.
func (rt *Runtime) SendNow(ctx context.Context, chatID marotte.ChatID, stamp uint64, id, stop string, hasStop bool) (command.RunStop, error) {
	return rt.coord.SendNow(ctx, chatID, stamp, id, stop, hasStop)
}

// ClearNext undoes a send-now whose stop was not delivered.
func (rt *Runtime) ClearNext(chatID marotte.ChatID, id string) { rt.coord.ClearNext(chatID, id) }

// DraftSaved is chatID's draft saved as text.
func (rt *Runtime) DraftSaved(chatID marotte.ChatID, text string) { rt.coord.DraftSaved(chatID, text) }

// Unqueue removes a waiting row.
func (rt *Runtime) Unqueue(ctx context.Context, chatID marotte.ChatID, id string) error {
	return rt.coord.Unqueue(ctx, chatID, id)
}

// Resume lets the rows a stop paused go in order.
func (rt *Runtime) Resume(ctx context.Context, chatID marotte.ChatID, stamp uint64) error {
	return rt.coord.Resume(ctx, chatID, stamp)
}

// HoldInjected holds (on) or releases (off) what outside senders send the chat's Bot (bridgeCoordinator.HoldInjected).
func (rt *Runtime) HoldInjected(chatID marotte.ChatID, on bool) {
	rt.coord.HoldInjected(chatID, on)
}

// Stop stops the live entry target names.
func (rt *Runtime) Stop(ctx context.Context, chatID marotte.ChatID, target string) command.RunStop {
	return rt.coord.Stop(ctx, chatID, target)
}

// StopUndone restores what a stop whose session/cancel was not delivered marked.
func (rt *Runtime) StopUndone(chatID marotte.ChatID, stop *command.TurnStop) {
	rt.coord.StopUndone(chatID, stop)
}

// RunView is the chat's run list as the header draws it.
func (rt *Runtime) RunView(ctx context.Context, chatID marotte.ChatID) marotte.RunView {
	return rt.coord.RunView(ctx, chatID)
}
