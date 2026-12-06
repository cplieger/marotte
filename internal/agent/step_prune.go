package agent

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/indexcost"
	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/obs"
)

const (
	// pruneTarget is the index-write median over which the oldest finished runs lose their step logs: the user's
	// target, 0.5 s.
	pruneTarget = 500 * time.Millisecond
	// pruneWindow is how far back from a bucket's newest sample its median reaches. A burst shorter than it does
	// not move the median past the target, and one that lasts longer is real load; about 300 step-bucket samples at
	// the live rate of about 1,250 an hour.
	pruneWindow = 15 * time.Minute
	// pruneMinSamples is the fewest samples a window is judged on: a quiet engine pays little, and a median of a
	// handful is noise.
	pruneMinSamples = 20
	// pruneEngineWarmup is how long after the engine became ready a sample must be stamped to be judged, so its
	// start-up reconcile and resumes are never acted on, however late the log delivers them.
	pruneEngineWarmup = 15 * time.Minute
	// pruneCooldown is the wall-clock wait after every judgement that found the cost over the target, whether it
	// removed anything or not. The next judgement also takes only samples stamped after the newest one this one
	// used, so it measures the bucket as the batch left it, and a log that is behind still fills the next window.
	pruneCooldown = 30 * time.Minute
	// pruneEvery is how often the prune's own loop evaluates; it never wakes the retention scheduler.
	pruneEvery = 5 * time.Minute
	// pruneMaxBatchShare caps one batch at a quarter of a bucket's finished step sessions: the cost can come from a
	// busy engine rather than the index's size, where pruning cannot help, and the share keeps one such batch to a
	// quarter of the finished history while pruneFloor bounds the sum.
	pruneMaxBatchShare = 0.25
	// pruneFloor is the fewest finished step sessions a batch leaves in a bucket, so a slow disk or a busy moment
	// never empties finished history: about 3.3 days of finished steps at the live 1,500 a day. Counted on finished
	// runs only, so live runs' steps never use it up.
	pruneFloor = 5000
	// pruneRecentWindow keeps the step logs of runs that ended in the last day, which someone may just have watched.
	pruneRecentWindow = 24 * time.Hour
)

// stepPruner is the step-log prune's state between evaluations. now, engine and trim are its seams.
type stepPruner struct {
	now func() time.Time
	// engine answers the ready engine's log dir and when it became ready; ready false while none is.
	engine  func() (logDir string, since time.Time, ready bool)
	trim    func(ctx context.Context, workflowID string, cutoff kirosession.R, bucket string, held map[string]struct{}) (kirosession.RunRemoval, error)
	samples *indexcost.Reader
	buckets map[string]*bucketPrune
	// folders is each bucket's session folder count at the last evaluation, for the signal-missing gauge.
	folders map[string]int
	readErr string
	mu      sync.Mutex
	lagged  bool
}

// bucketPrune is one bucket's judgement state.
type bucketPrune struct {
	cooldownUntil time.Time
	// consumed is the newest sample the last judgement used; later windows take only samples stamped after it.
	consumed time.Time
	// last is the last judgement's outcome, reported with the next usable window's cost and then cleared.
	last *pruneOutcome
}

type pruneOutcome struct {
	before  time.Duration
	removed int
}

func newStepPruner(rt *Runtime) *stepPruner {
	return &stepPruner{
		now:     time.Now,
		engine:  rt.engine.readyLog,
		trim:    rt.trimHeld,
		samples: indexcost.NewReader(pruneWindow),
		buckets: map[string]*bucketPrune{},
	}
}

// RunStepLogPrune evaluates the step-log prune every pruneEvery until ctx ends, reading the switch at each turn.
func (rt *Runtime) RunStepLogPrune(ctx context.Context, enabled func(context.Context) bool) {
	t := time.NewTicker(pruneEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			rt.PruneStepLogs(ctx, enabled(ctx))
		}
	}
}

