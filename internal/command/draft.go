package command

// Composer drafts are server-side so they follow the user across devices. The client autosaves on a
// 600ms debounce, so the handler is minimal: no bridge call, a write that does not move the
// retention clock (chatStore.SetDraft), and one broadcast only when something changed.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/subject"
)

// draftWatcher hears every landed draft write.
type draftWatcher interface {
	// DraftSaved is chatID's draft saved as text: a sign-in resend waits on the words the client handed back.
	DraftSaved(chatID marotte.ChatID, text string)
}

// cmdSetDraft records the chat's unsent composer text. An empty Text is a
// legitimate value (how a sent or abandoned message clears). The reply
// carries the byte length rather than the text.
func cmdSetDraft(ctx context.Context, chats chatStore, bus broadcaster, drafts draftWatcher, cmd *marotte.ClientCommand) (any, error) {
	if err := requireChatID(cmd); err != nil {
		return nil, err
	}
	var p marotte.SetDraftCommand
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	if len(p.Text) > marotte.MaxDraftBytes {
		return nil, StatusError(http.StatusRequestEntityTooLarge, errDraftTooLong)
	}
	// No UTF-8 check here: encoding/json already replaced any invalid byte
	// sequence in the decoded string. The store keeps its own, which guards
	// the Go-level API.

	state, err := chats.SetDraft(ctx, cmd.ChatID, p.Text)
	if err != nil {
		return nil, StatusError(http.StatusInternalServerError, err)
	}
	broadcastComposer(ctx, bus, cmd.ChatID, state)
	drafts.DraftSaved(cmd.ChatID, p.Text)

	// Debug, not Info: fires every 600ms of typing. Never log the text.
	slog.Debug("draft set", "chat", cmd.ChatID, "bytes", len(p.Text))
	return responseWith(map[string]any{"bytes": len(p.Text)}), nil
}

// errDraftTaken is a suggestion refused because the chat's draft already holds words; reasonDraftTaken is its
// refusal class.
var errDraftTaken = errors.New("the chat's draft already holds text")

const (
	reasonDraftTaken = "draft_taken"
	// maxDraftSourceBytes bounds the server name a suggestion carries: MCP's tool-name charset limit.
	maxDraftSourceBytes = 128
)

// cmdSuggestDraft places an MCP App view's suggested message in the chat's draft, only while that draft is empty:
// a compare-and-set under the chat's lock, so a draft another device saved is never replaced.
func cmdSuggestDraft(ctx context.Context, chats chatStore, bus broadcaster, cmd *marotte.ClientCommand) (any, error) {
	if err := requireChatID(cmd); err != nil {
		return nil, err
	}
	var p marotte.SuggestDraftCommand
	if err := json.Unmarshal(cmd.Payload, &p); err != nil || p.Text == "" || p.Source == "" {
		return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	if len(p.Text) > marotte.MaxDraftBytes || len(p.Source) > maxDraftSourceBytes {
		return nil, StatusError(http.StatusRequestEntityTooLarge, errDraftTooLong)
	}
	state, placed, err := chats.SuggestDraft(ctx, cmd.ChatID, p.Text, p.Source)
	if err != nil {
		return nil, StatusError(http.StatusInternalServerError, err)
	}
	if !placed {
		return nil, StatusErrorReason(http.StatusConflict, reasonDraftTaken, errDraftTaken)
	}
	broadcastComposer(ctx, bus, cmd.ChatID, state)
	return responseWith(map[string]any{"bytes": len(p.Text)}), nil
}

// broadcastComposer publishes draft_changed for a write that landed, and
// does nothing for one that did not. A nil state means no record, or the
// same value already stored. The frame carries the `chat` stamp from
// state.Version, which the store filled under the chat's lock, because the
// composer is part of the chat projection the digest certifies.
func broadcastComposer(ctx context.Context, bus broadcaster, chatID marotte.ChatID, state *marotte.ComposerState) {
	if state == nil {
		return
	}
	frame := marotte.NewEvent(marotte.EventDraftChanged, chatID, marotte.DraftChangedPayload{
		Text:        state.Text,
		Source:      state.Source,
		Attachments: state.Attachments,
	})
	frame.Subject = marotte.NewSubjectStamp(string(subject.KindChat), string(chatID), state.Version)
	bus.Broadcast(ctx, frame)
}
