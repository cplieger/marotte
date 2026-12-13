package agent

// The turn_open append and the registry record are one operation under the lifecycle mutex, so the log and the
// registry never disagree about which turns exist.

import (
	"context"
	"log/slog"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/turnlog"
)

// openTurn appends the turn_open, creates its registry record and returns the turn id. A dead ctx refuses before the
// append; a held slot answers errTurnSlotHeld; a broken fence answers command.ErrTurnSuperseded, and a stop after
// the turn it replaces command.ErrTurnStopped. The turn_count rewrite runs after both locks are released, so racing
// opens both write the higher value. The caller holds one completion handle until releaseTurn.
func (bc *bridgeCoordinator) openTurn(ctx context.Context, chatID marotte.ChatID, open command.TurnOpen) (string, error) {
	if bc.turns.openHook != nil {
		bc.turns.openHook()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	source := open.Source
	spec := &chat.TurnSpec{Prompt: open.Prompt, Source: source.Name()}
	var t *activeTurn
	var parked parkedFlush
	err := bc.turns.withLifecycle(ctx, chatID, func(lc *chatLifecycle) error {
		if err := lc.openRefusalLocked(&open); err != nil {
			return err
		}
		parked = bc.parkedBeforeOpenLocked(ctx, chatID)
		opened, err := bc.chatStore.OpenTurn(ctx, chatID, spec, open.Init)
		if err != nil {
			return err
		}
		model := bc.turnOpenModel(ctx, chatID)
		log := turnlog.Open(opened.ID, bc.chatStore.Sink(chatID))
		if model != "" {
			log.SetModel(model)
		}
		t = lc.openLocked(chatID, opened, source, model, log, promptCaller(open.Prompt))
		t.askMark = bc.signin.asks.mark()
		t.takeOpenLocked(&open)
		bc.writeParkedLocked(ctx, chatID, t, &parked)
		return nil
	})
	bc.publishParkedBetween(ctx, chatID, &parked)
	if err != nil {
		return "", err
	}
	bc.announceTurnOpened(ctx, chatID, t)
	translate.PublishSealed(ctx, broadcastFunc(bc.broadcast), chatID, "", parked.sealed)
	if err := bc.chatStore.WriteCounters(ctx, chatID); err != nil {
		slog.Warn("turn opened but the header's counters did not follow", "chat_id", chatID, "turn", t.ID, "error", err)
	}
	return t.ID, nil
}

// takeOpenLocked records what open names the new turn by and the completion handles its caller holds: one, two
// when awaited. Caller holds the lifecycle's mu.
func (t *activeTurn) takeOpenLocked(open *command.TurnOpen) {
	if open.Prompt != nil {
		t.messageID, t.resends = open.Prompt.ID, open.Prompt.Resends
	}
	t.holds++
	if open.Awaited {
		t.holds++
	}
}

// openRefusalLocked is why open may not append now, nil when it may. Caller holds mu.
func (lc *chatLifecycle) openRefusalLocked(open *command.TurnOpen) error {
	switch {
	case lc.ended:
		return marotte.ErrChatClosedDuringCall
	case !lc.fenceHoldsLocked(open.Fence):
		return command.ErrTurnSuperseded
	case open.Replaces != "" && lc.stoppedAfterLocked(open.Replaces):
		return command.ErrTurnStopped
	case open.Admission != 0 && (!lc.reserved || lc.admission != open.Admission):
		return command.ErrTakeWithdrawn
	case !lc.slotFreeLocked(open.Source):
		return errTurnSlotHeld
	}
	return nil
}

// Nil when refused, and the caller drops the frame. kasTurn is KAS's id for it, "" when unknown; bracketed is
// wireTurnRecord is the model and session a wire turn opens on. A wire turn gets no turn_bind, so its open names
// the session it runs on (mcpAppTarget.onSession); an unreadable record leaves both empty.
func (bc *bridgeCoordinator) wireTurnRecord(ctx context.Context, chatID marotte.ChatID) (model, session string) {
	if ch, ok := recordOrSkip(ctx, bc.chatStore, chatID, "wire turn open"); ok {
		return ch.Model, ch.ACPSessionID
	}
	return "", ""
}

// whether a turn_start opens it. It takes no completion handle: nobody would release it.
func (bc *bridgeCoordinator) openWireTurn(ctx context.Context, chatID marotte.ChatID, kasTurn string, bracketed bool) *activeTurn {
	var t *activeTurn
	var parked parkedFlush
	created := false
	err := bc.turns.withLifecycle(ctx, chatID, func(lc *chatLifecycle) error {
		held := lc.ownHeldAgainstWireLocked(bracketed)
		if held && !lc.own.finalizing {
			// Lost the open race: fold into the turn already announced.
			t = lc.own
			return nil
		}
		if held {
			return errTurnSlotHeld
		}
		parked = bc.parkedBeforeOpenLocked(ctx, chatID)
		model, session := bc.wireTurnRecord(ctx, chatID)
		opened, err := bc.chatStore.OpenTurn(ctx, chatID, &chat.TurnSpec{
			Source: marotte.TurnOpenNameWireTurnStart, KASTurnID: kasTurn, SessionID: session,
		}, nil)
		if err != nil {
			return err
		}
		log := turnlog.Open(opened.ID, bc.chatStore.Sink(chatID))
		if model != "" {
			log.SetModel(model)
		}
		t = lc.openTurnLocked(chatID, opened, marotte.TurnSourceWireTurnStart, model, log, bracketed, nil)
		t.askMark = bc.signin.asks.mark()
		t.acked, t.kasTurn = true, kasTurn
		created = true
		bc.writeParkedLocked(ctx, chatID, t, &parked)
		return nil
	})
	bc.publishParkedBetween(ctx, chatID, &parked)
	if err != nil {
		slog.Warn("a frame with no open turn could not open one", "chat_id", chatID, "error", err)
		return nil
	}
	if !created {
		return t
	}
	if bc.steerTurnBound != nil {
		bc.steerTurnBound(chatID, t.ID)
	}
	bc.announceTurnOpened(ctx, chatID, t)
	translate.PublishSealed(ctx, broadcastFunc(bc.broadcast), chatID, "", parked.sealed)
	if err := bc.chatStore.WriteCounters(ctx, chatID); err != nil {
		slog.Warn("turn opened but the header's counters did not follow", "chat_id", chatID, "turn", t.ID, "error", err)
	}
	if t.openStop != "" {
		bc.stopAtOpen(ctx, chatID, t)
	}
	return t
}

// ownHeldAgainstWireLocked is whether own keeps a wire turn from opening. A prompt awaiting its send, or one a
// bracket did not bind (bindPending: the tag is not its id), stays pending and the wire turn takes own from it.
// Caller holds mu.
func (lc *chatLifecycle) ownHeldAgainstWireLocked(bracketed bool) bool {
	return lc.own != nil && !lc.own.awaitsSend() && (!bracketed || lc.own != lc.pending)
}

// announceTurnOpened broadcasts turn_opened for a turn the registry just recorded, re-reading the entry so the
// frame is built from the record that was written.
func (bc *bridgeCoordinator) announceTurnOpened(ctx context.Context, chatID marotte.ChatID, t *activeTurn) {
	if t == nil || t.opened == nil {
		return
	}
	bc.broadcast(ctx, marotte.ServerEvent{
		Type:    marotte.EventTurnOpened,
		ChatID:  chatID,
		Payload: marotte.TurnOpenedPayload{Entry: *t.opened, LiveRev: &t.openRev},
	})
}

// startTurn stamps the model and the credit baseline onto the named turn just before the call that drives it, and
// makes it own when own is nil. cancel is that call's, which a compaction reap and a stop's grace trip until
// endPromptCall. False for a dead ctx or a turn the registry no longer holds; the caller then runs the turn end rule
// itself.
func (bc *bridgeCoordinator) startTurn(ctx context.Context, turn command.TurnRef, cancel context.CancelCauseFunc) bool {
	if ctx.Err() != nil {
		return false
	}
	chatID := turn.Chat
	lc, ok := bc.turns.lookup(chatID)
	if !ok {
		return false
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	t := lc.liveLocked(turn.Turn)
	if t == nil || t.finalizing {
		return false
	}
	t.cancel = cancel
	model := bc.turnOpenModel(ctx, chatID)
	t.Model = model
	if model != "" {
		t.Log.SetModel(model)
	}
	if lc.own == nil {
		lc.setLiveLocked(t, lc.pending, lc.reserved)
		lc.setStateLocked(turnOpen)
	}
	if bc.steerTurnStarted != nil && t.Source.PromptClass() {
		bc.steerTurnStarted(chatID, t.ID)
	}
	return true
}

// awaitTurn blocks until the named turn has finalized and reports what it did. It runs on the caller's goroutine:
// deciding inside the finalizer deadlocks against the close it awaits.
func (bc *bridgeCoordinator) awaitTurn(ctx context.Context, chatID marotte.ChatID, turnID string) (marotte.TurnResult, error) {
	return bc.turns.await(ctx, chatID, turnID)
}

// awaitTurnBound blocks until KAS binds the named turn's prompt (true) or the turn finalizes unbound (false).
func (bc *bridgeCoordinator) awaitTurnBound(ctx context.Context, chatID marotte.ChatID, turnID string) (bool, error) {
	return bc.turns.awaitBound(ctx, chatID, turnID)
}

// releaseTurn gives up the completion handle openTurn issued; the finalized record is dropped with the last handle.
func (bc *bridgeCoordinator) releaseTurn(chatID marotte.ChatID, turnID string) {
	bc.turns.release(chatID, turnID)
}

// StopCauseAfter is the recorded stop cause (requestStop) when a stop was requested after the named turn opened.
func (bc *bridgeCoordinator) StopCauseAfter(chatID marotte.ChatID, turnID string) marotte.TurnStopCause {
	return bc.turns.stopCauseAfter(chatID, turnID)
}

// turnOpenModel reads the model a turn records at open. From the chat record: a resumed session's accessors answer
// the zero value for fields session/load omitted, often the model.
func (bc *bridgeCoordinator) turnOpenModel(ctx context.Context, chatID marotte.ChatID) string {
	ch, ok := recordOrSkip(ctx, bc.chatStore, chatID, "turn model")
	if !ok {
		return ""
	}
	return ch.Model
}
