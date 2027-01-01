package composition

import (
	"context"
	"time"

	"github.com/cplieger/marotte/internal/agent"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/chat/archive"
	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
)

// retentionStores is what the deletion by age reads beside the chat store and the runtime.
type retentionStores struct {
	reaper *kirosession.Reaper
	clock  *ageClock
	// removes is removesIn's answer: without it no run goes by age.
	removes bool
}

// byAge reports whether a workflow may go by its age now.
func (s *retentionStores) byAge(ctx context.Context) bool {
	return s.removes && !s.clock.waits(ctx, time.Now())
}

func (s *retentionStores) prunesStepLogs(set *settings.Store) func(context.Context) bool {
	return func(ctx context.Context) bool { return s.byAge(ctx) && set.PrunesStepLogs(ctx) }
}

// backups is settings.Store.Backups, with none to go while the clock waits: a machine that slept has used up the day to
// think again.
func (s *retentionStores) backups(set *settings.Store) func(context.Context) (hour, nightly, byHand int) {
	return func(ctx context.Context) (hour, nightly, byHand int) {
		hour, nightly, byHand = set.Backups(ctx)
		if s.clock.waits(ctx, time.Now()) {
			nightly, byHand = allOf(nightly), allOf(byHand)
		}
		return hour, nightly, byHand
	}
}

// allOf is n backups of which none may go. 0 stays: none is made then.
func allOf(n int) int {
	if n == 0 {
		return 0
	}
	return settings.AllBackups
}

// wireRetention builds the retention scheduler with every hook it runs with.
func wireRetention(appCtx context.Context, set *settings.Store, chatStore *chat.Store, h *agent.Runtime, stores *retentionStores) *archive.PurgeScheduler {
	runs := func(ctx context.Context) agent.RunRetention {
		if !stores.byAge(ctx) {
			return agent.RunRetention{}
		}
		return runRetention(ctx, set)
	}
	sched := archive.NewPurgeScheduler(&archive.Config{
		Chats: chatStore,
		Retention: func() time.Duration {
			if stores.clock.waits(appCtx, time.Now()) {
				return 0
			}
			return chatRetention(appCtx, set)
		},
		Unfinished: stores.reaper.UnfinishedParents,
		Delete:     unlessDraining(h.HoldUnlessDraining, h.Membership().DeleteByAge),
		SidePasses: []func(context.Context) archive.PurgeResult{
			func(pctx context.Context) archive.PurgeResult {
				return purgeResult(h.PurgeFinishedRuns(pctx, runs(pctx)))
			},
			func(pctx context.Context) archive.PurgeResult {
				return purgeResult(h.SweepOrphanRunLogs(pctx, runs(pctx)))
			},
			func(pctx context.Context) archive.PurgeResult {
				h.NameLeases(pctx)
				return archive.PurgeResult{}
			},
		},
	})
	h.Membership().SetRetentionWake(sched.Trigger)
	return sched
}

// deleteByAge is archive.Config.Delete's shape.
type deleteByAge = func(ctx context.Context, chatID marotte.ChatID, record marotte.RecordID, cutoff time.Time) (bool, error)

// unlessDraining runs each deletion held on the runtime's in-flight wait (hold), since the purge scheduler outlives the
// runtime's Shutdown, and deletes nothing once Shutdown began.
func unlessDraining(hold func() (release func(), ok bool), del deleteByAge) deleteByAge {
	return func(ctx context.Context, chatID marotte.ChatID, record marotte.RecordID, cutoff time.Time) (bool, error) {
		release, ok := hold()
		if !ok {
			return false, nil
		}
		defer release()
		return del(ctx, chatID, record, cutoff)
	}
}

func purgeResult(r agent.RunPurgeResult) archive.PurgeResult {
	return archive.PurgeResult{NextDeadline: r.NextDeadline, Purged: r.Purged, Kept: r.Kept, Errors: r.Errors}
}
