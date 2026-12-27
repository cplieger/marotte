package command

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
)

var errNotAReviewID = errors.New("not a Kiro reviewer review id")

// cmdDismissCodeReview takes one review off the chat's review tracker (Chat.DismissCodeReview). A review the list
// does not hold, or a chat with no record, is success, so two devices can dismiss one row; a deleted chat is a 404.
func cmdDismissCodeReview(ctx context.Context, chats chatStore, cmd *marotte.ClientCommand) (any, error) {
	if err := requireChatID(cmd); err != nil {
		return nil, err
	}
	var p marotte.DismissCodeReviewCommand
	if json.Unmarshal(cmd.Payload, &p) != nil {
		return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	if !marotte.ValidReviewID(p.ReviewID) {
		return nil, StatusError(http.StatusBadRequest, errNotAReviewID)
	}
	if _, err := chats.Mutate(ctx, cmd.ChatID, func(c *marotte.Chat, exists bool) bool {
		return exists && c.DismissCodeReview(p.ReviewID)
	}); err != nil {
		if errors.Is(err, chat.ErrTombstoned) {
			return nil, StatusError(http.StatusNotFound, ErrChatNotFound)
		}
		return nil, StatusError(http.StatusInternalServerError, err)
	}
	return responseWith(nil), nil
}
