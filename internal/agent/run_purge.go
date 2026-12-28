package agent

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/obs"
)

// RunRetention is how the retention side passes treat runs and run logs, read from chat_retention_days.
type RunRetention struct {
	Window  time.Duration
	Enabled bool // false under Keep forever and for a config.json that cannot be read
}

// RunPurgeResult reports one retention side pass over runs or run logs; NextDeadline is when the earliest keep that
// lapses by itself (a run's age, a retry in flight) lapses, or the next pass's turn for work it deferred, zero for
// none.
type RunPurgeResult struct {
	NextDeadline time.Time
	Purged       int
	Kept         int
	Errors       int
}

// keep counts a kept item and folds the instant its keep lapses by itself, zero for never, into NextDeadline.
func (res *RunPurgeResult) keep(until time.Time) {
	res.Kept++
	res.wakeAt(until)
}

// wakeAt folds at, zero for none, into NextDeadline.
func (res *RunPurgeResult) wakeAt(at time.Time) {
	if !at.IsZero() && (res.NextDeadline.IsZero() || at.Before(res.NextDeadline)) {
		res.NextDeadline = at
	}
}

// runSettle is how long after its end a finished run stays whatever the window: the "soon after it ends" of Days
// kept 0, so a run someone watched finish can still be opened from its notice.
const runSettle = 10 * time.Minute

// runBusyRetry is when a run kiro-cli has not let go of is tried again.
const runBusyRetry = time.Minute

// finishAfter is when the pass comes that deletes the steps of a run just removed, a little past the rest they have
// (kirosession's movedRest).
const finishAfter = 15 * time.Second

// runPurgeFailBackoff is how long a run whose removal failed waits before retention tries it again, so one failing
// removal cannot fill every pass's log.
const runPurgeFailBackoff = time.Hour

// ReattributeRuns is Runs.reattributeRuns, a retention side pass.
func (rt *Runtime) ReattributeRuns(ctx context.Context) { rt.runs.reattributeRuns(ctx) }

// PurgeFinishedRuns removes on disk, oldest end first, every finished run whose end is more than
// max(p.Window, runSettle) past, whatever its chat, unless a tab shows it, marotte leases it, a retry is in flight or
// its launching chat is in teardown. It reads kiro-cli's run states from disk, so it runs whether the engine is up,
// slow or down. Nothing is removed while a chat file or the tab arrangement cannot be read. With p not Enabled it only
// deletes the steps of runs removed before.
func (rt *Runtime) PurgeFinishedRuns(ctx context.Context, p RunRetention) RunPurgeResult {
	rs := rt.runs
	if rs.store == nil {
		return RunPurgeResult{}
	}
	// The purge scheduler outlives Shutdown; once draining, the next boot's pass removes.
	release, ok := rt.lifecycle.enterUnlessDraining()
	if !ok {
		return RunPurgeResult{}
	}
	defer release()
	start := time.Now()
	rs.retries.sweep(start)
	scan := rt.chatStore.SessionOwners(ctx)
	if !scan.Complete {
		slog.Warn("run retention: a chat file could not be read, removing nothing this pass")
		return RunPurgeResult{Errors: 1}
	}
	window := max(p.Window, runSettle)
	pass := runRetentionPass{cutoff: start.Add(-window), scan: scan}
	done, err := rs.store.Finish(chatHeld(scan))
	if err != nil {
		slog.Warn("run retention: an earlier removal could not be finished", "error", err)
		obs.RetentionRemovalFailed(1)
		pass.res.Errors++
	}
	if done.Entries > 0 {
		slog.Info("run retention: finished earlier removals", "finished", done.Entries)
	}
	pass.res.wakeAt(done.Next)
	if !p.Enabled {
		return pass.res
	}
	runs, err := rs.store.FinishedRuns()
	if err != nil {
		slog.Warn("run retention: the run states on disk could not be read, removing nothing this pass", "error", err)
		return RunPurgeResult{Errors: 1}
	}
	slog.Info("run retention: pass started", "finished_runs", len(runs), "window", p.Window)
	for i := range runs {
		s := &runs[i]
		if !s.EndedAt.Before(pass.cutoff) {
			// Oldest end first, so every later run waits longer.
			pass.res.wakeAt(s.EndedAt.Add(window))
			break
		}
		if ctx.Err() != nil {
			// The scheduler's budget ended the pass; the rest is due at once.
			pass.res.wakeAt(time.Now())
			break
		}
		rt.retainStep(ctx, &pass, s.WorkflowID)
	}
	pass.report(time.Since(start), p.Window)
	return pass.res
}

// runRetentionPass is one PurgeFinishedRuns pass's state across its candidates.
type runRetentionPass struct {
	cutoff      time.Time
	unreadAside string
	scan        chat.OwnerScan
	res         RunPurgeResult
	steps       int
}

