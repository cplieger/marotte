package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/workflow"
)

// The recorded kiro-cli 2.37.0 run the workflow package's fixtures come from.
const (
	recordedRun     = "wf_a9239a70a27fce6e"
	recordedSession = "sess_4cd99833-1963-491f-a2b0-a3b26b5b6e85"
)

func recordedReply(t *testing.T, name string) json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "workflow", "testdata", "inspect", name+".json"))
	if err != nil {
		t.Fatalf("Setup: fixture %s: %v", name, err)
	}
	return raw
}

// askCoreHub is a hub whose run wf_1 is leased and hosted by its own host session, with a push that
// records retractions.
func askCoreHub(t *testing.T, workflowID string, reply json.RawMessage) (*Runtime, *fakeBridge, *askPush) {
	t.Helper()
	cs := newTestChatStore()
	br := newFakeBridge()
	fp := &askPush{}
	h := newRuntimeOn(context.Background(), "/tmp/work", fakeEngineOf(func() engineSession { return br }, laneOf(br)), cs, WithPush(fp))
	h.runs.cancelRetryBase = time.Hour
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })
	awaitBoot(h)
	leaseRun(t, h, runlease.Lease{WorkflowID: workflowID, ParentSessionID: testLaunchSession})
	h.insertBridgeNow(marotte.RunHostChatID(workflowID), testBridge(br, bridgeReady))
	if reply != nil {
		br.setCallResult(methodKiroWorkflowInspect, reply)
	}
	return h, br, fp
}

// askPush records every notification's subject and ask and every retraction, from any goroutine.
type askPush struct {
	pushStub
	sent, retracted []marotte.PushSubject
	retractedAsks   []string
	mu              sync.Mutex
}

func (p *askPush) Settled(subj marotte.PushSubject, ask string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.retracted = append(p.retracted, subj)
	p.retractedAsks = append(p.retractedAsks, ask)
}

func (p *askPush) Raise(_ context.Context, _ marotte.ChatID, n *marotte.NotificationPayload, _ uint64) func(context.Context) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = append(p.sent, n.PushSubject)
	return func(context.Context) {}
}

func retracted(fp *askPush) []marotte.PushSubject {
	fp.mu.Lock()
	defer fp.mu.Unlock()
	return slices.Clone(fp.retracted)
}

func TestRunAsks_ACellLivesExactlyAsLongAsItsLease(t *testing.T) {
	t.Parallel()
	h, _, fp := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
	if h.runs.cellFor("wf_unleased") != nil {
		t.Error("a run with no lease got a cell, so a TUI-launched run would show a card nobody can answer")
	}
	first := lastAsksOf(t, h, "wf_1")
	if first.Reachable || len(first.Asks) != 0 || first.ChatID != marotte.RunHostChatID("wf_1") || first.Epoch != h.Epoch() {
		t.Errorf("a new cell = %+v, want no asks, unreachable, its envelope set", first)
	}
	r := readNow(t, h, "wf_1")
	if len(r.asks) != 1 {
		t.Fatalf("Setup: the read found %d asks, want 1", len(r.asks))
	}

	h.runs.releaseLease(t.Context(), "wf_1")

	frames := runAsksFrames(t, h, "wf_1")
	final := frames[len(frames)-1]
	if len(final.Asks) != 0 || !final.Reachable {
		t.Errorf("the release's frame = %+v, want no asks, reachable: the run waits on nobody", final)
	}
	if h.runs.asks.get("wf_1") != nil || len(h.runs.asks.list()) != 0 {
		t.Error("a released run is still named, so every reconnect keeps its card")
	}
	want := marotte.RunAskSubject(r.asks[0].Position)
	if !slices.Contains(retracted(fp), want) {
		t.Errorf("retracted = %v, want the wait's own subject %v", retracted(fp), want)
	}
	fp.mu.Lock()
	asks := slices.Clone(fp.retractedAsks)
	fp.mu.Unlock()
	if !slices.Contains(asks, r.asks[0].Position) {
		t.Errorf("retracted asks = %v, want the wait's own position %q", asks, r.asks[0].Position)
	}
}

