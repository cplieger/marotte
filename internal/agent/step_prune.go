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
	// pruneWindow is how far back from a bucket's newest sample its median reaches: about 300 step-bucket samples
	// at the live rate of about 1,250 an hour.
	pruneWindow = 15 * time.Minute
	// pruneSlices cuts the window into 5-minute slices on the samples' own stamps; a judgement needs every slice's
	// median over the target, so slow writes in one part of the window are not enough.
	pruneSlices = 3
	// pruneSliceMinSamples is the fewest samples each slice needs before the window is judged at all: a quiet
	// engine pays little, and a median of a handful is noise.
	pruneSliceMinSamples = 7
	// pruneBin, pruneSlowBins and pruneSlowSpan make a judgement need writes slow for ten minutes: at least ten of
	// the window's 1-minute bins slow (a sample, and a median over the target), and their slow samples ten minutes
	// apart. Three slow slices alone can come from three short clusters; a burst touches at most two bins.
	pruneBin      = time.Minute
	pruneSlowBins = 10
	pruneSlowSpan = 10 * time.Minute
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
	trim    func(ctx context.Context, workflowID string, cutoff kirosession.R, lim trimLimits) (kirosession.RunRemoval, error)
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
	// consumed is the newest sample the last judgement used, and batchEnd the wall-clock instant its walk
	// returned; later windows take only samples stamped after both, since a sample stamped before the batch ended
	// cannot have measured it, however late the log delivers it.
	consumed, batchEnd time.Time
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
// after warmEnd and after its last judgement's, and prunes it when the window is slow (judgeWindow).
func (rt *Runtime) judgeBuckets(ctx context.Context, res indexcost.ReadResult, warmEnd, now time.Time) {
	p := rt.prune
	var inv *kirosession.StepInventory
	var invRead, measured bool
	var top time.Duration
	for _, b := range slices.Sorted(maps.Keys(res.Newest)) {
		bp := p.bucket(b)
		if now.Before(bp.cooldownUntil) {
			continue
		}
		samples, newest := p.samples.Window(b, laterOf(laterOf(bp.consumed, bp.batchEnd), warmEnd))
		w := judgeWindow(samples, newest)
		if !w.usable {
			continue
		}
		cost := w.cost
		measured, top = true, max(top, cost)
		bp.reportOutcome(b, cost)
		if !w.slow {
			continue
		}
		if !invRead {
			inv, invRead = rt.finishedRunSteps(), true
		}
		if inv == nil {
			// The window stays unconsumed and uncooled, so the next evaluation judges it again.
			continue
		}
		p.samples.Consume(b, newest)
		bp.consumed, bp.cooldownUntil = newest, now.Add(pruneCooldown)
		removed, judged := rt.pruneBucket(ctx, b, judgedCost{cost, len(samples)}, inv, now)
		bp.batchEnd = p.now()
		if judged {
			bp.last = &pruneOutcome{before: cost, removed: removed}
		}
	}
	if measured {
		obs.EngineIndexWrite(top)
	}
}

// reportOutcome logs the cost after bucket b's last prune on the first usable window since, once.
func (bp *bucketPrune) reportOutcome(b string, cost time.Duration) {
	if bp.last == nil {
		return
	}
	slog.Info("step-log prune: index write cost after the last prune", "bucket", b,
		"cost_before_ms", bp.last.before.Milliseconds(), "cost_after_ms", cost.Milliseconds(),
		"step_sessions_removed", bp.last.removed)
	bp.last = nil
}

// windowVerdict is judgeWindow's answer.
type windowVerdict struct {
	cost time.Duration
	// usable: every slice holds pruneSliceMinSamples samples. slow: usable, every slice's median over pruneTarget
	// (which puts the cost over it too), and slow writes through pruneSlowBins bins spanning pruneSlowSpan.
	usable, slow bool
}

// judgeWindow judges samples, the window (newest − pruneWindow, newest] that indexcost.Reader.Window answers. Slices
// and bins are cut on the samples' own stamps, upper bound included.
func judgeWindow(samples []indexcost.Sample, newest time.Time) windowVerdict {
	const sliceLen = pruneWindow / pruneSlices
	start := newest.Add(-pruneWindow)
	costs := make([]time.Duration, 0, len(samples))
	var parts [pruneSlices][]time.Duration
	var bins [int(pruneWindow / pruneBin)][]indexcost.Sample
	for _, s := range samples {
		d := s.At.Sub(start) - 1
		costs = append(costs, s.Cost)
		parts[d/sliceLen] = append(parts[d/sliceLen], s.Cost)
		bins[d/pruneBin] = append(bins[d/pruneBin], s)
	}
	v := windowVerdict{cost: indexcost.Median(costs), usable: true, slow: true}
	for _, part := range parts {
		if len(part) < pruneSliceMinSamples {
			return windowVerdict{cost: v.cost}
		}
		v.slow = v.slow && indexcost.Median(part) > pruneTarget
	}
	v.slow = v.slow && slowThrough(bins[:])
	return v
}

