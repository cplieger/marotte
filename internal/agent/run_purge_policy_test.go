package agent

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/tabs"
)

var fourteenDays = RunRetention{Window: 14 * 24 * time.Hour, Enabled: true}

// sweepOrphanLogs runs one orphaned run-log sweep pass under p, as runLogSweepPace after the last removing pass.
func sweepOrphanLogs(t *testing.T, h *Runtime, p RunRetention) RunPurgeResult {
	t.Helper()
	h.runs.logSweep.pace.mark(time.Time{})
	return h.SweepOrphanRunLogs(t.Context(), p)
}

// failLogRemoval makes freeing workflowID's run log fail, as a log entry the store cannot write does.
func failLogRemoval(t *testing.T, h *Runtime, workflowID string) {
	t.Helper()
	h.runs.store = &failingLogStore{Reaper: h.sessionReaper, id: workflowID}
}

// failingLogStore is the rig's run store refusing to free one run's log.
type failingLogStore struct {
	*kirosession.Reaper
	id string
}

func (s *failingLogStore) FreeRunLog(id string) (bool, error) {
	if id == s.id {
		return false, &fs.PathError{Op: "renameat2", Path: id, Err: syscall.EBUSY}
	}
	return s.Reaper.FreeRunLog(id)
}

// diskRig is a runtime whose kiro-cli store is a temp KIRO_HOME: run states under sessions/b1/workflows, step
// folders under sessions/steps, leases under session-leases, as kiro-cli lays them out.
type diskRig struct {
	h                       *Runtime
	rig                     *deleteRig
	tabs                    *tabs.Store
	home, sessions, workDir string
}

func newDiskRig(t *testing.T, opts ...Option) *diskRig {
	t.Helper()
	st, err := tabs.NewStore(t.TempDir(), settings.DefaultHistoryWindow)
	if err != nil {
		t.Fatalf("Setup: tabs.NewStore: %v", err)
	}
	return newDiskRigOver(t, st, opts...)
}

func newDiskRigOver(t *testing.T, st *tabs.Store, opts ...Option) *diskRig {
	t.Helper()
	home, workDir := t.TempDir(), t.TempDir()
	sessions := filepath.Join(home, "sessions")
	mkdirAll(t, sessions)
	// The reaper reads the runtime's chats as composition wires them; h is set before any removal can read it.
	var h *Runtime
	holds := func() ([]string, error) {
		scan := h.chatStore.SessionOwners(context.Background())
		return scan.Holds()
	}
	h, rig := newEngineRigAt(t, workDir, map[string]json.RawMessage{methodKiroWorkflowList: purgeRuns(t)}, nil, nil, st,
		append([]Option{WithSessionReaper(attachedReaper(t, sessions, workDir, holds))}, opts...)...)
	return &diskRig{h: h, rig: rig, tabs: st, home: home, sessions: sessions, workDir: workDir}
}

// diskRun is one run as kiro-cli stores it.
type diskRun struct {
	ended         time.Time
	id, status    string
	parent        string
	stopInitiator string
	// cleanup, when set, is checkpoint-cleanup.json's phase, written cleanupAfter past the state's mtime.
	cleanup      string
	cleanupAfter time.Duration
	steps        []string
}

func (d *diskRig) runDir(id string) string { return filepath.Join(d.sessions, "b1", "workflows", id) }

func (d *diskRig) stepDir(id string) string { return filepath.Join(d.sessions, "steps", id) }

