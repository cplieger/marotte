package agent

import (
	"context"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
)

// TestSubmit_ALoggedMessageGoesOutOnceForAProgram: a program that repeats a send marotte's log holds is told so and
// nothing is placed, while the page's repeat is a new entry.
func TestSubmit_ALoggedMessageGoesOutOnceForAProgram(t *testing.T) {
	t.Parallel()
	h, cs := claimHub(t)
	if _, err := cs.OpenTurn(t.Context(), "c1", &chat.TurnSpec{
		Source: marotte.TurnOpenNamePrompt,
		Prompt: &marotte.EntryPrompt{ID: "P", Text: "one"},
	}, nil); err != nil {
		t.Fatalf("OpenTurn: %v", err)
	}
	program := claimed("P", "one")
	program.OnceEver = true
	if ans, err := h.coord.Submit(t.Context(), "c1", h.coord.LifeStamp(), program); err != nil || ans.As != command.SubmitKnown {
		t.Errorf("a program's repeat = %+v, %v; want known", ans, err)
	}
	if n := listed(h, "P"); n != 0 {
		t.Errorf("entries under P = %d after a program's repeat, want 0", n)
	}
	if ans, err := h.coord.Submit(t.Context(), "c1", h.coord.LifeStamp(), claimed("P", "one")); err != nil || ans.As != command.SubmitQueued {
		t.Errorf("the page's repeat = %+v, %v; want queued", ans, err)
	}
	if n := listed(h, "P"); n != 1 {
		t.Errorf("entries under P = %d after the page's repeat, want 1", n)
	}
}

type restAnswer struct{ working, asking bool }

func awaitRest(ctx context.Context, h *Runtime) <-chan restAnswer {
	got := make(chan restAnswer, 1)
	go func() {
		working, asking := h.AwaitRest(ctx, "c1")
		got <- restAnswer{working, asking}
	}()
	return got
}

func restOf(t *testing.T, got <-chan restAnswer) restAnswer {
	t.Helper()
	select {
	case a := <-got:
		return a
	case <-time.After(10 * time.Second):
		t.Fatal("AwaitRest did not return")
		return restAnswer{}
	}
}

func setRun(h *Runtime, entries ...*runEntry) {
	lc := h.coord.turns.testLifecycle("c1")
	lc.mu.Lock()
	lc.run.entries = entries
	lc.wakeLocked()
	lc.mu.Unlock()
}

func restRow(state marotte.RunEntryState) *runEntry {
	return &runEntry{
		id: "P", kind: marotte.RunKindRow, origin: marotte.RunFromQueue, state: state, row: &marotte.QueuedPrompt{ID: "P", Text: "x"},
	}
}

func TestAwaitRest_ReturnsWhenTheTurnEnds(t *testing.T) {
	t.Parallel()
	h, _ := claimHub(t)
	got := awaitRest(t.Context(), h)
	select {
	case a := <-got:
		t.Fatalf("returned %+v while a turn runs", a)
	case <-time.After(50 * time.Millisecond):
	}
	setRun(h)
	if a := restOf(t, got); a != (restAnswer{}) {
		t.Errorf("after the turn = %+v, want rest", a)
	}
}

func TestAwaitRest_AMessageThatWaitsForAPersonIsRest(t *testing.T) {
	t.Parallel()
	for _, state := range []marotte.RunEntryState{marotte.RunPaused, marotte.RunHeld} {
		h, _ := claimHub(t)
		setRun(h, restRow(state))
		if a := restOf(t, awaitRest(t.Context(), h)); a != (restAnswer{}) {
			t.Errorf("with a %s message = %+v, want rest", state, a)
		}
	}
}

func TestAwaitRest_ReturnsWhenTheAgentAsks(t *testing.T) {
	t.Parallel()
	h, _ := claimHub(t)
	got := awaitRest(t.Context(), h)
	h.bus.pendingPerms.add(42, "", marotte.NewEvent(marotte.EventUserInputNeeded, "c1", marotte.UserInputNeededPayload{}), newFakeBridge())
	if a := restOf(t, got); a != (restAnswer{working: true, asking: true}) {
		t.Errorf("with a question open = %+v, want working and asking", a)
	}
}

func TestAwaitRest_EndsWithItsCaller(t *testing.T) {
	t.Parallel()
	h, _ := claimHub(t)
	ctx, cancel := context.WithCancel(t.Context())
	got := awaitRest(ctx, h)
	cancel()
	if a := restOf(t, got); a != (restAnswer{working: true}) {
		t.Errorf("after the caller left = %+v, want working", a)
	}
}
