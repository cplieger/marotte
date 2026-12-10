package agent

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
)

// KAS lets only a run's launching session drive it, so a chat that left that session while the run was still going
// goes back to it once its current session launched nothing still going.

const (
	launchedSession = "sess_launched"
	currentSession  = "sess_now"
)

// returnHub is a chat on currentSession, with a turn the chat shows from it, that earlier ran launchedSession, and a
// run launched from launchedSession that a restart paused.
func returnHub(t *testing.T) (*Runtime, *testChatStore, *fakeBridge) {
	t.Helper()
	h, cs, br := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	const chatID marotte.ChatID = "c1"
	onSession(t, cs, chatID, launchedSession)
	onSession(t, cs, chatID, currentSession)
	boundTurn(t, cs, chatID, currentSession)
	leaseRun(t, h, runlease.Lease{
		WorkflowID: "wf_1", ChatID: string(chatID), ParentSessionID: launchedSession, Origin: runlease.OriginAgent,
	})
	return h, cs, br
}

func TestEnsureResident_ARunFromTheChatsEarlierSessionReturnsTheChatToIt(t *testing.T) {
	t.Parallel()
	h, cs, br := returnHub(t)
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowInspect: inspectLaunched(t, "wf_1", marotte.RunStatusPaused, launchedSession, "publish"),
		methodKiroWorkflowResume:  json.RawMessage(`{}`),
	}

	if err := h.runs.resume(t.Context(), "wf_1", callerPage); err != nil {
		t.Fatalf("resume = %v, want the run driven from its launching session", err)
	}

	if opts := br.lastSessionOpts(); opts == nil || opts.SessionID != launchedSession || opts.Role != marotte.SessionRoleChat {
		t.Errorf("the door was %+v, want the launching session loaded through its chat", opts)
	}
	if !slices.Contains(br.callLog(), methodKiroWorkflowResume) {
		t.Errorf("the resume never reached KAS; calls were %v", br.callLog())
	}
	rec := chatRecord(t, cs, "c1")
	if rec.ACPSessionID != launchedSession || !slices.Equal(rec.PriorACPSessionIDs, []string{currentSession}) {
		t.Errorf("chat runs %q with prior chain %v, want %q with [%s]",
			rec.ACPSessionID, rec.PriorACPSessionIDs, launchedSession, currentSession)
	}
	if got := contextResets(t, cs, "c1"); !slices.Equal(got, []marotte.ContextResetCause{"launching_session"}) {
		t.Errorf("context resets = %v, want exactly [launching_session]", got)
	}
	if !holdsTurnsOf(logOf(t, cs, "c1"), currentSession) {
		t.Error("the turns the chat showed from the session it left are gone from its log")
	}
}

func TestRehydrate_AReturnToTheLaunchingSessionResumesItsPausedRuns(t *testing.T) {
	t.Parallel()
	h, cs, br := returnHub(t)
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowList: kasRuns(t, map[string]any{
			"workflowId": "wf_1", "status": "paused", "parentSessionId": launchedSession,
		}),
		methodKiroWorkflowInspect: fromParent(t, inspectPaused(t, "wf_1", stalePauseReason), launchedSession),
		methodKiroWorkflowResume:  json.RawMessage(`{}`),
	}

	sb, err := h.coord.openReleased(t.Context(), "c1", "")
	if err != nil {
		t.Fatalf("openBridge: %v", err)
	}

	if sb.SessionID() != launchedSession {
		t.Errorf("the chat opened on %q, want its runs' launching session %q", sb.SessionID(), launchedSession)
	}
	if rec := chatRecord(t, cs, "c1"); rec.ACPSessionID != launchedSession {
		t.Errorf("chat runs %q, want %q", rec.ACPSessionID, launchedSession)
	}
	for deadline := time.Now().Add(5 * time.Second); !slices.Contains(br.callLog(), methodKiroWorkflowResume); {
		if time.Now().After(deadline) {
			t.Fatalf("the paused run was never resumed; calls were %v", br.callLog())
		}
		time.Sleep(time.Millisecond)
	}
}