// A cell rebuilt for the same run after its lease ended and came back must stamp newer snapshots
// than the old cell's last, or a client holding that one drops every new frame as stale.
func TestRunAsks_SeqGrowsAcrossARebuiltCell(t *testing.T) {
	t.Parallel()
	h, _, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
	readNow(t, h, "wf_1")
	h.runs.releaseLease(t.Context(), "wf_1")
	frames := runAsksFrames(t, h, "wf_1")
	ended := frames[len(frames)-1].Seq

	leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1", ParentSessionID: testLaunchSession})
	if got := lastAsksOf(t, h, "wf_1").Seq; got <= ended {
		t.Errorf("the rebuilt cell's first seq = %d, want above the ended cell's %d", got, ended)
	}
	readNow(t, h, "wf_1")
	frames = runAsksFrames(t, h, "wf_1")
	if got := frames[len(frames)-1].Seq; got <= ended {
		t.Errorf("the rebuilt cell's frame seq = %d, want above %d", got, ended)
	}
}

// A trigger racing the lease's release never leaves a cell behind it, in either order.
func TestRunAsks_ACreateRacingTheEndLeavesNoCell(t *testing.T) {
	t.Parallel()
	for i := range 50 {
		rs := &Runs{chats: newTestChatStore()}
		if err := rs.leaseStore().Put(t.Context(), &runlease.Lease{WorkflowID: "wf_1", Origin: runlease.OriginManual}); err != nil {
			t.Fatalf("Setup: lease: %v", err)
		}
		if i%2 == 0 {
			rs.cellFor("wf_1")
		}
		// Hold the cells' lock so the release and the trigger both queue on it.
		rs.asks.mu.Lock()
		var wg sync.WaitGroup
		wg.Go(func() { rs.releaseLease(t.Context(), "wf_1") })
		waitFor(t, func() bool { _, held := rs.lease("wf_1"); return !held })
		wg.Go(func() { rs.cellFor("wf_1") })
		rs.asks.mu.Unlock()
		wg.Wait()
		if rs.asks.get("wf_1") != nil || len(rs.asks.list()) != 0 {
			t.Fatalf("iteration %d: a cell outlived its lease", i)
		}
	}
}

func TestRunAsks_ASeededCellIsUnreachableUntilRead(t *testing.T) {
	t.Parallel()
	h, _, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
	h.runs.asks.seed(h.runs.leaseStore().List())
	if p := lastAsksOf(t, h, "wf_1"); p.Reachable {
		t.Error("a seeded cell reads reachable, so a client closes the run's banners before marotte read it")
	}
	readNow(t, h, "wf_1")
	if p := lastAsksOf(t, h, "wf_1"); !p.Reachable || len(p.Asks) != 1 {
		t.Errorf("after the read = %+v, want the ask, reachable", p)
	}
}

// An unreadable reply is "unknown", never "answered": the asks stay and the run reads unreachable.
func TestRunAsks_AnUndecodableReplyKeepsTheAsks(t *testing.T) {
	t.Parallel()
	h, br, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
	readNow(t, h, "wf_1")
	br.setCallResult(methodKiroWorkflowInspect, json.RawMessage(`{"workflowId":"wf_1","state":{"workflowId":"wf_1","status":7}}`))

	c := h.runs.asks.get("wf_1")
	if _, err := h.runs.readAsks(t.Context(), c); err == nil {
		t.Fatal("an undecodable reply read as fine")
	}
	if p := lastAsksOf(t, h, "wf_1"); len(p.Asks) != 1 || p.Reachable {
		t.Errorf("after an undecodable reply = %+v, want the ask kept, unreachable", p)
	}
}

// A cell made mid-run starts its quiet clock at creation, so its first read is settling, and only
// a settle window with nothing moving turns that final.
func TestRunAsks_SettlingTurnsUnsettledOnlyAfterTheQuietWindow(t *testing.T) {
	t.Parallel()
	h, _, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusRunning, parkedStep("review", "sess_step")))
	if got := readNow(t, h, "wf_1").asks[0].Wait; got != marotte.RunAskSettling {
		t.Fatalf("a fresh cell's first read = %q, want settling", got)
	}
	c := h.runs.asks.get("wf_1")
	c.mu.Lock()
	c.lastMotion = time.Now().Add(-settleQuiet)
	c.mu.Unlock()
	if got := readNow(t, h, "wf_1").asks[0].Wait; got != marotte.RunAskUnsettled {
		t.Errorf("after the quiet window = %q, want unsettled, so an agent retrying /answer gets a final code", got)
	}
}

