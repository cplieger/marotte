package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/testsupport"
)

func termCreateInSession(t *testing.T, id int64, session, command string, args ...string) *marotte.RPCResponse {
	t.Helper()
	return &marotte.RPCResponse{ID: &id, Method: methodTermCreate, Params: mustJSON(t, map[string]any{
		"sessionId": session, "command": command, "args": args,
	})}
}

// recordedChatSession is c1's recorded KAS session, set when the hub's open recorded none.
func recordedChatSession(t *testing.T, h *Runtime) string {
	t.Helper()
	const fallback = "sess_c1"
	var session string
	if _, err := h.chatStore.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		if c.ACPSessionID == "" {
			c.ACPSessionID = fallback
		}
		session = c.ACPSessionID
		return true
	}); err != nil {
		t.Fatalf("Setup: chat session: %v", err)
	}
	return session
}

func awaitChatNote(t *testing.T, h *Runtime) *marotte.StoppedProcessNote {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		c, found, err := h.chatStore.Lookup(t.Context(), "c1")
		if err == nil && found && c.StoppedProcesses != nil {
			return c.StoppedProcesses
		}
		if time.Now().After(deadline) {
			t.Fatal("the chat record holds no stopped-processes note 3s after its bridge ended")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestBridgeEnd_OwesTheChatANoteForTheTerminalsItStopped(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		want       string
		unregister bool
	}{
		{name: "a closed session", unregister: true, want: stoppedOnSessionEnd},
		{name: "a session that ended on its own", want: stoppedOnEngineEnd},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ending := newRecordingTermBridge()
			h := hubWithBridge(t, t.TempDir(), ending)
			session := recordedChatSession(t, h)
			ending.deliver(termCreateInSession(t, 1, session, "sleep", "30"))
			ending.awaitResponseTo(t, 1)
			termID, term := onlyTermOf(t, h, ending)
			t.Cleanup(func() { _ = syscall.Kill(term.cmd.Process.Pid, syscall.SIGKILL) })
			if tc.unregister {
				h.bridge.mgr.mu.Lock()
				delete(h.bridge.mgr.bridges, "c1")
				h.bridge.mgr.mu.Unlock()
			}

			ending.endStream()

			note := awaitChatNote(t, h)
			want := marotte.StoppedProcess{TerminalID: termID, Line: "sleep 30"}
			if note.Session != session || note.Cause != tc.want || len(note.Processes) != 1 || note.Processes[0] != want {
				t.Errorf("note = %+v, want session %q, cause %q and the one process %+v", note, session, tc.want, want)
			}
		})
	}
}

func TestBridgeEnd_OwesNoNoteForATerminalKASReleased(t *testing.T) {
	t.Parallel()
	ending := newRecordingTermBridge()
	h := hubWithBridge(t, t.TempDir(), ending)
	session := recordedChatSession(t, h)
	ending.deliver(termCreateInSession(t, 1, session, "sleep", "30"))
	ending.awaitResponseTo(t, 1)
	releasedID, released := onlyTermOf(t, h, ending)
	t.Cleanup(func() { _ = syscall.Kill(released.cmd.Process.Pid, syscall.SIGKILL) })
	ending.deliver(termIDMsg(t, 2, methodTermRelease, releasedID))
	ending.awaitResponseTo(t, 2)
	ending.deliver(termCreateInSession(t, 3, session, "sleep", "31"))
	ending.awaitResponseTo(t, 3)
	keptID, kept := onlyTermOf(t, h, ending)
	t.Cleanup(func() { _ = syscall.Kill(kept.cmd.Process.Pid, syscall.SIGKILL) })

	ending.endStream()

	note := awaitChatNote(t, h)
	if len(note.Processes) != 1 || note.Processes[0].TerminalID != keptID {
		t.Errorf("note processes = %+v, want only %s: KAS released %s itself", note.Processes, keptID, releasedID)
	}
}

