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
		h.workspaceHandlers[method] = func(
			ctx context.Context, chatID marotte.ChatID, origin acpResponder, gen uint64, msg *marotte.RPCResponse,
		) {
			if sessionIDOfParams(msg.Params) != countedSession {
				real(ctx, chatID, origin, gen, msg)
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

// inForceHub is newTestHub under an organization policy in force. Usage analytics stays allowed: a telemetry lock
// restarts the engine, which would end a chat's session.
func inForceHub(t *testing.T) (*Runtime, *testChatStore) {
	t.Helper()
	h, cs, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	inForce := sampleGovernance()
	inForce.IsEnterprise = true
	inForce.Features.UsageAnalytics = true
	fakeSourceOf(t, h).account.set(inForce, true)
	h.dispatchWorkspace(t.Context(), "", nil, governanceFrame("sess_any", inForce, true))
	joinInflight(h)
	return h, cs
}

// sandboxInForceHub is inForceHub with chat c1 resident. Its lane keeps inflight busy, so the tests read the
// synchronous effects of the frames they translate instead of joining it.
func sandboxInForceHub(t *testing.T) *Runtime {
	t.Helper()
	h, cs := inForceHub(t)
	seedChat(t, cs, "c1")
	if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
		t.Fatalf("Setup: OpenBridge: %v", err)
	}
	if h.originOf("c1") == nil {
		t.Fatal("Setup: c1 has no resident session")
	}
	return h
}

func unavailableSandboxFrame(session marotte.SessionID) *marotte.RPCResponse {
	params, _ := json.Marshal(map[string]any{"sessionId": session, "status": "unavailable", "backend": "bubblewrap"})
	return &marotte.RPCResponse{Method: methodKiroSandboxStatus, Params: params}
}

// servedSandboxBlock is GET /api/governance's sandbox_block.
func servedSandboxBlock(t *testing.T, h *Runtime) string {
	t.Helper()
	rec := httptest.NewRecorder()
	h.config.handleGovernance(rec, httptest.NewRequest(http.MethodGet, "/api/governance", nil))
	var got marotte.GovernanceStatePayload
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	return got.SandboxBlock
}

// A chat's own session's unavailable status under an organization policy in force reaches Settings and the banner
// through the governance snapshot.
func TestWorkspaceNotifications_SandboxStatusFeedsGovernance(t *testing.T) {
	t.Parallel()
	h := sandboxInForceHub(t)
	before := len(eventsOfType(h, marotte.EventGovernanceState))

	origin := h.originOf("c1")
	h.translateACPEvent("c1", origin, unavailableSandboxFrame(origin.(acpSession).SessionID()))

	if n := len(eventsOfType(h, marotte.EventGovernanceState)) - before; n != 1 {
		t.Errorf("governance_state events after the sandbox status = %d, want 1", n)
	}
	if got := servedSandboxBlock(t, h); got != marotte.SandboxBlockOrganization {
		t.Errorf("GET /api/governance sandbox_block = %q, want %q", got, marotte.SandboxBlockOrganization)
	}
}

// A chat record's session is reopened through session/load. One marotte's session/new minted carries no pin and
// reads the process record; one a resume bound keeps whatever pin KAS stored, so its status moves no app-wide banner.
func TestWorkspaceNotifications_ReopenedSessionStatusCountsOnlyWhenMarotteMintedIt(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		record    func(c *marotte.Chat, id string)
		wantEvent int
		wantBlock string
	}{
		"minted":  {(*marotte.Chat).RecordSession, 1, marotte.SandboxBlockOrganization},
		"resumed": {(*marotte.Chat).RecordForeignSession, 0, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, cs := inForceHub(t)
			if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
				c.Name = "Reopened"
				tc.record(c, "sess-stored")
				return true
			}); err != nil {
				t.Fatalf("Setup: bind the stored session: %v", err)
			}
			if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
				t.Fatalf("Setup: OpenBridge: %v", err)
			}
			if got := h.originOf("c1").(acpSession).SessionID(); got != "sess-stored" {
				t.Fatalf("Setup: c1's session = %q, want the stored sess-stored", got)
			}
			before := len(eventsOfType(h, marotte.EventGovernanceState))

			h.translateACPEvent("c1", h.originOf("c1"), unavailableSandboxFrame("sess-stored"))

			if n := len(eventsOfType(h, marotte.EventGovernanceState)) - before; n != tc.wantEvent {
				t.Errorf("governance_state events after its own lane's status = %d, want %d", n, tc.wantEvent)
			}
			if got := servedSandboxBlock(t, h); got != tc.wantBlock {
				t.Errorf("GET /api/governance sandbox_block = %q, want %q", got, tc.wantBlock)
			}
		})
	}
}

// A frame arriving with no session origin, from the engine's own lane or the sub-agent lane, names no lane session.
func TestWorkspaceNotifications_SandboxStatusWithoutASessionOriginIsIgnored(t *testing.T) {
	t.Parallel()
	h, _ := inForceHub(t)
	eng, _ := h.engine.current()
	before := len(eventsOfType(h, marotte.EventGovernanceState))

	h.dispatchWorkspace(t.Context(), "", nil, unavailableSandboxFrame("sess_step"))
	h.engineNotification(eng, unavailableSandboxFrame("sess_step"))
	joinInflight(h)

	if n := len(eventsOfType(h, marotte.EventGovernanceState)) - before; n != 0 {
		t.Errorf("governance_state events after frames with no session origin = %d, want 0", n)
	}
	if got := servedSandboxBlock(t, h); got != "" {
		t.Errorf("GET /api/governance sandbox_block = %q, want none", got)
	}
}

// A status about another session, such as a workflow step's pinned one, says nothing about the engine-wide
// requirement, so it moves no app-wide banner.
func TestWorkspaceNotifications_SandboxStatusOfAnotherSessionIsIgnored(t *testing.T) {
	t.Parallel()
	h := sandboxInForceHub(t)
	before := len(eventsOfType(h, marotte.EventGovernanceState))

	h.translateACPEvent("c1", h.originOf("c1"), unavailableSandboxFrame("sess_step"))

	if n := len(eventsOfType(h, marotte.EventGovernanceState)) - before; n != 0 {
		t.Errorf("governance_state events after another session's sandbox status = %d, want 0", n)
	}
	if got := servedSandboxBlock(t, h); got != "" {
		t.Errorf("GET /api/governance sandbox_block = %q, want none", got)
	}
}

// With no chat open the observer pass's own status still sets the banner.
func TestWorkspaceNotifications_ObserverSandboxStatusFeedsGovernance(t *testing.T) {
	t.Parallel()
	h, _ := inForceHub(t)
	o := oneObserver(t, h)
	before := len(eventsOfType(h, marotte.EventGovernanceState))

	err := h.observe(t.Context(), func(context.Context, engineSession) error {
		o.deliver(unavailableSandboxFrame(o.SessionID()))
		for deadline := time.Now().Add(5 * time.Second); len(eventsOfType(h, marotte.EventGovernanceState)) == before; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				return errors.New("no governance_state within 5s of the observer's sandbox status")
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := servedSandboxBlock(t, h); got != marotte.SandboxBlockOrganization {
		t.Errorf("GET /api/governance sandbox_block = %q, want %q", got, marotte.SandboxBlockOrganization)
	}
}
