package agent

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/turnlog"
)

// Two would be two footers for one turn.
func closesOf(t *testing.T, entries []marotte.Entry) []marotte.EntryTurnClose {
	t.Helper()
	var out []marotte.EntryTurnClose
	for i := range entries {
		if entries[i].Kind != marotte.EntryKindTurnClose {
			continue
		}
		var c marotte.EntryTurnClose
		if err := json.Unmarshal(entries[i].Payload, &c); err != nil {
			t.Fatalf("decode turn_close %q: %v", entries[i].ID, err)
		}
		out = append(out, c)
	}
	return out
}

func textsOf(t *testing.T, entries []marotte.Entry) []string {
	t.Helper()
	var out []string
	for i := range entries {
		if entries[i].Kind != marotte.EntryKindText {
			continue
		}
		var text marotte.EntryText
		if err := json.Unmarshal(entries[i].Payload, &text); err != nil {
			t.Fatalf("decode text %q: %v", entries[i].ID, err)
		}
		out = append(out, text.Text)
	}
	return out
}

func logOf(t *testing.T, cs *testChatStore, chatID marotte.ChatID) []marotte.Entry {
	t.Helper()
	entries, err := cs.All(t.Context(), chatID)
	if err != nil {
		t.Fatalf("All(%q): %v", chatID, err)
	}
	return entries
}

func closedBroadcasts(t *testing.T, h *Runtime) []marotte.EntryTurnClose {
	t.Helper()
	var entries []marotte.Entry
	for _, p := range payloadsOfType[marotte.TurnClosedPayload](t, bufferedSince(h, 0), marotte.EventTurnClosed) {
		entries = append(entries, p.Entry)
	}
	return closesOf(t, entries)
}

func deadContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	return ctx
}

func streamingPromptTurn(t *testing.T, h *Runtime, chatID marotte.ChatID, text string) (string, *turnlog.Turn) {
	t.Helper()
	id, log := h.stagePromptTurn(t, chatID)
	h.coord.WireTurnStart(t.Context(), chatID, translate.TurnStartFrame{Tag: id})
	if _, err := log.TextDelta(t.Context(), "", "say-1", text); err != nil {
		t.Fatalf("TextDelta: %v", err)
	}
	return id, log
}

// TestCloseTurnOnBridgeDeath_ClosesAnOpenTurn pins that with the bridge dead nothing else closes the turn.
func TestCloseTurnOnBridgeDeath_ClosesAnOpenTurn(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	const partial = "the model got this far before the pipe died"
	streamingPromptTurn(t, h, "c1", partial)

	h.coord.closeTurnOnBridgeDeath(t.Context(), "c1", marotte.TurnOutcomeInterrupted)

	entries := logOf(t, cs, "c1")
	if got := textsOf(t, entries); !slices.Equal(got, []string{partial}) {
		t.Errorf("sealed texts = %q, want the partial alone; a reload would lose what the client showed", got)
	}
	closes := closesOf(t, entries)
	if len(closes) != 1 {
		t.Fatalf("turn_close entries = %d, want exactly one", len(closes))
	}
	if closes[0].Outcome != marotte.TurnOutcomeInterrupted || closes[0].StopReasonRaw != string(marotte.StopReasonInterrupted) {
		t.Errorf("turn_close = outcome %q stop %q, want interrupted/interrupted", closes[0].Outcome, closes[0].StopReasonRaw)
	}
	if closes[0].FailureReason != deathInterruptCause {
		t.Errorf("failure_reason = %q, want %q", closes[0].FailureReason, deathInterruptCause)
	}
	if got := closedBroadcasts(t, h); len(got) != 1 || got[0].Outcome != marotte.TurnOutcomeInterrupted {
		t.Errorf("turn_closed broadcasts = %+v, want exactly one interrupted", got)
	}
	waitFor(t, func() bool { return !h.coord.turns.live("c1") })
}

// TestCloseTurnOnBridgeDeath_IgnoresAChatWithNoOpenTurn pins that opening a turn to close it would invent an interruption on every exit.
func TestCloseTurnOnBridgeDeath_IgnoresAChatWithNoOpenTurn(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	cs.seed(t, "c1", func(c *marotte.Chat) { c.Name = "A" })

	h.coord.closeTurnOnBridgeDeath(t.Context(), "c1", marotte.TurnOutcomeInterrupted)

	if got := logOf(t, cs, "c1"); len(got) != 0 {
		t.Errorf("entries = %+v, want none", got)
	}
	if got := closedBroadcasts(t, h); len(got) != 0 {
		t.Errorf("turn_closed broadcasts = %+v, want none", got)
	}
}

