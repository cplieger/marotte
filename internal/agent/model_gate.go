package agent

import (
	"cmp"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"
)

// The model gate's bounds. A turn marotte starts on its own waits modelGateQuiet after any turn that ended on a model
// throttle, so it adds no turn inside a burst the account is in, and modelGateSpacing after the last such start, so a
// restart's wakes into many chats do not land in one second. modelGateCap lets an entry held that long start anyway,
// so a steady throttle cannot starve a wake.
const (
	modelGateQuiet   = 30 * time.Second
	modelGateSpacing = 10 * time.Second
	modelGateCap     = 5 * time.Minute
	// continueSpacing is the least time between two continues' starts across chats: the rate limit is the account's,
	// so chats throttled together and retrying on their own clocks would throttle again together.
	continueSpacing = time.Minute
)

// modelGate spaces the turns marotte starts on its own (run-attention wakes, released resends, throttle continues)
// under the account's model rate limit, one per runtime and shared by every chat, and queues the waiting continues
// across chats. Its mutex is a leaf: check and start run under a chat's lc.mu.
type modelGate struct {
	now func() time.Time
	// held is when each entry the gate holds was first held, keyed by entry id.
	held map[string]time.Time
	// continues is the queue of waiting throttle continues across chats, keyed by entry id.
	continues    map[string]queuedContinue
	lastThrottle time.Time
	lastStart    time.Time
	lastContinue time.Time
	// undo is what the newest start replaced, for unstart.
	undo gateUndo
	mu   sync.Mutex
}

// queuedContinue is one waiting continue: when its own backoff ends, and how to run its chat's taker again.
type queuedContinue struct {
	due  time.Time
	wake func()
}

type gateUndo struct {
	prevStart    time.Time
	since        time.Time
	prevContinue time.Time
	cont         queuedContinue
	id           string
	wasHeld      bool
	wasQueued    bool
}

func newModelGate() *modelGate {
	return &modelGate{now: time.Now, held: map[string]time.Time{}, continues: map[string]queuedContinue{}}
}

// queueContinue puts continue id in the queue, its own backoff ending at due; wake runs its chat's taker when the
// queue's release times move, under the caller's locks, so it must not block. Queueing an id again replaces it, and
// wakes the others only when its due moved.
func (g *modelGate) queueContinue(id string, due time.Time, wake func()) {
	g.mu.Lock()
	was, ok := g.continues[id]
	g.continues[id] = queuedContinue{due: due, wake: wake}
	var wakes []func()
	if !ok || !was.due.Equal(due) {
		wakes = g.othersLocked(id)
	}
	g.mu.Unlock()
	runWakes(wakes)
}

// dropContinue takes continue id out of the queue, so the ones after it may go sooner.
func (g *modelGate) dropContinue(id string) {
	g.mu.Lock()
	_, ok := g.continues[id]
	delete(g.continues, id)
	var wakes []func()
	if ok {
		wakes = g.othersLocked(id)
	}
	g.mu.Unlock()
	runWakes(wakes)
}

// release is when the queue releases continue id: its own backoff's end, and at least continueSpacing after the
// release before it, in due order. Zero for an id not queued.
func (g *modelGate) release(id string) time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.releaseLocked(id)
}

func (g *modelGate) releaseLocked(id string) time.Time {
	if _, ok := g.continues[id]; !ok {
		return time.Time{}
	}
	ids := slices.SortedFunc(maps.Keys(g.continues), func(a, b string) int {
		return cmp.Or(g.continues[a].due.Compare(g.continues[b].due), cmp.Compare(a, b))
	})
	prev := g.lastContinue
	for _, x := range ids {
		at := g.continues[x].due
		if !prev.IsZero() {
			at = later(at, prev.Add(continueSpacing))
		}
		if x == id {
			return at
		}
		prev = at
	}
	return time.Time{}
}

func (g *modelGate) othersLocked(id string) []func() {
	var wakes []func()
	for x, c := range g.continues {
		if x != id && c.wake != nil {
			wakes = append(wakes, c.wake)
		}
	}
	return wakes
}

func runWakes(wakes []func()) {
	for _, w := range wakes {
		w()
	}
}

// clock is the gate's now, which an open time is measured against.
func (g *modelGate) clock() time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.now()
}

// sawThrottle records a turn, a chat's or a workflow step's, that ended on a model throttle. kiro-cli's in-turn retry
// notices are not fed: they arrive inside turns that may still succeed, and a steady stream would hold the gate shut.
func (g *modelGate) sawThrottle() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.lastThrottle = g.now()
}

// check reports whether entry id may start its turn now; otherwise openAt is when the gate next opens for it. It
// records no start: the run list asks it while it picks, and only start, once the take is decided, spaces later ones.
func (g *modelGate) check(id string) (ok bool, openAt time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.admitLocked(id, false)
}

// start is check, recording entry id's turn start when it may go. Asked again at the take, under the gate's lock,
// since another chat may have started in between.
func (g *modelGate) start(id string) (ok bool, openAt time.Time) {
	g.mu.Lock()
	_, queued := g.continues[id]
	ok, openAt = g.admitLocked(id, true)
	var wakes []func()
	if ok && queued {
		wakes = g.othersLocked(id)
	}
	g.mu.Unlock()
	runWakes(wakes)
	return ok, openAt
}

// unstart takes back entry id's start, whose take the run list refused after it, unless another start came since.
func (g *modelGate) unstart(id string) {
	g.mu.Lock()
	var wakes []func()
	if u := g.undo; u.id == id {
		g.lastStart, g.undo = u.prevStart, gateUndo{}
		if u.wasHeld {
			g.held[id] = u.since
		}
		if u.wasQueued {
			g.continues[id], g.lastContinue = u.cont, u.prevContinue
			wakes = g.othersLocked(id)
		}
	}
	g.mu.Unlock()
	runWakes(wakes)
}

func (g *modelGate) admitLocked(id string, starts bool) (bool, time.Time) {
	now := g.now()
	if at := g.releaseLocked(id); now.Before(at) {
		return false, at
	}
	since, held := g.held[id]
	if !held {
		since = now
	}
	open := later(g.lastThrottle.Add(modelGateQuiet), g.lastStart.Add(modelGateSpacing))
	capped := now.Sub(since) >= modelGateCap
	if now.Before(open) && !capped {
		g.held[id] = since
		g.pruneLocked(now)
		return false, earlier(open, since.Add(modelGateCap))
	}
	if !starts {
		return true, time.Time{}
	}
	if now.Before(open) {
		slog.Info("a turn marotte starts on its own was held at the model gate for 5 minutes; starting it anyway",
			"entry", id, "held", len(g.held))
	}
	delete(g.held, id)
	g.undo = gateUndo{id: id, prevStart: g.lastStart, since: since, wasHeld: held}
	g.lastStart = now
	if c, queued := g.continues[id]; queued {
		g.undo.cont, g.undo.wasQueued, g.undo.prevContinue = c, true, g.lastContinue
		delete(g.continues, id)
		g.lastContinue = now
	}
	return true, time.Time{}
}

// pruneLocked forgets entries held past twice the cap, which left the list without a take.
func (g *modelGate) pruneLocked(now time.Time) {
	for id, since := range g.held {
		if now.Sub(since) > 2*modelGateCap {
			delete(g.held, id)
		}
	}
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
