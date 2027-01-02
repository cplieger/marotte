package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/bridge"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

// recordedSubagent is the parent and child sessions of internal/translate/testdata/kas/subagent_session.jsonl, as
// bridge's headOf reads them (TestHeadOf_NamesTheSubagentJobOfRecordedFrames).
func recordedSubagent(t testing.TB) (parent, child marotte.SessionID) {
	t.Helper()
	return recordedDelegation(t, "subagent_session")
}

// recordedDelegation is the parent and child sessions of capture name's first sub-agent job update.
func recordedDelegation(t testing.TB, name string) (parent, child marotte.SessionID) {
	t.Helper()
	u := testsupport.KASJobUpdates(t, name, jobKindSubagent)[0]
	return marotte.SessionID(u.SessionID), marotte.SessionID(u.ID)
}

// recordedHeads is the recorded delegation's job update and the parent's move update, as headOf reads them.
func recordedHeads(t testing.TB) (job, move bridge.FrameHead) {
	t.Helper()
	parent, child := recordedSubagent(t)
	job = bridge.FrameHead{Method: methodKiroJobUpdate, SessionID: parent, JobID: string(child), JobKind: jobKindSubagent}
	move = bridge.FrameHead{Method: marotte.MethodSessionUpdate, SessionID: parent, JobID: string(child), JobKind: jobKindSubagent}
	return job, move
}

func TestRouter_ChildFramesRouteToTheParentsLane(t *testing.T) {
	t.Parallel()
	recParent, recChild := recordedSubagent(t)
	recJobRunning, recMove := recordedHeads(t)
	for name, learn := range map[string]bridge.FrameHead{"job update": recJobRunning, "move update": recMove} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newEngineRouter()
			if got := r.route(&learn, 1); got != "" {
				t.Errorf("the parent's own %s routed to %q, want its own lane (no router answer)", learn.Method, got)
			}
			for _, h := range []*bridge.FrameHead{
				{Method: marotte.MethodSessionUpdate, SessionID: recChild},
				{Method: marotte.MethodRequestPermission, SessionID: recChild},
				{Method: "_kiro/mcp/status", SessionID: recChild},
			} {
				if got := r.route(h, 1); got != recParent {
					t.Errorf("the child's %s routed to %q, want the parent's lane %q", h.Method, got, recParent)
				}
			}
		})
	}
}

// A tangent's history load replays the parent's delegation (subagent_session.jsonl's replayed move names the child),
// and a second session naming a learned child must not take its frames: the child's asks stay on its own chat.
func TestRouter_AReplayedOrConflictingMoveLeavesTheChildsChat(t *testing.T) {
	t.Parallel()
	recParent, recChild := recordedSubagent(t)
	recJobRunning, _ := recordedHeads(t)
	const tangent marotte.SessionID = "sess_tangent"
	r := newEngineRouter()
	replayed := bridge.FrameHead{Method: marotte.MethodSessionUpdate, SessionID: tangent, JobID: string(recChild), JobKind: "subagent", Replay: true}
	r.route(&replayed, 1)
	if parent, ok := r.childParent(recChild); ok {
		t.Fatalf("a replayed move taught the router the child's chat %q, want nothing learned", parent)
	}
	r.route(&recJobRunning, 1)
	r.route(&replayed, 1)
	live := bridge.FrameHead{Method: marotte.MethodSessionUpdate, SessionID: tangent, JobID: string(recChild), JobKind: "subagent"}
	r.route(&live, 1)
	ask := &bridge.FrameHead{Method: marotte.MethodRequestPermission, SessionID: recChild}
	if got := r.route(ask, 1); got != recParent {
		t.Errorf("the child's ask after another session named it routed to %q, want its chat %q", got, recParent)
	}
}

