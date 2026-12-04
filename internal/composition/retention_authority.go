package composition

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/runlease"
)

// attachRemovals opens the storage authority on the config dir and KIRO_HOME and attaches it, with the removal
// journal, to the reaper. It holds only when this process claimed both roots in full; any failure leaves the reaper
// unattached, which removes nothing and says so. stop ends the beats and closes what was opened; a second call does
// nothing.
func attachRemovals(ctx context.Context, roots *heldRoots, configDir, kiroHome string, r *kirosession.Reaper,
	leases *runlease.Store,
) (stop func()) {
	_, cfgHeld := roots.full[roleConfigDir]
	_, homeHeld := roots.full[roleKiroHome]
	a, err := kirosession.OpenAuthority(kirosession.AuthorityConfig{
		ConfigDir: configDir, KiroHome: kiroHome, Claimed: cfgHeld && homeHeld,
	})
	if err != nil {
		slog.Warn("run retention: the storage authority could not be opened; removing nothing", "error", err)
		return func() {}
	}
	opts := kirosession.AttachOptions{Refs: r.RunNamesParent}
	if leases != nil {
		opts.ReleaseLease = func(workflowID string, startedAt time.Time) error {
			return leases.ReleaseIf(context.WithoutCancel(ctx), workflowID, startedAt)
		}
	}
	if err := r.Attach(a, opts); err != nil {
		slog.Warn("run retention: the removal record could not be opened; removing nothing", "error", err)
		a.Close()
		return func() {}
	}
	stopBeats := runBackground(ctx, "retention beats", func(bctx context.Context) {
		if err := a.Beats().Run(bctx); err != nil && bctx.Err() == nil {
			slog.Warn("run retention: this process's beats stopped; removing nothing until a restart", "error", err)
		}
	})
	return sync.OnceFunc(func() {
		stopBeats()
		r.Detach()
		a.Close()
	})
}