// retainStep removes one finished run read from disk unless something keeps it.
func (rt *Runtime) retainStep(ctx context.Context, pass *runRetentionPass, workflowID string) {
	rs := rt.runs
	if failedAt, ok := rs.purgeFailed.recent(workflowID, time.Now()); ok {
		slog.Warn("run retention: a run's removal failed recently, trying the next one",
			"workflow_id", workflowID, "failed_at", failedAt)
		pass.res.keep(failedAt.Add(runPurgeFailBackoff))
		return
	}
	rem, kept, err := rt.removeHeld(ctx, workflowID, kirosession.RemoveOptions{Before: pass.cutoff}, rs.removeRun)
	if unread, ok := errors.AsType[*command.ArrangementUnreadError](kept.refused); ok {
		pass.unreadAside = unread.Aside
	}
	switch {
	case err == nil:
		rs.purgeFailed.clear(workflowID)
		pass.res.Purged++
		pass.steps += rem.Steps
		pass.res.wakeAt(time.Now().Add(finishAfter))
		logRemoved(&rem, viaRetention, len(pass.scan.Owners.Of(rem.State.ParentSessionID)) > 0)
	case errors.Is(err, kirosession.ErrRunAbsent):
	case errors.Is(err, kirosession.ErrRunKept):
		slog.Info("run retention: keeping a run", "workflow_id", workflowID, "why", err)
		pass.res.keep(kept.until)
	case isCtxErr(err):
		// The scheduler's budget ended the pass while this run waited for its hold; it is due at once.
		pass.res.wakeAt(time.Now())
	case errors.Is(err, kirosession.ErrRunBusy), errors.Is(err, errRunDeleting):
		pass.res.keep(time.Now().Add(runBusyRetry))
	default:
		pass.res.Errors++
		obs.RetentionRemovalFailed(1)
		rs.purgeFailed.record(workflowID, time.Now())
		slog.Warn("run retention: removal failed", "workflow_id", workflowID, "error", err)
	}
}

func (pass *runRetentionPass) report(took, window time.Duration) {
	if pass.unreadAside != "" {
		slog.Warn("run retention: the tab arrangement was unreadable, removing no run", "aside", pass.unreadAside)
	}
	res := pass.res
	level := slog.LevelInfo
	if res.Errors > 0 {
		level = slog.LevelWarn
	}
	slog.Log(context.Background(), level, "run retention: pass complete", "runs_removed", res.Purged,
		"step_sessions_removed", pass.steps, "kept", res.Kept, "errors", res.Errors, "took", took, "window", window)
}

// heldByChats is kirosession.RemoveOptions.Held: what the chats hold at the moment it is asked, nil when one cannot be
// read.
func (rs *Runs) heldByChats(ctx context.Context) func() map[string]struct{} {
	return func() map[string]struct{} {
		scan := rs.chats.SessionOwners(ctx)
		if !scan.Complete {
			slog.Warn("step-log prune: a chat file could not be read, so no step log goes")
			return nil
		}
		return chatHeld(scan)
	}
}

// chatHeld is every session id a chat's chain names in scan.
func chatHeld(scan chat.OwnerScan) map[string]struct{} {
	held := make(map[string]struct{}, len(scan.Owners))
	for id := range scan.Owners {
		held[id] = struct{}{}
	}
	return held
}

// keptBy is what removeHeld's keep set found: until is when a keep lapses by itself, refused the membership's refusal.
type keptBy struct {
	until   time.Time
	refused error
}

// removeHeld runs remove on a finished run under the run's delete hold and with retention's keep set, so nothing marotte
// admits slips between the decision and the removal: a retry in flight, marotte's lease row, then AdmitRunPurge, whose
// admission lasts until the removal returns.
func (rt *Runtime) removeHeld(
	ctx context.Context, workflowID string, o kirosession.RemoveOptions,
	remove func(context.Context, string, kirosession.RemoveOptions) (kirosession.Removed, error),
) (rem kirosession.Removed, kept keptBy, err error) {
	rs := rt.runs
	d, err := rs.life.beginDelete(ctx, workflowID)
	if err != nil {
		return kirosession.Removed{}, keptBy{}, err
	}
	defer d.settle()
	var done func()
	defer func() {
		if done != nil {
			done()
		}
	}()
	o.Keep = func(s kirosession.RunState) string {
		if until, ok := rs.retries.inFlight(workflowID, s.EndedAt, time.Now()); ok {
			kept.until = until
			return "a retry marotte sent has not shown taking effect"
		}
		if why := rs.leaseKeeps(workflowID); why != "" {
			return why
		}
		admitted, refused := rt.admitRunPurge(ctx, workflowID, s.ParentSessionID)
		if refused != nil {
			kept.refused = refused
			return refused.Error()
		}
		done = admitted
		return ""
	}
	rem, err = remove(ctx, workflowID, o)
	return rem, kept, err
}