// PruneStepLogs is one evaluation of the step-log prune: when a bucket's median kiro-cli index-write time over the
// window of its own log stamps is over pruneTarget, the oldest finished runs whose step folders sit in it lose those
// folders, a bounded batch per pruneCooldown, and keep their run state. Off, it does nothing; Days kept does not gate
// it.
func (rt *Runtime) PruneStepLogs(ctx context.Context, enabled bool) {
	if !enabled || rt.runs.store == nil {
		obs.RetentionSignalMissing(false)
		return
	}
	release, ok := rt.lifecycle.enterUnlessDraining()
	if !ok {
		return
	}
	defer release()
	p := rt.prune
	p.mu.Lock()
	defer p.mu.Unlock()
	rt.finishRemovals()
	now := p.now()
	logDir, since, ready := p.engine()
	if !ready {
		obs.RetentionSignalMissing(false)
		return
	}
	res := p.read(logDir, now)
	p.signal(rt.runs.store, now, since)
	rt.judgeBuckets(ctx, res, since.Add(pruneEngineWarmup), now)
}

// judgeBuckets judges each bucket that gained samples and is out of its cooldown on its window of samples stamped
// after warmEnd and after its last judgement's, and prunes it when the window's median is over pruneTarget.
func (rt *Runtime) judgeBuckets(ctx context.Context, res indexcost.ReadResult, warmEnd, now time.Time) {
	p := rt.prune
	var finished []kirosession.RunSteps
	var finishedRead, measured bool
	var top time.Duration
	for _, b := range slices.Sorted(maps.Keys(res.Newest)) {
		bp := p.bucket(b)
		if now.Before(bp.cooldownUntil) {
			continue
		}
		costs, newest := p.samples.Window(b, laterOf(bp.consumed, warmEnd))
		if len(costs) < pruneMinSamples {
			continue
		}
		cost := indexcost.Median(costs)
		measured, top = true, max(top, cost)
		if bp.last != nil {
			slog.Info("step-log prune: index write cost after the last prune", "bucket", b,
				"cost_before_ms", bp.last.before.Milliseconds(), "cost_after_ms", cost.Milliseconds(),
				"step_sessions_removed", bp.last.removed)
			bp.last = nil
		}
		if cost <= pruneTarget {
			continue
		}
		p.samples.Consume(b, newest)
		bp.consumed, bp.cooldownUntil = newest, now.Add(pruneCooldown)
		if !finishedRead {
			finished, finishedRead = rt.finishedRunSteps(), true
		}
		bp.last = &pruneOutcome{before: cost, removed: rt.pruneBucket(ctx, b, judgedCost{cost, len(costs)}, finished, now)}
	}
	if measured {
		obs.EngineIndexWrite(top)
	}
}

func (p *stepPruner) bucket(b string) *bucketPrune {
	bp := p.buckets[b]
	if bp == nil {
		bp = &bucketPrune{}
		p.buckets[b] = bp
	}
	return bp
}

// read takes the log's new samples, reporting a read failure once per distinct error, a skipped gap, and a log
// running more than pruneWindow behind, once until it catches up; the lag is measured only on reads with new
// samples, so an idle engine never reads as behind.
func (p *stepPruner) read(logDir string, now time.Time) indexcost.ReadResult {
	res, err := p.samples.Read(logDir)
	if err != nil {
		if msg := err.Error(); msg != p.readErr {
			slog.Warn("step-log prune: the engine's log could not be read", "log_dir", logDir, "error", err)
			p.readErr = msg
		}
		return res
	}
	p.readErr = ""
	obs.RetentionSignalParseFailed(res.ParseFailures)
	if res.Skipped > 0 {
		slog.Info("step-log prune: the engine's log grew past the read cap; reading its newest part",
			"skipped_bytes", res.Skipped)
	}
	if len(res.Newest) == 0 {
		return res
	}
	var newest time.Time
	for _, at := range res.Newest {
		newest = laterOf(newest, at)
	}
	switch lag := now.Sub(newest); {
	case lag > pruneWindow && !p.lagged:
		slog.Info("step-log prune: the engine's log is behind", "lag", lag)
		p.lagged = true
	case lag <= pruneWindow:
		p.lagged = false
	}
	return res
}

