package agent

import "sync"

// settleWatch is the settle observer a test installs on a lifetime (watchSettle). One mutex covers inflight's count,
// the engine supervisor's park and the wake tokens its backoff owes, so settleInflight reads all three at one instant.
type settleWatch struct {
	// changed is closed and replaced when a work returns, at every supervisor report and every wake token.
	changed chan struct{}
	done    <-chan struct{}
	until   []<-chan struct{}
	// probes close when a wait (settleInflight, awaitFinished) first blocks: a test's sign that it is waiting.
	probes []chan struct{}
	count  int
	// finished counts the works inflight has seen return, so a test can await one it set off itself.
	finished int
	sent     int
	acks     int
	state    superviseState
	mu       sync.Mutex
}

type superviseState int

const (
	// superviseStopped is a supervisor that never started (an unavailable engine) or returned.
	superviseStopped superviseState = iota
	superviseRunning
	// superviseParked waits until one of until closes: a generation's end or the install.
	superviseParked
	// superviseBackoff sleeps until its timer or a wake token ends done.
	superviseBackoff
)

// watchSettle installs a settleWatch on lt; it runs before anything can Add on lt's inflight.
func watchSettle(lt *lifetime) *lifetime {
	lt.inflight.obs = &settleWatch{changed: make(chan struct{})}
	return lt
}

// withSettleWatch is watchSettle as the first option of a test runtime.
func withSettleWatch() Option { return func(h *Runtime) { watchSettle(h.lifecycle) } }

func settleWatchOf(lt *lifetime) *settleWatch {
	w, ok := lt.inflight.obs.(*settleWatch)
	if !ok {
		panic("settleInflight: the lifetime has no settleWatch; build the runtime with newRuntimeOn or call watchSettle")
	}
	return w
}

func (w *settleWatch) added(delta int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.count += delta
	if w.count < 0 {
		panic("settleWatch: the inflight count went below zero, so an Add was not seen")
	}
	if delta < 0 {
		w.finished -= delta
		w.changedLocked()
	}
}

func (w *settleWatch) parked(until ...<-chan struct{}) {
	w.report(superviseParked, until, nil)
}

func (w *settleWatch) backoff(done <-chan struct{}) { w.report(superviseBackoff, nil, done) }

func (w *settleWatch) running() { w.report(superviseRunning, nil, nil) }

func (w *settleWatch) report(s superviseState, until []<-chan struct{}, done <-chan struct{}) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if s == superviseParked && len(until) == 0 {
		s = superviseStopped
	}
	w.state, w.until, w.done = s, until, done
	w.changedLocked()
}

func (w *settleWatch) woke() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.sent++
	w.changedLocked()
}

func (w *settleWatch) acked() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.acks++
	w.changedLocked()
}

func (w *settleWatch) changedLocked() {
	close(w.changed)
	w.changed = make(chan struct{})
}

// idleLocked reports whether the supervisor owes no work now. A token sent outside a backoff leaves the other parks
// idle; a backoff is idle only once every token sent was taken, so a token a later backoff will take keeps it busy.
func (w *settleWatch) idleLocked() bool {
	switch w.state {
	case superviseStopped:
		return true
	case superviseParked:
		return allOpen(w.until)
	case superviseBackoff:
		return w.sent == w.acks && allOpen([]<-chan struct{}{w.done})
	default:
		return false
	}
}

func allOpen(chs []<-chan struct{}) bool {
	for _, c := range chs {
		select {
		case <-c:
			return false
		default:
		}
	}
	return true
}

// probe returns a channel closed when the next wait on w first blocks. Arm it only while one wait runs on w: the first
// wait to block closes every probe armed.
func (w *settleWatch) probe() <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	p := make(chan struct{})
	w.probes = append(w.probes, p)
	return p
}

// settleInflight returns once nothing on lt's inflight runs and the engine supervisor waits only on something that has not
// happened: a generation still up, an install still running, a backoff that is owed no wake. Work a timer, an engine
// lane or a loop starts later counts from its admission. No wait here has a deadline: a hang is left to go test
// -timeout's goroutine dump.
func settleInflight(lt *lifetime) {
	w := settleWatchOf(lt)
	w.waitFor(func() bool { return w.count == 0 && w.idleLocked() })
}

// finishedOn is how many works lt's inflight has seen return so far.
func finishedOn(lt *lifetime) int {
	w := settleWatchOf(lt)
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.finished
}

// awaitFinished returns once lt's inflight has seen n works return in all: the wait for work a test set off itself,
// such as a timer it fired, which enters inflight only when it runs, so no settleInflight before then waits for it.
func awaitFinished(lt *lifetime, n int) {
	w := settleWatchOf(lt)
	w.waitFor(func() bool { return w.finished >= n })
}

// waitFor returns once cond, read under mu, holds. Its first wait closes the probes a test armed.
func (w *settleWatch) waitFor(cond func() bool) {
	first := true
	for {
		w.mu.Lock()
		if cond() {
			w.mu.Unlock()
			return
		}
		ch := w.changed
		if first {
			first = false
			for _, p := range w.probes {
				close(p)
			}
			w.probes = nil
		}
		w.mu.Unlock()
		<-ch
	}
}
