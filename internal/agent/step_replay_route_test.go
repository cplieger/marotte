package agent

import (
	"encoding/json"
	"testing"

	"github.com/cplieger/marotte/internal/bridge"
	"github.com/cplieger/marotte/internal/marotte"
)

// A step's transcript read timed out and was taken, so its late replay frames have no reader; they still belong to
// the engine lane, never to the run owner's chat lane, where the chat's own load would fold them.
func TestRouter_AStepReplayWithNoReadOpenStaysOnTheEngineLane(t *testing.T) {
	t.Parallel()
	const chatSession, step marotte.SessionID = "sess_chat", "sess_step"
	r := newEngineRouter()
	r.replayOpen = func(marotte.SessionID) bool { return false }
	r.route(&bridge.FrameHead{Method: methodWFRunStart, WorkflowID: "wf_1", ParentSessionID: chatSession}, 1)
	r.route(&bridge.FrameHead{Method: methodWFNodeStart, WorkflowID: "wf_1", SessionID: step}, 1)
	if got := r.route(&bridge.FrameHead{Method: marotte.MethodSessionUpdate, SessionID: step, Replay: true}, 1); got != "" {
		t.Errorf("a late replay frame of the step routed to %q, want the engine lane", got)
	}
	if got := r.route(&bridge.FrameHead{Method: marotte.MethodSessionUpdate, SessionID: step}, 1); got != chatSession {
		t.Errorf("the step's live frame routed to %q, want the owner's lane %q", got, chatSession)
	}
}

// A replay frame of another session reaching a chat's lane while the chat loads is not the chat's history.
func TestReplayProjection_RefusesAnotherSessionsReplayFrame(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	const chatID marotte.ChatID = "c1"
	loadedChat(t, cs, chatID)
	h.replay.OpenReplayProjection(t.Context(), chatID, "old-acp", nil)

	stepFrame, err := json.Marshal(map[string]any{
		"sessionId": "sess_step",
		"update":    replayUpdate(t, marotte.ACPUpdateAgentChunk, "step prose", ""),
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	h.handleSessionUpdate(t.Context(), chatID, &marotte.RPCResponse{Method: marotte.MethodSessionUpdate, Params: stepFrame})
	h.handleSessionUpdate(t.Context(), chatID, replayNotif(t, marotte.ACPUpdateAgentChunk, "own", ""))

	h.replay.projMu.Lock()
	lp := h.replay.projections[chatID]
	frames := lp.frames
	turns := lp.proj.Turns()
	h.replay.projMu.Unlock()
	if frames != 1 {
		t.Errorf("the chat's projection folded %d frames, want only its own session's 1", frames)
	}
	for _, turn := range turns {
		for _, e := range turn.Entries {
			if json.Valid(e.Payload) && containsText(e.Payload, "step prose") {
				t.Errorf("the step's replayed prose entered the chat's projection: %s", e.Payload)
			}
		}
	}
}

func containsText(payload json.RawMessage, text string) bool {
	var v struct {
		Text string `json:"text"`
	}
	return json.Unmarshal(payload, &v) == nil && v.Text == text
}
