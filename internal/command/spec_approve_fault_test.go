package command

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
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

			if statusOf(err) != http.StatusServiceUnavailable {
				t.Errorf("status = %d, want 503 (body %s)", statusOf(err), errText(err))
			}
			if len(approvals.calls) != 0 || len(bus.events) != 0 {
				t.Errorf("an unread spec recorded %+v and broadcast %d frames", approvals.calls, len(bus.events))
			}
		})
	}
}