// slowThrough reports whether at least pruneSlowBins bins are slow (slowBin) and the slow samples in them span
// pruneSlowSpan.
func slowThrough(bins [][]indexcost.Sample) bool {
	n := 0
	var first, last time.Time
	for _, bin := range bins {
		if !slowBin(bin) {
			continue
		}
		n++
		for _, s := range bin {
			if s.Cost > pruneTarget && (first.IsZero() || s.At.Before(first)) {
				first = s.At
			}
			if s.Cost > pruneTarget {
				last = laterOf(last, s.At)
			}
		}
	}
	return n >= pruneSlowBins && last.Sub(first) >= pruneSlowSpan
}

// slowBin reports whether bin's median is over pruneTarget; an empty bin's is zero.
func slowBin(bin []indexcost.Sample) bool {
	costs := make([]time.Duration, len(bin))
	for i, s := range bin {
		costs[i] = s.Cost
	}
	return indexcost.Median(costs) > pruneTarget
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

// finishedRunSteps is the inventory of every finished run's step folders per bucket, its runs oldest end first; nil
// when the run states cannot be listed.
func (rt *Runtime) finishedRunSteps() *kirosession.StepInventory {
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
	slices.SortStableFunc(inv.Runs, func(a, b kirosession.RunSteps) int { return cmp.Compare(a.State.EndedAt, b.State.EndedAt) })
	return &inv
}

// judgedCost is the window a judgement acted on.
type judgedCost struct {
	cost    time.Duration
	samples int
}

// pruneBucket trims the step folders bucket holds of the oldest finished runs, oldest end first: at most
// pruneMaxBatchShare of the bucket's finished step sessions, never under pruneFloor, never a run that ended within
// pruneRecentWindow. A run whose folders would cross a bound is passed over for the next. It answers how many step
// sessions went, and judged false for a bucket holding no finished run's step folder (a chat bucket), which logs
// nothing.
func (rt *Runtime) pruneBucket(
	ctx context.Context, bucket string, jc judgedCost, inv *kirosession.StepInventory, now time.Time,
) (removed int, judged bool) {
	guard := inv.Guard(bucket, pruneFloor)
	finished := guard.Finished
	if finished == 0 {
		return 0, false
	}
	scan := rt.chatStore.SessionOwners(ctx)
	if !scan.Complete {
		slog.Warn("step-log prune: a chat file could not be read, pruning nothing", "bucket", bucket)
		return 0, true
	}
	rNow, known := rt.runs.recordedNow()
	if !known {
		slog.Warn("step-log prune: the recorded retention clock is unknown, pruning nothing", "bucket", bucket)
		return 0, true
	}
	walk := pruneWalk{budget: int(pruneMaxBatchShare * float64(finished)), finished: finished}
	walk.run(ctx, rt.prune.trim, inv.Runs, rNow-kirosession.R(pruneRecentWindow),
		trimLimits{bucket: bucket, held: chatHeld(scan), floor: guard})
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
	return walk.removed, true
}

// trimLimits is what one trim of a walk may take: bucket's folders, never a session in held, at most budget of them,
// and never under floor's guard.
type trimLimits struct {
	held   map[string]struct{}
	floor  *kirosession.FloorGuard
	bucket string
	budget int
}

// pruneWalk is one judgement's walk over a bucket's finished runs.
type pruneWalk struct {
	budget, finished        int
	removed, runs, failures int
	passedBound, passedKept bool
	passedRecent, changing  bool
}

func (w *pruneWalk) run(
	ctx context.Context, trim func(context.Context, string, kirosession.R, trimLimits) (kirosession.RunRemoval, error),
	runs []kirosession.RunSteps, recentCut kirosession.R, lim trimLimits,
) {
	bucket := lim.bucket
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
		lim.budget = w.budget - w.removed
		rem, err := trim(ctx, r.State.WorkflowID, recentCut, lim)
		// Folders a trim moved stay moved whatever it answers, so they count before the answer is read.
		w.removed += rem.Steps
		w.failures += rem.StepFailures
		obs.RetentionRemoved(obs.RetentionKindStepSession, obs.RetentionCost, rem.Steps)
		obs.RetentionRemovalFailed(rem.StepFailures)
		switch {
		case err == nil:
			w.runs++
		case errors.Is(err, kirosession.ErrOverBudget), errors.Is(err, kirosession.ErrBelowFloor):
			w.passedBound = true
			return
		case errors.Is(err, kirosession.ErrMembershipChanging):
			w.changing = true
			return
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

// why names what kept a walk that removed nothing: a bucket changing under it, the bounds, a keep, or only recent
// runs.
func (w *pruneWalk) why() string {
	switch {
	case w.changing:
		return "changing"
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
func (rt *Runtime) trimHeld(ctx context.Context, workflowID string, cutoff kirosession.R, lim trimLimits) (kirosession.RunRemoval, error) {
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
		SettleBound: rNow - kirosession.R(runSettle), Held: lim.held, ScanComplete: true, Keep: rt.keepFor(ctx, c, &adm),
		Bucket: lim.bucket, Budget: lim.budget, Floor: lim.floor,
	})
}
