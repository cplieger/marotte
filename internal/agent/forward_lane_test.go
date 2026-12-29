package agent

import (
	"context"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// lateLane answers its handle's lane once the test swapped it, or after 200 ms: a forward that reads the lane at its
// attach gets the first lane, one that reads it later on its own goroutine gets the swapped one.
type lateLane struct {
	*fakeBridge
	swapped <-chan struct{}
}

func (s lateLane) NotifCh() <-chan marotte.Notification {
	select {
	case <-s.swapped:
	case <-time.After(200 * time.Millisecond):
	}
	return s.fakeBridge.NotifCh()
}

// A forward drains the lane its session had when it attached. The test engine hands each door one handle with a new
// lane; a forward that read the lane only once it ran drained the next door's, never exited when its own closed, and
// a reload waiting for that exit (closeHeldSessionTurns) waited until shutdown.
func TestForward_DrainsTheLaneItsSessionHadAtItsAttach(t *testing.T) {
	t.Parallel()
	h, cs, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	t.Cleanup(br.end)
	loadedChat(t, cs, "c1")
	swapped := make(chan struct{})
	if _, err := h.coord.goForward(t.Context(), "c1", lateLane{fakeBridge: br, swapped: swapped}, h.coord.turns.gates.stamp()); err != nil {
		t.Fatalf("Setup: goForward: %v", err)
	}
	exit := h.coord.turns.forwardExit("c1")

	br.end()
	br.reopen()
	close(swapped)

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if !awaitForwardExit(ctx, exit) {
		t.Fatal("the forward did not exit within 2 s of its session's lane closing: it drains a lane the handle got later")
	}
}