func TestRouter_AJobOfAnotherKindLearnsNoChild(t *testing.T) {
	t.Parallel()
	recParent, _ := recordedSubagent(t)
	r := newEngineRouter()
	r.route(&bridge.FrameHead{Method: methodKiroJobUpdate, SessionID: recParent, JobID: "job_shell", JobKind: "shell"}, 1)
	if got := r.route(&bridge.FrameHead{Method: marotte.MethodSessionUpdate, SessionID: "job_shell"}, 1); got != "" {
		t.Errorf("a frame naming a shell job's id routed to %q, want the engine lane", got)
	}
}

// A child keeps running a redirected turn after its job ended, so the job's end retires nothing; only the chat's
// delete does.
func TestRouter_ChildRowSurvivesTheJobEndUntilTheChatIsDeleted(t *testing.T) {
	t.Parallel()
	recParent, recChild := recordedSubagent(t)
	recJobRunning, recMove := recordedHeads(t)
	r := newEngineRouter()
	r.route(&recJobRunning, 1)
	r.route(&recMove, 1)
	r.route(&bridge.FrameHead{Method: methodKiroJobUpdate, SessionID: recParent, JobID: string(recChild), JobKind: "subagent"}, 1)
	child := &bridge.FrameHead{Method: marotte.MethodSessionUpdate, SessionID: recChild}
	if got := r.route(child, 2); got != recParent {
		t.Errorf("a child frame after the terminal job update, on the next generation, routed to %q, want %q", got, recParent)
	}
	r.forgetChildren([]string{string(recChild), string(recParent)})
	if got := r.route(child, 2); got != "" {
		t.Errorf("a child frame after its chat's delete routed to %q, want the engine lane", got)
	}
	if parent, ok := r.childParent(recChild); ok {
		t.Errorf("childParent after the delete = %q, want no row", parent)
	}
}

// A session frame nothing owns (a child whose job update marotte could not learn from, say) is counted, not
// dropped silently.
func TestEngineLane_AnUnownedSessionFrameIsCounted(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	src := fakeSourceOf(t, h)
	params, _ := json.Marshal(map[string]any{"sessionId": "sess_unlearned", "update": map[string]any{
		"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "hi"},
	}})
	before := testsupport.MetricValue(t, "marotte_unowned_session_frames_total")
	h.engineFrame(src.current(), &marotte.RPCResponse{Method: marotte.MethodSessionUpdate, Params: params})
	id := int64(7)
	h.engineFrame(src.current(), &marotte.RPCResponse{Method: marotte.MethodRequestPermission, ID: &id, Params: params})
	if got := testsupport.MetricValue(t, "marotte_unowned_session_frames_total") - before; got < 2 {
		t.Errorf("unowned session frames counted = %v, want the notification and the request", got)
	}
}

// kiro-cli sends a closed session's last update after the close, which is no fault of anything; a frame for a session
// marotte never held still is one. Serial: it swaps slog's default.
func TestEngineLane_ALastFrameOfAClosedSessionIsNoWarning(t *testing.T) {
	h, _, _ := newTestHub(t)
	t.Cleanup(func() { shutdownHub(t, h) })
	engine := fakeSourceOf(t, h).current()
	engine.closed = "sess_closed"
	for session, want := range map[marotte.SessionID]string{"sess_closed": "DEBUG", "sess_unlearned": "WARN"} {
		t.Run(want, func(t *testing.T) {
			logs := captureLogs(t)
			h.engineFrame(engine, &marotte.RPCResponse{Method: marotte.MethodSessionUpdate, Params: mustJSON(t, map[string]any{
				"sessionId": session, "update": map[string]any{"sessionUpdate": "session_info_update"},
			})})
			line := ""
			for l := range strings.SplitSeq(logs.String(), "\n") {
				if strings.Contains(l, "dropped a frame for a session") {
					line = l
				}
			}
			if !strings.Contains(line, `"level":"`+want+`"`) || !strings.Contains(line, string(session)) {
				t.Errorf("logged %q, want %s naming %s", line, want, session)
			}
		})
	}
}