// signal sets marotte_retention_index_signal_missing: 1 when the engine has been ready for pruneWindow, some
// bucket gained session folders since the last evaluation, and no sample is stamped within pruneWindow. kiro-cli
// writes an index line for every session it creates, so new folders with no line mean the prune is blind.
func (p *stepPruner) signal(store runDiskStore, now, since time.Time) {
	folders, err := store.SessionFolders()
	if err != nil {
		slog.Warn("step-log prune: the session buckets could not be listed", "error", err)
		return
	}
	grew := false
	for b, n := range folders {
		if prev, ok := p.folders[b]; ok && n > prev {
			grew = true
		}
	}
	p.folders = folders
	quiet := p.samples.Newest().Before(now.Add(-pruneWindow))
	obs.RetentionSignalMissing(now.Sub(since) >= pruneWindow && grew && quiet)
}

// finishedRunSteps is every finished run's step folders per bucket, nil when the run states cannot be listed.
func (rt *Runtime) finishedRunSteps() []kirosession.RunSteps {
	// The ledger pass first, so a run that ended since the last purge pass has its end.
	if _, err := rt.runs.store.RunCandidates(runSettle); err != nil {
		slog.Warn("step-log prune: the run ends could not be recorded, pruning nothing", "error", err)
		return nil
	}
	inv, err := rt.runs.store.FinishedRunSteps()
	if errors.Is(err, kirosession.ErrMembershipChanging) {
		slog.Info("step-log prune: a run is being retried; judging later", "error", err)
		return nil
	}
	if err != nil {
		slog.Warn("step-log prune: the run states on disk could not be listed, pruning nothing", "error", err)
		return nil
	}
	runs := inv.Runs
	slices.SortStableFunc(runs, func(a, b kirosession.RunSteps) int { return cmp.Compare(a.State.EndedAt, b.State.EndedAt) })
	return runs
}

// judgedCost is the window a judgement acted on.
type judgedCost struct {
	cost    time.Duration
	samples int
}

// pruneBucket trims the step folders bucket holds of the oldest finished runs, oldest end first: at most
// pruneMaxBatchShare of the bucket's finished step sessions, never under pruneFloor, never a run that ended within
// pruneRecentWindow. A run whose folders would cross a bound is passed over for the next. It answers how many step
// sessions went. A bucket holding no finished run's step folder (a chat bucket) is no judgement and logs nothing.
func (rt *Runtime) pruneBucket(ctx context.Context, bucket string, jc judgedCost, runs []kirosession.RunSteps, now time.Time) int {
	finished := 0
	for i := range runs {
		finished += runs[i].InBucket[bucket]
	}
	if finished == 0 {
		return 0
	}
	scan := rt.chatStore.SessionOwners(ctx)
	if !scan.Complete {
		slog.Warn("step-log prune: a chat file could not be read, pruning nothing", "bucket", bucket)
		return 0
	}
	rNow, known := rt.runs.recordedNow()
	if !known {
		slog.Warn("step-log prune: the recorded retention clock is unknown, pruning nothing", "bucket", bucket)
		return 0
	}
	walk := pruneWalk{budget: int(pruneMaxBatchShare * float64(finished)), finished: finished}
	walk.run(ctx, rt.prune.trim, bucket, runs, rNow-kirosession.R(pruneRecentWindow), chatHeld(scan))
	if walk.removed > 0 {
		obs.RetentionPruned(now, walk.removed)
	}
	fields := []any{
		"bucket", bucket, "cost_ms", jc.cost.Milliseconds(), "samples", jc.samples, "finished_step_sessions", finished,
		"budget", walk.budget, "runs", walk.runs, "step_sessions_removed", walk.removed, "floor", pruneFloor,
	}
	level := slog.LevelInfo
	if walk.failures > 0 {
		level = slog.LevelWarn
		fields = append(fields, "failures", walk.failures)
	}
	msg := "step-log prune: removed the step logs of the oldest finished runs"
	if walk.removed == 0 {
		msg = "step-log prune: the engine's index writes are slow and nothing can be pruned"
		fields = append(fields, "why", walk.why())
	}
	slog.Log(ctx, level, msg, fields...)
	return walk.removed
}

