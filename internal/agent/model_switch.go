package agent

// A model switch never touches a turn: it writes pending_model and applies it when the chat is idle.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/durable"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
)

// resolveSwitchModel is the model a request names: the chat's own for none. `auto` is a catalog
// model like any other.
func resolveSwitchModel(chat *marotte.Chat, p marotte.SwitchModelCommand) string {
	if p.Model == "" {
		return chat.Model
	}
	return p.Model
}

var responseOK2 = map[string]bool{"ok": true}

// errModelNotServed is the 409 body for a pick the account cannot run.
var errModelNotServed = errors.New("that model is not available on this account")

// cmdSwitchModel validates the request's shape, then switches through SwitchModel.
func (rt *Runtime) cmdSwitchModel(ctx context.Context, cmd *marotte.ClientCommand) (any, error) {
	if cmd.ChatID == "" {
		return nil, command.StatusError(http.StatusBadRequest, command.ErrMissingChatID)
	}
	var p marotte.SwitchModelCommand
	if len(cmd.Payload) > 0 {
		if err := json.Unmarshal(cmd.Payload, &p); err != nil {
			return nil, command.StatusError(http.StatusBadRequest, command.ErrInvalidPayload)
		}
	}
	if !ids.ValidIdent(p.Model) || (p.Effort != "" && p.Effort != marotte.SwitchEffortOff && !p.Effort.Valid()) {
		return nil, command.StatusError(http.StatusBadRequest, command.ErrInvalidPayload)
	}
	if err := rt.SwitchModel(ctx, cmd.ChatID, p); err != nil {
		return nil, err
	}
	return responseOK2, nil
}

// SwitchModel admits a validated pick (admitSwitchModel), then applies what it parked when the chat is idle.
func (rt *Runtime) SwitchModel(ctx context.Context, chatID marotte.ChatID, p marotte.SwitchModelCommand) error {
	if err := rt.admitSwitchModel(ctx, chatID, p); err != nil {
		return err
	}
	rt.applyPendingModel(durable.Context(ctx), chatID)
	return nil
}

// admitSwitchModel resolves the request once and applies that admission whole: the stop in place,
// then the park. It holds the chat's switch lock, which every writer of the parked pair takes, so
// no landing falls between its read, its stop and its park.
func (rt *Runtime) admitSwitchModel(ctx context.Context, chatID marotte.ChatID, p marotte.SwitchModelCommand) error {
	// A pick before any session or picker read would resolve its tier, and save its default, against no metadata:
	// the bounded template read fills the lookups first, before the lock so a slow engine holds no other writer.
	if rt.coord.catalog.cold() {
		_, _ = rt.ServedModelIDs(ctx)
	}
	unlock, err := rt.coord.switchLocks.Lock(ctx, chatID)
	if err != nil {
		return err
	}
	defer unlock()
	chat, found, err := rt.chatStore.Lookup(ctx, chatID)
	switch {
	case err != nil:
		return command.StatusErrorReason(http.StatusServiceUnavailable, command.ReasonChatUnreadable,
			fmt.Errorf("%w: %w", errChatUnreadable, err))
	case !found:
		return command.StatusError(http.StatusNotFound, command.ErrChatNotFound)
	}
	in := rt.coord.effortInputFor(chat, resolveSwitchModel(chat, p), p.Effort)
	in.admit = true
	d := resolveEffort(&in)
	if d.err != nil {
		return command.StatusError(http.StatusBadRequest, d.err)
	}
	if d.park.model != "" {
		if err := rt.refuseUnservedModel(ctx, chatID, chat, d.park.model); err != nil {
			return err
		}
	}
	if err := rt.applyStopInPlace(ctx, chatID, d.inPlace); err != nil {
		return err
	}
	if d.noop {
		return nil
	}
	if d.inPlace != "" {
		// The stop has landed, so a client walking away cannot leave it without its park.
		ctx = durable.Context(ctx)
	}
	return rt.parkSwitch(ctx, chatID, d.park)
}

// parkSwitch writes an admitted park onto the record; an empty pair clears the one parked.
func (rt *Runtime) parkSwitch(ctx context.Context, chatID marotte.ChatID, park pendingPair) error {
	if _, err := rt.chatStore.Mutate(ctx, chatID, marotte.BotWriter(func(c *marotte.Chat, ex bool) bool {
		if !ex {
			return false
		}
		c.PendingModel, c.PendingEffort = park.model, park.effort
		return true
	})); err != nil {
		slog.Error("switch_model: write pending_model", "chat_id", chatID, "error", err)
		return command.StatusError(http.StatusInternalServerError, err)
	}
	return nil
}

