package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
)

// errKASLoadRefusal is kiro-cli answering a session/load with a JSON-RPC error that names no lost record.
var errKASLoadRefusal = fmt.Errorf("session/load: %w", &marotte.RPCError{Code: -32603, Message: "Internal error: disk quota"})

// refusedUntilHealed is a lostRecordHub whose loads fail with loadErr until heal is called.
func refusedUntilHealed(t *testing.T, loadErr error) (h *Runtime, cs *testChatStore, fakes *doorFakes, heal func()) {
	t.Helper()
	var healed atomic.Bool
	h, cs, fakes = lostRecordHub(t, func(b *fakeBridge) {
		if !healed.Load() {
			b.loadErr = loadErr
		}
	})
	return h, cs, fakes, func() { healed.Store(true) }
}

// A restart can lose a run's lease (its grant never reached disk); the run inventory still names the session it
// launched from, and a lease can wait for the chat it belongs to.
func TestSessionLoad_AKASRefusalOfASessionALeaselessRunNamesKeepsIt(t *testing.T) {
	t.Parallel()
	cases := map[string]func(t *testing.T, h *Runtime, lane *fakeBridge){
		"a paused run the run list names": func(t *testing.T, _ *Runtime, lane *fakeBridge) {
			lane.setCallResult(methodKiroWorkflowList,
				kasRuns(t, map[string]any{"workflowId": "wf_1", "status": "paused", "parentSessionId": lostSession}))
		},
		"an unreadable run list": func(_ *testing.T, _ *Runtime, lane *fakeBridge) {
			lane.setCallErr(methodKiroWorkflowList, errors.New("workflow list call: write to ACP: broken pipe"))
		},
		"a lease that names no chat yet": func(t *testing.T, h *Runtime, _ *fakeBridge) {
			if err := h.runs.leaseStore().Put(t.Context(), &runlease.Lease{WorkflowID: "wf_1", ParentSessionID: lostSession}); err != nil {
				t.Fatalf("Setup: lease: %v", err)
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, cs, fakes, heal := refusedUntilHealed(t, errKASLoadRefusal)
			const chatID marotte.ChatID = "c1"
			onSession(t, cs, chatID, lostSession)
			boundTurn(t, cs, chatID, lostSession)
			setup(t, h, fakeSourceOf(t, h).lane)

			_, err := h.coord.openReleased(t.Context(), chatID, "")

			if !errors.Is(err, errSessionKeptForRuns) || !errors.Is(err, errKASLoadRefusal) {
				t.Errorf("openBridge = %v, want errSessionKeptForRuns over the load's own error", err)
			}
			if rec := chatRecord(t, cs, chatID); rec.ACPSessionID != lostSession {
				t.Errorf("chat runs %q (prior %v), want %q kept", rec.ACPSessionID, rec.PriorACPSessionIDs, lostSession)
			}
			if _, loads := fakes.doors(); len(loads) != 0 {
				t.Errorf("completed doors (load?) = %v, want no session/new", loads)
			}
			if got := contextResets(t, cs, chatID); len(got) != 0 {
				t.Errorf("context resets = %v, want none", got)
			}
			heal()
			sb, err := h.coord.openReleased(t.Context(), chatID, "")
			if err != nil || sb.SessionID() != lostSession {
				t.Errorf("the next open = (%v, %v), want %q loaded again", sb, err, lostSession)
			}
		})
	}
}

// A restart lost the run's lease, the owner resumes the paused run, and kiro-cli refuses the load of its launching
// chat's session. The session stays the chat's and the verb says why.
func TestResume_AKASRefusalOfALeaselessRunsChatSessionKeepsItAndSaysWhy(t *testing.T) {
	t.Parallel()
	h, cs, br := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowInspect: inspectLaunched(t, "wf_1", marotte.RunStatusPaused, "sess_owned", "publish"),
		methodKiroWorkflowList: kasRuns(t, map[string]any{
			"workflowId": "wf_1", "status": "paused", "parentSessionId": "sess_owned",
		}),
	}
	br.loadErr = errKASLoadRefusal
	onSession(t, cs, "c1", "sess_owned")
	boundTurn(t, cs, "c1", "sess_owned")

	err := h.runs.resume(t.Context(), "wf_1", callerPage)

	if !errors.Is(err, errSessionKeptForRuns) {
		t.Errorf("Resume = %v, want errSessionKeptForRuns", err)
	}
	if rec := chatRecord(t, cs, "c1"); rec.ACPSessionID != "sess_owned" {
		t.Errorf("chat runs %q, want sess_owned kept for its run", rec.ACPSessionID)
	}
	if got := contextResets(t, cs, "c1"); len(got) != 0 {
		t.Errorf("context resets = %v, want none", got)
	}
}

