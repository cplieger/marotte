package agent

// These drive the real dispatch entry (h.translateACPEvent), which cancels its per-event ctx on
// return; the bridges mimic Bridge.Respond, which drops a write on a cancelled ctx.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/kirorelease"
	"github.com/cplieger/marotte/internal/marotte"
)

func hubWithBridge(t *testing.T, workDir string, br engineSession) *Runtime {
	t.Helper()
	cs := newTestChatStore(t)
	factory := func() engineSession { return br }
	h := newRuntimeOn(t.Context(), workDir, fakeEngineOf(factory, nil), cs)
	cs.wire(h)
	// Shutdown drains the agent terminals, whose exit watchers read the terminal graces a later test sets.
	t.Cleanup(func() { shutdownHub(t, h) })
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "A"
		return true
	}); err != nil {
		t.Fatalf("seed chat: %v", err)
	}
	sb, err := h.coord.openReleased(t.Context(), "c1", "")
	if err != nil {
		t.Fatalf("Setup: OpenBridge(c1): %v", err)
	}
	sb.attach(guardSession(br))
	h.bridge.mgr.mu.Lock()
	h.bridge.mgr.bridges["c1"] = sb
	h.bridge.mgr.mu.Unlock()
	return h
}

// Its gate holds Respond until translateACPEvent has returned.
type ctxAwareBridge struct {
	*fakeBridge
	gate      chan struct{}
	done      chan struct{}
	result    any
	rpcErr    error
	ctxErr    error
	mu        sync.Mutex
	delivered bool
}

func newCtxAwareBridge() *ctxAwareBridge {
	return &ctxAwareBridge{
		fakeBridge: newFakeBridge(),
		gate:       make(chan struct{}),
		done:       make(chan struct{}, 1),
	}
}

func (b *ctxAwareBridge) Respond(ctx context.Context, _ int64, result any, err error) error {
	<-b.gate // released by the test once the per-event ctx has been cancelled
	b.mu.Lock()
	defer b.mu.Unlock()
	defer func() {
		select {
		case b.done <- struct{}{}:
		default:
		}
	}()
	if cErr := ctx.Err(); cErr != nil {
		b.ctxErr = cErr // the real bridge drops the write here
		return cErr
	}
	b.delivered = true
	b.result = result
	b.rpcErr = err
	return nil
}

// fs/read_text_file must still answer after the per-event ctx is cancelled.
func TestTranslateACPEvent_FSReadRespondsAfterEventCtxCancel_C1(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "c1.txt"), []byte("C1-content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	br := newCtxAwareBridge()
	h := hubWithBridge(t, work, br)
	id := int64(1)
	msg := &marotte.RPCResponse{
		ID:     &id,
		Method: marotte.MethodFSRead,
		Params: mustJSON(t, map[string]any{"path": "c1.txt"}),
	}

	h.translateACPEvent("c1", h.originOf("c1"), msg) // returns; defer cancel() has now fired
	close(br.gate)                                   // let Respond observe the (post-cancel) ctx

	select {
	case <-br.done:
	case <-time.After(3 * time.Second):
		t.Fatal("fs read never responded")
	}
	br.mu.Lock()
	defer br.mu.Unlock()
	if !br.delivered {
		t.Fatalf("C1: fs read response was DROPPED (ctxErr=%v) — the async handler used the cancelled per-event ctx", br.ctxErr)
	}
	res, ok := br.result.(map[string]any)
	if !ok || res["content"] != "C1-content\n" {
		t.Errorf("unexpected fs read result: %+v (err=%v)", br.result, br.rpcErr)
	}
}

