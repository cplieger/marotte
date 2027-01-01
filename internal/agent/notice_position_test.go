package agent

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/notice"
)

// A run's bound waits on the run cell's query slot; a notice never waits past the run read's own deadline for it.
func TestReadBound_ARunReadPastItsDeadlineReadsZero(t *testing.T) {
	blocked := func(ctx context.Context, _ string) (uint64, error) {
		<-ctx.Done()
		return 7, ctx.Err()
	}
	read := newReadBound(func(context.Context, marotte.ChatID) (uint64, error) { return 0, nil }, blocked, 20*time.Millisecond)
	got := make(chan uint64, 1)
	go func() { got <- read(context.WithoutCancel(t.Context()), marotte.TabKindRun, "wf_1") }()
	select {
	case bound := <-got:
		if bound != 0 {
			t.Errorf("bound = %d, want 0 for a read past its deadline", bound)
		}
	case <-time.After(time.Second):
		t.Fatal("the run bound read outlived its deadline")
	}
}

// A run notice whose bound read timed out is still raised, at position 0.
func TestNotify_RaisesAtPositionZeroWhenTheRunBoundTimesOut(t *testing.T) {
	t.Parallel()
	h, fp := newRunPushHub(t)
	h.coord.readBound = newReadBound(
		func(context.Context, marotte.ChatID) (uint64, error) { return 0, nil },
		func(ctx context.Context, _ string) (uint64, error) { <-ctx.Done(); return 7, ctx.Err() },
		20*time.Millisecond,
	)
	n := marotte.NotificationPayload{PushSubject: marotte.RunSubject("wf_1"), Kind: marotte.PushKindRunOutcome, Title: "t", Body: "b"}

	h.coord.Notify(t.Context(), "", &n)

	awaitRunPush(t, fp)
	if got := fp.positions(); !slices.Equal(got, []uint64{0}) {
		t.Errorf("Raise positions = %v, want [0]", got)
	}
}

// An agent's change of a Bot is told to a person who has read all of the Bot's transcript, since that does not show it.
func TestNotify_ABotAnAgentSetUpIsNotReadWithItsTranscript(t *testing.T) {
	t.Parallel()
	h, fp := newRunPushHub(t)
	h.coord.readBound = func(context.Context, marotte.TabKind, string) uint64 { return 7 }
	for _, n := range []marotte.NotificationPayload{
		notice.TurnFinished(notice.ChatTarget("c-bot", "Morning plan"), ""),
		notice.BotChanged(notice.ChatTarget("c-bot", "Morning plan"), "Plan", []string{"goal"}),
	} {
		h.coord.Notify(t.Context(), "c-bot", &n)
		awaitRunPush(t, fp)
	}
	if got := fp.positions(); !slices.Equal(got, []uint64{7, 0}) {
		t.Errorf("Raise positions = %v, want [7 0]", got)
	}
}
