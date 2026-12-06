package composition

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/runlease"
)

// attachRemovals opens the storage authority on the config dir and KIRO_HOME and attaches it, with the removal
// journal, to the reaper, then settles every removal a previous process left open, before the first retention pass.
// It holds only when this process claimed both roots in full; any failure leaves the reaper unattached, which
// removes nothing and says so. holds is kirosession.AttachOptions.Holds. stop ends the beats and closes what was
// opened; a second call does nothing.
func attachRemovals(ctx context.Context, roots *heldRoots, configDir, kiroHome string, r *kirosession.Reaper,
	leases *runlease.Store, holds func() ([]string, error),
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
	opts := kirosession.AttachOptions{Refs: r.RunNamesParent, Holds: holds}
	if leases != nil {
		opts.ReleaseLease = func(workflowID string, startedAt time.Time) error {
			return leases.ReleaseIf(context.WithoutCancel(ctx), workflowID, startedAt)
		}
		opts.LeaseStart = func(workflowID string) (time.Time, bool) {
			l, ok := leases.Get(workflowID)
			return l.StartedAt, ok
		}
	}
	if err := r.Attach(a, opts); err != nil {
		slog.Warn("run retention: the removal record could not be opened; removing nothing", "error", err)
		a.Close()
		return func() {}
	}
	settleAtBoot(r)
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

// chatHolds answers the session ids every chat's chain names from a fresh scan of chats, refusing a partial one.
func chatHolds(ctx context.Context, chats *chat.Store) func() ([]string, error) {
	return func() ([]string, error) {
		scan := chats.SessionOwners(ctx)
		return scan.Holds()
	}
}

// settleAtBoot works the removals a previous process left open; what it cannot finish stays open for the next pass.
func settleAtBoot(r *kirosession.Reaper) {
	rep, err := r.Settle()
	if err != nil {
		slog.Warn("run retention: the open removals could not be settled at boot; the next pass retries", "error", err)
		return
	}
	if rep.Closed > 0 || rep.Failures > 0 {
		slog.Info("run retention: open removals settled at boot", "closed", rep.Closed, "failures", rep.Failures)
	}
}
