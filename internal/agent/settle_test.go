package agent

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

// deltaObserver records the count changes a workGroup reports, in order.
type deltaObserver struct {
	nopSettle
	deltas chan int
}

func (d *deltaObserver) added(delta int) { d.deltas <- delta }

func TestWorkGroup_ReportsEveryCountChange(t *testing.T) {
	t.Parallel()
	obs := &deltaObserver{deltas: make(chan int, 16)}
	g := &workGroup{obs: obs}
	g.add(2)
	g.done()
	g.done()
	g.spawn(func() {})
	g.spawn(runtime.Goexit)
	got := make([]int, 7)
	for i := range got {
		got[i] = <-obs.deltas
	}
	g.wait()
	// Each spawn reports its +1 before its goroutine starts; the two goroutines' -1 come in either order.
	if want := []int{2, -1, -1, 1}; !slices.Equal(got[:4], want) {
		t.Errorf("first deltas = %v, want %v", got[:4], want)
	}
	rest := slices.Sorted(slices.Values(got[4:]))
	if want := []int{-1, -1, 1}; !slices.Equal(rest, want) {
		t.Errorf("deltas around the two spawn calls = %v, want one +1 and two -1 (a Goexit releases too)", got[4:])
	}
}

func TestWorkGroup_NegativeCountPanicsBeforeTheObserverSeesIt(t *testing.T) {
	t.Parallel()
	obs := &deltaObserver{deltas: make(chan int, 1)}
	g := &workGroup{obs: obs}
	defer func() {
		if r := recover(); !strings.Contains(fmt.Sprint(r), "negative WaitGroup counter") {
			t.Errorf("done on a zero count panicked with %v, want WaitGroup's negative counter panic", r)
		}
		if n := len(obs.deltas); n != 0 {
			t.Errorf("the observer saw %d deltas, want none: WaitGroup's own guard fires first", n)
		}
	}()
	g.done()
}

func TestWorkGroup_WithNoObserverIsAWaitGroup(t *testing.T) {
	t.Parallel()
	var g workGroup
	ran := false
	g.spawn(func() { ran = true })
	g.wait()
	if !ran {
		t.Error("wait returned before the spawn callback ran")
	}
}

// settleRig is a settleWatch on a bare lifetime, driven by hand.
func settleRig() (*lifetime, *settleWatch) {
	lt := watchSettle(&lifetime{})
	return lt, settleWatchOf(lt)
}

// joinBlocked starts a settleInflight on lt and returns once it waits, with the channel its return closes.
func joinBlocked(t *testing.T, lt *lifetime) <-chan struct{} {
	t.Helper()
	return waitBlocked(t, settleWatchOf(lt), "settleInflight", func() { settleInflight(lt) })
}

// waitBlocked starts wait, one of w's waits, and returns once it blocks, with the channel its return closes.
func waitBlocked(t *testing.T, w *settleWatch, name string, wait func()) <-chan struct{} {
	t.Helper()
	probe, returned := w.probe(), make(chan struct{})
	go func() {
		wait()
		close(returned)
	}()
	select {
	case <-probe:
	case <-returned:
		t.Fatal(name + " returned, want it waiting")
	}
	return returned
}

func TestSettleInflight_WaitsForTheCountToReachZero(t *testing.T) {
	t.Parallel()
	lt, w := settleRig()
	w.added(1)
	joined := joinBlocked(t, lt)
	w.added(-1)
	<-joined
}

func TestSettleInflight_AClosedParkWaitsForTheSupervisorsNextPark(t *testing.T) {
	t.Parallel()
	lt, w := settleRig()
	w.running()
	end := make(chan struct{})
	w.parked(end)
	settleInflight(lt) // a park whose end is still open is settled
	close(end)
	joined := joinBlocked(t, lt)
	w.running()
	select {
	case <-joined:
		t.Fatal("settleInflight returned while the supervisor ran")
	default:
	}
	w.parked(make(chan struct{}))
	<-joined
}

func TestSettleInflight_ABackoffIsOwedTheTokenItWillTake(t *testing.T) {
	t.Parallel()
	lt, w := settleRig()
	w.running()
	w.woke() // a token buffered while the supervisor ran, for example during a failed start's reap
	done := make(chan struct{})
	w.backoff(done)
	joined := joinBlocked(t, lt)
	close(done) // the receiver cancels the backoff's context, then acknowledges
	w.acked()
	w.running()
	w.parked(make(chan struct{}))
	<-joined
}

func TestSettleInflight_ATokenOutsideABackoffLeavesTheParkSettled(t *testing.T) {
	t.Parallel()
	lt, w := settleRig()
	w.running()
	w.woke() // the sender read Starting, then the engine got ready and parked
	w.parked(make(chan struct{}))
	settleInflight(lt)
}

