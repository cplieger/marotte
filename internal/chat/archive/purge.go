package archive

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/obs"
	"github.com/cplieger/marotte/internal/watched"
)

// PurgeResult reports one pass; the scheduler times its next wake-up from it. NextDeadline is the
// earliest instant a chat kept ON AGE becomes purgeable, zero when none. A chat something keeps
// past its age contributes none: a timer aimed at its past deadline would spin. KeptBy counts
// the chats past retention each reason kept.
type PurgeResult struct {
	NextDeadline time.Time
	KeptBy       map[string]int
	Purged       int
	Kept         int
	Errors       int
}

// PurgeScheduler owns the retention-purge lifecycle: one goroutine with a
// trigger channel, so concurrent triggers collapse. Holds no context; Start
// takes it and threads it down.
type PurgeScheduler struct {
	cfg       Config
	triggerCh chan struct{}
	stopCh    chan struct{}
	done      chan struct{}
	// idleWait is the back-off for a pass with nothing to wait for. Owned by the
	// loop goroutine alone, so it needs no lock.
	idleWait time.Duration
	once     sync.Once
	mu       sync.Mutex
	started  bool
}

// purge deletes the chats that go by age.
func (p *PurgeScheduler) purge(ctx context.Context, maxAge time.Duration) PurgeResult {
	res, cutoff := PurgeResult{KeptBy: map[string]int{}}, time.Now().Add(-maxAge)
	ids, err := p.cfg.Chats.ChatIDs(ctx)
	var unfinished map[string]struct{}
	if err == nil {
		unfinished, err = p.cfg.Unfinished(cutoff)
	}
	if err != nil {
		slog.Error("chat purge: no chat is deleted, since it could not be read which are in use", "error", err)
		res.Errors++
		return res
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		p.purgeOne(ctx, id, cutoff, unfinished, &res)
	}
	level, keptBy := slog.LevelInfo, make([]any, 0, 2*len(res.KeptBy))
	if res.Errors > 0 {
		level = slog.LevelWarn
	}
	for _, by := range slices.Sorted(maps.Keys(res.KeptBy)) {
		keptBy = append(keptBy, by, res.KeptBy[by])
	}
	slog.Log(ctx, level, "chat purge: pass complete",
		"purged", res.Purged, "kept", res.Kept, "errors", res.Errors, "max_age", maxAge,
		slog.Group("kept_by", keptBy...))
	return res
}

// purgeOne judges one chat, deletes it when it goes, and counts it in res.
func (p *PurgeScheduler) purgeOne(ctx context.Context, id marotte.ChatID, cutoff time.Time, unfinished map[string]struct{}, res *PurgeResult) {
	v, err := p.cfg.Chats.Judge(ctx, id, cutoff, unfinished)
	if err == nil && v.Goes {
		// A pass can take minutes, and somebody else's kiro-cli may have resumed a workflow since it began.
		if unfinished, err = p.cfg.Unfinished(cutoff); err == nil {
			v, err = p.cfg.Chats.Judge(ctx, id, cutoff, unfinished)
		}
	}
	deleted := false
	if err == nil && v.Goes {
		deleted, err = p.cfg.Delete(ctx, id, v.Record, cutoff)
	}
	switch {
	case err != nil:
		slog.Warn("chat purge: a chat could not be judged or deleted; kept", "chat_id", id, "error", err)
		res.Errors++
	case v.Record == "":
	case deleted:
		res.Purged++
	default:
		res.Kept++
		if v.KeptBy != "" {
			res.KeptBy[v.KeptBy]++
		}
		if !v.LastUse.Before(cutoff) {
			res.NextDeadline = earlier(res.NextDeadline, v.LastUse.Add(time.Since(cutoff)))
		}
	}
}

// earlier is the earlier of two deadlines, zero meaning none.
func earlier(a, b time.Time) time.Time {
	if a.IsZero() || (!b.IsZero() && b.Before(a)) {
		return b
	}
	return a
}

// NewPurgeScheduler builds a scheduler. Its context arrives at Start.
func NewPurgeScheduler(cfg *Config) *PurgeScheduler {
	return &PurgeScheduler{
		cfg:       *cfg,
		triggerCh: make(chan struct{}, 1),
		stopCh:    make(chan struct{}),
		done:      make(chan struct{}),
	}
}

// Start launches the scheduler goroutine under ctx and runs an initial
// evaluation. The loop returns when ctx is cancelled or Stop is called.
func (p *PurgeScheduler) Start(ctx context.Context) {
	p.mu.Lock()
	p.started = true
	p.mu.Unlock()
	go p.loop(ctx)
	p.Trigger()
}

