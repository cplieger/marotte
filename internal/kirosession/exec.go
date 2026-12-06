package kirosession

import (
	"encoding/json"
	"time"
)

// Exec is one execution of a run as its state shows it: the root node, its start, and the latest KAS-written
// timestamp anywhere in the state tree.
type Exec struct {
	NodeID    string `json:"node_id"`
	StartedAt string `json:"started_at,omitempty"`
	MaxLatest int64  `json:"max_latest"`
}

// The node members KAS stamps.
const (
	keyStartedAt = "startedAt"
	keyEndedAt   = "endedAt"
)

// execOf reads a decoded root's node id and startedAt, and the latest startedAt or endedAt of any node in tree.
func execOf(root map[string]json.RawMessage, tree any) Exec {
	var x Exec
	_ = json.Unmarshal(root["nodeId"], &x.NodeID)
	_ = json.Unmarshal(root[keyStartedAt], &x.StartedAt)
	x.MaxLatest = latestIn(tree)
	return x
}

func latestIn(v any) int64 {
	var out int64
	switch n := v.(type) {
	case map[string]any:
		for k, child := range n {
			if s, ok := child.(string); ok && (k == keyStartedAt || k == keyEndedAt) {
				if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
					out = max(out, t.UnixNano())
				}
				continue
			}
			out = max(out, latestIn(child))
		}
	case []any:
		for _, child := range n {
			out = max(out, latestIn(child))
		}
	}
	return out
}

// newExecution reports whether a read proves a new execution against prev: a non-terminal read, a later latest
// timestamp, or a root startedAt present in both and changed. A claimless write-back only adds a missing
// startedAt, so it never proves one.
func newExecution(prev Exec, read *RunState) bool {
	switch {
	case !finishedStatus(read.Status), read.Exec.MaxLatest > prev.MaxLatest:
		return true
	}
	return prev.StartedAt != "" && read.Exec.StartedAt != "" && read.Exec.StartedAt != prev.StartedAt
}
