package gitwatch

import (
	"context"
	"errors"
	"slices"
	"strconv"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/marotte/internal/rule"
)

func (l *look) runs(ctx context.Context, spec *rule.Spec, t *rule.Trigger) error {
	repo, err := forgeapi.RepoAt(l.account.Family, l.git.Repo)
	if err != nil {
		return err
	}
	var opts []forgeapi.ListOption
	if l.git.Workflow != "" {
		opts = append(opts, forgeapi.WithWorkflow(l.git.Workflow))
	}
	if l.git.Branch != "" {
		opts = append(opts, forgeapi.WithBranch(l.git.Branch))
	}
	list := func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Run], error) {
		return l.site.ListRuns(ctx, repo, opts...)
	}
	if l.first {
		// One that began long before the rule can lie behind any number of newer ones.
		for _, state := range []forgeapi.RunState{forgeapi.RunInProgress, forgeapi.RunQueued} {
			failed := walk(ctx, l, "ListRuns", list, func(r *forgeapi.Run) (bool, error) {
				return false, l.run(spec, t, r)
			}, append(slices.Clip(opts), forgeapi.WithRunState(state))...)
			if failed != nil {
				return failed
			}
		}
	}
	err = walk(ctx, l, "ListRuns", list, func(r *forgeapi.Run) (bool, error) {
		if r.CreatedAt.IsZero() {
			return false, errNoTime
		}
		// The list comes newest first.
		return r.CreatedAt.Unix() < l.last.From, l.run(spec, t, r)
	}, opts...)
	if err != nil {
		return err
	}
	return l.unlisted(ctx, spec, t, repo)
}

// unlisted asks for each run that had not ended and that the list did not name.
func (l *look) unlisted(ctx context.Context, spec *rule.Spec, t *rule.Trigger, repo forgeapi.RepoRef) error {
	for _, id := range l.last.Open {
		if l.met[strconv.FormatInt(id, 10)] {
			continue
		}
		if err := l.afford("ReadRun"); err != nil {
			return err
		}
		r, err := l.site.ReadRun(ctx, repo, forgeapi.RunRef{ID: id})
		if gone(err) {
			continue
		}
		if err != nil {
			return err
		}
		if err := l.run(spec, t, &r); err != nil {
			return err
		}
	}
	return nil
}

// gone reports a run that was deleted.
func gone(err error) bool {
	fe, ok := errors.AsType[*forgeapi.Error](err)
	return ok && fe.Kind == forgeapi.KindNotFound
}

func (l *look) run(spec *rule.Spec, t *rule.Trigger, r *forgeapi.Run) error {
	key := strconv.FormatInt(r.Ref.ID, 10)
	if l.again(key) || (!l.git.Outsiders && !trusted(r.Trigger)) {
		return nil
	}
	made := r.CreatedAt.Unix()
	l.saw(r.CreatedAt)
	if r.State != forgeapi.RunCompleted {
		if len(l.next.Open) == maxOpen {
			return errTooManyOpen
		}
		l.next.Open = append(l.next.Open, r.Ref.ID)
		return nil
	}
	fresh := l.fresh(key, made)
	result := resultOf(r.Conclusion)
	if (!fresh && !slices.Contains(l.last.Open, r.Ref.ID)) || !slices.Contains(l.git.Results, result) {
		return nil
	}
	ev := rule.RunConcluded{
		Repo: l.git.Repo, URL: r.WebURL, Title: r.Title, Branch: r.Branch, Workflow: r.WorkflowPath, WorkflowName: r.Name,
		RunTrigger: r.Trigger.String(), HeadSHA: r.HeadSHA, Result: result, ID: r.Ref.ID, Attempt: r.StartedAt,
	}
	if ev.Attempt.IsZero() {
		// GitLab's list does not say when a pipeline started, and an ended one changes no more.
		ev.Attempt = r.UpdatedAt
	}
	l.found = append(l.found, happening{at: made, event: func() rule.QueuedEvent {
		return rule.RunConcludedEvent(*spec, *t, l.account.Forge, &ev, l.now)
	}})
	return nil
}

func resultOf(c forgeapi.CheckState) rule.RunResult {
	switch c {
	case forgeapi.CheckPassing:
		return rule.ResultSuccess
	case forgeapi.CheckFailing:
		return rule.ResultFailure
	case forgeapi.CheckCancelled:
		return rule.ResultCancelled
	default:
		return rule.ResultSkipped
	}
}

// trusted reports a run that no pull request or comment started, whose text can be a stranger's.
func trusted(t forgeapi.RunTrigger) bool {
	switch t {
	case forgeapi.TriggerPush, forgeapi.TriggerSchedule, forgeapi.TriggerManual:
		return true
	default:
		return false
	}
}
