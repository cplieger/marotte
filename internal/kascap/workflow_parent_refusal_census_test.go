package kascap

import (
	"regexp"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

const workflowSource = "../workflow/workflow.go"

// TestWorkflowParentRefusalsMatchTheBundle pins what an attached launch's refusals key on: the classes workflow/new
// stamps on a parent session it does not hold or that has no workspace roots, and the mode id it refuses a parent
// in. A release that renames one would turn a typed refusal into a plain 400.
func TestWorkflowParentRefusalsMatchTheBundle(t *testing.T) {
	classes := []string{
		declaredConst(t, workflowSource, "SessionUnknownClass"),
		declaredConst(t, workflowSource, "SessionRootlessClass"),
	}
	autonomous := regexp.MustCompile(`===` + regexp.QuoteMeta(`"`+marotte.AutonomousModeID+`"`) +
		`\)throw new [\w$]+\("_kiro/workflow/new: workflows are unavailable in autonomous mode`)
	forEachBundle(t, func(t *testing.T, b bundle) {
		for _, class := range classes {
			if !strings.Contains(b.src, `name="`+class+`";`) {
				t.Errorf("the bundle declares no error class %q, which workflow.go names. Bundle: %s", class, b.path)
			}
		}
		if n := len(autonomous.FindAllString(b.src, -1)); n != 1 {
			t.Errorf("workflow/new's refusal of a parent in mode %q: found %d, want 1. Bundle: %s",
				marotte.AutonomousModeID, n, b.path)
		}
	})
}
