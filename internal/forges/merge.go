package forges

import (
	"context"

	"github.com/cplieger/forgeapi/v3"
	queues "github.com/cplieger/forgeapi/v3/github/merge"
	trains "github.com/cplieger/forgeapi/v3/gitlab/merge"
)

// The ways a pull request merges, PRAction.MergePath.
const (
	pathDirect  = "direct"
	pathQueue   = "queue"
	pathStack   = "stack"
	pathUnknown = "unknown"
)

func mergePathOf(a *forgeapi.ActionState) string {
	switch {
	case a.DirectMerge == forgeapi.SupportYes:
		return pathDirect
	case a.DirectMergeRefusal == forgeapi.CodeQueueRequired:
		return pathQueue
	case a.DirectMergeRefusal == forgeapi.CodeStackRequired:
		return pathStack
	}
	return pathUnknown
}

// queuePlace is where a pull request stands on its merge queue or train.
type queuePlace struct {
	state    string
	position int
}

// The words of PRAction.QueueState and MergeOutcome.State that marotte looks at itself.
const (
	placeUnknown   = "unknown"
	placeNone      = "none"
	placeMergeable = "mergeable"
	merged         = "merged"
	enqueued       = "enqueued"
)

var (
	noPlace    = queuePlace{state: placeNone, position: -1}
	queueWords = map[queues.EntryState]string{
		queues.EntryUnknown: placeUnknown, queues.EntryNone: placeNone, queues.EntryWaiting: "waiting",
		queues.EntryChecking: "checking", queues.EntryMergeable: placeMergeable, queues.EntryUnmergeable: "unmergeable",
		queues.EntryLocked: "locked",
	}
	trainWords = map[trains.EntryState]string{
		trains.EntryUnknown: placeUnknown, trains.EntryNone: placeNone, trains.EntryWaiting: "waiting",
		trains.EntryChecking: "checking", trains.EntryMergeable: placeMergeable, trains.EntryUnmergeable: "unmergeable",
		trains.EntryMerging: "merging",
	}
	queueOutcomes = map[queues.OutcomeState]string{
		queues.OutcomeUnknown: placeUnknown, queues.OutcomeMerged: merged, queues.OutcomeAccepted: "accepted",
		queues.OutcomeEnqueued: enqueued, queues.OutcomeArmed: "armed", queues.OutcomeNotQueued: "not_queued",
		queues.OutcomeRefused: "refused",
	}
	trainOutcomes = map[trains.OutcomeState]string{
		trains.OutcomeUnknown: placeUnknown, trains.OutcomeMerged: merged, trains.OutcomeEnqueued: enqueued,
		trains.OutcomeArmed: "armed", trains.OutcomeNotQueued: "not_queued", trains.OutcomeRefused: "refused",
	}
)

func queuePlaceOf(e *queues.Entry) queuePlace { return queuePlace{queueWords[e.State], e.Position} }

func trainPlaceOf(e *trains.Entry) queuePlace { return queuePlace{trainWords[e.State], e.Position} }

// mergeTarget is how a pull request merges where a queue, a train or a stack decides it.
type mergeTarget struct {
	stack *PRStack
	path  string
	place queuePlace
}

// mergeAnswer is what a merge did. refusal says why nothing merged, or that nobody knows.
type mergeAnswer struct {
	refusal *forgeapi.Error
	state   string
	place   queuePlace
}

// confirmed is the merge a person confirmed, each value as the row they saw had it.
type confirmed struct {
	stack *PRStack
	path  string
	forgeapi.MergeRequest
}

// client is a site with what one kind of site has alone: GitHub's merge queues and stacks, GitLab's merge trains.
type client struct{ *forgeapi.Client }

func (c client) MergeTarget(ctx context.Context, repo forgeapi.RepoRef, pr forgeapi.PRRef) (mergeTarget, error) {
	if c.Caps().Family == forgeapi.FamilyGitLab {
		t, err := trains.ReadTarget(ctx, c.Client, repo, pr.Number)
		return mergeTarget{path: pathOf(t.Queue), place: trainPlaceOf(&t.Entry)}, err
	}
	t, err := queues.ReadTarget(ctx, c.Client, repo, pr.Number)
	out := mergeTarget{path: pathOf(t.Queue), place: queuePlaceOf(&t.Entry)}
	if s := t.Stack; s != nil {
		out.stack = &PRStack{Trunk: s.Trunk, MergesWith: s.MergesWith, Heads: s.Heads, Readable: s.Readable}
		if !t.Queue {
			out.path = pathStack
		}
	}
	return out, err
}

func pathOf(queue bool) string {
	if queue {
		return pathQueue
	}
	return pathDirect
}

// Merge merges pr on the way the person confirmed. Another way than the site's is refused by the library before it writes.
func (c client) Merge(ctx context.Context, repo forgeapi.RepoRef, pr forgeapi.PRRef, req *confirmed) (mergeAnswer, error) {
	switch {
	case req.path != pathQueue && req.path != pathStack:
		o, err := c.MergePR(ctx, repo, pr, req.MergeRequest)
		state := o.State.String()
		if o.State == forgeapi.MergeRouted {
			state = enqueued // the site's own rules sent it there
		}
		return mergeAnswer{refusal: o.Refusal, state: state, place: noPlace}, err
	case c.Caps().Family == forgeapi.FamilyGitLab:
		o, err := trains.Merge(ctx, c.Client, repo, pr.Number, trains.Request{
			HeadSHA: req.HeadSHA, BaseRef: req.BaseRef, RepoForgeID: req.RepoForgeID, Intent: req.Intent, AutoMerge: req.AutoMerge,
		})
		return mergeAnswer{refusal: o.Refusal, state: trainOutcomes[o.State], place: trainPlaceOf(&o.Entry)}, err
	}
	r := queues.Request{
		HeadSHA: req.HeadSHA, BaseRef: req.BaseRef, RepoForgeID: req.RepoForgeID, Strategy: req.Strategy, Intent: req.Intent,
		Queue: req.path == pathQueue, AutoMerge: req.AutoMerge, ArmLatestHead: req.ArmLatestHead,
	}
	if s := req.stack; s != nil {
		r.Trunk, r.MergesWith, r.MergesWithHeads = s.Trunk, s.MergesWith, s.Heads
	}
	o, err := queues.Merge(ctx, c.Client, repo, pr.Number, r)
	return mergeAnswer{refusal: o.Refusal, state: queueOutcomes[o.State], place: queuePlaceOf(&o.Entry)}, err
}
