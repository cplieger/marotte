package agent

// Every run stays reachable: a verb on a non-resident run makes it resident first.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/launchrule"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/workflow"
)

// One `run_complete` frame reports terminal and paused alike; only the status differs.
func runCompleteFrame(t *testing.T, workflowID, status string) *marotte.RPCResponse {
	t.Helper()
	params, err := json.Marshal(map[string]any{"workflowId": workflowID, "status": status})
	if err != nil {
		t.Fatalf("marshal run_complete: %v", err)
	}
	return &marotte.RPCResponse{Method: methodWFRunComplete, Params: params}
}

const testLaunchSession = "sess_launch"

func parentlessRunList(workflowID string) json.RawMessage {
	return json.RawMessage(`{"runs":[{"workflowId":"` + workflowID +
		`","status":"paused","parentSessionId":"` + testLaunchSession + `"}]}`)
}

// leaseParentless leases a parentless run launched from testLaunchSession with presets recorded.
func leaseParentless(t *testing.T, h *Runtime, workflowID string, presets ...string) {
	t.Helper()
	if presets == nil {
		presets = []string{}
	}
	leaseRun(t, h, runlease.Lease{
		WorkflowID: workflowID, ParentSessionID: testLaunchSession,
		Host: &runlease.HostSecurity{Presets: presets},
	})
}

// A terminal run's host session closes; a pause keeps it resident, since one engine holds it at no process cost.
func TestRunComplete_ATerminalRunReleasesItsHostSessionAndAPauseKeepsIt(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		status    string
		wantOpen  bool
		wantLease bool
	}{
		"a pause keeps both":          {string(marotte.RunStatusPaused), true, true},
		"a completed run drops both":  {"completed", false, false},
		"a failed run drops both":     {"failed", false, false},
		"a cancelled run drops both":  {"cancelled", false, false},
		"an executing run keeps both": {"running", true, true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h, _, br := newTestHub()
			t.Cleanup(func() { shutdownHub(t, h) })
			h.insertBridgeNow(marotte.RunHostChatID("wf_1"), testBridge(br, bridgeReady))
			h.runs.grantLease(t.Context(), "wf_1", "nightly", manualLaunch(), hostSec())

			h.dispatch(t.Context(), marotte.RunHostChatID("wf_1"), h.originOf(marotte.RunHostChatID("wf_1")), runCompleteFrame(t, "wf_1", tc.status))

			deadline := time.Now().Add(3 * time.Second)
			for br.Open() != tc.wantOpen && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if br.Open() != tc.wantOpen {
				t.Errorf("host session open = %v for status %q, want %v", br.Open(), tc.status, tc.wantOpen)
			}
			if _, held := h.runs.lease("wf_1"); held != tc.wantLease {
				t.Errorf("lease held = %v for status %q, want %v", held, tc.status, tc.wantLease)
			}
		})
	}
}

// A paused lease must keep its fields, minus the deadline, which the pause parks.
func TestRunStopped_APausedRunKeepsTheFieldsItsLeaseIsFor(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	h.insertBridgeNow(marotte.RunHostChatID("wf_1"), testBridge(br, bridgeReady))
	// A scheduled launch carries the unattended mark.
	h.runs.grantLease(t.Context(), "wf_1", "nightly",
		scheduledLaunch(launchrule.Row{ID: "sched_1"}, time.Now().Add(time.Hour)), hostSec())

	h.dispatch(t.Context(), marotte.RunHostChatID("wf_1"), h.originOf(marotte.RunHostChatID("wf_1")), runCompleteFrame(t, "wf_1", string(marotte.RunStatusPaused)))

	l, held := h.runs.lease("wf_1")
	if !held {
		t.Fatal("the parked run lost its lease, so nothing knows it may not start twice")
	}
	if l.Recipe != "nightly" {
		t.Errorf("recipe = %q, want nightly: admission explains a blocking row from it", l.Recipe)
	}
	if l.ScheduleID != "sched_1" {
		t.Errorf("schedule_id = %q, want sched_1: the outcome has nowhere to be recorded "+
			"without it", l.ScheduleID)
	}
	if !l.Unattended {
		t.Error("the unattended mark went with the pause, so the permission floor would " +
			"leave the next ask waiting for a human who will never arrive")
	}
}

// A resident host session is handed back with no second load.
func TestEnsureResident_AResidentRunIsHandedBackWithNoLoad(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	incumbent := newFakeBridge()
	h.insertBridgeNow(marotte.RunHostChatID("wf_1"), testBridge(incumbent, bridgeReady))
	leaseParentless(t, h, "wf_1")
	second := newFakeBridge()
	fakeSourceOf(t, h).setFactory(func() engineSession { return second })

	host, err := h.runs.residentReleased(t.Context(), "wf_1")
	if err != nil {
		t.Fatalf("ensureResident on a resident run = %v, want the incumbent", err)
	}
	if host.sb.session() != incumbent {
		t.Error("the caller was handed a session other than the resident one")
	}
	if second.startCount() != 0 {
		t.Error("a second load was written for a run whose host session was resident")
	}
}

// session/load sends `_kiro/terminal/shell_type` first, so the host lane must be registered and forwarded before
// the load (KAS 2.27.0 otherwise stalls ~2s).
func TestEnsureResident_AHostRequestDuringTheLoadIsAnswered(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	leaseParentless(t, h, "wf_1")
	br.setCallResult(methodKiroWorkflowInspect, inspectPaused(t, "wf_1", ""))
	host := &hostRequestingBridge{fakeBridge: newFakeBridge(), answered: make(chan struct{})}
	fakeSourceOf(t, h).setFactory(func() engineSession { return host })

	if err := h.runs.resume(t.Context(), "wf_1", callerPage); err != nil {
		t.Fatalf("Resume on a non-resident parentless run = %v, want nil", err)
	}
	if !slices.Contains(host.callLog(), methodKiroWorkflowResume) {
		t.Errorf("the resume never reached the loaded host session; calls were %v", host.callLog())
	}
}

// hostRequestingBridge sends `_kiro/terminal/shell_type` from inside session/load and fails unless answered.
type hostRequestingBridge struct {
	*fakeBridge
	answered chan struct{}
	once     sync.Once
}

func (b *hostRequestingBridge) door(ctx context.Context, so *marotte.SessionOpts, eo *marotte.EngineOpts, load bool) error {
	if load {
		id := int64(41)
		b.deliver(&marotte.RPCResponse{ID: &id, Method: methodKiroShellType})
		select {
		case <-b.answered:
		case <-time.After(2 * time.Second):
			return errors.New("session/load: _kiro/terminal/shell_type was never answered")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return b.fakeBridge.door(ctx, so, eo, load)
}

func (b *hostRequestingBridge) Respond(ctx context.Context, id int64, result any, err error) error {
	b.once.Do(func() { close(b.answered) })
	return b.fakeBridge.Respond(ctx, id, result, err)
}

// The lease follows the unknown-outcome rule: armDeadline needs it, so dropping it on a cancellation leaves a taken
// retry unbounded.
func TestRetry_ACancelledRetryKeepsTheLeaseItMinted(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		cause     error
		wantLease bool
	}{
		// The client walked away mid-verb.
		"a cancelled retry keeps it": {context.Canceled, true},
		"a deadline keeps it":        {context.DeadlineExceeded, true},
		// A known refusal gives the lease back.
		"a refused retry gives it back": {errors.New("refused"), false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h, _, br := newTestHub()
			t.Cleanup(func() { shutdownHub(t, h) })
			br.callResults = map[string]json.RawMessage{
				methodKiroWorkflowList: parentlessRunList("wf_1"),
			}
			br.callErrs = map[string]error{methodKiroWorkflowRetry: tc.cause}
			if _, held := h.runs.lease("wf_1"); held {
				t.Fatal("the fixture holds a lease, so Retry mints none and this proves nothing")
			}

			aff := h.runs.affordance("wf_1", launchedHead("aborted", testLaunchSession, "publish"))
			if _, err := h.runs.retry(t.Context(), "wf_1", aff, h.runs.retrySends.at("wf_1")); err == nil {
				t.Fatal("a failed retry reported success")
			}
			if !slices.Contains(br.callLog(), methodKiroWorkflowRetry) {
				t.Fatalf("Setup: the retry never reached KAS; calls were %v", br.callLog())
			}
			why := "a run KAS may be driving cannot be bounded without the lease armDeadline reads"
			if !tc.wantLease {
				why = "a lease minted for a run that provably never re-drove was stranded"
			}
			if _, held := h.runs.lease("wf_1"); held != tc.wantLease {
				t.Errorf("lease held = %v, want %v: %s", held, tc.wantLease, why)
			}
		})
	}
}