// TestCloseTurnOnBridgeDeath_ACancelledOutcomeConcludesCancelled pins that a stop the reader caused is not BROKEN.
func TestCloseTurnOnBridgeDeath_ACancelledOutcomeConcludesCancelled(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	streamingPromptTurn(t, h, "c1", "half an answer")

	h.coord.closeTurnOnBridgeDeath(t.Context(), "c1", marotte.TurnOutcomeCancelled)

	closes := closesOf(t, logOf(t, cs, "c1"))
	if len(closes) != 1 {
		t.Fatalf("turn_close entries = %d, want exactly one", len(closes))
	}
	if closes[0].Outcome != marotte.TurnOutcomeCancelled || closes[0].StopReasonRaw != string(marotte.StopReasonCancelled) {
		t.Errorf("turn_close = outcome %q stop %q, want cancelled/cancelled", closes[0].Outcome, closes[0].StopReasonRaw)
	}
}

// TestCloseTurnOnBridgeDeath_RecordsOneTextlessSteerPerKASQueuedRow pins that one empty-text steer per agent row KAS queued
// and never delivered, which the resume reconcile reads. Text is dropped on purpose; user rows are the steer record's.
func TestCloseTurnOnBridgeDeath_RecordsOneTextlessSteerPerKASQueuedRow(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	streamingPromptTurn(t, h, "c1", "the model was mid-reply when the pipe died")
	h.bus.steers.SteerWaiting("c1", &marotte.SteerQueuedPayload{
		SteerID: "s-1", Text: "use tabs", Origin: marotte.SteerOriginAgent,
	})
	h.bus.steers.SteerWaiting("c1", &marotte.SteerQueuedPayload{
		SteerID: "s-2", Text: "and rename it", Origin: marotte.SteerOriginAgent,
	})

	h.coord.closeTurnOnBridgeDeath(t.Context(), "c1", marotte.TurnOutcomeInterrupted)

	// One entry per id; the order is arbitrary.
	recorded := map[string]marotte.EntrySteer{}
	for _, e := range logOf(t, cs, "c1") {
		if e.Kind != marotte.EntryKindSteer {
			continue
		}
		var s marotte.EntrySteer
		if err := json.Unmarshal(e.Payload, &s); err != nil {
			t.Fatalf("decode the steer %q: %v", e.ID, err)
		}
		if _, held := recorded[e.ID]; held {
			t.Errorf("steer %q was recorded twice, want one entry per queued id", e.ID)
		}
		recorded[e.ID] = s
	}
	if got := slices.Sorted(maps.Keys(recorded)); !slices.Equal(got, []string{"s-1", "s-2"}) {
		t.Fatalf("steer entry ids = %q, want one per queued id: s-1, s-2", got)
	}
	for _, id := range slices.Sorted(maps.Keys(recorded)) {
		s := recorded[id]
		if s.Text != "" {
			t.Errorf("steer %q text = %q, want empty: the empty text is the whole record of what KAS kept and this process lost", id, s.Text)
		}
		if s.Origin != marotte.SteerOriginAgent || s.State != marotte.SteerStateDropped {
			t.Errorf("steer %q = origin %q state %q, want agent/dropped", id, s.Origin, s.State)
		}
	}
}

// TestFinalizeTurn_ALostClaimAmendsNothing pins that two closers produce one turn_close, and the loser's account never reaches it.
func TestFinalizeTurn_ALostClaimAmendsNothing(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	id, _ := streamingPromptTurn(t, h, "c1", "half an answer")

	h.coord.abandonInFlightTurn(t.Context(), "c1", id, marotte.StopReasonInterrupted, "the first closer's account", "", 0)
	h.coord.abandonInFlightTurn(t.Context(), "c1", id, marotte.StopReasonCancelled, "the loser's account", "", 0)

	closes := closesOf(t, logOf(t, cs, "c1"))
	if len(closes) != 1 {
		t.Fatalf("turn_close entries = %d, want exactly one", len(closes))
	}
	if closes[0].Outcome != marotte.TurnOutcomeInterrupted || closes[0].FailureReason != "the first closer's account" {
		t.Errorf("turn_close = outcome %q reason %q, want the winner's interrupted/first account", closes[0].Outcome, closes[0].FailureReason)
	}
	if got := closedBroadcasts(t, h); len(got) != 1 {
		t.Errorf("turn_closed broadcasts = %d, want exactly one", len(got))
	}
}

