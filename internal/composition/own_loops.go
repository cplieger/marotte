package composition

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/marotte/internal/beat"
	"github.com/cplieger/marotte/internal/conditions"
)

// The names of marotte's jobs that somebody counts on, in /healthz and /metrics.
const (
	loopConditions  = "conditions"
	loopKeyFile     = "key_file"
	loopBackup      = "nightly_backup"
	loopRetention   = "retention"
	loopStepLogs    = "step_logs"
	loopRules       = "rules"
	loopRuns        = "workflows"
	loopPRs         = "pull_requests"
	loopGitSignIns  = "git_sign_ins"
	loopSignIn      = "sign_in"
	loopChats       = "deleted_chats"
	loopClosed      = "recently_closed"
	loopKiroSession = "kiro_sessions"
	loopTools       = "tools"
)

// ownJobs are these jobs, what marotte no longer does while one hangs, and how long a round may take. The leases leave
// room for a slow disk and for a git site that does not answer, whose fault is not marotte's.
var ownJobs = []struct {
	id, does string
	lease    health.Lease
}{
	{loopConditions, "looks for what is wrong with it", health.Lease{Interval: conditions.Every, Cycles: 12}},
	{loopKeyFile, "looks for its key file", health.Lease{Interval: 10 * time.Second, Cycles: 30}},
	{loopBackup, "makes its nightly backup", health.Lease{Interval: time.Hour, Cycles: 6}},
	{loopRetention, "deletes anything by its age", health.Lease{Interval: time.Minute, Cycles: 30}},
	{loopStepLogs, "prunes the step logs", health.Lease{Interval: 5 * time.Minute, Cycles: 6}},
	{loopRules, "looks through the Bots' rules", health.Lease{Interval: time.Minute, Cycles: 15}},
	{loopRuns, "watches the workflows that run", health.Lease{Interval: time.Minute, Cycles: 15}},
	{loopPRs, "looks at your pull requests", health.Lease{Interval: time.Minute, Cycles: 60}},
	{loopGitSignIns, "renews the sign-ins to git sites", health.Lease{Interval: time.Minute, Cycles: 60}},
	{loopSignIn, "saves the sign-in to Kiro", health.Lease{Interval: time.Minute, Cycles: 15}},
	{loopChats, "removes what deleted chats held", health.Lease{Interval: time.Minute, Cycles: 30}},
	{loopClosed, "clears Recently closed", health.Lease{Interval: time.Minute, Cycles: 15}},
	{loopKiroSession, "removes Kiro's sessions of deleted chats", health.Lease{Interval: time.Minute, Cycles: 60}},
	{loopTools, "notices a change of tools.json", health.Lease{Interval: 2 * time.Second, Cycles: 300}},
}

// ownLoops watches them.
type ownLoops struct {
	all   *health.Loops
	by    map[string]*health.Loop
	since map[string]time.Time
}

// newOwnLoops panics over a lease in the table above that health does not take.
func newOwnLoops() *ownLoops {
	// The verdict of all is asked nowhere: /healthz has a check for each, and the log a line for each.
	all, err := health.NewLoops(health.NewStatus(health.WithLogger(slog.New(slog.DiscardHandler))), health.LoopsOptions{})
	if err != nil {
		panic(err)
	}
	o := &ownLoops{all: all, by: map[string]*health.Loop{}, since: map[string]time.Time{}}
	for _, j := range ownJobs {
		lp, err := all.Add(j.id, j.lease)
		if err != nil {
			panic(err)
		}
		lp.Beat() // none hangs before it has begun
		o.by[j.id] = lp
	}
	return o
}

// watch gives the loop that runs on the answer to the lease of job.
func (o *ownLoops) watch(ctx context.Context, job string) context.Context {
	return beat.With(ctx, o.by[job])
}

// run holds the loops to their leases until ctx ends.
func (o *ownLoops) run(ctx context.Context) { _ = o.all.Run(ctx) }

// checks are those of /healthz, one for each job, whose reason names it.
func (o *ownLoops) checks() []health.Check {
	checks := make([]health.Check, len(ownJobs))
	for i, j := range ownJobs {
		checks[i] = health.Check{
			Signal: o.by[j.id], Name: j.id, Reason: conditions.LoopStalled + ": marotte no longer " + j.does + ". Restart marotte.",
		}
	}
	return checks
}

// wrong are the jobs that hang. Its check makes /healthz red, so the condition does not.
func (o *ownLoops) wrong(context.Context) (wrong []health.Condition, unasked []string, why error) {
	for _, j := range ownJobs {
		if o.by[j.id].Healthy() {
			delete(o.since, j.id)
			continue
		}
		if o.since[j.id].IsZero() {
			o.since[j.id] = time.Now()
		}
		wrong = append(wrong, stalled(j.id, o.since[j.id]))
	}
	return wrong, nil, nil
}

func stalled(job string, since time.Time) health.Condition {
	return health.Condition{Code: conditions.LoopStalled, ID: job, Level: health.LevelProblem, Since: since.UTC().Truncate(time.Second)}
}

// now is what is wrong with marotte as w saw it last. That w itself hangs, it cannot say.
func (o *ownLoops) now(w *conditions.Watch) []health.Condition {
	all, at := w.Now()
	if !o.by[loopConditions].Healthy() && !slices.ContainsFunc(all, func(c health.Condition) bool {
		return c.Code == conditions.LoopStalled && c.ID == loopConditions
	}) {
		all = append(slices.Clone(all), stalled(loopConditions, at))
	}
	return all
}
