package command

import (
	"context"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// recoveryOutcome is a turnOutcomeAccess whose captured result and later-turn answer the test
// dictates, with a real single-holder admission slot so the retry's try-reserve contract is
// exercised.
type recoveryOutcome struct {
	laterTurn   bool
	stopped     bool
	reserved    bool
	openedTurns []marotte.TurnOpenSource
	opened      []*marotte.EntryPrompt
	mu          sync.Mutex
}

// OpenTurn refuses an open replacing a stopped turn, as the registry does in its open section.
func (o *recoveryOutcome) OpenTurn(_ context.Context, _ marotte.ChatID, open TurnOpen) (string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if open.Replaces != "" && o.stopped {
		return "", ErrTurnStopped
	}
	o.openedTurns = append(o.openedTurns, open.Source)
	o.opened = append(o.opened, open.Prompt)
	return "t-" + strconv.Itoa(len(o.openedTurns)), nil
}

func (*recoveryOutcome) StartTurn(context.Context, TurnRef, context.CancelCauseFunc) bool {
	return true
}

func (*recoveryOutcome) EndPromptCall(TurnRef) {}

func (*recoveryOutcome) AwaitTurn(context.Context, marotte.ChatID, string) (marotte.TurnResult, error) {
	return marotte.TurnResult{}, marotte.ErrNoSuchTurn
}

func (*recoveryOutcome) AwaitTurnBound(context.Context, marotte.ChatID, string) (bool, error) {
	return false, marotte.ErrNoSuchTurn
}

func (*recoveryOutcome) ReleaseTurn(marotte.ChatID, string) {}

func (*recoveryOutcome) SettleTurnOnResponse(context.Context, marotte.ChatID, string, uint64, *marotte.RPCResponse) {
}

func (o *recoveryOutcome) TurnOpenedAfter(marotte.ChatID, string) bool { return o.laterTurn }

func (*recoveryOutcome) TurnIsOpen(marotte.ChatID, string) bool { return true }

func (o *recoveryOutcome) StopRequestedAfter(marotte.ChatID, string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.stopped
}

func (*recoveryOutcome) AdmissionHolderSource(marotte.ChatID) (marotte.TurnOpenSource, bool) {
	return 0, false
}

func (o *recoveryOutcome) reservePromptOld(context.Context, marotte.ChatID, time.Duration) AdmissionOutcome {
	if o.tryReserveOld("", marotte.TurnSourcePrompt) {
		return AdmissionAcquired
	}
	return AdmissionStarting
}

func (o *recoveryOutcome) ReserveTurn(_ context.Context, chatID marotte.ChatID, source marotte.TurnOpenSource, _ uint64, _ time.Duration) (IdleAdmission, Reservation) {
	if o.tryReserveOld(chatID, source) {
		return IdleAcquired, testReservation(chatID, true)
	}
	return IdleHeld, Reservation{}
}

func (o *recoveryOutcome) ReserveIdleTurn(_ context.Context, chatID marotte.ChatID, source marotte.TurnOpenSource, _ uint64, _ time.Duration) (IdleAdmission, Reservation) {
	if o.tryReserveOld(chatID, source) {
		return IdleAcquired, testReservation(chatID, true)
	}
	return IdleHeld, Reservation{}
}

func (o *recoveryOutcome) tryReserveOld(marotte.ChatID, marotte.TurnOpenSource) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.reserved {
		return false
	}
	o.reserved = true
	return true
}

func (o *recoveryOutcome) releaseOld(marotte.ChatID) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.reserved = false
}

func (*recoveryOutcome) AbandonInFlightTurn(context.Context, marotte.ChatID, string, marotte.StopReason, string, marotte.FailureKind, uint64) {
}

// recoveryBridges records whether the recovery tore the session down, which is the
// first irreversible thing it does and therefore the cleanest observable for
// "did the gate fire".
type recoveryBridges struct {
	*benchDeps
	// onOpen runs inside OpenBridge, standing in for whatever lands mid-open.
	onOpen func()
	bridge *recoveryBridge
	closed int
}