// settling becomes final with no frame and no request: the quiet window's own timer re-reads.
func TestRunAsks_SettlingTurnsUnsettledOnItsOwnTimer(t *testing.T) {
	old := settleQuiet
	settleQuiet = 200 * time.Millisecond
	t.Cleanup(func() { settleQuiet = old })
	h, _, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusRunning, parkedStep("review", "sess_step")))
	c := h.runs.cellFor("wf_1")
	c.mu.Lock()
	c.lastMotion = time.Now()
	c.mu.Unlock()
	if got := readNow(t, h, "wf_1").asks[0].Wait; got != marotte.RunAskSettling {
		t.Fatalf("Setup: the first read = %q, want settling", got)
	}
	waitFor(t, func() bool {
		p := lastAsksOf(t, h, "wf_1")
		return len(p.Asks) == 1 && p.Asks[0].Blocked == marotte.RunAskUnsettled
	})
}

// A reply is paired with the turn record from before its inspect was sent: a turn_start landing
// while the inspect is in flight never publishes the old wait under the new turn's id.
func TestRunAsks_AReplyKeepsTheTurnMarkerFromBeforeItsInspect(t *testing.T) {
	t.Parallel()
	h, br, _ := askCoreHub(t, "wf_1", nil)
	parked := inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step"))
	running := inspectAsk(t, "wf_1", marotte.RunStatusRunning, askStepNode{id: "review", status: "running", session: "sess_step"})
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	br.mu.Lock()
	br.onCall = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		if method != methodKiroWorkflowInspect {
			return nil, nil, false
		}
		if calls.Add(1) > 1 {
			return running, nil, true
		}
		close(entered)
		<-release
		return parked, nil, true
	}
	br.mu.Unlock()
	c := h.runs.cellFor("wf_1")
	done := make(chan error, 1)
	go func() {
		_, err := h.runs.readAsks(t.Context(), c)
		done <- err
	}()
	<-entered
	h.runs.askTurnEdge("wf_1", "sess_step", translate.TurnEdgeStart)
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("readAsks = %v", err)
	}
	waitFor(t, func() bool { p := lastAsksOf(t, h, "wf_1"); return p.Reachable && len(p.Asks) == 0 })

	old := markerlessAskID(h, "wf_1", workflow.PathKey([]string{"root", "review"}), "sess_step")
	for _, f := range runAsksFrames(t, h, "wf_1") {
		for _, a := range f.Asks {
			if a.AskID != old {
				t.Errorf("seq %d published the wait from before the turn_start as %s, the new turn's id", f.Seq, a.AskID)
			}
		}
	}
}

// A successful pause is not a stop: every ask stays sendable.
func TestRunAsks_APauseLeavesEveryAskSendable(t *testing.T) {
	t.Parallel()
	h, br, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusRunning, parkedStep("review", "sess_step")))
	readNow(t, h, "wf_1")
	if err := h.runs.pause(t.Context(), "wf_1", callerPage); err != nil {
		t.Fatalf("pause = %v", err)
	}
	br.setCallResult(methodKiroWorkflowInspect, inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
	r := readNow(t, h, "wf_1")
	if a := r.asks[0]; a.Blocked() != "" {
		t.Errorf("after a pause the ask = blocked %q, want sendable", a.Blocked())
	}
}

func TestRunAsks_StoppingClears(t *testing.T) {
	t.Parallel()
	t.Run("on a failed cancel", func(t *testing.T) {
		h, br, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
		readNow(t, h, "wf_1")
		br.setCallRPCErr(methodKiroWorkflowCancel, &marotte.RPCError{Code: -32603, Message: "Internal error"})
		if err := h.runs.cancel(t.Context(), "wf_1", callerPage); err == nil {
			t.Fatal("Setup: the refused cancel reported success")
		}
		if p := lastAsksOf(t, h, "wf_1"); p.Asks[0].Blocked == marotte.RunAskStopping {
			t.Error("a refused cancel left the run stopping, so its card never takes an answer again")
		}
	})
	t.Run("on a terminal read", func(t *testing.T) {
		h, br, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
		c := h.runs.cellFor("wf_1")
		h.runs.setStopping(t.Context(), c, true)
		br.setCallResult(methodKiroWorkflowInspect, inspectReply(t, "wf_1", "cancelled", ""))
		readNow(t, h, "wf_1")
		c.mu.Lock()
		stopping := c.stopping
		c.mu.Unlock()
		if stopping {
			t.Error("a terminal read left the run stopping")
		}
	})
}

