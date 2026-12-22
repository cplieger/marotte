package agent

import "sync"

// workGroup is inflight: the sync.WaitGroup Shutdown waits on, with an observer that sees every change of its count.
// Only tests install one (settleInflight in settle_watch_test.go); a production runtime's is nil.
type workGroup struct {
	obs settleObserver
	wg  sync.WaitGroup
}

// add is WaitGroup.Add. The observer sees a positive delta before it and a negative one after it, so WaitGroup's own
// negative-counter panic fires first.
func (g *workGroup) add(delta int) {
	if g.obs != nil && delta > 0 {
		g.obs.added(delta)
	}
	g.wg.Add(delta)
	if g.obs != nil && delta < 0 {
		g.obs.added(delta)
	}
}

func (g *workGroup) done() { g.add(-1) }

func (g *workGroup) wait() { g.wg.Wait() }

// spawn is WaitGroup.Go. With an observer it keeps WaitGroup.Go's order: a panicking f panics again before its done,
// and a normal return or runtime.Goexit runs done, which releases every waiter once the count reaches zero.
func (g *workGroup) spawn(f func()) {
	if g.obs == nil {
		g.wg.Go(f)
		return
	}
	g.add(1)
	go func() {
		defer func() {
			if x := recover(); x != nil {
				panic(x)
			}
			g.done()
		}()
		f()
	}()
}

// settleObserver follows inflight's count and the engine supervisor's park points, so a test can tell when nothing it
// started still runs or is owed.
type settleObserver interface {
	// added reports that inflight moved by delta: before the work starts, after it returned.
	added(delta int)
	// parked reports that the supervisor blocks until one of until closes; with none, that it returned for good.
	parked(until ...<-chan struct{})
	// backoff reports that the supervisor sleeps in a backoff whose context ends when done closes.
	backoff(done <-chan struct{})
	// running reports that the supervisor runs again.
	running()
	// woke reports that a restart buffered a wake token for the supervisor's backoff.
	woke()
	// acked reports that a backoff's receiver took a wake token and cancelled its own context.
	acked()
}

// nopSettle is the supervisor's observer in a runtime no test watches.
type nopSettle struct{}

func (nopSettle) added(int)                 {}
func (nopSettle) parked(...<-chan struct{}) {}
func (nopSettle) backoff(<-chan struct{})   {}
func (nopSettle) running()                  {}
func (nopSettle) woke()                     {}
func (nopSettle) acked()                    {}

// settleObs is the observer the engine supervisor reports its park points to: inflight's, or nopSettle.
func (lt *lifetime) settleObs() settleObserver {
	if lt.inflight.obs == nil {
		return nopSettle{}
	}
	return lt.inflight.obs
}
