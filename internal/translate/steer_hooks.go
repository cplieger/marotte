package translate

import (
	"context"
	"slices"
	"sync"

	"github.com/cplieger/marotte/internal/durable"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/turnlog"
)

// hookTriggerUserPromptSubmit is the trigger of the hooks KAS runs on a prompt's or a steer's words.
const hookTriggerUserPromptSubmit = "UserPromptSubmit"

// steerHook is a UserPromptSubmit card KAS ran on a steer still in flight, held to be filed with that steer: the frame
// names neither the steer nor the prompt it ran on.
type steerHook struct {
	attr    FrameAttribution
	chatID  marotte.ChatID
	key     marotte.ChatID
	steerID string
	entry   marotte.EntryToolCall
}

// steerHooks holds each steer's cards until the steer is filed, refused or cleared.
type steerHooks struct {
	held []steerHook
	mu   sync.Mutex
}

func (s *steerHooks) hold(h *steerHook) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.held = append(s.held, *h)
}

// take removes and answers, in arrival order, the cards match keeps.
func (s *steerHooks) take(match func(*steerHook) bool) []steerHook {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []steerHook
	s.held = slices.DeleteFunc(s.held, func(h steerHook) bool {
		if match(&h) {
			out = append(out, h)
			return true
		}
		return false
	})
	return out
}

// holdForSteer holds a UserPromptSubmit card that lands while a steer into its session's buffer is in flight, and
// reports whether it did. A card whose trigger no list has named yet is not held: it could be a tool's hook, which
// holding would move away from its tool call.
func (t *Translator) holdForSteer(ctx context.Context, chatID marotte.ChatID, attr FrameAttribution, subtask string, entry *marotte.EntryToolCall) bool {
	if attr.Subagent || subtask != "" || entry.HookTrigger != hookTriggerUserPromptSubmit || t.steers == nil {
		return false
	}
	key := frameSteerScope(chatID, attr).key
	steerID, ok := t.steers.SteerInFlight(key)
	if !ok {
		return false
	}
	t.steerHooks.hold(&steerHook{attr: attr, chatID: chatID, key: key, steerID: steerID, entry: *entry})
	// SteerAnswered, on the sender's goroutine, can end the flight and take its cards between the check and the hold.
	// steering_queued folds on this goroutine, so a flight gone by now was not queued: file its cards where they land.
	if now, ok := t.steers.SteerInFlight(key); !ok || now != steerID {
		t.fileSteerHooks(ctx, key, steerID)
	}
	return true
}

// fileSteerHooks files the cards held for steerID in key's buffer, ahead of the steer's own entry.
func (t *Translator) fileSteerHooks(ctx context.Context, key marotte.ChatID, steerID string) {
	t.fileHeld(ctx, func(h *steerHook) bool { return h.key == key && h.steerID == steerID })
}

// SteerUnqueued files the cards held for a steer KAS refused, blocked or never answered where they land now: no entry
// of that steer follows.
func (t *Translator) SteerUnqueued(ctx context.Context, key marotte.ChatID, steerID string) {
	t.fileSteerHooks(durable.Context(ctx), key, steerID)
}

// FlushSteerHooks files every card held for chatID's steers, its runs' steps included, before its turns close.
func (t *Translator) FlushSteerHooks(ctx context.Context, chatID marotte.ChatID) {
	t.fileHeld(durable.Context(ctx), func(h *steerHook) bool { return h.chatID == chatID })
}

func (t *Translator) fileHeld(ctx context.Context, match func(*steerHook) bool) {
	held := t.steerHooks.take(match)
	for i := range held {
		h := &held[i]
		// The card goes where its steer's entry goes (appendSteer): the open turn, else after the newest close.
		turn, ok := t.steerHookTurn(ctx, h)
		switch {
		case ok:
			sealed, err := turn.SteerHook(ctx, &h.entry)
			sc := scopeOf(h.chatID, h.attr)
			t.publishSealed(ctx, sc, sealed)
			if err != nil {
				appendFailed(sc, "hook tool_call", err)
			}
		case h.attr.Step:
			t.lateStepHook(ctx, h.attr, "", &h.entry)
		default:
			t.appendBetweenTurns(ctx, h.chatID, marotte.EntryKindToolCall, h.entry.ID, &h.entry)
		}
	}
}

func (t *Translator) steerHookTurn(ctx context.Context, h *steerHook) (*turnlog.Turn, bool) {
	if h.attr.Step {
		return t.runs.RunFoldTarget(ctx, runStepOf(&h.attr), h.chatID)
	}
	return t.turns.OwnTurn(h.chatID)
}