// marotte's own pending send outlives its reply until the answered step's turn_start, in either order.
func TestRunAsks_PendingEndsWhenTheStepsTurnStarts(t *testing.T) {
	t.Parallel()
	t.Run("turn_start after the reply", func(t *testing.T) {
		h, _, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
		askID := readNow(t, h, "wf_1").asks[0].ID
		if err := h.runs.answerInput(t.Context(), "wf_1", askID, "teal", nil); err != nil {
			t.Fatalf("answer = %v", err)
		}
		c := h.runs.asks.get("wf_1")
		if c.pendingOf() == nil {
			t.Fatal("the admitted answer cleared pending at its reply, so a second device can answer into the starting loop")
		}
		h.runs.askTurnEdge("wf_1", "sess_step", translate.TurnEdgeStart)
		if c.pendingOf() != nil {
			t.Error("the step's turn_start left pending set")
		}
	})
	t.Run("turn_start before the reply", func(t *testing.T) {
		h, br, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
		askID := readNow(t, h, "wf_1").asks[0].ID
		br.mu.Lock()
		br.onCall = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
			if method == marotte.MethodPrompt {
				h.runs.askTurnEdge("wf_1", "sess_step", translate.TurnEdgeStart)
			}
			return nil, nil, false
		}
		br.mu.Unlock()
		if err := h.runs.answerInput(t.Context(), "wf_1", askID, "teal", nil); err != nil {
			t.Fatalf("answer = %v", err)
		}
		if h.runs.asks.get("wf_1").pendingOf() != nil {
			t.Error("a turn_start that beat the reply left pending set until the ceiling")
		}
	})
}

// An admitted answer whose turn_start never arrives stops blocking the card after the ceiling.
func TestRunAsks_PendingHasACeiling(t *testing.T) {
	old := askPendingCeiling
	askPendingCeiling = 20 * time.Millisecond
	t.Cleanup(func() { askPendingCeiling = old })
	h, _, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
	askID := readNow(t, h, "wf_1").asks[0].ID
	if err := h.runs.answerInput(t.Context(), "wf_1", askID, "teal", nil); err != nil {
		t.Fatalf("answer = %v", err)
	}
	c := h.runs.asks.get("wf_1")
	waitFor(t, func() bool { return c.pendingOf() == nil })
	waitFor(t, func() bool {
		p := lastAsksOf(t, h, "wf_1")
		return len(p.Asks) == 1 && p.Asks[0].Blocked == ""
	})
}

// A stop waits for marotte's admitted answer, at most askStopCeiling, then stops anyway.
func TestRunAsks_AStopWaitsForAPendingAnswerWithinItsCeiling(t *testing.T) {
	old := askStopCeiling
	askStopCeiling = 50 * time.Millisecond
	t.Cleanup(func() { askStopCeiling = old })
	h, _, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
	c := h.runs.cellFor("wf_1")
	h.runs.registerPending(t.Context(), c)

	start := time.Now()
	sent := false
	h.runs.stopSerialized(t.Context(), "wf_1", func(context.Context) bool { sent = true; return true })
	if !sent {
		t.Fatal("the stop never went out")
	}
	if waited := time.Since(start); waited < askStopCeiling {
		t.Errorf("the stop went out after %v, before the pending answer's ceiling", waited)
	}
}

// A verb whose ctx ends while another verb holds the run was never written: it answers that nothing was sent, and a
// retry gives its lease back.
func TestRunAsks_AVerbWhoseCtxEndsBehindAnotherIsUnwritten(t *testing.T) {
	t.Parallel()
	h, _, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
	c := h.runs.cellFor("wf_1")
	if err := c.acquire(t.Context()); err != nil {
		t.Fatalf("Setup: holding the run's cell: %s", err)
	}
	defer c.release()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	sent := false
	err := h.runs.controlSerialized(ctx, "wf_1", func(context.Context) error { sent = true; return nil })

	if sent {
		t.Error("the verb was sent")
	}
	if !errors.Is(err, errRunHostSlow) || !errors.Is(err, marotte.ErrNotWritten) || ctxAfterWrite(err) {
		t.Errorf("controlSerialized = %v, want errRunHostSlow, a ctx error marked unwritten", err)
	}
}

// Resume, retry and pause refuse while an answer is pending rather than queueing behind it. The ordinary
// paused step beside the ask is what leaves the run's Resume offered.
func TestRunAsks_AResumeIsRefusedWhileAnAnswerIsPending(t *testing.T) {
	t.Parallel()
	plain := askStepNode{id: "build", status: "paused", session: "sess_build"}
	h, br, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step"), plain))
	h.runs.registerPending(t.Context(), h.runs.cellFor("wf_1"))
	if err := h.runs.resume(t.Context(), "wf_1", callerPage); !errors.Is(err, errRunAnswerPending) {
		t.Errorf("resume with an answer pending = %v, want errRunAnswerPending", err)
	}
	if slices.Contains(br.callLog(), methodKiroWorkflowResume) {
		t.Error("the resume was sent behind a pending answer")
	}
}

