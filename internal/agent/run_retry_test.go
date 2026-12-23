package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/launchrule"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/testsupport"
)

// retryReply builds `_kiro/workflow/retry`'s own reply shape:
// `{workflowId, status, retriedNodeIds[]}`.
func retryReply(t *testing.T, workflowID, status string, nodes ...string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"workflowId": workflowID, "status": status, "retriedNodeIds": nodes,
	})
	if err != nil {
		t.Fatalf("Setup: marshalling the retry reply: %s", err)
	}
	return raw
}

func retryReq(id string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/runs/"+id+"/retry", bytes.NewReader(nil))
	req.SetPathValue("id", id)
	return req
}

func seedChatParentedRun(t *testing.T, openChat bool, nodes ...string) (*Runtime, *fakeBridge) {
	t.Helper()
	h, cs, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowInspect: inspectLaunched(t, "wf_1", "aborted", "sess_owned", "publish"),
		methodKiroWorkflowRetry:   retryReply(t, "wf_1", "running", nodes...),
	}
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "Findings cleanup"
		c.RecordSession("sess_owned")
		return true
	}); err != nil {
		t.Fatalf("Setup: seeding the chat: %s", err)
	}
	if openChat {
		if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
			t.Fatalf("Setup: opening the chat's bridge: %s", err)
		}
	}
	return h, br
}

// gateAnswer is the retry gate's read of workflowID, as handleRetry takes it.
func gateAnswer(t *testing.T, h *Runtime, workflowID string) *runAffordance {
	t.Helper()
	head, err := h.runRoutes.head(t.Context(), workflowID)
	if err != nil {
		t.Fatalf("Setup: the gate's read = %v", err)
	}
	if head.ParentSessionID != "sess_owned" || head.WorkflowName != "publish" {
		t.Fatalf("Setup: the gate read parent %q, recipe %q, want sess_owned and publish",
			head.ParentSessionID, head.WorkflowName)
	}
	return h.runs.affordance(workflowID, &head)
}

// TestHandleRetry_AnswersTheOutcomeRatherThanOk pins that the reply carries KAS's status and reset node ids.
func TestHandleRetry_AnswersTheOutcomeRatherThanOk(t *testing.T) {
	t.Parallel()
	for name, nodes := range map[string][]string{
		"five nodes reset": {"phase-c-loop", "phase-d-loop", "final-verify", "plan", "setup"},
		"one node reset":   {"final-verify"},
		"NOTHING reset":    {},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := seedChatParentedRun(t, true, nodes...)
			rec := httptest.NewRecorder()
			h.runRoutes.handleRetry(rec, retryReq("wf_1"))
			if rec.Code != http.StatusOK {
				t.Fatalf("POST retry = %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
			}
			var got marotte.RunRetriedResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decoding the retry reply: %s", err)
			}
			if got.Status != "running" {
				t.Errorf("status = %q, want %q", got.Status, "running")
			}
			if !slices.Equal(got.RetriedNodeIDs, nodes) {
				t.Errorf("retried_node_ids = %v, want %v; the reply IS the outcome report, and "+
					"a caller that cannot count the reset nodes cannot tell a retry from a no-op",
					got.RetriedNodeIDs, nodes)
			}
			// An `ok` alongside would leave the ambiguity for old readers.
			if strings.Contains(rec.Body.String(), `"ok"`) {
				t.Errorf("the reply still carries `ok`: %s", rec.Body.String())
			}
		})
	}
}

// A retry of a chat-parented run goes out on the chat's resident session: keying on marotte.RunHostChatID alone would load a
// second host session.
func TestRetry_AChatParentedRunWhoseChatIsResidentOpensNoSession(t *testing.T) {
	t.Parallel()
	h, br := seedChatParentedRun(t, true, "final-verify")
	aff := gateAnswer(t, h, "wf_1")
	starts := br.startCount()

	out, err := h.runs.retry(t.Context(), "wf_1", aff, h.runs.retrySends.at("wf_1"))
	if err != nil {
		t.Fatalf("Retry on a chat-parented run = %v, want nil", err)
	}
	if len(out.RetriedNodeIDs) != 1 {
		t.Errorf("outcome = %+v, want the one node KAS reported", out)
	}
	calls := br.callLog()
	if !slices.Contains(calls, methodKiroWorkflowRetry) {
		t.Fatalf("the verb never reached KAS; calls were %v", calls)
	}
	if got := br.startCount() - starts; got != 0 {
		t.Errorf("%d session doors opened for a run whose launching chat's session is resident", got)
	}
	if sb := h.bridge.mgr.get(marotte.RunHostChatID("wf_1")); sb != nil {
		t.Error("a host session was registered under the run's synthetic id for a run its launching " +
			"chat already hosts")
	}
}

