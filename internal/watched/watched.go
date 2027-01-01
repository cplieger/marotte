// Package watched lets a loop show that it still turns, so /healthz can name one that hangs. Whoever starts the loop puts
// its health.Loop into the context; without one everything here does nothing.
package watched

import (
	"context"
	"time"

	"github.com/cplieger/go/health/v2"
)

type key struct{}

// With gives the loop that runs on the answer to lp.
func With(ctx context.Context, lp *health.Loop) context.Context {
	return context.WithValue(ctx, key{}, lp)
}

// Turned says that the loop of ctx has just turned. It comes after each round, and after each wake by Tick.
func Turned(ctx context.Context) {
	if lp, _ := ctx.Value(key{}).(*health.Loop); lp != nil {
		lp.Beat()
	}
}

// Tick wakes a loop that waits for something, so that it can say that it turns. Without a watcher it never does.
func Tick(ctx context.Context) <-chan time.Time {
	if lp, _ := ctx.Value(key{}).(*health.Loop); lp != nil {
		return lp.C()
	}
	return nil
}
