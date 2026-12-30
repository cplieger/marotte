package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// A chat's forward can end before its load's result is marked (a lane cut loose during the door, an engine end at
// the door's return): the mark must still settle the replay, or the chat's open waits on it for ever and every
// later prompt queues behind it.
func TestReplayProjection_AForwardEndedBeforeTheLoadMarkStillSettles(t *testing.T) {
	t.Parallel()
	const chatID marotte.ChatID = "c1"
	rp, rec := replayWithRecorder()
	rp.OpenReplayProjection(t.Context(), chatID, "old-acp", nil)
	feedOneTurn(t, rp, chatID)
	rp.SettleReplayProjection(chatID, atExit(), true)
	rp.MarkReplayLoadedAt(chatID, atLoad())
	if rec.calls != 1 {
		t.Errorf("the replay settled %d times, want 1: the forward's exit came before the load's mark, and nothing "+
			"will advance the position the mark waits for", rec.calls)
	}
}

// A load whose lane was cut loose keeps the chat's session: KAS still holds it, so the next door loads it again
// rather than starting the chat over in an empty session.
func TestSessionLoad_ADetachedLoadKeepsTheSessionForTheNextDoor(t *testing.T) {
	t.Parallel()
	var doors atomic.Int32
	h, cs, fakes := lostRecordHub(t, func(b *fakeBridge) {
		if doors.Add(1) == 1 {
			b.loadErr = fmt.Errorf("session/load: %w", marotte.ErrSessionDetached)
		}
	})
	const chatID marotte.ChatID = "c1"
	onSession(t, cs, chatID, lostSession)

	if _, err := h.coord.openReleased(t.Context(), chatID, ""); !errors.Is(err, marotte.ErrSessionDetached) {
		t.Fatalf("the first open = %v, want ErrSessionDetached", err)
	}
	if _, err := h.coord.openReleased(t.Context(), chatID, ""); err != nil {
		t.Fatalf("the second open: %v", err)
	}
	// A door that failed records no options, so only the second shows.
	opened, loads := fakes.doors()
	if len(opened) != 1 || !loads[0] {
		t.Fatalf("opened doors = %d (loads %v), want the one load", len(opened), loads)
	}
	if got := opened[0].lastSessionOpts().SessionID; got != lostSession {
		t.Errorf("the second door loaded %q, want the chat's own session %q: the detached load retired it", got, lostSession)
	}
}

// A session that ends after its replay merged but before its generation goes ready fails the open: its forward left
// the starting generation to the door, so a ready one would hand the chat a dead session.
func TestSessionLoad_ASessionEndingAsItOpensFailsTheOpen(t *testing.T) {
	t.Parallel()
	var doors atomic.Int32
	h, cs, fakes := lostRecordHub(t, func(b *fakeBridge) {
		if doors.Add(1) == 1 {
			b.onTitle = b.end
		}
	})
	const chatID marotte.ChatID = "c1"
	onSession(t, cs, chatID, lostSession)

	if _, err := h.coord.openReleased(t.Context(), chatID, ""); !errors.Is(err, marotte.ErrBridgeExited) {
		t.Fatalf("the open of a session that ended as it opened = %v, want ErrBridgeExited", err)
	}
	// A door that stays held keeps every restart of the engine waiting.
	waitFor(t, func() bool {
		h.engine.mu.Lock()
		defer h.engine.mu.Unlock()
		return h.engine.doors == 0
	})
	sb, err := h.coord.openReleased(t.Context(), chatID, "")
	if err != nil {
		t.Fatalf("the second open: %v", err)
	}
	if !sb.open() {
		t.Error("the second open holds a closed session")
	}
	if _, loads := fakes.doors(); len(loads) != 2 || !loads[1] {
		t.Errorf("doors loads = %v, want a second load of the chat's session", loads)
	}
}

// An engine end's resume of a run opens its chat; an open that fails is tried again until the chat
// loads, whose rehydrate resumes the run. Nothing else reopens a chat whose tab is not open.
func TestResumeInterrupted_ReopensAChatWhoseLoadFailed(t *testing.T) {
	t.Parallel()
	const id = "wf_1"
	var resumes, doors atomic.Int32
	answer := func(b *fakeBridge) {
		b.setCallResult(methodKiroWorkflowList,
			kasRuns(t, map[string]any{"workflowId": id, "status": "paused", "parentSessionId": lostSession}))
		b.setCallResult(methodKiroWorkflowInspect, inspectPaused(t, id, stalePauseReason))
		b.onCall = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
			if method != methodKiroWorkflowResume {
				return nil, nil, false
			}
			resumes.Add(1)
			return json.RawMessage(`{}`), nil, true
		}
	}
	lane := newFakeBridge()
	answer(lane)
	fakes := &doorFakes{configure: func(b *fakeBridge) {
		answer(b)
		if doors.Add(1) == 1 {
			// A load kiro-cli did not answer, of a session a leased run holds: the chat keeps it (failedLoad).
			b.loadErr = fmt.Errorf("session/load: %w", context.DeadlineExceeded)
		}
	}}
	cs := newTestChatStore(t)
	h := newRuntimeOn(context.Background(), t.TempDir(), fakeEngineOf(fakes.next, lane), cs,
		withResumeSweepDelay(10*time.Millisecond))
	cs.wire(h)
	awaitBoot(h)
	t.Cleanup(func() { shutdownHub(t, h) })
	const chatID marotte.ChatID = "c1"
	onSession(t, cs, chatID, lostSession)
	h.runs.grantLease(t.Context(), id, "publish", chatID)
	h.runs.recordParentSession(t.Context(), id, lostSession)

	h.resumeInterrupted(t.Context(), interruptSet{runs: []string{id}})

	for deadline := time.Now().Add(5 * time.Second); resumes.Load() == 0; {
		if time.Now().After(deadline) {
			made, loads := fakes.doors()
			t.Fatalf("the interrupted run was never resumed: %d doors (loads %v); the chat's failed open was not "+
				"tried again", len(made), loads)
		}
		time.Sleep(time.Millisecond)
	}
}