// TestWireTurnEnd_StampsTheOutcomeAndTheRawStop pins that the graded outcome, the raw stop, and the outcome's own sentence.
func TestWireTurnEnd_StampsTheOutcomeAndTheRawStop(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	streamingPromptTurn(t, h, "c1", "half an answer")

	h.coord.WireTurnEnd(t.Context(), "c1", marotte.StopReasonError)

	closes := closesOf(t, logOf(t, cs, "c1"))
	if len(closes) != 1 {
		t.Fatalf("turn_close entries = %d, want exactly one", len(closes))
	}
	if closes[0].Outcome != marotte.TurnOutcomeFailed || closes[0].StopReasonRaw != string(marotte.StopReasonError) {
		t.Errorf("turn_close = outcome %q stop %q, want failed/error", closes[0].Outcome, closes[0].StopReasonRaw)
	}
	if want := marotte.DefaultFailureReason(marotte.TurnOutcomeFailed); closes[0].FailureReason != want {
		t.Errorf("failure_reason = %q, want the outcome default %q", closes[0].FailureReason, want)
	}
}

// TestPromptFailure_TheFailureReasonIsSanitizedAndBounded pins that upstream text, capped and stripped of control sequences.
func TestPromptFailure_TheFailureReasonIsSanitizedAndBounded(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	id, _ := streamingPromptTurn(t, h, "c1", "half an answer")
	// A literal: a bound derived from maxReasonBytes cannot see the constant move.
	details := strings.Repeat("x", 3000) + "\n\x1b[31mred"

	h.coord.abandonInFlightTurn(t.Context(), "c1", id, marotte.StopReasonInterrupted, details, "", 0)

	closes := closesOf(t, logOf(t, cs, "c1"))
	if len(closes) != 1 {
		t.Fatalf("turn_close entries = %d, want exactly one", len(closes))
	}
	reason := closes[0].FailureReason
	if len(reason) > 2048+len("...") {
		t.Errorf("failure_reason is %d bytes, want at most 2048 plus the marker", len(reason))
	}
	if strings.ContainsAny(reason, "\n\x1b") {
		t.Errorf("failure_reason carries a newline or an escape: %q", reason)
	}
	if !strings.HasSuffix(reason, "...") {
		t.Errorf("failure_reason = %q, want the cap marker on a capped reason", reason)
	}
}

// TestWireTurnEnd_TruncationCompletesRatherThanFails pins that a turn cut at its token bound finished its allowed work.
func TestWireTurnEnd_TruncationCompletesRatherThanFails(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	streamingPromptTurn(t, h, "c1", "half an answer")

	h.coord.WireTurnEnd(t.Context(), "c1", marotte.StopReasonMaxTokens)

	closes := closesOf(t, logOf(t, cs, "c1"))
	if len(closes) != 1 {
		t.Fatalf("turn_close entries = %d, want exactly one", len(closes))
	}
	if closes[0].Outcome != marotte.TurnOutcomeCompleted || !closes[0].Truncated {
		t.Errorf("turn_close = outcome %q truncated %v, want completed + truncated", closes[0].Outcome, closes[0].Truncated)
	}
	if closes[0].StopReasonRaw != string(marotte.StopReasonMaxTokens) {
		t.Errorf("stop_reason_raw = %q, want %q", closes[0].StopReasonRaw, marotte.StopReasonMaxTokens)
	}
}

