package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/kirosession"
	"github.com/cplieger/marotte/internal/marotte"
)

type deleteRig struct {
	results map[string]json.RawMessage
	rpcErrs map[string]*marotte.RPCError
	// onCall runs inside the fake bridge's Call, before it answers, outside mu; set it through setOnCall once the
	// rig's runtime is built, since the runtime's own calls read it.
	onCall func(method string, params map[string]any)
	// answer, set before the rig's runtime is built, answers a call in place of results, delivering its frames first,
	// when it reports true.
	answer func(method string, params map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool)
	// blockOn, set before the rig's runtime is built, holds every bridge's call of a method open (fakeBridge.blockOn).
	blockOn map[string]chan struct{}
	// refuseAfterCall, set before the rig's runtime is built, refuses every bridge's call of a method in band after
	// onCall ran (fakeBridge.refuseAfterCall).
	refuseAfterCall map[string]*marotte.RPCError
	// override, set through setAnswer at any time, answers or fails a call in place of answer and results when ok.
	override func(method string, params map[string]any) (res json.RawMessage, ok bool, err error)
	calls    []rigCall
	opened   []*fakeBridge
	mu       sync.Mutex
}

type rigCall struct {
	bridge  *fakeBridge
	params  map[string]any
	method  string
	stopped bool
}

func (r *deleteRig) factory() engineSession {
	br := newFakeBridge()
	br.callResults = r.results
	br.callRPCErrs = r.rpcErrs
	br.blockOn = r.blockOn
	br.refuseAfterCall = r.refuseAfterCall
	br.onCall = func(method string, params map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		stopped := br.isClosed()
		r.mu.Lock()
		r.calls = append(r.calls, rigCall{bridge: br, method: method, params: params, stopped: stopped})
		onCall := r.onCall
		r.mu.Unlock()
		if onCall != nil {
			onCall(method, params)
		}
		if r.answer != nil {
			if res, frames, ok := r.answer(method, params); ok {
				return res, frames, true
			}
		}
		return nil, nil, false
	}
	br.onCallFails = func(method string, params map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
		r.mu.Lock()
		override := r.override
		r.mu.Unlock()
		if override == nil {
			return nil, nil, false, nil
		}
		res, ok, err := override(method, params)
		return res, nil, ok, err
	}
	r.mu.Lock()
	r.opened = append(r.opened, br)
	r.mu.Unlock()
	return br
}

func (r *deleteRig) of(method string) []rigCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []rigCall
	for _, c := range r.calls {
		if c.method == method {
			out = append(out, c)
		}
	}
	return out
}

func (r *deleteRig) setOnCall(onCall func(method string, params map[string]any)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onCall = onCall
}

func (r *deleteRig) setAnswer(answer func(method string, params map[string]any) (json.RawMessage, bool, error)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.override = answer
}

func (r *deleteRig) methods() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.calls))
	for _, c := range r.calls {
		out = append(out, c.method)
	}
	return out
}

func newDeleteRig(t *testing.T, runs json.RawMessage, opts ...Option) (*Runtime, *testChatStore, *deleteRig) {
	t.Helper()
	rig := &deleteRig{results: map[string]json.RawMessage{
		methodKiroWorkflowList:      runs,
		methodKiroWorkflowDelete:    json.RawMessage(`{}`),
		methodKiroWorkflowCancel:    json.RawMessage(`{}`),
		marotte.MethodSessionDelete: json.RawMessage(`{}`),
		// Named for no run here, so a landed cancel's reconcile releases nothing.
		methodKiroWorkflowInspect: inspectReply(t, "wf_other", "running", ""),
	}}
	cs := newTestChatStore()
	h := newRuntimeOn(t.Context(), testReaperWorkDir, rig.engine(), cs, opts...)
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })
	awaitBoot(h)
	return h, cs, rig
}