func (b *recoveryBridges) closeBridgeOld(context.Context, marotte.ChatID, marotte.TurnOutcome) {
	b.closed++
}

// Bridge is the session the empty turn ran on, which the retry refreshes.
func (*recoveryBridges) Bridge(marotte.ChatID) Bridge { return &recoveryBridge{} }

func (b *recoveryBridges) OpenBridge(context.Context, marotte.ChatID, string) (Bridge, func(), error) {
	if b.onOpen != nil {
		b.onOpen()
	}
	if b.bridge == nil {
		b.bridge = &recoveryBridge{}
	}
	return b.bridge, func() {}, nil
}

// recoveryBridge is a Bridge that answers every call, so the firing row runs the
// retry to the end.
type recoveryBridge struct {
	calls int
}

func (*recoveryBridge) Call(context.Context, string, any) (*marotte.RPCResponse, error) {
	return &marotte.RPCResponse{}, nil
}

func (b *recoveryBridge) PromptAt(ctx context.Context, params any, commit func() error) (*marotte.RPCResponse, uint64, error) {
	return promptViaCallAt(ctx, b, params, commit)
}

func (b *recoveryBridge) CallAt(context.Context, string, any) (*marotte.RPCResponse, uint64, error) {
	b.calls++
	return &marotte.RPCResponse{}, 0, nil
}

func (*recoveryBridge) Notify(context.Context, string, any) error        { return nil }
func (*recoveryBridge) Respond(context.Context, int64, any, error) error { return nil }
func (*recoveryBridge) SessionID() marotte.SessionID                     { return "s1" }

// A stop landing while the
// retry's session opens reaches no bridge that could carry it, so the retry's own
// read is the only thing between the reader's Stop and a second paid prompt.
func TestLaunchRetry_AStopDuringTheReopenSendsNothing(t *testing.T) {
	outcome := &recoveryOutcome{}
	bridges := &recoveryBridges{benchDeps: newBenchDeps()}
	bridges.onOpen = func() {
		outcome.mu.Lock()
		outcome.stopped = true
		outcome.mu.Unlock()
	}
	roles := promptRolesOf(bridges)
	roles.admission = outcome
	roles.turnOutcome = outcome
	_, _ = launchRetry(t.Context(), roles, "c1", &EntryLaunch{
		Kind: marotte.RunKindRetry, Row: marotte.QueuedPrompt{ID: "m1", Text: "q"},
		Replaces: "t-0", Res: testReservation("c1", true),
	})

	if bridges.closed != 1 {
		t.Errorf("session refreshes = %d, want 1: the stop landed after the refresh", bridges.closed)
	}
	if len(outcome.openedTurns) != 0 {
		t.Errorf("turns opened = %v, want none for a stopped retry", outcome.openedTurns)
	}
	if bridges.bridge == nil || bridges.bridge.calls != 0 {
		t.Errorf("prompt calls on the reloaded session = %v, want 0", bridges.bridge)
	}
}

// The retry's turn records the parts of a prompt that carried several rows, as the empty turn's did.
func TestLaunchRetry_TheRetryKeepsThePromptsParts(t *testing.T) {
	outcome := &recoveryOutcome{}
	roles := promptRolesOf(&recoveryBridges{benchDeps: newBenchDeps()})
	roles.admission = outcome
	roles.turnOutcome = outcome
	parts := []marotte.PromptPart{{ID: "m1", Text: "a"}, {ID: "m2", Text: "b"}}
	_, _ = launchRetry(t.Context(), roles, "c1", &EntryLaunch{
		Kind: marotte.RunKindRetry, Row: marotte.QueuedPrompt{ID: "m-c", Text: "a\n\nb", Parts: parts},
		Replaces: "t-0", Res: testReservation("c1", true),
	})

	outcome.mu.Lock()
	defer outcome.mu.Unlock()
	if len(outcome.opened) != 1 || outcome.opened[0] == nil || !slices.Equal(outcome.opened[0].Parts, parts) {
		t.Errorf("opened prompts = %+v, want one carrying both parts", outcome.opened)
	}
}

