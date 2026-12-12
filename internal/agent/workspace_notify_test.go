package agent

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// workspaceMethods are the workspace-global notifications KAS sends to every resident session or none.
var workspaceMethods = []string{
	methodKiroHooksDidChange, methodV3Powers, methodKiroWorkflowRecipesChanged, methodV3Governance, methodKiroSandboxStatus,
	methodKiroConfigurationState, methodV3PolicyChanged, methodV3PolicyError, methodV3SteeringDocs, methodV3SystemNotify,
	methodKiroMemoryChanged, methodKiroMemorySyncStatus, methodV3ProgressiveContext, methodKiroCodeIndexStatus,
	methodKiroInAppNotificationsChanged, methodKiroCodeReviewChanged,
	methodKiroEnvironmentChanged,
}

// countedSession is the session id of the frames countWorkspaceHandlers counts.
const countedSession marotte.SessionID = "sess_any"

// countedHub is newTestHub whose workspace handlers count the frames for countedSession they were handed. The
// counters go in before the engine starts: the boot observer pass's pump reads the table.
func countedHub(t *testing.T) (*Runtime, *testChatStore, *fakeBridge, func(method string) int) {
	t.Helper()
	cs := newTestChatStore()
	br := newFakeBridge()
	src := fakeEngineOf(func() engineSession { return br }, br)
	gate := make(chan struct{})
	src.startGate = gate
	h := newRuntimeOn(context.Background(), "/tmp/work", src, cs)
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })
	count := countWorkspaceHandlers(h)
	close(gate)
	awaitBoot(h)
	br.forgetCalls()
	return h, cs, br, count
}

// countWorkspaceHandlers wraps every workspace handler in a counter of the frames for countedSession it was handed;
// a frame for another session, such as the boot's own observer passes, goes to the real handler.
func countWorkspaceHandlers(h *Runtime) func(method string) int {
	var mu sync.Mutex
	counts := map[string]int{}
	for method, real := range h.workspaceHandlers {
		h.workspaceHandlers[method] = func(ctx context.Context, chatID marotte.ChatID, gen uint64, msg *marotte.RPCResponse) {
			if sessionIDOfParams(msg.Params) != countedSession {
				real(ctx, chatID, gen, msg)
				return
			}
			mu.Lock()
			counts[method]++
			mu.Unlock()
		}
	}
	return func(method string) int {
		mu.Lock()
		defer mu.Unlock()
		return counts[method]
	}
}

func TestWorkspaceNotifications_HandledOnceOnEveryLane(t *testing.T) {
	t.Parallel()
	h, cs, br, count := countedHub(t)
	seedChat(t, cs, "c1")
	if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
		t.Fatalf("Setup: OpenBridge: %v", err)
	}
	o := oneObserver(t, h)
	lanes := []struct {
		name    string
		deliver func(msg *marotte.RPCResponse)
	}{
		{name: "chat lane", deliver: func(msg *marotte.RPCResponse) { h.translateACPEvent("c1", h.originOf("c1"), msg) }},
		{name: "run lane", deliver: func(msg *marotte.RPCResponse) { h.dispatch(t.Context(), marotte.RunHostChatID("wf_1"), br, msg) }},
		{name: "engine lane", deliver: func(msg *marotte.RPCResponse) { h.engineFrame(fakeSourceOf(t, h).current(), msg) }},
		{name: "observer lane", deliver: func(msg *marotte.RPCResponse) {
			want := count(msg.Method) + 1
			err := h.observe(t.Context(), func(context.Context, engineSession) error {
				o.deliver(msg)
				for deadline := time.Now().Add(5 * time.Second); count(msg.Method) < want; time.Sleep(time.Millisecond) {
					if time.Now().After(deadline) {
						return errors.New("the frame was not handed on within 5s")
					}
				}
				return nil
			})
			if err != nil {
				t.Errorf("observer lane: %s: %v", msg.Method, err)
			}
		}},
	}
	for i, lane := range lanes {
		for _, method := range workspaceMethods {
			params, _ := json.Marshal(map[string]any{"sessionId": countedSession})
			lane.deliver(&marotte.RPCResponse{Method: method, Params: params})
			if got := count(method); got != i+1 {
				t.Errorf("%s: %s handled %d times after %d lanes, want once per frame", lane.name, method, got, i+1)
			}
		}
	}
}