// leasedNonResident is a leased parentless run whose host session is not resident, answering inspect with reply.
func leasedNonResident(t *testing.T, reply json.RawMessage, opts ...Option) (*Runtime, *fakeBridge) {
	t.Helper()
	h, _, br := newTestHub(opts...)
	t.Cleanup(func() { shutdownHub(t, h) })
	leaseParentless(t, h, "wf_1")
	br.setCallResult(methodKiroWorkflowInspect, reply)
	return h, br
}

// KAS reroutes a prompt only while the addressed step waits; past that it runs as an ordinary turn,
// so an ask the fresh read no longer holds is final and nothing is sent.
func TestAnswerInput_AMovedOnStepIsGone(t *testing.T) {
	t.Parallel()
	cases := map[string]json.RawMessage{
		"a different execution waits now": inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_other")),
		"the run is over":                 inspectReply(t, "wf_1", "failed", ""),
	}
	for name, reply := range cases {
		t.Run(name, func(t *testing.T) {
			h, br := leasedNonResident(t, reply)

			err := h.runs.answerInput(t.Context(), "wf_1", markerlessAskID(h, "wf_1", reviewPath, "sess_step"), "the main branch", nil)
			if !errors.Is(err, errAskGone) {
				t.Fatalf("AnswerInput for a moved-on step = %v, want errAskGone", err)
			}
			if slices.Contains(br.callLog(), marotte.MethodPrompt) {
				t.Error("the answer was sent anyway; KAS runs it as an ordinary turn on a step nobody asked to steer")
			}
		})
	}
}

// The answering request registers its own pending before its read, which holds every ask of the run;
// KAS's own refusal conditions still refuse it.
func TestAnswerInput_ARunningSiblingRefusesTheAnswer(t *testing.T) {
	t.Parallel()
	h, br := leasedNonResident(t, inspectAsk(t, "wf_1", marotte.RunStatusRunning,
		parkedStep("review", "sess_step"), askStepNode{id: "build", status: "running", session: "sess_build"}))
	askID := markerlessAskID(h, "wf_1", reviewPath, "sess_step")

	if err := h.runs.answerInput(t.Context(), "wf_1", askID, "the main branch", nil); !errors.Is(err, errAskBranchRunning) {
		t.Fatalf("AnswerInput beside a running branch = %v, want errAskBranchRunning", err)
	}
	if slices.Contains(br.callLog(), marotte.MethodPrompt) {
		t.Error("the answer was sent while a sibling ran, where KAS declines the reroute")
	}
	if p := lastAsksOf(t, h, "wf_1"); len(p.Asks) != 1 || p.Asks[0].Blocked != marotte.RunAskBranchRunning {
		t.Errorf("after the refusal the run publishes %+v, want its ask shown, blocked by the running branch", p.Asks)
	}
}

// Each parked branch is its own ask, so the second one is answered at its own session.
func TestAnswerInput_AParkedBranchIsAnsweredAtItsOwnSession(t *testing.T) {
	t.Parallel()
	h, br := leasedNonResident(t, inspectAsk(t, "wf_1", marotte.RunStatusPaused,
		parkedStep("branch_a", "sess_a"), parkedStep("branch_b", "sess_b")))
	askID := markerlessAskID(h, "wf_1", workflow.PathKey([]string{"root", "branch_b"}), "sess_b")

	if err := h.runs.answerInput(t.Context(), "wf_1", askID, "the main branch", nil); err != nil {
		t.Fatalf("AnswerInput for the second parked branch = %v, want nil", err)
	}
	if got := br.paramsFor(marotte.MethodPrompt)["sessionId"]; got != "sess_b" {
		t.Errorf("sessionId = %v, want sess_b", got)
	}
}

// A read that fails is not "nothing waits": nothing is sent, the refusal is retryable, and the
// answer's pending registration is gone so the card is sendable again.
func TestAnswerInput_AnUnreadableRunRefusesRetryably(t *testing.T) {
	t.Parallel()
	h, br := leasedNonResident(t, nil)
	br.setCallErr(methodKiroWorkflowInspect, errors.New("engine ended"))

	err := h.runs.answerInput(t.Context(), "wf_1", markerlessAskID(h, "wf_1", reviewPath, "sess_step"), "the main branch", nil)
	if !errors.Is(err, errAskUnreadable) {
		t.Fatalf("AnswerInput with an unreadable run = %v, want errAskUnreadable", err)
	}
	if status, _, _ := command.StatusOf(err); status != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", status)
	}
	if slices.Contains(br.callLog(), marotte.MethodPrompt) {
		t.Error("an answer was sent to a run marotte could not read")
	}
	if p := h.runs.asks.get("wf_1").pendingOf(); p != nil {
		t.Error("the refused answer left its pending set, so every card stays disabled")
	}
	if lastAsksOf(t, h, "wf_1").Reachable {
		t.Error("the run reads reachable after a failed read")
	}
}

// A run marotte holds no lease for has no cell: the answer is refused before any session is made resident.
func TestAnswerInput_AnUnleasedRunMakesNoSessionResident(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	br.callResults = map[string]json.RawMessage{methodKiroWorkflowList: parentlessRunList("wf_1")}

	before := br.startCount()
	if err := h.runs.answerInput(t.Context(), "wf_1", "a1", "the main branch", nil); !errors.Is(err, errAskGone) {
		t.Fatalf("AnswerInput for an unleased run = %v, want errAskGone", err)
	}
	if got := br.startCount() - before; got != 0 {
		t.Errorf("session doors during the call = %d, want 0", got)
	}
}

// Cancel is an engine call on the run id: it opens no host session.
func TestCancel_MakesNoSessionResident(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowList:    parentlessRunList("wf_1"),
		methodKiroWorkflowCancel:  json.RawMessage(`{}`),
		methodKiroWorkflowInspect: inspectReply(t, "wf_1", "aborted", ""),
	}
	h.runs.grantLease(t.Context(), "wf_1", "nightly", manualLaunch(), hostSec())

	before := br.startCount()
	if err := h.runs.cancel(t.Context(), "wf_1", callerPage); err != nil {
		t.Fatalf("Cancel on a non-resident run = %v, want nil", err)
	}
	if got := br.startCount() - before; got != 0 {
		t.Errorf("session doors during a cancel = %d, want 0", got)
	}
	if h.bridge.mgr.get(marotte.RunHostChatID("wf_1")) != nil {
		t.Error("cancel registered a host session")
	}
	if !slices.Contains(br.callLog(), methodKiroWorkflowCancel) {
		t.Errorf("the cancel verb never went out; calls were %v", br.callLog())
	}
}

