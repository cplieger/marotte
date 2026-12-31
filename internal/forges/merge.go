package forges

import (
	"context"
	"maps"
	"sync"
	"time"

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
	placeUnknown = "unknown"
	placeNone    = "none"
	enqueued     = "enqueued"
)

var noPlace = queuePlace{state: placeNone, position: -1}

func queuePlaceOf(e *queues.Entry) queuePlace { return queuePlace{e.State.String(), e.Position} }

func trainPlaceOf(e *trains.Entry) queuePlace { return queuePlace{e.State.String(), e.Position} }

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
	// ticket reads the end of a merge the site took to do in the background.
	ticket forgeapi.MergeTicket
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
		return mergeAnswer{refusal: o.Refusal, state: state, place: noPlace, ticket: o.Ticket}, err
	case c.Caps().Family == forgeapi.FamilyGitLab && req.path == pathQueue:
		o, err := trains.Merge(ctx, c.Client, repo, pr.Number, trains.Request{
			HeadSHA: req.HeadSHA, BaseRef: req.BaseRef, RepoForgeID: req.RepoForgeID, Intent: req.Intent, AutoMerge: req.AutoMerge,
		})
		return mergeAnswer{refusal: o.Refusal, state: o.State.String(), place: trainPlaceOf(&o.Entry)}, err
	}
	r := queues.Request{
		HeadSHA: req.HeadSHA, BaseRef: req.BaseRef, RepoForgeID: req.RepoForgeID, Strategy: req.Strategy, Intent: req.Intent,
		Queue: req.path == pathQueue, AutoMerge: req.AutoMerge, ArmLatestHead: req.ArmLatestHead,
	}
	if s := req.stack; s != nil {
		r.Trunk, r.MergesWith, r.MergesWithHeads = s.Trunk, s.MergesWith, s.Heads
	}
	o, err := queues.Merge(ctx, c.Client, repo, pr.Number, r)
	return mergeAnswer{refusal: o.Refusal, state: o.State.String(), place: queuePlaceOf(&o.Entry), ticket: o.Ticket}, err
}

// MergeEnd asks what became of the merge t stands for. The answer holds a ticket while the site is still at it, and a
// refusal only where the site gave it up.
func (c client) MergeEnd(ctx context.Context, repo forgeapi.RepoRef, pr forgeapi.PRRef, repoForgeID int64, t forgeapi.MergeTicket) (mergeAnswer, error) {
	o, err := queues.Status(ctx, c.Client, repo, pr.Number, repoForgeID, t)
	end := mergeAnswer{state: o.State.String(), place: queuePlaceOf(&o.Entry), ticket: o.Ticket}
	if o.State == queues.OutcomeRefused {
		end.refusal = o.Refusal
	}
	return end, err
}

// heldMerges are the merges that sites do in the background, by pull request, each until the next try. They stand in memory
// alone: after a restart the list still tells which of them happened.
type heldMerges struct {
	by map[string]heldMerge
	mu sync.Mutex
}

type heldMerge struct {
	at     time.Time
	ticket forgeapi.MergeTicket
	// refused is why the site gave it up; nothing is asked after that.
	refused string
}

// askedFor is how long a merge is held at the most.
const askedFor = time.Hour

// begin holds a new try for key by its ticket, "" for one with none, in place of the one before.
func (h *heldMerges) begin(key string, t forgeapi.MergeTicket) {
	h.mu.Lock()
	defer h.mu.Unlock()
	maps.DeleteFunc(h.by, func(_ string, m heldMerge) bool { return time.Since(m.at) > askedFor })
	if h.by == nil {
		h.by = map[string]heldMerge{}
	}
	h.by[key] = heldMerge{ticket: t, at: time.Now()}
}

func (h *heldMerges) of(key string) heldMerge {
	h.mu.Lock()
	defer h.mu.Unlock()
	if m := h.by[key]; time.Since(m.at) <= askedFor {
		return m
	}
	return heldMerge{}
}

// learn puts next in place of was, unless another try or another reader came first.
func (h *heldMerges) learn(key string, was, next heldMerge) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.by[key] == was {
		h.by[key] = next
	}
}
