package command

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

func dismissReq(t *testing.T, chatID marotte.ChatID, reviewID string) *marotte.ClientCommand {
	t.Helper()
	payload, err := json.Marshal(marotte.DismissCodeReviewCommand{ReviewID: reviewID})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return &marotte.ClientCommand{Type: marotte.CmdDismissCodeReview, ChatID: chatID, Payload: payload}
}

func TestDismissCodeReview(t *testing.T) {
	const kept, dismissed = "rev-0123456789abcdef01234567", "rev-fedcba9876543210fedcba98"
	store := testsupport.NewInMemoryChatStore()
	if _, err := store.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.CodeReviews = []marotte.ChatCodeReview{{ReviewID: dismissed, Repo: "marotte"}, {ReviewID: kept}}
		return true
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	if _, err := cmdDismissCodeReview(t.Context(), store, dismissReq(t, "c1", dismissed)); statusOf(err) != http.StatusOK {
		t.Fatalf("dismiss = %d (%s), want 200", statusOf(err), errText(err))
	}
	if c, _, _ := store.Lookup(t.Context(), "c1"); len(c.CodeReviews) != 1 || c.CodeReviews[0].ReviewID != kept {
		t.Errorf("code_reviews after the dismiss = %+v, want only %s", c.CodeReviews, kept)
	}
	if _, err := cmdDismissCodeReview(t.Context(), store, dismissReq(t, "c1", dismissed)); statusOf(err) != http.StatusOK {
		t.Errorf("a second device's dismiss = %d (%s), want 200", statusOf(err), errText(err))
	}
	if _, err := cmdDismissCodeReview(t.Context(), store, dismissReq(t, "c1", "rev-1")); statusOf(err) != http.StatusBadRequest {
		t.Errorf("dismiss of a malformed id = %d, want 400", statusOf(err))
	}
	if _, err := cmdDismissCodeReview(t.Context(), store, dismissReq(t, "", kept)); statusOf(err) != http.StatusBadRequest {
		t.Errorf("dismiss with no chat = %d, want 400", statusOf(err))
	}
	if _, err := cmdDismissCodeReview(t.Context(), tombstonedChats{store}, dismissReq(t, "c1", kept)); statusOf(err) != http.StatusNotFound {
		t.Errorf("dismiss on a deleted chat = %d, want 404", statusOf(err))
	}
	if _, err := cmdDismissCodeReview(t.Context(), store, dismissReq(t, "c-none", kept)); statusOf(err) != http.StatusOK {
		t.Errorf("dismiss on a chat with no record = %d, want 200", statusOf(err))
	}
	if _, found, _ := store.Lookup(t.Context(), "c-none"); found {
		t.Error("a dismiss created a chat record")
	}
}
