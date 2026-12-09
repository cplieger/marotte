package agent

import (
	"testing"
	"time"
)

func gateOn(clk *attnClock) *modelGate {
	g := newModelGate()
	g.now = clk.now
	return g
}

// Starts are spaced 10 s apart, and a held start learns when the gate opens for it.
func TestModelGate_SpacesStarts(t *testing.T) {
	t.Parallel()
	clk := &attnClock{t: time.Unix(1_800_000_000, 0)}
	g := gateOn(clk)
	if ok, _ := g.start("a"); !ok {
		t.Fatal("the first start was held")
	}
	clk.advance(9 * time.Second)
	ok, openAt := g.start("b")
	if ok {
		t.Fatal("a start 9 s after another was admitted")
	}
	if want := clk.now().Add(time.Second); !openAt.Equal(want) {
		t.Errorf("openAt = %v, want %v", openAt, want)
	}
	clk.advance(time.Second)
	if ok, _ := g.start("b"); !ok {
		t.Error("a start 10 s after the last was held")
	}
}

// A check whose take the run list then refuses starts nothing, and a start taken back after its take was refused
// spaces no later start.
func TestModelGate_ARefusedTakeSpacesNothing(t *testing.T) {
	t.Parallel()
	clk := &attnClock{t: time.Unix(1_800_000_000, 0)}
	g := gateOn(clk)
	if ok, _ := g.check("a"); !ok {
		t.Fatal("the first check was held")
	}
	if ok, _ := g.start("b"); !ok {
		t.Error("a start right after a check whose take was refused was held")
	}
	if ok, _ := g.start("a"); ok {
		t.Error("a start right after another was admitted")
	}
	g.unstart("b")
	if ok, _ := g.start("a"); !ok {
		t.Error("a start right after one taken back was held")
	}
}

// A throttled turn's end holds every start for 30 s.
func TestModelGate_AThrottleHoldsStartsFor30s(t *testing.T) {
	t.Parallel()
	clk := &attnClock{t: time.Unix(1_800_000_000, 0)}
	g := gateOn(clk)
	g.sawThrottle()
	clk.advance(29 * time.Second)
	if ok, _ := g.start("a"); ok {
		t.Fatal("a start 29 s after a throttle was admitted")
	}
	clk.advance(time.Second)
	if ok, _ := g.start("a"); !ok {
		t.Error("a start 30 s after a throttle was held")
	}
}

// An entry held 5 minutes by a steady throttle starts anyway; a newer one is still held.
func TestModelGate_AnEntryHeldFiveMinutesStarts(t *testing.T) {
	t.Parallel()
	clk := &attnClock{t: time.Unix(1_800_000_000, 0)}
	g := gateOn(clk)
	g.sawThrottle()
	if ok, openAt := g.start("a"); ok || !openAt.Equal(clk.now().Add(modelGateQuiet)) {
		t.Fatalf("admit = %v, %v; want held until the quiet ends", ok, openAt)
	}
	for range 9 {
		clk.advance(modelGateQuiet)
		g.sawThrottle()
		if ok, _ := g.start("a"); ok {
			t.Fatal("a start inside a steady throttle was admitted before 5 minutes")
		}
	}
	clk.advance(modelGateQuiet)
	g.sawThrottle()
	if ok, _ := g.start("b"); ok {
		t.Error("a newly held entry was admitted inside the throttle")
	}
	if ok, _ := g.start("a"); !ok {
		t.Error("an entry held 5 minutes was still held")
	}
}

// queueThree queues continues a, b and c from three chats throttled within 5 s, each due a minute after its close.
func queueThree(clk *attnClock, g *modelGate) time.Time {
	t0 := clk.now()
	g.queueContinue("a", t0.Add(time.Minute), nil)
	g.queueContinue("b", t0.Add(time.Minute+2*time.Second), nil)
	g.queueContinue("c", t0.Add(time.Minute+5*time.Second), nil)
	return t0
}

// Continues of three chats throttled together are released one at a time, a minute apart, in due order.
func TestModelGate_ReleasesContinuesAMinuteApart(t *testing.T) {
	t.Parallel()
	clk := &attnClock{t: time.Unix(1_800_000_000, 0)}
	g := gateOn(clk)
	t0 := queueThree(clk, g)
	clk.advance(time.Minute)
	if ok, _ := g.start("a"); !ok {
		t.Fatal("the first continue was held once due")
	}
	for _, id := range []string{"b", "c"} {
		if ok, _ := g.start(id); ok {
			t.Fatalf("continue %s started with a", id)
		}
	}
	if got, want := g.release("b"), t0.Add(2*time.Minute); !got.Equal(want) {
		t.Errorf("b releases at %v, want %v", got, want)
	}
	if got, want := g.release("c"), t0.Add(3*time.Minute); !got.Equal(want) {
		t.Errorf("c releases at %v, want %v", got, want)
	}
	clk.advance(time.Minute - time.Second)
	if ok, _ := g.start("b"); ok {
		t.Fatal("b started 59 s after a")
	}
	clk.advance(time.Second)
	if ok, _ := g.start("b"); !ok {
		t.Fatal("b was held a minute after a")
	}
	if ok, openAt := g.start("c"); ok || !openAt.Equal(t0.Add(3*time.Minute)) {
		t.Errorf("c right after b = %v, open at %v; want held until %v", ok, openAt, t0.Add(3*time.Minute))
	}
}