// write lays r out: its state (root.endedAt only on completion, as kiro-cli writes it), sessions.json and its step
// folders, the state's mtime at r.ended.
func (d *diskRig) write(t *testing.T, r diskRun) {
	t.Helper()
	dir := d.runDir(r.id)
	mkdirAll(t, dir)
	children := []map[string]any{}
	list := []map[string]any{}
	for _, sid := range r.steps {
		children = append(children, map[string]any{"nodeId": "n-" + sid, "type": "step", "sessionId": sid})
		list = append(list, map[string]any{"sessionId": sid})
		mkdirAll(t, d.stepDir(sid))
		rec := `{"id":"` + sid + `","workspacePaths":["` + d.workDir + `","/data"],"_meta":{"kiro":{"workflow":{"workflowId":"` + r.id + `"}}}}`
		writeTestFile(t, filepath.Join(d.stepDir(sid), "session.json"), rec)
	}
	root := map[string]any{"nodeId": "root", "type": "sequence", "status": r.status, "children": children}
	if r.status == "completed" {
		root["endedAt"] = r.ended.UTC().Format(time.RFC3339Nano)
	}
	state := map[string]any{
		"workflowId": r.id, "status": r.status, "parentSessionId": r.parent, "root": root, "workspacePath": d.workDir,
	}
	if r.stopInitiator != "" {
		state["stopInitiator"] = r.stopInitiator
	}
	raw, _ := json.Marshal(state)
	statePath := filepath.Join(dir, "workflow-state.json")
	writeTestFile(t, statePath, string(raw))
	rawList, _ := json.Marshal(map[string]any{"workflowId": r.id, "sessions": list})
	writeTestFile(t, filepath.Join(dir, "sessions.json"), string(rawList))
	setTestMtime(t, statePath, r.ended)
	if r.cleanup != "" {
		p := filepath.Join(dir, "checkpoint-cleanup.json")
		writeTestFile(t, p, `{"version":1,"workflowId":"`+r.id+`","cleanup":{"phase":"`+r.cleanup+`"}}`)
		setTestMtime(t, p, r.ended.Add(r.cleanupAfter))
	}
}

// liveStamp is a beat or lease stamp of this process, which kiro-cli's rule reads as live.
func liveStamp(t *testing.T) string {
	t.Helper()
	host, _ := os.Hostname()
	return `{"v":1,"pid":` + strconv.Itoa(os.Getpid()) + `,"parentPid":1,"hostId":"` + host + `"}`
}

// runRemoved reports whether r's run dir is gone from kiro-cli's view.
func (d *diskRig) runRemoved(t *testing.T, id string) bool {
	t.Helper()
	info, err := os.Lstat(d.runDir(id))
	return err != nil || !info.IsDir()
}

// lapseClaim ages the run.claim a kept or trimmed run's removal left at id past KAS's TTL, as the time before the
// next pass would: a published claim is never removed, it lapses.
func (d *diskRig) lapseClaim(t *testing.T, id string) {
	t.Helper()
	at := time.Now().Add(-time.Minute)
	if err := os.Chtimes(filepath.Join(d.runDir(id), "run.claim"), at, at); err != nil {
		t.Fatalf("Setup: lapse the claim: %v", err)
	}
}

func (d *diskRig) stepExists(t *testing.T, id string) bool {
	t.Helper()
	_, err := os.Stat(d.stepDir(id))
	return err == nil
}

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	mkdirAll(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("Setup: write %s: %v", path, err)
	}
}

func setTestMtime(t *testing.T, path string, at time.Time) {
	t.Helper()
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatalf("Setup: chtimes %s: %v", path, err)
	}
}

// hookedStore is the rig's run store with a hook before each removal, for an interleaving the test chooses.
type hookedStore struct {
	*kirosession.Reaper
	before func(workflowID string, opts *kirosession.RemoveOptions)
}

func (s *hookedStore) RemoveFinishedRun(id string, endedBefore kirosession.R, opts kirosession.RemoveOptions) (kirosession.RunRemoval, error) {
	if s.before != nil {
		s.before(id, &opts)
	}
	return s.Reaper.RemoveFinishedRun(id, endedBefore, opts)
}

// hook installs before on d's store.
func (d *diskRig) hook(before func(workflowID string, opts *kirosession.RemoveOptions)) {
	d.h.runs.store = &hookedStore{Reaper: d.h.sessionReaper, before: before}
}

// inspectable makes kiro-cli's inspect answer id as a completed run launched from parent, as a tab open reads it.
func (d *diskRig) inspectable(id, parent string) {
	d.rig.setAnswer(func(method string, params map[string]any) (json.RawMessage, bool, error) {
		if got, _ := params[keyWorkflowID].(string); method != methodKiroWorkflowInspect || got != id {
			return nil, false, nil
		}
		return withRunOrigin(inspectOf(id, marotte.RunStatusCompleted, daysAgo(8)), parent, ""), true, nil
	})
}