// A lost record proves kiro-cli cannot load the session, so the chat leaves it; a live run launched from it is cut
// off, so the chat is told even when it shows no turn of the session, as for a run launched before the first prompt.
func TestSessionLoad_ALostRecordOfALiveRunsSessionIsAlwaysShown(t *testing.T) {
	t.Parallel()
	h, cs, fakes := lostRecordHub(t, func(b *fakeBridge) { b.loadErr = strictRefusal(lostSession) })
	const chatID marotte.ChatID = "c1"
	onSession(t, cs, chatID, lostSession)
	leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1", ChatID: string(chatID), ParentSessionID: lostSession})

	if _, err := h.coord.openReleased(t.Context(), chatID, ""); err != nil {
		t.Fatalf("openBridge: %v", err)
	}

	if _, loads := fakes.doors(); len(loads) != 1 || loads[0] {
		t.Errorf("completed doors (load?) = %v, want the one session/new after the refusal", loads)
	}
	if got := contextResets(t, cs, chatID); len(got) != 1 || got[0] != marotte.ContextResetSessionMissing {
		t.Errorf("context resets = %v, want exactly one session_missing", got)
	}
}

// Answer and Resume on a run, whose launching chat's session kiro-cli refuses to load while the run
// keeps it, answer 503 with that reason, not a bare failure.
func TestControlHandler_ASessionKeptForItsRunsSaysSo(t *testing.T) {
	t.Parallel()
	const said = "kiro-cli could not reopen the session of the chat that launched this run, so nothing was sent. " +
		"The chat keeps that session for its runs; try again."
	routes := map[string]struct {
		reply  func(t *testing.T) json.RawMessage
		target string
		body   func(h *Runtime) any
	}{
		"an answer": {
			reply: func(t *testing.T) json.RawMessage {
				return inspectAsk(t, "wf_1", marotte.RunStatusPaused, parkedStep("review", "sess_step"))
			},
			target: "/api/runs/wf_1/answer",
			body: func(h *Runtime) any {
				return marotte.RunAnswerRequest{AskID: markerlessAskID(h, "wf_1", reviewPath, "sess_step"), Text: "main"}
			},
		},
		"a resume": {
			reply:  func(t *testing.T) json.RawMessage { return inspectPaused(t, "wf_1", "") },
			target: "/api/runs/wf_1/resume",
			body:   func(*Runtime) any { return nil },
		},
	}
	for name, rt := range routes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, cs, br := newTestHub(t)
			t.Cleanup(func() { shutdownHub(t, h) })
			leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1", ChatID: "c1", ParentSessionID: "sess_owned"})
			br.setCallResult(methodKiroWorkflowInspect, rt.reply(t))
			br.loadErr = errKASLoadRefusal
			onSession(t, cs, "c1", "sess_owned")
			boundTurn(t, cs, "c1", "sess_owned")
			mux := http.NewServeMux()
			h.runRoutes.register(mux)

			rec := postStep(t, mux, rt.target, rt.body(h))

			if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), said) {
				t.Errorf("POST %s = %d %s, want 503 %q", rt.target, rec.Code, rec.Body, said)
			}
			if got := chatRecord(t, cs, "c1").ACPSessionID; got != "sess_owned" {
				t.Errorf("chat runs %q, want sess_owned kept for its run", got)
			}
		})
	}
}