// A retried agent-launched run stays its chat's: the lease the retry mints names the chat and its
// session, so the run's park is read through the chat's bridge and opening it opens no run host.
func TestRetry_AChatParentedRunKeepsItsChatOnTheLease(t *testing.T) {
	t.Parallel()
	h, br := seedChatParentedRun(t, true, "final-verify")

	if _, err := h.runs.retry(t.Context(), "wf_1", gateAnswer(t, h, "wf_1"), h.runs.retrySends.at("wf_1")); err != nil {
		t.Fatalf("Retry on a chat-parented run = %v, want nil", err)
	}

	l, held := h.runs.lease("wf_1")
	if !held || l.ChatID != "c1" || l.ParentSessionID != "sess_owned" || l.Origin != runlease.OriginAgent {
		t.Errorf("lease = %+v held %v, want the launching chat c1 on sess_owned, agent-launched", l, held)
	}
	br.setCallResult(methodKiroWorkflowInspect, inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step")))
	h.chatHandlers[methodWFNodePaused](t.Context(), "c1", runNotif(methodWFNodePaused, map[string]any{
		"workflowId": "wf_1", "nodeId": "review", "reason": "waiting",
	}))
	waitFor(t, func() bool { p := lastAsksOf(t, h, "wf_1"); return p.Reachable && len(p.Asks) == 1 })
	starts := br.startCount()
	got, body := getRun(t, h, "wf_1")
	if len(got.OpenAsks) != 1 || !got.AsksReachable {
		t.Errorf("open_asks = %+v reachable %v, want the parked step: %s", got.OpenAsks, got.AsksReachable, body)
	}
	if h.bridge.mgr.get(marotte.RunHostChatID("wf_1")) != nil || br.startCount() != starts {
		t.Error("opening the retried run opened a run host, loading its chat's live session a second time")
	}
}

// TestRetry_ReachesANonResidentChatRunThroughItsChat pins that the retry goes out on the launching chat's session.
func TestRetry_ReachesANonResidentChatRunThroughItsChat(t *testing.T) {
	t.Parallel()
	// Nothing here holds the run.
	h, br := seedChatParentedRun(t, false, "phase-c-loop")

	if _, err := h.runs.retry(t.Context(), "wf_1", gateAnswer(t, h, "wf_1"), h.runs.retrySends.at("wf_1")); err != nil {
		t.Fatalf("Retry on a run nothing hosts = %v, want nil", err)
	}
	calls := br.callLog()
	if !slices.Contains(calls, methodKiroWorkflowRetry) {
		t.Fatalf("the retry never reached KAS; calls were %v", calls)
	}
	// Through the chat, whose session load carries the presets.
	if h.bridge.mgr.get("c1") == nil {
		t.Error("the launching chat's bridge was not opened, so its session is not live")
	}
	if h.bridge.mgr.get(marotte.RunHostChatID("wf_1")) != nil {
		t.Error("a run host session was registered for a chat-parented run")
	}
}

// TestRetry_ARefusedRetryThroughTheLaunchingChatLeavesNothingBehind pins that no stray host session or lease is left; the chat's session stays.
func TestRetry_ARefusedRetryThroughTheLaunchingChatLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	h, br := seedChatParentedRun(t, false)
	br.setCallRPCErr(methodKiroWorkflowRetry,
		&marotte.RPCError{Code: -32603, Message: "Workflow wf_1 not found on disk"})

	if _, err := h.runs.retry(t.Context(), "wf_1", gateAnswer(t, h, "wf_1"), h.runs.retrySends.at("wf_1")); err == nil {
		t.Fatal("Retry = nil for a retry KAS refused")
	}
	if sb := h.bridge.mgr.get(marotte.RunHostChatID("wf_1")); sb != nil {
		t.Error("a run host session was left registered for a run that never re-drove")
	}
	if h.bridge.mgr.get("c1") == nil {
		t.Error("a failed retry closed the chat's bridge, which belongs to the conversation")
	}
	if _, held := h.runs.lease("wf_1"); held {
		t.Error("the lease minted for the attempt was not given back")
	}
}

// TestRetry_AnInBandRefusalIsAFailure pins that KAS refuses in band, so the reply's `error` must fail the verb.
func TestRetry_AnInBandRefusalIsAFailure(t *testing.T) {
	t.Parallel()
	h, br := seedChatParentedRun(t, true)
	br.setCallRPCErr(methodKiroWorkflowRetry,
		&marotte.RPCError{Code: -32603, Message: "Cannot retry a completed workflow"})

	out, err := h.runs.retry(t.Context(), "wf_1", gateAnswer(t, h, "wf_1"), h.runs.retrySends.at("wf_1"))
	if err == nil {
		t.Fatalf("Retry = (%+v, nil) for a refusal KAS answered in band; the run was not "+
			"re-driven and its previous terminal reason is still the truth about it", out)
	}
	if !isRPCRefusal(err) {
		t.Errorf("Retry error = %v, want a JSON-RPC refusal the route can classify as a 409", err)
	}
}