// A failed run stays openable with no lease and no host session: the read is an engine call and passes `state` and
// `nodePlan` through.
func TestHandleRun_AParkedRunsPageRendersWithNoLeaseAndNoHostSession(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	tree, err := json.Marshal(map[string]any{
		"workflowId": "wf_1",
		"state": map[string]any{
			"status":      string(marotte.RunStatusPaused),
			"pauseReason": "Step 'review' is waiting for user input.",
			"root": map[string]any{
				"nodeId": "review", "type": "step", "status": string(marotte.RunStatusPaused),
			},
		},
		"nodePlan": map[string]any{"type": "sequence"},
	})
	if err != nil {
		t.Fatalf("marshal inspect: %v", err)
	}
	br.callResults = map[string]json.RawMessage{methodKiroWorkflowInspect: tree}

	if _, held := h.runs.lease("wf_1"); held {
		t.Fatal("the fixture holds a lease, so this exercises the wrong state")
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/runs/wf_1", nil)
	req.SetPathValue("id", "wf_1")
	h.runRoutes.handleRun(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/runs/wf_1 with no lease and no host session = %d, want 200: %s",
			rec.Code, rec.Body.String())
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode the reply: %v", err)
	}
	for _, key := range []string{"state", "nodePlan"} {
		if _, ok := got[key]; !ok {
			t.Errorf("the reply carries no %q, so the tab has no tree to render", key)
		}
	}
	if h.bridge.mgr.get(marotte.RunHostChatID("wf_1")) != nil {
		t.Error("the read made a host session resident")
	}
}

// A parentless run's host session loads its launching session with the presets its lease recorded at launch, never
// the current profile's: a fresh session would make its steps ask, and today's profile is not the launch's.
func TestEnsureResident_LoadsAParentlessRunsLaunchingSession(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	leaseParentless(t, h, "wf_1", "preset-at-launch")
	br.setCallResult(methodKiroWorkflowInspect, inspectPaused(t, "wf_1", ""))

	if err := h.runs.resume(t.Context(), "wf_1", callerPage); err != nil {
		t.Fatalf("Resume on a non-resident parentless run = %v, want nil", err)
	}
	opts := br.lastSessionOpts()
	if opts == nil || opts.SessionID != testLaunchSession || opts.Role != marotte.SessionRoleHost {
		t.Fatalf("the door was %+v, want a host load of the launching session %q", opts, testLaunchSession)
	}
	if !slices.Equal(opts.Presets, []string{"preset-at-launch"}) {
		t.Errorf("the load carried presets %v, want the lease's [preset-at-launch]", opts.Presets)
	}
	if h.bridge.mgr.get(marotte.RunHostChatID("wf_1")) == nil {
		t.Error("the loaded host session is not registered under the run's synthetic chat id")
	}
	if !slices.Contains(br.callLog(), methodKiroWorkflowResume) {
		t.Errorf("the resume never reached KAS; calls were %v", br.callLog())
	}
}

// A chat-parented run is made resident through its chat's own door, never as a host lane; a refused verb leaves the
// chat's session open.
func TestEnsureResident_AChatParentedRunIsMadeResidentThroughItsChat(t *testing.T) {
	t.Parallel()
	h, cs, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowInspect: inspectLaunched(t, "wf_1", marotte.RunStatusPaused, "sess_owned", "publish"),
	}
	br.setCallRPCErr(methodKiroWorkflowResume, &marotte.RPCError{Code: -32603, Message: "Workflow wf_1 is not registered."})
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.RecordSession("sess_owned")
		return true
	}); err != nil {
		t.Fatalf("Setup: seeding the chat: %s", err)
	}

	if err := h.runs.resume(t.Context(), "wf_1", callerPage); err == nil {
		t.Fatal("Setup: the scripted resume refusal did not happen")
	}
	if opts := br.lastSessionOpts(); opts == nil || opts.SessionID != "sess_owned" || opts.Role != marotte.SessionRoleChat {
		t.Errorf("the door was %+v, want the chat's own session loaded through its chat", opts)
	}
	if sb := h.bridge.mgr.get("c1"); sb == nil || !sb.session().Open() {
		t.Fatal("a refused verb closed the chat's session, which belongs to the conversation")
	}
	if h.bridge.mgr.get(marotte.RunHostChatID("wf_1")) != nil {
		t.Error("a host lane was registered for a chat-parented run")
	}
}

// A lease no load can hold refuses the verb as a run state: nothing is registered, the chat's session stays, the
// ask stays offered.
func TestEnsureResident_ALaunchingSessionNoLoadCanHoldRefusesTheVerb(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		lease     runlease.Lease
		otherRuns []runlease.Lease
		chain     []string
		// want is the refusal; nil is errLaunchSessionUnavailable.
		want error
	}{
		"the lease records no launching session": {
			lease: runlease.Lease{WorkflowID: "wf_1", Host: hostSec()},
		},
		"the lease records no security profile": {
			lease: runlease.Lease{WorkflowID: "wf_1", ParentSessionID: testLaunchSession},
			want:  runlease.ErrNoHostSecurity,
		},
		"the run came from a segment the chat has retired, and the current one launched a run too": {
			lease:     runlease.Lease{WorkflowID: "wf_1", ChatID: "c1", ParentSessionID: "sess_launched_from"},
			otherRuns: []runlease.Lease{{WorkflowID: "wf_2", ChatID: "c1", ParentSessionID: "sess_now"}},
			chain:     []string{"sess_launched_from", "sess_now"},
			want:      errLaunchedFromEarlierSession,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h, cs, br := newTestHub()
			t.Cleanup(func() { shutdownHub(t, h) })
			if len(tc.chain) > 0 {
				if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
					c.Name = "Launcher"
					for _, s := range tc.chain {
						c.RecordSession(s)
					}
					return true
				}); err != nil {
					t.Fatalf("Setup: seeding the chat: %s", err)
				}
			}
			leaseRun(t, h, tc.lease)
			for _, l := range tc.otherRuns {
				leaseRun(t, h, l)
			}

			want := tc.want
			if want == nil {
				want = errLaunchSessionUnavailable
			}
			err := h.runs.answerInput(t.Context(), "wf_1", "a1", "the main branch", nil)
			if !errors.Is(err, want) {
				t.Fatalf("AnswerInput = %v, want %v", err, want)
			}
			if errors.Is(err, errRunHostStart) {
				t.Error("a state of the run was reported as a load fault on this server")
			}
			if calls := br.callLog(); slices.Contains(calls, marotte.MethodPrompt) {
				t.Errorf("the answer was sent although no session holds the launching session; calls were %v", calls)
			}
			if h.bridge.mgr.get(marotte.RunHostChatID("wf_1")) != nil {
				t.Error("a host lane was left registered for a run nothing can drive")
			}
			if len(tc.chain) > 0 && h.bridge.mgr.get("c1") == nil {
				t.Error("the refused verb closed the chat's session, which belongs to the conversation")
			}
			if h.runs.asks.get("wf_1").pendingOf() != nil {
				t.Error("a verb that never reached KAS left the run's answer pending")
			}
		})
	}
}

// Retry is never sent under another session. The chat's current session launched a run of its own, so the chat does
// not go back to the retried run's.
func TestRetry_RefusesARunWhoseLaunchingSegmentTheChatRetired(t *testing.T) {
	t.Parallel()
	h, cs, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	leaseRun(t, h, runlease.Lease{WorkflowID: "wf_2", ChatID: "c1", ParentSessionID: "sess_now"})
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowList: kasRuns(t, map[string]any{
			"workflowId": "wf_1", "status": "aborted", "parentSessionId": "sess_launched_from",
		}),
	}
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.RecordSession("sess_launched_from")
		c.RecordSession("sess_now")
		return true
	}); err != nil {
		t.Fatalf("Setup: seeding the chat: %s", err)
	}

	_, err := h.runs.retry(t.Context(), "wf_1", h.runs.affordance("wf_1", launchedHead("aborted", "sess_launched_from", "publish")), h.runs.retrySends.at("wf_1"))
	if !errors.Is(err, errLaunchSessionUnavailable) {
		t.Fatalf("Retry = %v, want errLaunchSessionUnavailable", err)
	}
	if slices.Contains(br.callLog(), methodKiroWorkflowRetry) {
		t.Error("the retry was sent under a session the run was not launched from")
	}
}

