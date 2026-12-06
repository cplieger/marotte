package workflow

import (
	"encoding/json"
	"testing"
)

// The expected values follow KAS 3.5.0's resetFailedNodesRecursive: a leaf is reset when failed or aborted, and a
// container whose subtree reset nothing is reset itself when failed or aborted, so the whole-run retry, which throws
// on an empty reset, refuses exactly a tree with no failed or aborted node anywhere, the root included.
func TestRetryableOf(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		root string
		want Retryable
	}{
		"a failed root with no children": {`{"nodeId":"wf_1","status":"failed"}`, RetryableSome},
		"a failed leaf under a running root": {
			`{"nodeId":"wf_1","status":"running","children":[{"nodeId":"a","status":"completed"},{"nodeId":"b","status":"failed"}]}`,
			RetryableSome,
		},
		"an aborted container over completed children": {
			`{"nodeId":"wf_1","status":"running","children":[{"nodeId":"loop","status":"aborted","children":[` +
				`{"nodeId":"a","status":"completed"}]}]}`,
			RetryableSome,
		},
		"an aborted leaf deep in the tree": {
			`{"nodeId":"wf_1","status":"running","children":[{"nodeId":"seq","status":"running","children":[` +
				`{"nodeId":"a","status":"aborted"}]}]}`,
			RetryableSome,
		},
		// runLoop's catch for a throw outside a node's own try fails the run and leaves the tree as it was.
		"a run that failed outside its steps": {
			`{"nodeId":"wf_1","status":"running","children":[{"nodeId":"a","status":"running"},{"nodeId":"b","status":"pending"}]}`,
			RetryableNone,
		},
		"every node completed, skipped or pending": {
			`{"nodeId":"wf_1","status":"completed","children":[{"nodeId":"a","status":"completed"},` +
				`{"nodeId":"b","status":"skipped"},{"nodeId":"c","status":"pending"}]}`,
			RetryableNone,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var root node
			if err := json.Unmarshal([]byte(tc.root), &root); err != nil {
				t.Fatalf("Setup: decoding the tree: %v", err)
			}
			if got := retryableOf(&State{Status: "failed", Root: &root}); got != tc.want {
				t.Errorf("retryableOf = %d, want %d", got, tc.want)
			}
		})
	}
	t.Run("no state or no tree is unknown", func(t *testing.T) {
		t.Parallel()
		if got := retryableOf(nil); got != RetryableUnknown {
			t.Errorf("retryableOf(nil) = %d, want RetryableUnknown", got)
		}
		if got := retryableOf(&State{Status: "failed"}); got != RetryableUnknown {
			t.Errorf("retryableOf(a state with no root) = %d, want RetryableUnknown", got)
		}
	})
}

func TestRetryableOfRoot(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		raw  string
		want Retryable
	}{
		"absent":                    {``, RetryableUnknown},
		"null":                      {`null`, RetryableUnknown},
		"a status of another shape": {`{"nodeId":"wf_1","status":7}`, RetryableUnknown},
		"not an object":             {`"root"`, RetryableUnknown},
		"a failed leaf":             {`{"status":"running","children":[{"status":"failed"}]}`, RetryableSome},
		"nothing failed or aborted": {`{"status":"running","children":[{"status":"running"},{"status":"pending"}]}`, RetryableNone},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := RetryableOfRoot(json.RawMessage(tc.raw)); got != tc.want {
				t.Errorf("RetryableOfRoot(%s) = %d, want %d", tc.raw, got, tc.want)
			}
		})
	}
}
