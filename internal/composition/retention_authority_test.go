package composition

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/runlease"
)

// writeFile writes body at path, creating its folders.
func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("Setup: %v", err)
	}
}

// A removal a previous process left open is finished when the next process attaches, before any retention pass:
// the step and the lease row another copy of the run kept are taken once that copy is gone.
func TestAttachRemovals_SettlesAnOpenRemovalAtBoot(t *testing.T) {
	root := t.TempDir()
	cfg, home, work := filepath.Join(root, "config"), filepath.Join(root, "home"), filepath.Join(root, "work")
	sessions := filepath.Join(home, "sessions")
	for _, d := range []string{cfg, sessions, work} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("Setup: %v", err)
		}
	}
	ended := time.Now().Add(-400 * 24 * time.Hour).UTC().Format(time.RFC3339Nano)
	state, _ := json.Marshal(map[string]any{
		"workflowId": "wf_1", "status": "completed", "parentSessionId": "sess_host", "workspacePath": work,
		"root": map[string]any{
			"nodeId": "root", "type": "sequence", "status": "completed", "endedAt": ended,
			"children": []map[string]any{{"nodeId": "n1", "type": "step", "sessionId": "sess_s1"}},
		},
	})
	writeFile(t, filepath.Join(sessions, "b1", "workflows", "wf_1", "workflow-state.json"), string(state))
	writeFile(t, filepath.Join(sessions, "b1", "workflows", "wf_1", "sessions.json"),
		`{"workflowId":"wf_1","sessions":[{"sessionId":"sess_s1"}]}`)
	step := filepath.Join(sessions, "steps", "sess_s1")
	writeFile(t, filepath.Join(step, "session.json"),
		`{"id":"sess_s1","workspacePaths":["`+work+`"],"_meta":{"kiro":{"workflow":{"workflowId":"wf_1"}}}}`)
	copyDir := filepath.Join(sessions, "b2", "workflows", "wf_1")
	writeFile(t, filepath.Join(copyDir, "workflow-state.json"),
		`{"status":"completed","workspacePath":"/elsewhere","root":{"children":[{"sessionId":"sess_s1"}]}}`)
	roots := &heldRoots{full: map[string]string{roleConfigDir: cfg, roleKiroHome: home}}
	ctx := context.Background()
	leases := openRunLeaseStore(cfg)
	started := time.Now().Add(-400 * 24 * time.Hour).UTC()
	if err := leases.Put(ctx, &runlease.Lease{WorkflowID: "wf_1", StartedAt: started, Origin: runlease.OriginManual}); err != nil {
		t.Fatalf("Setup: Put lease: %v", err)
	}

	first := kirosession.New(sessions, work)
	stop := attachRemovals(ctx, roots, cfg, home, first, leases, nil)
	if _, err := first.RemoveFinishedRun("wf_1", kirosession.AnyEnd, kirosession.RemoveOptions{ScanComplete: true}); err != nil {
		stop()
		t.Fatalf("Setup: RemoveFinishedRun = %v", err)
	}
	stop()
	if _, err := os.Stat(step); err != nil {
		t.Fatalf("Setup: the step moved while another copy named it: %v", err)
	}
	if _, ok := leases.Get("wf_1"); !ok {
		t.Fatal("Setup: the lease was released while another copy of the run existed")
	}
	if err := os.RemoveAll(copyDir); err != nil {
		t.Fatal(err)
	}

	second := kirosession.New(sessions, work)
	stop = attachRemovals(ctx, roots, cfg, home, second, leases, nil)
	defer stop()

	if _, err := os.Stat(step); err == nil {
		t.Error("the step the open removal owes is still in place after the next boot's attach, want it moved")
	}
	if _, ok := leases.Get("wf_1"); ok {
		t.Error("the lease row the open removal recorded is still held after the next boot's attach, want it released")
	}
}