// TestHandleRetry_ForwardsKASsOwnSentence pins that a constant "internal error" hides the reason.
func TestHandleRetry_ForwardsKASsOwnSentence(t *testing.T) {
	t.Parallel()
	h, br := seedChatParentedRun(t, true)
	br.setCallRPCErr(methodKiroWorkflowRetry, &marotte.RPCError{
		Code:    -32603,
		Message: "Internal error",
		Data:    json.RawMessage(`{"details":"Workflow wf_1 is not registered. Load or create it first."}`),
	})

	rec := httptest.NewRecorder()
	h.runRoutes.handleRetry(rec, retryReq("wf_1"))

	if rec.Code != http.StatusConflict {
		t.Fatalf("a KAS refusal = %d, want %d: %s", rec.Code, http.StatusConflict, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "not registered") {
		t.Errorf("the refusal body = %s, want KAS's own sentence", body)
	}
	if strings.Contains(body, "internal error") {
		t.Errorf("the refusal body = %s, want the diagnostic rather than the constant", body)
	}
}

// TestHandleRetry_AnEngineThatWillNotStartAnswersInsideTheClientsWindow pins that the browser aborts at 30s, so the
// verb answers 503 first rather than letting the client abort the request first.
func TestHandleRetry_AnEngineThatWillNotStartAnswersInsideTheClientsWindow(t *testing.T) {
	if retryTimeout >= clientRequestBudget {
		t.Errorf("retryTimeout = %v, want it below the client's %v request budget, or the "+
			"browser aborts the handoff mid-flight", retryTimeout, clientRequestBudget)
	}

	h, br := seedChatParentedRun(t, false)
	// Start the engine first, or the gate parks the status read and the test hangs.
	if _, err := h.runs.rawInspect(t.Context(), "wf_1"); err != nil {
		t.Fatalf("Setup: warming the engine: %s", err)
	}
	// A never-returning Start stands in for a cold runtime unpack.
	br.setStartGate(make(chan struct{}))
	prev := retryTimeout
	retryTimeout = time.Millisecond
	t.Cleanup(func() { retryTimeout = prev })
	before := len(br.callLog())

	rec := httptest.NewRecorder()
	h.runRoutes.handleRetry(rec, retryReq("wf_1"))

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("a retry whose engine never started = %d, want %d: %s",
			rec.Code, http.StatusServiceUnavailable, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Try again") {
		t.Errorf("the 503 body = %s, want it to name the remedy", rec.Body.String())
	}
	if slices.Contains(br.callLog()[before:], methodKiroWorkflowRetry) {
		t.Error("the verb was issued on a bridge that never started")
	}
	if _, held := h.runs.lease("wf_1"); held {
		t.Error("the abandoned attempt kept the lease it minted")
	}
}

// A retry verb KAS read but did not answer within retryTimeout may still run, so the reply says it is still applying
// rather than that nothing was retried, and the run keeps the lease the retry minted for its deadline.
func TestHandleRetry_AVerbLeftUnansweredKeepsItsLeaseAndIsStillApplying(t *testing.T) {
	t.Parallel()
	h, br := seedChatParentedRun(t, true, "final-verify")
	br.setBlockOn(methodKiroWorkflowRetry, make(chan struct{}))
	// KAS taking the verb ends the caller's context, which carries no deadline of its own, so the deadline the verb
	// carried can only be retryTimeout's.
	ctx, expire := expiringContext(t, t.Context())
	br.setOnCall(func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		if method == methodKiroWorkflowRetry {
			expire()
		}
		return nil, nil, false
	})

	asked := time.Now()
	rec := httptest.NewRecorder()
	h.runRoutes.handleRetry(rec, retryReq("wf_1").WithContext(ctx))
	answered := time.Now()

	if !slices.Contains(br.callLog(), methodKiroWorkflowRetry) {
		t.Fatalf("Setup: the verb never reached KAS; calls were %v", br.callLog())
	}
	if dl := br.deadlineOf(methodKiroWorkflowRetry); dl.IsZero() {
		t.Errorf("the verb carried no deadline, want one retryTimeout (%s) after the retry began", retryTimeout)
	} else if dl.Before(asked.Add(retryTimeout)) || dl.After(answered.Add(retryTimeout)) {
		t.Errorf("the verb's deadline was %s after the retry was asked, want retryTimeout (%s) from within the retry's %s",
			dl.Sub(asked), retryTimeout, answered.Sub(asked))
	}
	assertStillApplying(t, rec)
	if body := rec.Body.String(); strings.Contains(body, "nothing was retried") {
		t.Errorf("the reply = %s, want no claim that nothing was retried: the verb reached KAS", body)
	}
	if _, held := h.runs.lease("wf_1"); !held {
		t.Error("the unanswered retry released the lease it minted, so a retry KAS applies runs with no deadline")
	}
	if !h.runs.bounded("wf_1") {
		t.Error("the run was not re-armed, so nothing bounds a retry KAS may be running")
	}
}

// A retry verb the engine refused before writing it, its deadline spent, never reached KAS: the reply says nothing was
// sent, never that it is still applying, and the lease the retry minted is given back.
func TestHandleRetry_AVerbNeverWrittenGivesItsLeaseBack(t *testing.T) {
	t.Parallel()
	h, br := seedChatParentedRun(t, true, "final-verify")
	// A context package parent, so its cancel reaches the retry's own deadline before the hook returns.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	br.mu.Lock()
	br.onCallFails = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
		if method == methodKiroWorkflowRetry {
			cancel()
			return nil, nil, false, fmt.Errorf("%w: %w", marotte.ErrNotWritten, context.DeadlineExceeded)
		}
		return nil, nil, false, nil
	}
	br.mu.Unlock()

	rec := httptest.NewRecorder()
	h.runRoutes.handleRetry(rec, retryReq("wf_1").WithContext(ctx))

	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "nothing was sent") {
		t.Errorf("the retry = %d %s, want %d saying nothing was sent", rec.Code, rec.Body.String(),
			http.StatusServiceUnavailable)
	}
	if _, held := h.runs.lease("wf_1"); held {
		t.Error("the lease minted for a retry never written was kept")
	}
}

// An answer to the retry verb that arrived but could not be read may hide a retry KAS took, so the run keeps the
// lease the retry minted and is re-armed; a -32700 KAS itself sends is a refusal and gives the lease back.
func TestHandleRetry_AnAnswerThatCouldNotBeReadKeepsItsLease(t *testing.T) {
	t.Parallel()
	unreadable := map[string]error{
		"an undecoded answer": fmt.Errorf("%w: %w", marotte.ErrReplyUndecoded,
			&marotte.RPCError{Code: marotte.RPCCodeParseError, Message: "marotte could not decode kiro-cli's answer"}),
		"an oversize answer": &marotte.TransportError{Err: marotte.ErrFrameTooLarge},
	}
	for name, callErr := range unreadable {
		t.Run(name, func(t *testing.T) {
			h, br := seedChatParentedRun(t, true, "final-verify")
			br.setCallErr(methodKiroWorkflowRetry, callErr)

			rec := httptest.NewRecorder()
			h.runRoutes.handleRetry(rec, retryReq("wf_1"))

			if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "Refresh") {
				t.Errorf("the retry = %d %s, want %d sending the reader to a refresh",
					rec.Code, rec.Body.String(), http.StatusBadGateway)
			}
			if _, held := h.runs.lease("wf_1"); !held {
				t.Error("the lease the retry minted was released, so a retry KAS took runs with no deadline")
			}
			if !h.runs.bounded("wf_1") {
				t.Error("the run was not re-armed, so nothing bounds a retry KAS may be running")
			}
			if !retryMarked(h, "wf_1") {
				t.Error("the run's retry mark was dropped, so the purge may delete a run KAS just retried")
			}
		})
	}

	t.Run("a parse error KAS itself sends", func(t *testing.T) {
		h, br := seedChatParentedRun(t, true, "final-verify")
		br.setCallRPCErr(methodKiroWorkflowRetry, &marotte.RPCError{Code: marotte.RPCCodeParseError, Message: "Parse error"})

		rec := httptest.NewRecorder()
		h.runRoutes.handleRetry(rec, retryReq("wf_1"))

		if rec.Code != http.StatusConflict {
			t.Errorf("KAS's parse-error refusal = %d, want %d: %s", rec.Code, http.StatusConflict, rec.Body.String())
		}
		if _, held := h.runs.lease("wf_1"); held {
			t.Error("the lease minted for a retry KAS refused was not given back")
		}
	})
}

