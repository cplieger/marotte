package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
)

// claimHub is a test hub whose chat c1 runs a turn that takes no steer, so a claimed send queues behind it.
func claimHub(t *testing.T) (*Runtime, *testChatStore) {
	t.Helper()
	h, cs, _ := newTestHub(t)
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

// Once a sign-in resend takes its handed-back words from the message box, the user's send of the same words from
// another device is the same message and is refused; other words are a new message, which drops the waiting resend.
func TestSubmit_TheWordsAHandedBackResendTookAreRefused(t *testing.T) {
	t.Parallel()
	h, cs := claimHub(t)
	cs.seed(t, "c1", func(c *marotte.Chat) { c.Draft = "hello" })
	lc := oweOn(h, "c1", resendSignIn)
	lc.mu.Lock()
	lc.run.owed.handedBack, lc.run.owed.restored = "hello", true
	lc.mu.Unlock()
	h.coord.releaseResend("c1", resendSignIn)
	lc.mu.Lock()
	waiting := lc.run.resending("hello", time.Now())
	lc.mu.Unlock()
	if !waiting || owes(lc) {
		t.Fatal("Setup: the release did not put the resend on the list")
	}
	typed := func(id, text string) *command.Submission {
		return &command.Submission{Row: marotte.QueuedPrompt{ID: id, Text: text}, Origin: marotte.RunFromPrompt, Kind: marotte.SendQueuePrompt, NoSteer: true}
	}

	if _, err := h.coord.Submit(t.Context(), "c1", h.coord.LifeStamp(), typed("m-2", " hello ")); !errors.Is(err, command.ErrSubmitResent) {
		t.Errorf("a second device's send of the resent words = %v, want ErrSubmitResent", err)
	}
	if listed(h, "m-2") != 0 {
		t.Error("the refused send was placed on the list")
	}
	if _, err := h.coord.Submit(t.Context(), "c1", h.coord.LifeStamp(), typed("m-3", "something new")); err != nil {
		t.Fatalf("a send of other words = %v, want placed", err)
	}
	if _, err := h.coord.Submit(t.Context(), "c1", h.coord.LifeStamp(), typed("m-4", "hello")); err != nil {
		t.Errorf("the resent words once the resend was dropped = %v, want placed", err)
	}
}

// The words a handed-back resend sent stay its own once its turn is off the list, for a device that missed the clear:
// their send is refused and the GET names them, until the user saves other words or sends another message.
func TestSubmit_TheWordsAHandedBackResendSentStayRefusedAfterItsTurn(t *testing.T) {
	t.Parallel()
	typed := func(id, text string) *command.Submission {
		return &command.Submission{Row: marotte.QueuedPrompt{ID: id, Text: text}, Origin: marotte.RunFromPrompt, Kind: marotte.SendQueuePrompt, NoSteer: true}
	}
	for _, tc := range []struct {
		name string
		end  func(t *testing.T, h *Runtime)
	}{
		{name: "other words saved", end: func(_ *testing.T, h *Runtime) { h.coord.DraftSaved("c1", "something else") }},
		{name: "another message sent", end: func(t *testing.T, h *Runtime) {
			if _, err := h.coord.Submit(t.Context(), "c1", h.coord.LifeStamp(), typed("m-3", "something new")); err != nil {
				t.Fatalf("a send of other words = %v, want placed", err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, _ := claimHub(t)
			lc := h.coord.turns.testLifecycle("c1")
			lc.mu.Lock()
			lc.run.resent = &resentClaim{at: time.Now(), text: "hello"}
			lc.mu.Unlock()

			if _, err := h.coord.Submit(t.Context(), "c1", h.coord.LifeStamp(), typed("m-2", "hello")); !errors.Is(err, command.ErrSubmitResent) {
				t.Errorf("a stale device's send of the sent words = %v, want ErrSubmitResent", err)
			}
			if got := h.coord.takenDraft("c1"); got != "hello" {
				t.Errorf("takenDraft = %q, want hello", got)
			}
			h.coord.DraftSaved("c1", "")
			if got := h.coord.takenDraft("c1"); got != "hello" {
				t.Errorf("takenDraft after an emptied box = %q, want hello still claimed", got)
			}
			tc.end(t, h)
			if got := h.coord.takenDraft("c1"); got != "" {
				t.Errorf("takenDraft = %q, want the claim ended", got)
			}
			if _, err := h.coord.Submit(t.Context(), "c1", h.coord.LifeStamp(), typed("m-4", "hello")); err != nil {
				t.Errorf("the words once the claim ended = %v, want placed", err)
			}
		})
	}
}