// Every verb on a run marotte holds no lease for: an answer has nothing to address,
// and the run's controls go out unserialized.
func TestRunAsks_VerbsOnARunWithNoCell(t *testing.T) {
	t.Parallel()
	cases := []struct {
		do      func(*Runtime) error
		check   func(*testing.T, *Runtime)
		name    string
		method  string
		wantErr error
		// status is the run's, paused when empty.
		status marotte.RunStatus
		// steps are the run's, one asking step when empty.
		steps []askStepNode
	}{
		{
			name: "answer", wantErr: errAskGone,
			do: func(h *Runtime) error { return h.runs.answerInput(context.Background(), "wf_1", "a1", "teal", nil) },
		},
		{
			name: "cancel", method: methodKiroWorkflowCancel,
			do: func(h *Runtime) error { return h.runs.cancel(context.Background(), "wf_1", callerPage) },
		},
		{
			name: "delete", method: methodKiroWorkflowDelete,
			do: func(h *Runtime) error { return h.runs.delete(context.Background(), "wf_1") },
			check: func(t *testing.T, h *Runtime) {
				if h.runs.asks.get("wf_1") != nil || len(h.runs.asks.list()) != 0 {
					t.Error("the delete of a run with no lease left an ask cell behind")
				}
				if err := h.runs.delete(context.Background(), "wf_1"); errors.Is(err, errRunDeleting) {
					t.Error("the delete never settled, so the run refuses every later delete")
				}
			},
		},
		{
			name: "pause", method: methodKiroWorkflowPause, status: marotte.RunStatusRunning,
			do: func(h *Runtime) error { return h.runs.pause(context.Background(), "wf_1", callerPage) },
		},
		{
			name: "resume", method: methodKiroWorkflowResume,
			steps: []askStepNode{{id: "review", status: "paused", session: "sess_step"}},
			do:    func(h *Runtime) error { return h.runs.resume(context.Background(), "wf_1", callerPage) },
		},
		{
			name: "retry", method: methodKiroWorkflowRetry,
			do: func(h *Runtime) error {
				_, err := h.runs.retry(context.Background(), "wf_1", &runAffordance{}, h.runs.retrySends.at("wf_1"))
				return err
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, _, br := newTestHub()
			h.insertBridgeNow(marotte.RunHostChatID("wf_1"), testBridge(br, bridgeReady))
			status := cmp.Or(tc.status, marotte.RunStatusPaused)
			steps := tc.steps
			if steps == nil {
				steps = []askStepNode{parkedStep("review", "sess_step")}
			}
			br.setCallResult(methodKiroWorkflowInspect, inspectAsk(t, "wf_1", status, steps...))
			br.setCallResult(methodKiroWorkflowRetry, json.RawMessage(`{"workflowId":"wf_1","status":"running","retriedNodeIds":[]}`))
			err := tc.do(h)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Errorf("%s = %v, want %v", tc.name, err, tc.wantErr)
				}
				if slices.Contains(br.callLog(), marotte.MethodPrompt) || slices.Contains(br.callLog(), methodKiroWorkflowUpdate) {
					t.Errorf("%s reached KAS: %v", tc.name, br.callLog())
				}
				return
			}
			if err != nil {
				t.Errorf("%s on a run with no cell = %v, want it sent", tc.name, err)
			}
			if !slices.Contains(br.callLog(), tc.method) {
				t.Errorf("%s never reached KAS: %v", tc.method, br.callLog())
			}
			if tc.check != nil {
				tc.check(t, h)
			}
		})
	}
}