// TestHandleRetry_RefusesWhatTheAffordanceRefuses pins that the gate is server-side.
func TestHandleRetry_RefusesWhatTheAffordanceRefuses(t *testing.T) {
	t.Parallel()
	t.Run("a completed run is refused, naming its status", func(t *testing.T) {
		h, br := seedChatParentedRun(t, true)
		br.setCallResult(methodKiroWorkflowInspect, inspectReply(t, "wf_1", "completed", ""))
		rec := httptest.NewRecorder()
		h.runRoutes.handleRetry(rec, retryReq("wf_1"))
		if rec.Code != http.StatusConflict {
			t.Fatalf("retry on a completed run = %d, want %d", rec.Code, http.StatusConflict)
		}
		if !strings.Contains(rec.Body.String(), "completed") {
			t.Errorf("the refusal = %s, want it to name the status", rec.Body.String())
		}
		if slices.Contains(br.callLog(), methodKiroWorkflowRetry) {
			t.Error("the verb reached KAS for a status it refuses")
		}
	})

	// An aborted chat-parented run must stay retryable.
	t.Run("an aborted CHAT-PARENTED run is accepted", func(t *testing.T) {
		h, _ := seedChatParentedRun(t, true, "phase-c-loop")
		rec := httptest.NewRecorder()
		h.runRoutes.handleRetry(rec, retryReq("wf_1"))
		if rec.Code != http.StatusOK {
			t.Fatalf("retry on an aborted chat-parented run = %d, want %d: %s",
				rec.Code, http.StatusOK, rec.Body.String())
		}
	})

	// The two unusable-status arms answer differently.
	t.Run("a status read that FAILS is a 500", func(t *testing.T) {
		h, br := seedChatParentedRun(t, true)
		br.setCallErr(methodKiroWorkflowInspect, errors.New("no such workflow"))
		rec := httptest.NewRecorder()
		h.runRoutes.handleRetry(rec, retryReq("wf_1"))
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("an unreadable status = %d, want %d", rec.Code, http.StatusInternalServerError)
		}
	})

	t.Run("a run KAS does not know is a 404", func(t *testing.T) {
		h, br := seedChatParentedRun(t, true)
		br.setCallRPCErr(methodKiroWorkflowInspect, workflowNotFoundErr())
		rec := httptest.NewRecorder()
		h.runRoutes.handleRetry(rec, retryReq("wf_1"))
		if rec.Code != http.StatusNotFound {
			t.Errorf("retry on an unknown run = %d, want %d: %s",
				rec.Code, http.StatusNotFound, rec.Body.String())
		}
		if slices.Contains(br.callLog(), methodKiroWorkflowRetry) {
			t.Error("the verb was issued for a run that has no status")
		}
	})
}

// TestRetry_AnUnreadableOutcomeIsNotReportedAsAFailedRetry pins that KAS accepted the verb, so keep the lease and
// bridge and re-arm.
func TestRetry_AnUnreadableOutcomeIsNotReportedAsAFailedRetry(t *testing.T) {
	t.Parallel()
	// One reply per usable-outcome-free shape.
	unreadable := map[string]json.RawMessage{
		"a reply that is not an object": json.RawMessage(`"retried"`),
		"a reply with no outcome":       json.RawMessage(``),
		"a reply about another run":     retryReply(t, "wf_other", "running", "plan"),
	}

	for name, reply := range unreadable {
		t.Run(name+", on the run's own host", func(t *testing.T) {
			// One fake serves the runtime, so this is the chat's own.
			h, br := seedChatParentedRun(t, true)
			h.runs.claimTermination("wf_1")
			h.runs.recordEnd("wf_1", runEndOverran)
			br.setCallResult(methodKiroWorkflowRetry, reply)

			_, err := h.runs.retry(t.Context(), "wf_1", gateAnswer(t, h, "wf_1"), h.runs.retrySends.at("wf_1"))
			if !errors.Is(err, errRetryOutcomeUnreadable) {
				t.Fatalf("Retry = %v, want errRetryOutcomeUnreadable: the verb LANDED, so "+
					"telling the reader to retry would ask for the work twice", err)
			}
			// The run may be executing, so the old termination must go.
			if got := h.runs.endReason("wf_1"); got != "" {
				t.Errorf("the run still reads %q, so its row renders as aborted while it may "+
					"be running", got)
			}
			if !h.runs.bounded("wf_1") {
				t.Error("the run carries no deadline, so nothing bounds work that may be running")
			}
		})

		t.Run(name+", on a reloaded host session", func(t *testing.T) {
			h, br := seedChatParentedRun(t, false)
			br.setCallResult(methodKiroWorkflowRetry, reply)

			_, err := h.runs.retry(t.Context(), "wf_1", gateAnswer(t, h, "wf_1"), h.runs.retrySends.at("wf_1"))
			if !errors.Is(err, errRetryOutcomeUnreadable) {
				t.Fatalf("Retry = %v, want errRetryOutcomeUnreadable", err)
			}
			if h.bridge.mgr.get("c1") == nil {
				t.Error("the chat session that just started re-driving the run was closed because " +
					"its reply could not be parsed")
			}
			if _, held := h.runs.lease("wf_1"); !held {
				t.Error("the lease was released for a run that may be executing, so the wall " +
					"clock no longer bounds it and its recipe reads as free")
			}
		})
	}
}

// The answer must not be a "try again" 500.
func TestHandleRetry_AnUnreadableOutcomeTellsTheReaderToRefresh(t *testing.T) {
	t.Parallel()
	h, br := seedChatParentedRun(t, true)
	br.setCallResult(methodKiroWorkflowRetry, json.RawMessage(`"retried"`))

	rec := httptest.NewRecorder()
	h.runRoutes.handleRetry(rec, retryReq("wf_1"))

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("an unreadable outcome = %d, want %d: %s",
			rec.Code, http.StatusBadGateway, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Refresh") {
		t.Errorf("the body = %s, want the remedy that is actually the reader's; a retry that "+
			"landed must not be reported as one to repeat", body)
	}
	if strings.Contains(body, "internal error") {
		t.Errorf("the body = %s, want the diagnostic rather than the constant", body)
	}
}