// TestWireTurnEnd_AToolUseStopNamesTheModelCallLimit pins that a chat turn kiro-cli cut at its model-call limit
// keeps the stop's own kind and remedy rather than the generic failure sentence.
// kiro-cli 3.1.0 ends a turn its iteration limit stopped with max_turn_requests (resolveTurnStopReason); a limit path
// that does not mark the execution still ends on the model's tool_use.
func TestWireTurnEnd_AToolUseStopNamesTheModelCallLimit(t *testing.T) {
	t.Parallel()
	for _, stop := range []marotte.StopReason{marotte.StopReasonToolUse, marotte.StopReasonMaxTurnRequests} {
		t.Run(string(stop), func(t *testing.T) {
			h, cs, _ := newTestHub(t)
			streamingPromptTurn(t, h, "c1", "half an answer")

			h.coord.WireTurnEnd(t.Context(), "c1", stop)

			closes := closesOf(t, logOf(t, cs, "c1"))
			if len(closes) != 1 {
				t.Fatalf("turn_close entries = %d, want exactly one", len(closes))
			}
			got := closes[0]
			if got.Outcome != marotte.TurnOutcomeFailed || got.FailureKind != marotte.FailureKindModelCallLimit ||
				got.FailureReason != marotte.ModelCallLimitTurnReason || got.StopReasonRaw != string(stop) || got.Truncated {
				t.Errorf("WireTurnEnd(%s) wrote turn_close {%s %q %q %s truncated=%v}, want {failed %q %q %s truncated=false}",
					stop, got.Outcome, got.FailureKind, got.FailureReason, got.StopReasonRaw, got.Truncated,
					marotte.FailureKindModelCallLimit, marotte.ModelCallLimitTurnReason, stop)
			}
		})
	}
}

// TestFinalizeTurn_ATurnWithNoContentReportsEmittedNothing feeds the empty-turn check; a turn with content is never recreated.
func TestFinalizeTurn_ATurnWithNoContentReportsEmittedNothing(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	id, _ := h.stagePromptTurn(t, "c1")

	h.coord.settleTurnOnResponse(t.Context(), "c1", id, 0,
		&marotte.RPCResponse{Result: mustJSON(t, map[string]any{"stopReason": "end_turn"})})

	result, err := h.coord.awaitTurn(t.Context(), "c1", id)
	if err != nil {
		t.Fatalf("AwaitTurn: %v", err)
	}
	if !result.EmittedNothing {
		t.Error("a turn with no content reported EmittedNothing false, so the empty-turn recovery never runs")
	}
	if result.Stop != marotte.StopReasonEndTurn {
		t.Errorf("Stop = %q, want end_turn", result.Stop)
	}
}

// TestFinalizeTurn_MeasuresEmittedAfterReleasingTheCarry pins that a reply ending in `[` sits in the steering filter's carry, so
// measuring before the release would re-prompt an answered question.
func TestFinalizeTurn_MeasuresEmittedAfterReleasingTheCarry(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	id, log := h.stagePromptTurn(t, "c1")
	const reply = "see the note in ["
	log.SetCarry("", "say-1", reply)

	h.coord.settleTurnOnResponse(t.Context(), "c1", id, 0,
		&marotte.RPCResponse{Result: mustJSON(t, map[string]any{"stopReason": "end_turn"})})

	result, err := h.coord.awaitTurn(t.Context(), "c1", id)
	if err != nil {
		t.Fatalf("AwaitTurn: %v", err)
	}
	if result.EmittedNothing {
		t.Error("a turn whose only text was an unreleased carry reported EmittedNothing; the session would be recreated and the prompt re-sent")
	}
	if got := textsOf(t, logOf(t, cs, "c1")); !slices.Equal(got, []string{reply}) {
		t.Errorf("sealed texts = %q, want the released carry %q", got, reply)
	}
}

// TestAwaitTurn_HandleOutlivesTheFinalizeAndDropsOnRelease pins retention by handle.
func TestAwaitTurn_HandleOutlivesTheFinalizeAndDropsOnRelease(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	id, _ := h.stagePromptTurn(t, "c1")

	endTurn(t, h, "c1", id)

	result, err := h.coord.awaitTurn(t.Context(), "c1", id)
	if err != nil {
		t.Fatalf("AwaitTurn on a held handle: %v", err)
	}
	if result.Stop != marotte.StopReasonEndTurn {
		t.Errorf("Stop = %q, want %q", result.Stop, marotte.StopReasonEndTurn)
	}
	if result.Turn != id {
		t.Errorf("result Turn = %q, want %q", result.Turn, id)
	}

	h.coord.releaseTurn("c1", id)
	if _, err := h.coord.awaitTurn(t.Context(), "c1", id); !errors.Is(err, marotte.ErrNoSuchTurn) {
		t.Errorf("after the last handle was released, AwaitTurn error = %v, want ErrNoSuchTurn", err)
	}
}

// TestAwaitTurn_UnknownTurnReportsNoSuchTurn pins that only an id the chat never held answers ErrNoSuchTurn.
func TestAwaitTurn_UnknownTurnReportsNoSuchTurn(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	if _, err := h.coord.awaitTurn(t.Context(), "c1", "t-never-opened"); !errors.Is(err, marotte.ErrNoSuchTurn) {
		t.Errorf("AwaitTurn on an unknown turn = %v, want ErrNoSuchTurn", err)
	}
}