func TestBridgeEnd_AStepsProcessesAreNotedOnItsRun(t *testing.T) {
	t.Parallel()
	h := hubWithBridge(t, t.TempDir(), newRecordingTermBridge())
	if err := h.runs.leaseStore().Put(t.Context(), &runlease.Lease{
		WorkflowID: "wf_1", Recipe: "nightly", StartedAt: time.Now(),
	}); err != nil {
		t.Fatalf("Setup: lease: %v", err)
	}
	run := runChatOf("wf_1")
	h.router.mu.Lock()
	h.router.steps["sess_step"] = "wf_1"
	h.router.mu.Unlock()
	host := newRecordingTermBridge()
	h.translateACPEvent(run, host, termCreateInSession(t, 1, "sess_step", "make", "test"))
	host.awaitResponseTo(t, 1)
	termID, term := onlyTermOf(t, h, host)
	t.Cleanup(func() { _ = syscall.Kill(term.cmd.Process.Pid, syscall.SIGKILL) })

	h.agentTerms.releaseForBridge(t.Context(), run, host, stoppedOnEngineEnd, h.stoppedProcesses())

	l, _ := h.runs.leaseStore().Get("wf_1")
	want := marotte.StoppedProcessNote{
		Session: "sess_step", Cause: stoppedOnEngineEnd,
		Processes: []marotte.StoppedProcess{{TerminalID: termID, Line: "make test"}},
	}
	if len(l.StoppedProcesses) != 1 || !l.StoppedProcesses[0].Equal(&want) {
		t.Errorf("lease notes = %+v, want %+v", l.StoppedProcesses, want)
	}
}

func TestStoppedProcessesNote_BoundsItsText(t *testing.T) {
	t.Parallel()
	note := &marotte.StoppedProcessNote{Session: "s", Cause: stoppedOnSessionEnd}
	for i := range 11 {
		note.Processes = append(note.Processes, marotte.StoppedProcess{
			TerminalID: "t" + string(rune('a'+i)), Line: strings.Repeat("x", 300),
		})
	}

	text := stoppedNoteText(note)

	if n := strings.Count(text, "(terminal "); n != marotte.MaxStoppedProcesses {
		t.Errorf("the text lists %d processes, want %d", n, marotte.MaxStoppedProcesses)
	}
	if !strings.Contains(text, ", +1 more. ") {
		t.Errorf("the text has no +1 more tail: %q", text)
	}
	if !strings.HasPrefix(text, warningNoticePrefix) {
		t.Errorf("the text does not open as a warning notification: %q", text)
	}
	for line := range strings.SplitSeq(text, "`") {
		if strings.HasPrefix(line, "x") && len([]rune(line)) > stoppedLineRunes {
			t.Errorf("a listed command line runs %d runes, want at most %d", len([]rune(line)), stoppedLineRunes)
		}
	}
}

// noteCaller is a session that answers every steer with result or err.
type noteCaller struct {
	err     error
	result  string
	session marotte.SessionID
	sent    []map[string]any
	mu      sync.Mutex
}

func (c *noteCaller) Call(_ context.Context, method string, params any) (*marotte.RPCResponse, error) {
	if method != marotte.MethodSessionSteer {
		return nil, errors.New("unexpected method " + method)
	}
	c.mu.Lock()
	c.sent = append(c.sent, params.(map[string]any))
	c.mu.Unlock()
	if c.err != nil {
		return nil, c.err
	}
	return &marotte.RPCResponse{Result: json.RawMessage(c.result)}, nil
}

func (c *noteCaller) CallAt(ctx context.Context, method string, params any) (*marotte.RPCResponse, uint64, error) {
	resp, err := c.Call(ctx, method, params)
	return resp, 0, err
}

func (c *noteCaller) SessionID() marotte.SessionID { return c.session }

func (c *noteCaller) steers() []map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sent
}

func heldChatNote(t *testing.T, cs *testChatStore, session string) stoppedProcesses {
	t.Helper()
	note := &marotte.StoppedProcessNote{
		Session: session, Cause: stoppedOnSessionEnd,
		Processes: []marotte.StoppedProcess{{TerminalID: "term-1", Line: "npm run dev"}},
	}
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.ACPSessionID = session
		c.StoppedProcesses = note
		return true
	}); err != nil {
		t.Fatalf("Setup: note: %v", err)
	}
	return stoppedProcesses{chats: cs}
}

func chatNote(t *testing.T, cs *testChatStore) *marotte.StoppedProcessNote {
	t.Helper()
	c, _, err := cs.Lookup(t.Context(), "c1")
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	return c.StoppedProcesses
}