// A continue's release is never before its own backoff ends, however empty the queue.
func TestModelGate_AContinueWaitsItsOwnBackoff(t *testing.T) {
	t.Parallel()
	clk := &attnClock{t: time.Unix(1_800_000_000, 0)}
	g := gateOn(clk)
	due := clk.now().Add(5 * time.Minute)
	g.queueContinue("a", due, nil)
	clk.advance(time.Minute)
	if ok, openAt := g.check("a"); ok || !openAt.Equal(due) {
		t.Errorf("check before its backoff = %v, open at %v; want held until %v", ok, openAt, due)
	}
	clk.advance(4 * time.Minute)
	if ok, _ := g.start("a"); !ok {
		t.Error("the continue was held once its backoff ended")
	}
}

// A continue that throttles again goes back in at its next attempt's due, behind the chats due before it, and the
// others keep their place.
func TestModelGate_AReThrottledContinueQueuesAtItsNextStep(t *testing.T) {
	t.Parallel()
	clk := &attnClock{t: time.Unix(1_800_000_000, 0)}
	g := gateOn(clk)
	t0 := queueThree(clk, g)
	clk.advance(time.Minute)
	g.start("a")
	clk.advance(30 * time.Second)
	g.sawThrottle()
	g.queueContinue("a", clk.now().Add(5*time.Minute), nil)
	cases := map[string]time.Time{
		"b": t0.Add(2 * time.Minute), "c": t0.Add(3 * time.Minute), "a": t0.Add(6*time.Minute + 30*time.Second),
	}
	for id, want := range cases {
		if got := g.release(id); !got.Equal(want) {
			t.Errorf("%s releases at %v, want %v", id, got, want)
		}
	}
}

// Removing a chat's continue closes its gap, never moving another before its own backoff, and wakes the others.
func TestModelGate_ADroppedContinueClosesItsGap(t *testing.T) {
	t.Parallel()
	clk := &attnClock{t: time.Unix(1_800_000_000, 0)}
	g := gateOn(clk)
	t0 := clk.now()
	woken := map[string]int{}
	wake := func(id string) func() { return func() { woken[id]++ } }
	g.queueContinue("a", t0.Add(time.Minute), wake("a"))
	g.queueContinue("b", t0.Add(time.Minute), wake("b"))
	g.queueContinue("c", t0.Add(time.Minute), wake("c"))
	g.queueContinue("d", t0.Add(5*time.Minute), wake("d"))
	clk.advance(time.Minute)
	g.start("a")
	clear(woken)
	g.dropContinue("b")
	if got, want := g.release("c"), t0.Add(2*time.Minute); !got.Equal(want) {
		t.Errorf("c releases at %v after b left, want %v", got, want)
	}
	if got, want := g.release("d"), t0.Add(5*time.Minute); !got.Equal(want) {
		t.Errorf("d releases at %v after b left, want its own backoff %v", got, want)
	}
	if woken["c"] != 1 || woken["d"] != 1 || woken["b"] != 0 {
		t.Errorf("wakes after the drop = %v, want c and d once each", woken)
	}
	if got := g.release("b"); !got.IsZero() {
		t.Errorf("the dropped continue releases at %v, want none", got)
	}
}

// A continue's start taken back puts it back in the queue at its place, and spaces nothing.
func TestModelGate_AnUnstartedContinueKeepsItsPlace(t *testing.T) {
	t.Parallel()
	clk := &attnClock{t: time.Unix(1_800_000_000, 0)}
	g := gateOn(clk)
	t0 := clk.now()
	woken := map[string]int{}
	wake := func(id string) func() { return func() { woken[id]++ } }
	g.queueContinue("a", t0.Add(time.Minute), wake("a"))
	g.queueContinue("b", t0.Add(time.Minute+2*time.Second), wake("b"))
	clk.advance(time.Minute)
	g.start("a")
	clear(woken)
	g.unstart("a")
	if got, want := g.release("a"), t0.Add(time.Minute); !got.Equal(want) {
		t.Errorf("a releases at %v after its start was taken back, want %v", got, want)
	}
	if got, want := g.release("b"), t0.Add(2*time.Minute); !got.Equal(want) {
		t.Errorf("b releases at %v, want %v", got, want)
	}
	if woken["b"] != 1 || woken["a"] != 0 {
		t.Errorf("wakes after the start was taken back = %v, want b once", woken)
	}
}
