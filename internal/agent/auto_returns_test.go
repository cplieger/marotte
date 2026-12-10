package agent

import (
	"sync"
	"testing"
)

// marotte's own verbs retry a failed return once per failed door, together: a verb that finds the retry in flight
// waits for it, the retry's own failed door grants no second one, and only a later failed door or a return changes
// that.
func TestAutoReturns_OneRetryPerFailedDoorForAllConcurrentVerbs(t *testing.T) {
	t.Parallel()
	var r autoReturns
	r.doorFailed("c1", launchedSession)

	claim, finish := r.claim(t.Context(), "c1", launchedSession)
	if claim != autoRetry {
		t.Fatalf("the first verb after a failed door = %v, want autoRetry", claim)
	}
	var wg sync.WaitGroup
	others := make(chan autoClaim, 4)
	for range 4 {
		wg.Go(func() {
			c, f := r.claim(t.Context(), "c1", launchedSession)
			f()
			others <- c
		})
	}
	r.doorFailed("c1", launchedSession)
	finish()
	wg.Wait()
	close(others)

	for c := range others {
		if c == autoRetry {
			t.Error("a second verb retried the return the first verb's retry was already making")
		}
	}
	if c, _ := r.claim(t.Context(), "c1", launchedSession); c != autoSpent {
		t.Errorf("a verb after the retry's own door failed = %v, want autoSpent", c)
	}
	r.doorFailed("c1", launchedSession)
	if c, f := r.claim(t.Context(), "c1", launchedSession); c != autoRetry {
		t.Errorf("a verb after a later door failed = %v, want autoRetry", c)
	} else {
		f()
	}
	r.returned("c1")
	if c, f := r.claim(t.Context(), "c1", launchedSession); c != autoRetry {
		t.Errorf("a verb after a door returned = %v, want autoRetry", c)
	} else {
		f()
	}
}