// A verb holding a cell that the lease's release ended completes against it, and the release lets
// go of a stop waiting on that verb's pending answer.
func TestRunAsks_AnEndMidVerb(t *testing.T) {
	t.Parallel()
	t.Run("an answer in flight completes and publishes nothing after the end", func(t *testing.T) {
		h, br, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
		askID := readNow(t, h, "wf_1").asks[0].ID
		held := make(chan struct{})
		br.mu.Lock()
		br.blockOn = map[string]chan struct{}{marotte.MethodPrompt: held}
		br.mu.Unlock()
		done := make(chan error, 1)
		go func() { done <- h.runs.answerInput(t.Context(), "wf_1", askID, "teal", nil) }()
		waitForCall(t, br, marotte.MethodPrompt)

		h.runs.releaseLease(t.Context(), "wf_1")
		ended := len(runAsksFrames(t, h, "wf_1"))
		close(held)
		if err := <-done; err != nil {
			t.Errorf("the answer the end overtook = %v, want it to complete", err)
		}
		joinInflight(h)
		if n := len(runAsksFrames(t, h, "wf_1")); n != ended {
			t.Errorf("%d frames after the run's final one, want none: a client would resurrect the card", n-ended)
		}
	})
	t.Run("a stop waiting on a pending answer is let go", func(t *testing.T) {
		h, _, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
		h.runs.registerPending(t.Context(), h.runs.cellFor("wf_1"))
		sent := make(chan struct{})
		go h.runs.stopSerialized(t.Context(), "wf_1", func(context.Context) bool { close(sent); return true })
		waitFor(t, func() bool {
			c := h.runs.asks.get("wf_1")
			c.mu.Lock()
			defer c.mu.Unlock()
			return c.stopping
		})

		h.runs.releaseLease(t.Context(), "wf_1")

		select {
		case <-sent:
		case <-time.After(2 * time.Second):
			t.Fatal("the stop kept waiting on a pending answer of a run whose lease ended")
		}
	})
}

// The parking turn's warning is the ask's question: kept on the turn the notify arrives in, and fixed
// at that turn's end.
func TestRunAsks_TheParkingTurnsWarningIsTheQuestion(t *testing.T) {
	t.Parallel()
	h, _, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
	h.runs.askTurnEdge("wf_1", "sess_step", translate.TurnEdgeStart)
	h.runs.onNotify(t.Context(), marotte.RunHostChatID("wf_1"), runNotif(methodKiroSessionNotify, map[string]any{
		"sessionId": "sess_parent", "callerSessionId": "sess_step", "message": "Which branch?",
		"severity": "warning", "sender": "step", "workflowId": "wf_1",
	}))
	h.runs.askTurnEdge("wf_1", "sess_step", translate.TurnEdgeEnd)

	a := readNow(t, h, "wf_1").asks[0]
	if a.Text != "Which branch?" || a.TextSource != marotte.RunAskTextAsked {
		t.Errorf("ask text = %q (%s), want the step's warning as its question", a.Text, a.TextSource)
	}
	if a.ID == markerlessAskID(h, "wf_1", workflow.PathKey([]string{"root", "review"}), "sess_step") {
		t.Error("the ask keyed on the boot placeholder although its turn_start was seen")
	}
}

// A lifecycle frame through the run host session is a trigger: the card appears with no request.
func TestRunAsks_ALifecycleFrameIsATrigger(t *testing.T) {
	t.Parallel()
	h, _, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
	h.dispatch(t.Context(), marotte.RunHostChatID("wf_1"), h.originOf(marotte.RunHostChatID("wf_1")), runNotif(methodWFNodePaused, map[string]any{
		"workflowId": "wf_1", "nodeId": "review", "nodePath": []string{"root", "review"}, "reason": "waiting",
	}))
	waitFor(t, func() bool { p := lastAsksOf(t, h, "wf_1"); return p.Reachable && len(p.Asks) == 1 })
}

// The user's chat on the recorded run: the step parks, the parent agent answers by send_message
// (the defer route goes the same way), the step's resume frames are triggers and the next read shows
// it running, so the card leaves every surface; a second answer through /answer is final ask_gone.
func TestRunAsks_TheParentsSendMessageEndsTheCard(t *testing.T) {
	t.Parallel()
	h, br, _ := askCoreHub(t, recordedRun, recordedReply(t, "parked"))
	askID := readNow(t, h, recordedRun).asks[0].ID
	if p := lastAsksOf(t, h, recordedRun); len(p.Asks) != 1 || p.Asks[0].AskID != askID {
		t.Fatalf("Setup: the park published %+v, want its card on every surface", p.Asks)
	}

	br.setCallResult(methodKiroWorkflowInspect, recordedReply(t, "running-after-parent-send"))
	h.runs.onNotify(t.Context(), marotte.RunHostChatID(recordedRun), runNotif(methodKiroSessionNotify, map[string]any{
		"sessionId": recordedSession, "callerSessionId": testLaunchSession, "message": "Use main.",
		"severity": "info", "sender": "parent", "workflowId": recordedRun,
	}))
	h.runs.askTurnEdge(recordedRun, recordedSession, translate.TurnEdgeStart)

	waitFor(t, func() bool { p := lastAsksOf(t, h, recordedRun); return p.Reachable && len(p.Asks) == 0 })
	if err := h.runs.answerInput(t.Context(), recordedRun, askID, "use main", nil); !errors.Is(err, errAskGone) {
		t.Errorf("the deferred answer after the parent's = %v, want final errAskGone", err)
	}
	if slices.Contains(br.callLog(), marotte.MethodPrompt) {
		t.Error("the second route's answer reached KAS")
	}
}