// fs/write_text_file must still answer and persist after the per-event ctx is cancelled.
func TestTranslateACPEvent_FSWriteRespondsAfterEventCtxCancel_C1(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	br := newCtxAwareBridge()
	h := hubWithBridge(t, work, br)
	id := int64(2)
	msg := &marotte.RPCResponse{
		ID:     &id,
		Method: marotte.MethodFSWrite,
		Params: mustJSON(t, map[string]any{"path": "c1-out.txt", "content": "C1-written"}),
	}

	h.translateACPEvent("c1", h.originOf("c1"), msg)
	close(br.gate)

	select {
	case <-br.done:
	case <-time.After(3 * time.Second):
		t.Fatal("fs write never responded")
	}
	br.mu.Lock()
	delivered := br.delivered
	ctxErr := br.ctxErr
	br.mu.Unlock()
	if !delivered {
		t.Fatalf("C1: fs write response was DROPPED (ctxErr=%v) — async handler used the cancelled per-event ctx", ctxErr)
	}
	data, err := os.ReadFile(filepath.Join(work, "c1-out.txt"))
	if err != nil || string(data) != "C1-written" {
		t.Errorf("fs write did not persist: %q err=%v", string(data), err)
	}
}

type recordedResp struct {
	result any
	err    error
	id     int64
}

type recordingTermBridge struct {
	*fakeBridge
	respCh chan struct{}
	resps  []recordedResp
	mu     sync.Mutex
}

func newRecordingTermBridge() *recordingTermBridge {
	return &recordingTermBridge{fakeBridge: newFakeBridge(), respCh: make(chan struct{}, 32)}
}

func (b *recordingTermBridge) Respond(_ context.Context, id int64, result any, err error) error {
	b.mu.Lock()
	b.resps = append(b.resps, recordedResp{id: id, result: result, err: err})
	b.mu.Unlock()
	select {
	case b.respCh <- struct{}{}:
	default:
	}
	return nil
}

func (b *recordingTermBridge) responseTo(id int64) (recordedResp, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, r := range b.resps {
		if r.id == id {
			return r, true
		}
	}
	return recordedResp{}, false
}

func (b *recordingTermBridge) awaitResponseTo(t *testing.T, id int64) recordedResp {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if r, ok := b.responseTo(id); ok {
			return r
		}
		if time.Now().After(deadline) {
			t.Fatalf("no response to request %d within 5s", id)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (b *recordingTermBridge) lastResponse() (recordedResp, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.resps) == 0 {
		return recordedResp{}, false
	}
	return b.resps[len(b.resps)-1], true
}

func termCreateMsg(t *testing.T, id int64, command string, args []string, env []map[string]string) *marotte.RPCResponse {
	t.Helper()
	params := map[string]any{"command": command}
	if len(args) > 0 {
		params["args"] = args
	}
	if env != nil {
		params["env"] = env
	}
	return &marotte.RPCResponse{ID: &id, Method: methodTermCreate, Params: mustJSON(t, params)}
}

func singleTerm(t *testing.T, h *Runtime) *agentTerminal {
	t.Helper()
	h.agentTerms.mu.Lock()
	defer h.agentTerms.mu.Unlock()
	for _, tm := range h.agentTerms.terms {
		return tm
	}
	t.Fatal("no agent terminal registered")
	return nil
}

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not complete within 5s", what)
	}
}

// A terminal/create command must survive translateACPEvent returning (exit 0, marker written).
func TestTranslateACPEvent_TerminalSurvivesEventCtxCancel_C2(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	br := newRecordingTermBridge()
	h := hubWithBridge(t, work, br)
	msg := termCreateMsg(t, 1, "sh", []string{"-c", "sleep 0.3; printf ok > c2.txt"}, nil)

	h.translateACPEvent("c1", h.originOf("c1"), msg) // per-event ctx cancels on return

	term := singleTerm(t, h)
	waitClosed(t, term.done, "terminal")

	term.mu.Lock()
	sig := term.signal
	code := term.exitCode
	term.mu.Unlock()
	if sig != "" {
		t.Fatalf("C2: command was signal-killed (%q) right after spawn — the command ctx was tied to the per-event ctx", sig)
	}
	if code != 0 {
		t.Fatalf("C2: command exit code = %d, want 0 (clean run)", code)
	}
	if data, err := os.ReadFile(filepath.Join(work, "c2.txt")); err != nil || string(data) != "ok" {
		t.Errorf("C2: marker file = %q err=%v; command did not run to completion", string(data), err)
	}
}