// A refused load is a server fault, not a run state; nothing is left registered.
func TestEnsureResident_AFailedLoadIsAFaultOnThisServer(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		loadErr error
		leased  bool
	}{
		"KAS refuses the load": {leased: true, loadErr: fmt.Errorf("session/load: %w",
			&marotte.RPCError{Code: -32603, Message: "Internal error"})},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h, _, br := newTestHub()
			t.Cleanup(func() { shutdownHub(t, h) })
			br.callResults = map[string]json.RawMessage{
				methodKiroWorkflowInspect: inspectLaunched(t, "wf_1", marotte.RunStatusPaused, testLaunchSession, "publish"),
			}
			br.loadErr = tc.loadErr
			if tc.leased {
				leaseParentless(t, h, "wf_1")
			}
			starts := br.startCount()

			err := h.runs.resume(t.Context(), "wf_1", callerPage)
			if !errors.Is(err, errRunHostStart) {
				t.Fatalf("Resume = %v, want errRunHostStart", err)
			}
			if errors.Is(err, errLaunchSessionUnavailable) {
				t.Error("a fault on this server was reported as a state of the run")
			}
			if got := br.startCount() - starts; got != 0 {
				t.Errorf("%d sessions opened, want 0: no fresh session may stand in", got)
			}
			if h.bridge.mgr.get(marotte.RunHostChatID("wf_1")) != nil {
				t.Error("a host lane was left registered for a run nothing loaded")
			}
			if slices.Contains(br.callLog(), methodKiroWorkflowResume) {
				t.Error("the resume was sent although no session holds the launching session")
			}
		})
	}
}

// A refused load of the chat that launched a live run is a fault on this server, and the chat keeps its session: a
// fresh one could never drive the run.
func TestEnsureResident_AChatParentedRunsFailedLoadKeepsTheChatsSession(t *testing.T) {
	t.Parallel()
	h, cs, fakes := lostRecordHub(t, func(b *fakeBridge) {
		b.loadErr = fmt.Errorf("session/load: %w", &marotte.RPCError{Code: -32603, Message: "Internal error"})
	})
	onSession(t, cs, "c1", "sess_owned")
	boundTurn(t, cs, "c1", "sess_owned")
	leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1", ChatID: "c1", ParentSessionID: "sess_owned"})

	err := h.runs.answerInput(t.Context(), "wf_1", "a1", "the main branch", nil)

	if !errors.Is(err, errRunHostStart) {
		t.Errorf("AnswerInput = %v, want errRunHostStart", err)
	}
	if rec := chatRecord(t, cs, "c1"); rec.ACPSessionID != "sess_owned" {
		t.Errorf("chat runs %q, want sess_owned kept", rec.ACPSessionID)
	}
	if _, loads := fakes.doors(); slices.Contains(loads, false) {
		t.Errorf("doors (load?) = %v, want no session/new", loads)
	}
	if got := contextResets(t, cs, "c1"); len(got) != 0 {
		t.Errorf("context resets = %v, want none", got)
	}
}

// A launching session kiro-cli holds no record of is a state of the run, answered 409 like one no load can hold, and
// nothing stands in for it.
func TestEnsureResident_AGoneLaunchingSessionIsUnavailable(t *testing.T) {
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowList:    parentlessRunList("wf_1"),
		methodKiroWorkflowInspect: inspectPaused(t, "wf_1", ""),
	}
	br.loadErr = fmt.Errorf("session/load: %w",
		&marotte.RPCError{Code: -32000, Message: "Session '" + testLaunchSession + "' not found"})
	leaseParentless(t, h, "wf_1")
	starts := br.startCount()

	err := h.runs.resume(t.Context(), "wf_1", callerPage)
	if !errors.Is(err, errLaunchSessionUnavailable) {
		t.Fatalf("Resume = %v, want errLaunchSessionUnavailable", err)
	}
	if errors.Is(err, errRunHostStart) {
		t.Error("a run state was reported as a fault on this server")
	}
	if got := br.startCount() - starts; got != 0 {
		t.Errorf("%d sessions opened, want 0: no fresh session may stand in", got)
	}
	if h.bridge.mgr.get(marotte.RunHostChatID("wf_1")) != nil {
		t.Error("a host lane was left registered for a run nothing loaded")
	}
	if slices.Contains(br.callLog(), methodKiroWorkflowResume) {
		t.Error("the resume was sent although no session holds the launching session")
	}
}

// A launch session no load can hold is a 409; a run kiro-cli does not know is a 404; a refused load is a 500.
func TestControlHandler_SplitsAnUnavailableLaunchSessionFromAFailedLoad(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		inspect func(t *testing.T) json.RawMessage
		loadErr error
		leased  bool
		want    int
	}{
		"no launching session is a 409": {
			inspect: func(t *testing.T) json.RawMessage { return inspectReply(t, "wf_1", "paused", "") },
			want:    http.StatusConflict,
		},
		"a run kiro-cli does not know is a 404": {want: http.StatusNotFound},
		"a refused load is a 500": {
			inspect: func(t *testing.T) json.RawMessage {
				return inspectLaunched(t, "wf_1", marotte.RunStatusPaused, testLaunchSession, "publish")
			},
			leased:  true,
			loadErr: fmt.Errorf("session/load: %w", &marotte.RPCError{Code: -32603, Message: "Internal error"}),
			want:    http.StatusInternalServerError,
		},
		"a launching session kiro-cli holds no record of is a 409": {
			inspect: func(t *testing.T) json.RawMessage {
				return inspectLaunched(t, "wf_1", marotte.RunStatusPaused, testLaunchSession, "publish")
			},
			leased: true,
			loadErr: fmt.Errorf("session/load: %w",
				&marotte.RPCError{Code: -32000, Message: "Session '" + testLaunchSession + "' not found"}),
			want: http.StatusConflict,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h, _, br := newTestHub()
			t.Cleanup(func() { shutdownHub(t, h) })
			if tc.inspect != nil {
				br.setCallResult(methodKiroWorkflowInspect, tc.inspect(t))
			} else {
				br.setCallRPCErr(methodKiroWorkflowInspect, workflowNotFoundErr())
			}
			br.loadErr = tc.loadErr
			if tc.leased {
				leaseParentless(t, h, "wf_1")
			}

			req := httptest.NewRequest(http.MethodPost, "/api/runs/wf_1/resume", nil)
			req.SetPathValue("id", "wf_1")
			rec := httptest.NewRecorder()
			h.runRoutes.handleResume(rec, req)

			if rec.Code != tc.want {
				t.Fatalf("resume = %d, want %d: %s", rec.Code, tc.want, rec.Body)
			}
			if tc.want == http.StatusConflict && !strings.Contains(rec.Body.String(), "Cancel and delete still work") {
				t.Errorf("the body = %s, want the sentence naming what still works", rec.Body)
			}
		})
	}
}