// A restart's sender can pause after its send while backoff A's receiver takes the token and the next start fails
// into backoff B: B is owed nothing once the late report arrives, and settleInflight returns then.
func TestSettleInflight_ALateWakeReportDoesNotHoldTheNextBackoff(t *testing.T) {
	t.Parallel()
	lt, w := settleRig()
	w.running()
	doneA := make(chan struct{})
	w.backoff(doneA)
	close(doneA)
	w.acked()
	w.running()
	w.backoff(make(chan struct{}))
	joined := joinBlocked(t, lt)
	w.woke()
	<-joined
}

func TestSettleInflight_AStoppedSupervisorIsSettled(t *testing.T) {
	t.Parallel()
	lt, w := settleRig()
	settleInflight(lt) // never started: an unavailable engine
	w.running()
	w.parked()
	settleInflight(lt)
}

// awaitFinished counts returns, not the count reaching zero: a test awaits the one work it set off while others run.
func TestAwaitFinished_WaitsForTheNextReturnWhileOtherWorkRuns(t *testing.T) {
	t.Parallel()
	lt, w := settleRig()
	w.added(2)
	n := finishedOn(lt)
	returned := waitBlocked(t, w, "awaitFinished", func() { awaitFinished(lt, n+1) })
	w.added(-1) // one of the two returns; the other still runs
	<-returned
}

// restartUnderJoin restarts h's engine from counted work while hold blocks the next generation, and runs
// joinInflight against it. It reports how many configuration reads generation 2's ready work had made when the join
// returned, and whether the join returned before release ran.
func restartUnderJoin(t *testing.T, h *Runtime, br *fakeBridge, entered <-chan struct{}, atReady, release func()) (reads int, early bool) {
	t.Helper()
	before := countCalls(br, methodKiroConfigurationGet)
	if !h.engine.requestRestart(restartCause{Kind: restartConfirmed}) {
		release()
		t.Fatal("Setup: the confirmed restart was refused")
	}
	<-entered
	atReady()
	// The restart worker returns while generation 2 is held, so the join below can wait only on the supervisor's
	// state: a join that read the count alone would return at once.
	w := settleWatchOf(h.lifecycle)
	w.waitFor(func() bool { return w.count == 0 })
	probe, joined := w.probe(), make(chan int, 1)
	go func() {
		joinInflight(h)
		joined <- countCalls(br, methodKiroConfigurationGet) - before
	}()
	select {
	case reads = <-joined:
		early = true
		release()
	case <-probe:
		release()
		reads = <-joined
	}
	return reads, early
}

// marotte#2971: a join while counted work restarts the engine waits for the next generation's ready work. The old
// helper's Wait returned once the restart worker finished, with generation 2 still in Start, and the ready hook's
// standing refetch then Added from zero beside that Wait.
func TestJoinInflight_WaitsForTheRestartedGenerationsReadyWork(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	entered, hold := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(hold) })
	t.Cleanup(release) // runs before the Shutdown above
	src := fakeSourceOf(t, h)
	src.mu.Lock()
	src.onStart = sync.OnceFunc(func() {
		close(entered)
		<-hold
	})
	src.mu.Unlock()
	reads, early := restartUnderJoin(t, h, br, entered, func() {}, release)
	if early || reads < 1 {
		t.Errorf("joinInflight returned with %d configuration reads from generation 2's ready work (before its Start was released: %v), want at least 1 and after the release", reads, early)
	}
}

// The window between generation 2 publishing Ready and its ready hook: the join waits for that hook's work too.
func TestJoinInflight_WaitsForTheReadyHookAfterReady(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	// Holding the live lock stops the supervisor after close(o.ready) and before hooks.ready (spawn).
	if !h.engine.liveLock.lock(t.Context()) {
		t.Fatal("Setup: the live lock did not take")
	}
	release := sync.OnceFunc(h.engine.liveLock.unlock)
	t.Cleanup(release)
	entered := make(chan struct{})
	src := fakeSourceOf(t, h)
	src.mu.Lock()
	src.onStart = sync.OnceFunc(func() { close(entered) })
	src.mu.Unlock()
	atReady := func() {
		// Generation 2 closes the gate the restart made; EngineReady is the first boot's.
		h.engine.mu.Lock()
		ready := h.engine.ready
		h.engine.mu.Unlock()
		<-ready
	}
	reads, early := restartUnderJoin(t, h, br, entered, atReady, release)
	if early || reads < 1 {
		t.Errorf("joinInflight returned with %d configuration reads from generation 2's ready work (before the ready hook was released: %v), want at least 1 and after the release", reads, early)
	}
}
