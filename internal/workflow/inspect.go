package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// Inspect is one decoded `_kiro/workflow/inspect` reply. OK is false for a reply with no readable
// state, which a reader must treat as "unknown", never as "nothing is waiting". Pending counts the
// top-level steps of the queued plan revision: 0 when none is queued, -1 when the reply's
// pendingSteps is not an array. Retry is retryableOf(State), decided once at decode so a held
// reply's reader never walks the tree.
type Inspect struct {
	State   *State
	Pending int
	Retry   Retryable
	OK      bool
}

// ErrOtherRun means an inspect reply described a run other than the one asked for, or named none: nothing in it is
// about that run.
var ErrOtherRun = errors.New("the inspect reply names another run")

// errNoState means an inspect reply carried no state: it proves nothing about the run, present or absent.
var errNoState = errors.New("decode inspect: the reply has no state")

// NamesRun reports whether raw is a reply about workflowID: it carries a state and names that run (namesRun).
// It decodes only the ids, so a drift in any other field leaves the reply about the run.
func NamesRun(workflowID string, raw json.RawMessage) error {
	var res struct {
		State *struct {
			WorkflowID string `json:"workflowId"`
		} `json:"state"`
		WorkflowID string `json:"workflowId"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return fmt.Errorf("decode inspect: %w", err)
	}
	if res.State == nil {
		return errNoState
	}
	return namesRun(workflowID, res.WorkflowID, res.State.WorkflowID)
}

// namesRun checks the run ids an inspect reply carries, on the reply and on its state: each one present must be
// workflowID, and at least one must be. A reply that fails it describes no run we asked about, so nothing in it
// (a missing step, a missing capture) is evidence of absence.
func namesRun(workflowID, replyID, stateID string) error {
	for _, got := range []string{stateID, replyID} {
		if got != "" && got != workflowID {
			return fmt.Errorf("%w: asked %q, got %q", ErrOtherRun, workflowID, got)
		}
	}
	if replyID == "" && stateID == "" {
		return fmt.Errorf("%w: asked %q, the reply names none", ErrOtherRun, workflowID)
	}
	return nil
}

// DecodeInspect decodes the reply to an inspect of workflowID; the returned State always names
// workflowID. A syntax error, a type error in any decoded field, a missing state, or a reply naming
// another run, none, or two disagreeing ones answers a not-OK Inspect and the reason.
func DecodeInspect(workflowID string, raw json.RawMessage) (Inspect, error) {
	var res inspectResult
	if err := json.Unmarshal(raw, &res); err != nil {
		// A drifted field must not hide that the reply is about another run: callers refuse only ErrOtherRun.
		if other := NamesRun(workflowID, raw); errors.Is(other, ErrOtherRun) {
			return Inspect{}, other
		}
		return Inspect{}, fmt.Errorf("decode inspect: %w", err)
	}
	if res.State == nil {
		return Inspect{}, errNoState
	}
	if err := namesRun(workflowID, res.WorkflowID, res.State.WorkflowID); err != nil {
		return Inspect{}, err
	}
	// Every ask's identity is built from the state's id.
	res.State.WorkflowID = workflowID
	return Inspect{State: res.State, Pending: pendingCount(res.PendingSteps), Retry: retryableOf(res.State), OK: true}, nil
}

func pendingCount(raw json.RawMessage) int {
	if len(raw) == 0 || string(raw) == jsonNull {
		return 0
	}
	var steps []json.RawMessage
	if err := json.Unmarshal(raw, &steps); err != nil {
		return -1
	}
	return len(steps)
}

const (
	statusRunning     = "running"
	statusPaused      = "paused"
	statusCompleted   = "completed"
	statusPending     = "pending"
	statusFailed      = "failed"
	statusAborted     = "aborted"
	signalSuccess     = "success"
	signalError       = "error"
	attentionQuestion = "question"
	nodeTypeStep      = "step"
)

// visit is one node of a state tree with its wire path.
type visit struct {
	n    *node
	path []string
}

// nodes walks every node of a run's tree in pre-order. Each path is a fresh slice: appending onto
// trail would let siblings share its spare capacity and overwrite each other's last segment.
func nodes(s *State) []visit {
	if s == nil || s.Root == nil {
		return nil
	}
	var out []visit
	var walkAll func(n, parent *node, trail []string)
	walkAll = func(n, parent *node, trail []string) {
		path := make([]string, 0, len(trail)+1)
		path = append(path, trail...)
		path = append(path, pathSegment(n, parent))
		out = append(out, visit{n: n, path: path})
		for i := range n.Children {
			walkAll(&n.Children[i], n, path)
		}
	}
	walkAll(s.Root, nil, nil)
	return out
}

// Retryable is whether KAS's whole-run retry would reset a node of a run's tree.
type Retryable int

const (
	// RetryableUnknown is a tree marotte could not read, so only KAS can decide.
	RetryableUnknown Retryable = iota
	// RetryableNone is a tree with no failed or aborted node, whose retry KAS refuses.
	RetryableNone
	// RetryableSome is a tree with a failed or aborted node, which KAS's retry resets.
	RetryableSome
)

// retryStatuses are the node statuses KAS's resetFailedNodesRecursive resets; kascap's census pins them to the bundle.
var retryStatuses = []string{statusFailed, statusAborted}

// retryableOf mirrors KAS's resetFailedNodesRecursive: Some when any node of the tree, the root included, is failed or
// aborted, None when none is, and Unknown for a nil state or a state with no tree.
func retryableOf(s *State) Retryable {
	if s == nil || s.Root == nil {
		return RetryableUnknown
	}
	if anyRetryable(s.Root) {
		return RetryableSome
	}
	return RetryableNone
}

// anyRetryable reports whether n or a node below it has a status KAS's retry resets.
func anyRetryable(n *node) bool {
	if slices.Contains(retryStatuses, n.Status) {
		return true
	}
	for i := range n.Children {
		if anyRetryable(&n.Children[i]) {
			return true
		}
	}
	return false
}

// RetryableOfRoot is retryableOf over a raw `state.root`: Unknown when it is absent, null or of another shape.
func RetryableOfRoot(raw json.RawMessage) Retryable {
	if len(raw) == 0 || string(raw) == "null" {
		return RetryableUnknown
	}
	var root node
	if json.Unmarshal(raw, &root) != nil {
		return RetryableUnknown
	}
	return retryableOf(&State{Root: &root})
}

// StepRecord is KAS's own record of how one step node stands: its status and completion signal, verbatim.
type StepRecord struct {
	Status string
	// CompletionSignal is "" when the step signalled nothing.
	CompletionSignal string
	SessionID        string
}

// Succeeded reports whether KAS completed the step on a success signal: a send_message success, or
// update_workflow's recorded handoff (writeHandoffCompletion, kiro-cli 2.32.0).
func (r StepRecord) Succeeded() bool {
	return r.Status == statusCompleted && r.CompletionSignal == signalSuccess
}

// Completed reports whether KAS's node status is `completed`, signalled or not.
func (r StepRecord) Completed() bool {
	return r.Status == statusCompleted
}

// Ended reports whether KAS's node status is final: any but running, paused, pending or none, which can still
// complete.
func (r StepRecord) Ended() bool {
	switch r.Status {
	case "", statusRunning, statusPaused, statusPending:
		return false
	}
	return true
}

// StepRecords indexes every step node of a run's tree by its PathKey; nil for a state with no tree.
func StepRecords(s *State) map[string]StepRecord {
	all := nodes(s)
	if all == nil {
		return nil
	}
	out := make(map[string]StepRecord)
	for _, v := range all {
		if v.n.Type == nodeTypeStep {
			out[PathKey(v.path)] = StepRecord{Status: v.n.Status, CompletionSignal: v.n.CompletionSignal, SessionID: v.n.SessionID}
		}
	}
	return out
}

// waits is the one wait predicate: KAS admits an answer to a paused step with a session, and its park
// record is the question entry with no toolCallId. An entry with one is a request decision the step's
// session holds, which the chat's pending tracker already shows.
func (n *node) waits() bool {
	return n.Status == statusPaused && n.SessionID != "" && n.parkWait() != nil
}

// parkWait is the node's park record, nil when it has none.
func (n *node) parkWait() *attentionEntry {
	for i := range n.Attention {
		if a := &n.Attention[i]; a.Kind == attentionQuestion && a.ToolCallID == "" {
			return a
		}
	}
	return nil
}