// TestRetry_KeepsTheParentItReadBeforeTheVerb pins that Retry hosts the run from its one read of the run's origin,
// since a second read can lose the parent and load a second host for a live run. Asserted as a mechanism: background
// listing makes counts unstable.
func TestRetry_KeepsTheParentItReadBeforeTheVerb(t *testing.T) {
	t.Parallel()
	h, br := seedChatParentedRun(t, true, "final-verify")
	aff := gateAnswer(t, h, "wf_1")
	// Once the verb is sent, the run's state forgets its parent session.
	br.mu.Lock()
	br.onCall = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		if method == methodKiroWorkflowRetry {
			br.setCallResult(methodKiroWorkflowInspect, inspectReply(t, "wf_1", "aborted", ""))
		}
		return nil, nil, false
	}
	br.mu.Unlock()

	starts := br.startCount()
	if _, err := h.runs.retry(t.Context(), "wf_1", aff, h.runs.retrySends.at("wf_1")); err != nil {
		t.Fatalf("Retry = %v, want nil: the verb re-asked and got a different answer", err)
	}
	if got := br.startCount() - starts; got != 0 {
		t.Errorf("%d session doors opened although Retry had already resolved the run's launching session", got)
	}
	if sb := h.bridge.mgr.get(marotte.RunHostChatID("wf_1")); sb != nil {
		t.Error("a host session was registered under the run's synthetic id for a run its " +
			"launching chat already hosts")
	}
	l, held := h.runs.lease("wf_1")
	if !held || l.ParentSessionID != "sess_owned" {
		t.Errorf("lease = %+v (held %v), want the parent session read before the verb", l, held)
	}
}

func TestHandleRetry_RejectsNonPOSTAndAMissingID(t *testing.T) {
	t.Parallel()
	h, _ := seedChatParentedRun(t, true)
	rec := httptest.NewRecorder()
	h.runRoutes.handleRetry(rec, httptest.NewRequest(http.MethodGet, "/api/runs/wf_1/retry", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET = %d, want %d", rec.Code, http.StatusMethodNotAllowed)
	}
	rec = httptest.NewRecorder()
	h.runRoutes.handleRetry(rec, httptest.NewRequest(http.MethodPost, "/api/runs//retry", nil))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("no id = %d, want %d", rec.Code, http.StatusBadRequest)
	}
}

// A retried run starts with its own heal budget even when marotte missed its last run's terminal frame and kept that
// run's lease: the retry is a new run, and the budget is a run's.
func TestRetry_ARunWhoseEndWasMissedStartsWithItsOwnBudgets(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowRetry: json.RawMessage(`{}`),
		methodKiroWorkflowList: json.RawMessage(`{"runs":[{"workflowId":"wf_1","name":"publish",` +
			`"status":"failed","parentSessionId":"` + testLaunchSession + `"}]}`),
	}
	leased(t, h.runs, "wf_1")
	h.runs.armDeadline(t.Context(), "wf_1")
	for range maxAutoHeals {
		h.runs.claimHeal("wf_1")
	}
	if err := h.runs.stopAutoResume(t.Context(), "wf_1", true); err != nil {
		t.Fatalf("stopAutoResume: %v", err)
	}

	if _, err := h.runs.retry(t.Context(), "wf_1", h.runs.affordance("wf_1", launchedHead("failed", testLaunchSession, "publish")), h.runs.retrySends.at("wf_1")); err != nil {
		t.Fatalf("Retry: %v", err)
	}

	if attempt, ok := h.runs.claimHeal("wf_1"); !ok || attempt != 1 {
		t.Errorf("the retried run's first heal = (%d, %v), want (1, true): it inherited its last run's spent heals", attempt, ok)
	}
	if h.runs.autoResumeStopped("wf_1") {
		t.Error("the retried run reads stopped before any run_start: it inherited its last run's auto-resume stop")
	}
}

// A person's retry of a triggered run whose end marotte missed records that ending on the rule's row through the
// confirmer and keeps the triggered lease; a run the rule abandoned records nothing.
func TestRetrySettlesTriggeredMissedEnd(t *testing.T) {
	t.Parallel()
	t.Run("live", func(t *testing.T) {
		fc := &fakeConfirmer{}
		h, _ := triggeredRetryHub(t, fc, t.TempDir())

		if err := retryFailed(t, h); err != nil {
			t.Fatalf("retry: %v", err)
		}

		want := "RecordEnding rule-1 wf_1 " + string(launchrule.StatusFailed)
		if n := fc.count(want); n != 1 {
			t.Errorf("calls = %q, want one %q", fc.recorded(), want)
		}
		if l, held := h.runs.lease("wf_1"); !held || l.Origin != runlease.OriginTriggered {
			t.Errorf("lease = %+v held %v, want the triggered lease kept", l, held)
		}
	})
	t.Run("abandoned", func(t *testing.T) {
		fc := &fakeConfirmer{retried: true}
		h, _ := triggeredRetryHub(t, fc, t.TempDir())

		if err := retryFailed(t, h); err != nil {
			t.Fatalf("retry: %v", err)
		}

		if n := fc.count("RecordOutcome") + fc.count("RecordEnding"); n != 0 {
			t.Errorf("calls = %q, want no outcome for a run its rule abandoned", fc.recorded())
		}
	})
}