// TestAwaitTurn_DeadContextReturnsRatherThanParking, leaving the lifecycle usable.
func TestAwaitTurn_DeadContextReturnsRatherThanParking(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	id, _ := h.stagePromptTurn(t, "c1")
	defer h.coord.releaseTurn("c1", id)

	if _, err := h.coord.awaitTurn(deadContext(t), "c1", id); !errors.Is(err, context.Canceled) {
		t.Errorf("AwaitTurn with a dead context = %v, want context.Canceled", err)
	}

	endTurn(t, h, "c1", id)
	if got := closesOf(t, logOf(t, cs, "c1")); len(got) != 1 || got[0].StopReasonRaw != string(marotte.StopReasonEndTurn) {
		t.Errorf("turn_close entries = %+v, want exactly one end_turn", got)
	}
}

// An id-scoped closer handed an empty id closes nothing: openTurn's refusal is empty too, and taking whatever is open
// let a failed prompt close an agent turn. Own spells that intent.
func TestAbandonInFlightTurn_WithNoTurnIDClosesNothing(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	cs.seed(t, "c1", func(c *marotte.Chat) { c.Name = "A" })
	// An engine-started streaming turn holds no reservation.
	engine := h.stageWireTurn(t, "c1")
	if engine == nil {
		t.Fatal("no engine turn was opened")
	}
	if _, err := engine.TextDelta(t.Context(), "", "say-1", "the agent's own reply"); err != nil {
		t.Fatalf("TextDelta: %v", err)
	}

	h.coord.abandonInFlightTurn(t.Context(), "c1", "", marotte.StopReasonInterrupted, "The turn was cancelled before the agent answered.", "", 0)

	if own, ok := h.coord.OwnTurn("c1"); !ok || own != engine {
		t.Errorf("own turn = (%p, %v), want the engine's turn %p still open: a prompt failure "+
			"that never opened a turn closed one it does not own", own, ok, engine)
	}
	if got := closesOf(t, logOf(t, cs, "c1")); len(got) != 0 {
		t.Errorf("turn_close entries = %+v, want none: the agent's turn was closed under the prompt's reason", got)
	}
	if got := closedBroadcasts(t, h); len(got) != 0 {
		t.Errorf("turn_closed broadcasts = %+v, want none", got)
	}
}

// TestAbandonInFlightTurn_AnUnsetStopNormalizesToInterrupted pins that never `unknown` for a prompt failure.
func TestAbandonInFlightTurn_AnUnsetStopNormalizesToInterrupted(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	id, _ := h.stagePromptTurn(t, "c1")

	h.coord.abandonInFlightTurn(t.Context(), "c1", id, "", "a reason", "", 0)

	closes := closesOf(t, logOf(t, cs, "c1"))
	if len(closes) != 1 {
		t.Fatalf("turn_close entries = %d, want exactly one", len(closes))
	}
	if closes[0].Outcome != marotte.TurnOutcomeInterrupted || closes[0].StopReasonRaw != string(marotte.StopReasonInterrupted) {
		t.Errorf("turn_close = outcome %q stop %q, want interrupted/interrupted", closes[0].Outcome, closes[0].StopReasonRaw)
	}
	if closes[0].FailureReason != "a reason" {
		t.Errorf("failure_reason = %q, want the caller's", closes[0].FailureReason)
	}
}

// The closer seals under the accumulator's mutex, so an in-flight fold cannot tear the text (-race).
func TestCloseTurn_ConcurrentFoldDoesNotRaceTheSeal(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	id, log := streamingPromptTurn(t, h, "c1", "the first delta")

	stop := make(chan struct{})
	folding := make(chan struct{})
	running := make(chan struct{})
	go func() {
		defer close(folding)
		first := true
		for {
			select {
			case <-stop:
				return
			default:
			}
			_, _ = log.TextDelta(t.Context(), "", "say-1", "x")
			log.ChangedFile("a.go", 1, 0, false)
			if first {
				close(running)
				first = false
			}
		}
	}()
	// The folder must loop before the closer starts, or nothing overlaps.
	<-running

	h.coord.settleTurnOnResponse(t.Context(), "c1", id, 0,
		&marotte.RPCResponse{Result: mustJSON(t, map[string]any{"stopReason": "end_turn"})})

	close(stop)
	<-folding

	entries := logOf(t, cs, "c1")
	texts := textsOf(t, entries)
	if len(texts) == 0 || !strings.HasPrefix(texts[0], "the first delta") {
		t.Errorf("the closer sealed no text for a turn that streamed; texts = %q", texts)
	}
	if got := closesOf(t, entries); len(got) != 1 {
		t.Errorf("turn_close entries = %d, want exactly one", len(got))
	}
}