// A run from a retired segment is refused even with its chat open, while the chat's current session launched a run
// of its own.
func TestRetry_RefusesARetiredSegmentRunWhileItsChatIsOpen(t *testing.T) {
	t.Parallel()
	h, cs, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	leaseRun(t, h, runlease.Lease{WorkflowID: "wf_2", ChatID: "c1", ParentSessionID: "sess_now"})
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowList: kasRuns(t, map[string]any{
			"workflowId": "wf_1", "status": "aborted", "parentSessionId": "sess_launched_from",
		}),
		methodKiroWorkflowRetry: json.RawMessage(`{}`),
	}
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.RecordSession("sess_launched_from")
		c.RecordSession("sess_now")
		return true
	}); err != nil {
		t.Fatalf("Setup: seeding the chat: %s", err)
	}
	open, err := h.coord.openReleased(t.Context(), "c1", "")
	if err != nil || open.SessionID() != "sess_now" {
		t.Fatalf("Setup: opening the chat = (%v, %v), want it live on sess_now", open, err)
	}

	_, err = h.runs.retry(t.Context(), "wf_1", h.runs.affordance("wf_1", launchedHead("aborted", "sess_launched_from", "publish")), h.runs.retrySends.at("wf_1"))
	if !errors.Is(err, errLaunchedFromEarlierSession) {
		t.Fatalf("Retry = %v, want errLaunchedFromEarlierSession", err)
	}
	if slices.Contains(br.callLog(), methodKiroWorkflowRetry) {
		t.Error("the retry was sent on a chat open on a session the run was not launched from")
	}
}

// An unleased run's origin is read by key: a read kiro-cli did not answer is errRunUnread (503), a run it does not
// know is errRunNotListed (404), and any other read failure is a fault on this server (500).
func TestEnsureResident_AnUnleasedRunsFailedReadSaysWhy(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		rpcErr *marotte.RPCError
		err    error
		want   error
	}{
		"unanswered": {err: fmt.Errorf("workflow inspect call: %w", context.DeadlineExceeded), want: errRunUnread},
		"not found":  {rpcErr: workflowNotFoundErr(), want: errRunNotListed},
		"refused":    {err: errors.New("engine fault"), want: errRunHostStart},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h, _, br := newTestHub()
			t.Cleanup(func() { shutdownHub(t, h) })
			if tc.rpcErr != nil {
				br.setCallRPCErr(methodKiroWorkflowInspect, tc.rpcErr)
			} else {
				br.setCallErr(methodKiroWorkflowInspect, tc.err)
			}

			_, release, err := h.runs.ensureResident(t.Context(), "wf_1")
			release()
			if !errors.Is(err, tc.want) {
				t.Errorf("ensureResident = %v, want %v", err, tc.want)
			}
			if br.called(methodKiroWorkflowList) {
				t.Error("an unleased run's origin was read from the whole run inventory")
			}
		})
	}
}

// An incomplete chat scan proves nothing: the unreadable chat may own the session, so the verb is a retryable 503.
func TestEnsureResident_AnIncompleteChatScanRefusesToLoadAsAHost(t *testing.T) {
	t.Parallel()
	h, cs, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowInspect: inspectLaunched(t, "wf_1", marotte.RunStatusPaused, testLaunchSession, "publish"),
	}
	unreadable := filepath.Join(cs.Dir(), "c9")
	if err := os.MkdirAll(unreadable, 0o700); err != nil {
		t.Fatalf("Setup: %s", err)
	}
	if err := os.WriteFile(filepath.Join(unreadable, "chat.json"), []byte("{"), 0o600); err != nil {
		t.Fatalf("Setup: %s", err)
	}
	starts := br.startCount()

	err := h.runs.resume(t.Context(), "wf_1", callerPage)
	if code, _, _ := command.StatusOf(err); code != http.StatusServiceUnavailable || !errors.Is(err, errLauncherUnread) {
		t.Fatalf("Resume = %v (status %d), want 503 errLauncherUnread: a later try may read every chat", err, code)
	}
	if got := br.startCount() - starts; got != 0 {
		t.Errorf("%d sessions opened, want 0: the session may belong to the unreadable chat", got)
	}
	if h.bridge.mgr.get(marotte.RunHostChatID("wf_1")) != nil {
		t.Error("a host lane was registered on a session no complete scan proved parentless")
	}
}

// nonResidentRunInBubble is a leased parentless run whose host load waits on gate.
func nonResidentRunInBubble(t *testing.T) (h *Runtime, host *fakeBridge, gate chan struct{}) {
	t.Helper()
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowInspect: inspectReply(t, "wf_1", marotte.RunStatusPaused, ""),
	}
	leaseParentless(t, h, "wf_1")
	host = newFakeBridge()
	gate = make(chan struct{})
	host.startGate = gate
	fakeSourceOf(t, h).setFactory(func() engineSession { return host })
	return h, host, gate
}

func TestEnsureResident_ConcurrentVerbsLoadOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, host, gate := nonResidentRunInBubble(t)

		errs := make(chan error, 2)
		go func() { errs <- h.runs.resume(t.Context(), "wf_1", callerPage) }()
		go func() { errs <- h.runs.resume(t.Context(), "wf_1", callerPage) }()
		// Both verbs are parked: one in the load, one on the run's lock.
		synctest.Wait()
		if got := host.startCount(); got != 0 {
			t.Fatalf("Setup: %d loads finished before the gate opened", got)
		}
		close(gate)

		for range 2 {
			if err := <-errs; err != nil {
				t.Errorf("Resume on a run another verb was loading = %v, want nil", err)
			}
		}
		if got := host.startCount(); got != 1 {
			t.Errorf("%d loads of the launching session, want 1", got)
		}
		if got := countCalls(host, methodKiroWorkflowResume); got != 2 {
			t.Errorf("%d resumes reached the host session, want 2; calls were %v", got, host.callLog())
		}
	})
}

func TestEnsureResident_AVerbThatGivesUpWaitingDoesNothing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, host, gate := nonResidentRunInBubble(t)

		first := make(chan error, 1)
		go func() { first <- h.runs.resume(t.Context(), "wf_1", callerPage) }()
		synctest.Wait()
		waiterCtx, giveUp := context.WithCancel(t.Context())
		waiter := make(chan error, 1)
		go func() { waiter <- h.runs.resume(waiterCtx, "wf_1", callerPage) }()
		synctest.Wait()
		giveUp()
		if err := <-waiter; !errors.Is(err, context.Canceled) {
			t.Fatalf("the waiting Resume = %v, want its own cancellation", err)
		}
		close(gate)

		if err := <-first; err != nil {
			t.Fatalf("the loading Resume = %v, want nil", err)
		}
		synctest.Wait()
		if got := countCalls(host, methodKiroWorkflowResume); got != 1 {
			t.Errorf("%d resumes reached the host session, want only the loading verb's; calls were %v",
				got, host.callLog())
		}
		if got := host.startCount(); got != 1 {
			t.Errorf("%d loads, want 1", got)
		}
	})
}