// orderedRetryBridges hands the retry a bridge that logs its prompt into the same
// ordered log the steer lock writes to.
type orderedRetryBridges struct {
	*recoveryBridges
	add func(string)
}

func (b *orderedRetryBridges) OpenBridge(context.Context, marotte.ChatID, string) (Bridge, func(), error) {
	return &orderedRetryBridge{add: b.add}, func() {}, nil
}

type orderedRetryBridge struct {
	recoveryBridge
	add func(string)
}

func (b *orderedRetryBridge) PromptAt(ctx context.Context, params any, commit func() error) (*marotte.RPCResponse, uint64, error) {
	return promptViaCallAt(ctx, b, params, commit)
}

func (b *orderedRetryBridge) CallAt(_ context.Context, method string, _ any) (*marotte.RPCResponse, uint64, error) {
	if method == marotte.MethodPrompt {
		b.add("prompt")
	}
	return &marotte.RPCResponse{}, 0, nil
}

func (b *orderedRetryBridge) Call(ctx context.Context, method string, params any) (*marotte.RPCResponse, error) {
	resp, _, err := b.CallAt(ctx, method, params)
	return resp, err
}

type orderedSteerLock struct {
	*stubSteerQueue
	add func(string)
}

func (q orderedSteerLock) LockSteerOps(context.Context, marotte.ChatID) (func(), error) {
	q.add("lock")
	return func() { q.add("unlock") }, nil
}

// The retry's execution starts only after its drain has held the chat's steer lock,
// as a prompt's does, so a delete in flight ends before the retry's cursor reads.
func TestLaunchRetry_TheRetryDrainsUnderTheSteerLockBeforeItsPrompt(t *testing.T) {
	var mu sync.Mutex
	var order []string
	add := func(s string) {
		mu.Lock()
		defer mu.Unlock()
		order = append(order, s)
	}
	outcome := &recoveryOutcome{}
	roles := promptRolesOf(&orderedRetryBridges{recoveryBridges: &recoveryBridges{benchDeps: newBenchDeps()}, add: add})
	roles.admission = outcome
	roles.turnOutcome = outcome
	q := orderedSteerLock{stubSteerQueue: newStubSteerQueue(), add: add}
	roles.queue, roles.jobs = q, q
	_, _ = launchRetry(t.Context(), roles, "c1", &EntryLaunch{
		Kind: marotte.RunKindRetry, Row: marotte.QueuedPrompt{ID: "m1", Text: "q"},
		Replaces: "t-0", Res: testReservation("c1", true),
	})

	mu.Lock()
	defer mu.Unlock()
	if want := []string{"lock", "unlock", "prompt"}; !slices.Equal(order, want) {
		t.Errorf("order = %v, want %v", order, want)
	}
}

func (r *recoveryOutcome) ReserveTurnForPrompt(ctx context.Context, chatID marotte.ChatID, wait time.Duration, _ uint64, _ string) (AdmissionOutcome, Reservation) {
	out := r.reservePromptOld(ctx, chatID, wait)
	return out, testReservation(chatID, out == AdmissionAcquired)
}

func (r *recoveryOutcome) ReleaseTurnReservation(res Reservation) { r.releaseOld(res.Chat) }

func (*recoveryOutcome) LifeStamp() uint64 { return 0 }

func (*recoveryOutcome) AwaitNoClose(context.Context, marotte.ChatID) (bool, error) {
	return false, nil
}

func (r *recoveryBridges) OpenBridgeAt(ctx context.Context, chatID marotte.ChatID, model string, _ Reservation) (Bridge, func(), error) {
	return r.OpenBridge(ctx, chatID, model)
}

func (r *orderedRetryBridges) OpenBridgeAt(ctx context.Context, chatID marotte.ChatID, model string, _ Reservation) (Bridge, func(), error) {
	return r.OpenBridge(ctx, chatID, model)
}

func (r *recoveryBridges) RefreshForRetry(ctx context.Context, chatID marotte.ChatID, _ Bridge) error {
	r.closeBridgeOld(ctx, chatID, marotte.TurnOutcomeInterrupted)
	return nil
}
