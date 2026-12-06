package agent

import (
	"context"
	"errors"
	"testing"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
)

// claimHub is a test hub whose chat c1 runs a turn that takes no steer, so a claimed send queues behind it.
func claimHub(t *testing.T) (*Runtime, *testChatStore) {
	t.Helper()
	h, cs, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	seedChat(t, cs, "c1")
	h.coord.launchEntry = func(context.Context, marotte.ChatID, *command.EntryLaunch) (string, error) {
		return "", errors.New("not launched in this test")
	}
	lc := h.coord.turns.testLifecycle("c1")
	lc.mu.Lock()
	lc.run.entries = []*runEntry{{
		id: "t-1", kind: marotte.RunKindTurn, origin: marotte.RunFromWire, state: marotte.RunRunning,
		turnID: "t-1", released: true,
	}}
	lc.mu.Unlock()
	return h, cs
}

func claimed(id, text string) *command.Submission {
	return &command.Submission{
		Row: marotte.QueuedPrompt{ID: id, Text: text}, Origin: marotte.RunFromQueue, Kind: marotte.SendQueuePrompt,
		NoSteer: true, Claim: true,
	}
}

func listed(h *Runtime, id string) int {
	lc := h.coord.turns.testLifecycle("c1")
	lc.mu.Lock()
	defer lc.mu.Unlock()
	n := 0
	for _, e := range lc.run.entries {
		if e.id == id {
			n++
		}
	}
	return n
}

// TestSubmit_AClaimedIDNamesOneSubmission: a queued (P, one) holds P, so (P, two) is refused and (P, one) again is
// answered as queued with no second entry.
func TestSubmit_AClaimedIDNamesOneSubmission(t *testing.T) {
	t.Parallel()
	h, _ := claimHub(t)
	if ans, err := h.coord.Submit(t.Context(), "c1", h.coord.LifeStamp(), claimed("P", "one")); err != nil || ans.As != command.SubmitQueued {
		t.Fatalf("first = %+v, %v; want queued", ans, err)
	}
	if _, err := h.coord.Submit(t.Context(), "c1", h.coord.LifeStamp(), claimed("P", "two")); !errors.Is(err, command.ErrSubmitIDInUse) {
		t.Errorf("other words under P = %v, want ErrSubmitIDInUse", err)
	}
	if ans, err := h.coord.Submit(t.Context(), "c1", h.coord.LifeStamp(), claimed("P", "one")); err != nil || ans.As != command.SubmitQueued {
		t.Errorf("retry = %+v, %v; want queued", ans, err)
	}
	if n := listed(h, "P"); n != 1 {
		t.Errorf("entries under P = %d, want 1", n)
	}
}

// TestSubmit_ALoggedIDNamesOneSubmission: once the run list retired P, the log still holds the prompt it opened, so
// other words under P are refused.
func TestSubmit_ALoggedIDNamesOneSubmission(t *testing.T) {
	t.Parallel()
	h, cs := claimHub(t)
	if _, err := cs.OpenTurn(t.Context(), "c1", &chat.TurnSpec{
		Source: marotte.TurnOpenNamePrompt,
		Prompt: &marotte.EntryPrompt{ID: "P", Text: "one"},
	}, nil); err != nil {
		t.Fatalf("OpenTurn: %v", err)
	}
	if _, err := h.coord.Submit(t.Context(), "c1", h.coord.LifeStamp(), claimed("P", "two")); !errors.Is(err, command.ErrSubmitIDInUse) {
		t.Errorf("other words under the logged P = %v, want ErrSubmitIDInUse", err)
	}
}

// TestSubmit_AnEntryOfTheListsOwnIsNoSubmission: the running wire turn t-1 has no row, so a message sent under its id
// is no retry of anything: it is refused, never answered as started without being placed.
func TestSubmit_AnEntryOfTheListsOwnIsNoSubmission(t *testing.T) {
	t.Parallel()
	h, _ := claimHub(t)
	if ans, err := h.coord.Submit(t.Context(), "c1", h.coord.LifeStamp(), claimed("t-1", "new words")); !errors.Is(err, command.ErrSubmitIDInUse) {
		t.Errorf("a message under the wire turn's id = %+v, %v; want ErrSubmitIDInUse", ans, err)
	}
}