func TestStepGate_AnEndedWaitHoldsNothing(t *testing.T) {
	t.Run("a free lock and an ended context", func(t *testing.T) {
		gate := newStepSteers(nil, nil)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if release, err := gate.lock(ctx, "wf_1"); !errors.Is(err, context.Canceled) {
			if err == nil {
				release()
			}
			t.Fatalf("lock on a free gate with an ended context = %v, want context.Canceled", err)
		}
	})
	t.Run("a waiter cancelled before its predecessor releases", func(t *testing.T) {
		// The waiter sees cancellation and release together, so a lock letting either win would acquire sometime.
		for range 64 {
			synctest.Test(t, func(t *testing.T) {
				gate := newStepSteers(nil, nil)
				release, err := gate.lock(t.Context(), "wf_1")
				if err != nil {
					t.Fatalf("Setup: the first lock = %v", err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				got := make(chan error, 1)
				go func() {
					r, err := gate.lock(ctx, "wf_1")
					if err == nil {
						r()
					}
					got <- err
				}()
				synctest.Wait()
				cancel()
				release()
				if err := <-got; !errors.Is(err, context.Canceled) {
					t.Fatalf("lock = %v for a waiter whose context ended before the gate freed, want context.Canceled", err)
				}
				next, cancelNext := context.WithTimeout(t.Context(), time.Second)
				defer cancelNext()
				again, err := gate.lock(next, "wf_1")
				if err != nil {
					t.Fatalf("lock after the cancelled waiter left = %v, want the gate free", err)
				}
				again()
			})
		}
	})
}

// answersWithin runs call on its own goroutine and fails the test when it has not returned 2 s in, far past the
// shortened answer budget the callers set.
func answersWithin[T any](t *testing.T, call func() T) T {
	t.Helper()
	done := make(chan T, 1)
	go func() { done <- call() }()
	select {
	case got := <-done:
		return got
	case <-time.After(2 * time.Second):
		t.Fatal("the verb is still waiting 2s in, want an answer at the answer budget")
		var zero T
		return zero
	}
}

// gatedHostRun is a leased parentless run answering inspect with reply, whose host load waits until release.
func gatedHostRun(t *testing.T, reply json.RawMessage, opts ...Option) (h *Runtime, host *fakeBridge, release func()) {
	t.Helper()
	h, br := leasedNonResident(t, reply, opts...)
	br.setCallResult(methodKiroWorkflowList, parentlessRunList("wf_1"))
	h.runs.log = newRunLog(t.TempDir())
	host = newFakeBridge()
	gate := make(chan struct{})
	host.startGate = gate
	fakeSourceOf(t, h).setFactory(func() engineSession { return host })
	release = sync.OnceFunc(func() { close(gate) })
	// After the hub's own cleanup, so it runs first and the shutdown finds no door parked.
	t.Cleanup(release)
	return h, host, release
}

// gatedChatRun is wf_1 launched from chat c1's session sess_owned, its review step paused, with c1's load held until
// release.
func gatedChatRun(t *testing.T, opts ...Option) (h *Runtime, br *fakeBridge, release func()) {
	t.Helper()
	h, cs, br := newTestHub(opts...)
	t.Cleanup(func() { shutdownHub(t, h) })
	h.runs.log = newRunLog(t.TempDir())
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "Launcher"
		c.RecordSession("sess_owned")
		return true
	}); err != nil {
		t.Fatalf("Setup: seeding the chat: %s", err)
	}
	leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1", ChatID: "c1", ParentSessionID: "sess_owned"})
	br.setCallResult(methodKiroWorkflowInspect, oneStepInspect(t, marotte.RunStatusPaused, marotte.RunNodeStatusPaused, "sess_step"))
	h.runs.RunNodeStart(t.Context(), reviewStep("sess_step"), "")
	gate := make(chan struct{})
	br.mu.Lock()
	br.startGate = gate
	br.mu.Unlock()
	release = sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	return h, br, release
}

func runLogLen(t *testing.T, h *Runtime) int {
	t.Helper()
	l, err := h.runs.log.log(t.Context(), "wf_1")
	if err != nil {
		t.Fatalf("Setup: the run log is unreadable: %v", err)
	}
	if l == nil {
		return 0
	}
	all, err := l.All()
	if err != nil {
		t.Fatalf("Setup: reading the run log: %v", err)
	}
	return len(all)
}

// kiro-cli can leave a session/load unanswered after an engine restart; the person's send answers inside the
// browser's budget instead of waiting on the load, and places nothing.
func TestMessageStep_AnUnansweredLoadOfTheLaunchingSessionAnswersWithinTheBudget(t *testing.T) {
	t.Parallel()
	h, br, _ := gatedChatRun(t, withAnswerBudget(200*time.Millisecond))
	before := runLogLen(t, h)

	err := answersWithin(t, func() error {
		_, err := h.runs.messageStep(t.Context(), h.runs.residentUntil(h.lifecycle.answerDeadline()), "wf_1", reviewPath, "carry on", "m-1", "", nil)
		return err
	})

	if !errors.Is(err, errRunHostSlow) {
		t.Fatalf("MessageStep under an unanswered load = %v, want errRunHostSlow", err)
	}
	if slices.Contains(br.callLog(), marotte.MethodPrompt) {
		t.Error("the words were sent although the launching session never loaded")
	}
	if got := runLogLen(t, h); got != before {
		t.Errorf("the run log holds %d entries after the refused send, want %d: the answer says nothing was sent", got, before)
	}
}

func TestRunRequestVerbs_AnUnansweredLoadAnswersRunHostSlow(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		reply func(t *testing.T) json.RawMessage
		call  func(ctx context.Context, h *Runtime) error
	}{
		{
			name:  "a resume",
			reply: func(t *testing.T) json.RawMessage { return inspectPaused(t, "wf_1", "") },
			call:  func(ctx context.Context, h *Runtime) error { return h.runs.resume(ctx, "wf_1", callerPage) },
		},
		{
			name:  "a repeat's finish",
			reply: inspectAtCap,
			call: func(ctx context.Context, h *Runtime) error {
				return h.runs.finishRepeat(ctx, "wf_1", "loop", callerPage)
			},
		},
		{
			name: "a paused step's end",
			reply: func(t *testing.T) json.RawMessage {
				return stepEndTree(t, &stepEndCase{Run: "paused", Node: "paused", Type: stepNodeType})
			},
			call: func(ctx context.Context, h *Runtime) error {
				return h.runs.endStep(ctx, "wf_1", targetPath, runStepCompleted, "", callerPage)
			},
		},
		{
			name: "an answer",
			reply: func(t *testing.T) json.RawMessage {
				return inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step"))
			},
			call: func(ctx context.Context, h *Runtime) error {
				return h.runs.answerInput(ctx, "wf_1", markerlessAskID(h, "wf_1", reviewPath, "sess_step"), "the main branch", nil)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// The bubble's clock moves only while every goroutine waits, so the budget runs out on the held load
			// and never on a stalled scheduler before the load starts.
			synctest.Test(t, func(t *testing.T) {
				h, host, release := gatedHostRun(t, tc.reply(t), withAnswerBudget(200*time.Millisecond))

				err := answersWithin(t, func() error { return tc.call(t.Context(), h) })
				if !errors.Is(err, errRunHostSlow) {
					t.Fatalf("the verb under an unanswered load = %v, want errRunHostSlow", err)
				}

				release()
				synctest.Wait()
				if h.runs.residentRunHost("wf_1") == nil {
					t.Error("the load the verb gave up on never became resident, so the next verb loads again")
				}
				for _, m := range []string{methodKiroWorkflowResume, methodKiroWorkflowUpdate, marotte.MethodPrompt} {
					if slices.Contains(host.callLog(), m) {
						t.Errorf("%s reached the host session after the verb answered that nothing was sent", m)
					}
				}
			})
		})
	}
}

// personRunVerbs is every person's verb on wf_1 that waits for the run (transition).
func personRunVerbs() map[string]func(ctx context.Context, h *Runtime) error {
	return map[string]func(ctx context.Context, h *Runtime) error{
		"a resume": func(ctx context.Context, h *Runtime) error { return h.runs.resume(ctx, "wf_1", callerPage) },
		"a repeat's extension": func(ctx context.Context, h *Runtime) error {
			return h.runs.extendRepeat(ctx, "wf_1", "loop", 1, callerPage)
		},
		"a repeat's finish": func(ctx context.Context, h *Runtime) error {
			return h.runs.finishRepeat(ctx, "wf_1", "loop", callerPage)
		},
		"a paused step's end": func(ctx context.Context, h *Runtime) error {
			return h.runs.endStep(ctx, "wf_1", targetPath, runStepCompleted, "", callerPage)
		},
		"a pause": func(ctx context.Context, h *Runtime) error { return h.runs.pause(ctx, "wf_1", callerPage) },
	}
}

