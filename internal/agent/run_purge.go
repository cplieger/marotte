package agent

import (
	"context"
	"errors"
	"log/slog"
	"slices"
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
// kept 0, so a run someone watched finish can still be opened from its notice, and the bound on kiro-cli's checkpoint
// settlement, after which an unsettled cleanup no longer keeps the run (kirosession.RemoveOptions.SettleBound).
const runSettle = 10 * time.Minute

// runOwnedRetry is when a run kiro-cli has not let go of, or re-created during its removal, is tried again.
const runOwnedRetry = time.Minute

// runPurgeFailBackoff is how long a run whose removal failed waits before retention tries it again, so one failing
// removal cannot fill every pass's log.
const runPurgeFailBackoff = time.Hour

// ReattributeRuns is Runs.reattributeRuns, a retention side pass.
func (rt *Runtime) ReattributeRuns(ctx context.Context) { rt.runs.reattributeRuns(ctx) }

// PurgeFinishedRuns removes on disk, oldest end first, every finished run whose end is more than
// max(p.Window, runSettle) past, whatever its chat, unless a tab shows it, marotte leases it, a retry is in flight or
// its launching chat is in teardown. It reads kiro-cli's run states from disk, so it runs whether the engine is up,
// slow or down. Nothing is removed while a chat file or the tab arrangement cannot be read. With p not Enabled it only
// finishes interrupted removals.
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
	// Before the Keep forever return: a person's or a chat's delete interrupted mid-removal is finished whatever the
	// setting.
	trashed, trashFailures := rt.finishRemovals()
	if !p.Enabled {
		return RunPurgeResult{Errors: trashFailures}
	}
	window := max(p.Window, runSettle)
	cutoff := start.Add(-window)
	cands, err := rs.store.RunCandidates(cutoff)
	if err != nil {
		slog.Warn("run retention: the run states on disk could not be listed, removing nothing this pass", "error", err)
		return RunPurgeResult{Errors: 1 + trashFailures}
	}
	// After the listing, so a chat created between the reads holds its sessions.
	scan := rt.chatStore.SessionOwners(ctx)
	if !scan.Complete {
		slog.Warn("run retention: a chat file could not be read, removing nothing this pass")
		return RunPurgeResult{Errors: 1 + trashFailures}
	}
	slog.Info("run retention: pass started", "runs_on_disk", len(cands.Runs)+len(cands.Skipped),
		"candidates", len(cands.Runs), "window", p.Window, "trash_finished", trashed)
	if bad := slices.Concat(cands.Unreadable, cands.Corrupt); len(bad) > 0 {
		slog.Warn("run retention: run states that could not be read or decoded are kept", "paths", bad)
	}
	pass := runRetentionPass{cutoff: cutoff, scan: scan, held: chatHeld(scan)}
	pass.res.Errors = trashFailures
	pass.res.wakeAt(rs.skipped.unmovedDue(cands.Skipped, window))
	for _, s := range oldestFinishedFirst(cands.Runs) {
		if ctx.Err() != nil {
			// The scheduler's budget ended the pass; the rest is due at once.
			pass.res.wakeAt(time.Now())
			break
		}
		rt.retainStep(ctx, &pass, s)
	}
	pass.report(time.Since(start), p.Window)
	return pass.res
}

// finishRemovals settles every open removal record, counting what it could not finish; a record that cannot be
// read or worked is one failure.
func (rt *Runtime) finishRemovals() (closed, failures int) {
	rep, err := rt.runs.store.Settle()
	failures = rep.Failures
	if err != nil {
		slog.Warn("run retention: the removal record could not be worked", "error", err)
		failures++
	}
	obs.RetentionRemovalFailed(failures)
	return rep.Closed, failures
}

// runRetentionPass is one PurgeFinishedRuns pass's state across its candidates.
type runRetentionPass struct {
	cutoff      time.Time
	held        map[string]struct{}
	unreadAside string
	scan        chat.OwnerScan
	res         RunPurgeResult
	steps       int
}

