package agent

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
)

// Command runs one chat command for a program (command.Dispatcher.FromProgram).
func (rt *Runtime) Command(ctx context.Context, cmd *marotte.ClientCommand) (any, error) {
	return rt.dispatcher.FromProgram(ctx, cmd)
}

// AdmitUnlessDraining serves next until Shutdown begins, which then waits for what next still answers.
func (rt *Runtime) AdmitUnlessDraining(next http.Handler) http.Handler {
	return rt.lifecycle.admitUnlessDraining(next)
}

// askRecheck is how often AwaitRest looks for a question: an ask is not part of the chat's life, so it wakes nobody who
// waits for that.
const askRecheck = time.Second

// AwaitRest waits until chatID runs nothing and nothing in it starts by itself, until its turn waits on an answer, or
// until ctx ends or marotte stops. It reports how the chat stands then.
func (rt *Runtime) AwaitRest(ctx context.Context, chatID marotte.ChatID) (working, asking bool) {
	tick := time.NewTicker(askRecheck)
	defer tick.Stop()
	for {
		working, changed := rt.coord.turns.working(chatID)
		if asking = rt.bus.HasPendingAsk(chatID, command.ScopeChatSession); asking || !working {
			return working, asking
		}
		select {
		case <-changed:
		case <-tick.C:
		case <-rt.lifecycle.done:
			return working, false
		case <-ctx.Done():
			return working, false
		}
	}
}

// working reports whether chatID runs something or holds an entry that starts by itself, and a channel closed at the
// next change. A paused or held row waits for a person, so it is rest.
func (r *turnRegistry) working(chatID marotte.ChatID) (busy bool, changed <-chan struct{}) {
	lc, ok := r.lookup(chatID)
	if !ok {
		return false, nil
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	busy = !lc.ended && (lc.liveLockedState() || slices.ContainsFunc(lc.run.project(), func(e marotte.RunEntry) bool {
		return e.State != marotte.RunPaused && e.State != marotte.RunHeld
	}))
	return busy, lc.changed
}