// A load failure that says nothing about the session record keeps it with no run as well: these are raised around
// the load, or are kiro-cli answering for a moment it is busy with the session.
func TestSessionLoad_AFailureAroundTheLoadKeepsTheSessionWithNoRun(t *testing.T) {
	t.Parallel()
	loads := map[string]error{
		"an initialize refusal while the engine was acquired": fmt.Errorf("%w: initialize: %w", marotte.ErrBridgeExited,
			&marotte.RPCError{Code: -32603, Message: "Internal error"}),
		"kiro-cli's refusal the chat's close cut": fmt.Errorf("%w: %w", marotte.ErrChatClosedDuringCall, errKASLoadRefusal),
		"kiro-cli answered the session busy": fmt.Errorf("ACP error %d: %w: %w", marotte.RPCCodeSessionBusy,
			marotte.ErrSessionBusy, &marotte.RPCError{Code: marotte.RPCCodeSessionBusy, Message: "A close is in progress"}),
		"kiro-cli's answer could not be read": fmt.Errorf("session/load: %w: %w", marotte.ErrReplyUndecoded,
			&marotte.RPCError{Code: marotte.RPCCodeParseError, Message: "marotte could not decode kiro-cli's answer"}),
	}
	for name, loadErr := range loads {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, cs, fakes := lostRecordHub(t, func(b *fakeBridge) { b.loadErr = loadErr })
			const chatID marotte.ChatID = "c1"
			onSession(t, cs, chatID, lostSession)
			boundTurn(t, cs, chatID, lostSession)

			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			_, err := h.coord.openReleased(ctx, chatID, "")

			if err == nil {
				t.Error("openBridge succeeded, want the load's failure")
			}
			if rec := chatRecord(t, cs, chatID); rec.ACPSessionID != lostSession {
				t.Errorf("chat runs %q (open = %v), want %q kept", rec.ACPSessionID, err, lostSession)
			}
			if _, loads := fakes.doors(); len(loads) != 0 {
				t.Errorf("completed doors (load?) = %v, want no session/new", loads)
			}
			if got := contextResets(t, cs, chatID); len(got) != 0 {
				t.Errorf("context resets = %v, want none", got)
			}
		})
	}
}

// A session/new door whose chat came to name a session while it ran (a resume's write) must not overwrite it: the
// door reaps the session it opened and the opener gets the one the chat names.
func TestSessionNew_AChatThatNamedASessionMeanwhileKeepsIt(t *testing.T) {
	t.Parallel()
	var cs *testChatStore
	var once atomic.Bool
	h, cs, fakes := lostRecordHub(t, func(b *fakeBridge) {
		b.onStart = func() {
			if once.CompareAndSwap(false, true) {
				onSession(t, cs, "c1", "sess_resumed")
			}
		}
	})
	var reaped []string
	var mu sync.Mutex
	h.coord.reapSession = func(id string) { mu.Lock(); reaped = append(reaped, id); mu.Unlock() }
	const chatID marotte.ChatID = "c1"
	seedChat(t, cs, chatID)

	sb, err := h.coord.openReleased(t.Context(), chatID, "")

	if rec := chatRecord(t, cs, chatID); rec.ACPSessionID != "sess_resumed" {
		t.Fatalf("chat runs %q (open = %v), want sess_resumed kept", rec.ACPSessionID, err)
	}
	if err != nil || sb.SessionID() != "sess_resumed" {
		t.Fatalf("open = %v, %v, want the bridge of sess_resumed", sb, err)
	}
	doors, loads := fakes.doors()
	if len(doors) != 2 || loads[0] || !loads[1] {
		t.Fatalf("doors = %d (loads %v), want the raced session/new then the load of sess_resumed", len(doors), loads)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(reaped, []string{doors[0].sessionID}) {
		t.Errorf("reaped = %v, want the raced session %q", reaped, doors[0].sessionID)
	}
}

// A lost record of a session no lease names, read while the run inventory cannot be read, proves no run was cut off:
// the chat shows no turn of that session, so it records no reset.
func TestSessionLoad_ALostRecordWithAnUnreadableInventoryShowsNoReset(t *testing.T) {
	t.Parallel()
	h, cs, fakes := lostRecordHub(t, func(b *fakeBridge) { b.loadErr = strictRefusal(lostSession) })
	const chatID marotte.ChatID = "c1"
	onSession(t, cs, chatID, lostSession)
	fakeSourceOf(t, h).lane.setCallErr(methodKiroWorkflowList, errors.New("workflow list call: write to ACP: broken pipe"))

	if _, err := h.coord.openReleased(t.Context(), chatID, ""); err != nil {
		t.Fatalf("openBridge: %v", err)
	}

	if _, loads := fakes.doors(); len(loads) != 1 || loads[0] {
		t.Errorf("completed doors (load?) = %v, want the one session/new after the refusal", loads)
	}
	if got := contextResets(t, cs, chatID); len(got) != 0 {
		t.Errorf("context resets = %v, want none for a chat that launched nothing", got)
	}
}