// A gate read kiro-cli does not answer (its deadline passes or the engine ends) is a 503 naming the cause, never 409
// "cannot be opened on this server" or 500: a later try usually reads the run. Nothing is sent and no lease minted.
func TestHandleRetry_AnUnansweredReadOfTheRunIsTryAgain(t *testing.T) {
	t.Parallel()
	for name, cause := range map[string]error{
		"a deadline":    fmt.Errorf("workflow inspect call: %w", context.DeadlineExceeded),
		"an engine end": fmt.Errorf("workflow inspect call: %w", marotte.ErrBridgeExited),
	} {
		t.Run(name, func(t *testing.T) {
			h, _, br := newTestHub()
			t.Cleanup(func() { shutdownHub(t, h) })
			br.callResults = map[string]json.RawMessage{methodKiroWorkflowRetry: retryReply(t, "wf_1", "running", "n1")}
			br.callErrs = map[string]error{methodKiroWorkflowInspect: cause}

			rec := httptest.NewRecorder()
			h.runRoutes.handleRetry(rec, retryReq("wf_1"))

			if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), errRunUnread.Error()) {
				t.Errorf("the retry = %d %s, want 503 %q", rec.Code, rec.Body.String(), errRunUnread)
			}
			if br.called(methodKiroWorkflowRetry) {
				t.Error("the retry verb was sent on an unread run")
			}
			if _, held := h.runs.lease("wf_1"); held {
				t.Error("the unanswered read left a lease")
			}
		})
	}
}

// A retry of a run kiro-cli names no launching session for is refused 409 for that cause, naming delete as what still
// works: a failed or aborted run offers no cancel.
func TestHandleRetry_ARunWithNoLaunchingSessionNamesDeleteAsWhatStillWorks(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	br.setCallResult(methodKiroWorkflowInspect, inspectReply(t, "wf_1", marotte.RunStatusFailed, ""))
	br.setCallResult(methodKiroWorkflowRetry, retryReply(t, "wf_1", "running", "n1"))

	rec := httptest.NewRecorder()
	h.runRoutes.handleRetry(rec, retryReq("wf_1"))

	body := rec.Body.String()
	if rec.Code != http.StatusConflict || !strings.Contains(body, launchSessionUnavailableText) {
		t.Fatalf("the retry = %d %s, want 409 %q", rec.Code, body, launchSessionUnavailableText)
	}
	if !strings.Contains(body, "Delete still works.") || strings.Contains(strings.ToLower(body), "cancel") {
		t.Errorf("the body = %s, want it to name delete and not cancel, which a failed run does not offer", body)
	}
	if br.called(methodKiroWorkflowRetry) {
		t.Error("the retry verb was sent for a run with no launching session")
	}
}

// The retry reads the one run it retries: KAS's whole run inventory, which can take longer than the client waits,
// is not on its path.
func TestRetry_ReadsNoRunInventory(t *testing.T) {
	t.Parallel()
	h, br := seedChatParentedRun(t, true, "final-verify")
	holdCall(t, br, methodKiroWorkflowList)

	rec := answeredWithin(t, func(w http.ResponseWriter) { h.runRoutes.handleRetry(w, retryReq("wf_1")) })

	if rec.Code != http.StatusOK {
		t.Errorf("the retry with the run inventory unanswered = %d %s, want 200", rec.Code, rec.Body.String())
	}
}

// A chat-parented run's retry scans the chat store once: the gate's origin and the retry's holders share one scan.
func TestHandleRetry_AChatParentedRunsRetryScansTheChatsOnce(t *testing.T) {
	t.Parallel()
	h, _ := seedChatParentedRun(t, true, "final-verify")
	cs, ok := h.chatStore.(*testChatStore)
	if !ok {
		t.Fatalf("Setup: the hub's chat store is %T, want *testChatStore", h.chatStore)
	}
	before := cs.OwnerScans.Load()

	rec := httptest.NewRecorder()
	h.runRoutes.handleRetry(rec, retryReq("wf_1"))

	if rec.Code != http.StatusOK {
		t.Fatalf("POST retry = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if got := cs.OwnerScans.Load() - before; got != 1 {
		t.Errorf("the retry scanned the chat store %d times, want 1", got)
	}
}

// Every read before the verb sits inside retryTimeout, so the retry answers before the client's request budget.
func TestHandleRetry_TheRunReadIsBoundedByRetryTimeout(t *testing.T) {
	prev := retryTimeout
	retryTimeout = 50 * time.Millisecond
	t.Cleanup(func() { retryTimeout = prev })
	h, br := seedChatParentedRun(t, true, "final-verify")
	holdCall(t, br, methodKiroWorkflowInspect)

	rec := answeredWithin(t, func(w http.ResponseWriter) { h.runRoutes.handleRetry(w, retryReq("wf_1")) })

	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("the retry whose read outlasted retryTimeout = %d %s, want 503", rec.Code, rec.Body.String())
	}
	if br.called(methodKiroWorkflowRetry) {
		t.Error("the retry verb was sent on an unread run")
	}
}

// A person's verb whose status read kiro-cli did not answer is a 503 naming the cause, on every gated route.
func TestRunControls_AnUnansweredStatusReadIsTryAgain(t *testing.T) {
	t.Parallel()
	routes := map[string]func(rr *runRoutes, w http.ResponseWriter, r *http.Request){
		"resume": (*runRoutes).handleResume,
		"pause":  (*runRoutes).handlePause,
	}
	for name, serve := range routes {
		t.Run(name, func(t *testing.T) {
			h, _, br := newTestHub()
			t.Cleanup(func() { shutdownHub(t, h) })
			br.callErrs = map[string]error{
				methodKiroWorkflowInspect: fmt.Errorf("workflow inspect call: %w", context.DeadlineExceeded),
			}
			req := httptest.NewRequest(http.MethodPost, "/api/runs/wf_1/"+name, nil)
			req.SetPathValue("id", "wf_1")

			rec := httptest.NewRecorder()
			serve(h.runRoutes, rec, req)

			if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), errRunUnread.Error()) {
				t.Errorf("%s = %d %s, want 503 %q", name, rec.Code, rec.Body.String(), errRunUnread)
			}
		})
	}
}

