package agent

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

const childSession = "child-1"

// subagentJob is the parent's _kiro/job/update for its child session child.
func subagentJob(t *testing.T, parent marotte.SessionID, child, status string) *marotte.RPCResponse {
	t.Helper()
	params, err := json.Marshal(map[string]any{
		"sessionId": parent, "id": child, "kind": "subagent", "description": "Sub-agent: reviewer",
		"status": status, "startedAt": "2026-12-07T10:00:00.000Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	return &marotte.RPCResponse{Method: methodKiroJobUpdate, Params: params}
}

// subagentParent opens chat c1 and answers its runtime, store and session.
func subagentParent(t *testing.T) (*Runtime, *testChatStore, *sharedBridge) {
	t.Helper()
	h, cs, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	openChat(t, h, "c1")
	sb := h.bridge.mgr.get("c1")
	if sb == nil || sb.SessionID() == "" {
		t.Fatal("Setup: c1 has no session")
	}
	return h, cs, sb
}

func (h *Runtime) parentJob(t *testing.T, sb *sharedBridge, child, status string) {
	t.Helper()
	h.translateACPEvent("c1", sb.responder(), subagentJob(t, sb.SessionID(), child, status))
}

// awaitChildText waits for the child's log to hold text, in a sealed entry or its open one.
func awaitChildText(t *testing.T, h *Runtime, cs *testChatStore, child, text string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		entries, _, _ := cs.SubagentEntries(t.Context(), "c1", child)
		for _, e := range entries {
			if strings.Contains(string(e.Payload), text) {
				return
			}
		}
		for _, o := range h.subagentLogs.openEntries("c1", child) {
			if strings.Contains(o.Text, text) {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the child's log never held %q (entries %d)", text, len(entries))
		}
		time.Sleep(time.Millisecond)
	}
}

func TestEngineLane_ChildSessionFrameReachesParentChat(t *testing.T) {
	t.Parallel()
	h, cs, sb := subagentParent(t)
	h.parentJob(t, sb, childSession, "running")

	h.engineFrame(fakeSourceOf(t, h).current(), withSessionID(t, newChunkMsg("Reading the diff."), childSession))

	awaitChildText(t, h, cs, childSession, "Reading the diff.")
	for _, e := range logOf(t, cs, "c1") {
		if strings.Contains(string(e.Payload), "Reading the diff.") {
			t.Errorf("the child's words landed in the parent chat's own log: %+v", e)
		}
	}
}

func TestEngineLane_ChildFrameBeforeJobUpdateIsHeldThenReleased(t *testing.T) {
	t.Parallel()
	h, cs, sb := subagentParent(t)

	h.engineFrame(fakeSourceOf(t, h).current(), withSessionID(t, newChunkMsg("Starting the task."), childSession))
	h.parentJob(t, sb, childSession, "running")

	awaitChildText(t, h, cs, childSession, "Starting the task.")
}

func TestEngineLane_ChildPermissionAskGoesToParentDock(t *testing.T) {
	t.Parallel()
	h, _, sb := subagentParent(t)
	h.parentJob(t, sb, childSession, "running")
	id := int64(71)
	params, _ := json.Marshal(map[string]any{"sessionId": childSession, "toolCall": map[string]any{"toolCallId": "t-child"}})

	h.engineFrame(fakeSourceOf(t, h).current(), &marotte.RPCResponse{Method: marotte.MethodRequestPermission, ID: &id, Params: params})

	deadline := time.Now().Add(5 * time.Second)
	for len(h.bus.pendingPerms.idsForChat("c1")) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if ids := h.bus.pendingPerms.idsForChat("c1"); len(ids) != 1 {
		t.Errorf("pending asks for the parent chat = %v, want the child's one", ids)
	}
	if _, answered := fakeSourceOf(t, h).lane.responseTo(id); answered {
		t.Error("the child's ask was answered on the engine lane, want it waiting in the parent's dock")
	}
}

func subagentPrompt(t *testing.T, h *Runtime, chatID, session, text string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	h.registerSubagentRoutes(mux)
	body, _ := json.Marshal(marotte.SubagentPromptRequest{Text: text})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		"/api/chats/"+chatID+"/subagents/"+session+"/prompt", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestSubagentPrompt_RedirectsAChild(t *testing.T) {
	t.Parallel()
	h, _, sb := subagentParent(t)
	h.parentJob(t, sb, childSession, "running")

	rec := subagentPrompt(t, h, "c1", childSession, "Check the tests too.")

	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST prompt = %d %s, want 202", rec.Code, rec.Body)
	}
	p, ok := h.subagentLogs.staged[subagentKey{"c1", childSession}]
	if !ok || p.Text != "Check the tests too." {
		t.Errorf("staged prompt = %+v, want the redirect's words for the child's next turn", p)
	}
}

func TestSubagentPrompt_RefusesAForeignSession(t *testing.T) {
	t.Parallel()
	h, _, sb := subagentParent(t)
	h.parentJob(t, sb, childSession, "running")
	openChat(t, h, "c2")

	for _, tc := range []struct{ name, chat, session string }{
		{name: "unknown_session", chat: "c1", session: "child-9"},
		{name: "another_chats_child", chat: "c2", session: childSession},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if rec := subagentPrompt(t, h, tc.chat, tc.session, "Stop."); rec.Code != http.StatusNotFound {
				t.Errorf("POST prompt = %d %s, want 404", rec.Code, rec.Body)
			}
		})
	}
	h.parentJob(t, sb, childSession, "completed")
	if rec := subagentPrompt(t, h, "c1", childSession, "Stop."); rec.Code != http.StatusNotFound {
		t.Errorf("POST prompt to an ended child = %d, want 404", rec.Code)
	}
}