// removeRun removes the run on disk between its other verbs, and tears a run removed or already gone down.
func (rs *Runs) removeRun(ctx context.Context, workflowID string, o kirosession.RemoveOptions) (rem kirosession.Removed, err error) {
	gone := false
	rs.stopSerialized(ctx, workflowID, func(context.Context) bool {
		rem, err = rs.store.Remove(workflowID, o)
		gone = err == nil || errors.Is(err, kirosession.ErrRunAbsent)
		return gone
	})
	if gone {
		rs.teardownDeleted(ctx, workflowID)
	}
	return rem, err
}

// leaseKeeps answers why marotte's lease store keeps a run, "" when it does not: a lease row means marotte still
// treats the run as live, and an unread runs.json keeps every run.
func (rs *Runs) leaseKeeps(workflowID string) string {
	st := rs.leaseStore()
	if aside := st.Unread(); aside != "" {
		return "the run leases could not be read (" + aside + ")"
	}
	if _, held := st.Get(workflowID); held {
		return "marotte holds a lease on it"
	}
	return ""
}

func (rt *Runtime) admitRunPurge(ctx context.Context, workflowID, parentSessionID string) (done func(), refused error) {
	if rt.membership == nil {
		return func() {}, nil
	}
	return rt.membership.AdmitRunPurge(ctx, workflowID, parentSessionID)
}

// Why a run was removed, for its log line and the removal counters.
const (
	viaRetention  = "retention"
	viaDelete     = "delete"
	viaChatDelete = "chat_delete"
	viaStop       = "stop"
)

// logRemoved logs and counts one run kirosession removed, by via.
func logRemoved(rem *kirosession.Removed, via string, chatOwned bool) {
	reason := obs.RetentionDelete
	if via == viaRetention {
		reason = obs.RetentionAge
	}
	obs.RetentionRemoved(obs.RetentionKindRun, reason, 1)
	obs.RetentionRemoved(obs.RetentionKindStepSession, reason, rem.Steps)
	slog.Info("run retention: removed a finished run", "workflow_id", rem.State.WorkflowID, "status", rem.State.Status,
		"ended_at", rem.State.EndedAt, "step_sessions", rem.Steps, "chat_owned", chatOwned, "via", via)
}

// retryInFlightBound is how long a retry marotte sent keeps its run from the purge while KAS shows no sign of it.
// KAS loads the run from disk before it marks it running, under no deadline marotte knows, so the bound sits far past
// retryTimeout: holding a finished run's removal that long costs at most one purge pass.
const retryInFlightBound = 10 * time.Minute

// retryMarks holds, per run, when marotte last sent it a retry KAS has not shown taking effect: the purge's "retry in
// flight". Only the purge reads it, so quiescence and the interrupted snapshot never see it. A mark is dropped only by
// the run's later end, the bound or the run ceasing to exist (clear): KAS emits a retry's run_start before it records
// the start, so a frame proves nothing, and a mark is per run, so a refused attempt says nothing of an earlier one KAS
// may still be running (its just-claimed refusal means one is). The zero value is ready.
type retryMarks struct {
	at map[string]time.Time
	mu sync.Mutex
}

// mark records a retry of workflowID about to be sent at now.
func (m *retryMarks) mark(workflowID string, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.at == nil {
		m.at = map[string]time.Time{}
	}
	m.at[workflowID] = now
}

// clear drops workflowID's mark: the run is gone.
func (m *retryMarks) clear(workflowID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.at, workflowID)
}

// sweep drops every mark retryInFlightBound has passed at now, so a run the purge never judges keeps none.
func (m *retryMarks) sweep(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for wf, at := range m.at {
		if !now.Before(at.Add(retryInFlightBound)) {
			delete(m.at, wf)
		}
	}
}

// inFlight reports workflowID's mark, with when it lapses, while it is younger than retryInFlightBound at now and the
// run's end is before it: a retry that took effect ends the run anew.
func (m *retryMarks) inFlight(workflowID string, end, now time.Time) (until time.Time, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	at, ok := m.at[workflowID]
	until = at.Add(retryInFlightBound)
	if !ok || !end.Before(at) || !now.Before(until) {
		return time.Time{}, false
	}
	return until, true
}

// purgeFailures holds when each run's last retention removal failed, until it succeeds or runPurgeFailBackoff lapses.
// The zero value is ready.
type purgeFailures struct {
	at map[string]time.Time
	mu sync.Mutex
}

func (f *purgeFailures) record(workflowID string, now time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.at == nil {
		f.at = map[string]time.Time{}
	}
	f.at[workflowID] = now
}

func (f *purgeFailures) clear(workflowID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.at, workflowID)
}

// recent reports when workflowID's removal last failed, while that is within runPurgeFailBackoff of now; a lapsed
// failure is dropped.
func (f *purgeFailures) recent(workflowID string, now time.Time) (failedAt time.Time, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	failedAt, ok = f.at[workflowID]
	if ok && !now.Before(failedAt.Add(runPurgeFailBackoff)) {
		delete(f.at, workflowID)
		return time.Time{}, false
	}
	return failedAt, ok
}