// applyStopInPlace runs a switch's stop through set_effort's or set_thinking's own handler, so the
// one request does what that command does in place (its row, seed, thinking and rollback).
func (rt *Runtime) applyStopInPlace(ctx context.Context, chatID marotte.ChatID, stop string) error {
	cmd := marotte.ClientCommand{ChatID: chatID}
	switch stop {
	case "":
		return nil
	case pickOff:
		cmd.Type, cmd.Payload = marotte.CmdSetThinking, json.RawMessage(`{"enabled":false}`)
	default:
		payload, err := json.Marshal(marotte.SetEffortCommand{Level: marotte.EffortLevel(stop)})
		if err != nil {
			return command.StatusError(http.StatusInternalServerError, err)
		}
		cmd.Type, cmd.Payload = marotte.CmdSetEffort, payload
	}
	return rt.dispatcher.Run(ctx, &cmd)
}

// applyPendingModel applies pending_model, with pending_effort, on an idle chat: through
// set_config_option on a live bridge (one model_switched entry between turns), or straight onto
// the record with no bridge. A busy chat, or one KAS reports running, keeps both for the closer.
// Idleness is read under the lifecycle mutex; the bridge call holds only the chat's switch lock, so
// a second applier reads the pick the first already cleared. Only a swap kiro-cli refused clears the pick.
func (rt *Runtime) applyPendingModel(ctx context.Context, chatID marotte.ChatID) {
	unlock, err := rt.coord.switchLocks.Lock(ctx, chatID)
	if err != nil {
		return
	}
	defer unlock()
	if rt.coord.turns.live(chatID) || !rt.coord.turns.kasAllowsSessionCall(chatID) {
		return
	}
	chat, ok := recordOrSkip(ctx, rt.chatStore, chatID, "pending model pick")
	if !ok || chat.PendingModel == "" {
		return
	}
	if !rt.coord.bridgeLive(chatID) {
		rt.coord.persistModelPick(ctx, chatID, chat)
		return
	}
	// Resolved once: the swap asserts mv.sent, and the record keeps mv.pref.
	in := rt.coord.effortInputFor(chat, chat.PendingModel, "")
	mv := resolveEffort(&in)
	if err := rt.coord.applyModelSwitch(ctx, chatID, &mv); err != nil {
		if pickOutlivesSession(err) {
			slog.Debug("switch_model: the session ended under the swap; the pick waits for the next open",
				"chat_id", chatID, "error", err)
			return
		}
		rt.clearPendingModel(ctx, chatID)
		rt.bus.Broadcast(ctx, marotte.NewEvent(marotte.EventError, chatID, marotte.ErrorPayload{
			Code:    marotte.ErrCodeSwitchFailed,
			Message: rpcerr.Text(errSwitchRefused),
		}))
		return
	}
	rt.coord.persistModelSwitch(ctx, chatID, &mv, int(chat.Usage.ContextSize))
}

var errSwitchRefused = errors.New("the session refused the model switch. Try again later")

// pickOutlivesSession reports a swap that no session refused: the chat's close refused or cut it, or the session
// ended under it. The pick stays parked and the next open's fold applies it.
func pickOutlivesSession(err error) bool {
	return errors.Is(err, marotte.ErrChatClosedDuringCall) || errors.Is(err, marotte.ErrSessionClosing) ||
		errors.Is(err, marotte.ErrSessionClosed)
}

// clearPendingModel drops a pick the session refused, with its effort, so the badge stops pulsing.
func (rt *Runtime) clearPendingModel(ctx context.Context, chatID marotte.ChatID) {
	if _, err := rt.chatStore.Mutate(ctx, chatID, func(c *marotte.Chat, ex bool) bool {
		if !ex || c.PendingModel == "" {
			return false
		}
		c.PendingModel, c.PendingEffort = "", ""
		return true
	}); err != nil {
		slog.Error("switch_model: clear pending_model", "chat_id", chatID, "error", err)
	}
}

// refuseUnservedModel refuses a fresh pick the account cannot run (a session door withholds an inherited
// one silently); KAS would reject it mid-prompt every turn. The chat record is the evidence:
// config_option_update refreshes it. An empty set is unknowable and allows.
func (rt *Runtime) refuseUnservedModel(
	ctx context.Context, chatID marotte.ChatID, chat *marotte.Chat, model string,
) error {
	if marotte.ModelServed(model, chat.ServedModelIDs) {
		return nil
	}
	slog.Warn("refusing a model switch this account does not serve", "chat_id", chatID)
	rt.bus.Broadcast(ctx, marotte.NewEvent(marotte.EventError, chatID, marotte.ErrorPayload{
		Code:    marotte.ErrCodeModelNotServed,
		Message: "The chosen model is not available on this account. Pick another model.",
	}))
	return command.StatusError(http.StatusConflict, errModelNotServed)
}
