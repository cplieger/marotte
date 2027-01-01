package forges

import (
	"context"
	"errors"
	"github.com/cplieger/marotte/internal/watched"
	"log/slog"
	"time"
)

// keeperInterval is how often the keeper starts a pass.
const keeperInterval = time.Minute

// Keeper is the one automatic checker: each pass reads the rows again while they cannot be used, connects and checks every
// usable connection in id order (which renews a due token and saves a moved rotation cursor), and restores git's helper
// registration.
type Keeper struct {
	manager *Manager
	every   time.Duration
}

// NewKeeper builds the keeper of m's connections.
func NewKeeper(m *Manager) *Keeper {
	return &Keeper{manager: m, every: keeperInterval}
}

// Run makes one pass at once and one every minute after, and returns when ctx
// ends. A pass longer than the interval is followed by the next at once.
func (k *Keeper) Run(ctx context.Context) {
	tick := time.NewTicker(k.every)
	defer tick.Stop()
	for {
		k.pass(ctx)
		watched.Turned(ctx)
		for waits := true; waits; {
			select {
			case <-ctx.Done():
				return
			case <-watched.Tick(ctx):
				watched.Turned(ctx)
			case <-tick.C:
				waits = false
			}
		}
	}
}

func (k *Keeper) pass(ctx context.Context) {
	m := k.manager
	start := time.Now()
	m.mu.RLock()
	total, unread := len(m.conns), m.health != ""
	m.mu.RUnlock()
	slog.Info("forges: keeper pass started", "connections", total)
	if unread {
		_ = m.Reload(ctx) // it has said why
	}
	checked, changed := 0, 0
	for _, id := range m.toCheck() {
		if ctx.Err() != nil {
			break
		}
		moved, err := m.check(ctx, id, checkBudget)
		if !errors.Is(err, errCheckBusy) && ctx.Err() == nil {
			checked++
		}
		if moved {
			changed++
		}
	}
	m.reconcileGit(ctx)
	var hits, misses, saved int
	var bytes int64
	hs := m.readers()
	for i := range hs {
		rc := hs[i].core.BudgetState().ReadCache
		hits, misses, saved, bytes = hits+rc.Hits, misses+rc.Misses, saved+rc.Saved, bytes+rc.Bytes
	}
	slog.Info("forges: keeper pass done", "connections", total, "checked", checked, "changed", changed,
		"duration", time.Since(start), "hits", hits, "misses", misses, "saved", saved, "bytes", bytes)
}
