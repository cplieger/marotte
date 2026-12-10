package agent

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
)

// A chat leaves its session only on evidence about the session itself. These pin the failures that carry none: the
// chat keeps its session, so the runs it launched stay drivable from it, and the next open loads it again.

const keptSession = "sess_A"

// loadsSayNothing are door failures that are about the engine, the transport or the runtime, never the session.
var loadsSayNothing = map[string]error{
	"the runtime's stop cancelled the load": fmt.Errorf("session/load: %w", context.Canceled),
	"kiro-cli is not available yet": &marotte.TransportError{
		Err: errors.New("kiro-cli is not available yet"), Retryable: true,
	},
	"the engine ended before the request was written": marotte.ErrNotWritten,
	"the engine still holds the session open":         marotte.ErrSessionResident,
}

func TestSessionLoad_AFailureThatSaysNothingAboutTheSessionKeepsIt(t *testing.T) {
	t.Parallel()
	leases := map[string][]runlease.Lease{
		"no run":                      nil,
		"a live run launched from it": {{WorkflowID: "wf_1", ChatID: "c1", ParentSessionID: keptSession}},
	}
	for leaseName, chatLeases := range leases {
		for name, loadErr := range loadsSayNothing {
			t.Run(leaseName+", "+name, func(t *testing.T) {
				h, cs, fakes := lostRecordHub(t, func(b *fakeBridge) { b.loadErr = loadErr })
				const chatID marotte.ChatID = "c1"
				onSession(t, cs, chatID, keptSession)
				boundTurn(t, cs, chatID, keptSession)
				for _, l := range chatLeases {
					leaseRun(t, h, l)
				}

				_, err := h.coord.openReleased(t.Context(), chatID, "")

				if !errors.Is(err, loadErr) {
					t.Errorf("openBridge = %v, want the load's own error %v", err, loadErr)
				}
				if rec := chatRecord(t, cs, chatID); rec.ACPSessionID != keptSession {
					t.Errorf("chat runs %q, want %q kept for the next open", rec.ACPSessionID, keptSession)
				}
				if _, loads := fakes.doors(); len(loads) != 0 {
					t.Errorf("completed doors (load?) = %v, want none: no session/new", loads)
				}
				if got := contextResets(t, cs, chatID); len(got) != 0 {
					t.Errorf("context resets = %v, want none", got)
				}
			})
		}
	}
}

// KAS refusing a load can be transient (-32603 hides its cause), and a new session would cut the live run off from
// the only session KAS lets drive it.
func TestSessionLoad_AKASRefusalKeepsALiveRunsLaunchingSession(t *testing.T) {
	t.Parallel()
	refusal := fmt.Errorf("session/load: %w", &marotte.RPCError{Code: -32603, Message: "Internal error"})
	h, cs, fakes := lostRecordHub(t, func(b *fakeBridge) { b.loadErr = refusal })
	const chatID marotte.ChatID = "c1"
	onSession(t, cs, chatID, keptSession)
	boundTurn(t, cs, chatID, keptSession)
	leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1", ChatID: string(chatID), ParentSessionID: keptSession})

	_, err := h.coord.openReleased(t.Context(), chatID, "")

	if !errors.Is(err, refusal) {
		t.Errorf("openBridge = %v, want the load's own error", err)
	}
	if rec := chatRecord(t, cs, chatID); rec.ACPSessionID != keptSession {
		t.Errorf("chat runs %q, want %q kept: the run is driven only from it", rec.ACPSessionID, keptSession)
	}
	if _, loads := fakes.doors(); len(loads) != 0 {
		t.Errorf("completed doors (load?) = %v, want no session/new", loads)
	}
	if got := contextResets(t, cs, chatID); len(got) != 0 {
		t.Errorf("context resets = %v, want none", got)
	}
}

// A runtime stop under a load: the drain and the cancel say nothing about the session the live run was launched from.
func TestSessionLoad_AShutdownDuringTheLoadKeepsALiveRunsLaunchingSession(t *testing.T) {
	t.Parallel()
	gate := make(chan struct{})
	t.Cleanup(func() { close(gate) })
	var doors atomic.Int32
	entered := make(chan struct{}, 8)
	h, cs, _ := lostRecordHub(t, func(b *fakeBridge) {
		b.startGate = gate
		b.onStart = func() {
			doors.Add(1)
			entered <- struct{}{}
		}
	})
	const chatID marotte.ChatID = "c1"
	onSession(t, cs, chatID, keptSession)
	boundTurn(t, cs, chatID, keptSession)
	leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1", ChatID: string(chatID), ParentSessionID: keptSession})

	for len(entered) > 0 {
		<-entered
	}
	before := doors.Load()
	opened := make(chan error, 1)
	go func() {
		_, err := h.coord.openReleased(context.Background(), chatID, "")
		opened <- err
	}()
	select {
	case <-entered:
	case <-time.After(awaitPatience):
		t.Fatal("Setup: the load never reached the engine")
	}
	_ = h.Shutdown(t.Context())
	select {
	case <-opened:
	case <-time.After(awaitPatience):
		t.Fatal("the open never answered after the runtime stopped")
	}

	if rec := chatRecord(t, cs, chatID); rec.ACPSessionID != keptSession {
		t.Errorf("chat runs %q, want %q kept: the run is driven only from it", rec.ACPSessionID, keptSession)
	}
	if got := contextResets(t, cs, chatID); len(got) != 0 {
		t.Errorf("context resets = %v, want none", got)
	}
	if n := doors.Load() - before; n != 1 {
		t.Errorf("doors started = %d, want only the one load: no session/new", n)
	}
}

func TestOpenBridge_NoDoorOpensOnceTheRuntimeDrains(t *testing.T) {
	t.Parallel()
	var doors atomic.Int32
	h, cs, _ := lostRecordHub(t, func(b *fakeBridge) { b.onStart = func() { doors.Add(1) } })
	const chatID marotte.ChatID = "c1"
	onSession(t, cs, chatID, keptSession)
	before := doors.Load()
	h.lifecycle.draining.Store(true)

	_, err := h.coord.openReleased(t.Context(), chatID, "")

	if !errors.Is(err, errRuntimeDraining) {
		t.Errorf("openBridge once draining = %v, want errRuntimeDraining", err)
	}
	if n := doors.Load() - before; n != 0 {
		t.Errorf("doors started once draining = %d, want none", n)
	}
	if rec := chatRecord(t, cs, chatID); rec.ACPSessionID != keptSession {
		t.Errorf("chat runs %q, want %q untouched", rec.ACPSessionID, keptSession)
	}
}