// Stop signals the scheduler goroutine to exit and waits for it to finish.
func (p *PurgeScheduler) Stop() {
	p.once.Do(func() { close(p.stopCh) })
	p.mu.Lock()
	started := p.started
	p.mu.Unlock()
	if started {
		<-p.done
	}
}

// Trigger requests a purge evaluation. Safe to call from any goroutine;
// concurrent calls collapse into a single pending evaluation.
func (p *PurgeScheduler) Trigger() {
	select {
	case <-p.stopCh:
		return
	default:
	}
	select {
	case p.triggerCh <- struct{}{}:
	default:
	}
}

func (p *PurgeScheduler) loop(ctx context.Context) {
	defer close(p.done)
	var timer *time.Timer
	var timerC <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			stopTimer(timer)
			return
		case <-p.stopCh:
			stopTimer(timer)
			return
		case <-watched.Tick(ctx):
			watched.Turned(ctx)
			continue
		case <-p.triggerCh:
		case <-timerC:
		}
		stopTimer(timer)
		timer, timerC = p.purgeAndReschedule(ctx)
		watched.Turned(ctx)
	}
}

// stopTimer stops t if it is non-nil, for the nil timer the loop starts with.
func stopTimer(t *time.Timer) {
	if t != nil {
		t.Stop()
	}
}

// A pass reads each chat once and waits for the sessions of those it deletes. What it does not reach, the next one does.
const purgeBudget = 5 * time.Minute

// purgeAndReschedule runs one purge pass (the chat pass when retention is positive, every side pass
// always) and always returns an armed timer: a nil timer channel would leave Trigger as the loop's
// only wake-up.
func (p *PurgeScheduler) purgeAndReschedule(ctx context.Context) (timer *time.Timer, timerC <-chan time.Time) {
	retention := p.cfg.Retention()
	var res PurgeResult
	purgeCtx, purgeCancel := context.WithTimeout(ctx, purgeBudget)
	if retention > 0 {
		res = p.purge(purgeCtx, retention)
	}
	sideErrors := 0
	for _, pass := range p.cfg.SidePasses {
		side := pass(purgeCtx)
		sideErrors += side.Errors
		res = mergePurgeResults(res, side)
	}
	purgeCancel()
	if sideErrors == 0 {
		obs.RetentionSucceeded(time.Now())
	}
	wait := p.armWait(retention, res)
	obs.RetentionDeadline(time.Now().Add(wait))
	slog.Debug("chat purge scheduled", "in", wait, "retention", retention,
		"purged", res.Purged, "kept", res.Kept, "has_deadline", !res.NextDeadline.IsZero())
	t := time.NewTimer(wait)
	return t, t.C
}

// Wait bounds. maxWait is how stale an armed wake-up can be after a retention
// change (the settings path does not Trigger), and the re-check interval when
// retention is off. idleBase doubles per consecutive idle pass, up to maxWait.
const (
	minWait  = 5 * time.Second
	maxWait  = 1 * time.Hour
	idleBase = 1 * time.Minute
)

// armWait is how long the loop sleeps before its next pass. Two rules keep it
// from spinning: the wake-up comes from the PASS, never from the directory (a
// chat something keeps past its age has a deadline already past), and an idle pass
// backs off, since only an unobserved change can answer it differently.
func (p *PurgeScheduler) armWait(retention time.Duration, res PurgeResult) time.Duration {
	if !res.NextDeadline.IsZero() {
		p.idleWait = 0
		return min(max(time.Until(res.NextDeadline), minWait), maxWait)
	}
	if retention <= 0 {
		// Keep-forever: re-check on the ceiling so turning retention back on takes
		// effect within one interval.
		p.idleWait = 0
		return maxWait
	}
	if res.Purged > 0 {
		p.idleWait = 0
	}
	p.idleWait = nextIdleWait(p.idleWait)
	return p.idleWait
}

func mergePurgeResults(a, b PurgeResult) PurgeResult {
	out := PurgeResult{
		NextDeadline: earlier(a.NextDeadline, b.NextDeadline),
		Purged:       a.Purged + b.Purged,
		Kept:         a.Kept + b.Kept,
		Errors:       a.Errors + b.Errors,
	}
	if len(a.KeptBy)+len(b.KeptBy) > 0 {
		out.KeptBy = make(map[string]int, len(a.KeptBy)+len(b.KeptBy))
		for k, n := range a.KeptBy {
			out.KeptBy[k] += n
		}
		for k, n := range b.KeptBy {
			out.KeptBy[k] += n
		}
	}
	return out
}

func nextIdleWait(current time.Duration) time.Duration {
	if current <= 0 {
		return idleBase
	}
	return min(current*2, maxWait)
}