// A signal-killed terminal reports the signal and omits exitCode: KAS requires exitCode>=0.
func TestTerminalSignalDeath_ReportsSignalNotExitCodeMinus1_H1(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	br := newRecordingTermBridge()
	h := hubWithBridge(t, work, br)
	msg := termCreateMsg(t, 1, "sh", []string{"-c", "sleep 30"}, nil)

	h.translateACPEvent("c1", h.originOf("c1"), msg)
	term := singleTerm(t, h)
	if term.cmd.Process == nil {
		t.Fatal("process not started")
	}
	_ = term.cmd.Process.Kill() // signal death

	waitClosed(t, term.done, "terminal")

	obj := term.exitStatusObject()
	if _, hasExit := obj[keyExitCode]; hasExit {
		t.Errorf("H1: signal death still reports exitCode %+v (KAS rejects a negative exitCode)", obj)
	}
	if sig, ok := obj[keySignal].(string); !ok || sig == "" {
		t.Errorf("H1: signal death missing signal string: %+v", obj)
	}
	term.mu.Lock()
	code := term.exitCode
	term.mu.Unlock()
	if code < 0 {
		t.Errorf("H1: term.exitCode = %d, must never be negative", code)
	}

	// terminal_exited follows the same rule: Signal set, ExitCode nil.
	code2, signal := exitStatusFromState(term.cmd.ProcessState)
	if signal == "" {
		t.Errorf("H1: exitStatusFromState returned no signal for a killed process")
	}
	if code2 < 0 {
		t.Errorf("H1: exitStatusFromState exitCode = %d, must be >=0", code2)
	}
}

// terminal/output for an unknown id answers an error through the real chatID.
func TestTranslateACPEvent_TermOutputUnknownID_RespondsError_H2(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	br := newRecordingTermBridge()
	h := hubWithBridge(t, work, br)
	id := int64(1)
	msg := &marotte.RPCResponse{
		ID:     &id,
		Method: methodTermOutput,
		Params: mustJSON(t, map[string]any{"terminalId": "does-not-exist"}),
	}

	h.translateACPEvent("c1", h.originOf("c1"), msg) // output is synchronous

	select {
	case <-br.respCh:
	case <-time.After(2 * time.Second):
		t.Fatal("H2: no Respond for unknown terminalId — error was dropped (empty chatID missed the bridge lookup)")
	}
	last, ok := br.lastResponse()
	if !ok || last.err == nil {
		t.Errorf("H2: expected an error response for unknown terminalId, got result=%+v err=%v", last.result, last.err)
	}
	// KAS branches on the code, and JSON-RPC error codes are negative.
	rpcErr, isRPC := errors.AsType[*marotte.RPCError](last.err)
	if !isRPC {
		t.Errorf("H2: response error = %T, want *marotte.RPCError", last.err)
	} else if rpcErr.Code != -1 {
		t.Errorf("H2: response error code = %d, want -1", rpcErr.Code)
	}
}

// terminal/create populates cmd.Env from the ACP `env` array.
func TestTerminalEnv_PopulatesCommandEnv_M1(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	br := newRecordingTermBridge()
	h := hubWithBridge(t, work, br)
	const sentinel = "marotte-env-sentinel-42"
	env := []map[string]string{{"name": "MAROTTE_TEST_ENV", "value": sentinel}}
	msg := termCreateMsg(t, 1, "sh", []string{"-c", `printf '%s' "$MAROTTE_TEST_ENV" > envout.txt`}, env)

	h.translateACPEvent("c1", h.originOf("c1"), msg)
	term := singleTerm(t, h)
	waitClosed(t, term.done, "terminal")

	data, err := os.ReadFile(filepath.Join(work, "envout.txt"))
	if err != nil {
		t.Fatalf("M1: env output file missing: %v", err)
	}
	if string(data) != sentinel {
		t.Errorf("M1: command saw env %q, want %q — env not populated into cmd.Env", string(data), sentinel)
	}
}

