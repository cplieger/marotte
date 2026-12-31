package command

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/specapproval"
)

// An unread document is a retryable 503: never a 404, and never an approval of a design
// read beside a tasks.md the server could not read.
func TestCmdApproveSpecPhase_AnUnreadableSpecIsUnavailable(t *testing.T) {
	cases := map[string]map[string]string{
		"sole tasks.md unreadable":          {},
		"tasks.md unreadable beside design": {"design.md": "# Design\n"},
	}
	for name, docs := range cases {
		t.Run(name, func(t *testing.T) {
			ws, hashes := seedSpec(t, docs)
			tasks := filepath.Join(ws.Dir, ".kiro", "specs", "demo", "tasks.md")
			if err := os.Symlink("tasks.md", tasks); err != nil {
				t.Fatalf("Setup: symlink: %v", err)
			}
			approvals := &fakeApprovals{}
			bus := &capturingBus{}
			hash := hashes["design.md"]
			if hash == "" {
				hash = strings.Repeat("0", 64)
			}

			_, err := cmdApproveSpecPhase(t.Context(), approvals, ws, bus, approveReq(t, ".kiro/specs/demo", "design", hash))

			if statusOf(err) != http.StatusServiceUnavailable || reasonOf(err) != reasonSpecUnreadable {
				t.Errorf("answer = %d %q, want 503 %s (body %s)", statusOf(err), reasonOf(err), reasonSpecUnreadable, errText(err))
			}
			if len(approvals.calls) != 0 || len(bus.events) != 0 {
				t.Errorf("an unread spec recorded %+v and broadcast %d frames", approvals.calls, len(bus.events))
			}
		})
	}
}

// One unread repository tree leaves only its own specs unknown: approving a spec in a tree that
// was read, or under a repository proven to hold no .kiro, is still a 404.
func TestCmdApproveSpecPhase_AnUnreadRepoTreeLeavesOtherTreesAnswerable(t *testing.T) {
	ws, _ := seedSpec(t, map[string]string{"tasks.md": "- [ ] 1. Do\n"})
	if err := os.MkdirAll(filepath.Join(ws.Dir, "beta"), 0o750); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := os.Symlink(".kiro", filepath.Join(ws.Dir, "beta", ".kiro")); err != nil {
		t.Fatalf("Setup: symlink: %v", err)
	}
	hash := strings.Repeat("0", 64)
	type answer struct {
		status int
		reason string
	}
	for dir, want := range map[string]answer{
		".kiro/specs/missing":    {http.StatusNotFound, ""},
		"gamma/.kiro/specs/demo": {http.StatusNotFound, ""},
		"beta/.kiro/specs/demo":  {http.StatusServiceUnavailable, reasonSpecUnreadable},
	} {
		_, err := cmdApproveSpecPhase(t.Context(), &fakeApprovals{}, ws, &capturingBus{}, approveReq(t, dir, "tasks", hash))
		if got := (answer{statusOf(err), reasonOf(err)}); got != want {
			t.Errorf("approve %s: answer = %+v, want %+v (body %s)", dir, got, want, errText(err))
		}
	}
}

func TestCmdApproveSpecPhase_WithoutTheStoreApprovalsAreUnavailable(t *testing.T) {
	ws, hashes := seedSpec(t, map[string]string{"design.md": "# Design\n"})
	bus := &capturingBus{}

	_, err := cmdApproveSpecPhase(t.Context(), &fakeApprovals{err: specapproval.ErrShut}, ws, bus,
		approveReq(t, ".kiro/specs/demo", "design", hashes["design.md"]))

	if statusOf(err) != http.StatusServiceUnavailable || reasonOf(err) != reasonApprovalsUnread {
		t.Errorf("answer = %d %q, want 503 %s (body %s)", statusOf(err), reasonOf(err), reasonApprovalsUnread, errText(err))
	}
	if len(bus.events) != 0 {
		t.Errorf("an unrecorded approval broadcast %d frames", len(bus.events))
	}
}