// Beside a running sibling KAS keeps an answered step paused and runs the answer as a wake turn
// (kirodotdev/Kiro#11863): the step is working, so its question leaves while that turn runs, and a
// turn that ends with no signal asks again.
func TestRunAsks_AnAnsweredStepsWakeTurnRaisesNoSecondQuestion(t *testing.T) {
	logs := captureLogs(t)
	h, _, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusRunning,
		parkedStep("review", "sess_step"), askStepNode{id: "build", status: "running", session: "sess_build"}))
	raised := func() int {
		joinInflight(h)
		return strings.Count(logs.String(), "a workflow step is waiting for an answer")
	}
	h.runs.askTurnEdge("wf_1", "sess_step", translate.TurnEdgeStart)
	h.runs.onNotify(t.Context(), marotte.RunHostChatID("wf_1"), runNotif(methodKiroSessionNotify, map[string]any{
		"sessionId": "sess_parent", "callerSessionId": "sess_step", "message": "Which branch?",
		"severity": "warning", "sender": "step", "workflowId": "wf_1",
	}))
	h.runs.askTurnEdge("wf_1", "sess_step", translate.TurnEdgeEnd)
	asked := readNow(t, h, "wf_1").asks
	if n := raised(); len(asked) != 1 || n != 1 {
		t.Fatalf("Setup: the park = %+v, raised %d times, want one ask raised once", asked, n)
	}

	h.runs.onNotify(t.Context(), marotte.RunHostChatID("wf_1"), runNotif(methodKiroSessionNotify, map[string]any{
		"sessionId": "sess_step", "callerSessionId": testLaunchSession, "message": "Use main.",
		"severity": "info", "sender": "parent", "workflowId": "wf_1",
	}))
	h.runs.askTurnEdge("wf_1", "sess_step", translate.TurnEdgeStart)
	if got := readNow(t, h, "wf_1").asks; len(got) != 0 {
		t.Errorf("during the wake turn the asks = %+v, want none: the step is working on the answer", got)
	}
	if n := raised(); n != 1 {
		t.Errorf("the question was raised %d times by the wake turn, want once", n)
	}

	h.runs.askTurnEdge("wf_1", "sess_step", translate.TurnEdgeEnd)
	again := readNow(t, h, "wf_1").asks
	if len(again) != 1 || again[0].ID == asked[0].ID {
		t.Fatalf("after the wake turn ended with no signal the asks = %+v, want one new ask", again)
	}
	if n := raised(); n != 2 {
		t.Errorf("the re-park was raised %d times in all, want twice", n)
	}
}

// No turn_end follows an engine that died mid-turn, so the engine's end closes the step's turn: a step KAS parks
// after the respawn asks its question.
func TestRunAsks_AStepTurnOpenWhenTheEngineEndedAsksAfterTheRespawn(t *testing.T) {
	t.Parallel()
	h, _, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusRunning,
		parkedStep("review", "sess_step"), askStepNode{id: "build", status: "running", session: "sess_build"}))
	h.runs.askTurnEdge("wf_1", "sess_step", translate.TurnEdgeStart)
	if got := readNow(t, h, "wf_1").asks; len(got) != 0 {
		t.Fatalf("Setup: with the step's turn open the asks = %+v, want none", got)
	}

	h.onEngineEnded(1)
	if got := readNow(t, h, "wf_1").asks; len(got) != 1 || got[0].NodeID != "review" {
		t.Errorf("after the engine ended the asks = %+v, want the parked step's one ask", got)
	}
}

// An answer typed against the step's older question, at the same position, is stale, not gone:
// the step has asked again and still waits.
func TestRunAsks_AnAnswerToAnOlderQuestionIsStale(t *testing.T) {
	t.Parallel()
	h, br, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
	older := readNow(t, h, "wf_1").asks[0].ID
	h.runs.askTurnEdge("wf_1", "sess_step", translate.TurnEdgeStart)
	h.runs.askTurnEdge("wf_1", "sess_step", translate.TurnEdgeEnd)
	if now := readNow(t, h, "wf_1").asks[0].ID; now == older {
		t.Fatal("Setup: the re-park kept the older question's id")
	}

	if err := h.runs.answerInput(t.Context(), "wf_1", older, "teal", nil); !errors.Is(err, errAskStale) {
		t.Errorf("an answer to the older question = %v, want errAskStale", err)
	}
	if slices.Contains(br.callLog(), marotte.MethodPrompt) {
		t.Error("the stale answer reached KAS")
	}
}