// After an engine restart marotte's own heal holds the run while it waits on the load; a person's verb queued behind
// it answers inside the browser's budget too.
func TestRunRequestVerbs_BehindAHealOnAnUnansweredLoadAnswersRunHostSlow(t *testing.T) {
	t.Parallel()
	for name, call := range personRunVerbs() {
		t.Run(name, func(t *testing.T) {
			h, host, release := gatedHostRun(t, inspectPaused(t, "wf_1", stalePauseReason), withAnswerBudget(200*time.Millisecond))
			parked := make(chan struct{})
			host.onStart = sync.OnceFunc(func() { close(parked) })
			healed := make(chan resumeOutcome, 1)
			go func() { healed <- h.runs.resumeIfInterrupted(t.Context(), "", "wf_1") }()
			select {
			case <-parked:
			case <-time.After(2 * time.Second):
				t.Fatal("Setup: the heal never reached the run's host load")
			}

			err := answersWithin(t, func() error { return call(t.Context(), h) })

			if !errors.Is(err, errRunHostSlow) {
				t.Errorf("the verb behind the heal = %v, want errRunHostSlow", err)
			}
			release()
			if got := <-healed; got != resumeWritten {
				t.Errorf("the heal = %v once its load finished, want its resume written", got)
			}
		})
	}
}

// A person's verb queued behind another person's verb parked on the load answers within its own budget, counted from
// when it was asked, not from when it got the run.
func TestRunRequestVerbs_QueuedBehindAParkedVerbAnswerWithinTheirOwnBudget(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		reply func(t *testing.T) json.RawMessage
		log   func(t *testing.T, h *Runtime)
		call  func(ctx context.Context, h *Runtime) error
	}{
		{
			name:  "a resume",
			reply: func(t *testing.T) json.RawMessage { return inspectPaused(t, "wf_1", "") },
			call:  func(ctx context.Context, h *Runtime) error { return h.runs.resume(ctx, "wf_1", callerPage) },
		},
		{
			name:  "a resume that answers a throttled step's question",
			reply: func(t *testing.T) json.RawMessage { return askPausedInspect(t, stepQuestionReason) },
			log: func(t *testing.T, h *Runtime) {
				h.runs.RunNodeStart(t.Context(), &translate.RunStep{RunID: "wf_1", NodePath: askPath, SessionID: "sess_step"}, "")
				stepAsks(t, h, askPath, true)
				stepTurnEnds(t, h, []string{"root", "ask"}, clientThrottle, marotte.StopReasonError)
			},
			call: func(ctx context.Context, h *Runtime) error { return h.runs.resume(ctx, "wf_1", callerPage) },
		},
		{
			name:  "a repeat's finish",
			reply: inspectAtCap,
			call: func(ctx context.Context, h *Runtime) error {
				return h.runs.finishRepeat(ctx, "wf_1", "loop", callerPage)
			},
		},
		{
			name: "a paused step's end",
			reply: func(t *testing.T) json.RawMessage {
				return stepEndTree(t, &stepEndCase{Run: "paused", Node: "paused", Type: stepNodeType})
			},
			call: func(ctx context.Context, h *Runtime) error {
				return h.runs.endStep(ctx, "wf_1", targetPath, runStepCompleted, "", callerPage)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const budget = 300 * time.Millisecond
			h, host, _ := gatedHostRun(t, tc.reply(t))
			if tc.log != nil {
				tc.log(t, h)
			}
			// The first verb's budget outlasts the test, so it holds the run until its caller leaves.
			var taken atomic.Int32
			deadlines := make(chan time.Time, 4)
			answerDeadlineOf(h, func() time.Time {
				if taken.Add(1) == 1 {
					return time.Now().Add(time.Minute)
				}
				d := time.Now().Add(budget)
				deadlines <- d
				return d
			})
			parked := make(chan struct{})
			host.onStart = sync.OnceFunc(func() { close(parked) })
			firstCtx, leave := context.WithCancel(t.Context())
			defer leave()
			first := make(chan error, 1)
			go func() { first <- tc.call(firstCtx, h) }()
			select {
			case <-parked:
			case <-time.After(2 * time.Second):
				t.Fatal("Setup: the first verb never reached the run's host load")
			}

			second := make(chan error, 1)
			go func() { second <- tc.call(t.Context(), h) }()
			var asked time.Time
			select {
			case asked = <-deadlines:
			case <-time.After(5 * time.Second):
				t.Fatal("the queued verb took no answer deadline while the first verb held the run, want its budget " +
					"to start when it is asked")
			}
			leave()
			var err error
			select {
			case err = <-second:
			case <-time.After(5 * time.Second):
				t.Fatal("the queued verb is still waiting 5s in, want an answer at its own answer budget")
			}
			answered := time.Now()

			if !errors.Is(err, errRunHostSlow) {
				t.Errorf("the queued verb = %v, want errRunHostSlow", err)
			}
			if answered.Before(asked) {
				t.Errorf("the queued verb answered %v before the deadline it took when asked, want it to wait that "+
					"budget out on the load", asked.Sub(answered))
			}
			select {
			case again := <-deadlines:
				t.Errorf("the queued verb took another answer deadline (%v after the first) once it got the run, "+
					"want its budget counted from when it was asked", again.Sub(asked))
			default:
			}
			if fErr := <-first; !errors.Is(fErr, context.Canceled) {
				t.Errorf("the first verb = %v once its caller left, want context.Canceled", fErr)
			}
		})
	}
}

// answerDeadlineOf replaces h's answer deadline (lifetime.answerDeadline) with f.
func answerDeadlineOf(h *Runtime, f func() time.Time) { h.lifecycle.answerBy = f }

// kiro-cli can leave `_kiro/workflow/inspect` unanswered too; a person's verb answers inside the browser's budget
// that it changed nothing.
func TestRunRequestVerbs_AnUnansweredInspectAnswersRunStateUnread(t *testing.T) {
	t.Parallel()
	for name, call := range personRunVerbs() {
		t.Run(name, func(t *testing.T) {
			// The bubble's clock moves only while every goroutine waits, so the budget runs out on the held inspect
			// and never on a stalled scheduler while the verb takes the run's lock.
			synctest.Test(t, func(t *testing.T) {
				h, br := leasedNonResident(t, inspectPaused(t, "wf_1", ""), withAnswerBudget(200*time.Millisecond))
				gate := make(chan struct{})
				br.setBlockOn(methodKiroWorkflowInspect, gate)
				t.Cleanup(func() { close(gate) })

				err := answersWithin(t, func() error { return call(t.Context(), h) })

				if !errors.Is(err, errRunStateUnread) {
					t.Errorf("the verb under an unanswered inspect = %v, want errRunStateUnread", err)
				}
				for _, m := range []string{methodKiroWorkflowPause, methodKiroWorkflowResume, methodKiroWorkflowUpdate} {
					if slices.Contains(br.callLog(), m) {
						t.Errorf("%s was sent although the run's state was never read", m)
					}
				}
			})
		})
	}
}

// The heal has nobody waiting on it: a load slower than the browser's budget still lets its answer land.
func TestHealAnswer_WaitsForASlowLoadPastTheRequestBudget(t *testing.T) {
	t.Parallel()
	h, host, release := gatedHostRun(t, oneStepInspect(t, marotte.RunStatusPaused, marotte.RunNodeStatusPaused, "sess_step"),
		withAnswerBudget(200*time.Millisecond))
	h.runs.RunNodeStart(t.Context(), reviewStep("sess_step"), "")
	a, err := h.runs.admitRunWork(holdClosed, "wf_1", "")
	if err != nil {
		t.Fatalf("Setup: admitting the heal: %v", err)
	}
	time.AfterFunc(600*time.Millisecond, release)

	wrote, err := h.runs.writeHealAnswer(t.Context(), a, "", "wf_1", []string{reviewPath})

	if err != nil || !wrote {
		t.Fatalf("writeHealAnswer = (%v, %v), want the answer written once the load finished", wrote, err)
	}
	if got := countCalls(host, marotte.MethodPrompt); got != 1 {
		t.Errorf("%d session/prompt calls on the host session, want 1", got)
	}
}