// retainStep judges one finished run read from disk and removes it unless something keeps it.
func (rt *Runtime) retainStep(ctx context.Context, pass *runRetentionPass, s *kirosession.RunState) {
	rs := rt.runs
	now := time.Now()
	if why, until := rs.purgeKeep(s.WorkflowID, s.EndedAt, pass.cutoff, now); why != "" {
		pass.res.keep(until)
		return
	}
	if failedAt, ok := rs.purgeFailed.recent(s.WorkflowID, now); ok {
		slog.Warn("run retention: a run's removal failed recently, trying the next one",
			"workflow_id", s.WorkflowID, "failed_at", failedAt)
		pass.res.keep(failedAt.Add(runPurgeFailBackoff))
		return
	}
	rem, refused, err := rt.removeHeld(ctx, s.WorkflowID, pass.cutoff, pass.held)
	if unread, ok := errors.AsType[*command.ArrangementUnreadError](refused); ok {
		pass.unreadAside = unread.Aside
	}
	pass.settle(rs, s.WorkflowID, &rem, err)
}

// settle counts one removal's answer, per kirosession's sentinels.
func (pass *runRetentionPass) settle(rs *Runs, workflowID string, rem *kirosession.RunRemoval, err error) {
	switch {
	case err == nil:
		rs.purgeFailed.clear(workflowID)
		pass.res.Purged++
		pass.steps += rem.Steps
		pass.res.Errors += rem.StepFailures
		logRemoved(rem, viaRetention, len(pass.scan.Owners.Of(rem.State.ParentSessionID)) > 0)
	case runGoneBy(err):
	case errors.Is(err, kirosession.ErrRunNotFinished):
		slog.Info("run retention: a listed run is no longer finished", "workflow_id", workflowID, "error", err)
		pass.res.keep(time.Time{})
	case errors.Is(err, kirosession.ErrRunKept):
		kept, _ := errors.AsType[*kirosession.KeptError](err)
		slog.Info("run retention: keeping a run", "workflow_id", workflowID, "why", kept.Why)
		pass.res.keep(kept.Until)
	case isCtxErr(err):
		// The scheduler's budget ended the pass while this run waited for its hold; it is due at once.
		pass.res.wakeAt(time.Now())
	case removalWaitable(err), errors.Is(err, errRunDeleting):
		pass.res.keep(time.Now().Add(runOwnedRetry))
	default:
		pass.res.Errors++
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

// chatHeld is every session id a chat's chain names in scan.
func chatHeld(scan chat.OwnerScan) map[string]struct{} {
	held := make(map[string]struct{}, len(scan.Owners))
	for id := range scan.Owners {
		held[id] = struct{}{}
	}
	return held
}

// oldestFinishedFirst is the finished runs of states, oldest end first.
func oldestFinishedFirst(states []kirosession.RunState) []*kirosession.RunState {
	var out []*kirosession.RunState
	for i := range states {
		if s := &states[i]; kirosession.FinishedStatus(s.Status) {
			out = append(out, s)
		}
	}
	slices.SortStableFunc(out, func(a, b *kirosession.RunState) int { return a.EndedAt.Compare(b.EndedAt) })
	return out
}

// skippedStates holds the mtime of each run state file the last pass skipped as written since its cutoff. A file
// whose mtime did not move between two passes is not being written (kiro-cli rewrites a running state every second),
// so its due time can arm the next pass, and a live run arms nothing. The zero value is ready.
type skippedStates struct {
	at map[string]time.Time
	mu sync.Mutex
}

// unmovedDue records skipped and answers the earliest due time, mtime plus window, of a file whose mtime is the same
// as at the previous pass; zero for none.
func (s *skippedStates) unmovedDue(skipped map[string]time.Time, window time.Duration) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	var due time.Time
	for id, mt := range skipped {
		if prev, ok := s.at[id]; ok && prev.Equal(mt) {
			if d := mt.Add(window); due.IsZero() || d.Before(due) {
				due = d
			}
		}
	}
	s.at = skipped
	return due
}

// purgeKeep is retention's age and retry rule: a finished run may go once it ended before cutoff and no retry is in
// flight. It answers why the run is kept, "" for removable, and when that reason lapses by itself, zero for never.
func (rs *Runs) purgeKeep(workflowID string, ended, cutoff, now time.Time) (why string, until time.Time) {
	if !ended.Before(cutoff) {
		return "it ended within the retention window", ended.Add(now.Sub(cutoff))
	}
	if until, ok := rs.retries.inFlight(workflowID, ended, now); ok {
		return "a retry marotte sent has not shown taking effect", until
	}
	return "", time.Time{}
}

// purgeAdmission is what keepFor's admission left: done ends it, refused is why it was refused.
type purgeAdmission struct {
	done    func()
	refused error
}

func (a *purgeAdmission) end() {
	if a.done != nil {
		a.done()
	}
}

// keepFor is retention's one keep set, run by kirosession on the fresh state under the run's delete hold and
// kiro-cli's run.claim, so nothing marotte admits slips between the decision and the removal: purgeKeep at cutoff,
// marotte's lease row, then AdmitRunPurge, whose admission adm holds until the removal returns.
func (rt *Runtime) keepFor(ctx context.Context, cutoff time.Time, adm *purgeAdmission) func(kirosession.RunState) (string, time.Time) {
	rs := rt.runs
	return func(s kirosession.RunState) (string, time.Time) {
		rs.retries.dropOvertaken(s.WorkflowID, s.EndedAt)
		if why, until := rs.purgeKeep(s.WorkflowID, s.EndedAt, cutoff, time.Now()); why != "" {
			return why, until
		}
		if why := rs.leaseKeeps(s.WorkflowID); why != "" {
			return why, time.Time{}
		}
		done, refused := rt.admitRunPurge(ctx, s.WorkflowID, s.ParentSessionID)
		if refused != nil {
			adm.refused = refused
			return refused.Error(), time.Time{}
		}
		adm.done = done
		return "", time.Time{}
	}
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

// removeHeld removes one finished run that ended before cutoff, on disk, under its delete hold, with keepFor's keep
// set; a run removed or already gone is torn down. refused is the admission's refusal when one kept the run.
func (rt *Runtime) removeHeld(
	ctx context.Context, workflowID string, cutoff time.Time, held map[string]struct{},
) (rem kirosession.RunRemoval, refused, err error) {
	rs := rt.runs
	d, err := rs.life.beginDelete(ctx, workflowID)
	if err != nil {
		return kirosession.RunRemoval{}, nil, err
	}
	defer d.settle()
	var adm purgeAdmission
	defer adm.end()
	opts := kirosession.RemoveOptions{
		SettleBound: time.Now().Add(-runSettle), Held: held, Keep: rt.keepFor(ctx, cutoff, &adm),
	}
	rs.stopSerialized(ctx, workflowID, func(context.Context) bool {
		rem, err = rs.store.RemoveFinishedRun(workflowID, cutoff, opts)
		return err == nil || runGoneBy(err)
	})
	if err == nil || runGoneBy(err) {
		rs.teardownDeleted(ctx, workflowID)
	}
	return rem, adm.refused, err
}

// runGoneBy reports a removal that found the run already gone from disk, or recorded as removed by marotte.
func runGoneBy(err error) bool {
	return errors.Is(err, kirosession.ErrRunAbsent) || errors.Is(err, kirosession.ErrRunRemoved)
}

// removalWaitable reports a removal kiro-cli's hold refused (the run is live, still held, has a resident step, or
// kept a location), which a later attempt can pass.
func removalWaitable(err error) bool {
	return errors.Is(err, kirosession.ErrRunNotFinished) || errors.Is(err, kirosession.ErrRunOwned) ||
		errors.Is(err, kirosession.ErrStepResident) || errors.Is(err, kirosession.ErrRunPartial)
}

// Why a run was removed, for its log line and the removal counters.
const (
	viaRetention  = "retention"
	viaDelete     = "delete"
	viaChatDelete = "chat_delete"
	viaStop       = "stop"
)

// logRemoved logs and counts one run kirosession removed, by via.
func logRemoved(rem *kirosession.RunRemoval, via string, chatOwned bool) {
	reason, prefix := obs.RetentionDelete, "run delete: "
	if via == viaRetention {
		reason, prefix = obs.RetentionAge, "run retention: "
	}
	obs.RetentionRemoved(obs.RetentionKindRun, reason, 1)
	obs.RetentionRemoved(obs.RetentionKindStepSession, reason, rem.Steps)
	obs.RetentionRemovalFailed(rem.StepFailures)
	if rem.UnsettledCleanup {
		slog.Info(prefix+"the engine never settled this run's checkpoint cleanup; removing it anyway",
			"workflow_id", rem.State.WorkflowID)
	}
	slog.Info("run retention: removed a finished run", "workflow_id", rem.State.WorkflowID, "status", rem.State.Status,
		"ended_at", rem.State.EndedAt, "step_sessions", rem.Steps, "chat_owned", chatOwned, "via", via)
}

// retryInFlightBound is how long a retry marotte sent keeps its run from the purge while KAS shows no sign of it.
// KAS loads the run from disk before it marks it running, under no deadline marotte knows, so the bound sits far past
// retryTimeout: holding a finished run's removal that long costs at most one purge pass.
const retryInFlightBound = 10 * time.Minute

// retryMarks holds, per run, when marotte last sent it a retry KAS has not shown taking effect: the purge's "retry in
// flight". Only the purge reads it, so quiescence and the interrupted snapshot never see it. A mark is dropped only by
// the facts purgeKeep reads (dropOvertaken, the bound) or by the run ceasing to exist (clear): KAS emits a retry's
// run_start before it records the start, so a frame proves nothing, and a mark is per run, so a refused attempt says
// nothing of an earlier one KAS may still be running (its just-claimed refusal means one is). The zero value is ready.
type retryMarks struct {
	at map[string]time.Time
	mu sync.Mutex
}

// mark records a retry of workflowID about to be sent at now, to KAS's millisecond, so an end KAS stamps in the same
// millisecond reads as after it.
func (m *retryMarks) mark(workflowID string, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.at == nil {
		m.at = map[string]time.Time{}
	}
	m.at[workflowID] = time.UnixMilli(now.UnixMilli())
}

// clear drops workflowID's mark: the run is gone.
func (m *retryMarks) clear(workflowID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.at, workflowID)
}

// dropOvertaken drops workflowID's mark once a fresh read shows the run's last activity at or after it.
func (m *retryMarks) dropOvertaken(workflowID string, last time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if at, ok := m.at[workflowID]; ok && !last.Before(at) {
		delete(m.at, workflowID)
	}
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

// inFlight reports workflowID's mark while it is younger than retryInFlightBound at now and last, the run's last
// activity, is before it, with when it lapses. It never drops a mark.
func (m *retryMarks) inFlight(workflowID string, last, now time.Time) (until time.Time, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	at, ok := m.at[workflowID]
	if !ok {
		return time.Time{}, false
	}
	until = at.Add(retryInFlightBound)
	if !last.Before(at) || !now.Before(until) {
		return time.Time{}, false
	}
	return until, true
}

func (rt *Runtime) admitRunPurge(ctx context.Context, workflowID, parentSessionID string) (done func(), refused error) {
	if rt.membership == nil {
		return func() {}, nil
	}
	return rt.membership.AdmitRunPurge(ctx, workflowID, parentSessionID)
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