// After a restart marotte saw no warning, so the card's text is the parked step's last words from the
// run's own record: its send_message call's message over any text it wrote, labelled as not its question.
func TestRunAsks_AnUnseenQuestionReadsTheStepsLastWords(t *testing.T) {
	t.Parallel()
	h, _, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
	h.runs.log = newRunLog(t.TempDir())
	path := workflow.PathKey([]string{"root", "review"})
	turn, _, err := h.runs.log.open(t.Context(), &translate.RunStep{RunID: "wf_1", NodePath: path, SessionID: "sess_step"}, marotte.RunHostChatID("wf_1"))
	if err != nil {
		t.Fatalf("Setup: open the step's turn: %v", err)
	}
	if _, err := turn.TextDelta(t.Context(), "", "say-1", "Thinking about branches."); err != nil {
		t.Fatalf("Setup: text: %v", err)
	}
	if _, err := turn.ToolCall(t.Context(), "", &marotte.EntryToolCall{
		ID: "call-1", Title: "Send Message", Kind: marotte.ToolKindOther,
		Input: json.RawMessage(`{"message":"Which branch should I target?","severity":"warning"}`),
	}); err != nil {
		t.Fatalf("Setup: tool call: %v", err)
	}

	a := readNow(t, h, "wf_1").asks[0]
	if a.Text != "Which branch should I target?" || a.TextSource != marotte.RunAskTextLastMessage {
		t.Errorf("ask text = %q (%s), want the step's send_message words labelled as its last message", a.Text, a.TextSource)
	}
}

// kiro-cli's reason reaches the wire, and a reason arriving on an unchanged ask is a change to
// publish.
func TestWireAsks_CarriesTheReasonAndCountsItAsAChange(t *testing.T) {
	t.Parallel()
	const reason = "Step 'ask' sent a send_message success signal that could not be saved, so it is paused awaiting user input instead of finishing."
	before := wireAsks([]workflow.Ask{{ID: "a1", NodeID: "ask", TextSource: marotte.RunAskTextLastMessage}})
	after := wireAsks([]workflow.Ask{{ID: "a1", NodeID: "ask", TextSource: marotte.RunAskTextLastMessage, Reason: reason}})
	if after[0].Reason != reason {
		t.Errorf("wire Reason = %q, want %q", after[0].Reason, reason)
	}
	if sameAsks(before, after) {
		t.Error("sameAsks reports a gained reason as no change, so the card would never show it")
	}
}

// A read whose caller has already left reads nothing: it answers the caller's error and leaves the run as the last
// read found it.
func TestRunAsks_AReadForACallerWhoLeftReadsNothing(t *testing.T) {
	t.Parallel()
	h, _, _ := askCoreHub(t, "wf_1", inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
	readNow(t, h, "wf_1")
	left, cancel := context.WithCancel(t.Context())
	cancel()
	c := h.runs.asks.get("wf_1")
	for i := range 32 {
		if _, err := h.runs.readAsks(left, c); !errors.Is(err, context.Canceled) {
			t.Fatalf("read %d for a caller who left = %v, want context.Canceled", i, err)
		}
	}
	if p := lastAsksOf(t, h, "wf_1"); !p.Reachable || len(p.Asks) != 1 {
		t.Errorf("after reads for a caller who left = %+v, want the ask, reachable", p)
	}
}

// The serializer takes a free turn at once, whatever the caller's deadline: a stop past its ceiling still goes out in
// order when nothing holds the run.
func TestAskCell_AFreeTurnIsTakenEvenPastTheCallersDeadline(t *testing.T) {
	t.Parallel()
	c := newAskCell("wf_1", "c1")
	left, cancel := context.WithCancel(t.Context())
	cancel()
	for i := range 64 {
		if err := c.acquire(left); err != nil {
			t.Fatalf("acquire %d of a free turn past its caller's deadline = %v, want the turn", i, err)
		}
		c.release()
	}
	if err := c.acquire(t.Context()); err != nil {
		t.Fatalf("Setup: acquire = %v", err)
	}
	defer c.release()
	if err := c.acquire(left); !errors.Is(err, context.Canceled) {
		t.Errorf("acquire of a held turn past its caller's deadline = %v, want context.Canceled", err)
	}
}