func TestResidentUntil_AReplayTimeoutOfTheLoadIsRunHostSlow(t *testing.T) {
	t.Parallel()
	replayTimeout := fmt.Errorf("session resume did not finish within 5m0s. kiro-cli stopped answering: %w",
		context.DeadlineExceeded)
	cases := map[string]func(t *testing.T) *Runtime{
		"a parentless run's host load": func(t *testing.T) *Runtime {
			h, _ := leasedNonResident(t, inspectPaused(t, "wf_1", ""))
			host := newFakeBridge()
			host.loadErr = replayTimeout
			fakeSourceOf(t, h).setFactory(func() engineSession { return host })
			return h
		},
		"a chat-parented run's chat load": func(t *testing.T) *Runtime {
			h, br, release := gatedChatRun(t)
			br.mu.Lock()
			br.loadErr = replayTimeout
			br.mu.Unlock()
			release()
			return h
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			h := setup(t)

			_, release, err := h.runs.residentUntil(h.lifecycle.answerDeadline())(t.Context(), "wf_1")
			release()

			if !errors.Is(err, errRunHostSlow) {
				t.Fatalf("residentUntil = %v, want errRunHostSlow: kiro-cli may still be replaying", err)
			}
			if errors.Is(err, errRunHostStart) {
				t.Error("a load that ran out of time was reported as a load fault on this server")
			}
		})
	}
}

func TestControlHandler_AnUnansweredLoadIs503WithTheSentence(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		reply  func(t *testing.T) json.RawMessage
		target string
		body   func(h *Runtime) any
	}{
		{
			name: "a step message",
			reply: func(t *testing.T) json.RawMessage {
				return oneStepInspect(t, marotte.RunStatusPaused, marotte.RunNodeStatusPaused, "sess_step")
			},
			target: "/api/runs/wf_1/steps/message?path=" + url.QueryEscape(reviewPath),
			body:   func(*Runtime) any { return marotte.RunStepMessageRequest{Text: "carry on", MessageID: "m-1"} },
		},
		{
			name: "a step's end",
			reply: func(t *testing.T) json.RawMessage {
				return stepEndTree(t, &stepEndCase{Run: "paused", Node: "paused", Type: stepNodeType})
			},
			target: "/api/runs/wf_1/steps/end?path=" + url.QueryEscape(targetPath),
			body:   func(*Runtime) any { return marotte.RunStepEndRequest{Status: marotte.RunStepEndCompleted} },
		},
		{
			name: "an answer",
			reply: func(t *testing.T) json.RawMessage {
				return inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step"))
			},
			target: "/api/runs/wf_1/answer",
			body: func(h *Runtime) any {
				return marotte.RunAnswerRequest{AskID: markerlessAskID(h, "wf_1", reviewPath, "sess_step"), Text: "the main branch"}
			},
		},
		{
			name:   "a repeat's finish",
			reply:  inspectAtCap,
			target: "/api/runs/wf_1/finish-loop",
			body:   func(*Runtime) any { return marotte.RunFinishLoopRequest{NodeID: "loop"} },
		},
		{
			name:   "a resume",
			reply:  func(t *testing.T) json.RawMessage { return inspectPaused(t, "wf_1", "") },
			target: "/api/runs/wf_1/resume",
			body:   func(*Runtime) any { return nil },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, _, _ := gatedHostRun(t, tc.reply(t), withAnswerBudget(200*time.Millisecond))
			mux := http.NewServeMux()
			h.runRoutes.register(mux)

			rec := answersWithin(t, func() *httptest.ResponseRecorder { return postStep(t, mux, tc.target, tc.body(h)) })

			if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "nothing was sent") {
				t.Errorf("POST %s under an unanswered load = %d %s, want 503 saying nothing was sent",
					tc.target, rec.Code, rec.Body)
			}
		})
	}
}

// A load kiro-cli still holds past the release report names its remedy; a chat close ending the load does not.
func TestControlHandler_AHeldLaunchSessionNamesTheAgentRestart(t *testing.T) {
	t.Parallel()
	loads := map[string]struct {
		loadErr     error
		want        int
		wantRestart bool
	}{
		"kiro-cli still holds the session":   {loadErr: marotte.ErrSessionClosing, want: http.StatusServiceUnavailable, wantRestart: true},
		"the chat's close ended the session": {loadErr: marotte.ErrChatClosedDuringCall, want: http.StatusInternalServerError},
	}
	routes := []struct {
		name   string
		reply  func(t *testing.T) json.RawMessage
		target string
		body   func(h *Runtime) any
	}{
		{
			name: "a step message",
			reply: func(t *testing.T) json.RawMessage {
				return oneStepInspect(t, marotte.RunStatusPaused, marotte.RunNodeStatusPaused, "sess_step")
			},
			target: "/api/runs/wf_1/steps/message?path=" + url.QueryEscape(reviewPath),
			body:   func(*Runtime) any { return marotte.RunStepMessageRequest{Text: "carry on", MessageID: "m-1"} },
		},
		{
			name: "an answer",
			reply: func(t *testing.T) json.RawMessage {
				return inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step"))
			},
			target: "/api/runs/wf_1/answer",
			body: func(h *Runtime) any {
				return marotte.RunAnswerRequest{AskID: markerlessAskID(h, "wf_1", reviewPath, "sess_step"), Text: "the main branch"}
			},
		},
		{
			name:   "a repeat's finish",
			reply:  inspectAtCap,
			target: "/api/runs/wf_1/finish-loop",
			body:   func(*Runtime) any { return marotte.RunFinishLoopRequest{NodeID: "loop"} },
		},
	}
	for _, rt := range routes {
		for name, tc := range loads {
			t.Run(rt.name+", "+name, func(t *testing.T) {
				h, _ := leasedNonResident(t, rt.reply(t))
				host := newFakeBridge()
				host.loadErr = tc.loadErr
				fakeSourceOf(t, h).setFactory(func() engineSession { return host })
				mux := http.NewServeMux()
				h.runRoutes.register(mux)

				rec := postStep(t, mux, rt.target, rt.body(h))

				if rec.Code != tc.want {
					t.Errorf("POST %s = %d %s, want %d", rt.target, rec.Code, rec.Body, tc.want)
				}
				if got := strings.Contains(rec.Body.String(), "restart the agent engine"); got != tc.wantRestart {
					t.Errorf("the body %s names the agent restart = %v, want %v", rec.Body, got, tc.wantRestart)
				}
			})
		}
	}
}

func TestRetry_ASlowLoadAnswersRunHostSlow(t *testing.T) {
	t.Parallel()
	h, host, _ := gatedHostRun(t, nil)
	ctx, expire := expiringContext(t, t.Context())
	// The retry's deadline passes once its load has begun and is held.
	host.onStart = expire

	err := answersWithin(t, func() error {
		_, err := h.runs.retry(ctx, "wf_1", h.runs.affordance("wf_1", &runHead{Status: "aborted"}), h.runs.retrySends.at("wf_1"))
		return err
	})

	if !errors.Is(err, errRunHostSlow) {
		t.Fatalf("Retry under an unanswered load = %v, want errRunHostSlow", err)
	}
	if slices.Contains(host.callLog(), methodKiroWorkflowRetry) {
		t.Error("the retry was sent although the launching session never loaded")
	}
}