// writeKASRunState writes the state file KAS persists for a run of testReaperWorkDir, under sessionsDir's one bucket.
func writeKASRunState(t *testing.T, sessionsDir, workflowID string, status marotte.RunStatus, parent string) {
	t.Helper()
	dir := filepath.Join(sessionsDir, "hash01", "workflows", workflowID)
	mkdirAll(t, dir)
	raw, err := json.Marshal(map[string]any{
		"workflowId": workflowID, "status": status, "parentSessionId": parent, "workspacePath": testReaperWorkDir,
	})
	if err != nil {
		t.Fatalf("Setup: marshal run state: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "workflow-state.json"), raw, 0o600); err != nil {
		t.Fatalf("Setup: write run state: %v", err)
	}
}

// errListUnanswered is a run list KAS did not answer in time, as on an engine busy walking its whole store.
var errListUnanswered = fmt.Errorf("workflow list call: %w", context.DeadlineExceeded)

// failList fails every workflow/list on rig with errListUnanswered.
func failList(rig *deleteRig) {
	rig.setAnswer(func(method string, _ map[string]any) (json.RawMessage, bool, error) {
		if method != methodKiroWorkflowList {
			return nil, false, nil
		}
		return nil, true, errListUnanswered
	})
}

// engine is a fake engine whose sessions and connection calls both come from the rig, so every call is recorded.
func (r *deleteRig) engine() *fakeEngineSource {
	lane, _ := r.factory().(*fakeBridge)
	return fakeEngineOf(r.factory, lane)
}

// insertChatSession inserts rather than opens, so openBridge's rehydrate hook does not read the inventory.
func insertChatSession(t *testing.T, h *Runtime, rig *deleteRig, chatID marotte.ChatID, sessionID string) *fakeBridge {
	t.Helper()
	br, ok := rig.factory().(*fakeBridge)
	if !ok {
		t.Fatal("Setup: the rig handed back something other than a fake")
	}
	br.sessionID = sessionID
	h.insertBridgeNow(chatID, testBridge(br, bridgeReady))
	return br
}

func deletedSessionIDs(calls []rigCall) []string {
	out := make([]string, 0, len(calls))
	for _, c := range calls {
		id, _ := c.params[marotte.KeySessionID].(string)
		out = append(out, id)
	}
	return out
}

func noRuns(t *testing.T) json.RawMessage {
	t.Helper()
	return json.RawMessage(`{"runs":[]}`)
}

// Every chain session is deleted with an engine call, before the chat's own session is closed, so KAS still holds the
// session it deletes and SessionEnd fires there.
func TestDeleteChatStateByChain_DeletesEveryChainSessionThroughTheEngine(t *testing.T) {
	t.Parallel()
	h, _, rig := newDeleteRig(t, noRuns(t))
	owner := insertChatSession(t, h, rig, "c1", "sess_cur")
	var mu sync.Mutex
	var closedAtDelete []bool
	rig.setOnCall(func(method string, _ map[string]any) {
		if method == marotte.MethodSessionDelete {
			mu.Lock()
			closedAtDelete = append(closedAtDelete, owner.isClosed())
			mu.Unlock()
		}
	})

	h.DeleteChatStateByChain(t.Context(), "c1", []string{"sess_old", "sess_cur"}, command.RunStopTabClosed)

	deletes := rig.of(marotte.MethodSessionDelete)
	if got, want := deletedSessionIDs(deletes), []string{"sess_old", "sess_cur"}; !slices.Equal(got, want) {
		t.Fatalf("DeleteChatStateByChain sent session/delete for %v, want %v", got, want)
	}
	for _, c := range deletes {
		if c.bridge == owner {
			t.Errorf("session/delete for %v rode the chat's session, want an engine call", c.params)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if slices.Contains(closedAtDelete, true) {
		t.Errorf("a session/delete arrived after the chat's session closed (%v), so SessionEnd cannot fire there", closedAtDelete)
	}
	joinInflight(h)
	if !owner.isClosed() {
		t.Error("the chat's session was not closed after its sessions were deleted")
	}
}

func TestDeleteForSessions_DeletesEveryOwnedRunWhateverItsStatus(t *testing.T) {
	t.Parallel()
	h, _, rig := newDeleteRig(t, kasRuns(t,
		map[string]any{"workflowId": "wf_done", "name": "r", "status": "completed", "parentSessionId": "sess_cur"},
		map[string]any{"workflowId": "wf_live", "name": "r", "status": "running", "parentSessionId": "sess_old"},
		map[string]any{"workflowId": "wf_foreign", "name": "r", "status": "completed", "parentSessionId": "sess_x"},
	))
	insertChatSession(t, h, rig, "c1", "sess_cur")

	h.runs.deleteForSessions(t.Context(), "c1", []string{"sess_old", "sess_cur"}, runStop{})

	var got []string
	for _, c := range rig.of(methodKiroWorkflowDelete) {
		id, _ := c.params["workflowId"].(string)
		got = append(got, id)
	}
	slices.Sort(got)
	if want := []string{"wf_done", "wf_live"}; !slices.Equal(got, want) {
		t.Errorf("DeleteForSessions deleted %v, want %v: every run the chain launched, any status, and no other", got, want)
	}
	if n := len(rig.of(methodKiroWorkflowList)); n != 1 {
		t.Errorf("DeleteForSessions read the run inventory %d times, want 1", n)
	}
}

// A chat delete whose run list goes unanswered still deletes every run the chain launched, read off the run state KAS
// keeps on disk: an unanswered list is not a chat that launched nothing.
func TestDeleteForSessions_AnUnansweredRunListDeletesTheRunsKASKeepsOnDisk(t *testing.T) {
	t.Parallel()
	sessionsDir := testSessionsDir(t)
	writeKASRunState(t, sessionsDir, "wf_done", marotte.RunStatusCompleted, "sess_cur")
	writeKASRunState(t, sessionsDir, "wf_live", marotte.RunStatusRunning, "sess_old")
	writeKASRunState(t, sessionsDir, "wf_foreign", marotte.RunStatusCompleted, "sess_x")
	h, _, rig := newDeleteRig(t, noRuns(t), WithSessionReaper(attachedReaper(t, sessionsDir, testReaperWorkDir, nil)))
	h.runs.deleteStopWindow, h.runs.deleteRetryBase = 100*time.Millisecond, 20*time.Millisecond
	failList(rig)

	h.runs.deleteForSessions(t.Context(), "c1", []string{"sess_old", "sess_cur"}, runStop{})

	if _, err := os.Stat(filepath.Join(sessionsDir, "hash01", "workflows", "wf_done", "workflow-state.json")); err == nil {
		t.Error("the finished run's state is still on disk, want it removed")
	}
	if _, err := os.Stat(filepath.Join(sessionsDir, "hash01", "workflows", "wf_foreign")); err != nil {
		t.Errorf("another chain's run: stat = %v, want it kept", err)
	}
	if got, want := deletedRunIDs(rig), []string{"wf_live"}; !slices.Equal(got, want) {
		t.Errorf("deleteForSessions sent the engine's delete for %v, want %v: the live run its cancel did not end", got, want)
	}
}

// For about a minute after a removal kiro-cli's run list still names the run. A chat delete in that window drops
// marotte's record of it and sends no engine delete, whose per-step walk the removal exists to spare.
func TestDeleteForSessions_ARunTheListStillNamesAfterItsRemovalGetsNoEngineDelete(t *testing.T) {
	t.Parallel()
	d := newDiskRig(t)
	d.write(t, diskRun{id: "wf_1", status: "completed", parent: "sess_host", ended: daysAgo(8)})
	if _, err := d.h.sessionReaper.RemoveFinishedRun("wf_1", kirosession.AnyEnd, kirosession.RemoveOptions{ScanComplete: true}); err != nil {
		t.Fatalf("Setup: RemoveFinishedRun = %v", err)
	}
	d.h.runs.useLog(newRunLog(reaperConfig(d.sessions)))
	logDir, err := d.h.runs.log.dir("wf_1")
	if err != nil {
		t.Fatalf("Setup: run log dir: %v", err)
	}
	mkdirAll(t, logDir)
	stale := kasRuns(t, map[string]any{"workflowId": "wf_1", "name": "r", "status": "completed", "parentSessionId": "sess_host"})
	d.rig.setAnswer(func(method string, _ map[string]any) (json.RawMessage, bool, error) {
		if method == methodKiroWorkflowList {
			return stale, true, nil
		}
		return nil, false, nil
	})

	d.h.runs.deleteForSessions(t.Context(), "c1", []string{"sess_host"}, runStop{})

	if n := len(d.rig.of(methodKiroWorkflowList)); n != 1 {
		t.Fatalf("deleteForSessions read the run list %d times, want 1: the stale row is never reached otherwise", n)
	}
	if got := deletedRunIDs(d.rig); len(got) != 0 {
		t.Errorf("deleteForSessions sent the engine's delete for %v, want none: the run is already removed", got)
	}
	if _, err := os.Stat(logDir); !os.IsNotExist(err) {
		t.Errorf("the run's log directory: stat = %v, want marotte's record torn down", err)
	}
}

func TestDeleteChatStateByChain_DeletesRunsBeforeSessions(t *testing.T) {
	t.Parallel()
	h, _, rig := newDeleteRig(t, kasRuns(t,
		map[string]any{"workflowId": "wf_1", "name": "r", "status": "paused", "parentSessionId": "sess_cur"},
	))
	insertChatSession(t, h, rig, "c1", "sess_cur")

	h.DeleteChatStateByChain(t.Context(), "c1", []string{"sess_cur"}, command.RunStopTabClosed)

	log := rig.methods()
	lastRun := slices.Index(log, methodKiroWorkflowDelete)
	firstSession := slices.Index(log, marotte.MethodSessionDelete)
	if lastRun < 0 || firstSession < 0 {
		t.Fatalf("call log %v lacks a workflow/delete or a session/delete", log)
	}
	if lastRun > firstSession {
		t.Errorf("call log %v deletes a session before its run: KAS refuses a session that owns a live run", log)
	}
}

func TestDeleteChatStateByChain_ReapsWhenTheDeleteIsRefused(t *testing.T) {
	t.Parallel()
	sessionsDir := testSessionsDir(t)
	sessDir := filepath.Join(sessionsDir, "hash01", "sess_cur")
	if err := os.MkdirAll(sessDir, 0o700); err != nil {
		t.Fatalf("Setup: mkdir session: %v", err)
	}
	writeSessionRecord(t, sessDir, testReaperWorkDir)
	rig := &deleteRig{
		results: map[string]json.RawMessage{methodKiroWorkflowList: noRuns(t)},
		rpcErrs: map[string]*marotte.RPCError{marotte.MethodSessionDelete: {
			Code: -32000, Message: "session owns live workflows",
		}},
	}
	cs := newTestChatStore()
	h := newRuntimeOn(t.Context(), testReaperWorkDir, fakeEngineOf(rig.factory, nil), cs,
		WithSessionReaper(attachedReaper(t, sessionsDir, testReaperWorkDir, nil)))
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })

	h.DeleteChatStateByChain(t.Context(), "c1", []string{"sess_cur"}, command.RunStopTabClosed)

	if _, err := os.Stat(sessDir); err == nil {
		t.Error("a refused session/delete left the session directory on disk: Reap is the fallback")
	}
}

func TestCloseChatState_DeletesNothing(t *testing.T) {
	t.Parallel()
	h, cs, rig := newDeleteRig(t, kasRuns(t,
		map[string]any{"workflowId": "wf_1", "name": "r", "status": "running", "parentSessionId": "sess_cur"},
	))
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "A"
		c.RecordSession("sess_cur")
		return true
	}); err != nil {
		t.Fatalf("Setup: seed the chat: %v", err)
	}
	insertChatSession(t, h, rig, "c1", "sess_cur")
	leased(t, h.runs, "wf_1")

	h.CloseChatState(t.Context(), "c1", &chat.Claim{})

	if n := len(rig.of(marotte.MethodSessionDelete)); n != 0 {
		t.Errorf("CloseChatState sent %d session/delete, want 0: a close keeps the chat reopenable", n)
	}
	if n := len(rig.of(methodKiroWorkflowDelete)); n != 0 {
		t.Errorf("CloseChatState sent %d workflow/delete, want 0: a close cancels its runs", n)
	}
	if n := len(rig.of(methodKiroWorkflowCancel)); n != 1 {
		t.Errorf("CloseChatState sent %d workflow/cancel, want 1 for the live run", n)
	}
}

// TestDeleteSessions_WaitsOutAnEngineStall pins that a session/delete the engine answers late while it is stalled at
// work is waited for and used, not abandoned and logged as failed.
func TestDeleteSessions_WaitsOutAnEngineStall(t *testing.T) {
	logs := captureLogs(t)
	prev := sessionDeleteTimeout
	sessionDeleteTimeout = 50 * time.Millisecond
	t.Cleanup(func() { sessionDeleteTimeout = prev })
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	src := h.engine.source.(*fakeEngineSource)
	src.mu.Lock()
	src.stalled = func() bool { return true }
	src.mu.Unlock()
	br.setCallResult(marotte.MethodSessionDelete, json.RawMessage(`{}`))
	release := holdCall(t, br, marotte.MethodSessionDelete)
	time.AfterFunc(300*time.Millisecond, release)

	h.deleteSessions(t.Context(), "c1", []string{"sess-stalled"})

	for line := range strings.Lines(logs.String()) {
		if strings.Contains(line, `"level":"WARN"`) && strings.Contains(line, "sess-stalled") {
			t.Errorf("the delete was given up on while the engine was stalled at work: %s", line)
		}
	}
}