// TestFinalizeTurn_PersistsOnACancelledContext pins that a restart once lost a 46-minute stream when the store refused the
// close on the shutdown-cancelled context.
func TestFinalizeTurn_PersistsOnACancelledContext(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	const partial = "the model got this far before the container restarted"
	id, _ := streamingPromptTurn(t, h, "c1", partial)

	h.coord.finalizeTurn(deadContext(t), "c1", &turnClose{
		Closer: closerBridgeDeath, Stop: marotte.StopReasonInterrupted, Reason: deathInterruptCause, Turn: id,
	})

	entries := logOf(t, cs, "c1")
	if got := textsOf(t, entries); !slices.Equal(got, []string{partial}) {
		t.Errorf("sealed texts = %q, want the partial; the close was refused on a dead context", got)
	}
	closes := closesOf(t, entries)
	if len(closes) != 1 {
		t.Fatalf("turn_close entries = %d, want exactly one: without it the client reads this turn as completed", len(closes))
	}
	if closes[0].Outcome != marotte.TurnOutcomeInterrupted || closes[0].FailureReason != deathInterruptCause {
		t.Errorf("turn_close = outcome %q reason %q, want interrupted with the death cause", closes[0].Outcome, closes[0].FailureReason)
	}
}

// TestFinalizeTurn_DoesNotDetachThePositionWait pins that the detach sits below awaitPosition, whose only timed exit is
// ctx.Done(); above it a wedged kiro-cli hangs shutdown, hence the elapsed-time assertion.
func TestFinalizeTurn_DoesNotDetachThePositionWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, cs, _ := newTestHub(t)
		t.Cleanup(func() { shutdownHub(t, h) })
		id, log := streamingPromptTurn(t, h, "c1", "half an answer")

		// Unreachable: nothing advances it.
		const unreachable = 99
		settled := make(chan struct{})
		start := time.Now()
		go func() {
			defer close(settled)
			h.coord.finalizeTurn(deadContext(t), "c1", &turnClose{
				Closer: closerPromptResponse,
				Turn:   id,
				Seq:    unreachable,
				Resp:   &marotte.RPCResponse{Result: json.RawMessage(`{"stopReason":"end_turn"}`)},
			})
		}()
		select {
		case <-settled:
		case <-time.After(5 * time.Second):
			t.Fatal("finalizeTurn parked on a position the folder cannot reach; the detach is above awaitPosition")
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Errorf("finalizeTurn took %v to abandon an unreachable position, want a prompt return", elapsed)
		}

		// It claimed nothing; the bridge-death closer owns the open turn.
		if own, ok := h.coord.OwnTurn("c1"); !ok || own != log {
			t.Errorf("own turn = (%p, %t), want turn %q still open", own, ok, id)
		}
		if got := closesOf(t, logOf(t, cs, "c1")); len(got) != 0 {
			t.Errorf("an abandoned settle closed the turn: %+v", got)
		}
	})
}

// TestFinish_PublishesTurnIdleAfterTheRegistryLeftTheTurn pins that the idle frame follows the close and is published
// only once the page GET's live reads false, so a client GET started after the frame cannot read the turn live.
func TestFinish_PublishesTurnIdleAfterTheRegistryLeftTheTurn(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	streamingPromptTurn(t, h, "c1", "partial")

	h.coord.closeTurnOnBridgeDeath(t.Context(), "c1", marotte.TurnOutcomeInterrupted)

	types := extractTypes(t, bufferedSince(h, 0))
	closed, idle := slices.Index(types, string(marotte.EventTurnClosed)), slices.Index(types, string(marotte.EventTurnIdle))
	if closed < 0 || idle < closed {
		t.Fatalf("events = %v, want turn_idle after turn_closed", types)
	}
	if h.coord.turns.live("c1") {
		t.Error("turn_idle was published while the registry still held the turn")
	}
}
