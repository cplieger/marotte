package workflow

import "testing"

// A repeat's pass is addressed `iter-<n>` on the wire, so a step inside one is found by that path.
func TestCaptureAt_FindsAStepInsideARepeatsPass(t *testing.T) {
	raw := []byte(`{"workflowId":"wf_1","state":{"root":{"nodeId":"wf","type":"sequence","children":[
		{"nodeId":"loop","type":"repeat","children":[
			{"nodeId":"loop#0","type":"sequence","iteration":0,"children":[{"nodeId":"build","type":"step","capturedOutput":"first"}]},
			{"nodeId":"loop#1","type":"sequence","iteration":1,"children":[{"nodeId":"build","type":"step","capturedOutput":"second"}]}
		]},
		{"nodeId":"quiet","type":"step"}
	]}}}`)

	cases := []struct {
		name  string
		path  []string
		want  string
		found bool
	}{
		{name: "the second pass", path: []string{"wf", "loop", "iter-1", "build"}, want: "second", found: true},
		{name: "the first pass", path: []string{"wf", "loop", "iter-0", "build"}, want: "first", found: true},
		{name: "a step that captured nothing", path: []string{"wf", "quiet"}, found: true},
		{name: "a pass by its node id", path: []string{"wf", "loop", "loop#1", "build"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, found, err := CaptureAt("wf_1", raw, PathKey(c.path))
			if err != nil {
				t.Fatal(err)
			}
			if found != c.found {
				t.Errorf("found = %v, want %v", found, c.found)
			}
			text := ""
			if got != nil {
				text = *got
			}
			if text != c.want {
				t.Errorf("capture = %q, want %q", text, c.want)
			}
		})
	}
}

// A reply about another run, about none, or with no state tree proves no node absent: CaptureAt errors.
func TestCaptureAt_AReplyNotAboutTheRunIsAnError(t *testing.T) {
	for name, raw := range map[string]string{
		"an empty reply":        `{}`,
		"another run's reply":   `{"workflowId":"wf_2","state":{"root":{"nodeId":"wf","type":"sequence"}}}`,
		"a reply naming no run": `{"state":{"root":{"nodeId":"wf","type":"sequence"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, found, err := CaptureAt("wf_1", []byte(raw), PathKey([]string{"wf", "x"})); err == nil {
				t.Errorf("CaptureAt = found %v, nil error; want an error", found)
			}
		})
	}
}