func TestSteerStoppedProcesses_SteersTheNoteAndKeepsItUntilKASHoldsIt(t *testing.T) {
	t.Parallel()
	blocked := &marotte.RPCError{
		Code: -32000, Message: "A UserPromptSubmit hook blocked this prompt.",
		Data: json.RawMessage(`{"errorType":"UserPromptBlockedError","retryErrorType":"CLIENT_ERROR"}`),
	}
	cases := []struct {
		err      error
		name     string
		result   string
		wantHeld bool
	}{
		{name: "queued", result: `{"queued":true}`},
		{name: "refused by a hook", err: blocked},
		{name: "not queued", result: `{"queued":false,"dropped":"buffer full"}`, wantHeld: true},
		{name: "a transient error", err: errors.New("engine write failed"), wantHeld: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cs := newTestChatStore(t)
			sp := heldChatNote(t, cs, "sess_a")
			caller := &noteCaller{session: "sess_a", result: tc.result, err: tc.err}

			sp.steerChat(t.Context(), "c1", caller)

			sent := caller.steers()
			if len(sent) != 1 {
				t.Fatalf("steers sent = %d, want 1", len(sent))
			}
			msg, _ := sent[0]["message"].(string)
			if !strings.HasPrefix(msg, "[notification/warning]") || !strings.Contains(msg, "`npm run dev` (terminal term-1)") {
				t.Errorf("steer message = %q, want a warning notification naming the stopped terminal", msg)
			}
			if sent[0][marotte.KeySessionID] != marotte.SessionID("sess_a") {
				t.Errorf("steer session = %v, want sess_a", sent[0][marotte.KeySessionID])
			}
			if held := chatNote(t, cs) != nil; held != tc.wantHeld {
				t.Errorf("note held after the answer = %v, want %v", held, tc.wantHeld)
			}
		})
	}
}

func TestPromptTurn_DropsANoteForAnotherSession(t *testing.T) {
	t.Parallel()
	cs := newTestChatStore(t)
	sp := heldChatNote(t, cs, "sess_old")
	caller := &noteCaller{session: "sess_new", result: `{"queued":true}`}

	sp.steerChat(t.Context(), "c1", caller)

	if n := len(caller.steers()); n != 0 {
		t.Errorf("steers sent = %d, want none: the note is the old session's agent's", n)
	}
	if note := chatNote(t, cs); note != nil {
		t.Errorf("note = %+v, want it dropped", note)
	}
}

func TestStepBind_SteersTheStoppedProcessesNote(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	h.runs.log = newRunLog(testsupport.ChatDB(t, t.TempDir()))
	hostRunOn(t, h, "wf_1", br)
	var mu sync.Mutex
	var steered []map[string]any
	br.mu.Lock()
	br.onCall = func(method string, params map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		if method != marotte.MethodSessionSteer {
			return nil, nil, false
		}
		mu.Lock()
		steered = append(steered, params)
		mu.Unlock()
		return json.RawMessage(`{"queued":true}`), nil, true
	}
	br.mu.Unlock()
	note := marotte.StoppedProcessNote{
		Session: "sess_step", Cause: stoppedOnEngineEnd,
		Processes: []marotte.StoppedProcess{{TerminalID: "term-9", Line: "go test ./..."}},
	}
	if err := h.runs.leaseStore().Put(t.Context(), &runlease.Lease{
		WorkflowID: "wf_1", Recipe: "nightly", StartedAt: time.Now(),
		StoppedProcesses: []marotte.StoppedProcessNote{note},
	}); err != nil {
		t.Fatalf("Setup: lease: %v", err)
	}

	h.runs.RunNodeStart(t.Context(), reviewStep("sess_step"), "")
	joinInflight(h)

	mu.Lock()
	defer mu.Unlock()
	if len(steered) != 1 {
		t.Fatalf("steers sent = %d, want 1", len(steered))
	}
	if got := steered[0][marotte.KeySessionID]; got != marotte.SessionID("sess_step") {
		t.Errorf("steer session = %v, want the step's sess_step", got)
	}
	if msg, _ := steered[0]["message"].(string); !strings.Contains(msg, "`go test ./...` (terminal term-9)") {
		t.Errorf("steer message = %q, want it to name the stopped terminal", msg)
	}
	if l, _ := h.runs.leaseStore().Get("wf_1"); len(l.StoppedProcesses) != 0 {
		t.Errorf("lease notes = %+v, want the delivered note cleared", l.StoppedProcesses)
	}
}
