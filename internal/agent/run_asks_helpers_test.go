package agent

import (
	"cmp"
	"encoding/json"
	"testing"

	"github.com/cplieger/go/keyenc"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
)

const stepNodeType = "step"

// askStepNode is one step node of a test inspect reply.
type askStepNode struct {
	id, status, session, signal string
	// parked writes the attention KAS's park records (markWaitingForUser).
	parked bool
}

// parkedStep is a step waiting on a person, as KAS reports one after send_message warning.
func parkedStep(id, session string) askStepNode {
	return askStepNode{id: id, status: "paused", session: session, signal: "need_input", parked: true}
}

// gatedPark is a step with a `completion` gate that ended its turn with no signal, which KAS parks
// waiting for the next user message.
func gatedPark(id, session string) askStepNode {
	return askStepNode{id: id, status: "paused", session: session, parked: true}
}

// inspectAsk is an inspect reply of workflowID: one step under a sequence root, several under a
// parallel one.
func inspectAsk(t testing.TB, workflowID string, run marotte.RunStatus, steps ...askStepNode) json.RawMessage {
	t.Helper()
	kids := make([]any, 0, len(steps))
	rootStatus := string(run)
	for _, s := range steps {
		n := map[string]any{"nodeId": s.id, "type": stepNodeType, "status": s.status, "agentName": "asker"}
		if s.session != "" {
			n["sessionId"] = s.session
		}
		if s.signal != "" {
			n["completionSignal"] = s.signal
		}
		if s.parked {
			n["attention"] = []any{map[string]any{"kind": "question", "since": "2026-11-01T09:58:33.463Z"}}
		}
		kids = append(kids, n)
	}
	rootType := "sequence"
	if len(steps) > 1 {
		rootType = "parallel"
	}
	raw, err := json.Marshal(map[string]any{
		"workflowId": workflowID,
		"state": map[string]any{
			"workflowId": workflowID, "status": run, "parentSessionId": testLaunchSession,
			"root": map[string]any{"nodeId": "root", "type": rootType, "status": rootStatus, "children": kids},
		},
	})
	if err != nil {
		t.Fatalf("Setup: marshalling the inspect reply: %s", err)
	}
	return raw
}

// markerlessAskID is the id of an ask whose step marotte saw no turn_start for this boot.
func markerlessAskID(h *Runtime, workflowID, nodePath, session string) string {
	return keyenc.Join(keyenc.Join(workflowID, nodePath, session), keyenc.Join(h.Epoch(), "0"))
}

// leaseRun gives a run the lease its cell lives by.
// seedRunChat stores the chat that started workflowID, holding the session it was launched from.
func seedRunChat(t *testing.T, h *Runtime, workflowID string) {
	t.Helper()
	h.chatStore.(*testChatStore).seed(t, runChatOf(workflowID), func(c *marotte.Chat) {
		if c.ACPSessionID == "" {
			c.RecordSession(testLaunchSession)
		}
	})
}

func leaseRun(t *testing.T, h *Runtime, l runlease.Lease) {
	t.Helper()
	if l.ChatID == "" && !l.Unattributed {
		l.ChatID = string(runChatOf(l.WorkflowID))
		l.ParentSessionID = cmp.Or(l.ParentSessionID, testLaunchSession)
		if _, ok := h.chatStore.(*testChatStore); ok {
			seedRunChat(t, h, l.WorkflowID)
		}
	}
	if err := h.runs.leaseStore().Put(t.Context(), &l); err != nil {
		t.Fatalf("Setup: lease: %v", err)
	}
}

// runAsksFrames is every run_asks frame the hub published for workflowID, oldest first.
func runAsksFrames(t *testing.T, h *Runtime, workflowID string) []marotte.RunAsksPayload {
	t.Helper()
	var out []marotte.RunAsksPayload
	for _, e := range bufferedEvents(h) {
		if e.Type != string(marotte.EventRunAsks) {
			continue
		}
		var p marotte.RunAsksPayload
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			t.Fatalf("a run_asks payload did not decode: %v", err)
		}
		if p.WorkflowID == workflowID {
			out = append(out, p)
		}
	}
	return out
}

// lastAsksOf is the cell's current snapshot, the one every reconnect replays.
func lastAsksOf(t *testing.T, h *Runtime, workflowID string) marotte.RunAsksPayload {
	t.Helper()
	c := h.runs.cellFor(workflowID)
	if c == nil {
		t.Fatalf("no cell for %s: is it leased?", workflowID)
	}
	h.runs.asks.mu.Lock()
	defer h.runs.asks.mu.Unlock()
	return c.last
}

// readNow is an explicit read of a leased run.
func readNow(t testing.TB, h *Runtime, workflowID string) askRead {
	t.Helper()
	c := h.runs.cellFor(workflowID)
	if c == nil {
		t.Fatalf("no cell for %s: is it leased?", workflowID)
	}
	r, err := h.runs.readAsks(t.Context(), c)
	if err != nil {
		t.Fatalf("readAsks: %v", err)
	}
	return r
}

func eventsOfType(h *Runtime, typ marotte.EventType) []bufferedEvent {
	var out []bufferedEvent
	for _, e := range bufferedEvents(h) {
		if e.Type == string(typ) {
			out = append(out, e)
		}
	}
	return out
}