func TestWorkspaceNotifications_EngineAddressedConfigurationStateUpdatesSettings(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	before := settingsUpdatedCount(t, h)

	h.engineFrame(fakeSourceOf(t, h).current(), configurationStateMsg(t, "env_connection"))

	if got := h.config.KiroDefaults(); len(got) == 0 {
		t.Error("KiroDefaults after an engine-lane configuration state = empty, want the engine's view")
	}
	if n := settingsUpdatedCount(t, h) - before; n != 1 {
		t.Errorf("settings_updated broadcasts = %d, want 1", n)
	}
}

func TestWorkspaceNotifications_IsTheOnlyTable(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	if got, want := slices.Sorted(maps.Keys(h.workspaceHandlers)), slices.Sorted(slices.Values(workspaceMethods)); !slices.Equal(got, want) {
		t.Errorf("workspace table = %v, want %v", got, want)
	}
	for _, method := range workspaceMethods {
		if _, ok := h.chatHandlers[method]; ok {
			t.Errorf("%s is also a chat handler: a copy on a chat lane would be handled twice", method)
		}
		if _, ok := h.noopMethods[method]; ok {
			t.Errorf("%s is also dropped as a no-op: a copy on that lane would be lost", method)
		}
	}
}

// TestWorkspaceNotifications_CatalogMoveRefetchesTheDocsPage pins that a skill or steering file
// another writer adds reaches an open Kiro docs page without a reload.
func TestWorkspaceNotifications_CatalogMoveRefetchesTheDocsPage(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	before := len(eventsOfType(h, marotte.EventKiroDocsChanged))
	h.dispatchWorkspace(t.Context(), "c1", nil, &marotte.RPCResponse{
		Method: methodV3ProgressiveContext, Params: json.RawMessage(`{"status":"ok","items":[]}`),
	})
	awaitEventCount(t, h, marotte.EventKiroDocsChanged, before+1)
}

// KAS pushes its sandbox status to every local session's lane; an unavailable one under an organization policy in
// force reaches Settings and the banner through the governance snapshot.
func TestWorkspaceNotifications_SandboxStatusFeedsGovernance(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	seedChat(t, cs, "c1")
	if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
		t.Fatalf("Setup: OpenBridge: %v", err)
	}
	inForce := sampleGovernance()
	inForce.IsEnterprise, inForce.PolicyState = true, "in-force"
	fakeSourceOf(t, h).account.set(inForce)
	h.translateACPEvent("c1", h.originOf("c1"), governanceFrame("sess_any", inForce))
	joinInflight(h)
	before := len(eventsOfType(h, marotte.EventGovernanceState))

	params, _ := json.Marshal(map[string]any{"sessionId": "sess_any", "status": "unavailable", "backend": "bubblewrap"})
	h.translateACPEvent("c1", h.originOf("c1"), &marotte.RPCResponse{Method: methodKiroSandboxStatus, Params: params})
	joinInflight(h)

	if n := len(eventsOfType(h, marotte.EventGovernanceState)) - before; n != 1 {
		t.Errorf("governance_state events after the sandbox status = %d, want 1", n)
	}
	rec := httptest.NewRecorder()
	h.config.handleGovernance(rec, httptest.NewRequest(http.MethodGet, "/api/governance", nil))
	var got marotte.GovernanceStatePayload
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.SandboxBlock != marotte.SandboxBlockOrganization {
		t.Errorf("GET /api/governance sandbox_block = %q, want %q", got.SandboxBlock, marotte.SandboxBlockOrganization)
	}
}