// withLiveSibling is seedChatParentedRun with wf_2, another run of publish, leased and answering inspect as status.
func withLiveSibling(t *testing.T, status marotte.RunStatus) (*Runtime, *fakeBridge) {
	t.Helper()
	h, br := seedChatParentedRun(t, true, "final-verify")
	h.runs.grantLease(t.Context(), "wf_2", "publish", manualLaunch(), hostSec())
	sibling := inspectLaunched(t, "wf_2", status, testLaunchSession, "publish")
	br.setOnCall(func(method string, p map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		if method == methodKiroWorkflowInspect && p[keyWorkflowID] == "wf_2" {
			return sibling, nil, true
		}
		return nil, nil, false
	})
	return h, br
}

// One live run per recipe holds on a retry as on a launch: a retry while another run of the recipe is live is
// refused with launch's overlap refusal, sending nothing, read off the leases with the run inventory unanswered.
func TestRetry_RefusesWhileAnotherRunOfTheRecipeIsLive(t *testing.T) {
	t.Parallel()
	h, br := withLiveSibling(t, marotte.RunStatusRunning)
	holdCall(t, br, methodKiroWorkflowList)

	rec := answeredWithin(t, func(w http.ResponseWriter) { h.runRoutes.handleRetry(w, retryReq("wf_1")) })

	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "this recipe already has a live run") {
		t.Errorf("the retry = %d %s, want 409 naming the recipe's live run", rec.Code, rec.Body.String())
	}
	if br.called(methodKiroWorkflowRetry) {
		t.Error("the retry verb was sent while another run of the recipe is live")
	}
	if _, held := h.runs.lease("wf_1"); held {
		t.Error("the refused retry left a lease on the run")
	}
}

// A lease whose run already finished is settled, not obeyed: the retry goes ahead and the stale lease is released.
func TestRetry_SettlesAFinishedRunsLeaseAndRetries(t *testing.T) {
	t.Parallel()
	h, br := withLiveSibling(t, marotte.RunStatusCompleted)

	rec := httptest.NewRecorder()
	h.runRoutes.handleRetry(rec, retryReq("wf_1"))

	if rec.Code != http.StatusOK {
		t.Errorf("the retry = %d %s, want 200: the recipe's other run is over", rec.Code, rec.Body.String())
	}
	if !br.called(methodKiroWorkflowRetry) {
		t.Error("the retry verb was not sent")
	}
	if _, held := h.runs.lease("wf_2"); held {
		t.Error("the finished run's lease was kept")
	}
}

// The run being retried never counts against its own recipe, even while it still holds a lease: its kept triggered
// lease stays the run's and the retry goes ahead.
func TestRetry_TheRetriedRunNeverBlocksItself(t *testing.T) {
	t.Parallel()
	h, br := triggeredRetryHub(t, &fakeConfirmer{}, t.TempDir())
	br.setCallResult(methodKiroWorkflowInspect, inspectLaunched(t, "wf_1", marotte.RunStatusFailed, testLaunchSession, "publish"))

	if err := retryFailed(t, h); err != nil {
		t.Fatalf("retry: %v, want nil: the only run of the recipe is the one retried", err)
	}
	if l, held := h.runs.lease("wf_1"); !held || l.Origin != runlease.OriginTriggered {
		t.Errorf("lease = %+v held %v, want the run's triggered lease kept", l, held)
	}
}

// A candidate blocker kiro-cli does not answer an inspect for refuses the retry 503, never lets it through blind.
func TestRetry_AnUnreadBlockerIsTryAgain(t *testing.T) {
	t.Parallel()
	h, br := seedChatParentedRun(t, true, "final-verify")
	h.runs.grantLease(t.Context(), "wf_2", "publish", manualLaunch(), hostSec())
	br.mu.Lock()
	br.onCallFails = func(method string, p map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
		if method == methodKiroWorkflowInspect && p[keyWorkflowID] == "wf_2" {
			return nil, nil, false, &marotte.TransportError{Err: errors.New("broken pipe")}
		}
		return nil, nil, false, nil
	}
	br.mu.Unlock()

	rec := httptest.NewRecorder()
	h.runRoutes.handleRetry(rec, retryReq("wf_1"))

	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), errRetryBlockerUnread.Error()) {
		t.Errorf("the retry = %d %s, want 503 %q", rec.Code, rec.Body.String(), errRetryBlockerUnread)
	}
	if br.called(methodKiroWorkflowRetry) {
		t.Error("the retry verb was sent with another run of the recipe unread")
	}
	if _, held := h.runs.lease("wf_2"); !held {
		t.Error("the unread run's lease was released")
	}
}

// The retried run reads failed in KAS's list until KAS answers the verb, so the recipe's launch lock is held until
// then: a launch admitted earlier would find no live row and release the retry's fresh lease.
func TestRetry_HoldsTheRecipeLockThroughTheVerb(t *testing.T) {
	t.Parallel()
	h, br := seedChatParentedRun(t, true, "final-verify")
	aff := gateAnswer(t, h, "wf_1")
	release := holdCall(t, br, methodKiroWorkflowRetry)
	done := make(chan error, 1)
	go func() {
		_, err := h.runs.retry(t.Context(), "wf_1", aff, h.runs.retrySends.at("wf_1"))
		done <- err
	}()
	waitForCall(t, br, methodKiroWorkflowRetry)

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	if unlock, err := h.runs.launchLocks.Lock(ctx, "publish"); err == nil {
		unlock()
		t.Error("the recipe's launch lock was free while the retry verb was in flight")
	}
	cancel()
	release()
	if err := <-done; err != nil {
		t.Fatalf("retry: %v", err)
	}
	unlock, err := h.runs.launchLocks.Lock(t.Context(), "publish")
	if err != nil {
		t.Fatalf("the recipe's launch lock after the retry returned: %v", err)
	}
	unlock()
}

