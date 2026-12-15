package kascap

import (
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

const workflowSource = "../workflow/workflow.go"

// autonomousRefusalRe is workflow/new's refusal of a parent in autonomous mode; group 1 is what the mode is compared
// with, the mode id's literal or a constant bound to it.
var autonomousRefusalRe = shortRe(`===("[a-z-]+"|` + jsIdent + `)\)throw new ` + jsIdent + `\("` + autonomousRefusalLit)

const autonomousRefusalLit = "_kiro/workflow/new: workflows are unavailable in autonomous mode"

// onlyBinding reports whether src binds id to the string value and to no other string.
func onlyBinding(src, id, value string) bool {
	values := stringBindings(src, id)
	return len(values) > 0 && !slices.ContainsFunc(values, func(v string) bool { return v != value })
}

// TestWorkflowParentRefusalsMatchTheBundle pins what an attached launch's refusals key on: the classes workflow/new
// stamps on a parent session it does not hold or that has no workspace roots, and the mode id it refuses a parent
// in. A release that renames one would turn a typed refusal into a plain 400.
func TestWorkflowParentRefusalsMatchTheBundle(t *testing.T) {
	classes := []string{
		declaredConst(t, workflowSource, "SessionUnknownClass"),
		declaredConst(t, workflowSource, "SessionRootlessClass"),
	}
	autonomous := `"` + marotte.AutonomousModeID + `"`
	forEachBundle(t, func(t *testing.T, b bundle) {
		for _, class := range classes {
			if !strings.Contains(b.src, `name="`+class+`";`) {
				t.Errorf("the bundle declares no error class %q, which workflow.go names. Bundle: %s", class, b.path)
			}
		}
		refusals := allSubmatches(b.src, findAround(autonomousRefusalRe, autonomousRefusalLit, b.src))
		if len(refusals) != 1 {
			t.Fatalf("workflow/new's refusal of a parent in autonomous mode: found %d, want 1. Bundle: %s", len(refusals), b.path)
		}
		if mode := refusals[0][1]; mode != autonomous && !onlyBinding(b.src, mode, marotte.AutonomousModeID) {
			t.Errorf("workflow/new refuses a parent whose mode equals %s, which is not bound only to %s. Bundle: %s",
				mode, autonomous, b.path)
		}
	})
}
