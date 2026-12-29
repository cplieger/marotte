package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// parkedIn waits until a goroutine whose stack shows from also shows fn, so a test knows its call reached that wait.
func parkedIn(t *testing.T, from, fn string) {
	t.Helper()
	if !reachedIn(from, fn) {
		t.Fatalf("no goroutine reached %s", fn)
	}
}

// reachedIn is parkedIn's wait for a caller off the test's goroutine, reporting false once awaitPatience passed.
func reachedIn(from, fn string) bool {
	for deadline := time.Now().Add(awaitPatience); ; time.Sleep(time.Millisecond) {
		if slices.ContainsFunc(testsupport.Goroutines(), func(g string) bool {
			return strings.Contains(g, from) && strings.Contains(g, fn)
		}) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
	}
}

// A door that passed generationAt's drain check and waited at the chat's gate while Shutdown drained the registry
// must not start once admitted: the engine still holds the chat's session, and the door would load it beside the
// drained entry.
func TestSessionLoad_ADoorAdmittedAfterShutdownsDrainStartsNothing(t *testing.T) {
	t.Parallel()
	var attempts atomic.Int32
	cs := newTestChatStore(t)
	fakes := &doorFakes{configure: func(b *fakeBridge) {
		b.onStart = func() { attempts.Add(1) }
		if b.sessionID != "sess-1" {
			b.loadErr = marotte.ErrSessionResident
		}
	}}
	src := fakeEngineOf(fakes.next, nil)
	h := newRuntimeOn(context.Background(), t.TempDir(), src, cs)
	cs.wire(h)
	awaitBoot(h)
	const chatID marotte.ChatID = "c1"
	onSession(t, cs, chatID, lostSession)
	boundTurn(t, cs, chatID, lostSession)
	if _, err := h.coord.openReleased(t.Context(), chatID, ""); err != nil {
		t.Fatalf("Setup: the first open: %v", err)
	}
	before := attempts.Load()
	hold := h.coord.turns.gates.hold(chatID)
	answered := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), awaitPatience)
		defer cancel()
		_, err := h.coord.openReleased(ctx, chatID, "")
		answered <- err
	}()
	parkedIn(t, "TestSessionLoad_ADoorAdmittedAfterShutdownsDrainStartsNothing", "lifecycleAt")
	duringStop := make(chan error, 1)
	src.mu.Lock()
	src.stopHook = func() {
		hold.release()
		select {
		case err := <-answered:
			duringStop <- err
		case <-time.After(awaitPatience):
			duringStop <- errors.New("the parked door never answered")
		}
	}
	src.mu.Unlock()

	shutdownHub(t, h)

	if err := <-duringStop; !errors.Is(err, errRuntimeDraining) {
		t.Errorf("the door admitted after the drain = %v, want errRuntimeDraining", err)
	}
	if n := attempts.Load() - before; n != 0 {
		t.Errorf("doors entered after the drain = %d, want none", n)
	}
	if rec := chatRecord(t, cs, chatID); rec.ACPSessionID != lostSession {
		t.Errorf("chat runs %q, want %q kept", rec.ACPSessionID, lostSession)
	}
	if got := contextResets(t, cs, chatID); len(got) != 0 {
		t.Errorf("context resets = %v, want none", got)
	}
}

// The incident: a door opened while Shutdown stops the engine, after the registry drained, met the engine's
// resident-session refusal. The door must not start, and the next start loads the session.
func TestSessionLoad_ADoorDuringShutdownKeepsTheSessionForTheNextStart(t *testing.T) {
	t.Parallel()
	var attempts atomic.Int32
	cs := newTestChatStore(t)
	fakes := &doorFakes{configure: func(b *fakeBridge) {
		b.onStart = func() { attempts.Add(1) }
		if b.sessionID != "sess-1" {
			b.loadErr = marotte.ErrSessionResident
		}
	}}
	src := fakeEngineOf(fakes.next, nil)
	h := newRuntimeOn(context.Background(), t.TempDir(), src, cs)
	cs.wire(h)
	awaitBoot(h)
	const chatID marotte.ChatID = "c1"
	onSession(t, cs, chatID, lostSession)
	boundTurn(t, cs, chatID, lostSession)
	if _, err := h.coord.openReleased(t.Context(), chatID, ""); err != nil {
		t.Fatalf("Setup: the first open: %v", err)
	}
	before := attempts.Load()
	duringStop := make(chan error, 1)
	src.mu.Lock()
	src.stopHook = func() {
		ctx, cancel := context.WithTimeout(context.Background(), awaitPatience)
		defer cancel()
		_, err := h.coord.openReleased(ctx, chatID, "")
		duringStop <- err
	}
	src.mu.Unlock()

	shutdownHub(t, h)

	if err := <-duringStop; !errors.Is(err, errRuntimeDraining) {
		t.Errorf("an open during the engine's stop = %v, want errRuntimeDraining", err)
	}
	if n := attempts.Load() - before; n != 0 {
		t.Errorf("doors entered during the stop = %d, want none", n)
	}
	if rec := chatRecord(t, cs, chatID); rec.ACPSessionID != lostSession {
		t.Errorf("chat runs %q, want %q kept", rec.ACPSessionID, lostSession)
	}
	if got := contextResets(t, cs, chatID); len(got) != 0 {
		t.Errorf("context resets = %v, want none", got)
	}
	next := newRuntimeOn(context.Background(), t.TempDir(), fakeEngineOf(func() engineSession { return newFakeBridge() }, nil), cs)
	cs.wire(next)
	awaitBoot(next)
	t.Cleanup(func() { shutdownHub(t, next) })
	sb, err := next.coord.openReleased(t.Context(), chatID, "")
	if err != nil || sb.SessionID() != lostSession {
		t.Errorf("the next start's open = (%v, %v), want %q loaded again", sb, err, lostSession)
	}
}