// A retry another request's retry of the same run overtook during its gate read changes nothing and answers 409: the
// first retry's deadline, life, lease and hand-back stand, and only one verb is sent.
func TestRetry_ARetryOvertakenWhileItWaitedChangesNothing(t *testing.T) {
	t.Parallel()
	h, br := seedChatParentedRun(t, true, "final-verify")
	br.setCallResult(methodKiroWorkflowInspect, inspectLaunched(t, "wf_1", marotte.RunStatusFailed, "sess_owned", "publish"))
	fc := &fakeConfirmer{}
	h.runs.mu.Lock()
	h.runs.confirmer = fc
	h.runs.mu.Unlock()
	affA := gateAnswer(t, h, "wf_1")
	releaseA := holdCall(t, br, methodKiroWorkflowRetry)
	var retries atomic.Int32
	br.mu.Lock()
	br.onCallFails = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
		if method == methodKiroWorkflowRetry && retries.Add(1) > 1 {
			_, err := refusedCall(&marotte.RPCError{
				Code:    -32603,
				Message: "Workflow wf_1 is currently running. Cannot retry while running.",
			})
			return nil, nil, false, err
		}
		return nil, nil, false, nil
	}
	br.mu.Unlock()

	// B's gate read parks once it is in flight; A is sent and answered then, and B's read still answers failed.
	var armed atomic.Bool
	armed.Store(true)
	inRead := make(chan struct{})
	readB := make(chan struct{})
	releaseB := sync.OnceFunc(func() { close(readB) })
	t.Cleanup(releaseB)
	br.setOnCall(func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		if method != methodKiroWorkflowInspect || !armed.CompareAndSwap(true, false) {
			return nil, nil, false
		}
		close(inRead)
		<-readB
		return nil, nil, false
	})
	answerB := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		h.runRoutes.handleRetry(rec, retryReq("wf_1"))
		answerB <- rec
	}()
	select {
	case <-inRead:
	case rec := <-answerB:
		t.Fatalf("Setup: retry B answered %d %s before its gate read", rec.Code, rec.Body.String())
	case <-testsupport.WaitLimit():
		t.Fatal("Setup: retry B's gate read never began")
	}
	var errA error
	endedA := make(chan struct{})
	go func() {
		_, errA = h.runs.retry(t.Context(), "wf_1", affA, h.runs.retrySends.at("wf_1"))
		close(endedA)
	}()
	if _, sent := br.awaitRecordedOr(endedA, func(r callRecord) bool { return r.has(methodKiroWorkflowRetry) }); !sent {
		select {
		case <-endedA:
			t.Fatalf("Setup: retry A ended (%v) without sending its verb", errA)
		default:
			t.Fatal("Setup: retry A's verb never reached the bridge")
		}
	}
	releaseA()
	select {
	case <-endedA:
	case <-testsupport.WaitLimit():
		t.Fatal("Setup: retry A never answered")
	}
	if errA != nil {
		t.Fatalf("Setup: retry A = %v, want nil", errA)
	}
	lifeA := h.runs.lifeOf("wf_1")
	leaseA, _ := h.runs.lease("wf_1")
	releaseB()
	var recB *httptest.ResponseRecorder
	select {
	case recB = <-answerB:
	case <-testsupport.WaitLimit():
		t.Fatal("retry B never answered")
	}

	if recB.Code != http.StatusConflict || !strings.Contains(recB.Body.String(), errRetryOvertaken.Error()) {
		t.Errorf("retry B = %d %s, want 409 %q", recB.Code, recB.Body.String(), errRetryOvertaken)
	}
	if n := br.callCount(methodKiroWorkflowRetry); n != 1 {
		t.Errorf("workflow/retry sent %d times, want 1", n)
	}
	if !h.runs.bounded("wf_1") {
		t.Error("the run A re-drove carries no deadline")
	}
	if got := h.runs.lifeOf("wf_1"); got != lifeA {
		t.Errorf("the run's life = %d, want A's %d", got, lifeA)
	}
	if l, held := h.runs.lease("wf_1"); !held || l.Depth != leaseA.Depth || !slices.Equal(l.KeepChats, leaseA.KeepChats) {
		t.Errorf("lease = %+v held %v, want A's depth %d and keep chats %v", l, held, leaseA.Depth, leaseA.KeepChats)
	}
	if n := fc.count("Retried"); n != 1 {
		t.Errorf("the confirmer was told of %d retries, want A's one", n)
	}
}

// A triggered run's overtaken retry writes no ending onto the rule's row: its read of the run predates the retry that
// re-drove it.
func TestRetry_AnOvertakenRetryLeavesATriggeredRowAlone(t *testing.T) {
	t.Parallel()
	fc := &fakeConfirmer{}
	h, br := triggeredRetryHub(t, fc, t.TempDir())
	br.setCallResult(methodKiroWorkflowInspect, inspectLaunched(t, "wf_1", marotte.RunStatusFailed, testLaunchSession, "publish"))
	sentB := h.runs.retrySends.at("wf_1")
	affB := h.runs.affordance("wf_1", launchedHead("failed", testLaunchSession, "publish"))
	if err := retryFailed(t, h); err != nil {
		t.Fatalf("Setup: retry A = %v, want nil", err)
	}
	endings := fc.count("RecordEnding")

	_, err := h.runs.retry(t.Context(), "wf_1", affB, sentB)

	if !errors.Is(err, errRetryOvertaken) {
		t.Errorf("retry B = %v, want errRetryOvertaken", err)
	}
	if n := fc.count("RecordEnding") - endings; n != 0 {
		t.Errorf("retry B recorded %d endings on the rule's row of a run A re-drove: %q", n, fc.recorded())
	}
	if n := br.callCount(methodKiroWorkflowRetry); n != 1 {
		t.Errorf("workflow/retry sent %d times, want 1", n)
	}
}

// Retries one after another are never overtaken: each reads the count after the last one's send.
func TestRetry_AnUncontendedRetryIsNotOvertaken(t *testing.T) {
	t.Parallel()
	h, br := seedChatParentedRun(t, true, "final-verify")
	for i := 1; i <= 2; i++ {
		rec := httptest.NewRecorder()
		h.runRoutes.handleRetry(rec, retryReq("wf_1"))
		if rec.Code != http.StatusOK {
			t.Errorf("retry %d = %d %s, want 200", i, rec.Code, rec.Body.String())
		}
		if n := br.callCount(methodKiroWorkflowRetry); n != i {
			t.Errorf("after retry %d, workflow/retry sent %d times, want %d", i, n, i)
		}
	}
}