// pruneWalk is one judgement's walk over a bucket's finished runs.
type pruneWalk struct {
	budget, finished        int
	removed, runs, failures int
	passedBound, passedKept bool
	passedRecent            bool
}

func (w *pruneWalk) run(
	ctx context.Context, trim func(context.Context, string, kirosession.R, string, map[string]struct{}) (kirosession.RunRemoval, error),
	bucket string, runs []kirosession.RunSteps, recentCut kirosession.R, held map[string]struct{},
) {
	if w.budget == 0 {
		w.passedBound = true
		return
	}
	for i := range runs {
		r := &runs[i]
		s := r.InBucket[bucket]
		switch {
		case s == 0:
			continue
		case ctx.Err() != nil || w.removed >= w.budget:
			return
		case r.State.EndedAt >= recentCut:
			// Oldest end first, so every later run ended within the window too.
			w.passedRecent = true
			return
		case w.removed+s > w.budget || w.finished-w.removed-s < pruneFloor:
			w.passedBound = true
			continue
		}
		rem, err := trim(ctx, r.State.WorkflowID, recentCut, bucket, held)
		switch {
		case err == nil:
			w.removed += rem.Steps
			w.runs++
			w.failures += rem.StepFailures
			obs.RetentionRemoved(obs.RetentionKindStepSession, obs.RetentionCost, rem.Steps)
			obs.RetentionRemovalFailed(rem.StepFailures)
		case trimPassedOver(err):
			w.passedKept = true
		case isCtxErr(err):
			return
		default:
			w.failures++
			obs.RetentionRemovalFailed(1)
			slog.Warn("step-log prune: removing a run's step logs failed", "workflow_id", r.State.WorkflowID, "error", err)
		}
	}
}

// why names what kept a walk that removed nothing: the bounds, a keep, or only recent runs.
func (w *pruneWalk) why() string {
	switch {
	case w.passedBound:
		return "floor"
	case w.passedKept:
		return "kept"
	default:
		return "recent"
	}
}

// trimPassedOver reports a trim answer that passes the run over and counts nothing: something keeps it, or a
// person's delete holds or removed it meanwhile.
func trimPassedOver(err error) bool {
	return removalWaitable(err) || runGoneBy(err) || errors.Is(err, kirosession.ErrRunKept) ||
		errors.Is(err, errRunDeleting)
}

// laterOf is the later of a and b.
func laterOf(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// trimHeld removes one finished run's step folders in bucket, under its delete hold, with keepFor's keep set at
// cutoff on R (pruneRecentWindow, never Days kept), and leaves its run state.
func (rt *Runtime) trimHeld(ctx context.Context, workflowID string, cutoff kirosession.R, bucket string, held map[string]struct{}) (kirosession.RunRemoval, error) {
	rs := rt.runs
	rNow, known := rs.recordedNow()
	if !known {
		return kirosession.RunRemoval{}, &kirosession.KeptError{Why: "clock"}
	}
	c := rClock{at: time.Now(), r: rNow}
	d, err := rs.life.beginDelete(ctx, workflowID)
	if err != nil {
		return kirosession.RunRemoval{}, err
	}
	defer d.settle()
	var adm purgeAdmission
	defer adm.end()
	return rs.store.TrimRunSteps(workflowID, cutoff, kirosession.RemoveOptions{
		SettleBound: rNow - kirosession.R(runSettle), Held: held, ScanComplete: true, Keep: rt.keepFor(ctx, c, &adm),
		Bucket: bucket,
	})
}
