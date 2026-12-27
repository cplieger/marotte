package agent

import (
	"context"
	"fmt"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/turnlog"
)

// withLifecycle runs fn with the chat's mutex held, after waiting out a finalizing own turn, or returns ctx.Err().
// It is the one door making a turn_open append and its registry record one operation (lifecycle then store). A chat
// with no lifecycle answers errNoLife: every caller reaches it from a life its admission or its forward created.
func (r *turnRegistry) withLifecycle(ctx context.Context, chatID marotte.ChatID, fn func(lc *chatLifecycle) error) error {
	lc, ok := r.lookup(chatID)
	if !ok {
		return errNoLife
	}
	if !lc.awaitNotFinalizing(ctx) {
		return ctx.Err()
	}
	defer lc.mu.Unlock()
	return fn(lc)
}

// errNoLife is withLifecycle's answer for a chat with no lifecycle: it was closed and forgotten.
var errNoLife = fmt.Errorf("the chat has no live turn state: %w", marotte.ErrChatClosedDuringCall)

// bindPending binds a turn_start to the pending prompt turn when its session/prompt went out (awaitsSend) and the
// bracket's tag is that turn's id, answering its id. A bracket naming the KAS turn a bracketless own wire turn's
// content opened it under becomes that turn's, answering adopted. If not, it claims the own turn the bracket
// supersedes, an acked one (bound, or a wire turn, fold-opened included) or any own beside a bindable prompt, for the
// caller to close. Neither means open a turn. It waits out finalizing; "" and nil when ctx died.
func (r *turnRegistry) bindPending(ctx context.Context, chatID marotte.ChatID, frame translate.TurnStartFrame) (bound string, adopted bool, lost *activeTurn) {
	tag := frame.Tag
	err := r.withLifecycle(ctx, chatID, func(lc *chatLifecycle) error {
		p, o := lc.pending, lc.own
		unbindable := p == nil || p.acked || p.finalizing || p.awaitsSend() || tag != p.ID
		if unbindable && o.adoptsBracket(frame.KASTurnID) {
			o.bracketed, adopted = true, true
			return nil
		}
		if (unbindable && o != nil && o.acked) || (!unbindable && o != nil && o != p) {
			// withLifecycle waited out a finalizing own, so o is unclaimed and the claim holds.
			lc.claimIfLocked(o, nil)
			lost = o
			return nil
		}
		if unbindable {
			return nil
		}
		p.acked = true
		lc.run.turnBound(p.ID)
		lc.setLiveLocked(p, nil, lc.reserved)
		lc.setStateLocked(turnOpen)
		bound = p.ID
		return nil
	})
	if err != nil {
		return "", false, nil
	}
	return bound, adopted, lost
}

// adoptsBracket is whether a turn_start of KAS turn kasTurn is this fold-opened wire turn's own bracket: its content
// opened it under that KAS turn. Caller holds the lifecycle's mu.
func (t *activeTurn) adoptsBracket(kasTurn string) bool {
	return t != nil && !t.bracketed && t.Source == marotte.TurnSourceWireTurnStart && kasTurn != "" && t.kasTurn == kasTurn
}

// foldTarget is the own turn's accumulator, false when none or finalizing, so the caller opens a wire turn instead.
func (r *turnRegistry) foldTarget(chatID marotte.ChatID) (*turnlog.Turn, bool) {
	lc, ok := r.lookup(chatID)
	if !ok {
		return nil, false
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	if lc.own == nil || lc.own.finalizing || lc.own.awaitsSend() {
		return nil, false
	}
	return lc.own.Log, true
}

// openCall is call callID while chatID's own or pending turn turn holds it open, finalizing included: its close
// has not filed the call's result yet.
func (r *turnRegistry) openCall(chatID marotte.ChatID, turn, callID string) (turnlog.OpenCall, bool) {
	lc, ok := r.lookup(chatID)
	if !ok {
		return turnlog.OpenCall{}, false
	}
	lc.mu.Lock()
	var log *turnlog.Turn
	for _, t := range []*activeTurn{lc.own, lc.pending} {
		if t != nil && t.Log != nil && t.Log.ID() == turn {
			log = t.Log
		}
	}
	lc.mu.Unlock()
	if log == nil {
		return turnlog.OpenCall{}, false
	}
	return log.OpenCallFor(callID)
}

// turnOpen reports whether chatID has a turn no closer has claimed: one owed its bracket or one of its own.
func (r *turnRegistry) turnOpen(chatID marotte.ChatID) bool {
	lc, ok := r.lookup(chatID)
	if !ok {
		return false
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	return (lc.pending != nil && !lc.pending.finalizing) || (lc.own != nil && !lc.own.finalizing)
}

// turnUnlanded reports whether chatID has an own or pending turn, finalizing included: one its close has not finished.
func (r *turnRegistry) turnUnlanded(chatID marotte.ChatID) bool {
	lc, ok := r.lookup(chatID)
	if !ok {
		return false
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	return lc.own != nil || lc.pending != nil
}

func (r *turnRegistry) promptTurn(chatID marotte.ChatID) (*turnlog.Turn, bool) {
	lc, ok := r.lookup(chatID)
	if !ok {
		return nil, false
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	if lc.pending != nil && !lc.pending.finalizing {
		return lc.pending.Log, true
	}
	if lc.own != nil && lc.own.Source.Acknowledgeable() && !lc.own.finalizing {
		return lc.own.Log, true
	}
	return nil, false
}