// TestTermCreate_PassesKASEnvVerbatim sends KAS's captured env plus a pager name and
// requires every pair to reach the command unrefused.
func TestTermCreate_PassesKASEnvVerbatim(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	br := newRecordingTermBridge()
	h := hubWithBridge(t, work, br)
	env := []map[string]string{
		{"name": "KIRO_SESSION_ID", "value": "sess_test"},
		{"name": "AWS_SDK_UA_APP_ID", "value": "kiro-agent"},
		{"name": "GIT_PAGER", "value": "less"},
	}
	msg := termCreateMsg(t, 1, "sh",
		[]string{"-c", `printf '%s|%s|%s' "$KIRO_SESSION_ID" "$AWS_SDK_UA_APP_ID" "$GIT_PAGER" > envout.txt`}, env)

	h.translateACPEvent("c1", h.originOf("c1"), msg)

	term := singleTerm(t, h)
	waitClosed(t, term.done, "terminal")
	if resp, ok := br.lastResponse(); !ok || resp.err != nil {
		t.Fatalf("terminal/create answered ok=%v err=%v, want a success", ok, resp.err)
	}
	data, err := os.ReadFile(filepath.Join(work, "envout.txt"))
	if err != nil {
		t.Fatalf("env output file missing: %v", err)
	}
	if want := "sess_test|kiro-agent|less"; string(data) != want {
		t.Errorf("command saw %q, want %q", string(data), want)
	}
}

// termEnv layers requested vars over the screened os.Environ, and pins the locale with or without them.
func TestTermEnv(t *testing.T) {
	t.Setenv(termLocaleEnvVar, "C")
	for name, vars := range map[string][]termEnvVar{"nil": nil, "empty": {}} {
		if got := lastValueFor(termEnv(vars, nil), termLocaleEnvVar); termLocaleEnvVar+"="+got != termLocaleEnv()[0] {
			t.Errorf("termEnv(%s) leaves %s=%q, want %q", name, termLocaleEnvVar, got, termLocaleEnv()[0])
		}
	}
	got := termEnv([]termEnvVar{{Name: "MAROTTE_A", Value: "1"}}, nil)
	if screened, _ := kirorelease.ScreenEnv(os.Environ(), nil); len(got) <= len(screened) {
		t.Errorf("termEnv should layer on the screened os.Environ (len=%d, screened=%d)", len(got), len(screened))
	}
	found := false
	for _, e := range got {
		if e == "MAROTTE_A=1" {
			found = true
		}
	}
	if !found {
		t.Error("termEnv missing MAROTTE_A=1")
	}
}

// lastValueFor answers what the child sees for name: os/exec keeps the last value.
func lastValueFor(env []string, name string) string {
	prefix := name + "="
	value := ""
	for _, entry := range env {
		if v, ok := strings.CutPrefix(entry, prefix); ok {
			value = v
		}
	}
	return value
}

// TestTermEnv_LocalePinBeatsAnAgentSuppliedLocale pins ordering, not membership.
func TestTermEnv_LocalePinBeatsAnAgentSuppliedLocale(t *testing.T) {
	t.Parallel()
	env := termEnv([]termEnvVar{{Name: termLocaleEnvVar, Value: "hostile"}}, nil)

	want := termLocaleEnv()[0]
	got := termLocaleEnvVar + "=" + lastValueFor(env, termLocaleEnvVar)
	if got != want {
		t.Errorf("termEnv(%s=hostile) leaves %q in force, want %q: os/exec keeps the last value, so the pin must be appended AFTER the agent's pairs",
			termLocaleEnvVar, got, want)
	}
}
