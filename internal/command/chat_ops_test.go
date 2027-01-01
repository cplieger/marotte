package command

// A teardown must not depend on the bridge being present: a never-prompted chat, or one whose
// process is gone, still has state to close.

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

type closeDeps struct {
	*benchDeps
	bridge Bridge
	closed []marotte.ChatID
}

func (d *closeDeps) Bridge(marotte.ChatID) Bridge { return d.bridge }

// TeardownCancel is the teardown closer's session/cancel, on the fake's bridge.
func (d *closeDeps) TeardownCancel(ctx context.Context, chatID marotte.ChatID) error {
	b := d.Bridge(chatID)
	if b == nil {
		return nil
	}
	return b.Notify(ctx, marotte.MethodCancel, sessionParams(b))
}

func (d *closeDeps) CloseChatState(_ context.Context, id marotte.ChatID, _ bool) {
	d.closed = append(d.closed, id)
}

// cancelBridge records the notifications the close cascade sends, which
// recordingBridge drops (it records Call, and a cancel is a Notify).
type cancelBridge struct {
	recordingBridge
	notified  []string
	notifyErr error
}

func (b *cancelBridge) Notify(_ context.Context, method string, _ any) error {
	b.notified = append(b.notified, method)
	return b.notifyErr
}

// A chat with no live bridge has no turn to cancel, and the rest of the
// teardown still has to run.
func TestCloseChatTeardown_TearsDownAChatWithNoBridge(t *testing.T) {
	deps := &closeDeps{benchDeps: newBenchDeps()}

	closeChatTeardown(t.Context(), deps, deps, deps, "c1", true)

	if len(deps.closed) != 1 || deps.closed[0] != "c1" {
		t.Errorf("closed state for %v, want exactly [c1]", deps.closed)
	}
}

// With a live bridge the turn IS cancelled, and a cancel kiro-cli accepted
// leaves no failure line behind.
func TestCloseChatTeardown_CancelsTheTurnAndLogsNoFailure(t *testing.T) {
	logs := captureLogs(t)
	bridge := &cancelBridge{}
	deps := &closeDeps{benchDeps: newBenchDeps(), bridge: bridge}

	closeChatTeardown(t.Context(), deps, deps, deps, "c1", true)

	if len(bridge.notified) != 1 || bridge.notified[0] != marotte.MethodCancel {
		t.Errorf("bridge saw notifications %v, want exactly [%s]", bridge.notified, marotte.MethodCancel)
	}
	if len(deps.closed) != 1 {
		t.Errorf("closed state for %v, want exactly [c1]", deps.closed)
	}
	if strings.Contains(logs.String(), "level=WARN") {
		t.Errorf("an accepted cancel logged a warning: %s", logs.String())
	}
}

// stopOrderBridge fails a Notify that arrives before the chat's stop was recorded:
// the stop has to be on the turn sequence before any signal can reach a bridge.
type stopOrderBridge struct {
	cancelBridge
	deps       *closeDeps
	unrecorded int
}

func (b *stopOrderBridge) Notify(ctx context.Context, method string, params any) error {
	if len(b.deps.stops) == 0 {
		b.unrecorded++
	}
	return b.cancelBridge.Notify(ctx, method, params)
}

// TestCmdCancel_RecordsTheStopBeforeSignalling: the empty-turn retry's open reads the
// stop, which is only sound if the cancel records it before it signals.
func TestCmdCancel_RecordsTheStopBeforeSignalling(t *testing.T) {
	t.Run("with a bridge", func(t *testing.T) {
		deps := &closeDeps{benchDeps: newBenchDeps()}
		bridge := &stopOrderBridge{deps: deps}
		deps.bridge = bridge

		if _, err := cmdCancel(t.Context(), stopRunOf(deps), deps, deps, deps, deps, newStubSteerQueue(), &marotte.ClientCommand{ChatID: "c1"}); err != nil {
			t.Fatalf("CmdCancel: %v", err)
		}
		if len(bridge.notified) != 1 || bridge.unrecorded != 0 {
			t.Errorf("notifications = %v with %d before the stop was recorded, want one after it", bridge.notified, bridge.unrecorded)
		}
		if len(deps.stops) != 1 || deps.stops[0] != "c1" {
			t.Errorf("stops = %v, want [c1]", deps.stops)
		}
	})
	t.Run("with no bridge, the reload window", func(t *testing.T) {
		deps := &closeDeps{benchDeps: newBenchDeps()}

		if _, err := cmdCancel(t.Context(), stopRunOf(deps), deps, deps, deps, deps, newStubSteerQueue(), &marotte.ClientCommand{ChatID: "c1"}); err != nil {
			t.Fatalf("CmdCancel: %v", err)
		}
		if len(deps.stops) != 1 || deps.stops[0] != "c1" {
			t.Errorf("stops = %v, want [c1]: a bridgeless cancel is exactly the stop a retry must see", deps.stops)
		}
	})
}

// TestCloseChatTeardown_RecordsTheStopBeforeSignalling: closing the tab is a stop, so
// a retry mid-reload must not open a session and run the prompt for a closed tab.
func TestCloseChatTeardown_RecordsTheStopBeforeSignalling(t *testing.T) {
	deps := &closeDeps{benchDeps: newBenchDeps()}
	bridge := &stopOrderBridge{deps: deps}
	deps.bridge = bridge

	closeChatTeardown(t.Context(), deps, deps, deps, "c1", true)

	if len(bridge.notified) != 1 || bridge.unrecorded != 0 {
		t.Errorf("notifications = %v with %d before the stop was recorded, want one after it", bridge.notified, bridge.unrecorded)
	}
	if len(deps.stops) != 1 || deps.stops[0] != "c1" {
		t.Errorf("stops = %v, want [c1]", deps.stops)
	}
}

// sessionStop is runQueue for a stop with nothing running: the list answers StopSession.
type sessionStop struct{ stoppingRun }

func (q *sessionStop) Stop(ctx context.Context, chatID marotte.ChatID, target string) RunStop {
	rs := q.stoppingRun.Stop(ctx, chatID, target)
	rs.Arm = StopSession
	return rs
}

// A pause tells a Bot that its turn was stopped only when one ran: an idle chat's stop still cancels the session.
func TestStopReaderTurn_ReportsATurnOnlyWhenOneRan(t *testing.T) {
	for _, tc := range []struct {
		runq func(turnStopper) runQueue
		name string
		want bool
	}{
		{name: "a running turn", runq: func(s turnStopper) runQueue { return stopRunOf(s) }, want: true},
		{name: "nothing running", runq: func(s turnStopper) runQueue { return &sessionStop{stoppingRun{stops: s}} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newSteerBridge()
			var sent []string
			b.onCall = func(method string) { sent = append(sent, method) }
			d := newCancelDeps(b)
			got, err := stopReaderTurn(t.Context(), tc.runq(d), d, d, d, d, "c1")
			if err != nil || got != tc.want {
				t.Errorf("stopReaderTurn = %v, %v, want %v", got, err, tc.want)
			}
			if !slices.Equal(sent, []string{marotte.MethodCancel}) {
				t.Errorf("sent %v, want one session/cancel", sent)
			}
		})
	}
}
