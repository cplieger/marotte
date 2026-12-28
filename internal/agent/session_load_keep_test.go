package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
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
	"an unattributable oversized frame failed every pending request": &marotte.TransportError{
		Err: marotte.ErrFrameUnattributed,
	},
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
	if text := rpcerr.Text(err); !strings.Contains(text, "workflows need, so the chat keeps it and tries again") {
		t.Errorf("the open's error reads %q, want it to say why the chat keeps its session", text)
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

// An oversized frame of the load's own, or of its session, recurs at every load of that session, so a chat no run
// holds leaves the session like any other it cannot load.
func TestSessionLoad_AnOversizedFrameOfTheSessionRetiresItWhenNoRunHoldsIt(t *testing.T) {
	t.Parallel()
	oversized := &marotte.TransportError{Err: marotte.ErrFrameTooLarge}
	h, cs, fakes := lostRecordHub(t, func(b *fakeBridge) { b.loadErr = oversized })
	const chatID marotte.ChatID = "c1"
	onSession(t, cs, chatID, keptSession)
	boundTurn(t, cs, chatID, keptSession)

	_, err := h.coord.openReleased(t.Context(), chatID, "")
	if err != nil {
		t.Errorf("openBridge = %v, want the chat opened on a new session", err)
	}
	if rec := chatRecord(t, cs, chatID); rec.ACPSessionID == keptSession {
		t.Errorf("chat still runs %q, want it retired", keptSession)
	}
	if _, loads := fakes.doors(); !slices.Equal(loads, []bool{false}) {
		t.Errorf("completed doors (load?) = %v, want one session/new", loads)
	}
	if got := contextResets(t, cs, chatID); !slices.Equal(got, []marotte.ContextResetCause{marotte.ContextResetLoadFailed}) {
		t.Errorf("context resets = %v, want [load_failed]", got)
	}
}

// A runtime stop under a load: kiro-cli answers the load with an error as the engine's stop begins, which says nothing
// about the session, so the chat keeps it whether or not a live run was launched from it.
func TestSessionLoad_AShutdownDuringTheLoadKeepsTheSession(t *testing.T) {
	t.Parallel()
	leases := map[string][]runlease.Lease{
		"no run":                      nil,
		"a live run launched from it": {{WorkflowID: "wf_1", ChatID: "c1", ParentSessionID: keptSession}},
	}
	for name, chatLeases := range leases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			gate := make(chan struct{})
			var opening sync.Once
			openGate := func() { opening.Do(func() { close(gate) }) }
			t.Cleanup(openGate)
			var doors atomic.Int32
			entered := make(chan struct{}, 8)
			cs := newTestChatStore(t)
			fakes := &doorFakes{configure: func(b *fakeBridge) {
				b.startGate = gate
				b.gateErr = fmt.Errorf("session/load: %w", &marotte.RPCError{Code: -32603, Message: "Internal error"})
				b.onStart = func() {
					doors.Add(1)
					entered <- struct{}{}
				}
			}}
			opened, answered := make(chan error, 1), make(chan error, 1)
			var stopping sync.Once
			src := fakeEngineOf(fakes.next, nil)
			src.stopHook = func() {
				stopping.Do(func() {
					openGate()
					select {
					case err := <-opened:
						answered <- err
					case <-time.After(awaitPatience):
					}
				})
			}
			h := newRuntimeOn(context.Background(), t.TempDir(), src, cs)
			cs.wire(h)
			awaitBoot(h)
			t.Cleanup(func() { _ = h.Shutdown(context.Background()) })
			const chatID marotte.ChatID = "c1"
			onSession(t, cs, chatID, keptSession)
			boundTurn(t, cs, chatID, keptSession)
			for _, l := range chatLeases {
				leaseRun(t, h, l)
			}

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
			case <-answered:
			case <-time.After(awaitPatience):
				t.Fatal("the open never answered after the runtime stopped")
			}

			if rec := chatRecord(t, cs, chatID); rec.ACPSessionID != keptSession {
				t.Errorf("chat runs %q, want %q kept", rec.ACPSessionID, keptSession)
			}
			if got := contextResets(t, cs, chatID); len(got) != 0 {
				t.Errorf("context resets = %v, want none", got)
			}
			if n := doors.Load(); n != 1 {
				t.Errorf("doors started = %d, want only the one load: no session/new", n)
			}
		})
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
