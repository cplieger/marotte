package composition

import (
	"context"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

func TestUnlessDraining_ShutdownWaitsForADeletionUnderway(t *testing.T) {
	h := testRuntime(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	del := unlessDraining(h.HoldUnlessDraining, func(context.Context, marotte.ChatID, marotte.RecordID, time.Time) (bool, error) {
		close(entered)
		<-release
		return true, nil
	})
	purged := make(chan struct{})
	go func() {
		defer close(purged)
		_, _ = del(context.Background(), "c1", "r-1", time.Now())
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("the deletion never ran")
	}

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		if err := h.Shutdown(context.Background()); err != nil {
			t.Errorf("runtime shutdown: %v", err)
		}
	}()
	select {
	case <-stopped:
		t.Error("Shutdown returned while the deletion was still running")
	case <-time.After(200 * time.Millisecond):
	}

	close(release)
	<-purged
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("Shutdown did not return once the deletion finished")
	}
}

func TestUnlessDraining_DeletesNothingOnceShutdownBegan(t *testing.T) {
	h := testRuntime(t)
	if err := h.Shutdown(context.Background()); err != nil {
		t.Fatalf("runtime shutdown: %v", err)
	}
	ran := false
	del := unlessDraining(h.HoldUnlessDraining, func(context.Context, marotte.ChatID, marotte.RecordID, time.Time) (bool, error) {
		ran = true
		return true, nil
	})

	if gone, err := del(context.Background(), "c1", "r-1", time.Now()); gone || err != nil || ran {
		t.Errorf("a deletion after Shutdown began = %v, %v (ran %v), want it left to the next start", gone, err, ran)
	}
}
