package agent

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/cplieger/marotte/internal/workflow"
)

// The run read's summary pass yields valid JSON with no step capture left under state.root, a second
// pass changes nothing, and the revision's pass serves the same bytes indexed as IndexRead indexes them.
func FuzzSummarizedRead_idempotent(f *testing.F) {
	f.Add([]byte(`{"workflowId":"wf","state":{"status":"running","root":{"nodeId":"wf","type":"sequence","children":[` +
		`{"capturedOutput":"a\nb\nc\nd","nodeId":"s","type":"step"},` +
		`{"nodeId":"w","type":"watch","capturedOutput":"{\"status\":\"exited\"}"},` +
		`{"nodeId":"r","type":"repeat","children":[{"nodeId":"r#0","iteration":0,"type":"sequence","children":[` +
		`{"nodeId":"b","type":"step","capturedOutput":"\u00e9\u00e9"}]}]}]}},"nodePlan":{"capturedOutput":"kept"}}`))
	f.Add([]byte(`{"state":null}`))
	f.Add([]byte(`{"state":{"root":{"type":"step","capturedOutput":7,"children":"none"}}}`))
	f.Add([]byte(`[1,2]`))
	// Members whose names differ in case are other members to kiro-cli and to the browser, so they stay.
	f.Add([]byte(`{"stAte":{"root":{"Children":[{"CApturedOutput":"0"}]}}}`))
	f.Add([]byte(`{"state":{"root":{"children":[{"CApturedOutput":"0"}]}}}`))
	f.Fuzz(func(t *testing.T, in []byte) {
		if !json.Valid(in) {
			return
		}
		out, err := summarizedRead(in)
		if err != nil {
			return
		}
		if !json.Valid(out) {
			t.Fatalf("summarizedRead(%q) = %q, not JSON", in, out)
		}
		again, err := summarizedRead(out)
		if err != nil || !bytes.Equal(again, out) {
			t.Fatalf("a second pass over %q gave %q (%v)", out, again, err)
		}
		served, ix, ixErr := workflow.CopyIndexed(in, summarizeCapture)
		want, wantErr := workflow.IndexRead(out)
		if !bytes.Equal(served, out) || (ixErr == nil) != (wantErr == nil) || (ixErr == nil && !reflect.DeepEqual(ix, want)) {
			t.Fatalf("the revision's pass over %q served %q indexed %+v (%v), want %q indexed %+v (%v)",
				in, served, ix, ixErr, out, want, wantErr)
		}
		assertNoStepCapture(t, membersOf(membersOf(out)["state"])["root"])
	})
}

// membersOf is raw's members by their exact names, nil for anything but an object. A struct would match names whatever
// their case.
func membersOf(raw json.RawMessage) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m
}

// assertNoStepCapture fails for a node under raw, other than a watch, carrying a string capture.
func assertNoStepCapture(t *testing.T, raw json.RawMessage) {
	t.Helper()
	n := membersOf(raw)
	var kind string
	_ = json.Unmarshal(n["type"], &kind)
	if capture := n["capturedOutput"]; kind != "watch" && len(capture) > 0 && capture[0] == '"' {
		t.Fatalf("a %q node kept its capture: %s", kind, raw)
	}
	var children []json.RawMessage
	_ = json.Unmarshal(n["children"], &children)
	for _, c := range children {
		assertNoStepCapture(t, c)
	}
}

// A watch keeps its capture however its type is escaped, and a member whose name differs in case is not a capture.
func TestSummarizedRead_KeepsAWatchsCaptureAndForeignMembers(t *testing.T) {
	t.Parallel()
	const in = `{"state":{"root":{"children":[{"type":"w\u0061tch","capturedOutput":"kept"},{"CApturedOutput":"kept"}]}}}`
	out, err := summarizedRead([]byte(in))
	if err != nil {
		t.Fatalf("summarizedRead: %v", err)
	}
	const want = `{"state":{"root":{"children":[{"type":"watch","capturedOutput":"kept"},{"CApturedOutput":"kept"}]}}}`
	if string(out) != want {
		t.Errorf("summarizedRead = %s, want both members kept: %s", out, want)
	}
}
